package dest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Stand-in answers for comments, built by hand from each network's
// documented shape. No real account, comment or token is in them.
//
// Mastodon: Status https://docs.joinmastodon.org/entities/Status/,
// GET /api/v1/accounts/:id/statuses https://docs.joinmastodon.org/methods/accounts/#statuses,
// GET /api/v1/statuses/:id/context https://docs.joinmastodon.org/methods/statuses/#context,
// POST /api/v1/statuses https://docs.joinmastodon.org/methods/statuses/#create.
// Bluesky: app.bsky.feed.getAuthorFeed https://docs.bsky.app/docs/api/app-bsky-feed-get-author-feed,
// app.bsky.feed.getPostThread https://docs.bsky.app/docs/api/app-bsky-feed-get-post-thread,
// com.atproto.repo.createRecord https://docs.bsky.app/docs/api/com-atproto-repo-create-record,
// com.atproto.repo.getRecord https://docs.bsky.app/docs/api/com-atproto-repo-get-record.

// commentNet is a stand-in network: route answers a call by its method,
// path and query; every call is kept.
type commentNet struct {
	srv   *httptest.Server
	calls []dmCall
	hdrs  []http.Header
	route func(w http.ResponseWriter, r *http.Request, body map[string]any)
}

func newCommentNet(t *testing.T) *commentNet {
	t.Helper()
	n := &commentNet{}
	n.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := dmCall{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, auth: r.Header.Get("Authorization")}
		_ = json.NewDecoder(r.Body).Decode(&c.body)
		n.calls = append(n.calls, c)
		n.hdrs = append(n.hdrs, r.Header.Clone())
		n.route(w, r, c.body)
	}))
	t.Cleanup(n.srv.Close)
	trustTestServer(t, n.srv)
	old := bskyService
	bskyService = n.srv.URL
	t.Cleanup(func() { bskyService = old })
	return n
}

// writes counts the calls that write: every POST but a login.
func (n *commentNet) writes() int {
	k := 0
	for _, c := range n.calls {
		if c.method == http.MethodPost && c.path != "/xrpc/com.atproto.server.createSession" {
			k++
		}
	}
	return k
}

func (n *commentNet) count(method, path string) int {
	k := 0
	for _, c := range n.calls {
		if c.method == method && c.path == path {
			k++
		}
	}
	return k
}

func ago(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339) }

