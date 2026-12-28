package dest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// The send of one part and the check after a lost answer
// (docs/design/idempotent-publish.md, "Tests the builder writes"). The
// stand-ins are those of the channel tests; each cites the page it
// follows.

// atClock sets the clock of the sends and the checks to t0 and returns a
// way to move it.
func atClock(t *testing.T, t0 time.Time) *time.Time {
	t.Helper()
	now := t0
	old := chainNow
	chainNow = func() time.Time { return now }
	t.Cleanup(func() { chainNow = old })
	return &now
}

// sendOne sends c to d as the one part p through SendOnce and Publish,
// and returns the parts as each save saw them.
func sendOne(t *testing.T, d *store.Channel, c Content, p *store.Part, resolve ResolveToken) ([]store.Part, *Result, error) {
	t.Helper()
	var saves []store.Part
	res, err := SendOnce(d, c, p, "sch_1", func() error { saves = append(saves, *p); return nil },
		func(ct Content) (*Result, error) { return Publish(t.Context(), d, ct, resolve) })
	return saves, res, err
}

// 2 and 21. Folder: the path is saved before the write; the check finds
// the file with the same bytes, a missing file is absent and written again
// at the same path, other bytes or a link cannot tell, and a saved path
// outside the folder is refused.
func TestFolderHandleIsThePath(t *testing.T) {
	dir := t.TempDir()
	d := &store.Channel{Name: "out", Provider: store.File, Dir: dir}
	c := Content{Name: "launch", Body: "hello"}
	p := store.Part{N: 1, Status: store.PartNotSent}
	saves, _, err := sendOne(t, d, c, &p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if saves[0].Status != store.PartSending || saves[0].Path == "" || saves[0].Path != p.Path {
		t.Fatalf("first save %+v", saves[0])
	}
	check := func() Outcome {
		t.Helper()
		chk, err := Check(t.Context(), d, c, p, nil)
		if err != nil {
			t.Fatal(err)
		}
		return chk.Outcome
	}
	if o := check(); o != Found {
		t.Fatalf("same bytes: %s", o)
	}
	if err := os.Remove(p.Path); err != nil {
		t.Fatal(err)
	}
	if o := check(); o != AbsentByHandle {
		t.Fatalf("no file: %s", o)
	}
	path := p.Path
	if _, _, err := sendOne(t, d, c, &p, nil); err != nil || p.Path != path {
		t.Fatalf("resend %v at %q, want %q", err, p.Path, path)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("%d files", len(ents))
	}
	if err := os.WriteFile(p.Path, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if o := check(); o != Unclear {
		t.Fatalf("other bytes: %s", o)
	}

	// a saved path outside the folder
	elsewhere := filepath.Join(t.TempDir(), "x.md")
	q := store.Part{N: 1, Status: store.PartUnknown, Path: elsewhere}
	if chk, _ := Check(t.Context(), d, c, q, nil); chk.Outcome != Unclear {
		t.Fatalf("outside: %s", chk.Outcome)
	}
	if _, _, err := sendOne(t, d, c, &q, nil); codeOf(err) != "CONFIRM_REQUIRED" {
		t.Fatalf("outside write: %v", err)
	}
	if _, err := os.Stat(elsewhere); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote outside the folder")
	}
}

// 21. A link in place of the saved file, or a folder on the way that
// resolves elsewhere: CONFIRM_REQUIRED and no write.
func TestFolderNeverFollowsALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on Windows")
	}
	dir, other := t.TempDir(), t.TempDir()
	d := &store.Channel{Name: "out", Provider: store.File, Dir: dir}
	c := Content{Name: "launch", Body: "hello"}
	target := filepath.Join(other, "target.md")
	link := filepath.Join(dir, "20261228T090000Z_launch.md")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	p := store.Part{N: 1, Status: store.PartUnknown, Path: link}
	if chk, _ := Check(t.Context(), d, c, p, nil); chk.Outcome != Unclear {
		t.Fatalf("link: %s", chk.Outcome)
	}
	if _, _, err := sendOne(t, d, c, &p, nil); codeOf(err) != "CONFIRM_REQUIRED" {
		t.Fatalf("write through a link: %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote through the link")
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Symlink(other, sub); err != nil {
		t.Fatal(err)
	}
	q := store.Part{N: 1, Status: store.PartUnknown, Path: filepath.Join(sub, "x.md")}
	if chk, _ := Check(t.Context(), d, c, q, nil); chk.Outcome != Unclear {
		t.Fatalf("folder elsewhere: %s", chk.Outcome)
	}
	if _, _, err := sendOne(t, d, c, &q, nil); codeOf(err) != "CONFIRM_REQUIRED" {
		t.Fatalf("write in a folder elsewhere: %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "x.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote in the folder elsewhere")
	}
}

// 3. Bluesky (stand-in after the createRecord and getRecord lexicons): a
// single post carries a saved record key; a record with it is found with
// its uri and cid and no createRecord; RecordNotFound is absent, and the
// resend makes one createRecord with the same key.
func TestBlueskySinglePostHandle(t *testing.T) {
	s := newSocial(t)
	d := skyChannel()
	p := store.Part{N: 1, Status: store.PartNotSent}
	saves, _, err := sendOne(t, d, Content{Body: "one post"}, &p, secretResolver)
	if err != nil || saves[0].RKey == "" || s.postReqs()[0].Body["rkey"] != saves[0].RKey {
		t.Fatalf("err %v, saves %+v", err, saves)
	}
	chk, err := Check(t.Context(), d, Content{Body: "one post"}, p, secretResolver)
	if err != nil || chk.Outcome != Found || chk.RemoteID == "" || chk.CID == "" || len(s.postReqs()) != 1 {
		t.Fatalf("found: %+v %v, %d posts", chk, err, len(s.postReqs()))
	}
	q := store.Part{N: 1, Status: store.PartUnknown, RKey: "3kaaaaaaaaaa2", TriedAt: time.Now()}
	chk, _ = Check(t.Context(), d, Content{Body: "two"}, q, secretResolver)
	if chk.Outcome != AbsentByHandle {
		t.Fatalf("absent: %+v", chk)
	}
	if _, _, err := sendOne(t, d, Content{Body: "two"}, &q, secretResolver); err != nil {
		t.Fatal(err)
	}
	rs := s.postReqs()
	if len(rs) != 2 || rs[1].Body["rkey"] != "3kaaaaaaaaaa2" {
		t.Fatalf("%d posts, rkey %v", len(rs), rs[len(rs)-1].Body["rkey"])
	}
}

// 1. Mastodon: a single post whose answer is cut after the request went
// out ends unknown, TIMEOUT, after exactly one request, with its key.
func TestALostAnswerLeavesThePartUnknown(t *testing.T) {
	s := newSocial(t)
	s.hangAt = 1
	httpClient.Timeout = 300 * time.Millisecond // trustTestServer gave a copy
	p := store.Part{N: 1, Status: store.PartNotSent}
	_, _, err := sendOne(t, tootChannel(s), Content{Body: "one post"}, &p, secretResolver)
	if codeOf(err) != "TIMEOUT" && !errors.Is(err, ErrTimeout) {
		t.Fatalf("err %v", err)
	}
	if p.Status != store.PartUnknown || len(s.postReqs()) != 1 || s.postReqs()[0].Key != p.Key || p.Key == "" {
		t.Fatalf("part %+v, %d requests", p, len(s.postReqs()))
	}
}

// 4 and 16. Mastodon (stand-in after Statuses and Accounts): within 55
// minutes of the first send with the key (an hour, less a margin), the
// repeat is safe and nothing is read; past them, and at 1 hour and 1 second, a lookup of the own statuses runs, and a
// status in the window with the same text, as HTML, is found. The hour
// counts from HandleAt, not from the last try; the window runs from the
// first try minus 2 minutes to the last try plus 10 minutes.
func TestMastodonKeyWindowThenLookup(t *testing.T) {
	s := newSocial(t)
	d := tootChannel(s)
	t0 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	now := atClock(t, t0)
	c := Content{Body: "Launch day!\nSee you there & bring friends"}
	p := store.Part{N: 1, Status: store.PartNotSent}
	if _, _, err := sendOne(t, d, c, &p, secretResolver); err != nil {
		t.Fatal(err)
	}
	p.Status = store.PartUnknown
	*now = t0.Add(50 * time.Minute) // a resend 50 minutes after the first
	key := p.Key
	if _, _, err := sendOne(t, d, c, &p, secretResolver); err != nil || p.Key != key || !p.HandleAt.Equal(t0) {
		t.Fatalf("resend: %v, key %q, handle at %v", err, p.Key, p.HandleAt)
	}
	p.Status = store.PartUnknown
	*now = t0.Add(54 * time.Minute)
	chk, err := Check(t.Context(), d, c, p, secretResolver)
	if err != nil || chk.Outcome != AbsentByHandle || s.count("/api/v1/accounts/verify_credentials") != 0 {
		t.Fatalf("within 55 minutes: %+v %v", chk, err)
	}
	// past 55 minutes the key is not counted on: a lookup
	*now = t0.Add(56 * time.Minute)
	chk, err = Check(t.Context(), d, c, p, secretResolver)
	if err != nil || chk.Outcome != AbsentByLookup || s.count("/api/v1/accounts/verify_credentials") != 1 {
		t.Fatalf("after 55 minutes: %+v %v", chk, err)
	}
	*now = t0.Add(time.Hour + time.Second)
	s.own = []string{`[` +
		`{"id":"30","created_at":"2026-12-28T09:55:00.000Z","content":"<p>Launch day!<br>See you there &amp; bring friends</p>","url":"` + s.srv.URL + `/@me/30"},` +
		`{"id":"20","created_at":"2026-12-28T08:57:00.000Z","content":"<p>Launch day!<br>See you there &amp; bring friends</p>","url":"` + s.srv.URL + `/@me/20"}` +
		`]`}
	chk, err = Check(t.Context(), d, c, p, secretResolver)
	if err != nil || chk.Outcome != Found || chk.RemoteID != "30" {
		t.Fatalf("lookup: %+v %v", chk, err)
	}
	if s.count("/api/v1/accounts/42/statuses") != 2 {
		t.Fatal("the own statuses were not read")
	}
}

// Review note: a part the store step moved has an empty HandleAt; it is
// past its window, so the check looks it up and never repeats its key.
func TestAnUndatedKeyIsLookedUp(t *testing.T) {
	s := newSocial(t)
	d := tootChannel(s)
	t0 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	atClock(t, t0.Add(5*time.Minute))
	for _, p := range []store.Part{
		{N: 2, Status: store.PartUnknown, TriedAt: t0},           // a chain part of before keys were kept
		{N: 1, Status: store.PartUnknown, TriedAt: t0, Key: "k"}, // a key with no date
	} {
		s.own = []string{`[{"id":"9","created_at":"2026-12-28T08:00:00.000Z","content":"<p>old</p>"}]`}
		chk, err := Check(t.Context(), d, Content{Body: "text"}, p, secretResolver)
		if err != nil || chk.Outcome != AbsentByLookup {
			t.Fatalf("part %+v: %+v %v", p, chk, err)
		}
	}
	if s.count("/api/v1/accounts/42/statuses") != 2 || len(s.postReqs()) != 0 {
		t.Fatalf("%d reads, %d posts", s.count("/api/v1/accounts/42/statuses"), len(s.postReqs()))
	}
}

// 18. A Mastodon chain part saved before keys were kept repeats with the
// item ID, "-" and the part number: the key it went out with.
func TestAnOldMastodonPartKeepsItsKey(t *testing.T) {
	d := &store.Channel{Name: "toot", Provider: store.Mastodon, Server: "https://social.example"}
	p := store.Part{N: 3, Status: store.PartUnknown}
	if err := Prepare(d, "essay", &p, "sch_7", time.Now()); err != nil || p.Key != "sch_7-3" {
		t.Fatalf("key %q %v", p.Key, err)
	}
	q := store.Part{N: 1, Status: store.PartNotSent}
	if err := Prepare(d, "essay", &q, "sch_7", time.Now()); err != nil || len(q.Key) != 32 {
		t.Fatalf("new key %q %v", q.Key, err)
	}
}

// 5 and 16. Threads (stand-in after Troubleshooting): within 24 hours of
// the container's creation the saved container is published again and the
// stand-in answers the post it made; the 24 hours count from the
// creation, not from the last try; after them the own threads are read.
func TestThreadsContainerWindowThenLookup(t *testing.T) {
	g := newGraph(t)
	d := thChannel()
	t0 := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	now := atClock(t, t0)
	resolve := thResolve(t0.Add(-time.Hour), t0.Add(50*24*time.Hour))
	c := Content{Body: "hello threads"}
	p := store.Part{N: 1, Status: store.PartNotSent}
	if _, _, err := sendOne(t, d, c, &p, resolve); err != nil || p.Ref == "" || !p.HandleAt.Equal(t0) {
		t.Fatalf("send: %v, part %+v", err, p)
	}
	first := p.RemoteID
	p.Status = store.PartUnknown
	*now = t0.Add(23 * time.Hour)
	p.TriedAt = *now // a try long after the container was made
	if chk, _ := Check(t.Context(), d, c, p, resolve); chk.Outcome != AbsentByHandle {
		t.Fatalf("within 24 hours: %+v", chk)
	}
	if _, _, err := sendOne(t, d, c, &p, resolve); err != nil || p.RemoteID != first || len(g.containers()) != 1 {
		t.Fatalf("resend: %v, id %q (want %q), %d containers", err, p.RemoteID, first, len(g.containers()))
	}
	p.Status = store.PartUnknown
	*now = t0.Add(24*time.Hour + time.Second)
	g.own = `{"data":[{"id":"1800777","text":"hello threads","timestamp":"` + t0.Add(23*time.Hour).Format(facebookTimeForm) +
		`","permalink":"https://www.threads.com/@example_handle/post/X"}],"paging":{}}`
	chk, err := Check(t.Context(), d, c, p, resolve)
	if err != nil || chk.Outcome != Found || chk.RemoteID != "1800777" {
		t.Fatalf("lookup: %+v %v", chk, err)
	}
}

// 6. Instagram (stand-in after Content publishing): a PUBLISHED container
// makes no media_publish and is found by the lookup of the own media;
// EXPIRED leads to the lookup.
func TestInstagramPublishedContainerIsFound(t *testing.T) {
	m := newIG(t)
	d := igChannel("https://media.example.com/k/")
	t0 := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	atClock(t, t0.Add(10*time.Minute))
	resolve := igResolve(t0.Add(-time.Hour), t0.Add(50*24*time.Hour))
	p := store.Part{N: 1, Status: store.PartUnknown, Ref: "17900000000000001", HandleAt: t0, FirstTriedAt: t0, TriedAt: t0}
	m.feed = `{"data":[{"id":"18000000000000009","caption":"a caption","permalink":"https://www.instagram.com/p/X/","timestamp":"` +
		t0.Add(time.Minute).Format(facebookTimeForm) + `"}],"paging":{}}`
	for _, st := range []string{"PUBLISHED", "EXPIRED"} {
		m.statuses = []string{st}
		chk, err := Check(t.Context(), d, Content{Body: "a caption"}, p, resolve)
		if err != nil || chk.Outcome != Found || chk.RemoteID != "18000000000000009" {
			t.Fatalf("%s: %+v %v", st, chk, err)
		}
	}
	for _, r := range m.reqs {
		if strings.HasSuffix(r.Path, "/media_publish") {
			t.Fatal("a check published")
		}
	}
	m.statuses = []string{"FINISHED"}
	if chk, _ := Check(t.Context(), d, Content{Body: "a caption"}, p, resolve); chk.Outcome != AbsentByHandle {
		t.Fatalf("finished: %+v", chk)
	}
}

// 7. Facebook (stand-in after Page feed): a Page post in the window with
// the same text is found; a visitor's post with the same text (another
// from.id) is not, and a post with is_published false is not.
func TestFacebookLookupKeepsThePagesOwnPosts(t *testing.T) {
	m := newMeta(t)
	d := fbChannel()
	t0 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	atClock(t, t0.Add(5*time.Minute))
	p := store.Part{N: 1, Status: store.PartUnknown, FirstTriedAt: t0, TriedAt: t0}
	at := t0.Add(time.Minute).Format(facebookTimeForm)
	visitor := `{"id":"555_1","message":"launch","created_time":"` + at + `","from":{"id":"777","name":"A visitor"}}`
	hidden := `{"id":"` + fbPage + `_2","message":"launch","created_time":"` + at + `","is_published":false,"from":{"id":"` + fbPage + `"}}`
	own := `{"id":"` + fbPage + `_3","message":"launch","created_time":"` + at + `","from":{"id":"` + fbPage + `"},"permalink_url":"https://www.facebook.com/x/posts/3"}`
	feed := "/v27.0/" + fbPage + "/feed"
	m.answer[feed] = `{"data":[` + visitor + `,` + hidden + `],"paging":{}}`
	chk, err := Check(t.Context(), d, Content{Body: "launch"}, p, fbResolve)
	if err != nil || chk.Outcome != AbsentByLookup {
		t.Fatalf("a visitor's or a hidden post: %+v %v", chk, err)
	}
	m.answer[feed] = `{"data":[` + visitor + `,` + own + `],"paging":{}}`
	chk, err = Check(t.Context(), d, Content{Body: "launch"}, p, fbResolve)
	if err != nil || chk.Outcome != Found || chk.RemoteID != fbPage+"_3" || chk.URL != "https://www.facebook.com/x/posts/3" {
		t.Fatalf("the Page's post: %+v %v", chk, err)
	}
}

// 8. LinkedIn and Telegram: the check makes no request (a resolver call
// would fail the test) and cannot tell.
func TestNoReadNoRequest(t *testing.T) {
	never := func(string, string, string) (Login, error) {
		t.Fatal("the check asked for a credential")
		return Login{}, nil
	}
	for _, d := range []*store.Channel{
		{Name: "li", Provider: store.LinkedIn, Credential: "credential:li"},
		{Name: "tg", Provider: store.Telegram, Chat: "1", Credential: "credential:tg"},
	} {
		chk, err := Check(t.Context(), d, Content{Body: "x"}, store.Part{N: 1, Status: store.PartUnknown, TriedAt: time.Now()}, never)
		if err != nil || chk.Outcome != Unclear || chk.Why == "" {
			t.Fatalf("%s: %+v %v", d.Provider, chk, err)
		}
	}
}

// 9. The lookup's rules: two matches, a read that does not reach the
// window's start in 3 pages, a check before the settle time and a refused
// read each cannot tell; a complete read with no match after the settle
// time is absent.
func TestLookupRules(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	p := store.Part{N: 1, Status: store.PartUnknown, FirstTriedAt: t0, TriedAt: t0}
	post := func(min int, text string) ownPost {
		return ownPost{ID: fmt.Sprint(min), Text: text, At: t0.Add(time.Duration(min) * time.Minute)}
	}
	pages := func(ps ...[]ownPost) ownReader {
		calls := 0
		return func(context.Context, string) ([]ownPost, string, error) {
			calls++
			if calls > len(ps) {
				t.Fatal("read past the pages")
			}
			next := "more"
			if calls == len(ps) {
				next = ""
			}
			return ps[calls-1], next, nil
		}
	}
	old := []ownPost{post(-30, "older")}
	cases := []struct {
		name string
		read ownReader
		now  time.Time
		want Outcome
	}{
		{"one match", pages([]ownPost{post(1, "hi"), post(-30, "x")}), t0.Add(5 * time.Minute), Found},
		{"two matches", pages([]ownPost{post(1, "hi"), post(-1, "hi")}, old), t0.Add(5 * time.Minute), Unclear},
		{"before the window", pages([]ownPost{post(-3, "hi")}, old), t0.Add(5 * time.Minute), AbsentByLookup},
		{"after the window", pages([]ownPost{post(11, "hi")}, old), t0.Add(15 * time.Minute), AbsentByLookup},
		{"inside the edges", pages([]ownPost{post(9, "hi")}, old), t0.Add(15 * time.Minute), Found},
		{"incomplete", func(context.Context, string) ([]ownPost, string, error) {
			return []ownPost{post(1, "other")}, "more", nil
		}, t0.Add(5 * time.Minute), Unclear},
		{"too soon", pages(old), t0.Add(time.Minute), Unclear},
		{"refused", func(context.Context, string) ([]ownPost, string, error) {
			return nil, "", &refused{out.Errorf("HTTP 403")}
		}, t0.Add(5 * time.Minute), Unclear},
		{"absent", pages([]ownPost{post(1, "other")}, old), t0.Add(5 * time.Minute), AbsentByLookup},
		{"a time that does not read", pages([]ownPost{{ID: "x", Text: "other"}}), t0.Add(5 * time.Minute), Unclear},
	}
	for _, c := range cases {
		chk, err := lookup(t.Context(), c.read, "hi", p, c.now)
		if err != nil || chk.Outcome != c.want {
			t.Errorf("%s: %+v %v, want %s", c.name, chk, err, c.want)
		}
	}
}

// A server that answers with IDs in another form than Mastodon's digits
// (Pleroma, Akkoma, GoToSocial) cannot be looked up yet: the check ends
// refused or unclear, never absent, so a rerun does not send again.
func TestMastodonLookupWithLetterIDsIsNeverAbsent(t *testing.T) {
	s := newSocial(t)
	s.accountID = "AbC9xYz12QwErT"
	s.own = []string{`[{"id":"AbC9xYz12QwErU","created_at":"2026-12-28T09:01:00.000Z","content":"<p>one post</p>"}]`}
	d := tootChannel(s)
	t0 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	now := atClock(t, t0)
	c := Content{Body: "one post"}
	p := store.Part{N: 1, Status: store.PartNotSent}
	if _, _, err := sendOne(t, d, c, &p, secretResolver); err != nil {
		t.Fatal(err)
	}
	p.Status = store.PartUnknown
	*now = t0.Add(2 * time.Hour)
	chk, err := Check(t.Context(), d, c, p, secretResolver)
	if err == nil && (chk == nil || chk.Outcome != Unclear) {
		t.Fatalf("check %+v, want refused or unclear", chk)
	}
}

// A digit account whose statuses carry letter IDs: the own status with
// the same text may be the post, so the lookup is unclear, never absent.
func TestMastodonLookupWithLetterStatusIDsIsUnclear(t *testing.T) {
	s := newSocial(t)
	s.own = []string{`[{"id":"AbC9xYz12QwErU","created_at":"2026-12-28T09:01:00.000Z","content":"<p>one post</p>"}]`}
	d := tootChannel(s)
	t0 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	now := atClock(t, t0)
	c := Content{Body: "one post"}
	p := store.Part{N: 1, Status: store.PartNotSent}
	if _, _, err := sendOne(t, d, c, &p, secretResolver); err != nil {
		t.Fatal(err)
	}
	p.Status = store.PartUnknown
	*now = t0.Add(2 * time.Hour)
	chk, err := Check(t.Context(), d, c, p, secretResolver)
	if err != nil || chk == nil || chk.Outcome != Unclear {
		t.Fatalf("check %+v %v, want unclear", chk, err)
	}
}

// An own post whose ID does not read makes the lookup unclear inside the
// window; one older than the window does not count.
func TestLookupOwnPostWithABadIDIsUnclearInTheWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	p := store.Part{N: 1, Status: store.PartUnknown, TriedAt: t0, FirstTriedAt: t0}
	read := func(ps []ownPost) ownReader {
		return func(context.Context, string) ([]ownPost, string, error) { return ps, "", nil }
	}
	in := []ownPost{{At: t0.Add(time.Minute), BadID: true}}
	chk, err := lookup(t.Context(), read(in), "one post", p, t0.Add(time.Hour))
	if err != nil || chk.Outcome != Unclear {
		t.Fatalf("in the window: %+v %v, want unclear", chk, err)
	}
	old := []ownPost{{At: t0.Add(-time.Hour), BadID: true}}
	chk, err = lookup(t.Context(), read(old), "one post", p, t0.Add(time.Hour))
	if err != nil || chk.Outcome != AbsentByLookup {
		t.Fatalf("before the window: %+v %v, want absent", chk, err)
	}
}
