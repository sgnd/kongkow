package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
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
	fbToken  = "FBPAGETOKEN0123456789abc"
	fbPage   = "123456789012345"
	fbPerson = "24000000000000001"
	fbConv   = "t_10161234567890"
)

type fbReq struct {
	Method, Path, Query, Auth, Type string
	Form                            url.Values
	Body                            []byte
	Parts                           map[string]string // multipart: field -> value ("<file NAME>" for a file)
}

// meta is a stand-in Graph API for a Page.
type meta struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	reqs    []fbReq
	usage   int               // call_count in X-Business-Use-Case-Usage; -1 sends none
	photos  int               // photo IDs handed out
	answer  map[string]string // path -> 200 body, over the defaults
	fail    map[string]string // path -> error body, answered with 400
	hang    map[string]bool   // path -> never answer
	debug   string
	lastMsg time.Time // when the person's newest message was sent
	// accounts answers /me/accounts for its query, over the default
	accounts func(q url.Values) string
}

func newMeta(t *testing.T) *meta {
	t.Helper()
	m := &meta{t: t, answer: map[string]string{}, fail: map[string]string{}, hang: map[string]bool{},
		debug:   `{"data":{"app_id":"1","type":"PAGE","is_valid":true,"expires_at":0,"data_access_expires_at":1790000000,"scopes":["pages_manage_posts","pages_messaging","pages_read_engagement"]}}`,
		lastMsg: time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)}
	m.srv = httptest.NewTLSServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	trustTestServer(t, m.srv)
	old, oldNow := facebookBase, facebookNow
	facebookBase = m.srv.URL
	now := m.lastMsg.Add(time.Hour)
	facebookNow = func() time.Time { return now }
	t.Cleanup(func() { facebookBase, facebookNow = old, oldNow })
	return m
}

