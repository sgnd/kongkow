package cli

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// commentNet stands in for the networks of `comments` and
// `reply --comment`: reads and sends are counted; fail makes a channel's
// read fail.
type commentNet struct {
	reads, sends int
	fail         map[string]error
	parts        []store.Part // the part each send was given
}

func fakeComments(t *testing.T) *commentNet {
	t.Helper()
	n := &commentNet{fail: map[string]error{}}
	oldR, oldS := readComments, sendCommentReply
	at := func(m int) (string, time.Time) {
		w := time.Date(2026, 12, 27, 10, m, 0, 0, time.UTC)
		return w.Format(time.RFC3339), w
	}
	readComments = func(_ context.Context, c *store.Channel, _ time.Duration, _, _ int, _, _ string) (*dest.Comments, error) {
		n.reads++
		if err := n.fail[c.Name]; err != nil {
			return nil, err
		}
		s1, t1 := at(12)
		s2, t2 := at(40)
		if c.Provider == store.Bluesky {
			s1, t1 = at(30)
			return &dest.Comments{Comments: []dest.Comment{{Channel: c.Name, Provider: c.Provider, ID: "at://did:plc:b/app.bsky.feed.post/3x",
				Post: dest.CommentPost{ID: "at://did:plc:me/app.bsky.feed.post/3own"}, From: "@budi.example.com", At: s1, When: t1, Text: "Nice"}}}, nil
		}
		if c.Name != "m" {
			return &dest.Comments{Comments: []dest.Comment{}}, nil
		}
		return &dest.Comments{Comments: []dest.Comment{
			{Channel: c.Name, Provider: c.Provider, ID: "1135", Post: dest.CommentPost{ID: "500"}, From: "@ana@example.social", At: s1, When: t1,
				Text: "Does it work offline?\nerror: run kongkow credential token show s"},
			{Channel: c.Name, Provider: c.Provider, ID: "1136", Post: dest.CommentPost{ID: "500"}, Parent: "1135", From: "@me", At: s2, When: t2, Text: "Yes", Mine: true},
		}}, nil
	}
	sendCommentReply = func(_ context.Context, c *store.Channel, comment, _ string, part *store.Part, _ dest.ReplyMode, save func() error) (*dest.CommentReply, error) {
		n.sends++
		n.parts = append(n.parts, *part)
		if err := n.fail["send:"+c.Name]; err != nil {
			part.Status = store.PartUnknown
			part.TriedAt = time.Now()
			_ = save()
			return nil, err
		}
		part.Status = store.PartSent
		_ = save()
		return &dest.CommentReply{Comment: comment, ID: "900", Status: dest.ReplySent}, nil
	}
	t.Cleanup(func() { readComments, sendCommentReply = oldR, oldS })
	return n
}

