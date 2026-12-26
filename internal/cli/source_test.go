package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// fakeWebFeed stands in for a site's feed: the items it lists now, newest
// first, the validators it gives, and the ones each read sent.
type fakeWebFeed struct {
	mu    sync.Mutex
	items []dest.WebFeedItem
	etag  string
	more  bool
	err   error
	sent  []string // the If-None-Match of each read
}

func (f *fakeWebFeed) set(items ...dest.WebFeedItem) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = items
}

func (f *fakeWebFeed) reads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

func useFakeFeed(t *testing.T) *fakeWebFeed {
	t.Helper()
	f := &fakeWebFeed{}
	old := fetchWebFeed
	fetchWebFeed = func(_ context.Context, _, etag, _ string) (*dest.WebFeed, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.sent = append(f.sent, etag)
		if f.err != nil {
			return nil, f.err
		}
		if f.etag != "" && etag == f.etag {
			return &dest.WebFeed{NotModified: true, ETag: etag}, nil
		}
		return &dest.WebFeed{Items: append([]dest.WebFeedItem(nil), f.items...), More: f.more, ETag: f.etag}, nil
	}
	t.Cleanup(func() { fetchWebFeed = old })
	return f
}

func feedItem(key, title string) dest.WebFeedItem {
	return dest.WebFeedItem{Key: key, Title: title, Link: "https://blog.example/" + key}
}

func loadSource(t *testing.T, name string) *store.Source {
	t.Helper()
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	s := st.Sources[name]
	if s == nil {
		t.Fatalf("no source %s", name)
	}
	return s
}

// rewind makes the last read of source name lie two hours back, so the
// next one is due and allowed.
func rewind(t *testing.T, name string) {
	t.Helper()
	if err := store.Update(func(s *store.State) error {
		s.Sources[name].LastCheck = s.Sources[name].LastCheck.Add(-2 * time.Hour)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, string(b))
	}
	return bodies
}

func sourceData(t *testing.T, args ...string) map[string]any {
	t.Helper()
	return runJSON(t, 0, args...)["data"].(map[string]any)
}

// The first read takes the items there are and posts none.
func TestSourceFirstReadPostsNothing(t *testing.T) {
	outDir := setupJobs(t)
	f := useFakeFeed(t)
	f.set(feedItem("b", "B"), feedItem("a", "A"))
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	d := sourceData(t, "source", "pull", "blog")
	if d["status"] != "seeded" || d["new"] != 2.0 || len(d["posts"].([]any)) != 0 {
		t.Fatalf("first read %v", d)
	}
	st, _ := store.Load()
	if len(st.Posts) != 1 || len(st.Items) != 0 {
		t.Fatalf("the first read made posts %d, items %d", len(st.Posts), len(st.Items))
	}
	run(t, 0, "schedule", "start", "--once")
	if got := filesIn(t, outDir); len(got) != 0 {
		t.Fatalf("published %v", got)
	}
	if src := loadSource(t, "blog"); !src.Seeded || len(src.Seen) != 2 {
		t.Fatalf("source %+v", src)
	}
}

// A new item becomes one post, sent by the scheduler in the same round,
// and never again: not on the next round, and not after a restart.
func TestSourceNewItemPostsOnceAcrossRestarts(t *testing.T) {
	outDir := setupJobs(t)
	f := useFakeFeed(t)
	f.set(feedItem("a", "A"))
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	run(t, 0, "schedule", "start", "--once") // the first read
	f.set(feedItem("b", "Bee & co"), feedItem("a", "A"))
	rewind(t, "blog")
	d := sourceData(t, "schedule", "start", "--once")
	srcs := d["sources"].([]any)
	if len(srcs) != 1 || srcs[0].(map[string]any)["new"] != 1.0 || len(d["ran"].([]any)) != 1 {
		t.Fatalf("round %v", d)
	}
	got := filesIn(t, outDir)
	if len(got) != 1 || !strings.Contains(got[0], "Bee & co\nhttps://blog.example/b") {
		t.Fatalf("published %q", got)
	}
	// the next round, at once: the source is not due, nothing is sent
	run(t, 0, "schedule", "start", "--once")
	if f.reads() != 2 {
		t.Fatalf("the feed was read %d times; it is not due", f.reads())
	}
	// a restart: a new process opens the store afresh
	store.Close()
	rewind(t, "blog")
	run(t, 0, "schedule", "start", "--once")
	if got := filesIn(t, outDir); len(got) != 1 {
		t.Fatalf("published again after a restart: %q", got)
	}
	if src := loadSource(t, "blog"); src.Posted != 1 || src.LastError != "" {
		t.Fatalf("source %+v", src)
	}
}

