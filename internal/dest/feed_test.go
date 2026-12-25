package dest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/sgnd/kongkow/internal/store"
)

// Stand-in answers, built by hand from each provider's documented response
// shape. No real account, post or token is in them.

// mastodonHomePage is GET /api/v1/timelines/home: an array of Status.
// Shape: https://docs.joinmastodon.org/methods/timelines/#home and
// https://docs.joinmastodon.org/entities/Status/
const mastodonHomePage = `[
 {"id":"109","created_at":"2026-12-24T10:00:00.000Z","spoiler_text":"",
  "content":"<p>Hello &amp; welcome<br>second line <a href=\"https://example.com/x\">example.com/x</a></p><p>next para</p><script>alert(1)</script>",
  "url":"https://mastodon.example/@alice/109",
  "account":{"acct":"alice","display_name":"Alice\u001b[31m Red"},
  "reblog":null},
 {"id":"108","created_at":"2026-12-24T09:00:00.000Z","spoiler_text":"","content":"","url":null,
  "account":{"acct":"bob@other.example","display_name":"Bob"},
  "reblog":{"id":"55","created_at":"2026-12-23T08:00:00.000Z","spoiler_text":"cw\u202etext",
   "content":"<p>boosted\u0007 post</p>","url":"javascript:alert(1)",
   "account":{"acct":"carol@far.example","display_name":"Carol"}}}
]`

// blueskyTimeline is app.bsky.feed.getTimeline's output.
// Shape: https://docs.bsky.app/docs/api/app-bsky-feed-get-timeline
const blueskyTimeline = `{"cursor":"1735000000000::bafyexample",
 "feed":[
  {"post":{"uri":"at://did:plc:alice/app.bsky.feed.post/3kabc","cid":"bafy1",
   "author":{"did":"did:plc:alice","handle":"alice.example","displayName":"Alice"},
   "record":{"$type":"app.bsky.feed.post","text":"plain\ttext\r\n\n\n\nafter","createdAt":"2026-12-24T10:00:00Z"},
   "indexedAt":"2026-12-24T10:00:01Z"}},
  {"post":{"uri":"at://did:plc:dan/app.bsky.feed.post/3kdef","cid":"bafy2",
   "author":{"did":"did:plc:dan","handle":"dan.example","displayName":""},
   "record":{"$type":"app.bsky.feed.post","text":"reposted","createdAt":"2026-12-23T10:00:00Z"},
   "indexedAt":"2026-12-23T10:00:01Z"},
   "reason":{"$type":"app.bsky.feed.defs#reasonRepost","by":{"did":"did:plc:eve","handle":"eve.example"},"indexedAt":"2026-12-24T11:00:00Z"}}
 ]}`

// feedServer answers each path with a fixed reply and records the query
// and the bearer of each call.
type feedServer struct {
	srv   *httptest.Server
	query map[string]string
	auth  map[string]string
	calls []string
}