// js is s as a JSON string.
func js(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// mstatus is one Mastodon Status as JSON, made age ago.
func mstatus(id, replyTo, accountID, acct, content, vis string, age time.Duration) string {
	return mstatusAt(id, replyTo, accountID, acct, content, vis, ago(age))
}

func mstatusAt(id, replyTo, accountID, acct, content, vis, at string) string {
	irt := "null"
	if replyTo != "" {
		irt = js(replyTo)
	}
	return fmt.Sprintf(`{"id":%s,"in_reply_to_id":%s,"created_at":%s,"content":%s,"visibility":%s,
		"url":"https://HOST/@%s/%s","account":{"id":%s,"acct":%s,"display_name":"Name\u202e of %s"}}`,
		js(id), irt, js(at), js(content), js(vis), acct, id, js(accountID), js(acct), acct)
}

func writeJSON(w http.ResponseWriter, s string) { _, _ = w.Write([]byte(s)) }

func notFound(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	writeJSON(w, `{"error":"Record not found"}`)
}

// mastodonNet answers as a server where account 1 (me) posted 500, ana
// commented 501 on it and me answered 502; 600 is a post of another
// account with ana's comment 601.
func mastodonNet(t *testing.T) *commentNet {
	n := newCommentNet(t)
	host := strings.TrimPrefix(n.srv.URL, "https://")
	fix := func(s string) string { return strings.ReplaceAll(s, "HOST", host) }
	long := strings.Repeat("x", 6000)
	n.route = func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/accounts/verify_credentials":
			writeJSON(w, `{"id":"1","acct":"me"}`)
		case "GET /api/v1/accounts/1/statuses":
			writeJSON(w, fix(`[`+mstatus("500", "", "1", "me", "<p>launch</p>", "public", 2*time.Hour)+`,`+
				mstatus("400", "", "1", "me", "<p>old</p>", "public", 40*24*time.Hour)+`]`))
		case "GET /api/v1/statuses/500/context":
			writeJSON(w, fix(`{"ancestors":[],"descendants":[`+
				mstatus("501", "500", "7", "ana@example.social", `<p>Does it work offline?<script>steal()</script>`+"\u200b\u0007"+`</p><p><a href="javascript:x">x</a></p>`, "public", time.Hour)+`,`+
				mstatus("502", "501", "1", "me", "<p>Yes, all of it.</p>", "public", 30*time.Minute)+`,`+
				mstatus("503", "500", "8", "bob", "<p>"+long+"</p>", "unlisted", 20*time.Minute)+`,`+
				mstatus("504", "500", "9", "eve", "<p>secret</p>", "direct", 10*time.Minute)+`,`+
				mstatus("bad/id", "500", "9", "eve", "<p>bad</p>", "public", 10*time.Minute)+`]}`))
		case "GET /api/v1/statuses/500":
			writeJSON(w, fix(mstatus("500", "", "1", "me", "<p>launch</p>", "public", 2*time.Hour)))
		case "GET /api/v1/statuses/501":
			writeJSON(w, fix(mstatus("501", "500", "7", "ana@example.social", "<p>q</p>", "unlisted", time.Hour)))
		case "GET /api/v1/statuses/501/context":
			writeJSON(w, fix(`{"ancestors":[`+mstatus("500", "", "1", "me", "<p>launch</p>", "public", 2*time.Hour)+`],"descendants":[]}`))
		case "GET /api/v1/statuses/504":
			writeJSON(w, fix(mstatus("504", "500", "9", "eve", "<p>secret</p>", "direct", time.Hour)))
		case "GET /api/v1/statuses/504/context":
			writeJSON(w, fix(`{"ancestors":[`+mstatus("500", "", "1", "me", "<p>launch</p>", "public", 2*time.Hour)+`],"descendants":[]}`))
		case "GET /api/v1/statuses/601":
			writeJSON(w, fix(mstatus("601", "600", "7", "ana@example.social", "<p>q</p>", "public", time.Hour)))
		case "GET /api/v1/statuses/601/context":
			writeJSON(w, fix(`{"ancestors":[`+mstatus("600", "", "5", "other", "<p>theirs</p>", "public", 2*time.Hour)+`],"descendants":[]}`))
		case "GET /api/v1/statuses/701":
			writeJSON(w, fix(mstatus("701", "700", "7", "ana@example.social", "<p>q</p>", "public", time.Hour)))
		case "GET /api/v1/statuses/701/context":
			// the server gave only part of the thread: its top is a reply
			writeJSON(w, fix(`{"ancestors":[`+mstatus("700", "650", "1", "me", "<p>mine</p>", "public", 2*time.Hour)+`],"descendants":[]}`))
		case "POST /api/v1/statuses":
			writeJSON(w, fix(`{"id":"900","url":"https://HOST/@me/900"}`))
		default:
			notFound(w)
		}
	}
	return n
}

func mastodonCommentChannel(n *commentNet) *store.Channel {
	return &store.Channel{Name: "masto", Provider: store.Mastodon, Server: n.srv.URL, Credential: "credential:m"}
}

