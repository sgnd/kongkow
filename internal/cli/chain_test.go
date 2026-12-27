package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// chainCall is one call of the stubbed chain sender.
type chainCall struct {
	channel string
	parts   []string
	state   []store.Part
	again   map[int]bool
	media   []string
}

// chainHome makes the post "essay" with a body of n sentences, a Mastodon
// channel toot and a Telegram channel tg, and stubs both senders: the
// chain sender sends every part, except that failAt fails part failAt
// with err.
type chainStub struct {
	calls  []chainCall
	single int
	failAt int
	err    error
}

func chainHome(t *testing.T, sentences int) *chainStub {
	t.Helper()
	setupJobs(t)
	setCred(t, "m", "MASTODON-TOKEN-123", store.Mastodon, "https://social.example")
	setCred(t, "tg", "1234567:TELEGRAMTOKENVALUE", store.Telegram)
	run(t, 0, "channel", "mastodon", "add", "toot", "--server", "https://social.example", "--credential", "m")
	run(t, 0, "channel", "telegram", "add", "tg", "--chat", "1", "--credential", "tg")
	run(t, 0, "post", "create", "essay", "--body", strings.TrimSpace(strings.Repeat("This sentence is here to fill a part of the chain. ", sentences)))
	stub := &chainStub{}
	oldChain, oldOne := publishChain, publish
	publishChain = func(_ context.Context, c *store.Channel, content dest.Content, parts []string, state []store.Part, again map[int]bool, _ string, save dest.SaveParts) (*dest.Result, error) {
		stub.calls = append(stub.calls, chainCall{c.Name, parts, append([]store.Part(nil), state...), again, content.Media})
		for i := range state {
			if state[i].Status == store.PartSent {
				continue
			}
			if i+1 == stub.failAt {
				state[i].Status, state[i].Error = store.PartFailed, "refused"
				if stub.err != nil && strings.Contains(stub.err.Error(), "TIMEOUT") {
					state[i].Status = store.PartUnknown
				}
				state[i].TriedAt = time.Now().UTC()
				_ = save(state)
				return nil, stub.err
			}
			state[i].Status, state[i].RemoteID = store.PartSent, fmt.Sprint(1000+i)
			state[i].URL = fmt.Sprintf("https://social.example/@me/%d", 1000+i)
			state[i].TriedAt = time.Now().UTC()
			if err := save(state); err != nil {
				return nil, err
			}
		}
		return &dest.Result{Channel: c.Name, Provider: c.Provider, URL: state[0].URL, Detail: "posted a chain"}, nil
	}
	publish = func(_ context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		stub.single++
		return &dest.Result{Channel: c.Name, Provider: c.Provider, URL: "https://social.example/@me/1", Detail: "posted"}, nil
	}
	t.Cleanup(func() { publishChain, publish = oldChain, oldOne })
	return stub
}

func chainItem(t *testing.T) *store.Item {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range st.Items {
		if it.Post == "essay" {
			return it
		}
	}
	t.Fatal("no item of essay")
	return nil
}

// Without --thread, nothing changes: a long post is POST_TOO_LONG, and the
// hint names --thread where the channel can take a chain.
func TestLongPostWithoutThreadNamesThread(t *testing.T) {
	stub := chainHome(t, 20)
	env := runJSON(t, out.ExitUsage, "post", "publish", "essay", "--to", "toot")
	e, _ := env["error"].(map[string]any)
	if e["code"] != "POST_TOO_LONG" || !strings.Contains(fmt.Sprint(e["hint"]), "--thread") {
		t.Fatalf("error %v", e)
	}
	if len(stub.calls) != 0 || stub.single != 0 {
		t.Fatal("something was sent")
	}
}

// --thread sends the parts in one chain and keeps them on the item.
func TestPublishThreadSendsAChain(t *testing.T) {
	stub := chainHome(t, 20)
	run(t, 0, "post", "publish", "essay", "--to", "toot", "--thread")
	if len(stub.calls) != 1 || len(stub.calls[0].parts) < 2 {
		t.Fatalf("calls %+v", stub.calls)
	}
	n := len(stub.calls[0].parts)
	if !strings.HasSuffix(stub.calls[0].parts[0], fmt.Sprintf(" 1/%d", n)) {
		t.Fatalf("part 1 %q", stub.calls[0].parts[0])
	}
	it := chainItem(t)
	if it.Status != store.Done || !it.Thread || len(it.Parts) != n || it.PartsDigest == "" || it.URL == "" {
		t.Fatalf("item %+v", it)
	}
	env := runJSON(t, 0, "post", "show", "essay")
	if !strings.Contains(fmt.Sprint(env["data"]), "1000") {
		t.Fatalf("post show %v", env["data"])
	}
}