func newFeedServer(t *testing.T, replies map[string]string) *feedServer {
	t.Helper()
	f := &feedServer{query: map[string]string{}, auth: map[string]string{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.query[r.URL.Path] = r.URL.RawQuery
		f.auth[r.URL.Path] = r.Header.Get("Authorization")
		reply, ok := replies[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
			return
		}
		if strings.HasPrefix(reply, "!") {
			w.WriteHeader(http.StatusForbidden)
			reply = reply[1:]
		}
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(f.srv.Close)
	trustTestServer(t, f.srv)
	oldBsky := bskyService
	bskyService = f.srv.URL
	t.Cleanup(func() { bskyService = oldBsky })
	return f
}

func TestMastodonFeed(t *testing.T) {
	f := newFeedServer(t, map[string]string{"/api/v1/timelines/home": mastodonHomePage})
	d := &store.Channel{Name: "m", Provider: store.Mastodon, Server: f.srv.URL, Credential: "credential:m"}
	got, err := ReadFeed(t.Context(), d, secretResolver, 2, "200")
	if err != nil {
		t.Fatal(err)
	}
	if q := f.query["/api/v1/timelines/home"]; q != "limit=2&max_id=200" {
		t.Errorf("query %q", q)
	}
	if a := f.auth["/api/v1/timelines/home"]; a != "Bearer SECRET" {
		t.Errorf("auth %q", a)
	}
	want := []FeedPost{
		{ID: "109", Author: "@alice", AuthorName: "Alice[31m Red", CreatedAt: "2026-12-24T10:00:00.000Z",
			Text: "Hello & welcome\nsecond line example.com/x\n\nnext para", URL: "https://mastodon.example/@alice/109"},
		{ID: "55", Author: "@carol@far.example", AuthorName: "Carol", CreatedAt: "2026-12-23T08:00:00.000Z",
			Text: "boosted post", ContentWarning: "cwtext", SharedBy: "@bob@other.example"},
	}
	if len(got.Posts) != len(want) {
		t.Fatalf("%d posts: %+v", len(got.Posts), got.Posts)
	}
	for i := range want {
		if got.Posts[i] != want[i] {
			t.Errorf("post %d:\n got %+v\nwant %+v", i, got.Posts[i], want[i])
		}
	}
	// a full page: the oldest status ID of the page is the next cursor
	if got.NextCursor != "108" {
		t.Errorf("cursor %q", got.NextCursor)
	}
	// a short page is not the end: the server drops filtered posts after the limit
	got, err = ReadFeed(t.Context(), d, secretResolver, 20, "")
	if err != nil || got.NextCursor != "108" || f.query["/api/v1/timelines/home"] != "limit=20" {
		t.Errorf("short page: %+v %v %q", got, err, f.query["/api/v1/timelines/home"])
	}
	// an empty page ends the feed
	e := newFeedServer(t, map[string]string{"/api/v1/timelines/home": "[]"})
	d.Server = e.srv.URL
	got, err = ReadFeed(t.Context(), d, secretResolver, 20, "108")
	if err != nil || got.NextCursor != "" || len(got.Posts) != 0 {
		t.Errorf("empty page: %+v %v", got, err)
	}
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "GET ") {
			t.Errorf("feed sent %s", c)
		}
	}
}

func TestBlueskyFeed(t *testing.T) {
	f := newFeedServer(t, map[string]string{
		"/xrpc/com.atproto.server.createSession": `{"accessJwt":"JWT","did":"did:plc:me","handle":"me.bsky.social"}`,
		"/xrpc/app.bsky.feed.getTimeline":        blueskyTimeline,
	})
	d := &store.Channel{Name: "b", Provider: store.Bluesky, Credential: "credential:b"}
	got, err := ReadFeed(t.Context(), d, secretResolver, 5, "abc::1")
	if err != nil {
		t.Fatal(err)
	}
	if q := f.query["/xrpc/app.bsky.feed.getTimeline"]; q != "cursor=abc%3A%3A1&limit=5" {
		t.Errorf("query %q", q)
	}
	if a := f.auth["/xrpc/app.bsky.feed.getTimeline"]; a != "Bearer JWT" {
		t.Errorf("auth %q", a)
	}
	want := []FeedPost{
		{ID: "at://did:plc:alice/app.bsky.feed.post/3kabc", Author: "@alice.example", AuthorName: "Alice",
			CreatedAt: "2026-12-24T10:00:00Z", Text: "plain text\n\nafter",
			URL: "https://bsky.app/profile/alice.example/post/3kabc"},
		{ID: "at://did:plc:dan/app.bsky.feed.post/3kdef", Author: "@dan.example", CreatedAt: "2026-12-23T10:00:00Z",
			Text: "reposted", URL: "https://bsky.app/profile/dan.example/post/3kdef", SharedBy: "@eve.example"},
	}
	if len(got.Posts) != len(want) {
		t.Fatalf("%d posts: %+v", len(got.Posts), got.Posts)
	}
	for i := range want {
		if got.Posts[i] != want[i] {
			t.Errorf("post %d:\n got %+v\nwant %+v", i, got.Posts[i], want[i])
		}
	}
	if got.NextCursor != "1735000000000::bafyexample" {
		t.Errorf("cursor %q", got.NextCursor)
	}
}