// Test 1 and 2 (Mastodon half): own posts in the window, their replies
// newest first, own replies marked, text cleaned as feed text, links on
// the server's own host only; 1 + N reads of posts and threads.
func TestMastodonComments(t *testing.T) {
	n := mastodonNet(t)
	got, err := ReadComments(t.Context(), mastodonCommentChannel(n), secretResolver, 7*24*time.Hour, 10, 50, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range got.Comments {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, ",") != "503,502,501" {
		t.Fatalf("ids %v (direct, bad ID and old post left out, newest first)", ids)
	}
	ana, mine, bob := got.Comments[2], got.Comments[1], got.Comments[0]
	if ana.Text != "Does it work offline?\n\nx" || ana.From != "@ana@example.social" || strings.ContainsRune(ana.FromName, '\u202e') {
		t.Errorf("cleaning: %+v", ana)
	}
	if ana.Post.ID != "500" || ana.Parent != "" || ana.Mine || !strings.HasPrefix(ana.URL, "https://") || ana.Channel != "masto" {
		t.Errorf("comment: %+v", ana)
	}
	if !mine.Mine || mine.Parent != "501" {
		t.Errorf("own reply: %+v", mine)
	}
	if r := []rune(bob.Text); len(r) != feedTextLimit+1 {
		t.Errorf("a long comment is cut at %d: %d", feedTextLimit, len(r))
	}
	if k := n.count("GET", "/api/v1/accounts/1/statuses") + n.count("GET", "/api/v1/statuses/500/context"); k != 2 {
		t.Errorf("%d reads of posts and threads, want 1 + 1", k)
	}
	if n.writes() != 0 {
		t.Errorf("a read wrote: %+v", n.calls)
	}
}

// bskyPost is one post view as JSON.
func bskyPost(uri, did, handle, text, reply string, age time.Duration) string {
	r := ""
	if reply != "" {
		r = `,"reply":{"root":{"uri":"` + reply + `","cid":"bafyreiroot"},"parent":{"uri":"` + reply + `","cid":"bafyreiroot"}}`
	}
	return fmt.Sprintf(`{"uri":%s,"cid":"bafyrei%s","author":{"did":%s,"handle":%s,"displayName":"N\u0007"},
		"record":{"$type":"app.bsky.feed.post","text":%s,"createdAt":%s%s}}`,
		js(uri), uri[len(uri)-6:], js(did), js(handle), js(text), js(ago(age)), r)
}

func view(post string, extra string) string {
	return `{"$type":"app.bsky.feed.defs#threadViewPost","post":` + post + extra + `}`
}

const (
	ownPostURI   = "at://did:plc:me/app.bsky.feed.post/3ownaa"
	anaReplyURI  = "at://did:plc:ana/app.bsky.feed.post/3anaaa"
	myReplyURI   = "at://did:plc:me/app.bsky.feed.post/3mereply"
	otherPostURI = "at://did:plc:other/app.bsky.feed.post/3othera"
	forgedURI    = "at://did:plc:ana/app.bsky.feed.post/3forged"
	ownAtTopURI  = "at://did:plc:ana/app.bsky.feed.post/3undermy"
	cutURI       = "at://did:plc:ana/app.bsky.feed.post/3cutaaa"
)

// blueskyNet answers as the AppView and PDS: me posted ownPostURI, ana
// replied, me answered ana. createRecord keeps each record it makes.
func blueskyNet(t *testing.T) *commentNet {
	n := newCommentNet(t)
	own := bskyPost(ownPostURI, "did:plc:me", "me.bsky.social", "launch", "", 3*time.Hour)
	ana := bskyPost(anaReplyURI, "did:plc:ana", "ana.example", "Nice\u202e", ownPostURI, 2*time.Hour)
	mine := bskyPost(myReplyURI, "did:plc:me", "me.bsky.social", "Thanks", anaReplyURI, time.Hour)
	other := bskyPost(otherPostURI, "did:plc:other", "other.example", "theirs", "", 3*time.Hour)
	// forged: its own record names the own post as root, but its real
	// parent is another account's post
	forged := bskyPost(forgedURI, "did:plc:ana", "ana.example", "forged", ownPostURI, time.Hour)
	// own reply under another account's thread, the chain cut at it
	myUnder := bskyPost(myReplyURI, "did:plc:me", "me.bsky.social", "mine", otherPostURI, 2*time.Hour)
	under := bskyPost(ownAtTopURI, "did:plc:ana", "ana.example", "under", myReplyURI, time.Hour)
	cut := bskyPost(cutURI, "did:plc:ana", "ana.example", "cut", ownPostURI, time.Hour)
	records := map[string]bool{}
	n.route = func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		switch r.Method + " " + r.URL.Path {
		case "POST /xrpc/com.atproto.server.createSession":
			writeJSON(w, `{"accessJwt":"JWT","did":"did:plc:me","handle":"me.bsky.social"}`)
		case "GET /xrpc/app.bsky.feed.getAuthorFeed":
			writeJSON(w, `{"feed":[{"post":`+own+`},{"post":`+other+`,"reason":{"$type":"app.bsky.feed.defs#reasonRepost"}}]}`)
		case "GET /xrpc/app.bsky.feed.getPostThread":
			switch r.URL.Query().Get("uri") {
			case ownPostURI:
				writeJSON(w, `{"thread":`+view(own, `,"replies":[`+view(ana, `,"replies":[`+view(mine, "")+`]`)+`,{"$type":"app.bsky.feed.defs#blockedPost","uri":"at://x"}]`)+`}`)
			case anaReplyURI:
				writeJSON(w, `{"thread":`+view(ana, `,"parent":`+view(own, ""))+`}`)
			case forgedURI:
				writeJSON(w, `{"thread":`+view(forged, `,"parent":`+view(other, ""))+`}`)
			case ownAtTopURI:
				writeJSON(w, `{"thread":`+view(under, `,"parent":`+view(myUnder, ""))+`}`)
			case cutURI:
				writeJSON(w, `{"thread":`+view(cut, `,"parent":{"$type":"app.bsky.feed.defs#notFoundPost","uri":"`+ownPostURI+`","notFound":true}`)+`}`)
			case otherPostURI:
				writeJSON(w, `{"thread":`+view(other, "")+`}`)
			default:
				notFound(w)
			}
		case "POST /xrpc/com.atproto.repo.createRecord":
			rkey, _ := body["rkey"].(string)
			records[rkey] = true
			writeJSON(w, `{"uri":"at://did:plc:me/app.bsky.feed.post/`+rkey+`","cid":"bafyreinewreply"}`)
		case "GET /xrpc/com.atproto.repo.getRecord":
			rkey := r.URL.Query().Get("rkey")
			if !records[rkey] {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, `{"error":"RecordNotFound","message":"Could not locate record"}`)
				return
			}
			writeJSON(w, `{"uri":"at://did:plc:me/app.bsky.feed.post/`+rkey+`","cid":"bafyreinewreply"}`)
		default:
			notFound(w)
		}
	}
	return n
}

