package dest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/store"
)

func TestProofsPerNetwork(t *testing.T) {
	cases := []struct {
		p              string
		handle, lookup bool
	}{
		{store.File, true, false},
		{store.Bluesky, true, false},
		{store.Mastodon, true, true},
		{store.Threads, true, true},
		{store.Instagram, true, true},
		{store.Facebook, false, true},
		{store.Telegram, false, false},
	}
	for _, tc := range cases {
		if h, l := Proofs(tc.p); h != tc.handle || l != tc.lookup {
			t.Errorf("%s: %v %v, want %v %v", tc.p, h, l, tc.handle, tc.lookup)
		}
	}
}

func TestInWindowEdges(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	p := store.Part{HandleAt: at}
	cases := []struct {
		name     string
		provider string
		p        store.Part
		after    time.Duration
		want     bool
	}{
		{"undated", store.Mastodon, store.Part{}, 0, false},
		{"undated, no expiry", store.Bluesky, store.Part{}, 0, false},
		{"mastodon inside", store.Mastodon, p, mastodonKeyKept - time.Second, true},
		{"mastodon at the edge", store.Mastodon, p, mastodonKeyKept, false},
		{"threads inside", store.Threads, p, 24*time.Hour - time.Second, true},
		{"instagram at the edge", store.Instagram, p, 24 * time.Hour, false},
		{"bluesky never expires", store.Bluesky, p, 1000 * time.Hour, true},
	}
	for _, tc := range cases {
		if got := InWindow(tc.provider, tc.p, at.Add(tc.after)); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPrepareGivesEachNetworkItsHandle(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	earlier := now.Add(-time.Minute)
	mast := &store.Channel{Provider: store.Mastodon}

	t.Run("bluesky", func(t *testing.T) {
		p := &store.Part{N: 1}
		if err := Prepare(&store.Channel{Provider: store.Bluesky}, "n1", p, "it", now); err != nil {
			t.Fatal(err)
		}
		if p.RKey == "" || !p.HandleAt.Equal(now) || !p.TriedAt.Equal(now) || !p.FirstTriedAt.Equal(now) {
			t.Fatalf("part %+v", p)
		}
		kept := &store.Part{N: 1, RKey: "k", HandleAt: earlier, FirstTriedAt: earlier}
		if err := Prepare(&store.Channel{Provider: store.Bluesky}, "n1", kept, "it", now); err != nil {
			t.Fatal(err)
		}
		if kept.RKey != "k" || !kept.HandleAt.Equal(earlier) || !kept.FirstTriedAt.Equal(earlier) || !kept.TriedAt.Equal(now) {
			t.Fatalf("kept %+v", kept)
		}
	})
	t.Run("mastodon", func(t *testing.T) {
		for _, st := range []string{store.PartUnknown, store.PartSending} {
			p := &store.Part{N: 2, Status: st}
			if err := Prepare(mast, "n1", p, "it", now); err != nil {
				t.Fatal(err)
			}
			if p.Key != "it-2" {
				t.Fatalf("%s: key %q, want it-2", st, p.Key)
			}
		}
		p := &store.Part{N: 2, Status: store.PartFailed}
		if err := Prepare(mast, "n1", p, "it", now); err != nil {
			t.Fatal(err)
		}
		if len(p.Key) != 32 || strings.HasPrefix(p.Key, "it") {
			t.Fatalf("fresh key %q", p.Key)
		}
		w := &store.Part{N: 1, Status: store.PartWaiting, Key: "old", HandleAt: earlier}
		if err := Prepare(mast, "n1", w, "it", now); err != nil {
			t.Fatal(err)
		}
		if w.Key == "old" || len(w.Key) != 32 || !w.HandleAt.Equal(now) {
			t.Fatalf("waiting part %+v", w)
		}
		u := &store.Part{N: 1, Status: store.PartUnknown, Key: "old", HandleAt: earlier}
		if err := Prepare(mast, "n1", u, "it", now); err != nil {
			t.Fatal(err)
		}
		if u.Key != "old" || !u.HandleAt.Equal(earlier) {
			t.Fatalf("unknown part %+v", u)
		}
	})
	t.Run("file", func(t *testing.T) {
		d := &store.Channel{Provider: store.File, Dir: t.TempDir()}
		p := &store.Part{N: 1}
		if err := Prepare(d, "n1", p, "it", now); err != nil {
			t.Fatal(err)
		}
		if p.Path == "" || !p.HandleAt.Equal(now) {
			t.Fatalf("part %+v", p)
		}
		kept := &store.Part{N: 1, Path: "/x/a.md"}
		if err := Prepare(d, "n1", kept, "it", now); err != nil {
			t.Fatal(err)
		}
		if kept.Path != "/x/a.md" {
			t.Fatalf("path %q", kept.Path)
		}
		if err := Prepare(&store.Channel{Provider: store.File}, "n1", &store.Part{N: 1}, "it", now); err == nil {
			t.Fatal("a file channel without a folder prepared")
		}
	})
	t.Run("threads", func(t *testing.T) {
		th := &store.Channel{Provider: store.Threads}
		live := &store.Part{N: 1, Ref: "c1", HandleAt: now.Add(-time.Hour)}
		if err := Prepare(th, "n1", live, "it", now); err != nil {
			t.Fatal(err)
		}
		if live.Ref != "c1" || !live.HandleAt.Equal(now.Add(-time.Hour)) {
			t.Fatalf("live container %+v", live)
		}
		old := &store.Part{N: 1, Ref: "c1", HandleAt: now.Add(-25 * time.Hour)}
		if err := Prepare(th, "n1", old, "it", now); err != nil {
			t.Fatal(err)
		}
		if old.Ref != "" || !old.HandleAt.IsZero() {
			t.Fatalf("expired container %+v", old)
		}
	})
}

// sendCase runs SendOnce with a counting save and send that answers res
// and err.
type sendCase struct {
	saves, sends int
	saveErr      error
	sent         Content
}

func (s *sendCase) run(t *testing.T, d *store.Channel, p *store.Part, res *Result, err error, prepared ...string) (*Result, error) {
	t.Helper()
	return SendOnce(d, Content{Name: "n1", Body: "hi", Link: &Link{ParentID: "up"}}, p, "it", func() error {
		s.saves++
		return s.saveErr
	}, func(c Content) (*Result, error) {
		s.sends++
		s.sent = c
		for _, ref := range prepared {
			c.Prepared(ref)
		}
		return res, err
	})
}

func TestSendOnceRecordsTheOutcome(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	old := chainNow
	chainNow = func() time.Time { return now }
	t.Cleanup(func() { chainNow = old })
	mast := &store.Channel{Name: "toot", Provider: store.Mastodon}

	t.Run("a failed save sends nothing", func(t *testing.T) {
		s := &sendCase{saveErr: errors.New("disk")}
		if _, err := s.run(t, mast, &store.Part{N: 1}, &Result{}, nil); err == nil || s.sends != 0 {
			t.Fatalf("err %v, sends %d", err, s.sends)
		}
	})
	t.Run("sent", func(t *testing.T) {
		s := &sendCase{}
		p := &store.Part{N: 1, Waits: 2, WaitUntil: now, Path: "keep"}
		res, err := s.run(t, mast, p, &Result{RemoteID: "9", CID: "c", URL: "u"}, nil)
		if err != nil || res == nil {
			t.Fatal(err)
		}
		if p.Status != store.PartSent || p.RemoteID != "9" || p.CID != "c" || p.URL != "u" || p.Waits != 0 || !p.WaitUntil.IsZero() || p.Path != "keep" {
			t.Fatalf("part %+v", p)
		}
		if s.sent.Link.Key != p.Key || s.sent.Link.ParentID != "up" || s.saves != 2 || s.sent.Prepared != nil {
			t.Fatalf("link %+v, saves %d", s.sent.Link, s.saves)
		}
		q := &store.Part{N: 1}
		if _, err := s.run(t, &store.Channel{Provider: store.File, Dir: t.TempDir()}, q, &Result{Path: "/out/b.md"}, nil); err != nil {
			t.Fatal(err)
		}
		if q.Path != "/out/b.md" {
			t.Fatalf("path %q", q.Path)
		}
	})
	t.Run("a plain failure clears the waits", func(t *testing.T) {
		s := &sendCase{}
		p := &store.Part{N: 1, Waits: 3}
		if _, err := s.run(t, mast, p, nil, errors.New("boom")); err == nil {
			t.Fatal("no error")
		}
		if p.Waits != 0 || p.Error == "" || p.Status == store.PartSent {
			t.Fatalf("part %+v", p)
		}
	})
	t.Run("a slow-down counts and waits", func(t *testing.T) {
		s := &sendCase{}
		p := &store.Part{N: 1, Waits: WaitsCap - 2}
		_, err := s.run(t, mast, p, nil, SlowDown(store.Mastodon, time.Minute))
		if err == nil || p.Waits != WaitsCap-1 || p.Status != store.PartWaiting || !p.WaitUntil.After(now) {
			t.Fatalf("err %v, part %+v", err, p)
		}
		w, ok := WaitOf(err)
		if !ok || w.Capped {
			t.Fatalf("wait %+v %v", w, ok)
		}
	})
	t.Run("the last slow-down fails the part", func(t *testing.T) {
		s := &sendCase{}
		p := &store.Part{N: 1, Waits: WaitsCap - 1}
		_, err := s.run(t, mast, p, nil, SlowDown(store.Mastodon, time.Minute))
		if err == nil || p.Waits != WaitsCap || p.Status != store.PartFailed || !p.WaitUntil.IsZero() {
			t.Fatalf("err %v, part %+v", err, p)
		}
		if w, ok := WaitOf(err); !ok || !w.Capped {
			t.Fatalf("wait %+v %v", w, ok)
		}
	})
	t.Run("a container is saved when made", func(t *testing.T) {
		th := &store.Channel{Name: "th", Provider: store.Threads}
		s := &sendCase{}
		p := &store.Part{N: 1}
		if _, err := s.run(t, th, p, &Result{}, nil, "c1"); err != nil {
			t.Fatal(err)
		}
		if p.Ref != "c1" || !p.HandleAt.Equal(now) || s.saves != 3 {
			t.Fatalf("part %+v, saves %d", p, s.saves)
		}
		later := now.Add(time.Minute)
		chainNow = func() time.Time { return later }
		if _, err := s.run(t, th, p, &Result{}, nil, "c1"); err != nil {
			t.Fatal(err)
		}
		if s.sent.Resume != "c1" || !p.HandleAt.Equal(now) {
			t.Fatalf("same container: resume %q, handle at %v", s.sent.Resume, p.HandleAt)
		}
		if _, err := s.run(t, th, p, &Result{}, nil, ""); err != nil {
			t.Fatal(err)
		}
		if p.Ref != "" || !p.HandleAt.IsZero() {
			t.Fatalf("dropped container %+v", p)
		}
		chainNow = func() time.Time { return now }
		ig := &store.Part{N: 1}
		if _, err := s.run(t, &store.Channel{Name: "ig", Provider: store.Instagram}, ig, &Result{}, nil, "c2"); err != nil {
			t.Fatal(err)
		}
		if ig.Ref != "c2" {
			t.Fatalf("instagram container %+v", ig)
		}
	})
}
