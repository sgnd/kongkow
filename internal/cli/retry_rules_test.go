package cli

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

func TestWaitKeysAndTheirOrder(t *testing.T) {
	if k := waitKeys("a", nil); len(k) != 1 || k[0] != "channel:a" {
		t.Fatalf("no channel: %v", k)
	}
	if k := waitKeys("a", &store.Channel{}); len(k) != 1 {
		t.Fatalf("no credential: %v", k)
	}
	if k := waitKeys("a", &store.Channel{Credential: "m"}); len(k) != 2 || k[1] != "m" {
		t.Fatalf("credential: %v", k)
	}
	if anyOf([]string{"x", "y"}, map[string]bool{"z": true}) || !anyOf([]string{"x", "y"}, map[string]bool{"y": true}) {
		t.Fatal("anyOf")
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	wait := func(id, channel string, until time.Time) *store.Item {
		return &store.Item{ID: id, Channel: channel, Status: store.Waiting, CreatedAt: now, Parts: []store.Part{{N: 1, Status: store.PartWaiting, WaitUntil: until}}}
	}
	st := &store.State{
		Channels: map[string]*store.Channel{
			"a": {Name: "a", Credential: "m"},
			"b": {Name: "b", Credential: "m"},
			"c": {Name: "c"},
		},
		Items: map[string]*store.Item{
			"late":  wait("late", "b", now.Add(2*time.Hour)),
			"early": wait("early", "a", now.Add(time.Hour)),
			"other": wait("other", "c", now.Add(3*time.Hour)),
			"sent":  {ID: "sent", Channel: "a", Status: store.Waiting, CreatedAt: now, Parts: []store.Part{{N: 1, Status: store.PartSent}}},
			"done":  {ID: "done", Channel: "a", Status: store.Done, CreatedAt: now, Parts: []store.Part{{N: 1, WaitUntil: now.Add(9 * time.Hour)}}},
		},
	}
	order := waitOrder(st)
	if len(order) != 3 || order[0].ID != "early" || order[1].ID != "late" || order[2].ID != "other" {
		ids := []string{}
		for _, it := range order {
			ids = append(ids, it.ID)
		}
		t.Fatalf("order %v", ids)
	}
	// a channel is held by its own wait and by a wait of its credential; the latest wins
	if it := channelWait(st, st.Channels["a"]); it == nil || it.ID != "late" {
		t.Fatalf("wait of a: %+v", it)
	}
	if it := channelWait(st, st.Channels["c"]); it == nil || it.ID != "other" {
		t.Fatalf("wait of c: %+v", it)
	}
	if it := channelWait(st, &store.Channel{Name: "free"}); it != nil {
		t.Fatalf("free channel waits: %+v", it)
	}
	err := checkWaits(st, []*store.Channel{{Name: "free"}, st.Channels["c"]})
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "QUOTA_REACHED" || !e.WaitUntil.Equal(now.Add(3*time.Hour)) {
		t.Fatalf("checkWaits %v", err)
	}
	if err := checkWaits(st, []*store.Channel{{Name: "free"}}); err != nil {
		t.Fatalf("free channel: %v", err)
	}
}

// slowErr is the error SendOnce gives after a slow-down of a part that
// met waits slow-downs before.
func slowErr(t *testing.T, waits int) error {
	t.Helper()
	p := &store.Part{N: 1, Waits: waits}
	_, err := dest.SendOnce(&store.Channel{Provider: store.Telegram}, dest.Content{Body: "hi"}, p, "it",
		func() error { return nil },
		func(dest.Content) (*dest.Result, error) { return nil, dest.SlowDown(store.Telegram, time.Minute) })
	return err
}

func TestWaitErrorWords(t *testing.T) {
	plain := errors.New("x")
	if waitError("it", plain) != plain {
		t.Fatal("a plain error was changed")
	}
	var e *out.Error
	if err := waitError("it", slowErr(t, 0)); !errors.As(err, &e) || e.Code != "QUOTA_REACHED" || e.WaitUntil.IsZero() {
		t.Fatalf("waiting: %v", err)
	}
	if err := waitError("it", slowErr(t, dest.WaitsCap-1)); !errors.As(err, &e) || e.Code != "QUOTA_REACHED" || !e.WaitUntil.IsZero() {
		t.Fatalf("capped: %v %+v", err, e)
	}
}

// A person's retry after the fifth slow-down grants the tries again: one
// more slow-down leaves the item waiting, not failed.
func TestAPersonsRetryAfterTheCapCountsAgain(t *testing.T) {
	s := slowHome(t)
	s.slow = 99
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
	id := itemOn(t, "tg").ID
	for i := 2; i <= dest.WaitsCap; i++ {
		passWait(t, id)
		run(t, out.ExitRemote, "schedule", "retry", id)
	}
	run(t, out.ExitRemote, "schedule", "retry", id)
	it := itemOn(t, "tg")
	if it.Status != store.Waiting || it.Parts[0].Waits != 1 || len(s.sent) != dest.WaitsCap+1 {
		t.Fatalf("item %s, part %+v, %d sends", it.Status, it.Parts[0], len(s.sent))
	}
}

// A waiting single post kept with --thread goes again as a single post.
func TestAWaitingOnePartThreadItemGoesAsOnePost(t *testing.T) {
	s := slowHome(t)
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "toot")
	id := itemOn(t, "toot").ID
	if err := store.Update(func(st *store.State) error {
		st.Items[id].Thread = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	passWait(t, id)
	run(t, 0, "schedule", "retry", id)
	if it := itemOn(t, "toot"); it.Status != store.Done || len(s.sent) != 2 {
		t.Fatalf("item %s, %d sends", it.Status, len(s.sent))
	}
}

// A chain whose post no longer splits into its parts is not sent again;
// the item records why.
func TestAResendOfAChainThatSplitsOtherwiseSendsNothing(t *testing.T) {
	slowHome(t)
	sends := 0
	old := publishChain
	publishChain = func(context.Context, *store.Channel, dest.Content, []string, []store.Part, map[int]bool, string, dest.SaveParts) (*dest.Result, error) {
		sends++
		return &dest.Result{}, nil
	}
	t.Cleanup(func() { publishChain = old })
	p := &store.Post{Name: "n1", Body: "one\n---\ntwo\n---\nthree"}
	c := &store.Channel{Name: "toot", Provider: store.Mastodon}
	it := &store.Item{ID: "x", Post: "n1", Channel: "toot", Status: store.Running, Thread: true, Break: "---", Parts: freshParts(2)}
	if err := store.Update(func(s *store.State) error {
		s.Items["x"] = it
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := resendWaiting(t.Context(), "x", p, c, it); err == nil || sends != 0 {
		t.Fatalf("err %v, sends %d", err, sends)
	}
	if got := loadItem(t, "x"); got.Status != store.Failed {
		t.Fatalf("item %s", got.Status)
	}
}

// The scheduler fails a waiting item whose post changed, or whose post is
// gone, and sends nothing.
func TestTheSchedulerFailsAWaitingItemItCannotSend(t *testing.T) {
	t.Run("changed post", func(t *testing.T) {
		s := slowHome(t)
		s.slow = 1
		run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
		id := itemOn(t, "tg").ID
		passWait(t, id)
		run(t, 0, "post", "edit", "n1", "--body", "changed")
		run(t, out.ExitError, "schedule", "start", "--once")
		if it := loadItem(t, id); it.Status != store.Failed || len(s.sent) != 1 {
			t.Fatalf("item %s, %d sends", it.Status, len(s.sent))
		}
	})
	t.Run("post gone", func(t *testing.T) {
		s := slowHome(t)
		s.slow = 1
		run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
		id := itemOn(t, "tg").ID
		passWait(t, id)
		if err := store.Update(func(st *store.State) error {
			delete(st.Posts, "n1")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		run(t, out.ExitError, "schedule", "start", "--once")
		if it := loadItem(t, id); it.Status != store.Failed || len(s.sent) != 1 {
			t.Fatalf("item %s, %d sends", it.Status, len(s.sent))
		}
	})
	t.Run("channel refused", func(t *testing.T) {
		s := slowHome(t)
		s.slow = 1
		run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
		id := itemOn(t, "tg").ID
		passWait(t, id)
		stubTest(t, func(context.Context, *store.Channel) (*dest.Result, error) {
			return nil, out.Errf(out.ExitConnect, "AUTH_FAILED", "", "token refused")
		})
		run(t, out.ExitError, "schedule", "start", "--once")
		if it := loadItem(t, id); it.Status != store.Failed || len(s.sent) != 1 {
			t.Fatalf("item %s, %d sends", it.Status, len(s.sent))
		}
	})
}

// The scheduler's send of a waiting item reports the item as it ended.
func TestRunWaitingReportsTheEnd(t *testing.T) {
	s := slowHome(t)
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
	id := itemOn(t, "tg").ID
	if it, err := runWaiting(t.Context(), id, map[string]error{}); err != nil || it != nil {
		t.Fatalf("before its time: %+v %v", it, err)
	}
	passWait(t, id)
	it, err := runWaiting(t.Context(), id, map[string]error{})
	if err != nil || it == nil || it.Status != store.Done || len(s.sent) != 2 {
		t.Fatalf("item %+v, err %v, %d sends", it, err, len(s.sent))
	}
	code, got := runAll(t, "audit", "list", "--limit", "1", "-o", "json")
	if code != 0 || !strings.Contains(got, `"schedule start"`) || !regexp.MustCompile(`"channel":\s*"tg"`).MatchString(got) {
		t.Fatalf("audit: exit %d: %s", code, got)
	}
}

// The claim of a retry reads the item again: one that a scheduler round
// sent since, and that waits anew, is not sent before its new time.
func TestTheRetryClaimChecksTheWaitAgain(t *testing.T) {
	s := slowHome(t)
	s.slow = 1
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "tg")
	id := itemOn(t, "tg").ID
	passWait(t, id)
	read := itemOn(t, "tg") // what the retry read: its wait has passed
	if err := store.Update(func(st *store.State) error {
		st.Items[id].Parts[0].WaitUntil = time.Now().Add(time.Hour).UTC()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var e *out.Error
	if err := claimRetry(id, read); !errors.As(err, &e) || e.Code != "QUOTA_REACHED" || e.WaitUntil.IsZero() {
		t.Fatalf("a new wait: %v", err)
	}
	if got := statusOf(t, id); got != store.Waiting {
		t.Fatalf("item is %s", got)
	}
	passWait(t, id)
	if err := claimRetry(id, read); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, id); got != store.Running {
		t.Fatalf("item is %s", got)
	}
}

// Two retries after the cap: one sent the item and lost its answer, so
// the claim of the other finds a failed item that may be live, and leaves
// it as it is.
func TestTheRetryClaimLeavesALostSend(t *testing.T) {
	slowHome(t)
	run(t, 0, "post", "publish", "n1", "--to", "tg")
	id := itemOn(t, "tg").ID
	set := func(p store.Part) {
		t.Helper()
		if err := store.Update(func(st *store.State) error {
			st.Items[id].Status, st.Items[id].Parts = store.Failed, []store.Part{p}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	set(store.Part{N: 1, Status: store.PartFailed, Waits: dest.WaitsCap})
	read := itemOn(t, "tg")
	set(store.Part{N: 1, Status: store.PartUnknown})
	var e *out.Error
	if err := claimRetry(id, read); !errors.As(err, &e) || e.Code != "SCHEDULE_NOT_PENDING" {
		t.Fatalf("claim: %v", err)
	}
	if it := itemOn(t, "tg"); it.Status != store.Failed || it.Parts[0].Status != store.PartUnknown {
		t.Fatalf("item %s, part %+v", it.Status, it.Parts[0])
	}
}

// A person's retry after the cap sends a Mastodon part with a new key, as
// a waiting part goes: the refused key is not used again.
func TestARetryAfterTheCapTakesANewMastodonKey(t *testing.T) {
	s := slowHome(t)
	var keys []string
	stub := publish
	publish = func(ctx context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
		keys = append(keys, content.Link.Key)
		return stub(ctx, c, content)
	}
	s.slow = dest.WaitsCap
	run(t, out.ExitRemote, "post", "publish", "n1", "--to", "toot")
	id := itemOn(t, "toot").ID
	for i := 2; i <= dest.WaitsCap; i++ {
		passWait(t, id)
		run(t, out.ExitRemote, "schedule", "retry", id)
	}
	if it := itemOn(t, "toot"); it.Status != store.Failed {
		t.Fatalf("item is %s at the cap", it.Status)
	}
	run(t, 0, "schedule", "retry", id)
	if len(keys) != dest.WaitsCap+1 {
		t.Fatalf("%d sends", len(keys))
	}
	last, refused := keys[len(keys)-1], keys[len(keys)-2]
	if last == "" || last == refused {
		t.Fatalf("the refused key %q went out again as %q", refused, last)
	}
}
