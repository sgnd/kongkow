package dest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// pages is an ownReader over fixed pages; it counts the reads.
type pages struct {
	list  [][]ownPost
	more  bool // every page has a next cursor
	reads int
	err   error
}

func (p *pages) read(_ context.Context, _ string) ([]ownPost, string, error) {
	p.reads++
	if p.err != nil {
		return nil, "", p.err
	}
	var posts []ownPost
	if p.reads <= len(p.list) {
		posts = p.list[p.reads-1]
	}
	next := ""
	if p.more || p.reads < len(p.list) {
		next = "c"
	}
	return posts, next, nil
}

func TestLookupWindowAndOutcomes(t *testing.T) {
	tried := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	first := tried.Add(-10 * time.Minute)
	later := tried.Add(time.Hour)
	part := store.Part{TriedAt: tried, FirstTriedAt: first}
	post := func(at time.Time, text string) ownPost { return ownPost{ID: "1", Text: text, URL: "u", At: at} }
	start, end := first.Add(-lookupBefore), tried.Add(lookupAfter)
	old := post(start.Add(-time.Second), "x")
	cases := []struct {
		name string
		p    store.Part
		r    *pages
		now  time.Time
		want Outcome
		why  string
	}{
		{"no time kept", store.Part{}, &pages{}, later, Unclear, "kept no time"},
		{"found", part, &pages{list: [][]ownPost{{post(tried, "hi"), old}}}, later, Found, ""},
		{"found at the window's start", part, &pages{list: [][]ownPost{{post(start, "hi"), old}}}, later, Found, ""},
		{"found at the window's end", part, &pages{list: [][]ownPost{{post(end, "hi"), old}}}, later, Found, ""},
		{"after the window", part, &pages{list: [][]ownPost{{post(end.Add(time.Second), "hi"), old}}}, later, AbsentByLookup, ""},
		{"before the window", part, &pages{list: [][]ownPost{{post(start.Add(-time.Second), "hi")}}}, later, AbsentByLookup, ""},
		{"first try unknown: the window starts at the last", store.Part{TriedAt: tried}, &pages{list: [][]ownPost{{post(tried.Add(-5*time.Minute), "hi")}}}, later, AbsentByLookup, ""},
		{"first try unknown, inside", store.Part{TriedAt: tried}, &pages{list: [][]ownPost{{post(tried.Add(-time.Minute), "hi")}}}, later, Found, ""},
		{"another author", part, &pages{list: [][]ownPost{{{Text: "hi", At: tried, Other: true}, old}}}, later, AbsentByLookup, ""},
		{"other text", part, &pages{list: [][]ownPost{{post(tried, "ho"), old}}}, later, AbsentByLookup, ""},
		{"two hits", part, &pages{list: [][]ownPost{{post(tried, "hi"), post(first, "hi"), old}}}, later, Unclear, "2 posts"},
		{"a bad ID inside", part, &pages{list: [][]ownPost{{{At: tried, BadID: true}, old}}}, later, Unclear, "an ID"},
		{"a bad ID after", part, &pages{list: [][]ownPost{{{At: end.Add(time.Second), BadID: true}, old}}}, later, AbsentByLookup, ""},
		{"a bad ID at the end", part, &pages{list: [][]ownPost{{{At: end, BadID: true}, old}}}, later, Unclear, "an ID"},
		{"a time that does not read", part, &pages{list: [][]ownPost{{{ID: "1"}}}}, later, Unclear, "time"},
		{"pages run out", part, &pages{list: [][]ownPost{{post(tried, "ho")}}, more: true}, later, Unclear, "3 pages"},
		{"too recent", part, &pages{list: [][]ownPost{{old}}}, tried.Add(lookupSettle - time.Second), Unclear, "too recent"},
		{"settled", part, &pages{list: [][]ownPost{{old}}}, tried.Add(lookupSettle), AbsentByLookup, ""},
		{"the last page", part, &pages{list: [][]ownPost{{post(tried, "ho")}}}, later, AbsentByLookup, ""},
		{"a refused read", part, &pages{err: errors.New("403")}, later, Unclear, "refused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := lookup(context.Background(), tc.r.read, "hi", tc.p, tc.now)
			if err != nil {
				t.Fatal(err)
			}
			if got.Outcome != tc.want || !strings.Contains(string(got.Why), tc.why) {
				t.Fatalf("%s %q, want %s %q", got.Outcome, got.Why, tc.want, tc.why)
			}
			if got.Outcome == Found && (got.RemoteID != "1" || got.URL != "u") {
				t.Fatalf("found %+v", got)
			}
		})
	}
}