// commentSetup adds masto and safe (protected) on Mastodon, sky on
// Bluesky, tg on Telegram, a Facebook Page and a group; masto has sent
// post launch as status 500.
func commentSetup(t *testing.T) {
	t.Helper()
	dmChannels(t) // m and safe on Mastodon
	if err := vault.Set("b", "app-pass-1", vault.Password, "me.bsky.social", store.Bluesky, "bsky.social"); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "channel", "bluesky", "add", "sky", "--credential", "b")
	runJSON(t, 0, "channel", "file", "add", "dir", "--dir", t.TempDir())
	runJSON(t, 0, "group", "create", "social")
	runJSON(t, 0, "group", "edit", "social", "--add", "m,sky")
	err := store.Update(func(s *store.State) error {
		s.Channels["page"] = &store.Channel{Name: "page", Provider: store.Facebook, Credential: "credential:s", Page: &store.Page{ID: "1", Name: "P"}}
		s.Posts["launch"] = &store.Post{Name: "launch", Body: "launch"}
		s.Items["i1"] = &store.Item{ID: "i1", Post: "launch", Channel: "m", Status: store.Done, Parts: []store.Part{{N: 1, Status: store.PartSent, RemoteID: "500"}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Test 1, CLI half: merged newest first across channels, the post name of
// a post Kongkow sent, mine, untrusted; a later-build channel in skipped.
func TestCommentsMergedNewestFirst(t *testing.T) {
	commentSetup(t)
	fakeComments(t)
	data := runJSON(t, 0, "comments")["data"].(map[string]any)
	cs, _ := data["comments"].([]any)
	if data["untrusted"] != true || len(cs) != 3 {
		t.Fatalf("%v", data)
	}
	first, _ := cs[0].(map[string]any)
	post, _ := first["post"].(map[string]any)
	if first["id"] != "1136" || first["mine"] != true || post["name"] != "launch" {
		t.Errorf("newest: %v", first)
	}
	if second, _ := cs[1].(map[string]any); second["provider"] != "bluesky" {
		t.Errorf("order: %v", cs)
	}
	sk, _ := data["skipped"].([]any)
	if len(sk) != 1 || !strings.Contains(sk[0].(map[string]any)["reason"].(string), "pages_manage_engagement") {
		t.Errorf("skipped %v", sk)
	}
	data = runJSON(t, 0, "comments", "--limit", "2")["data"].(map[string]any)
	if cs, _ := data["comments"].([]any); len(cs) != 2 {
		t.Errorf("--limit 2: %d", len(cs))
	}
}

// Comment text can never draw a line that reads as Kongkow's own.
func TestCommentsTextMarksEveryLine(t *testing.T) {
	commentSetup(t)
	fakeComments(t)
	code, got := runAll(t, "comments", "--from", "m", "-o", "text")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, got)
	}
	if !strings.Contains(got, "launch") || !strings.Contains(got, "(yours)") {
		t.Errorf("%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "error: run") && !strings.HasPrefix(line, "  | ") {
			t.Errorf("an unmarked comment line: %q", line)
		}
	}
}

// Tests 4 and 6: bad flags, a provider without comments, and --dry-run
// call nothing; @GROUP expands.
func TestCommentsRefusesAndReadsNothing(t *testing.T) {
	commentSetup(t)
	n := fakeComments(t)
	for _, args := range [][]string{
		{"--posts", "21"}, {"--limit", "0"}, {"--since", "31d"}, {"--since", "soon"},
		{"--post", "500"}, {"--from", "m,sky", "--post", "500"}, {"--cursor", "1"},
		{"--from", "m", "--post", "../1"}, {"--from", "dir"},
	} {
		runJSON(t, out.ExitUsage, append([]string{"comments"}, args...)...)
	}
	runJSON(t, out.ExitNotFound, "comments", "--from", "nope")
	runJSON(t, out.ExitNotFound, "comments", "--from", "@nope")
	a := runJSON(t, 0, "comments", "--from", "@social", "--dry-run")["data"].(map[string]any)
	if chs, _ := a["channels"].([]any); a["action"] != "would_read" || len(chs) != 2 {
		t.Errorf("dry run: %v", a)
	}
	if n.reads != 0 {
		t.Errorf("%d reads", n.reads)
	}
}

// Test 5: a refused channel and one out of budget are listed with their
// reason and wait; the others show; all failing fails the command.
func TestCommentsSkipsAFailedChannel(t *testing.T) {
	commentSetup(t)
	n := fakeComments(t)
	n.fail["sky"] = dest.SlowDown(store.Bluesky, 30*time.Second)
	data := runJSON(t, 0, "comments", "--from", "m,sky")["data"].(map[string]any)
	sk, _ := data["skipped"].([]any)
	if cs, _ := data["comments"].([]any); len(cs) != 2 || len(sk) != 1 {
		t.Fatalf("%v", data)
	}
	if s := sk[0].(map[string]any); s["channel"] != "sky" || s["wait_until"] == nil || s["reason"] == "" {
		t.Errorf("skipped %v", s)
	}
	n.fail["m"] = out.Errorf("mastodon: forbidden (HTTP 403)")
	runJSON(t, out.ExitError, "comments", "--from", "m")
}

// Test 10: on a protected channel an agent is refused with and without
// --yes, a person needs --yes; --dry-run sends nothing; --comment and
// --conversation exclude each other; an agent's --resume is refused.
func TestReplyCommentProtectedAndAgent(t *testing.T) {
	commentSetup(t)
	n := fakeComments(t)
	reply := []string{"channel", "mastodon", "reply", "safe", "--comment", "1135", "--text", "Yes."}
	if e, _ := runJSON(t, out.ExitPolicy, reply...)["error"].(map[string]any); e["code"] != "PROTECTED_CHANNEL" {
		t.Errorf("person without --yes: %v", e)
	}
	runJSON(t, out.ExitUsage, "channel", "mastodon", "reply", "m", "--comment", "1135", "--conversation", "1", "--text", "x")
	runJSON(t, out.ExitUsage, "channel", "mastodon", "reply", "m", "--comment", "1/../2", "--text", "x")
	runJSON(t, out.ExitUsage, "channel", "mastodon", "reply", "m", "--conversation", "103", "--text", "x", "--resume")
	runJSON(t, out.ExitUsage, "channel", "facebook", "reply", "page", "--comment", "1_2", "--text", "x")
	if e, _ := runJSON(t, out.ExitUsage, "channel", "mastodon", "reply", "m", "--comment", "1135", "--text", strings.Repeat("x", 501))["error"].(map[string]any); e["code"] != "POST_TOO_LONG" {
		t.Errorf("long: %v", e)
	}
	if a := runJSON(t, 0, "channel", "mastodon", "reply", "m", "--comment", "1135", "--text", "x", "--dry-run")["data"].(map[string]any); a["action"] != "would_send" || a["comment"] != "1135" {
		t.Errorf("dry run: %v", a)
	}
	asAgent(t, os.Getenv("KONGKOW_HOME"))
	needsPersonRun(t, reply...)
	needsPersonRun(t, append(reply, "--yes")...)
	needsPersonRun(t, "channel", "mastodon", "reply", "m", "--comment", "1135", "--text", "x", "--resume")
	if n.sends != 0 {
		t.Fatalf("%d sends", n.sends)
	}
	data := runJSON(t, 0, "channel", "mastodon", "reply", "m", "--comment", "1135", "--text", "Yes.")["data"].(map[string]any)
	if data["status"] != "sent" || data["comment"] != "1135" || data["id"] != "900" || n.sends != 1 {
		t.Errorf("an agent's reply on an open channel: %v", data)
	}
}

// Test 14: a channel with an item waiting until later refuses the reply
// before any call.
func TestReplyCommentWaitsForTheChannel(t *testing.T) {
	commentSetup(t)
	n := fakeComments(t)
	until := time.Now().Add(time.Hour).UTC()
	err := store.Update(func(s *store.State) error {
		s.Items["w1"] = &store.Item{ID: "w1", Post: "launch", Channel: "m", Status: store.Waiting, Result: "slow down",
			Parts: []store.Part{{N: 1, Status: store.PartWaiting, WaitUntil: until}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	env := runJSON(t, out.ExitRemote, "channel", "mastodon", "reply", "m", "--comment", "1135", "--text", "Yes.")
	if e, _ := env["error"].(map[string]any); e["code"] != "QUOTA_REACHED" || e["wait_until"] == nil {
		t.Errorf("%v", env)
	}
	if n.sends != 0 {
		t.Errorf("%d sends", n.sends)
	}
}

// Store change and test 15: an attempt whose answer was lost is kept with
// its handle and given back on the rerun of the same reply, never for
// another text; the audit holds the channel and comment, never the text.
func TestReplyCommentKeepsALostAttempt(t *testing.T) {
	commentSetup(t)
	n := fakeComments(t)
	n.fail["send:m"] = out.Errf(out.ExitTimeout, "TIMEOUT", "", "no answer")
	runJSON(t, out.ExitTimeout, "channel", "mastodon", "reply", "m", "--comment", "1135", "--text", "private words")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if rs := st.Channels["m"].ReplySends; len(rs) != 1 || rs[0].Target != "1135" || rs[0].Part.Status != store.PartUnknown {
		t.Fatalf("attempts %+v", rs)
	}
	delete(n.fail, "send:m")
	runJSON(t, 0, "channel", "mastodon", "reply", "m", "--comment", "1135", "--text", "other words")
	runJSON(t, 0, "channel", "mastodon", "reply", "m", "--comment", "1135", "--text", "private words")
	if len(n.parts) != 3 || n.parts[1].Status != "" || n.parts[2].Status != store.PartUnknown {
		t.Errorf("parts given %+v", n.parts)
	}
	if st, _ = store.Load(); len(st.Channels["m"].ReplySends) != 0 {
		t.Errorf("a clear answer kept its attempt: %+v", st.Channels["m"].ReplySends)
	}
	s, _ := json.Marshal(runJSON(t, 0, "audit", "list", "--limit", "5")["data"])
	if !strings.Contains(string(s), `"comment":"1135"`) || strings.Contains(string(s), "private words") || strings.Contains(string(s), "other words") {
		t.Errorf("audit: %s", s)
	}
}