// A cursor from the server that is not a plain token is dropped, not
// passed on: the next call would carry it.
func TestBlueskyFeedDropsAStrangeCursor(t *testing.T) {
	newFeedServer(t, map[string]string{
		"/xrpc/com.atproto.server.createSession": `{"accessJwt":"JWT","did":"did:plc:me","handle":"me.bsky.social"}`,
		"/xrpc/app.bsky.feed.getTimeline":        `{"cursor":"a b\nc","feed":[]}`,
	})
	got, err := ReadFeed(t.Context(), &store.Channel{Provider: store.Bluesky, Credential: "credential:b"}, secretResolver, 5, "")
	if err != nil || got.NextCursor != "" || len(got.Posts) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

// A refusal (a token without read:statuses) is ErrRefused, without the
// token; an answer of the wrong shape is an error, not an empty feed.
func TestFeedErrors(t *testing.T) {
	f := newFeedServer(t, map[string]string{
		"/api/v1/timelines/home": `!{"error":"This action is outside the authorized scopes"}`,
	})
	d := &store.Channel{Provider: store.Mastodon, Server: f.srv.URL, Credential: "credential:m"}
	_, err := ReadFeed(t.Context(), d, secretResolver, 20, "")
	if !errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "scopes") {
		t.Errorf("refusal: %v", err)
	}
	g := newFeedServer(t, map[string]string{"/api/v1/timelines/home": `{"not":"an array"}`})
	d.Server = g.srv.URL
	if _, err := ReadFeed(t.Context(), d, secretResolver, 20, ""); err == nil {
		t.Error("a wrong shape read as a feed")
	}
	if _, err := ReadFeed(t.Context(), &store.Channel{Provider: store.Telegram, Chat: "1", Credential: "credential:t"}, secretResolver, 20, ""); err == nil {
		t.Error("telegram has no feed")
	}
}

func TestCheckFeedArgs(t *testing.T) {
	for _, c := range []struct {
		provider string
		limit    int
		cursor   string
		ok       bool
	}{
		{store.Mastodon, 20, "", true},
		{store.Mastodon, 1, "123", true},
		{store.Mastodon, 40, "123", true},
		{store.Mastodon, 0, "", false},
		{store.Mastodon, 41, "", false},
		{store.Mastodon, -1, "", false},
		{store.Mastodon, 20, "AfKb3x9QzL1", true},
		{store.Mastodon, 20, "12.a", false},
		{store.Mastodon, 20, "1&x=2", false},
		{store.Mastodon, 20, strings.Repeat("1", 64), true},
		{store.Mastodon, 20, strings.Repeat("1", 65), false},
		{store.Bluesky, 20, "1735000000000::bafy+/=", true},
		{store.Bluesky, 20, "a b", false},
		{store.Bluesky, 20, "a\nb", false},
		{store.Bluesky, 20, strings.Repeat("a", 257), false},
		{store.Telegram, 20, "", false},
		{store.File, 20, "", false},
	} {
		if err := CheckFeedArgs(c.provider, c.limit, c.cursor); (err == nil) != c.ok {
			t.Errorf("%s %d %q: %v", c.provider, c.limit, c.cursor, err)
		}
	}
}

func TestPlainFromHTML(t *testing.T) {
	for in, want := range map[string]string{
		"<p>a</p><p>b</p>": "a\n\nb",
		"a<br/>b<BR>c":     "a\nb\nc",
		"<span class=\"h-card\">@x</span> &lt;b&gt;": "@x <b>",
		"<script>evil()</script>ok":                  "ok",
		"<STYLE>p{}</STYLE>ok":                       "ok",
		"x <img src=x onerror=alert(1)> y":           "x  y",
		"unclosed <a href=":                          "unclosed",
		"&#27;[2J":                                   "[2J",
		"1 < 2":                                      "1 < 2",
	} {
		if got := plainFromHTML(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestCleanFeedText(t *testing.T) {
	for in, want := range map[string]string{
		"a\x00b\x1bc\x7fd\u0085e\u200bf\u202eg": "abcdefg",
		"a\tb":                                  "a b",
		"a\u00a0b\u202fc":                       "a b c",
		"a\r\nb":                                "a\nb",
		"a\n\n\n\nb":                            "a\n\nb",
		"  a  \n":                               "a",
	} {
		if got := cleanFeedText(in, false); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := cleanFeedText("a\nb", true); got != "a b" {
		t.Errorf("one line: %q", got)
	}
	long := cleanFeedText(strings.Repeat("x", 6000), false)
	if utf8.RuneCountInString(long) != feedTextLimit+1 || !strings.HasSuffix(long, "…") {
		t.Errorf("long text: %d characters", utf8.RuneCountInString(long))
	}
}