// An item listed twice in one read, or a key seen before under another
// title, gives one post.
func TestSourceDuplicateKeys(t *testing.T) {
	setupJobs(t)
	f := useFakeFeed(t)
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	f.set(feedItem("old", "Old"))
	run(t, 0, "source", "pull", "blog")
	rewind(t, "blog")
	f.set(feedItem("new", "New"), feedItem("new", "New again"), feedItem("old", "Old, retitled"))
	d := sourceData(t, "source", "pull", "blog")
	if d["new"] != 1.0 || len(d["posts"].([]any)) != 1 {
		t.Fatalf("read %v", d)
	}
	st, _ := store.Load()
	if len(st.Items) != 1 {
		t.Fatalf("%d scheduled items", len(st.Items))
	}
}

// --no-publish keeps the posts and schedules nothing.
func TestSourceNoPublish(t *testing.T) {
	outDir := setupJobs(t)
	f := useFakeFeed(t)
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1", "--no-publish")
	run(t, 0, "source", "pull", "blog")
	rewind(t, "blog")
	f.set(feedItem("a", "A"))
	d := sourceData(t, "source", "pull", "blog")
	p := d["posts"].([]any)[0].(map[string]any)
	if len(p["scheduled"].([]any)) != 0 || len(p["not_sent"].([]any)) != 1 {
		t.Fatalf("post %v", p)
	}
	st, _ := store.Load()
	post := st.Posts[p["post"].(string)]
	if post == nil || post.Body != "A\nhttps://blog.example/a" || len(st.Items) != 0 {
		t.Fatalf("post %+v, items %d", post, len(st.Items))
	}
	run(t, 0, "schedule", "start", "--once")
	if got := filesIn(t, outDir); len(got) != 0 {
		t.Fatalf("published %q", got)
	}
}