// 14. A text that fits sends one post, with no counter.
func TestThreadThatFitsIsOnePost(t *testing.T) {
	stub := chainHome(t, 2)
	run(t, 0, "post", "publish", "essay", "--to", "toot", "--thread")
	if len(stub.calls) != 0 || stub.single != 1 {
		t.Fatalf("chain calls %d, single %d", len(stub.calls), stub.single)
	}
}

// 13. --thread on a Telegram channel is USAGE, and nothing is sent to any
// channel.
func TestThreadOnTelegramIsUsage(t *testing.T) {
	stub := chainHome(t, 20)
	env := runJSON(t, out.ExitUsage, "post", "publish", "essay", "--to", "toot,tg", "--thread")
	if errorCode(env) != "USAGE" || !strings.Contains(fmt.Sprint(env["error"]), "no reply chain") {
		t.Fatalf("error %v", env["error"])
	}
	if len(stub.calls) != 0 || stub.single != 0 {
		t.Fatal("something was sent")
	}
}

// --break and --no-counter need --thread; --break is checked.
func TestThreadFlagsNeedThread(t *testing.T) {
	chainHome(t, 20)
	run(t, out.ExitUsage, "post", "publish", "essay", "--to", "toot", "--break", "---")
	run(t, out.ExitUsage, "post", "publish", "essay", "--to", "toot", "--no-counter")
	run(t, out.ExitUsage, "post", "publish", "essay", "--to", "toot", "--thread", "--break", strings.Repeat("x", 33))
	run(t, out.ExitUsage, "post", "publish", "essay", "--to", "toot", "--thread", "--break", "a\nb")
}

// A dry run shows the parts and sends nothing.
func TestThreadDryRunShowsParts(t *testing.T) {
	stub := chainHome(t, 20)
	env := runJSON(t, 0, "post", "publish", "essay", "--to", "toot", "--thread", "--dry-run")
	rows := env["data"].(map[string]any)["results"].([]any)
	parts, _ := rows[0].(map[string]any)["parts"].([]any)
	if len(parts) < 2 || len(stub.calls) != 0 {
		t.Fatalf("rows %v", rows)
	}
}

// 9 and 11: a chain stopped at part 3 is failed; a person's --resume goes
// on at part 3 with the parts that went out.
func TestResumeGoesOnFromTheFirstPartNotSent(t *testing.T) {
	stub := chainHome(t, 40)
	stub.failAt, stub.err = 3, out.Errf(out.ExitRemote, "REMOTE_REFUSED", "", "could not send part 3")
	run(t, out.ExitRemote, "post", "publish", "essay", "--to", "toot", "--thread")
	it := chainItem(t)
	if it.Status != store.Failed || it.Parts[1].Status != store.PartSent || it.Parts[2].Status != store.PartFailed {
		t.Fatalf("item %+v", it)
	}
	// the scheduler does not touch a failed chain
	run(t, 0, "schedule", "start", "--once")
	if len(stub.calls) != 1 {
		t.Fatalf("the scheduler sent: %d calls", len(stub.calls))
	}
	stub.failAt = 0
	run(t, 0, "post", "publish", "essay", "--to", "toot", "--resume")
	if len(stub.calls) != 2 || stub.calls[1].state[1].Status != store.PartSent || stub.calls[1].state[2].Status != store.PartFailed {
		t.Fatalf("resume call %+v", stub.calls[1:])
	}
	if it := chainItem(t); it.Status != store.Done {
		t.Fatalf("after resume %+v", it)
	}
	// nothing left to resume
	run(t, out.ExitUsage, "post", "publish", "essay", "--to", "toot", "--resume")
}