func (m *meta) serve(w http.ResponseWriter, r *http.Request) {
	req := fbReq{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Type: r.Header.Get("Content-Type")}
	req.Body, _ = io.ReadAll(r.Body)
	mt, params, _ := mime.ParseMediaType(req.Type)
	switch mt {
	case "application/x-www-form-urlencoded":
		req.Form, _ = url.ParseQuery(string(req.Body))
	case "multipart/form-data":
		req.Parts = map[string]string{}
		mr := multipart.NewReader(bytes.NewReader(req.Body), params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			if p.FileName() != "" {
				req.Parts[p.FormName()] = "<file " + p.FileName() + " " + strconv.Itoa(len(b)) + ">"
			} else {
				req.Parts[p.FormName()] = string(b)
			}
		}
	}
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	hang := m.hang[r.URL.Path]
	m.mu.Unlock()
	// Get long-lived tokens: only the exchange carries a token in its query
	if r.URL.Path != "/v27.0/oauth/access_token" && r.URL.Query().Has("access_token") {
		m.t.Errorf("%s %s: access_token in the query", r.Method, r.URL.Path)
	}
	if hang {
		<-r.Context().Done()
		return
	}
	// Rate limiting: X-Business-Use-Case-Usage, per business ID, percentages
	if m.usage >= 0 {
		w.Header().Set("X-Business-Use-Case-Usage",
			fmt.Sprintf(`{"%s":[{"type":"pages","call_count":%d,"total_cputime":1,"total_time":2,"estimated_time_to_regain_access":0}]}`, fbPage, m.usage))
	}
	if body, ok := m.fail[r.URL.Path]; ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(body))
		return
	}
	if body, ok := m.answer[r.URL.Path]; ok {
		_, _ = w.Write([]byte(body))
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/v27.0")
	switch {
	// Get long-lived tokens: access_token, token_type, expires_in
	case p == "/oauth/access_token":
		_, _ = w.Write([]byte(`{"access_token":"LONGUSERTOKEN987654","token_type":"bearer","expires_in":5183944}`))
	// Get long-lived tokens, "Long-lived Page token": /me/accounts lists
	// the Pages with their own access_token
	case p == "/me/accounts" && m.accounts != nil:
		_, _ = w.Write([]byte(m.accounts(r.URL.Query())))
	case p == "/me/accounts":
		_, _ = w.Write([]byte(`{"data":[{"id":"999","name":"Other","access_token":"OTHERPAGETOKEN111","tasks":["ANALYZE"]},` +
			`{"id":"` + fbPage + `","name":"Example Page","access_token":"` + fbToken + `","tasks":["CREATE_CONTENT","MANAGE","MODERATE","MESSAGING"]}],` +
			`"paging":{"cursors":{"before":"QVFI","after":"QVFJ"}}}`))
	// Debug access token: data.is_valid, expires_at, scopes
	case p == "/debug_token":
		_, _ = w.Write([]byte(m.debug))
	// Graph API /me with a Page token: the Page's id and name
	case p == "/me":
		_, _ = w.Write([]byte(`{"id":"` + fbPage + `","name":"Example Page"}`))
	// Page photos reference: POST /{page-id}/photos answers the photo id
	case p == "/"+fbPage+"/photos":
		m.mu.Lock()
		m.photos++
		id := 700000 + m.photos
		m.mu.Unlock()
		fmt.Fprintf(w, `{"id":"%d"}`, id)
	// Page feed reference: POST /{page-id}/feed answers {"id": "PAGE_POST"}
	case p == "/"+fbPage+"/feed" && r.Method == http.MethodPost:
		_, _ = w.Write([]byte(`{"id":"` + fbPage + `_555"}`))
	// Page feed reference: GET /{page-id}/feed lists posts with paging
	case p == "/"+fbPage+"/feed":
		_, _ = w.Write([]byte(`{"data":[` +
			`{"id":"` + fbPage + `_1","message":"Our news\u0007","created_time":"2026-12-27T08:00:00+0000","permalink_url":"https://www.facebook.com/` + fbPage + `_1","from":{"id":"` + fbPage + `","name":"Example Page"},"is_published":true},` +
			`{"id":"` + fbPage + `_2","message":"Visitor says\u202e hi","created_time":"2026-12-27T07:00:00+0000","permalink_url":"http://evil.example/x","from":{"id":"` + fbPerson + `","name":"A Visitor"}},` +
			`{"id":"` + fbPage + `_3","message":"draft","created_time":"2026-12-27T06:00:00+0000","from":{"id":"` + fbPage + `","name":"Example Page"},"is_published":false}],` +
			`"paging":{"cursors":{"before":"QVFIUa","after":"QVFIUb"},"next":"https://graph.facebook.com/v27.0/x"}}`))
	// Pages API, Posts: GET /{post-id}?fields=permalink_url
	case p == "/"+fbPage+"_555":
		_, _ = w.Write([]byte(`{"permalink_url":"https://www.facebook.com/` + fbPage + `_555","id":"` + fbPage + `_555"}`))
	// Conversations: GET /{page-id}/conversations?platform=messenger
	case p == "/"+fbPage+"/conversations":
		_, _ = w.Write([]byte(`{"data":[{"id":"` + fbConv + `","updated_time":"2026-12-27T08:00:00+0000","unread_count":2,` +
			`"participants":{"data":[{"id":"` + fbPerson + `","name":"A Person"},{"id":"` + fbPage + `","name":"Example Page"}]}},` +
			`{"id":"t_bad/../x","updated_time":"2026-12-27T08:00:00+0000"}],"paging":{"cursors":{"after":"QVFIUc"}}}`))
	// Conversations: GET /{conversation-id}?fields=messages{...}; only the
	// 20 most recent messages have details
	case p == "/"+fbConv:
		var msgs []string
		for i := range 25 {
			from := `{"id":"` + fbPerson + `","name":"A Person"}`
			if i%2 == 1 {
				from = `{"id":"` + fbPage + `","name":"Example Page"}`
			}
			at := m.lastMsg.Add(-time.Duration(i) * time.Minute).Format(facebookTimeForm)
			msgs = append(msgs, `{"id":"m_`+strconv.Itoa(i)+`","created_time":"`+at+`","from":`+from+`,"message":"text `+strconv.Itoa(i)+`"}`)
		}
		_, _ = w.Write([]byte(`{"participants":{"data":[{"id":"` + fbPerson + `","name":"A Person"},{"id":"` + fbPage + `","name":"Example Page"}]},` +
			`"messages":{"data":[` + strings.Join(msgs, ",") + `]},"id":"` + fbConv + `"}`))
	// Send messages: POST /{page-id}/messages answers recipient_id, message_id
	case p == "/"+fbPage+"/messages":
		_, _ = w.Write([]byte(`{"recipient_id":"` + fbPerson + `","message_id":"m_AG5Hz"}`))
	default:
		m.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (m *meta) calls() []fbReq {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slicesClone(m.reqs)
}

func slicesClone(r []fbReq) []fbReq { return append([]fbReq(nil), r...) }

// steps are the calls as "METHOD path".
func (m *meta) steps() []string {
	var s []string
	for _, r := range m.calls() {
		s = append(s, r.Method+" "+strings.TrimPrefix(r.Path, "/v27.0"))
	}
	return s
}

func (m *meta) count(method, path string) int {
	n := 0
	for _, s := range m.steps() {
		if s == method+" "+path {
			n++
		}
	}
	return n
}

func fbChannel() *store.Channel {
	return &store.Channel{Name: "news", Provider: store.Facebook, Credential: "credential:fb", Page: &store.Page{ID: fbPage, Name: "Example Page"}}
}

func fbResolve(_, provider, host string) (Login, error) {
	if provider != store.Facebook || host == "" {
		return Login{}, errors.New("wrong provider")
	}
	return Login{Value: fbToken}, nil
}

func fbImage(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// 1. Page feed reference: a text post with a link is /me (the usage),
// feed, permalink; the body has the message with the signature and the
// first link as link.
func TestFacebookTextPost(t *testing.T) {
	m := newMeta(t)
	d := fbChannel()
	d.Signature = "-- from Kongkow"
	r, err := Publish(t.Context(), d, Content{Body: "Our release https://example.com/notes and https://example.org/b\n\n" + d.Signature}, fbResolve)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.steps(), ", "); got != "GET /me, POST /"+fbPage+"/feed, GET /"+fbPage+"_555" {
		t.Fatalf("steps %s", got)
	}
	f := m.calls()[1].Form
	if !strings.HasSuffix(f.Get("message"), "-- from Kongkow") || f.Get("link") != "https://example.com/notes" {
		t.Fatalf("form %v", f)
	}
	if r.URL != "https://www.facebook.com/"+fbPage+"_555" || r.Warning != "" || r.Usage == nil || r.Usage.CallCount != 0 {
		t.Fatalf("result %+v", r)
	}
	// --no-card: the link stays in the text only
	if _, err := Publish(t.Context(), d, Content{Body: "see https://example.com", NoCard: true}, fbResolve); err != nil {
		t.Fatal(err)
	}
	if f := m.calls()[4].Form; f.Has("link") {
		t.Fatalf("--no-card sent link: %v", f)
	}
}

// 2. Page photos reference: each image is uploaded unpublished as
// multipart, then attached to the feed post in order, without link.
func TestFacebookImages(t *testing.T) {
	for _, n := range []int{1, 4} {
		m := newMeta(t)
		var media []string
		for i := range n {
			media = append(media, fbImage(t, fmt.Sprintf("p%d.png", i), pngOf(t, 2, 2)))
		}
		r, err := Publish(t.Context(), fbChannel(), Content{Body: "pics https://example.com", Media: media}, fbResolve)
		if err != nil {
			t.Fatal(err)
		}
		cs := m.calls()
		if len(cs) != n+3 {
			t.Fatalf("%d images: steps %v", n, m.steps())
		}
		for i := 1; i <= n; i++ {
			c := cs[i]
			if c.Path != "/v27.0/"+fbPage+"/photos" || c.Parts["published"] != "false" || !strings.HasPrefix(c.Parts["source"], fmt.Sprintf("<file p%d.png", i-1)) ||
				c.Auth != "Bearer "+fbToken {
				t.Fatalf("upload %d: %+v", i, c)
			}
		}
		f := cs[n+1].Form
		if f.Has("link") {
			t.Fatalf("link with images: %v", f)
		}
		for i := range n {
			if want := fmt.Sprintf(`{"media_fbid":"%d"}`, 700001+i); f.Get(fmt.Sprintf("attached_media[%d]", i)) != want {
				t.Fatalf("attached_media[%d] = %q, want %s", i, f.Get(fmt.Sprintf("attached_media[%d]", i)), want)
			}
		}
		if r.URL == "" {
			t.Fatal("no url")
		}
	}
}

// 3. The token is only in the header; the user tokens and the app secret
// never show in an error; the stand-in fails a query with access_token.
func TestFacebookTokensStayHidden(t *testing.T) {
	m := newMeta(t)
	if _, err := Publish(t.Context(), fbChannel(), Content{Body: "hi"}, fbResolve); err != nil {
		t.Fatal(err)
	}
	for _, c := range m.calls() {
		if c.Auth != "Bearer "+fbToken || strings.Contains(c.Query, fbToken) || strings.Contains(c.Path, fbToken) {
			t.Fatalf("token outside the header: %+v", c)
		}
	}
	// a refusal that quotes every secret
	const short, secret = "SHORTUSERTOKEN12345", "APPSECRET0987654321"
	m.fail["/v27.0/oauth/access_token"] = `{"error":{"message":"bad ` + short + ` ` + secret + `","type":"Other","code":1}}`
	_, err := FacebookExchange(t.Context(), short, "1234", secret, fbPage)
	if err == nil || strings.Contains(err.Error(), short) || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "client_secret") {
		t.Fatalf("exchange error: %v", err)
	}
	m.fail["/v27.0/me"] = `{"error":{"message":"token ` + fbToken + ` refused","type":"OAuthException","code":190,"fbtrace_id":"AbC"}}`
	_, err = Publish(t.Context(), fbChannel(), Content{Body: "hi"}, fbResolve)
	if err == nil || strings.Contains(err.Error(), fbToken) || !strings.Contains(err.Error(), "fbtrace_id AbC") {
		t.Fatalf("publish error: %v", err)
	}
	// no answer: the exchange's address is shown without its query
	facebookBase = "https://127.0.0.1:1"
	_, err = FacebookExchange(t.Context(), short, "1234", secret, fbPage)
	if err == nil || strings.Contains(err.Error(), short) || strings.Contains(err.Error(), secret) || !errors.Is(err, ErrUnreachable) {
		t.Fatalf("unreachable exchange: %v", err)
	}
}

// 4. A redirect to another host is not followed.
func TestFacebookRedirectIsNotFollowed(t *testing.T) {
	hit := false
	other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	t.Cleanup(other.Close)
	m := newMeta(t)
	m.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	})
	_, err := Publish(t.Context(), fbChannel(), Content{Body: "hi"}, fbResolve)
	if err == nil || hit || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("redirect: %v, other host reached %v", err, hit)
	}
}

