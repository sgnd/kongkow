package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// The stand-in answers with the shapes Meta documents. Each handler names
// the page it is built from.

const (
	thToken = "THLONGLIVEDTOKEN0123456789"
	thUser  = "17841400000000001"
)

type thReq struct {
	Method, Path, Query, Auth string
	Form                      url.Values
}

// graph is a stand-in Threads API.
type graph struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	reqs     []thReq
	next     int               // container IDs handed out
	statuses []string          // answers of the status poll, in turn; FINISHED after
	posts    map[string]string // creation_id -> media ID: what was published
	quota    [2]int            // used, total
	replies  [2]int            // reply_quota_usage, reply_config.quota_total
	hangOnce bool              // the first threads_publish creates the post and never answers
	me       string            // the body of /me
	debug    string            // the body of /debug_token
	refresh  string            // the body of /refresh_access_token; "" is a 400
	fail     map[string]string // path -> error body, answered with 400
	own      string            // the body of GET /{id}/threads: the user's own threads
}

func newGraph(t *testing.T) *graph {
	t.Helper()
	g := &graph{t: t, posts: map[string]string{}, quota: [2]int{4, 250}, replies: [2]int{0, 1000}, fail: map[string]string{},
		me: `{"id":"` + thUser + `","username":"example_handle"}`,
		debug: `{"data":{"is_valid":true,"issued_at":1766700000,"expires_at":1771884000,` +
			`"data_access_expires_at":1774476000,"scopes":["threads_basic","threads_content_publish"],"user_id":17841400000000001}}`,
	}
	g.srv = httptest.NewTLSServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	trustTestServer(t, g.srv)
	old := threadsBase
	threadsBase = g.srv.URL
	t.Cleanup(func() { threadsBase = old })
	fakeClock(t)
	return g
}

// fakeClock makes the poll's waits instant and moves a clock by them.
func fakeClock(t *testing.T) *time.Time {
	t.Helper()
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	oldSleep, oldNow := threadsSleep, threadsNow
	threadsSleep = func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }
	threadsNow = func() time.Time { return now }
	t.Cleanup(func() { threadsSleep, threadsNow = oldSleep, oldNow })
	return &now
}