func TestLookupReadsAtMostThreePages(t *testing.T) {
	tried := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	part := store.Part{TriedAt: tried}
	r := &pages{list: [][]ownPost{{{Text: "ho", At: tried}}}, more: true}
	if _, err := lookup(context.Background(), r.read, "hi", part, tried.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if r.reads != lookupPages {
		t.Fatalf("reads %d, want %d", r.reads, lookupPages)
	}
	// a page that reaches before the window ends the read
	r = &pages{list: [][]ownPost{{{Text: "ho", At: tried.Add(-time.Hour)}}}, more: true}
	if _, err := lookup(context.Background(), r.read, "hi", part, tried.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if r.reads != 1 {
		t.Fatalf("reads %d, want 1", r.reads)
	}
	q := &pages{err: out.Errf(out.ExitRemote, "QUOTA_REACHED", "", "budget")}
	if _, err := lookup(context.Background(), q.read, "hi", part, tried.Add(time.Hour)); err == nil {
		t.Fatal("a used-up budget is not an error")
	}
}

func TestCheckWithoutARead(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	waitClock(t, now)
	recent := now.Add(-time.Minute)
	cases := []struct {
		name string
		d    *store.Channel
		p    store.Part
		want Outcome
	}{
		{"mastodon key in its window", &store.Channel{Provider: store.Mastodon}, store.Part{Key: "k", HandleAt: recent}, AbsentByHandle},
		{"threads container in its window", &store.Channel{Provider: store.Threads}, store.Part{Ref: "1", HandleAt: recent}, AbsentByHandle},
		{"mastodon key, no time of the send", &store.Channel{Provider: store.Mastodon}, store.Part{Key: "k", HandleAt: now.Add(-time.Hour)}, Unclear},
		{"threads container, no time of the send", &store.Channel{Provider: store.Threads}, store.Part{Ref: "1", HandleAt: now.Add(-25 * time.Hour)}, Unclear},
		{"mastodon without a key", &store.Channel{Provider: store.Mastodon}, store.Part{HandleAt: recent}, Unclear},
		{"threads without a container", &store.Channel{Provider: store.Threads}, store.Part{HandleAt: recent}, Unclear},
		{"instagram without a container", &store.Channel{Provider: store.Instagram}, store.Part{HandleAt: recent}, Unclear},
		{"facebook, no time of the send", &store.Channel{Provider: store.Facebook}, store.Part{}, Unclear},
		{"linkedin", &store.Channel{Provider: store.LinkedIn}, store.Part{}, Unclear},
		{"telegram", &store.Channel{Provider: store.Telegram}, store.Part{}, Unclear},
		{"bluesky without a key", &store.Channel{Provider: store.Bluesky}, store.Part{}, Unclear},
	}
	for _, tc := range cases {
		got, err := Check(context.Background(), tc.d, Content{Body: "hi"}, tc.p, nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got.Outcome != tc.want {
			t.Errorf("%s: %s %q, want %s", tc.name, got.Outcome, got.Why, tc.want)
		}
	}
	if _, err := Check(context.Background(), &store.Channel{Provider: "nope"}, Content{}, store.Part{}, nil); err == nil {
		t.Fatal("an unknown network was checked")
	}
}

func TestCheckFileOutcomes(t *testing.T) {
	dir := t.TempDir()
	d := &store.Channel{Provider: store.File, Dir: dir}
	c := Content{Name: "n1", Title: "T", Body: "hi"}
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	same := write("same.md", fileBytes(c))
	longer := write("longer.md", append(fileBytes(c), 'x'))
	shorter := write("shorter.md", fileBytes(c)[:3])
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		path string
		want Outcome
	}{
		{"no path", "", Unclear},
		{"same text", same, Found},
		{"longer text", longer, Unclear},
		{"shorter text", shorter, Unclear},
		{"missing", filepath.Join(dir, "gone.md"), AbsentByHandle},
		{"a folder", sub, Unclear},
		{"outside the folder", filepath.Join(t.TempDir(), "a.md"), Unclear},
	}
	for _, tc := range cases {
		got := checkFile(d, c, store.Part{Path: tc.path})
		if got.Outcome != tc.want {
			t.Errorf("%s: %s %q, want %s", tc.name, got.Outcome, got.Why, tc.want)
		}
		if got.Outcome == Found && got.Path != same {
			t.Errorf("%s: path %q", tc.name, got.Path)
		}
	}
}

func TestThreadsLinkHosts(t *testing.T) {
	cases := map[string]bool{
		"https://www.threads.com/@me/post/1": true,
		"https://threads.net/@me/post/1":     true,
		"http://threads.com/@me/post/1":      false,
		"https://@threads.com/x":             false,
		"https://evilthreads.com/x":          false,
		"https://threads.com.evil.test/x":    false,
		"://bad":                             false,
	}
	for link, ok := range cases {
		if got := threadsLink(link) != ""; got != ok {
			t.Errorf("%s: %v, want %v", link, got, ok)
		}
	}
}

// pagedQueries reads two pages with read, the second after the cursor
// "CUR", and gives the queries of the reads whose path ends with suffix.
func pagedQueries(t *testing.T, read ownReader, queries func() []string) (first, second string) {
	t.Helper()
	_, _, _ = read(t.Context(), "")
	n := len(queries())
	_, _, _ = read(t.Context(), "CUR")
	qs := queries()
	if n == 0 || len(qs) <= n {
		t.Fatalf("reads %v", qs)
	}
	return qs[n-1], qs[len(qs)-1]
}

func TestOwnReadersPageByTheCursor(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	check := func(t *testing.T, key, first, second string) {
		t.Helper()
		if strings.Contains(first, key+"=") || !strings.Contains(second, key+"=CUR") {
			t.Fatalf("first %q, second %q", first, second)
		}
	}
	t.Run("mastodon", func(t *testing.T) {
		n := mastodonNet(t)
		qs := func() []string {
			var q []string
			for _, c := range n.calls {
				if strings.HasSuffix(c.path, "/statuses") {
					q = append(q, c.query)
				}
			}
			return q
		}
		first, second := pagedQueries(t, mastodonOwn(mastodonCommentChannel(n), secretResolver), qs)
		check(t, "max_id", first, second)
	})
	t.Run("threads", func(t *testing.T) {
		g := newGraph(t)
		atClock(t, t0)
		qs := func() []string {
			var q []string
			for _, r := range g.reqs {
				if strings.HasSuffix(r.Path, "/threads") {
					q = append(q, r.Query)
				}
			}
			return q
		}
		first, second := pagedQueries(t, threadsOwn(thChannel(), thResolve(t0.Add(-time.Hour), t0.Add(50*24*time.Hour))), qs)
		check(t, "after", first, second)
	})
	t.Run("instagram", func(t *testing.T) {
		m := newIG(t)
		atClock(t, t0)
		qs := func() []string {
			var q []string
			for _, r := range m.reqs {
				if strings.HasSuffix(r.Path, "/media") {
					q = append(q, r.Query)
				}
			}
			return q
		}
		first, second := pagedQueries(t, instagramOwn(igChannel("https://media.example.com/k/"), igResolve(t0.Add(-time.Hour), t0.Add(50*24*time.Hour))), qs)
		check(t, "after", first, second)
	})
	t.Run("facebook", func(t *testing.T) {
		m := newMeta(t)
		qs := func() []string {
			var q []string
			for _, r := range m.reqs {
				if strings.HasSuffix(r.Path, "/feed") {
					q = append(q, r.Query)
				}
			}
			return q
		}
		first, second := pagedQueries(t, facebookOwn(fbChannel(), fbResolve), qs)
		check(t, "after", first, second)
	})
}

// A container Meta calls published whose post the lookup does not find
// cannot be told.
func TestInstagramPublishedButNotFoundIsUnclear(t *testing.T) {
	m := newIG(t)
	d := igChannel("https://media.example.com/k/")
	t0 := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	atClock(t, t0.Add(10*time.Minute))
	resolve := igResolve(t0.Add(-time.Hour), t0.Add(50*24*time.Hour))
	p := store.Part{N: 1, Status: store.PartUnknown, Ref: "17900000000000001", HandleAt: t0, FirstTriedAt: t0, TriedAt: t0}
	m.feed = `{"data":[],"paging":{}}`
	m.statuses = []string{"PUBLISHED"}
	chk, err := Check(t.Context(), d, Content{Body: "a caption"}, p, resolve)
	if err != nil || chk.Outcome != Unclear || !strings.Contains(string(chk.Why), "published") {
		t.Fatalf("%+v %v", chk, err)
	}
}