// 5. The feed post times out: TIMEOUT with the feed hint, one request.
func TestFacebookPostIsNeverResent(t *testing.T) {
	m := newMeta(t)
	m.hang["/v27.0/"+fbPage+"/feed"] = true
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := Publish(ctx, fbChannel(), Content{Body: "hi"}, fbResolve)
	if codeOf(err) != "TIMEOUT" || !strings.Contains(errHint(err), "channel facebook feed") {
		t.Fatalf("timeout: %v (hint %q)", err, errHint(err))
	}
	if n := m.count(http.MethodPost, "/"+fbPage+"/feed"); n != 1 {
		t.Fatalf("%d feed posts", n)
	}
}

// 6. Get long-lived tokens: --page picks the entry of /me/accounts; a Page
// not in the list is USAGE.
func TestFacebookExchange(t *testing.T) {
	m := newMeta(t)
	tok, err := FacebookExchange(t.Context(), "SHORTUSERTOKEN12345", "1234", "APPSECRET0987654321", fbPage)
	if err != nil || tok != fbToken {
		t.Fatalf("exchange %q %v", tok, err)
	}
	cs := m.calls()
	q, _ := url.ParseQuery(cs[0].Query)
	if cs[0].Path != "/v27.0/oauth/access_token" || q.Get("grant_type") != "fb_exchange_token" || q.Get("client_id") != "1234" ||
		q.Get("fb_exchange_token") != "SHORTUSERTOKEN12345" || cs[0].Auth != "" {
		t.Fatalf("exchange request %+v", cs[0])
	}
	if cs[1].Path != "/v27.0/me/accounts" || cs[1].Auth != "Bearer LONGUSERTOKEN987654" || strings.Contains(cs[1].Query, "LONGUSER") {
		t.Fatalf("accounts request %+v", cs[1])
	}
	if _, err := FacebookExchange(t.Context(), "SHORTUSERTOKEN12345", "1234", "APPSECRET0987654321", "42"); codeOf(err) != "USAGE" {
		t.Fatalf("page not listed: %v", err)
	}
	for _, bad := range [][2]string{{"12a", fbPage}, {"1234", "12/3"}} {
		if _, err := FacebookExchange(t.Context(), "s", bad[0], "x", bad[1]); codeOf(err) != "USAGE" {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}

// 7. Page photos reference: JPEG, PNG or GIF (WebP refused for Facebook),
// at most 4 MiB, at most 4 images; nothing is sent when one fails.
func TestFacebookImageRules(t *testing.T) {
	m := newMeta(t)
	png := pngOf(t, 2, 2)
	exact := append(append([]byte{}, png...), make([]byte, facebookImageSize-len(png))...)
	gif := append([]byte("GIF89a"), make([]byte, 20)...)
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 20)...)
	ok := []string{fbImage(t, "exact.png", exact), fbImage(t, "a.gif", gif)}
	if _, err := Publish(t.Context(), fbChannel(), Content{Body: "x", Media: ok}, fbResolve); err != nil {
		t.Fatalf("4 MiB and GIF: %v", err)
	}
	before := len(m.calls())
	for name, media := range map[string][]string{
		"4 MiB + 1": {fbImage(t, "big.png", append(exact, 0))},
		"webp":      {fbImage(t, "a.webp", webp)},
		"fifth":     {ok[0], ok[0], ok[0], ok[0], ok[0]},
	} {
		_, err := Publish(t.Context(), fbChannel(), Content{Body: "x", Media: media}, fbResolve)
		if codeOf(err) != "MEDIA_NOT_ALLOWED" {
			t.Errorf("%s: %v", name, err)
		}
		if err := CheckMedia(fbChannel(), Content{Media: media}); err == nil {
			t.Errorf("%s: CheckMedia let it pass", name)
		}
	}
	if len(m.calls()) != before {
		t.Fatalf("a refused image sent %v", m.steps()[before:])
	}
}