func (g *graph) serve(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	form := url.Values{}
	if r.Method == http.MethodPost {
		form = r.PostForm
	}
	g.mu.Lock()
	g.reqs = append(g.reqs, thReq{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), form})
	g.mu.Unlock()
	// Get started: the token goes in the Authorization header, never in
	// access_token, except on the exchange that Meta defines with it.
	if r.URL.Path != "/access_token" && r.URL.Query().Has("access_token") {
		g.t.Errorf("%s %s: access_token in the query", r.Method, r.URL.Path)
	}
	if body, ok := g.fail[r.URL.Path]; ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(body))
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/v1.0")
	switch {
	// Threads profiles: GET /me?fields=id,username
	case p == "/me":
		_, _ = w.Write([]byte(g.me))
	// Debug access token: data.is_valid, expires_at, scopes
	case p == "/debug_token":
		_, _ = w.Write([]byte(g.debug))
	// Overview, Rate limiting: threads_publishing_limit
	case p == "/"+thUser+"/threads_publishing_limit" && strings.Contains(r.URL.Query().Get("fields"), "reply_quota_usage"):
		fmt.Fprintf(w, `{"data":[{"quota_usage":%d,"config":{"quota_total":%d,"quota_duration":86400},"reply_quota_usage":%d,"reply_config":{"quota_total":%d,"quota_duration":86400}}]}`,
			g.quota[0], g.quota[1], g.replies[0], g.replies[1])
	case p == "/"+thUser+"/threads_publishing_limit":
		fmt.Fprintf(w, `{"data":[{"quota_usage":%d,"config":{"quota_total":%d,"quota_duration":86400}}]}`, g.quota[0], g.quota[1])
	// Retrieve a list of all a user's threads: GET /{id}/threads with
	// fields id, text, timestamp, permalink; data and paging
	case p == "/"+thUser+"/threads" && r.Method == http.MethodGet:
		_, _ = w.Write([]byte(g.own))
	// Posts: POST /{id}/threads makes a container and answers its id
	case p == "/"+thUser+"/threads" && r.Method == http.MethodPost:
		g.mu.Lock()
		g.next++
		id := strconv.Itoa(90000 + g.next)
		g.mu.Unlock()
		fmt.Fprintf(w, `{"id":"%s"}`, id)
	// Posts: POST /{id}/threads_publish with creation_id; Troubleshooting:
	// the same creation_id again answers the post already made
	case p == "/"+thUser+"/threads_publish":
		cid := r.PostForm.Get("creation_id")
		g.mu.Lock()
		mid, seen := g.posts[cid]
		if !seen {
			mid = "1800" + cid
			g.posts[cid] = mid
		}
		hang := g.hangOnce
		g.hangOnce = false
		g.mu.Unlock()
		if hang {
			<-r.Context().Done()
			return
		}
		fmt.Fprintf(w, `{"id":"%s"}`, mid)
	// Long-lived tokens: refresh and exchange answer access_token,
	// token_type and expires_in
	case r.URL.Path == "/refresh_access_token":
		if g.refresh == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"refresh refused","type":"OAuthException","code":190}}`))
			return
		}
		_, _ = w.Write([]byte(g.refresh))
	case r.URL.Path == "/access_token":
		_, _ = w.Write([]byte(`{"access_token":"THNEWLONGTOKEN987654321","token_type":"bearer","expires_in":5183944}`))
	// Troubleshooting: GET /{container}?fields=status,error_message
	case r.URL.Query().Get("fields") == "status,error_message":
		g.mu.Lock()
		st := "FINISHED"
		if len(g.statuses) > 0 {
			st, g.statuses = g.statuses[0], g.statuses[1:]
		}
		g.mu.Unlock()
		if strings.HasPrefix(st, "ERROR:") {
			b, _ := json.Marshal(map[string]string{"status": "ERROR", "error_message": strings.TrimPrefix(st, "ERROR:")})
			_, _ = w.Write(b)
			return
		}
		fmt.Fprintf(w, `{"status":%q}`, st)
	// User reference: the permalink field of a post
	case r.URL.Query().Get("fields") == "permalink":
		_, _ = w.Write([]byte(`{"permalink":"https://www.threads.com/@example_handle/post/C0ffee"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"unknown path","type":"GraphMethodException","code":100}}`))
	}
}

func (g *graph) calls() []thReq {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]thReq(nil), g.reqs...)
}

// steps names each call as METHOD path?fields.
func (g *graph) steps() []string {
	var s []string
	for _, r := range g.calls() {
		s = append(s, r.Method+" "+strings.TrimPrefix(r.Path, "/v1.0"))
	}
	return s
}

func (g *graph) containers() []url.Values {
	var fs []url.Values
	for _, r := range g.calls() {
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/threads") {
			fs = append(fs, r.Form)
		}
	}
	return fs
}

func thChannel() *store.Channel {
	return &store.Channel{Name: "news", Provider: store.Threads, Credential: "credential:th"}
}

// thResolve gives the token with when it was written and when it expires.
func thResolve(updated, expires time.Time) ResolveToken {
	return func(_, provider, _ string) (Login, error) {
		if provider != store.Threads {
			return Login{}, errors.New("wrong provider")
		}
		return Login{Value: thToken, UpdatedAt: updated, ExpiresAt: expires}, nil
	}
}

func freshToken() ResolveToken {
	now := threadsNow()
	return thResolve(now.Add(-time.Hour), now.Add(50*24*time.Hour))
}

func codeOf(err error) string {
	var e *out.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// 1. Posts (https://developers.facebook.com/docs/threads/posts/): a text
// post is /me, quota, container, status, publish, permalink, in order.
func TestThreadsTextPost(t *testing.T) {
	g := newGraph(t)
	d := thChannel()
	d.Signature = "#kongkow"
	res, err := Publish(t.Context(), d, Content{Body: "Hello Threads\n\n#kongkow"}, freshToken())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /me", "GET /" + thUser + "/threads_publishing_limit", "POST /" + thUser + "/threads",
		"GET /90001", "POST /" + thUser + "/threads_publish", "GET /180090001"}
	if got := g.steps(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("calls\n got %v\nwant %v", got, want)
	}
	c := g.containers()[0]
	if c.Get("media_type") != "TEXT" || c.Get("text") != "Hello Threads\n\n#kongkow" || c.Has("link_attachment") {
		t.Fatalf("container %v", c)
	}
	if res.URL != "https://www.threads.com/@example_handle/post/C0ffee" || res.Warning != "" {
		t.Fatalf("result %+v", res)
	}
	for _, r := range g.calls() {
		if r.Auth != "Bearer "+thToken {
			t.Fatalf("%s %s: Authorization %q", r.Method, r.Path, r.Auth)
		}
	}
}

// 2. Posts, Carousel posts (https://developers.facebook.com/docs/threads/posts/):
// item containers carry is_carousel_item and alt_text, the carousel its
// children in post order and the text; no link_attachment anywhere.
func TestThreadsImagesAndCarousel(t *testing.T) {
	g := newGraph(t)
	files := map[string][]byte{}
	var paths, alts []string
	for i := 1; i <= 4; i++ {
		data := append(append([]byte(nil), pngHeader...), byte(i))
		p := writeFile(t, fmt.Sprintf("launch %d.png", i), data)
		files["/k/"+filepath.Base(p)] = data
		paths, alts = append(paths, p), append(alts, fmt.Sprintf("picture %d", i))
	}
	s := imageSite(t, files)
	d := thChannel()
	d.MediaBase = s.base + "/k/"

	if _, err := Publish(t.Context(), d, Content{Body: "one https://example.com/x", Media: paths[:1], Alt: alts[:1]}, freshToken()); err != nil {
		t.Fatal(err)
	}
	one := g.containers()[0]
	if one.Get("media_type") != "IMAGE" || one.Get("image_url") != d.MediaBase+"launch%201.png" || one.Get("alt_text") != "picture 1" ||
		one.Get("text") != "one https://example.com/x" || one.Has("is_carousel_item") || one.Has("link_attachment") {
		t.Fatalf("single image container %v", one)
	}

	g.reqs = nil
	if _, err := Publish(t.Context(), d, Content{Body: "four", Media: paths, Alt: alts}, freshToken()); err != nil {
		t.Fatal(err)
	}
	cs := g.containers()
	if len(cs) != 5 {
		t.Fatalf("%d containers, want 4 items and 1 carousel", len(cs))
	}
	var ids []string
	for i, c := range cs[:4] {
		if c.Get("is_carousel_item") != "true" || c.Get("alt_text") != alts[i] || c.Get("image_url") != d.MediaBase+url.PathEscape(filepath.Base(paths[i])) || c.Has("text") {
			t.Fatalf("item %d %v", i, c)
		}
		ids = append(ids, strconv.Itoa(90000+3+i)) // the single image used 90001, its status poll no ID
	}
	car := cs[4]
	if car.Get("media_type") != "CAROUSEL" || car.Get("text") != "four" {
		t.Fatalf("carousel %v", car)
	}
	if got := car.Get("children"); got != "90002,90003,90004,90005" {
		t.Fatalf("children %q (ids %v)", got, ids)
	}
	for _, c := range cs {
		if c.Has("link_attachment") {
			t.Fatalf("link_attachment in %v", c)
		}
	}
}

// imageSite is the person's image host on https://example.com:PORT.
func imageSite(t *testing.T, files map[string][]byte) *site {
	t.Helper()
	routes := map[string]http.HandlerFunc{}
	for p, data := range files {
		routes[p] = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(data)
		}
	}
	s := newSite(t, routes)
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	return s
}

// 3. Get started (https://developers.facebook.com/docs/threads/get-started/):
// the token goes only in the Authorization header; it is in no URL of a
// Graph call, no error, and no dry-run text.
func TestThreadsTokenStaysInTheHeader(t *testing.T) {
	g := newGraph(t)
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken()); err != nil {
		t.Fatal(err)
	}
	plan, err := ThreadsPlan(t.Context(), thChannel(), Content{Body: "hi"}, freshToken())
	if err != nil || strings.Contains(plan, thToken) {
		t.Fatalf("plan %q %v", plan, err)
	}
	for _, r := range g.calls() {
		if r.Path == "/v1.0/debug_token" {
			continue // Debug access token: Meta takes input_token in the query; its address is never shown
		}
		if strings.Contains(r.Path+"?"+r.Query, thToken) {
			t.Fatalf("token in the URL of %s %s", r.Method, r.Path)
		}
	}
	// a refusal that quotes the token, in either error shape
	g.fail["/v1.0/me"] = `{"error":{"message":"bad token ` + thToken + `","type":"OAuthException","code":190,"fbtrace_id":"AbC"}}`
	_, err = Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken())
	if err == nil || strings.Contains(err.Error(), thToken) || strings.Contains(out.Plain(err), thToken) {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(err.Error(), "fbtrace_id AbC") {
		t.Fatalf("no fbtrace_id in %v", err)
	}
	// a transport failure of debug_token names no query
	g.srv.Close()
	_, err = threadsDebug(t.Context(), thToken)
	if err == nil || strings.Contains(err.Error(), thToken) || strings.Contains(err.Error(), "input_token") {
		t.Fatalf("debug_token error %v", err)
	}
}

// 4. A redirect from the Threads host is not followed: the token would go
// to the other host.
func TestThreadsRedirectIsNotFollowed(t *testing.T) {
	g := newGraph(t)
	var other int
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { other++ }))
	t.Cleanup(elsewhere.Close)
	g.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/me", http.StatusFound)
	})
	_, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken())
	if err == nil || other != 0 {
		t.Fatalf("err %v, %d requests reached the other host", err, other)
	}
}

// 5. Posts (https://developers.facebook.com/docs/threads/posts/): 500
// characters, emojis counted as their UTF-8 bytes. Kongkow counts ASCII 1
// and every other character its UTF-8 bytes; 501 is refused before any
// request.
func TestThreadsLength(t *testing.T) {
	units := []struct {
		name string
		s    string
		n    int // hand-counted
	}{
		{"ascii", "a", 1},
		{"emoji", "😀", 4},
		{"zwj family", "👨\u200d👩\u200d👧", 18},
		{"flag", "🇮🇩", 8},
		{"cjk", "中", 3},
		{"copyright", "©", 2},
		{"registered", "®", 2},
		{"keycap", "1\uFE0F\u20E3", 7},
		{"accent", "é", 2},
	}
	d := thChannel()
	for _, u := range units {
		for _, total := range []int{499, 500, 501} {
			text := u.s + strings.Repeat("a", total-u.n)
			err := CheckLength(d, Content{Body: text})
			if (total <= 500) != (err == nil) {
				t.Errorf("%s at %d: %v", u.name, total, err)
			}
		}
	}
	g := newGraph(t)
	_, err := Publish(t.Context(), d, Content{Body: "😀" + strings.Repeat("a", 497)}, freshToken())
	if err == nil || len(g.calls()) != 0 {
		t.Fatalf("501: %v, %d requests", err, len(g.calls()))
	}
	// Bluesky still counts characters
	if err := CheckLength(&store.Channel{Provider: store.Bluesky}, Content{Body: strings.Repeat("😀", 300)}); err != nil {
		t.Fatalf("bluesky: %v", err)
	}
}

// 6. Posts, Links (https://developers.facebook.com/docs/threads/posts/):
// at most 5 unique links; a repeated link counts once.
func TestThreadsLinks(t *testing.T) {
	links := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "https://example.com/%d. ", i)
		}
		return b.String()
	}
	d := thChannel()
	if err := CheckLinks(d, Content{Body: links(5)}); err != nil {
		t.Fatalf("five: %v", err)
	}
	if err := CheckLinks(d, Content{Body: links(5) + "https://example.com/0 again"}); err != nil {
		t.Fatalf("a repeat: %v", err)
	}
	g := newGraph(t)
	_, err := Publish(t.Context(), d, Content{Body: links(6)}, freshToken())
	if codeOf(err) != "TOO_MANY_LINKS" || len(g.calls()) != 0 {
		t.Fatalf("six: %v, %d requests", err, len(g.calls()))
	}
	if err := CheckLinks(&store.Channel{Provider: store.Mastodon}, Content{Body: links(9)}); err != nil {
		t.Fatalf("mastodon has no link limit: %v", err)
	}
}

// 7. Overview, Rate limiting (https://developers.facebook.com/docs/threads/overview/):
// 250 of 250 used gives QUOTA_REACHED and no container.
func TestThreadsQuotaReached(t *testing.T) {
	g := newGraph(t)
	g.quota = [2]int{250, 250}
	_, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken())
	if codeOf(err) != "QUOTA_REACHED" || len(g.containers()) != 0 {
		t.Fatalf("%v, %d containers", err, len(g.containers()))
	}
	g.quota = [2]int{249, 250}
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken()); err != nil {
		t.Fatalf("249 of 250: %v", err)
	}
}

// 8. Troubleshooting (https://developers.facebook.com/docs/threads/troubleshooting/):
// the status poll.
func TestThreadsStatusPoll(t *testing.T) {
	g := newGraph(t)
	g.statuses = []string{"IN_PROGRESS", "IN_PROGRESS", "FINISHED"}
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken()); err != nil {
		t.Fatal(err)
	}
	if n := len(g.posts); n != 1 {
		t.Fatalf("%d posts", n)
	}

	g.statuses = []string{"ERROR:FAILED_DOWNLOADING_VIDEO\x1b[31m: the media could not be fetched"}
	_, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken())
	if codeOf(err) != "REMOTE_REFUSED" || !strings.Contains(err.Error(), "FAILED_DOWNLOADING_VIDEO") || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("error status: %v", err)
	}

	now := fakeClock(t)
	start := *now
	g.statuses = make([]string, 1000)
	for i := range g.statuses {
		g.statuses[i] = "IN_PROGRESS"
	}
	g.posts = map[string]string{}
	_, err = Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken())
	if codeOf(err) != "TIMEOUT" || now.Sub(start) > threadsPollMost || len(g.posts) != 0 {
		t.Fatalf("cap: %v after %s, %d posts", err, now.Sub(start), len(g.posts))
	}
}

// 9. Troubleshooting: threads_publish sent again with the same creation_id
// returns the post already made. A timeout is resent once.
func TestThreadsPublishResendsOnce(t *testing.T) {
	g := newGraph(t)
	g.hangOnce = true
	old := httpClient
	c := *old
	c.Timeout = 300 * time.Millisecond
	httpClient = &c
	t.Cleanup(func() { httpClient = old })
	res, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken())
	if err != nil {
		t.Fatal(err)
	}
	var cids []string
	for _, r := range g.calls() {
		if strings.HasSuffix(r.Path, "/threads_publish") {
			cids = append(cids, r.Form.Get("creation_id"))
		}
	}
	if len(cids) != 2 || cids[0] != cids[1] || len(g.posts) != 1 || res.URL == "" {
		t.Fatalf("creation_ids %v, %d posts, result %+v", cids, len(g.posts), res)
	}
}

// 10. A saved container is published, with no new one; Prepared is told
// the container before the publish, and "" when it expired.
func TestThreadsResumesASavedContainer(t *testing.T) {
	g := newGraph(t)
	var told []string
	c := Content{Body: "hi", Resume: "90077", Prepared: func(ref string) { told = append(told, ref) }}
	if _, err := Publish(t.Context(), thChannel(), c, freshToken()); err != nil {
		t.Fatal(err)
	}
	if len(g.containers()) != 0 || g.posts["90077"] == "" || strings.Join(told, ",") != "90077" {
		t.Fatalf("%d containers, posts %v, told %v", len(g.containers()), g.posts, told)
	}
	told = nil
	g.statuses = []string{"EXPIRED"}
	_, err := Publish(t.Context(), thChannel(), Content{Body: "hi", Resume: "90078", Prepared: func(ref string) { told = append(told, ref) }}, freshToken())
	if err == nil || !strings.Contains(err.Error(), "expired") || strings.Join(told, ",") != "90078," {
		t.Fatalf("expired: %v, told %q", err, told)
	}
	told = nil
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi", Prepared: func(ref string) { told = append(told, ref) }}, freshToken()); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0] == "" {
		t.Fatalf("a new container was not told: %v", told)
	}
}

// 11. The image check (docs/design/threads-channel.md, "Images"): the URL
// must serve the file's bytes, as a JPEG or PNG of at most 8 MiB, from a
// public address; a media base with a query is refused.
func TestThreadsImageCheck(t *testing.T) {
	data := append(append([]byte(nil), pngHeader...), []byte("the picture")...)
	img := writeFile(t, "a.png", data)
	changed := append([]byte(nil), data...)
	changed[len(changed)-1] ^= 1
	routes := map[string]http.HandlerFunc{
		"/ok/a.png":      pngAnswer(data),
		"/changed/a.png": pngAnswer(changed),
		"/html/a.png": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(data)
		},
		"/big/a.png": pngAnswer(append(append([]byte(nil), data...), make([]byte, threadsImageSize+1-len(data))...)),
		"/inside/a.png": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://10.0.0.1/a.png", http.StatusFound)
		},
	}
	s := newSite(t, routes)
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	g := newGraph(t)
	for _, c := range []struct {
		dir  string
		want string
	}{
		{"ok", ""},
		{"changed", "other bytes"},
		{"missing", "answered 404"},
		{"html", "not a JPEG or PNG"},
		{"big", "more than"},
		{"inside", "not public"},
	} {
		d := thChannel()
		d.MediaBase = s.base + "/" + c.dir + "/"
		g.reqs = nil
		_, err := Publish(t.Context(), d, Content{Body: "pic", Media: []string{img}}, freshToken())
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.dir, err)
		case c.want != "" && (codeOf(err) != "MEDIA_NOT_ALLOWED" || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: want MEDIA_NOT_ALLOWED with %q, got %v", c.dir, c.want, err)
		case c.want != "" && len(g.containers()) != 0:
			t.Errorf("%s: a container was made", c.dir)
		}
	}
	// no media base at all
	_, err := Publish(t.Context(), thChannel(), Content{Body: "pic", Media: []string{img}}, freshToken())
	if codeOf(err) != "MEDIA_NOT_ALLOWED" {
		t.Fatalf("no media base: %v", err)
	}
	// the image host gets no credential
	for _, r := range s.hits {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("User-Agent") != threadsUserAgent {
			t.Fatalf("image request headers %v", r.Header)
		}
	}
	// the media base rules
	for raw, want := range map[string]string{
		"https://example.com/k/?sig=1": "query",
		"https://example.com/k/#x":     "query or a fragment",
		"http://example.com/k/":        "https",
		"https://u:p@example.com/k/":   "user name",
		"https://203.0.113.9/k/":       "IP address",
		"https://inside.example/k/":    "not public",
		"https://nowhere.example/k/":   "does not resolve",
	} {
		useFetcher(t, s, fakeDNS{"example.com": {netip.MustParseAddr("93.184.215.14")}, "inside.example": {netip.MustParseAddr("10.1.2.3")}}, true)
		_, err := CheckMediaBase(t.Context(), raw)
		if codeOf(err) != "USAGE" || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want USAGE with %q, got %v", raw, want, err)
		}
	}
	got, err := CheckMediaBase(t.Context(), "https://example.com/k")
	if err != nil || got != "https://example.com/k/" {
		t.Fatalf("a good base: %q %v", got, err)
	}
}

func pngAnswer(b []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(b)
	}
}

// 12. Overview: Threads takes JPEG and PNG only; Bluesky still takes GIF
// and WebP. Publishing reference: alt text at most 1,000 characters.
func TestThreadsImageTypes(t *testing.T) {
	gif := writeFile(t, "a.gif", []byte("GIF89a\x01\x00\x01\x00"))
	webp := writeFile(t, "a.webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "))
	png := writeFile(t, "a.png", pngHeader)
	th, bs := thChannel(), &store.Channel{Provider: store.Bluesky}
	for _, f := range []string{gif, webp} {
		if err := CheckMedia(th, Content{Media: []string{f}}); err == nil || !strings.Contains(err.Error(), "only JPEG and PNG") {
			t.Errorf("threads %s: %v", f, err)
		}
		if err := CheckMedia(bs, Content{Media: []string{f}}); err != nil {
			t.Errorf("bluesky %s: %v", f, err)
		}
	}
	if err := CheckMedia(th, Content{Media: []string{png}, Alt: []string{strings.Repeat("a", 1000)}}); err != nil {
		t.Fatalf("1000 alt: %v", err)
	}
	if err := CheckMedia(th, Content{Media: []string{png}, Alt: []string{strings.Repeat("a", 1001)}}); err == nil {
		t.Fatal("1001 alt passed")
	}
	if err := CheckMedia(th, Content{Media: []string{png, png, png, png, png}}); err == nil {
		t.Fatal("5 images passed")
	}
	big := writeFile(t, "big.png", append(append([]byte(nil), pngHeader...), make([]byte, threadsImageSize)...))
	if err := CheckMedia(th, Content{Media: []string{big}}); err == nil {
		t.Fatal("an image over 8 MiB passed")
	}
	if got := postText(th, Content{Body: "x", Media: []string{png}}); strings.Contains(got, png) {
		t.Fatalf("threads lists the media path in the text: %q", got)
	}
}

// 13. Long-lived tokens (https://developers.facebook.com/docs/threads/get-started/long-lived-tokens/):
// the exchange answers access_token and expires_in; an error names no
// secret and no query.
func TestThreadsExchange(t *testing.T) {
	g := newGraph(t)
	tok, exp, err := ThreadsExchange(t.Context(), "SHORTLIVEDTOKEN1", "APPSECRET12345")
	if err != nil || tok != "THNEWLONGTOKEN987654321" || exp.Sub(threadsNow()) != 5183944*time.Second {
		t.Fatalf("%q %v %v", tok, exp, err)
	}
	r := g.calls()[0]
	q, _ := url.ParseQuery(r.Query)
	if r.Path != "/access_token" || q.Get("grant_type") != "th_exchange_token" || q.Get("client_secret") != "APPSECRET12345" || q.Get("access_token") != "SHORTLIVEDTOKEN1" {
		t.Fatalf("exchange request %+v", r)
	}
	// Get access tokens: the exchange's own error shape
	g.fail["/access_token"] = `{"error_type":"OAuthException","code":190,"error_message":"Session has expired for APPSECRET12345"}`
	_, _, err = ThreadsExchange(t.Context(), "SHORTLIVEDTOKEN1", "APPSECRET12345")
	if codeOf(err) != "REMOTE_REFUSED" || !strings.Contains(err.Error(), "Session has expired") || strings.Contains(err.Error(), "APPSECRET12345") ||
		!strings.Contains(errHint(err), "short-lived token has expired") {
		t.Fatalf("expired: %v (%s)", err, errHint(err))
	}
	g.srv.Close()
	_, _, err = ThreadsExchange(t.Context(), "SHORTLIVEDTOKEN1", "APPSECRET12345")
	if err == nil || strings.Contains(err.Error(), "APPSECRET12345") || strings.Contains(err.Error(), "SHORTLIVEDTOKEN1") || strings.Contains(err.Error(), "client_secret") {
		t.Fatalf("transport error %v", err)
	}
}

func errHint(err error) string {
	var e *out.Error
	if errors.As(err, &e) {
		return e.Hint
	}
	return ""
}

// 14. Long-lived tokens: a token can be refreshed once it is 24 hours old.
// Kongkow refreshes at 24 hours old with fewer than 30 days left.
func TestThreadsRefresh(t *testing.T) {
	g := newGraph(t)
	g.refresh = `{"access_token":"THREFRESHEDTOKEN555","token_type":"bearer","expires_in":5184000}`
	var saved []string
	old := SaveRefreshed
	SaveRefreshed = func(ref, provider, host, value string, _, _ time.Time) error {
		saved = append(saved, ref+" "+provider+" "+value)
		return nil
	}
	t.Cleanup(func() { SaveRefreshed = old })
	now := threadsNow()
	left := 29 * 24 * time.Hour

	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, thResolve(now.Add(-23*time.Hour), now.Add(left))); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 0 {
		t.Fatalf("23 hours old was refreshed: %v", saved)
	}

	g.reqs = nil
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, thResolve(now.Add(-25*time.Hour), now.Add(left))); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0] != "credential:th threads THREFRESHEDTOKEN555" {
		t.Fatalf("saved %v", saved)
	}
	calls := g.calls()
	if calls[0].Path != "/refresh_access_token" || calls[0].Auth != "Bearer "+thToken || strings.Contains(calls[0].Query, thToken) {
		t.Fatalf("refresh request %+v", calls[0])
	}
	for _, r := range calls[1:] {
		if r.Auth != "Bearer THREFRESHEDTOKEN555" {
			t.Fatalf("%s used %q after the refresh", r.Path, r.Auth)
		}
	}

	g.refresh, saved = "", nil
	res, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, thResolve(now.Add(-25*time.Hour), now.Add(left)))
	if err != nil || !strings.Contains(res.Warning, "refresh failed") || len(saved) != 0 {
		t.Fatalf("failed refresh: %+v %v %v", res, err, saved)
	}
}

// 15. Graph API, Handle errors (https://developers.facebook.com/docs/graph-api/guides/error-handling/)
// and Get access tokens (https://developers.facebook.com/docs/threads/get-started/get-access-tokens-and-permissions/):
// each row of the mapping, from either shape.
func TestThreadsErrorMapping(t *testing.T) {
	graphShape := func(code, sub int, typ, msg string) string {
		return fmt.Sprintf(`{"error":{"message":%q,"type":%q,"code":%d,"error_subcode":%d,"fbtrace_id":"Ftr"}}`, msg, typ, code, sub)
	}
	flatShape := func(code int, typ, msg string) string {
		return fmt.Sprintf(`{"error_type":%q,"code":%d,"error_message":%q}`, typ, code, msg)
	}
	for _, c := range []struct {
		name     string
		status   int
		body     string
		exchange bool
		code     string
		hint     string
	}{
		{"expired graph", 400, graphShape(190, 0, "OAuthException", "Error validating access token"), false, "REMOTE_REFUSED", "expired or was revoked"},
		{"expired flat", 400, flatShape(190, "OAuthException", "Error validating access token"), false, "REMOTE_REFUSED", "expired or was revoked"},
		{"oauth no subcode", 400, graphShape(1, 0, "OAuthException", "x"), false, "REMOTE_REFUSED", "expired or was revoked"},
		{"subcode 463", 400, graphShape(2, 463, "Other", "x"), false, "REMOTE_REFUSED", "expired or was revoked"},
		{"subcode 467", 400, graphShape(2, 467, "Other", "x"), false, "REMOTE_REFUSED", "expired or was revoked"},
		{"permission 10", 403, graphShape(10, 0, "Other", "no permission"), false, "REMOTE_REFUSED", "threads_content_publish"},
		{"permission 200", 403, flatShape(200, "Other", "no permission"), false, "REMOTE_REFUSED", "threads_content_publish"},
		{"permission 299", 403, graphShape(299, 0, "Other", "no permission"), false, "REMOTE_REFUSED", "threads_content_publish"},
		{"throttle 4", 400, graphShape(4, 0, "Other", "too many"), false, "QUOTA_REACHED", "throttles"},
		{"throttle 17", 400, flatShape(17, "Other", "too many"), false, "QUOTA_REACHED", "throttles"},
		{"throttle 341", 400, graphShape(341, 0, "Other", "too many"), false, "QUOTA_REACHED", "throttles"},
		{"link limit", 400, graphShape(100, 0, "Other", "THREADS_API__LINK_LIMIT_EXCEEDED"), false, "TOO_MANY_LINKS", "at most 5"},
		{"other", 500, graphShape(1, 99, "Other", "server sad"), false, "REMOTE_REFUSED", "Meta's message"},
		{"not json", 502, "<html>bad gateway</html>", false, "REMOTE_REFUSED", "Meta's message"},
		{"exchange expired", 400, flatShape(190, "OAuthException", "Session has expired"), true, "REMOTE_REFUSED", "short-lived token has expired"},
	} {
		err := threadsError(c.status, nil, []byte(c.body), c.exchange, thToken)
		if codeOf(err) != c.code || !strings.Contains(errHint(err), c.hint) {
			t.Errorf("%s: %v (hint %q)", c.name, err, errHint(err))
		}
		if c.code == "REMOTE_REFUSED" && !errors.Is(err, ErrRefused) {
			t.Errorf("%s: not ErrRefused", c.name)
		}
		if !strings.Contains(err.Error(), "HTTP "+strconv.Itoa(c.status)) {
			t.Errorf("%s: no HTTP status in %v", c.name, err)
		}
	}
	// a stand-in answer through the whole call
	g := newGraph(t)
	g.fail["/v1.0/"+thUser+"/threads"] = graphShape(4, 0, "OAuthException", "Application request limit reached")
	_, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken())
	if codeOf(err) != "QUOTA_REACHED" || !strings.Contains(errHint(err), "throttles") {
		t.Fatalf("through the call: %v", err)
	}
	// container EXPIRED and a refused connection
	g.fail = map[string]string{}
	g.statuses = []string{"EXPIRED"}
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken()); !strings.Contains(errHint(err), "container expired") {
		t.Fatalf("expired container: %v", err)
	}
	g.srv.Close()
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("no answer: %v", err)
	}
}

// 18. IDs in an answer are digits only before they go into a path.
func TestThreadsRefusesNonDigitIDs(t *testing.T) {
	g := newGraph(t)
	g.me = `{"id":"../../evil","username":"x"}`
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi"}, freshToken()); err == nil || len(g.calls()) != 1 {
		t.Fatalf("user ID: %v after %d calls", err, len(g.calls()))
	}
	g.me = `{"id":"` + thUser + `","username":"x"}`
	if _, err := Publish(t.Context(), thChannel(), Content{Body: "hi", Resume: "9/../threads"}, freshToken()); err == nil || len(g.containers()) != 0 {
		t.Fatalf("saved container: %v", err)
	}
	for _, r := range g.calls() {
		if strings.Contains(r.Path, "..") || strings.Contains(r.Path, "evil") {
			t.Fatalf("a bad ID reached a path: %s", r.Path)
		}
	}
}

// test and info: the token facts, the short-lived kind, the missing
// permission and the quota line.
func TestThreadsTestAndInfo(t *testing.T) {
	g := newGraph(t)
	res, err := Test(t.Context(), thChannel(), freshToken())
	if err != nil || res.To != "@example_handle" || res.TokenExpiresAt.IsZero() || len(res.Scopes) != 2 || res.DataAccessExpiresAt.IsZero() {
		t.Fatalf("%+v %v", res, err)
	}
	i, err := AccountInfo(t.Context(), thChannel(), freshToken())
	want := Quota{Used: 4, Total: 250, Window: "rolling 24 hours"}
	if err != nil || i.PostsToday == nil || *i.PostsToday != want || i.TextLimit != 500 || i.Images != 20 || i.ImageBytes != 8388608 ||
		i.PublishTextLimit != 500 || i.PublishImages != 4 || i.PublishImageBytes != 8388608 {
		t.Fatalf("info %+v %v", i, err)
	}
	g.debug = `{"data":{"is_valid":true,"issued_at":1766800000,"expires_at":1766803600,"scopes":["threads_basic","threads_content_publish"]}}`
	if _, err := Test(t.Context(), thChannel(), freshToken()); codeOf(err) != "CREDENTIAL_KIND" || !strings.Contains(errHint(err), "--exchange") {
		t.Fatalf("short-lived: %v", err)
	}
	g.debug = `{"data":{"is_valid":true,"issued_at":1766700000,"expires_at":1771884000,"scopes":["threads_basic"]}}`
	if _, err := Test(t.Context(), thChannel(), freshToken()); codeOf(err) != "REMOTE_REFUSED" || !strings.Contains(err.Error(), "threads_content_publish") {
		t.Fatalf("no publish scope: %v", err)
	}
	if h, err := CredentialHost(thChannel()); err != nil || !strings.HasPrefix(h, "127.0.0.1:") {
		t.Fatalf("host %q %v", h, err)
	}
}

// The production host is graph.threads.net, and nothing else.
func TestThreadsHostIsFixed(t *testing.T) {
	if threadsBase != "https://graph.threads.net" {
		t.Fatalf("threadsBase %q", threadsBase)
	}
	if h, err := CredentialHost(thChannel()); err != nil || h != "graph.threads.net" {
		t.Fatalf("host %q %v", h, err)
	}
	b, err := os.ReadFile("threads.go")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(b, []byte("threadsBase = ")) != 1 {
		t.Fatal("threadsBase is set outside its declaration")
	}
}
