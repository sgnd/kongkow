package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// checkStub answers every check with its outcome and counts the checks.
type checkStub struct {
	chk   *dest.Checked
	calls int
	parts []store.Part
}

// stubCheck replaces the check of a lost answer: no test reads a network.
func stubCheck(t *testing.T, chk *dest.Checked) *checkStub {
	t.Helper()
	s := &checkStub{chk: chk}
	old := checkSend
	checkSend = func(_ context.Context, _ *store.Channel, _ dest.Content, p store.Part) (*dest.Checked, error) {
		s.calls++
		s.parts = append(s.parts, p)
		return s.chk, nil
	}
	t.Cleanup(func() { checkSend = old })
	return s
}

// lostStub is a stubbed single send: the first lose sends lose their
// answer (TIMEOUT); every send is kept.
type lostStub struct {
	sent []dest.Content
	lose int
}

// lostHome makes the post n1, a Mastodon channel toot, a Telegram channel
// tg and a Threads channel th, and stubs the single send.
func lostHome(t *testing.T) *lostStub {
	t.Helper()
	threadsHome(t)
	setCred(t, "m", "MASTODON-TOKEN-123", store.Mastodon, "https://social.example")
	setCred(t, "tg", "1234567:TELEGRAMTOKENVALUE", store.Telegram)
	run(t, 0, "channel", "mastodon", "add", "toot", "--server", "https://social.example", "--credential", "m")
	run(t, 0, "channel", "telegram", "add", "tg", "--chat", "1", "--credential", "tg")
	stubQuota(t, 0, 250)
	s := &lostStub{}
	old := publish
	publish = func(_ context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		s.sent = append(s.sent, content)
		if len(s.sent) <= s.lose {
			return nil, out.Errf(out.ExitTimeout, "TIMEOUT", "", "%s: no answer to the post", c.Provider)
		}
		return &dest.Result{Channel: c.Name, Provider: c.Provider, URL: "https://social.example/@me/9", Detail: "posted", RemoteID: "9"}, nil
	}
	t.Cleanup(func() { publish = old })
	return s
}

// itemsOf is the items of post n1 on channel, oldest first.
func itemsOf(t *testing.T, channel string) []*store.Item {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var is []*store.Item
	for _, it := range st.SortedItems() {
		if it.Post == "n1" && it.Channel == channel {
			is = append(is, it)
		}
	}
	return is
}

// 1 and 11. A lost answer leaves the one part unknown with its handle; a
// plain publish of the same post checks first, and a post found live is
// not sent again. A changed post is CONFIRM_REQUIRED and sends nothing.
func TestPlainPublishChecksALostSendFirst(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	is := itemsOf(t, "toot")
	if len(is) != 1 || len(is[0].Parts) != 1 || len(s.sent) != 1 {
		t.Fatalf("items %+v, %d sends", is, len(s.sent))
	}
	p := is[0].Parts[0]
	if p.Status != store.PartUnknown || p.Key == "" || p.SentDigest == "" || p.HandleAt.IsZero() || p.FirstTriedAt.IsZero() {
		t.Fatalf("part %+v", p)
	}
	if s.sent[0].Link == nil || s.sent[0].Link.Key != p.Key {
		t.Fatalf("the send did not carry the saved key: %+v", s.sent[0].Link)
	}
	chk := stubCheck(t, &dest.Checked{Outcome: dest.Found, RemoteID: "77", URL: "https://social.example/@me/77"})
	env := runJSON(t, 0, "post", "publish", "n1", "--to", "toot")
	rows := env["data"].(map[string]any)["results"].([]any)
	if r := rows[0].(map[string]any); r["check"] != "found" || r["status"] != store.Done {
		t.Fatalf("row %v", r)
	}
	if chk.calls != 1 || len(s.sent) != 1 {
		t.Fatalf("%d checks, %d sends", chk.calls, len(s.sent))
	}
	is = itemsOf(t, "toot")
	if len(is) != 1 || is[0].Status != store.Done || is[0].Parts[0].RemoteID != "77" || is[0].Parts[0].Check != "found" {
		t.Fatalf("items %+v", is[0])
	}

	// a changed post after a lost answer
	s.lose = 2
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	run(t, 0, "post", "edit", "n1", "--body", "another text")
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "n1", "--to", "toot"); errorCode(env) != "CONFIRM_REQUIRED" {
		t.Fatalf("changed post: %v", env["error"])
	}
	if len(s.sent) != 2 || chk.calls != 1 {
		t.Fatalf("%d sends, %d checks", len(s.sent), chk.calls)
	}
}

