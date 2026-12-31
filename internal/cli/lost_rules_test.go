package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/store"
)

func TestLastPartIsTheFirstNotSent(t *testing.T) {
	it := &store.Item{Parts: []store.Part{{N: 1, Status: store.PartSent}, {N: 2, Status: store.PartUnknown}, {N: 3, Status: store.PartFailed}}}
	if p := lastPart(it); p == nil || p.N != 2 {
		t.Fatalf("last part %+v, want part 2", p)
	}
	if p := lastPart(&store.Item{Parts: []store.Part{{N: 1, Status: store.PartSent}}}); p != nil {
		t.Fatalf("all sent: %+v, want none", p)
	}
	if p := lastPart(&store.Item{}); p != nil {
		t.Fatalf("no parts: %+v, want none", p)
	}
}

func TestIsUnknownNeedsAFailedItemAndAnUnknownPart(t *testing.T) {
	cases := []struct {
		name   string
		status string
		parts  []store.Part
		want   bool
	}{
		{"failed, unknown part", store.Failed, []store.Part{{Status: store.PartUnknown}}, true},
		{"failed, failed part", store.Failed, []store.Part{{Status: store.PartFailed}}, false},
		{"failed, all sent", store.Failed, []store.Part{{Status: store.PartSent}}, false},
		{"waiting, unknown part", store.Waiting, []store.Part{{Status: store.PartUnknown}}, false},
	}
	for _, tc := range cases {
		if got := isUnknown(&store.Item{Status: tc.status, Parts: tc.parts}); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEarlierTakesTheNewestOpenSendOfThePost(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	item := func(id, post, channel, status string, age time.Duration, parts ...store.Part) *store.Item {
		return &store.Item{ID: id, Post: post, Channel: channel, Status: status, UpdatedAt: now.Add(-age), Parts: parts}
	}
	unknown := store.Part{N: 1, Status: store.PartUnknown}
	cases := []struct {
		name string
		its  []*store.Item
		want string
	}{
		{"unknown part", []*store.Item{item("a", "n1", "c", store.Failed, time.Hour, unknown)}, "a"},
		{"failed part with a container", []*store.Item{item("a", "n1", "c", store.Failed, time.Hour, store.Part{Status: store.PartFailed, Ref: "r"})}, "a"},
		{"failed part without a container", []*store.Item{item("a", "n1", "c", store.Failed, time.Hour, store.Part{Status: store.PartFailed})}, ""},
		{"another post", []*store.Item{item("a", "n2", "c", store.Failed, time.Hour, unknown)}, ""},
		{"another channel", []*store.Item{item("a", "n1", "d", store.Failed, time.Hour, unknown)}, ""},
		{"not failed", []*store.Item{item("a", "n1", "c", store.Waiting, time.Hour, unknown)}, ""},
		{"a chain", []*store.Item{item("a", "n1", "c", store.Failed, time.Hour, unknown, unknown)}, ""},
		{"superseded", []*store.Item{item("a", "n1", "c", store.Failed, time.Hour, store.Part{Status: store.PartUnknown, Check: superseded})}, ""},
		{"just under a day", []*store.Item{item("a", "n1", "c", store.Failed, lostAge-time.Second, unknown)}, "a"},
		{"a day old", []*store.Item{item("a", "n1", "c", store.Failed, lostAge, unknown)}, ""},
		{"newest of two", []*store.Item{item("a", "n1", "c", store.Failed, 2*time.Hour, unknown), item("b", "n1", "c", store.Failed, time.Hour, unknown)}, "b"},
		{"newest of two, other order", []*store.Item{item("b", "n1", "c", store.Failed, time.Hour, unknown), item("a", "n1", "c", store.Failed, 2*time.Hour, unknown)}, "b"},
	}
	for _, tc := range cases {
		s := &store.State{Items: map[string]*store.Item{}}
		for _, it := range tc.its {
			s.Items[it.ID] = it
		}
		got := ""
		if it := earlier(s, "n1", "c", now); it != nil {
			got = it.ID
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestNewestFailedKeepsWhatKeepAccepts(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s := &store.State{Items: map[string]*store.Item{
		"old":   {ID: "old", Post: "n1", Channel: "c", Status: store.Failed, UpdatedAt: now.Add(-2 * time.Hour)},
		"new":   {ID: "new", Post: "n1", Channel: "c", Status: store.Failed, UpdatedAt: now.Add(-time.Hour)},
		"skip":  {ID: "skip", Post: "n1", Channel: "c", Status: store.Failed, UpdatedAt: now},
		"done":  {ID: "done", Post: "n1", Channel: "c", Status: store.Done, UpdatedAt: now},
		"post":  {ID: "post", Post: "n2", Channel: "c", Status: store.Failed, UpdatedAt: now},
		"other": {ID: "other", Post: "n1", Channel: "d", Status: store.Failed, UpdatedAt: now},
	}}
	keep := func(it *store.Item) bool { return it.ID != "skip" }
	if it := newestFailed(s, "n1", "c", keep); it == nil || it.ID != "new" {
		t.Fatalf("newest failed %+v, want new", it)
	}
	if it := newestFailed(s, "n1", "c", func(*store.Item) bool { return false }); it != nil {
		t.Fatalf("nothing kept: %+v", it)
	}
}

func TestTakeOverMovesTheHandleWhole(t *testing.T) {
	it := &store.Item{}
	takeOver(&store.Item{}, it)
	if it.Parts != nil {
		t.Fatalf("no parts to take: %+v", it.Parts)
	}
	takeOver(&store.Item{Parts: []store.Part{{N: 1, Status: store.PartSent, Key: "k"}}}, it)
	if it.Parts != nil {
		t.Fatalf("a sent part is not taken: %+v", it.Parts)
	}
	old := &store.Item{Parts: []store.Part{{N: 1, Status: store.PartUnknown, Key: "k", Error: "e", URL: "u", TriedAt: time.Now()}}}
	takeOver(old, it)
	if len(it.Parts) != 1 || it.Parts[0].Key != "k" || it.Parts[0].TriedAt.IsZero() {
		t.Fatalf("taken %+v", it.Parts)
	}
	want := store.Part{N: 1, Status: store.PartUnknown, Error: "e", URL: "u"}
	if old.Parts[0] != want {
		t.Fatalf("old keeps %+v, want %+v", old.Parts[0], want)
	}
}

func TestMayResendDecisions(t *testing.T) {
	mast := &store.Channel{Name: "toot", Provider: store.Mastodon}
	th := &store.Channel{Name: "th", Provider: store.Threads}
	cases := []struct {
		name    string
		c       *store.Channel
		outcome dest.Outcome
		yes     bool
		ok      bool
	}{
		{"found", th, dest.Found, false, true},
		{"absent by lookup", th, dest.AbsentByLookup, false, true},
		{"absent by handle", mast, dest.AbsentByHandle, false, true},
		{"absent by handle on Threads", th, dest.AbsentByHandle, false, false},
		{"absent by handle on Threads with yes", th, dest.AbsentByHandle, true, true},
		{"unclear", mast, dest.Unclear, false, false},
		{"unclear with yes", mast, dest.Unclear, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setAgent(t, false, tc.yes)
			err := mayResend("n1", tc.c, &dest.Checked{Outcome: tc.outcome})
			if (err == nil) != tc.ok {
				t.Fatalf("err %v, want ok %v", err, tc.ok)
			}
			if err != nil && errCode(t, err) != "CONFIRM_REQUIRED" {
				t.Fatalf("code %q", errCode(t, err))
			}
		})
	}
}

// noteHome starts an empty home holding item id with parts.
func noteHome(t *testing.T, id string, parts ...store.Part) {
	t.Helper()
	t.Setenv("KONGKOW_HOME", t.TempDir())
	store.Close()
	// Close the store before the temp folder is removed: Windows cannot remove an open file.
	t.Cleanup(store.Close)
	resetOut()
	if err := store.Update(func(s *store.State) error {
		s.Items[id] = &store.Item{ID: id, Post: "n1", Channel: "c", Status: store.Failed, Parts: parts}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func loadItem(t *testing.T, id string) *store.Item {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st.Items[id]
}

func TestNoteCheckKeepsWhatACheckFound(t *testing.T) {
	old := store.Part{N: 1, Status: store.PartUnknown, RemoteID: "old-id", URL: "old-url", Path: "old-path"}
	t.Run("part number out of range", func(t *testing.T) {
		noteHome(t, "x", old, old)
		for _, n := range []int{0, 3} {
			if err := noteCheck("x", n, &dest.Checked{Outcome: dest.Found}); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range loadItem(t, "x").Parts {
			if p.Check != "" || p.Status != store.PartUnknown {
				t.Fatalf("changed %+v", p)
			}
		}
		if err := noteCheck("missing", 1, &dest.Checked{Outcome: dest.Found}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("last part of a chain", func(t *testing.T) {
		noteHome(t, "x", old, old)
		if err := noteCheck("x", 2, &dest.Checked{Outcome: dest.Found, URL: "u"}); err != nil {
			t.Fatal(err)
		}
		it := loadItem(t, "x")
		if it.Parts[1].Status != store.PartSent || it.Parts[0].Status != store.PartUnknown || it.Status != store.Failed {
			t.Fatalf("chain %+v", it)
		}
	})
	t.Run("not found", func(t *testing.T) {
		noteHome(t, "x", old)
		if err := noteCheck("x", 1, &dest.Checked{Outcome: dest.Unclear, URL: "u"}); err != nil {
			t.Fatal(err)
		}
		p := loadItem(t, "x").Parts[0]
		if p.Check != string(dest.Unclear) || p.CheckedAt.IsZero() || p.Status != store.PartUnknown || p.URL != "old-url" {
			t.Fatalf("part %+v", p)
		}
	})
	t.Run("found with nothing new", func(t *testing.T) {
		noteHome(t, "x", old)
		if err := noteCheck("x", 1, &dest.Checked{Outcome: dest.Found}); err != nil {
			t.Fatal(err)
		}
		it := loadItem(t, "x")
		p := it.Parts[0]
		if p.Status != store.PartSent || p.RemoteID != "old-id" || p.URL != "old-url" || p.Path != "old-path" {
			t.Fatalf("part %+v", p)
		}
		if it.Status != store.Done || it.Result != "found after a lost answer; nothing sent again old-url" {
			t.Fatalf("item %q %q", it.Status, it.Result)
		}
	})
	t.Run("found with a new place", func(t *testing.T) {
		noteHome(t, "x", old)
		if err := noteCheck("x", 1, &dest.Checked{Outcome: dest.Found, RemoteID: "id", CID: "cid", URL: "url", Path: "path"}); err != nil {
			t.Fatal(err)
		}
		p := loadItem(t, "x").Parts[0]
		if p.RemoteID != "id" || p.CID != "cid" || p.URL != "url" || p.Path != "path" {
			t.Fatalf("part %+v", p)
		}
	})
	t.Run("found a file", func(t *testing.T) {
		noteHome(t, "x", store.Part{N: 1, Status: store.PartUnknown})
		if err := noteCheck("x", 1, &dest.Checked{Outcome: dest.Found, Path: "/out/a.md"}); err != nil {
			t.Fatal(err)
		}
		if it := loadItem(t, "x"); it.Result != "/out/a.md" || it.URL != "" {
			t.Fatalf("item %q %q", it.Result, it.URL)
		}
	})
	t.Run("found without a place", func(t *testing.T) {
		noteHome(t, "x", store.Part{N: 1, Status: store.PartUnknown})
		if err := noteCheck("x", 1, &dest.Checked{Outcome: dest.Found}); err != nil {
			t.Fatal(err)
		}
		if it := loadItem(t, "x"); it.Result != "found after a lost answer; nothing sent again" {
			t.Fatalf("result %q", it.Result)
		}
	})
}

func TestSameAsSentAndPartContent(t *testing.T) {
	c := &store.Channel{Name: "toot", Provider: store.Mastodon}
	p := &store.Post{Name: "n1", Body: "one\n---\ntwo\n---\nthree", Media: []string{"a.png"}, Alt: []string{"a"}}
	single := &store.Item{Parts: []store.Part{{N: 1}}}
	part := &single.Parts[0]
	part.SentDigest = approval(p, c, false, false)
	if !sameAsSent(p, c, single, part) {
		t.Fatal("single post: same digest reads as changed")
	}
	part.SentDigest = "sha256:other"
	if sameAsSent(p, c, single, part) {
		t.Fatal("single post: another digest reads as the same")
	}

	chain := &store.Item{Thread: true, Break: "---", Parts: []store.Part{{N: 1}, {N: 2}, {N: 3}}}
	chain.PartsDigest = partsDigest(p, c, false, false, choiceOf(chain))
	if !sameAsSent(p, c, chain, &chain.Parts[0]) {
		t.Fatal("chain: same parts read as changed")
	}
	// a one-part chain item is read by its part's digest
	one := &store.Item{Thread: true, Break: "---", Parts: []store.Part{{N: 1, SentDigest: approval(p, c, false, false)}}}
	if !sameAsSent(p, c, one, &one.Parts[0]) {
		t.Fatal("one-part thread item: its digest reads as changed")
	}

	got, ok := partContent(p, c, single, 1)
	if !ok || got.Body != sendContent(p, c, false, false).Body {
		t.Fatalf("single content %+v %v", got, ok)
	}
	got, ok = partContent(p, c, one, 1)
	if !ok || got.Body != sendContent(p, c, false, false).Body {
		t.Fatalf("one-part thread content %+v %v", got, ok)
	}
	for n := 1; n <= 3; n++ {
		got, ok := partContent(p, c, chain, n)
		if !ok || !strings.Contains(got.Body, []string{"one", "two", "three"}[n-1]) {
			t.Fatalf("part %d: %q %v", n, got.Body, ok)
		}
		if (len(got.Media) == 1) != (n == 1) || got.NoCard != (n > 1) {
			t.Fatalf("part %d: media %v no card %v", n, got.Media, got.NoCard)
		}
	}
	for _, n := range []int{0, 4} {
		if _, ok := partContent(p, c, chain, n); ok {
			t.Fatalf("part %d out of range reads as ok", n)
		}
	}
	short := &store.Item{Thread: true, Break: "---", Parts: []store.Part{{N: 1}, {N: 2}}}
	if _, ok := partContent(p, c, short, 1); ok {
		t.Fatal("a chain that no longer splits the same reads as ok")
	}
}

func TestCheckEarlierDecisions(t *testing.T) {
	p := &store.Post{Name: "n1", Body: "hi"}
	mast := &store.Channel{Name: "toot", Provider: store.Mastodon}
	th := &store.Channel{Name: "th", Provider: store.Threads}
	cases := []struct {
		name    string
		c       *store.Channel
		sent    string
		outcome dest.Outcome
		want    string // "" goes on with the check
		checks  int
	}{
		{"found", th, "", dest.Found, "", 1},
		{"absent by handle", mast, "", dest.AbsentByHandle, "", 1},
		{"absent by handle on Threads", th, "", dest.AbsentByHandle, "CONFIRM_REQUIRED", 1},
		{"absent by lookup", mast, "", dest.AbsentByLookup, "CONFIRM_REQUIRED", 1},
		{"same text sent", mast, "d", dest.Found, "", 1},
		{"other text sent", mast, "other", dest.Found, "CONFIRM_REQUIRED", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			noteHome(t, "old", store.Part{N: 1, Status: store.PartUnknown, SentDigest: tc.sent})
			s := stubCheck(t, &dest.Checked{Outcome: tc.outcome})
			old := loadItem(t, "old")
			chk, err := checkEarlier(t.Context(), p, tc.c, old, "d", dest.Content{Body: "hi"})
			if got := errCode(t, err); got != tc.want || s.calls != tc.checks {
				t.Fatalf("code %q, checks %d", got, s.calls)
			}
			if err == nil && chk.Outcome != tc.outcome {
				t.Fatalf("outcome %s", chk.Outcome)
			}
		})
	}
}

func TestResumeWithoutASentDigestGoesOn(t *testing.T) {
	resetOut()
	g.dryRun = true
	t.Cleanup(func() { g.dryRun = false })
	p := &store.Post{Name: "n1", Body: "hi"}
	c := &store.Channel{Name: "toot", Provider: store.Mastodon}
	it := &store.Item{ID: "x", Parts: []store.Part{{N: 1, Status: store.PartUnknown}}}
	if err := resumeOne(nil, p, c, it, &store.State{}); err != nil {
		t.Fatalf("no digest kept: %v", err)
	}
	it.Parts[0].SentDigest = "sha256:other"
	if got := errCode(t, resumeOne(nil, p, c, it, &store.State{})); got != "CONFIRM_REQUIRED" {
		t.Fatalf("other digest: %q", got)
	}
	it.Parts[0].SentDigest = approval(p, c, false, false)
	if err := resumeOne(nil, p, c, it, &store.State{}); err != nil {
		t.Fatalf("same digest: %v", err)
	}
}

func TestCheckLostChecksEveryDueSend(t *testing.T) {
	t.Setenv("KONGKOW_HOME", t.TempDir())
	store.Close()
	// Close the store before the temp folder is removed: Windows cannot remove an open file.
	t.Cleanup(store.Close)
	resetOut()
	p := &store.Post{Name: "n1", Body: "hi"}
	c := &store.Channel{Name: "toot", Provider: store.Mastodon}
	tried := time.Now().UTC().Add(-5 * time.Minute)
	part := store.Part{N: 1, Status: store.PartUnknown, TriedAt: tried, SentDigest: approval(p, c, false, false)}
	if err := store.Update(func(s *store.State) error {
		s.Posts["n1"], s.Channels["toot"] = p, c
		for _, id := range []string{"a", "b"} {
			s.Items[id] = &store.Item{ID: id, Post: "n1", Channel: "toot", Status: store.Failed, Parts: []store.Part{part}, CreatedAt: tried}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s := stubCheck(t, &dest.Checked{Outcome: dest.Unclear})
	if err := checkLost(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.calls != 2 {
		t.Fatalf("checks %d, want 2", s.calls)
	}
	for _, id := range []string{"a", "b"} {
		if p := loadItem(t, id).Parts[0]; p.Check != string(dest.Unclear) {
			t.Fatalf("item %s: %+v", id, p)
		}
	}
}