// 8. Rate limiting: usage at 95 sends no write; at 80 a warning, and sent.
func TestFacebookUsage(t *testing.T) {
	m := newMeta(t)
	m.usage = 95
	if _, err := Publish(t.Context(), fbChannel(), Content{Body: "hi"}, fbResolve); codeOf(err) != "QUOTA_REACHED" {
		t.Fatalf("95: %v", err)
	}
	if m.count(http.MethodPost, "/"+fbPage+"/feed") != 0 {
		t.Fatal("a write at 95")
	}
	m.usage = 80
	r, err := Publish(t.Context(), fbChannel(), Content{Body: "hi"}, fbResolve)
	if err != nil || !strings.Contains(r.Warning, "80%") || r.Usage.Most() != 80 {
		t.Fatalf("80: %+v %v", r, err)
	}
	i, err := AccountInfo(t.Context(), fbChannel(), fbResolve)
	if err != nil || !strings.Contains(i.Warning, "80%") || i.Usage.CallCount != 80 || i.Usage.TotalTime != 2 || i.Usage.TotalCPUTime != 1 ||
		i.TextLimit != 0 || i.Images != 4 || i.ImageBytes != 4<<20 || i.APIVersion != "v27.0" || i.Account != "Example Page" || len(i.Scopes) != 3 {
		t.Fatalf("info %+v %v", i, err)
	}
	if u := parseUsage(`{"1":[{"call_count":5,"total_time":7}],"2":[{"call_count":40,"total_cputime":300}]}`); u == nil || u.CallCount != 40 || u.TotalCPUTime != 100 {
		t.Fatalf("parse %+v", u)
	}
	if parseUsage(`not json`) != nil || parseUsage("") != nil {
		t.Fatal("parse of nothing")
	}
}

