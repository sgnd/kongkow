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

// slowStub is a stubbed single send: the first slow sends are refused
// with a slow-down of wait (0: the backoff); every send is kept.
type slowStub struct {
	sent []string // the channel of each send
	slow int
	wait time.Duration
}

// slowHome makes the post n1, the file channel f1, Mastodon channels toot
// and toot2 on one credential, a Telegram channel tg, and stubs the
// single send and the credential test: no test reads a network.
func slowHome(t *testing.T) *slowStub {
	t.Helper()
	setupJobs(t)
	setCred(t, "m", "MASTODON-TOKEN-123", store.Mastodon, "https://social.example")
	setCred(t, "tg", "1234567:TELEGRAMTOKENVALUE", store.Telegram)
	run(t, 0, "channel", "mastodon", "add", "toot", "--server", "https://social.example", "--credential", "m")
	run(t, 0, "channel", "mastodon", "add", "toot2", "--server", "https://social.example", "--credential", "m")
	run(t, 0, "channel", "telegram", "add", "tg", "--chat", "1", "--credential", "tg")
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider}, nil
	})
	s := &slowStub{wait: 37 * time.Second}
	old := publish
	publish = func(_ context.Context, c *store.Channel, _ dest.Content) (*dest.Result, error) {
		s.sent = append(s.sent, c.Name)
		if s.slow > 0 {
			s.slow--
			return nil, dest.SlowDown(c.Provider, s.wait)
		}
		return &dest.Result{Channel: c.Name, Provider: c.Provider, URL: "https://social.example/@me/9", Detail: "posted", RemoteID: "9"}, nil
	}
	t.Cleanup(func() { publish = old })
	return s
}

// itemOn is the newest item of post n1 on channel.
func itemOn(t *testing.T, channel string) *store.Item {
	t.Helper()
	is := itemsOf(t, channel)
	if len(is) == 0 {
		t.Fatalf("no item on %s", channel)
	}
	return is[len(is)-1]
}