func blueskyCommentChannel() *store.Channel {
	return &store.Channel{Name: "sky", Provider: store.Bluesky, Credential: "credential:b"}
}

// Test 1 (Bluesky half): the replies tree under the own post, with
// parents and own replies; a repost and a blocked reply are left out.
func TestBlueskyComments(t *testing.T) {
	n := blueskyNet(t)
	got, err := ReadComments(t.Context(), blueskyCommentChannel(), secretResolver, 7*24*time.Hour, 10, 50, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Comments) != 2 {
		t.Fatalf("%+v", got.Comments)
	}
	mine, ana := got.Comments[0], got.Comments[1]
	if !mine.Mine || mine.Parent != anaReplyURI || mine.ID != myReplyURI {
		t.Errorf("own reply: %+v", mine)
	}
	if ana.Mine || ana.Parent != "" || ana.Post.ID != ownPostURI || ana.Text != "Nice" || ana.From != "@ana.example" || !strings.HasPrefix(ana.URL, "https://bsky.app/") {
		t.Errorf("comment: %+v", ana)
	}
	q := ""
	for _, c := range n.calls {
		if c.path == "/xrpc/app.bsky.feed.getAuthorFeed" {
			q = c.query
		}
	}
	if !strings.Contains(q, "filter=posts_no_replies") || !strings.Contains(q, "actor=did%3Aplc%3Ame") {
		t.Errorf("author feed query %q", q)
	}
	if n.writes() != 0 {
		t.Errorf("a read wrote")
	}
}