// 9 and 19. Page feed reference: fields mapped, text cleaned, by_page, an
// unpublished post left out, the cursor from paging.cursors.after.
func TestFacebookFeed(t *testing.T) {
	m := newMeta(t)
	f, err := ReadFeed(t.Context(), fbChannel(), fbResolve, 20, "QVFIUa")
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.ParseQuery(m.calls()[0].Query)
	if q.Get("after") != "QVFIUa" || q.Get("limit") != "20" || q.Get("fields") != "id,message,created_time,permalink_url,from,is_published" {
		t.Fatalf("query %v", q)
	}
	if len(f.Posts) != 2 || f.NextCursor != "QVFIUb" {
		t.Fatalf("feed %+v", f)
	}
	own, visitor := f.Posts[0], f.Posts[1]
	if !*own.ByPage || own.Text != "Our news" || own.URL != "https://www.facebook.com/"+fbPage+"_1" {
		t.Fatalf("own %+v", own)
	}
	if *visitor.ByPage || visitor.Text != "Visitor says hi" || visitor.URL != "" || visitor.AuthorName != "A Visitor" || visitor.Author != fbPerson {
		t.Fatalf("visitor %+v", visitor)
	}
	before := len(m.calls())
	if _, err := ReadFeed(t.Context(), fbChannel(), fbResolve, 20, "a/b"); err == nil || len(m.calls()) != before {
		t.Fatalf("cursor with /: %v", err)
	}
	if err := CheckFeedArgs(store.Facebook, 41, ""); err == nil {
		t.Fatal("limit 41")
	}
}

// 10. Conversations: platform=messenger; at most 20 messages; --limit 40
// is lowered with a warning.
func TestFacebookMessages(t *testing.T) {
	m := newMeta(t)
	cs, err := ReadConversations(t.Context(), fbChannel(), fbResolve, 10, "")
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.ParseQuery(m.calls()[0].Query)
	if q.Get("platform") != "messenger" || q.Get("limit") != "10" {
		t.Fatalf("query %v", q)
	}
	if len(cs.Conversations) != 1 || cs.Conversations[0].ID != fbConv || cs.Conversations[0].Unread != 2 ||
		strings.Join(cs.Conversations[0].With, ",") != "A Person" || cs.NextCursor != "" {
		t.Fatalf("conversations %+v", cs)
	}
	ms, err := ReadMessages(t.Context(), fbChannel(), fbResolve, fbConv, 40, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ms.Messages) != 20 || !strings.Contains(ms.Warning, "20") || ms.Messages[0].Text != "text 0" || ms.Messages[0].FromName != "A Person" {
		t.Fatalf("messages %d %q %+v", len(ms.Messages), ms.Warning, ms.Messages[0])
	}
	ms, err = ReadMessages(t.Context(), fbChannel(), fbResolve, fbConv, 5, "")
	if err != nil || len(ms.Messages) != 5 || ms.Warning != "" {
		t.Fatalf("5: %+v %v", ms, err)
	}
	if err := CheckMessagesArgs(store.Facebook, fbConv, 20, "QVFI"); err == nil {
		t.Fatal("cursor with a conversation")
	}
}