// 10 and 12. A lookup that finds nothing: a plain publish and the
// scheduler send nothing, an agent's --resume is NEEDS_PERSON, and a
// person's --resume sends it on the same item.
func TestLookupAbsentNeedsAPersonsResume(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	chk := stubCheck(t, &dest.Checked{Outcome: dest.AbsentByLookup, Why: "no post with this text"})
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "n1", "--to", "toot"); errorCode(env) != "CONFIRM_REQUIRED" ||
		!strings.Contains(env["error"].(map[string]any)["hint"].(string), "--resume") {
		t.Fatalf("plain publish: %v", env["error"])
	}
	backdate(t, "toot", 3*time.Minute)
	run(t, 0, "schedule", "start", "--once")
	if len(s.sent) != 1 {
		t.Fatalf("%d sends after the scheduler", len(s.sent))
	}
	asAgent(t, store.Home())
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "n1", "--to", "toot", "--resume"); errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("agent: %v", env["error"])
	}
	agentVars = nil // a person again
	run(t, 0, "post", "publish", "n1", "--to", "toot", "--resume")
	is := itemsOf(t, "toot")
	if len(s.sent) != 2 || len(is) != 1 || is[0].Status != store.Done || chk.calls < 2 {
		t.Fatalf("%d sends, items %+v, %d checks", len(s.sent), is, chk.calls)
	}
	if s.sent[1].Link.Key != s.sent[0].Link.Key {
		t.Fatalf("the resend took a new key: %q, %q", s.sent[0].Link.Key, s.sent[1].Link.Key)
	}
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "toot", "--resume")
}