// Test 4: the limits of a read are refused before any call.
func TestCheckCommentsArgs(t *testing.T) {
	week := 7 * 24 * time.Hour
	for _, c := range []struct {
		p            string
		since        time.Duration
		posts, limit int
		post, cursor string
	}{
		{store.Mastodon, week, 21, 50, "", ""},
		{store.Mastodon, week, 0, 50, "", ""},
		{store.Mastodon, week, 10, 0, "", ""},
		{store.Mastodon, week, 10, 201, "", ""},
		{store.Mastodon, 31 * 24 * time.Hour, 10, 50, "", ""},
		{store.Mastodon, 30 * time.Minute, 10, 50, "", ""},
		{store.Mastodon, week, 10, 50, "", "501"},
		{store.Mastodon, week, 10, 50, "../1", ""},
		{store.Mastodon, week, 10, 50, "5.1", ""},
		{store.Bluesky, week, 10, 50, "at://did:plc:me/app.bsky.feed.like/1", ""},
		{store.Telegram, week, 10, 50, "", ""},
		{store.LinkedIn, week, 10, 50, "", ""},
		{store.File, week, 10, 50, "", ""},
	} {
		if err := CheckCommentsArgs(c.p, c.since, c.posts, c.limit, c.post, c.cursor); err == nil {
			t.Errorf("%+v passed", c)
		}
	}
	if err := CheckCommentsArgs(store.Bluesky, week, 20, 200, ownPostURI, anaReplyURI); err != nil {
		t.Error(err)
	}
}

// Test 4: a post with 150 comments shows 100.
func TestCommentsAtMost100PerPost(t *testing.T) {
	n := newCommentNet(t)
	var desc []string
	for i := range 150 {
		desc = append(desc, mstatus(fmt.Sprint(1000+i), "500", "7", "ana", "<p>c</p>", "public", time.Duration(150-i)*time.Second))
	}
	n.route = func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		switch r.URL.Path {
		case "/api/v1/accounts/verify_credentials":
			writeJSON(w, `{"id":"1","acct":"me"}`)
		case "/api/v1/statuses/500":
			writeJSON(w, mstatus("500", "", "1", "me", "<p>launch</p>", "public", time.Hour))
		case "/api/v1/statuses/500/context":
			writeJSON(w, `{"ancestors":[],"descendants":[`+strings.Join(desc, ",")+`]}`)
		default:
			notFound(w)
		}
	}
	got, err := ReadComments(t.Context(), mastodonCommentChannel(n), secretResolver, 7*24*time.Hour, 10, 200, "500", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Comments) != commentsPerPost {
		t.Errorf("%d comments", len(got.Comments))
	}
	page, err := ReadComments(t.Context(), mastodonCommentChannel(n), secretResolver, 7*24*time.Hour, 10, 30, "500", "")
	if err != nil || page.NextCursor == "" || len(page.Comments) != 30 {
		t.Fatalf("page 1: %v %+v", err, page)
	}
	next, err := ReadComments(t.Context(), mastodonCommentChannel(n), secretResolver, 7*24*time.Hour, 10, 30, "500", page.NextCursor)
	if err != nil || len(next.Comments) != 30 || next.Comments[0].ID == page.Comments[29].ID {
		t.Fatalf("page 2: %v %+v", err, next)
	}
}