// 11. Send messages: 23 hours after the person's last message the reply
// goes as RESPONSE to the PSID; at 24 hours REPLY_WINDOW_CLOSED, no POST.
func TestFacebookReplyWindow(t *testing.T) {
	m := newMeta(t)
	now := m.lastMsg.Add(23 * time.Hour)
	facebookNow = func() time.Time { return now }
	r, err := SendReply(t.Context(), fbChannel(), fbResolve, fbConv, "Thanks")
	if err != nil || r.ID != "m_AG5Hz" || r.To[0] != fbPerson {
		t.Fatalf("reply %+v %v", r, err)
	}
	post := m.calls()[len(m.calls())-1]
	var body struct {
		Recipient     struct{ ID string }   `json:"recipient"`
		MessagingType string                `json:"messaging_type"`
		Message       struct{ Text string } `json:"message"`
	}
	if err := json.Unmarshal(post.Body, &body); err != nil || post.Path != "/v27.0/"+fbPage+"/messages" || body.Recipient.ID != fbPerson ||
		body.MessagingType != "RESPONSE" || body.Message.Text != "Thanks" || post.Type != "application/json" {
		t.Fatalf("post %+v %+v", post, body)
	}
	now = m.lastMsg.Add(24 * time.Hour)
	_, err = SendReply(t.Context(), fbChannel(), fbResolve, fbConv, "Late")
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "REPLY_WINDOW_CLOSED" || e.Exit != out.ExitPolicy {
		t.Fatalf("24h: %v", err)
	}
	if m.count(http.MethodPost, "/"+fbPage+"/messages") != 1 {
		t.Fatal("a reply outside the window was sent")
	}
}

// 13. Graph API, Handle errors and Rate limiting: each row of the mapping.
func TestFacebookErrorMapping(t *testing.T) {
	body := func(code, sub int, typ string) string {
		return fmt.Sprintf(`{"error":{"message":"m","type":%q,"code":%d,"error_subcode":%d,"fbtrace_id":"Ftr"}}`, typ, code, sub)
	}
	for _, c := range []struct {
		name      string
		body      string
		messaging bool
		code      string
		hint      string
	}{
		{"190", body(190, 0, "OAuthException"), false, "REMOTE_REFUSED", "--exchange --page PAGE_ID"},
		{"463", body(2, 463, "Other"), false, "REMOTE_REFUSED", "the Page token is invalid"},
		{"467", body(2, 467, "Other"), false, "REMOTE_REFUSED", "the Page token is invalid"},
		{"80001", body(80001, 0, "OAuthException"), false, "QUOTA_REACHED", "throttles this Page"},
		{"32", body(32, 0, "Other"), false, "QUOTA_REACHED", "throttles this Page"},
		{"4", body(4, 0, "OAuthException"), false, "QUOTA_REACHED", "throttles this Page"},
		{"17", body(17, 0, "Other"), false, "QUOTA_REACHED", "throttles this Page"},
		{"613", body(613, 0, "Other"), false, "QUOTA_REACHED", "throttles this Page"},
		{"10", body(10, 0, "Other"), false, "REMOTE_REFUSED", "pages_manage_posts"},
		{"200 messages", body(200, 0, "Other"), true, "REMOTE_REFUSED", "Advanced Access"},
		{"299", body(299, 0, "Other"), false, "REMOTE_REFUSED", "pages_manage_posts"},
		{"324", body(324, 0, "Other"), false, "MEDIA_NOT_ALLOWED", "refused the image"},
		{"100", body(100, 0, "Other"), false, "REMOTE_REFUSED", "Meta's message"},
		{"window", body(10, 2018278, "OAuthException"), true, "REPLY_WINDOW_CLOSED", "24 hours"},
		{"other", `<html>no</html>`, false, "REMOTE_REFUSED", "Meta's message"},
	} {
		err := facebookError(c.messaging, false)(400, nil, []byte(c.body), fbToken)
		if codeOf(err) != c.code || !strings.Contains(errHint(err), c.hint) || !strings.Contains(err.Error(), "HTTP 400") {
			t.Errorf("%s: %v (hint %q)", c.name, err, errHint(err))
		}
		if c.messaging == false && c.code == "REMOTE_REFUSED" && strings.Contains(errHint(err), "Advanced Access") {
			t.Errorf("%s: names Advanced Access outside messages", c.name)
		}
	}
	// through the whole call, and no answer at all
	m := newMeta(t)
	m.fail["/v27.0/"+fbPage+"/feed"] = body(613, 0, "Other")
	if _, err := Publish(t.Context(), fbChannel(), Content{Body: "hi"}, fbResolve); codeOf(err) != "QUOTA_REACHED" {
		t.Fatalf("through the call: %v", err)
	}
	facebookBase = "https://127.0.0.1:1"
	if _, err := Publish(t.Context(), fbChannel(), Content{Body: "hi"}, fbResolve); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("no answer: %v", err)
	}
}