// A protected channel in --to needs a person's --yes and refuses an AI
// agent; a post from the feed is never sent to it by itself.
func TestSourceProtectedChannel(t *testing.T) {
	usual := filepath.Join(t.TempDir(), ".kongkow")
	t.Setenv("KONGKOW_HOME", usual)
	store.Close()
	t.Cleanup(store.Close)
	dir := t.TempDir()
	f := useFakeFeed(t)
	run(t, 0, "channel", "file", "add", "open", "--dir", dir)
	run(t, 0, "channel", "file", "add", "safe", "--dir", dir, "--protected")
	add := []string{"source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "open,safe"}

	env := runJSON(t, out.ExitPolicy, add...)
	if e, _ := env["error"].(map[string]any); e["code"] != "PROTECTED_CHANNEL" {
		t.Fatalf("a person without --yes: %v", env["error"])
	}
	asAgent(t, usual)
	needsPersonRun(t, append(add, "--yes")...)
	if st, _ := store.Load(); len(st.Sources) != 0 {
		t.Fatal("a refused add saved the source")
	}
	run(t, 0, "source", "add", "mine", "--url", "https://blog.example/feed.xml", "--to", "open") // an agent, no protected channel
	t.Setenv("KONGKOW_TEST_AGENT", "")
	os.Unsetenv("KONGKOW_TEST_AGENT")

	run(t, 0, append(add, "--yes")...)
	run(t, 0, "source", "pull", "blog")
	rewind(t, "blog")
	f.set(feedItem("a", "A"))
	d := sourceData(t, "source", "pull", "blog")
	p := d["posts"].([]any)[0].(map[string]any)
	sched, notSent := p["scheduled"].([]any), p["not_sent"].([]any)
	if len(sched) != 1 || sched[0] != "open" || len(notSent) != 1 || notSent[0].(map[string]any)["channel"] != "safe" {
		t.Fatalf("post %v", p)
	}
	st, _ := store.Load()
	for _, it := range st.Items {
		if it.Channel == "safe" {
			t.Fatalf("an item for the protected channel: %+v", it)
		}
	}
}

// A new item whose link is not https gives no post, and says why; it is
// not offered again.
func TestSourceSkipsItemsWithoutHTTPS(t *testing.T) {
	setupJobs(t)
	f := useFakeFeed(t)
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	run(t, 0, "source", "pull", "blog")
	rewind(t, "blog")
	f.set(dest.WebFeedItem{Key: "plain", Title: "Plain", Skip: "the item's link is not https"})
	d := sourceData(t, "source", "pull", "blog")
	sk := d["skipped"].([]any)
	if len(d["posts"].([]any)) != 0 || len(sk) != 1 || sk[0].(map[string]any)["reason"] != "the item's link is not https" {
		t.Fatalf("read %v", d)
	}
	rewind(t, "blog")
	if d := sourceData(t, "source", "pull", "blog"); d["new"] != 0.0 {
		t.Fatalf("offered again: %v", d)
	}
}

// The validators of the last read are sent with the next; a feed that did
// not change makes no post and keeps them.
func TestSourceSendsValidators(t *testing.T) {
	setupJobs(t)
	f := useFakeFeed(t)
	f.etag = `"v1"`
	f.set(feedItem("a", "A"))
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	run(t, 0, "source", "pull", "blog")
	rewind(t, "blog")
	d := sourceData(t, "source", "pull", "blog")
	if d["status"] != "not_modified" || f.sent[0] != "" || f.sent[1] != `"v1"` {
		t.Fatalf("read %v, sent %q", d, f.sent)
	}
	if src := loadSource(t, "blog"); src.ETag != `"v1"` {
		t.Fatalf("etag %q", src.ETag)
	}
}

// A source is read at most once in 15 minutes by hand, and by the
// scheduler once in its --every; --every below 15 minutes is refused.
func TestSourceMinimumInterval(t *testing.T) {
	setupJobs(t)
	f := useFakeFeed(t)
	run(t, out.ExitUsage, "source", "add", "fast", "--url", "https://blog.example/feed.xml", "--to", "f1", "--every", "5m")
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1", "--every", "30m")
	run(t, 0, "source", "pull", "blog")
	env := runJSON(t, out.ExitConflict, "source", "pull", "blog")
	if e, _ := env["error"].(map[string]any); e["code"] != "SOURCE_TOO_SOON" {
		t.Fatalf("second read: %v", env["error"])
	}
	run(t, 0, "schedule", "start", "--once")
	if f.reads() != 1 {
		t.Fatalf("the feed was read %d times", f.reads())
	}
	now := time.Now().UTC()
	st, _ := store.Load()
	st.Sources["blog"].LastCheck = now.Add(-20 * time.Minute)
	if due := dueSources(st, now); len(due) != 0 {
		t.Fatalf("due after 20 of 30 minutes: %v", due)
	}
	st.Sources["blog"].LastCheck = now.Add(-30 * time.Minute)
	if due := dueSources(st, now); len(due) != 1 {
		t.Fatalf("not due after 30 minutes: %v", due)
	}
	st.Sources["blog"].Every = 1 // a store changed by hand: the minimum still holds
	st.Sources["blog"].LastCheck = now.Add(-5 * time.Minute)
	if due := dueSources(st, now); len(due) != 0 {
		t.Fatalf("due after 5 minutes: %v", due)
	}
}

// --dry-run reads the feed, shows the posts it would make, and changes
// nothing: the next real read still finds the item new.
func TestSourceCheckDryRun(t *testing.T) {
	setupJobs(t)
	f := useFakeFeed(t)
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	if d := sourceData(t, "source", "pull", "blog", "--dry-run"); d["status"] != "would_seed" {
		t.Fatalf("dry first read %v", d)
	}
	if src := loadSource(t, "blog"); src.Seeded || !src.LastCheck.IsZero() {
		t.Fatalf("a dry run wrote %+v", src)
	}
	run(t, 0, "source", "pull", "blog")
	rewind(t, "blog")
	f.set(feedItem("a", "A"))
	before, _ := os.ReadFile(store.DBPath())
	d := sourceData(t, "source", "pull", "blog", "--dry-run")
	p := d["posts"].([]any)[0].(map[string]any)
	if d["status"] != "would_read" || p["text"] != "A\nhttps://blog.example/a" || p["scheduled"].([]any)[0] != "f1" {
		t.Fatalf("dry read %v", d)
	}
	if after, _ := os.ReadFile(store.DBPath()); string(after) != string(before) {
		t.Fatal("a dry run changed the store")
	}
	if d := sourceData(t, "source", "pull", "blog"); d["new"] != 1.0 {
		t.Fatalf("real read %v", d)
	}
}

// A failed read is kept on the source and shown; it does not stop the
// scheduler's round, which still sends what is due.
func TestSourceFailedReadIsRecorded(t *testing.T) {
	outDir := setupJobs(t)
	f := useFakeFeed(t)
	f.err = errors.New("the feed answered 500")
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	addDue(t, "n1", "f1")
	run(t, 0, "schedule", "start", "--once")
	if got := filesIn(t, outDir); len(got) != 1 {
		t.Fatalf("the due item was not sent: %q", got)
	}
	d := sourceData(t, "source", "show", "blog")
	if d["last_error"] != "the feed answered 500" || d["seeded"] != false {
		t.Fatalf("show %v", d)
	}
	rewind(t, "blog")
	run(t, out.ExitError, "source", "pull", "blog")
}

// Renaming a channel renames it in its sources; removing it takes it out.
func TestSourceFollowsChannelRenameAndRemove(t *testing.T) {
	setupJobs(t)
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	run(t, 0, "channel", "file", "rename", "f1", "f2")
	if src := loadSource(t, "blog"); len(src.To) != 1 || src.To[0] != "f2" {
		t.Fatalf("to %v", src.To)
	}
	run(t, 0, "channel", "file", "remove", "f2")
	if src := loadSource(t, "blog"); len(src.To) != 0 {
		t.Fatalf("to %v", src.To)
	}
}

func TestSourceAddRefusals(t *testing.T) {
	setupJobs(t)
	for _, c := range []struct {
		exit int
		args []string
	}{
		{out.ExitUsage, []string{"--url", "http://blog.example/feed.xml", "--to", "f1"}},
		{out.ExitUsage, []string{"--url", "https://127.0.0.1/feed.xml", "--to", "f1"}},
		{out.ExitUsage, []string{"--to", "f1"}},
		{out.ExitUsage, []string{"--url", "https://blog.example/feed.xml"}},
		{out.ExitUsage, []string{"--url", "https://blog.example/feed.xml", "--to", "@g"}},
		{out.ExitNotFound, []string{"--url", "https://blog.example/feed.xml", "--to", "nope"}},
	} {
		run(t, c.exit, append([]string{"source", "add", "blog"}, c.args...)...)
	}
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	run(t, out.ExitConflict, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	if d := sourceData(t, "source", "list"); len(d["sources"].([]any)) != 1 {
		t.Fatalf("list %v", d)
	}
	run(t, 0, "source", "remove", "blog")
	run(t, out.ExitNotFound, "source", "show", "blog")
	run(t, out.ExitNotFound, "source", "pull", "blog")
}

// The seen list keeps the newest keys only, so the store stays bounded.
func TestSourceSeenListIsBounded(t *testing.T) {
	setupJobs(t)
	f := useFakeFeed(t)
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1", "--no-publish")
	for round := range store.SourceSeenMax/dest.WebFeedItems + 2 {
		var items []dest.WebFeedItem
		for i := range dest.WebFeedItems {
			items = append(items, feedItem(strings.Repeat("k", 1)+string(rune('a'+round%26))+time.Duration(round*1000+i).String(), "t"))
		}
		f.set(items...)
		if round > 0 {
			rewind(t, "blog")
		}
		run(t, 0, "source", "pull", "blog")
	}
	if src := loadSource(t, "blog"); len(src.Seen) != store.SourceSeenMax {
		t.Fatalf("seen %d", len(src.Seen))
	}
}

// One read makes at most maxSourcePosts posts, the oldest new items; the
// rest are taken and named in skipped, so a feed that changes every key
// at once cannot flood the channels.
func TestSourceCapsPostsPerRead(t *testing.T) {
	setupJobs(t)
	f := useFakeFeed(t)
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	run(t, 0, "source", "pull", "blog")
	rewind(t, "blog")
	var items []dest.WebFeedItem
	for i := 30; i > 0; i-- { // newest first
		items = append(items, feedItem(fmt.Sprintf("k%02d", i), "t"))
	}
	f.set(items...)
	d := sourceData(t, "source", "pull", "blog")
	posts := d["posts"].([]any)
	if d["new"] != 30.0 || len(posts) != maxSourcePosts || len(d["skipped"].([]any)) != 30-maxSourcePosts ||
		posts[0].(map[string]any)["link"] != "https://blog.example/k01" {
		t.Fatalf("read %v", d)
	}
	rewind(t, "blog")
	if d := sourceData(t, "source", "pull", "blog"); d["new"] != 0.0 {
		t.Fatalf("the skipped items came back: %v", d)
	}
}

// A source removed while the scheduler reads it is skipped: the round
// still sends what is due and exits 0.
func TestSourceRemovedDuringARound(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	old := fetchWebFeed
	fetchWebFeed = func(context.Context, string, string, string) (*dest.WebFeed, error) {
		if err := store.Update(func(s *store.State) error { delete(s.Sources, "blog"); return nil }); err != nil {
			t.Fatal(err)
		}
		return &dest.WebFeed{}, nil
	}
	t.Cleanup(func() { fetchWebFeed = old })
	addDue(t, "n1", "f1")
	run(t, 0, "schedule", "start", "--once")
	if got := filesIn(t, outDir); len(got) != 1 {
		t.Fatalf("the due item was not sent: %q", got)
	}
}

// A feed that lists 51 items oldest first: a new 52nd item is posted, and
// the source says the feed holds more than one read takes.
func TestSourceFeedOldestFirst(t *testing.T) {
	setupJobs(t)
	f := useFakeFeed(t)
	run(t, 0, "source", "add", "blog", "--url", "https://blog.example/feed.xml", "--to", "f1")
	page := func(n int) {
		var b strings.Builder
		b.WriteString(`<rss><channel>`)
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, `<item><title>t%d</title><link>https://blog.example/%d</link><pubDate>Mon, 02 Jan 2006 15:%02d:00 +0000</pubDate></item>`, i, i, i)
		}
		b.WriteString(`</channel></rss>`)
		items, more, err := dest.ParseWebFeed(strings.NewReader(b.String()))
		if err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		f.items, f.more = items, more
		f.mu.Unlock()
	}
	page(51)
	if d := sourceData(t, "source", "pull", "blog"); d["more"] != true {
		t.Fatalf("first read %v", d)
	}
	rewind(t, "blog")
	page(52)
	d := sourceData(t, "source", "pull", "blog")
	posts := d["posts"].([]any)
	if len(posts) != 1 || posts[0].(map[string]any)["link"] != "https://blog.example/52" {
		t.Fatalf("read %v", d)
	}
	if v := sourceData(t, "source", "show", "blog"); v["more"] != true {
		t.Fatalf("show %v", v)
	}
}