// 11. An edited post is CONFIRM_REQUIRED; an agent's --resume is
// NEEDS_PERSON.
func TestResumeRefusesAChangedPostAndAnAgent(t *testing.T) {
	stub := chainHome(t, 40)
	stub.failAt, stub.err = 2, out.Errf(out.ExitRemote, "REMOTE_REFUSED", "", "could not send part 2")
	run(t, out.ExitRemote, "post", "publish", "essay", "--to", "toot", "--thread")
	run(t, 0, "post", "edit", "essay", "--body", strings.Repeat("Another text that is long enough to split. ", 40))
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "essay", "--to", "toot", "--resume", "--yes"); errorCode(env) != "CONFIRM_REQUIRED" {
		t.Fatalf("changed: %v", env["error"])
	}
	asAgent(t, store.Home())
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "essay", "--to", "toot", "--resume"); errorCode(env) != "NEEDS_PERSON" {
		t.Fatalf("agent: %v", env["error"])
	}
	if len(stub.calls) != 1 {
		t.Fatalf("%d calls", len(stub.calls))
	}
}

// 11. An unknown Mastodon part is sent again with its key within the
// hour; past it, --resume needs a person's --yes.
func TestResumeOfAnUnknownPart(t *testing.T) {
	stub := chainHome(t, 40)
	stub.failAt, stub.err = 2, out.Errf(out.ExitTimeout, "TIMEOUT", "", "could not send part 2: TIMEOUT")
	run(t, out.ExitTimeout, "post", "publish", "essay", "--to", "toot", "--thread")
	if it := chainItem(t); it.Parts[1].Status != store.PartUnknown {
		t.Fatalf("part 2 %+v", it.Parts[1])
	}
	// older than the hour Mastodon keeps a key
	if err := store.Update(func(s *store.State) error {
		for _, it := range s.Items {
			it.Parts[1].TriedAt = time.Now().Add(-2 * time.Hour)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stub.failAt = 0
	if env := runJSON(t, out.ExitPolicy, "post", "publish", "essay", "--to", "toot", "--resume"); errorCode(env) != "CONFIRM_REQUIRED" {
		t.Fatalf("past the window: %v", env["error"])
	}
	run(t, 0, "post", "publish", "essay", "--to", "toot", "--resume", "--yes")
	if c := stub.calls[len(stub.calls)-1]; !c.again[2] {
		t.Fatalf("part 2 not marked again: %+v", c.again)
	}
}

// A scheduled chain keeps thread, no_counter and break, and the scheduler
// sends it as a chain.
func TestScheduledChainIsSentAsAChain(t *testing.T) {
	stub := chainHome(t, 20)
	run(t, 0, "post", "publish", "essay", "--to", "toot", "--thread", "--no-counter", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
	it := chainItem(t)
	if !it.Thread || !it.NoCounter {
		t.Fatalf("item %+v", it)
	}
	if err := store.Update(func(s *store.State) error {
		s.Items[it.ID].At = time.Now().Add(-time.Minute)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider, Detail: "ok"}, nil
	})
	run(t, 0, "schedule", "start", "--once")
	if len(stub.calls) != 1 || strings.Contains(stub.calls[0].parts[0], "1/") {
		t.Fatalf("calls %+v", stub.calls)
	}
	if it := chainItem(t); it.Status != store.Done {
		t.Fatalf("item %+v", it)
	}
}

// channel threads test names the permission a chain needs when the token
// lacks it.
func TestThreadsTestNamesTheReplyPermission(t *testing.T) {
	r := testRow{Channel: "th", Provider: store.Threads, OK: true, Scopes: []string{"threads_basic", "threads_content_publish"}}
	var w out.Lines
	r.Text(&w)
	if !strings.Contains(w.String(), "thread chains: need threads_manage_replies") {
		t.Fatalf("text %q", w.String())
	}
	r.Scopes = append(r.Scopes, "threads_manage_replies")
	w = out.Lines{}
	r.Text(&w)
	if strings.Contains(w.String(), "thread chains") {
		t.Fatalf("text %q", w.String())
	}
}

// post show names each part of a stopped chain, with the resume hint.
func TestPostShowNamesTheParts(t *testing.T) {
	var w out.Lines
	chainLines(&w, "essay", chainView{Channel: "toot", Provider: store.Mastodon, Status: store.Failed, Parts: []store.Part{
		{N: 1, Status: store.PartSent, URL: "https://social.example/@me/1135"},
		{N: 2, Status: store.PartUnknown},
		{N: 3, Status: store.PartNotSent},
	}})
	got := w.String()
	for _, want := range []string{"part 1  sent  https://social.example/@me/1135", "part 2  unknown", "look at the link of part 1", "part 3  not sent", "--resume"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}