// 14. IDs that do not match are refused before they reach a path.
func TestFacebookIDsAreChecked(t *testing.T) {
	m := newMeta(t)
	m.answer["/v27.0/"+fbPage+"/photos"] = `{"id":"70a1"}`
	_, err := Publish(t.Context(), fbChannel(), Content{Body: "x", Media: []string{fbImage(t, "a.png", pngOf(t, 2, 2))}}, fbResolve)
	if err == nil || !strings.Contains(err.Error(), "photo ID") || m.count(http.MethodPost, "/"+fbPage+"/feed") != 0 {
		t.Fatalf("photo ID: %v", err)
	}
	m.answer["/v27.0/"+fbPage+"/feed"] = `{"id":"123/../456"}`
	if _, err := Publish(t.Context(), fbChannel(), Content{Body: "x"}, fbResolve); err == nil || !strings.Contains(err.Error(), "post ID") {
		t.Fatalf("post ID: %v", err)
	}
	before := len(m.calls())
	for _, id := range []string{"t_a/b", "t_a.b", "t_a?b", "t_a%2F", "123"} {
		if _, err := ReadMessages(t.Context(), fbChannel(), fbResolve, id, 5, ""); err == nil {
			t.Errorf("conversation %q read", id)
		}
		if _, err := SendReply(t.Context(), fbChannel(), fbResolve, id, "x"); err == nil {
			t.Errorf("conversation %q answered", id)
		}
	}
	if len(m.calls()) != before {
		t.Fatalf("a bad ID reached Meta: %v", m.steps()[before:])
	}
	d := fbChannel()
	d.Page.ID = "12/34"
	if _, err := Publish(t.Context(), d, Content{Body: "x"}, fbResolve); err == nil || len(m.calls()) != before {
		t.Fatalf("bad page ID: %v", err)
	}
}