// passWait moves the wait of item id into the past, as if its time came.
func passWait(t *testing.T, id string) {
	t.Helper()
	if err := store.Update(func(s *store.State) error {
		it := s.Items[id]
		for i := range it.Parts {
			if !it.Parts[i].WaitUntil.IsZero() {
				it.Parts[i].WaitUntil = time.Now().Add(-time.Second).UTC()
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// errOf is the error object of env.
func errOf(env map[string]any) map[string]any {
	e, _ := env["error"].(map[string]any)
	return e
}

// 1 and 17. A slow-down leaves the item waiting with its time and
// reason: QUOTA_REACHED, exit 5, wait_until in the JSON error, one send.
// schedule list --status waiting and post show name it; no token shows.
func TestASlowDownLeavesTheItemWaiting(t *testing.T) {
	s := slowHome(t)
	s.slow = 1
	env := runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
	e := errOf(env)
	if e["code"] != "QUOTA_REACHED" || e["wait_until"] == nil || len(s.sent) != 1 {
		t.Fatalf("error %v, %d sends", e, len(s.sent))
	}
	if !strings.Contains(e["message"].(string), "Telegram asked to wait 37 seconds") || !strings.Contains(e["hint"].(string), "schedule retry") {
		t.Fatalf("error %v", e)
	}
	it := itemOn(t, "tg")
	p := it.Parts[0]
	if it.Status != store.Waiting || p.Status != store.PartWaiting || p.Waits != 1 || p.WaitUntil.IsZero() || it.Result != "Telegram asked to wait 37 seconds" {
		t.Fatalf("item %+v part %+v", it, p)
	}
	if d := time.Until(p.WaitUntil); d < 35*time.Second || d > 43*time.Second {
		t.Fatalf("wait_until in %s", d)
	}
	list := runJSON(t, 0, "schedule", "list", "--status", "waiting")
	items, _ := list["data"].(map[string]any)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list %v", list)
	}
	code, text, _ := runBoth(t, "post", "show", "n1", "-o", "text")
	if code != 0 {
		t.Fatalf("post show exit %d", code)
	}
	if !strings.Contains(text, "wait    until") || !strings.Contains(text, "schedule retry "+it.ID) || strings.Contains(text, "TELEGRAMTOKENVALUE") {
		t.Fatalf("post show:\n%s", text)
	}
}

// 8. schedule retry: too early is QUOTA_REACHED and sends nothing; after
// the time it sends once.
func TestRetryWaitsForItsTime(t *testing.T) {
	s := slowHome(t)
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
	id := itemOn(t, "tg").ID
	env := runJSON(t, out.ExitRemote, "schedule", "retry", id)
	if e := errOf(env); e["code"] != "QUOTA_REACHED" || e["wait_until"] == nil || !strings.Contains(e["hint"].(string), "after") || len(s.sent) != 1 {
		t.Fatalf("too early: %v, %d sends", e, len(s.sent))
	}
	if itemOn(t, "tg").Status != store.Waiting {
		t.Fatal("the item no longer waits")
	}
	passWait(t, id)
	run(t, 0, "schedule", "retry", id)
	it := itemOn(t, "tg")
	if len(s.sent) != 2 || it.Status != store.Done || it.Parts[0].Waits != 0 || !it.Parts[0].WaitUntil.IsZero() {
		t.Fatalf("%d sends, item %+v", len(s.sent), it)
	}
}

// 8. schedule retry takes a waiting item only: every other state is
// SCHEDULE_NOT_PENDING, an unknown send CONFIRM_REQUIRED; none sends.
func TestRetryTakesAWaitingItemOnly(t *testing.T) {
	s := slowHome(t)
	run(t, 0, "post", "publish", "n1", "--to", "tg")
	done := itemOn(t, "tg").ID
	set := func(status string, part store.Part) {
		t.Helper()
		if err := store.Update(func(st *store.State) error {
			it := st.Items[done]
			it.Status, it.Parts = status, []store.Part{part}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		status string
		part   store.Part
		code   string
	}{
		{store.Done, store.Part{N: 1, Status: store.PartSent}, "SCHEDULE_NOT_PENDING"},
		{store.Pending, store.Part{N: 1, Status: store.PartNotSent}, "SCHEDULE_NOT_PENDING"},
		{store.Cancelled, store.Part{N: 1, Status: store.PartNotSent}, "SCHEDULE_NOT_PENDING"},
		{store.Running, store.Part{N: 1, Status: store.PartSending}, "SCHEDULE_NOT_PENDING"},
		{store.Failed, store.Part{N: 1, Status: store.PartFailed}, "SCHEDULE_NOT_PENDING"},
		{store.Failed, store.Part{N: 1, Status: store.PartFailed, Waits: 4}, "SCHEDULE_NOT_PENDING"},
		{store.Failed, store.Part{N: 1, Status: store.PartNotSent}, "SCHEDULE_NOT_PENDING"},
		{store.Failed, store.Part{N: 1, Status: store.PartUnknown, Waits: 5}, "CONFIRM_REQUIRED"},
	} {
		set(c.status, c.part)
		want := out.ExitConflict
		if c.code == "CONFIRM_REQUIRED" {
			want = out.ExitPolicy
		}
		env := runJSON(t, want, "schedule", "retry", done)
		if errorCode(env) != c.code {
			t.Fatalf("%s %+v: got %v", c.status, c.part, env["error"])
		}
	}
	if len(s.sent) != 1 {
		t.Fatalf("%d sends", len(s.sent))
	}
	run(t, out.ExitNotFound, "schedule", "retry", "sch_nothere")
}

// 7. The 5th slow-down in a row fails the item; an agent's retry gets
// NEEDS_PERSON; a person's retry grants 5 more.
func TestTheFifthSlowDownFailsTheItem(t *testing.T) {
	s := slowHome(t)
	s.slow = 99
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
	id := itemOn(t, "tg").ID
	for i := 2; i <= dest.WaitsCap; i++ {
		passWait(t, id)
		run(t, out.ExitRemote, "schedule", "retry", id)
	}
	it := itemOn(t, "tg")
	if it.Status != store.Failed || it.Parts[0].Status != store.PartFailed || it.Parts[0].Waits != dest.WaitsCap || len(s.sent) != dest.WaitsCap {
		t.Fatalf("item %+v part %+v, %d sends", it, it.Parts[0], len(s.sent))
	}
	asAgent(t, store.Home())
	needsPersonRun(t, "schedule", "retry", id)
	agentVars = nil
	s.slow = 0
	run(t, 0, "schedule", "retry", id)
	if it := itemOn(t, "tg"); it.Status != store.Done || len(s.sent) != dest.WaitsCap+1 {
		t.Fatalf("item %+v, %d sends", it, len(s.sent))
	}
}

// 10. A post changed since the send waited is CONFIRM_REQUIRED.
func TestRetryRefusesAChangedPost(t *testing.T) {
	s := slowHome(t)
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
	id := itemOn(t, "tg").ID
	passWait(t, id)
	run(t, 0, "post", "edit", "n1", "--body", "changed")
	if env := runJSON(t, out.ExitPolicy, "schedule", "retry", id); errorCode(env) != "CONFIRM_REQUIRED" || len(s.sent) != 1 {
		t.Fatalf("%v, %d sends", env["error"], len(s.sent))
	}
}

// 9 and 19. A protected channel: a person's send-now keeps the yes on
// its item; a retry by an agent is refused, a person needs --yes, a post
// changed after the yes is refused; the scheduler sends it after its
// time without PROTECTED_CHANNEL.
func TestAWaitingItemOfAProtectedChannel(t *testing.T) {
	s := slowHome(t)
	run(t, 0, "channel", "telegram", "edit", "tg", "--protected", "--yes")
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg", "--yes")
	it := itemOn(t, "tg")
	if it.Status != store.Waiting || it.Approved == "" {
		t.Fatalf("item %+v", it)
	}
	passWait(t, it.ID)
	if env := runJSON(t, out.ExitPolicy, "schedule", "retry", it.ID); errorCode(env) != "PROTECTED_CHANNEL" {
		t.Fatalf("no --yes: %v", env["error"])
	}
	asAgent(t, store.Home())
	needsPersonRun(t, "schedule", "retry", it.ID, "--yes")
	agentVars = nil
	run(t, 0, "schedule", "start", "--once")
	if got := itemOn(t, "tg"); got.Status != store.Done || len(s.sent) != 2 {
		t.Fatalf("scheduler: item %+v, %d sends", got, len(s.sent))
	}

	// a post changed after the yes
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg", "--yes")
	it = itemOn(t, "tg")
	passWait(t, it.ID)
	if err := store.Update(func(st *store.State) error {
		st.Items[it.ID].Approved = "sha256:another"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if env := runJSON(t, out.ExitPolicy, "schedule", "retry", it.ID, "--yes"); errorCode(env) != "PROTECTED_CHANNEL" || len(s.sent) != 3 {
		t.Fatalf("changed after the yes: %v, %d sends", env["error"], len(s.sent))
	}
}

// 11. The scheduler sends a waiting item in the first round after its
// time, not before.
func TestTheSchedulerSendsAWaitingItemAtItsTime(t *testing.T) {
	s := slowHome(t)
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
	id := itemOn(t, "tg").ID
	run(t, 0, "schedule", "start", "--once")
	if len(s.sent) != 1 || itemOn(t, "tg").Status != store.Waiting {
		t.Fatalf("sent before its time: %d sends", len(s.sent))
	}
	passWait(t, id)
	run(t, 0, "schedule", "start", "--once")
	if len(s.sent) != 2 || itemOn(t, "tg").Status != store.Done {
		t.Fatalf("%d sends, item %+v", len(s.sent), itemOn(t, "tg"))
	}
	// claimed once: a second round sends nothing more
	run(t, 0, "schedule", "start", "--once")
	if len(s.sent) != 2 {
		t.Fatalf("%d sends", len(s.sent))
	}
}

// 12 and 20. While an item of toot waits, a due item of toot and of
// toot2 (same credential) stays pending, and a new publish to them is
// QUOTA_REACHED; f1 (no credential) is not held. In the round the wait
// passes, the waiting item goes; the held items go the round after.
func TestAWaitHoldsTheChannelAndItsCredential(t *testing.T) {
	s := slowHome(t)
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "toot")
	waiting := itemOn(t, "toot").ID
	if env := runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "toot2"); errorCode(env) != "QUOTA_REACHED" || len(s.sent) != 1 {
		t.Fatalf("publish to a held channel: %v, %d sends", env["error"], len(s.sent))
	}
	at := time.Now().Add(time.Hour).Format("2006-01-02 15:04")
	for _, ch := range []string{"toot", "toot2", "f1"} {
		run(t, 0, "post", "publish", "n1", "--to", ch, "--at", at)
	}
	makeDue(t)
	run(t, 0, "schedule", "start", "--once")
	sends := func(ch string) int {
		n := 0
		for _, c := range s.sent {
			if c == ch {
				n++
			}
		}
		return n
	}
	pendingOf := func(ch string) int {
		n := 0
		for _, it := range itemsOf(t, ch) {
			if it.Status == store.Pending {
				n++
			}
		}
		return n
	}
	if pendingOf("toot") != 1 || pendingOf("toot2") != 1 || pendingOf("f1") != 0 || sends("toot") != 1 || sends("toot2") != 0 || sends("f1") != 1 {
		t.Fatalf("held: toot %d, toot2 %d, f1 %d pending, sends %v", pendingOf("toot"), pendingOf("toot2"), pendingOf("f1"), s.sent)
	}
	passWait(t, waiting)
	run(t, 0, "schedule", "start", "--once")
	if sends("toot") != 2 || sends("toot2") != 0 || pendingOf("toot") != 1 || pendingOf("toot2") != 1 || statusOf(t, waiting) != store.Done {
		t.Fatalf("the round the wait passed: sends %v", s.sent)
	}
	run(t, 0, "schedule", "start", "--once")
	if sends("toot") != 3 || sends("toot2") != 1 || pendingOf("toot") != 0 || pendingOf("toot2") != 0 {
		t.Fatalf("the round after: sends %v", s.sent)
	}
}

// 14. A chain on Mastodon whose part 3 of 5 is refused with a slow-down
// waits; the scheduler goes on at part 3 with part 2 as its parent. A
// chain with an unknown part is not touched.
func TestAWaitingChainGoesOnAtItsPart(t *testing.T) {
	stub := chainHome(t, 60)
	stubTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		return &dest.Result{Channel: c.Name, Provider: c.Provider}, nil
	})
	slowAt := 3
	var states [][]store.Part
	publishChain = func(_ context.Context, c *store.Channel, content dest.Content, parts []string, state []store.Part, _ map[int]bool, item string, save dest.SaveParts) (*dest.Result, error) {
		states = append(states, append([]store.Part(nil), state...))
		for i := range state {
			if state[i].Status == store.PartSent {
				continue
			}
			keep := func() error { return save(state) }
			_, err := dest.SendOnce(c, dest.Content{Name: content.Name, Body: parts[i]}, &state[i], item, keep, func(dest.Content) (*dest.Result, error) {
				if i+1 == slowAt {
					slowAt = 0
					return nil, dest.SlowDown(c.Provider, 0)
				}
				return &dest.Result{RemoteID: fmt.Sprint(1000 + i), URL: fmt.Sprintf("https://social.example/@me/%d", 1000+i)}, nil
			})
			if err != nil {
				return nil, err
			}
		}
		return &dest.Result{Channel: c.Name, Provider: c.Provider, URL: state[0].URL, Detail: "posted a chain"}, nil
	}
	_ = stub
	run(t, out.ExitRemote, "post", "publish", "essay", "--to", "toot", "--thread")
	var it *store.Item
	st, _ := store.Load()
	for _, x := range st.Items {
		if x.Post == "essay" {
			it = x
		}
	}
	if it == nil || it.Status != store.Waiting || len(it.Parts) < 4 || it.Parts[1].Status != store.PartSent || it.Parts[2].Status != store.PartWaiting {
		t.Fatalf("item %+v", it)
	}
	passWait(t, it.ID)
	run(t, 0, "schedule", "start", "--once")
	if len(states) != 2 || states[1][1].Status != store.PartSent || states[1][2].Status != store.PartWaiting || states[1][1].RemoteID != "1001" {
		t.Fatalf("the scheduler did not go on at part 3: %d calls", len(states))
	}
	st, _ = store.Load()
	if got := st.Items[it.ID]; got.Status != store.Done {
		t.Fatalf("item %+v", got)
	}

	// an unknown part: the scheduler never touches it
	if err := store.Update(func(s *store.State) error {
		cur := s.Items[it.ID]
		cur.Status, cur.Parts[2].Status = store.Failed, store.PartUnknown
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run(t, 0, "schedule", "start", "--once")
	if len(states) != 2 {
		t.Fatalf("a chain with an unknown part was sent: %d calls", len(states))
	}
}

// statusOf is the status of item id.
func statusOf(t *testing.T, id string) string {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st.Items[id].Status
}