// Test 7: a Mastodon reply goes under the comment, mentions its author,
// takes its visibility and carries an Idempotency-Key.
func TestMastodonReplyToComment(t *testing.T) {
	n := mastodonNet(t)
	p := &store.Part{N: 1}
	saves := 0
	got, err := ReplyComment(t.Context(), mastodonCommentChannel(n), secretResolver, "501", "Yes.", p, ReplyMode{}, func() error { saves++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	var post dmCall
	var hdr http.Header
	for i, c := range n.calls {
		if c.method == "POST" {
			post, hdr = c, n.hdrs[i]
		}
	}
	if post.body["status"] != "@ana@example.social Yes." || post.body["in_reply_to_id"] != "501" || post.body["visibility"] != "unlisted" {
		t.Errorf("body %v", post.body)
	}
	if k := hdr.Get("Idempotency-Key"); k == "" || k != p.Key {
		t.Errorf("key %q, saved %q", k, p.Key)
	}
	if got.Status != ReplySent || got.ID != "900" || p.Status != store.PartSent || saves < 2 {
		t.Errorf("%+v %+v %d saves", got, p, saves)
	}
}

// Test 7: a direct status is refused; 500 counts the mention.
func TestMastodonReplyRefusesDirectAndLong(t *testing.T) {
	n := mastodonNet(t)
	_, err := ReplyComment(t.Context(), mastodonCommentChannel(n), secretResolver, "504", "x", &store.Part{N: 1}, ReplyMode{}, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "direct") {
		t.Errorf("direct: %v", err)
	}
	_, err = ReplyComment(t.Context(), mastodonCommentChannel(n), secretResolver, "501", strings.Repeat("y", 490), &store.Part{N: 1}, ReplyMode{}, func() error { return nil })
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "POST_TOO_LONG" {
		t.Errorf("long with the mention: %v", err)
	}
	if n.writes() != 0 {
		t.Errorf("%d writes", n.writes())
	}
}

// Test 9 (Mastodon): a comment under another account's post, and one whose
// thread the server gave only in part, are refused with no write.
func TestMastodonReplyOnlyUnderOwnPost(t *testing.T) {
	n := mastodonNet(t)
	for _, id := range []string{"601", "701", "500"} {
		_, err := ReplyComment(t.Context(), mastodonCommentChannel(n), secretResolver, id, "x", &store.Part{N: 1}, ReplyMode{}, func() error { return nil })
		var e *out.Error
		if err == nil || errors.As(err, &e) || !strings.Contains(err.Error(), "not under a post of channel") {
			t.Errorf("%s: %v", id, err)
		}
	}
	if n.writes() != 0 {
		t.Errorf("%d writes", n.writes())
	}
}

// Test 8: a Bluesky reply names the true root and the comment, each with
// the CID read; the record key is saved before the send.
func TestBlueskyReplyToComment(t *testing.T) {
	n := blueskyNet(t)
	p := &store.Part{N: 1}
	var savedKey string
	save := func() error {
		if p.Status == store.PartSending {
			savedKey = p.RKey
		}
		return nil
	}
	got, err := ReplyComment(t.Context(), blueskyCommentChannel(), secretResolver, anaReplyURI, "Thanks!", p, ReplyMode{}, save)
	if err != nil {
		t.Fatal(err)
	}
	var post dmCall
	for _, c := range n.calls {
		if c.path == "/xrpc/com.atproto.repo.createRecord" {
			post = c
		}
	}
	rec, _ := post.body["record"].(map[string]any)
	reply, _ := rec["reply"].(map[string]any)
	root, _ := reply["root"].(map[string]any)
	parent, _ := reply["parent"].(map[string]any)
	if root["uri"] != ownPostURI || root["cid"] == "" || parent["uri"] != anaReplyURI || parent["cid"] == "" || root["cid"] == parent["cid"] {
		t.Errorf("reply refs %v", reply)
	}
	if savedKey == "" || post.body["rkey"] != savedKey || rec["text"] != "Thanks!" {
		t.Errorf("rkey %q saved %q, record %v", post.body["rkey"], savedKey, rec)
	}
	if got.Status != ReplySent || !strings.HasSuffix(got.ID, "/"+savedKey) {
		t.Errorf("%+v", got)
	}
}

// Test 9 (Bluesky): a forged root, an own reply at the top of someone
// else's thread, a chain cut short, a top-level post and another
// account's post are refused; the stand-in sees no write.
func TestBlueskyReplyOnlyUnderOwnRoot(t *testing.T) {
	n := blueskyNet(t)
	for _, uri := range []string{forgedURI, ownAtTopURI, cutURI, otherPostURI, ownPostURI} {
		_, err := ReplyComment(t.Context(), blueskyCommentChannel(), secretResolver, uri, "x", &store.Part{N: 1}, ReplyMode{}, func() error { return nil })
		if err == nil || !strings.Contains(err.Error(), "not under a post of channel") {
			t.Errorf("%s: %v", uri, err)
		}
	}
	if n.writes() != 0 {
		t.Errorf("%d writes", n.writes())
	}
}

// Test 11: the answer to the create is lost; a rerun reads the record by
// its saved key and says already_sent, with one record on the stand-in.
func TestBlueskyReplyLostAnswer(t *testing.T) {
	n := blueskyNet(t)
	inner := n.route
	drop := true
	// the record is made, then the connection drops before the answer
	n.route = func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		if drop && r.URL.Path == "/xrpc/com.atproto.repo.createRecord" {
			drop = false
			inner(httptest.NewRecorder(), r, body) // the record is made
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		inner(w, r, body)
	}
	p := &store.Part{N: 1}
	save := func() error { return nil }
	if _, err := ReplyComment(t.Context(), blueskyCommentChannel(), secretResolver, anaReplyURI, "Thanks", p, ReplyMode{}, save); err == nil {
		t.Fatal("a lost answer passed")
	}
	if p.Status != store.PartUnknown || p.RKey == "" {
		t.Fatalf("part %+v", p)
	}
	got, err := ReplyComment(t.Context(), blueskyCommentChannel(), secretResolver, anaReplyURI, "Thanks", p, ReplyMode{}, save)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != ReplyAlreadySent || n.count("POST", "/xrpc/com.atproto.repo.createRecord") != 1 {
		t.Errorf("%+v, %d creates", got, n.count("POST", "/xrpc/com.atproto.repo.createRecord"))
	}
}

// Test 12: a rerun within the hour repeats with the same key, which the
// server folds; after the hour the lookup of the replies under the
// comment finds it.
func TestMastodonReplyLostAnswer(t *testing.T) {
	now := time.Now()
	old := chainNow
	chainNow = func() time.Time { return now }
	t.Cleanup(func() { chainNow = old })
	t0 := now.UTC().Format(time.RFC3339) // the time of the first try
	n := mastodonNet(t)
	inner := n.route
	// the first try's posts drop their answer (Go's client repeats a
	// request with an Idempotency-Key on a dropped connection, so every
	// post of that try drops); the server folds the same key
	var keys []string
	posted, dropping := false, true
	n.route = func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		switch {
		case r.Method == "POST":
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			posted = true
			if dropping {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					conn.Close()
				}
				return
			}
		case r.URL.Path == "/api/v1/statuses/501/context" && posted:
			// the reply made by the first try, by the account, mentions first
			writeJSON(w, `{"ancestors":[`+mstatus("500", "", "1", "me", "<p>launch</p>", "public", 2*time.Hour)+`],"descendants":[`+
				mstatusAt("900", "501", "1", "me", `<p><span class="h-card"><a href="x">@<span>ana</span></a></span> Yes.</p>`, "unlisted", t0)+`]}`)
			return
		}
		inner(w, r, body)
	}
	p := &store.Part{N: 1}
	save := func() error { return nil }
	if _, err := ReplyComment(t.Context(), mastodonCommentChannel(n), secretResolver, "501", "Yes.", p, ReplyMode{}, save); err == nil {
		t.Fatal("a lost answer passed")
	}
	if p.Status != store.PartUnknown {
		t.Fatalf("part %+v", p)
	}
	saved := *p
	dropping = false
	tried := len(keys)
	got, err := ReplyComment(t.Context(), mastodonCommentChannel(n), secretResolver, "501", "Yes.", p, ReplyMode{}, save)
	if err != nil || got.Status != ReplySent || len(keys) != tried+1 {
		t.Fatalf("within the hour: %v %+v keys %v", err, got, keys)
	}
	for _, k := range keys {
		if k != keys[0] || k == "" {
			t.Fatalf("keys %v", keys)
		}
	}
	// after the hour: the same lost send is checked by the lookup
	*p = saved
	now = now.Add(2 * time.Hour)
	got, err = ReplyComment(t.Context(), mastodonCommentChannel(n), secretResolver, "501", "Yes.", p, ReplyMode{}, save)
	if err != nil {
		var e *out.Error
		errors.As(err, &e)
		t.Fatalf("%v (%s)", err, e.Hint)
	}
	if got.Status != ReplyAlreadySent || got.ID != "900" || len(keys) != tried+1 {
		t.Errorf("after the hour: %+v, %d posts", got, len(keys))
	}
}