// 16 and 18. A permalink on another host, on http, or a failed permalink
// call keeps the send ok, with a warning and the link built from the ID.
func TestFacebookPermalink(t *testing.T) {
	want := "https://www.facebook.com/" + fbPage + "_555"
	for name, set := range map[string]func(m *meta){
		"other host": func(m *meta) { m.answer["/v27.0/"+fbPage+"_555"] = `{"permalink_url":"https://evil.example/x"}` },
		"http":       func(m *meta) { m.answer["/v27.0/"+fbPage+"_555"] = `{"permalink_url":"http://www.facebook.com/x"}` },
		"lookalike": func(m *meta) {
			m.answer["/v27.0/"+fbPage+"_555"] = `{"permalink_url":"https://www.facebook.com.evil.example/x"}`
		},
		"failed": func(m *meta) { m.fail["/v27.0/"+fbPage+"_555"] = `{"error":{"message":"x","code":1}}` },
	} {
		m := newMeta(t)
		set(m)
		r, err := Publish(t.Context(), fbChannel(), Content{Body: "hi"}, fbResolve)
		if err != nil || r.URL != want || !strings.Contains(r.Warning, "no link Kongkow trusts") {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
	if facebookURL("https://facebook.com/x") == "" || facebookURL("https://m.facebook.com/x") != "" {
		t.Fatal("facebookURL hosts")
	}
}

// 17. Debug access token: is_valid false fails test with the hint.
func TestFacebookTestInvalidToken(t *testing.T) {
	m := newMeta(t)
	r, err := Test(t.Context(), fbChannel(), fbResolve)
	if err != nil || r.To != "Example Page" || len(r.Scopes) != 3 || r.DataAccessExpiresAt.IsZero() || !r.TokenExpiresAt.IsZero() {
		t.Fatalf("test %+v %v", r, err)
	}
	q, _ := url.ParseQuery(m.calls()[0].Query)
	if q.Get("input_token") != fbToken || m.calls()[0].Auth != "Bearer "+fbToken {
		t.Fatalf("debug request %+v", m.calls()[0])
	}
	m.debug = `{"data":{"is_valid":false,"scopes":[]}}`
	_, err = Test(t.Context(), fbChannel(), fbResolve)
	if codeOf(err) != "REMOTE_REFUSED" || !strings.Contains(errHint(err), "--exchange --page PAGE_ID") {
		t.Fatalf("invalid: %v", err)
	}
	if strings.Contains(fmt.Sprint(err), fbToken) {
		t.Fatal("token in the error")
	}
}

// A dry run sends nothing and says what Facebook would get.
func TestFacebookPlan(t *testing.T) {
	m := newMeta(t)
	d := fbChannel()
	img := fbImage(t, "a.png", pngOf(t, 2, 2))
	for _, c := range []struct {
		content Content
		want    string
	}{
		{Content{Body: "x", Media: []string{img, img}}, "2 images, uploaded unpublished then attached to one post; Facebook makes no link preview"},
		{Content{Body: "see https://example.com/notes"}, "https://example.com/notes goes as its link"},
		{Content{Body: "see https://example.com/notes", NoCard: true}, "--no-card"},
		{Content{Body: "plain"}, "a text post"},
	} {
		got, err := FacebookPlan(d, c.content)
		if err != nil || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q %v", c.content, got, err)
		}
	}
	if _, err := FacebookPlan(d, Content{Name: "n"}); codeOf(err) != "USAGE" {
		t.Errorf("empty post: %v", err)
	}
	if len(m.calls()) != 0 {
		t.Fatalf("a dry run called Meta: %v", m.steps())
	}
}

// The credential goes to graph.facebook.com only, and a channel without a
// Page is refused before any call.
func TestFacebookHostAndPage(t *testing.T) {
	old := facebookBase
	facebookBase = "https://graph.facebook.com"
	host, err := CredentialHost(fbChannel())
	facebookBase = old
	if err != nil || host != "graph.facebook.com" {
		t.Fatalf("host %q %v", host, err)
	}
	m := newMeta(t)
	d := fbChannel()
	d.Page = nil
	if _, err := Publish(t.Context(), d, Content{Body: "x"}, fbResolve); err == nil || len(m.calls()) != 0 {
		t.Fatalf("no page: %v", err)
	}
	p, err := FacebookPage(t.Context(), fbChannel(), fbResolve)
	if err != nil || p.ID != fbPage || p.Name != "Example Page" {
		t.Fatalf("page %+v %v", p, err)
	}
}

// Send messages: a reply whose answer never comes is TIMEOUT with its own
// hint, and is sent once.
func TestFacebookReplyIsNeverResent(t *testing.T) {
	m := newMeta(t)
	m.hang["/v27.0/"+fbPage+"/messages"] = true
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := SendReply(ctx, fbChannel(), fbResolve, fbConv, "Thanks")
	if codeOf(err) != "TIMEOUT" || !strings.Contains(errHint(err), "channel facebook messages") || !strings.Contains(errHint(err), "may be sent") {
		t.Fatalf("timeout: %v (hint %q)", err, errHint(err))
	}
	if n := m.count(http.MethodPost, "/"+fbPage+"/messages"); n != 1 {
		t.Fatalf("%d replies", n)
	}
}

// Get long-lived tokens: /me/accounts is read in small pages, the cursor
// followed until the Page is found.
func TestFacebookExchangePagesTheAccounts(t *testing.T) {
	m := newMeta(t)
	m.accounts = func(q url.Values) string {
		if q.Get("limit") != "25" {
			t.Errorf("limit %q", q.Get("limit"))
		}
		var data []string
		for i := range 25 {
			data = append(data, fmt.Sprintf(`{"id":"%d","name":"%s","access_token":"OTHER%d"}`, 1000+i, strings.Repeat("n", 2000), i))
		}
		if q.Get("after") == "" {
			return `{"data":[` + strings.Join(data, ",") + `],"paging":{"cursors":{"after":"QVFIpage2"},"next":"https://graph.facebook.com/x"}}`
		}
		if q.Get("after") != "QVFIpage2" {
			t.Errorf("after %q", q.Get("after"))
		}
		return `{"data":[{"id":"` + fbPage + `","name":"Example Page","access_token":"` + fbToken + `"}],"paging":{"cursors":{"after":"QVFIend"}}}`
	}
	tok, err := FacebookExchange(t.Context(), "SHORTUSERTOKEN12345", "1234", "APPSECRET0987654321", fbPage)
	if err != nil || tok != fbToken || m.count(http.MethodGet, "/me/accounts") != 2 {
		t.Fatalf("exchange %q %v, %v", tok, err, m.steps())
	}
	// the last page without the Page ends the search: USAGE
	if _, err := FacebookExchange(t.Context(), "SHORTUSERTOKEN12345", "1234", "APPSECRET0987654321", "77"); codeOf(err) != "USAGE" {
		t.Fatalf("not found: %v", err)
	}
}

// An upload refusal keeps its own code and hint through the upload's
// wrap, and a timeout stays a timeout.
func TestFacebookUploadKeepsItsCode(t *testing.T) {
	img := []string{fbImage(t, "a.png", pngOf(t, 2, 2))}
	for _, c := range []struct{ body, code, hint string }{
		{`{"error":{"message":"bad file","code":324}}`, "MEDIA_NOT_ALLOWED", "refused the image"},
		{`{"error":{"message":"slow down","code":4}}`, "QUOTA_REACHED", "throttles this Page"},
	} {
		m := newMeta(t)
		m.fail["/v27.0/"+fbPage+"/photos"] = c.body
		_, err := Publish(t.Context(), fbChannel(), Content{Body: "x", Media: img}, fbResolve)
		if codeOf(err) != c.code || !strings.Contains(errHint(err), c.hint) || !strings.Contains(err.Error(), "upload ") {
			t.Errorf("%s: %v (hint %q)", c.code, err, errHint(err))
		}
	}
	m := newMeta(t)
	m.hang["/v27.0/"+fbPage+"/photos"] = true
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := Publish(ctx, fbChannel(), Content{Body: "x", Media: img}, fbResolve)
	if !errors.Is(err, ErrTimeout) || m.count(http.MethodPost, "/"+fbPage+"/feed") != 0 {
		t.Fatalf("upload timeout: %v", err)
	}
}

// facebookBase is set only in its declaration; tests change it from
// _test.go.
func TestFacebookBaseIsFixed(t *testing.T) {
	if facebookBase != "https://graph.facebook.com" {
		t.Fatalf("facebookBase %q", facebookBase)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		n += bytes.Count(b, []byte("facebookBase = "))
	}
	if n != 1 {
		t.Fatalf("facebookBase is set %d times outside _test.go; only its declaration may", n)
	}
}