// backdate moves the last try of every part on channel back by d.
func backdate(t *testing.T, channel string, d time.Duration) {
	t.Helper()
	if err := store.Update(func(s *store.State) error {
		for _, it := range s.Items {
			if it.Channel != channel {
				continue
			}
			for i := range it.Parts {
				it.Parts[i].TriedAt = it.Parts[i].TriedAt.Add(-d)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// 8. Telegram: the check makes no request and cannot tell; a person's
// --resume --yes sends once.
func TestTelegramLostAnswerNeedsYes(t *testing.T) {
	s := lostHome(t)
	checkSend = func(ctx context.Context, c *store.Channel, content dest.Content, p store.Part) (*dest.Checked, error) {
		return dest.Check(ctx, c, content, p, nil) // a resolver call would panic: no request
	}
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "tg")
	env := runJSON(t, out.ExitPolicy, "post", "publish", "n1", "--to", "tg")
	if errorCode(env) != "CONFIRM_REQUIRED" || !strings.Contains(env["error"].(map[string]any)["hint"].(string), "look at the chat") {
		t.Fatalf("plain: %v", env["error"])
	}
	run(t, out.ExitPolicy, "post", "publish", "n1", "--to", "tg", "--resume")
	run(t, 0, "post", "publish", "n1", "--to", "tg", "--resume", "--yes")
	if len(s.sent) != 2 {
		t.Fatalf("%d sends", len(s.sent))
	}
}

// 17. Threads: an unknown send inside 24 hours is published again only
// with a person's --yes, and then with its saved container.
func TestThreadsLostAnswerGate(t *testing.T) {
	s := lostHome(t)
	old := publish
	publish = func(ctx context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		if content.Prepared != nil && len(s.sent) == 0 {
			content.Prepared("90123")
		}
		return old(ctx, c, content)
	}
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "th")
	chk := stubCheck(t, &dest.Checked{Outcome: dest.AbsentByHandle, Why: "the container is younger than 24 hours"})
	run(t, out.ExitPolicy, "post", "publish", "n1", "--to", "th")
	run(t, out.ExitPolicy, "post", "publish", "n1", "--to", "th", "--resume")
	if len(s.sent) != 1 || chk.calls != 2 {
		t.Fatalf("%d sends, %d checks", len(s.sent), chk.calls)
	}
	run(t, 0, "post", "publish", "n1", "--to", "th", "--resume", "--yes")
	if len(s.sent) != 2 || s.sent[1].Resume != "90123" {
		t.Fatalf("sends %+v", s.sent)
	}
}

// 20. A new item that takes over an unknown send holds its key and both
// times; the old item holds none of them.
func TestANewItemTakesOverTheHandle(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	before := itemsOf(t, "toot")[0].Parts[0]
	stubCheck(t, &dest.Checked{Outcome: dest.AbsentByHandle, Why: "within the hour"})
	run(t, 0, "post", "publish", "n1", "--to", "toot")
	is := itemsOf(t, "toot")
	if len(is) != 2 {
		t.Fatalf("%d items", len(is))
	}
	var oldIt, newIt *store.Item
	for _, it := range is {
		if it.Status == store.Done {
			newIt = it
		} else {
			oldIt = it
		}
	}
	if newIt == nil || oldIt == nil {
		t.Fatalf("items %+v", is)
	}
	np, op := newIt.Parts[0], oldIt.Parts[0]
	if np.Key != before.Key || !np.FirstTriedAt.Equal(before.FirstTriedAt) || !np.HandleAt.Equal(before.HandleAt) {
		t.Fatalf("new part %+v, before %+v", np, before)
	}
	if op.Key != "" || op.RKey != "" || op.Path != "" || op.Ref != "" || !op.FirstTriedAt.IsZero() || !op.HandleAt.IsZero() {
		t.Fatalf("old part keeps a handle: %+v", op)
	}
	if s.sent[1].Link.Key != before.Key {
		t.Fatalf("resend key %q", s.sent[1].Link.Key)
	}
}

// 15. The scheduler checks an unknown send once, about 2 minutes after
// it, and ends it done when found; it never sends.
func TestTheSchedulerChecksALostSendOnce(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	chk := stubCheck(t, &dest.Checked{Outcome: dest.AbsentByHandle, Why: "within the hour"})
	run(t, 0, "schedule", "start", "--once")
	if chk.calls != 0 {
		t.Fatal("checked before 2 minutes")
	}
	backdate(t, "toot", 3*time.Minute)
	run(t, 0, "schedule", "start", "--once")
	run(t, 0, "schedule", "start", "--once")
	if chk.calls != 1 || len(s.sent) != 1 {
		t.Fatalf("%d checks, %d sends", chk.calls, len(s.sent))
	}
	if it := itemsOf(t, "toot")[0]; it.Status != store.Failed || it.Parts[0].Check != "absent_by_handle" {
		t.Fatalf("item %+v", it)
	}

	// found: done
	s.lose = 2
	run(t, 0, "post", "edit", "n1", "--body", "second text")
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot", "--yes")
	backdate(t, "toot", 3*time.Minute)
	chk.chk = &dest.Checked{Outcome: dest.Found, RemoteID: "88", URL: "https://social.example/@me/88"}
	run(t, 0, "schedule", "start", "--once")
	done := 0
	for _, it := range itemsOf(t, "toot") {
		if it.Status == store.Done && it.URL == "https://social.example/@me/88" {
			done++
		}
	}
	if done != 1 || len(s.sent) != 2 {
		t.Fatalf("%d found, %d sends", done, len(s.sent))
	}
}

// 13. A chain: an unknown part 3 past the hour is looked up, found, and
// the chain goes on at part 4 with part 3 as the parent.
func TestAChainGoesOnAfterAFoundPart(t *testing.T) {
	stub := chainHome(t, 60)
	stub.failAt, stub.err = 3, out.Errf(out.ExitTimeout, "TIMEOUT", "", "could not send part 3: TIMEOUT")
	run(t, out.ExitTimeout, "post", "publish", "essay", "--to", "toot", "--thread")
	if err := store.Update(func(s *store.State) error {
		for _, it := range s.Items {
			it.Parts[2].TriedAt = time.Now().Add(-2 * time.Hour)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	chk := stubCheck(t, &dest.Checked{Outcome: dest.Found, RemoteID: "3003", URL: "https://social.example/@me/3003"})
	stub.failAt = 0
	run(t, 0, "post", "publish", "essay", "--to", "toot", "--resume")
	c := stub.calls[len(stub.calls)-1]
	if chk.calls != 1 || c.state[2].Status != store.PartSent || c.state[2].RemoteID != "3003" || c.again[3] {
		t.Fatalf("checks %d, state %+v, again %v", chk.calls, c.state[2], c.again)
	}
	if it := chainItem(t); it.Status != store.Done {
		t.Fatalf("item %+v", it)
	}
}

// The scheduler checks nothing for a post that changed after the send:
// its new text is not what went out.
func TestTheSchedulerSkipsAChangedPost(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	run(t, 0, "post", "edit", "n1", "--body", "another text")
	backdate(t, "toot", 3*time.Minute)
	chk := stubCheck(t, &dest.Checked{Outcome: dest.Found, RemoteID: "1"})
	run(t, 0, "schedule", "start", "--once")
	if chk.calls != 0 {
		t.Fatalf("%d checks of a changed post", chk.calls)
	}
}

// After a person sends a changed post with --yes, the earlier unknown send
// no longer blocks the next publish of the changed text.
func TestASupersededSendNoLongerBlocks(t *testing.T) {
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	run(t, 0, "post", "edit", "n1", "--body", "another text")
	run(t, out.ExitPolicy, "post", "publish", "n1", "--to", "toot")
	run(t, 0, "post", "publish", "n1", "--to", "toot", "--yes")
	run(t, 0, "post", "publish", "n1", "--to", "toot")
	if len(s.sent) != 3 {
		t.Fatalf("%d sends", len(s.sent))
	}
	if p := itemsOf(t, "toot")[0].Parts[0]; p.Check != "superseded" {
		t.Fatalf("old part %+v", p)
	}
}

// A person's --yes that sends a changed post after a lost answer says
// what it decided: the text sent before may be live too.
func TestAYesForAChangedPostSaysTheOldOneMayBeLive(t *testing.T) {
	const want = "had no answer and may be live too"
	s := lostHome(t)
	s.lose = 1
	run(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot")
	run(t, 0, "post", "edit", "n1", "--body", "another text")
	row := firstRow(t, runJSON(t, 0, "post", "publish", "n1", "--to", "toot", "--yes"))
	if w, _ := row["warning"].(string); row["status"] != store.Done || !strings.Contains(w, want) {
		t.Fatalf("row %v", row)
	}
	row = firstRow(t, runJSON(t, 0, "post", "publish", "n1", "--to", "toot", "--yes"))
	if w, _ := row["warning"].(string); strings.Contains(w, want) {
		t.Fatalf("nothing was replaced: %v", row)
	}
	if len(s.sent) != 3 {
		t.Fatalf("%d sends", len(s.sent))
	}
}

// The same holds when the replacing send fails: a single channel shows no
// result row, so the error's hint says it, before the hint it had.
func TestAFailedReplacementSaysTheOldOneMayBeLive(t *testing.T) {
	const want = "had no answer and may be live too"
	s := lostHome(t)
	s.lose = 2
	plain := errOf(runJSON(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot"))
	run(t, 0, "post", "edit", "n1", "--body", "another text")
	e := errOf(runJSON(t, out.ExitTimeout, "post", "publish", "n1", "--to", "toot", "--yes"))
	old, _ := plain["hint"].(string)
	if hint, _ := e["hint"].(string); e["code"] != "TIMEOUT" || !strings.Contains(hint, want) || !strings.HasSuffix(hint, "; "+old) {
		t.Fatalf("error %v, the plain hint %q", e, old)
	}
	if strings.Contains(old, want) || len(s.sent) != 2 {
		t.Fatalf("hint %q, %d sends", old, len(s.sent))
	}
}