// Test 14: a 429 with Retry-After is a slow-down with its time, and the
// attempt is waiting (the caller drops it): nothing was sent.
func TestReplySlowDown(t *testing.T) {
	now := time.Now()
	old := chainNow
	chainNow = func() time.Time { return now }
	t.Cleanup(func() { chainNow = old })
	n := mastodonNet(t)
	inner := n.route
	n.route = func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		if r.Method == "POST" {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			writeJSON(w, `{"error":"Too many requests"}`)
			return
		}
		inner(w, r, body)
	}
	p := &store.Part{N: 1}
	_, err := ReplyComment(t.Context(), mastodonCommentChannel(n), secretResolver, "501", "Yes.", p, ReplyMode{}, func() error { return nil })
	w, ok := WaitOf(err)
	if !ok || w.Until.Before(now.Add(30*time.Second)) || w.Until.After(now.Add(time.Minute)) || p.Status != store.PartWaiting {
		t.Errorf("%v %+v %+v", err, w, p)
	}
}

// Test 3: IDs that fail their pattern are taken back by nothing: a reply
// refuses them before any call.
func TestCheckCommentReplyArgs(t *testing.T) {
	for _, c := range []struct{ p, id, text string }{
		{store.Mastodon, "../1", "x"},
		{store.Mastodon, "1?x=2", "x"},
		{store.Mastodon, "1%2F", "x"},
		{store.Mastodon, "", "x"},
		{store.Mastodon, "501", " "},
		{store.Mastodon, "501", "a\u202eb"},
		{store.Bluesky, "at://did:plc:ana/app.bsky.feed.like/3a", "x"},
		{store.Bluesky, anaReplyURI, strings.Repeat("z", 301)},
		{store.Telegram, "1", "x"},
		{store.Facebook, "1_2", "x"},
	} {
		if err := CheckCommentReplyArgs(c.p, c.id, c.text); err == nil {
			t.Errorf("%+v passed", c)
		}
	}
	if !strings.Contains(CheckCommentReplyArgs(store.Facebook, "1_2", "x").Error(), "pages_manage_engagement") {
		t.Error("facebook names no permission")
	}
	if ReplyItem("c", "501", "Yes.\r\n") != ReplyItem("c", "501", "Yes.") || ReplyItem("c", "501", "a") == ReplyItem("c", "501", "b") {
		t.Error("item is not stable per text")
	}
}
