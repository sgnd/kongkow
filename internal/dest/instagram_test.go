package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdimage "image"
	"image/jpeg"
	"io"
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

// The stand-in answers with the shapes Meta documents for the Instagram
// API with Instagram Login. Each handler names the page it is built from.

const (
	igToken  = "IGLONGLIVEDTOKEN0123456789"
	igUser   = "17841400000000000"
	igPerson = "5310000000000001"
	igConv   = "aWdfZAG06MTpJR01lc3NhZA2VUaHJlYWQ6"
)

type igReq struct {
	Method, Path, Query, Auth string
	Form                      url.Values
	Body                      []byte
}

// igMeta is a stand-in graph.instagram.com.
type igMeta struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	reqs     []igReq
	next     int      // container IDs handed out
	statuses []string // answers of the status poll, in turn; FINISHED after
	publish  []string // answers of media_publish, in turn: ok, notready, hang, close, 500
	quota    [2]int
	me       string
	link     string            // the permalink answered
	feed     string            // the body of GET /{ig-id}/media
	refresh  string            // the body of the refresh; "" is a 400 with code 190
	noHeader bool              // the refresh refuses the header as no token passed
	fail     map[string]string // path -> error body, answered with 400
	lastMsg  time.Time         // when the other person's newest message was sent
	messages int               // messages in the conversation
}

func newIG(t *testing.T) *igMeta {
	t.Helper()
	m := &igMeta{t: t, quota: [2]int{3, 100}, fail: map[string]string{}, messages: 25,
		me:   `{"id":"9000000000000001","user_id":"` + igUser + `","username":"example_shop","account_type":"Business"}`,
		link: "https://www.instagram.com/p/C0ffee/",
	}
	m.srv = httptest.NewTLSServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	trustTestServer(t, m.srv)
	old := instagramBase
	instagramBase = m.srv.URL
	t.Cleanup(func() { instagramBase = old })
	now := fakeClock(t)
	m.lastMsg = now.Add(-time.Hour)
	return m
}

func (m *igMeta) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	form := url.Values{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		form, _ = url.ParseQuery(string(body))
	}
	m.mu.Lock()
	m.reqs = append(m.reqs, igReq{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), form, body})
	m.mu.Unlock()
	// Content publishing and Messaging API: the token goes in the
	// Authorization header; Kongkow puts it in a query only for the
	// refresh, and only when the header is refused.
	if r.URL.Path != "/refresh_access_token" && r.URL.Query().Has("access_token") {
		m.t.Errorf("%s %s: access_token in the query", r.Method, r.URL.Path)
	}
	if b, ok := m.fail[r.URL.Path]; ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(b))
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/v27.0")
	q := r.URL.Query()
	switch {
	// Refresh access token: access_token, token_type, expires_in
	case p == "/refresh_access_token":
		switch {
		case m.refresh == "":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Error validating access token","type":"OAuthException","code":190}}`))
		case m.noHeader && !q.Has("access_token"):
			// Graph API, Handle errors: code 104, no token passed
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"An access token is required to request this resource.","type":"OAuthException","code":104}}`))
		default:
			_, _ = w.Write([]byte(m.refresh))
		}
	// Get started: GET /me?fields=user_id,username,account_type
	case p == "/me":
		_, _ = w.Write([]byte(m.me))
	// Content publishing, "Publishing limit": content_publishing_limit
	case p == "/"+igUser+"/content_publishing_limit":
		fmt.Fprintf(w, `{"data":[{"quota_usage":%d,"config":{"quota_total":%d,"quota_duration":86400}}]}`, m.quota[0], m.quota[1])
	// Content publishing: POST /{ig-id}/media makes a container
	case p == "/"+igUser+"/media" && r.Method == http.MethodPost:
		m.mu.Lock()
		m.next++
		id := strconv.Itoa(17900000000000000 + m.next)
		m.mu.Unlock()
		fmt.Fprintf(w, `{"id":"%s"}`, id)
	// IG User media: GET /{ig-id}/media lists the account's media
	case p == "/"+igUser+"/media":
		_, _ = w.Write([]byte(m.feed))
	// Content publishing: POST /{ig-id}/media_publish with creation_id
	case p == "/"+igUser+"/media_publish":
		m.mu.Lock()
		next := "ok"
		if len(m.publish) > 0 {
			next, m.publish = m.publish[0], m.publish[1:]
		}
		m.mu.Unlock()
		switch next {
		case "hang":
			<-r.Context().Done()
		case "close":
			hj, _ := w.(http.Hijacker)
			c, _, _ := hj.Hijack()
			_ = c.Close()
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"An unknown error occurred","type":"OAuthException","code":1}}`))
		case "notready":
			// Error codes: 9007 / 2207027, the media is not ready
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Media ID is not available","type":"OAuthException","code":9007,"error_subcode":2207027,"fbtrace_id":"Atr"}}`))
		case "500notready":
			// a 5xx with the not-ready subcode is still an unclear answer
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"Media ID is not available","type":"OAuthException","code":9007,"error_subcode":2207027}}`))
		default:
			_, _ = w.Write([]byte(`{"id":"18000000000000001"}`))
		}
	// Content publishing: GET /{container-id}?fields=status_code
	case q.Get("fields") == "status_code":
		m.mu.Lock()
		st := "FINISHED"
		if len(m.statuses) > 0 {
			st, m.statuses = m.statuses[0], m.statuses[1:]
		}
		m.mu.Unlock()
		fmt.Fprintf(w, `{"status_code":%q,"id":"%s"}`, st, strings.TrimPrefix(p, "/"))
	// IG Media: GET /{media-id}?fields=permalink
	case q.Get("fields") == "permalink":
		b, _ := json.Marshal(map[string]string{"permalink": m.link, "id": strings.TrimPrefix(p, "/")})
		_, _ = w.Write(b)
	// Conversations API: GET /{ig-id}/conversations?platform=instagram
	case p == "/"+igUser+"/conversations":
		_, _ = w.Write([]byte(`{"data":[{"id":"` + igConv + `","updated_time":"2026-12-27T08:00:00+0000"},` +
			`{"id":"bad/../x","updated_time":"2026-12-27T08:00:00+0000"}],"paging":{"cursors":{"after":"QVFIUc"},"next":"https://graph.instagram.com/v27.0/x"}}`))
	// Conversations API: GET /{conversation-id}?fields=messages, newest first
	case p == "/"+igConv:
		var ms []string
		for i := range m.messages {
			at := m.lastMsg.Add(-time.Duration(i) * time.Minute).Format(facebookTimeForm)
			ms = append(ms, `{"id":"m_`+strconv.Itoa(i)+`","created_time":"`+at+`"}`)
		}
		_, _ = w.Write([]byte(`{"messages":{"data":[` + strings.Join(ms, ",") + `]},"id":"` + igConv + `"}`))
	// Conversations API: GET /{message-id}?fields=id,created_time,from,to,message
	case strings.HasPrefix(p, "/m_"):
		i, _ := strconv.Atoi(strings.TrimPrefix(p, "/m_"))
		from := `{"username":"a_person","id":"` + igPerson + `"}`
		to := `{"data":[{"username":"example_shop","id":"` + igUser + `"}]}`
		if i%2 == 1 {
			from, to = `{"username":"example_shop","id":"`+igUser+`"}`, `{"data":[{"username":"a_person","id":"`+igPerson+`"}]}`
		}
		at := m.lastMsg.Add(-time.Duration(i) * time.Minute).Format(facebookTimeForm)
		_, _ = w.Write([]byte(`{"id":"m_` + strconv.Itoa(i) + `","created_time":"` + at + `","from":` + from + `,"to":` + to + `,"message":"text ` + strconv.Itoa(i) + `\u0007"}`))
	// Messaging API: POST /{ig-id}/messages answers recipient_id, message_id
	case p == "/"+igUser+"/messages":
		_, _ = w.Write([]byte(`{"recipient_id":"` + igPerson + `","message_id":"aWdfZAG1faXRlbToxOklHTWVzc2FnZA"}`))
	default:
		m.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (m *igMeta) calls() []igReq {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]igReq(nil), m.reqs...)
}

func (m *igMeta) steps() []string {
	var s []string
	for _, r := range m.calls() {
		s = append(s, r.Method+" "+strings.TrimPrefix(r.Path, "/v27.0"))
	}
	return s
}

func (m *igMeta) count(step string) int {
	n := 0
	for _, s := range m.steps() {
		if s == step {
			n++
		}
	}
	return n
}

func (m *igMeta) containers() []url.Values {
	var fs []url.Values
	for _, r := range m.calls() {
		if r.Method == http.MethodPost && r.Path == "/v27.0/"+igUser+"/media" {
			fs = append(fs, r.Form)
		}
	}
	return fs
}

func igChannel(base string) *store.Channel {
	return &store.Channel{Name: "shop", Provider: store.Instagram, Credential: "credential:ig", MediaBase: base,
		Account: &store.Account{ID: igUser, Username: "example_shop"}}
}

func igResolve(updated, expires time.Time) ResolveToken {
	return func(_, provider, host string) (Login, error) {
		if provider != store.Instagram || host == "" {
			return Login{}, errors.New("wrong provider")
		}
		return Login{Value: igToken, UpdatedAt: updated, ExpiresAt: expires}, nil
	}
}

func igFresh() ResolveToken {
	now := threadsNow()
	return igResolve(now.Add(-time.Hour), now.Add(50*24*time.Hour))
}

// jpegOf is a JPEG w by h pixels, padded with zeros to size bytes when
// size is larger.
func jpegOf(t *testing.T, w, h, size int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, stdimage.NewGray(stdimage.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	if b.Len() < size {
		b.Write(make([]byte, size-b.Len()))
	}
	return b.Bytes()
}

// jpegSite is the person's image host: each file at /k/NAME as image/jpeg.
func jpegSite(t *testing.T, files map[string][]byte) *site {
	t.Helper()
	routes := map[string]http.HandlerFunc{}
	for name, data := range files {
		routes["/k/"+name] = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(data)
		}
	}
	s := newSite(t, routes)
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	return s
}

// igPost writes n square JPEGs and serves them; the channel's media base
// points at them.
func igPost(t *testing.T, n int) (*store.Channel, []string, []string) {
	t.Helper()
	files := map[string][]byte{}
	var paths, alts []string
	for i := 1; i <= n; i++ {
		data := jpegOf(t, 100+i, 100, 0)
		p := writeFile(t, fmt.Sprintf("shot %d.jpg", i), data)
		files[filepath.Base(p)] = data
		paths, alts = append(paths, p), append(alts, fmt.Sprintf("picture %d", i))
	}
	s := jpegSite(t, files)
	return igChannel(s.base + "/k/"), paths, alts
}

// 1. Content publishing: one image is /me, quota, container, status,
// publish, permalink; the container has image_url under the media base,
// the caption with the signature and alt_text.
func TestInstagramOneImage(t *testing.T) {
	m := newIG(t)
	d, paths, alts := igPost(t, 1)
	d.Signature = "#kongkow"
	res, err := Publish(t.Context(), d, Content{Body: "Launch day\n\n#kongkow", Media: paths, Alt: alts}, igFresh())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /me", "GET /" + igUser + "/content_publishing_limit", "POST /" + igUser + "/media",
		"GET /17900000000000001", "POST /" + igUser + "/media_publish", "GET /18000000000000001"}
	if got := m.steps(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("calls\n got %v\nwant %v", got, want)
	}
	c := m.containers()[0]
	if c.Get("image_url") != d.MediaBase+"shot%201.jpg" || c.Get("caption") != "Launch day\n\n#kongkow" || c.Get("alt_text") != "picture 1" ||
		c.Has("is_carousel_item") || c.Has("media_type") {
		t.Fatalf("container %v", c)
	}
	if res.URL != m.link || res.RemoteID != "18000000000000001" || res.Warning != "" || res.To != "@example_shop" {
		t.Fatalf("result %+v", res)
	}
	for _, r := range m.calls() {
		if r.Auth != "Bearer "+igToken {
			t.Fatalf("%s %s: Authorization %q", r.Method, r.Path, r.Auth)
		}
	}
	for _, r := range m.calls() {
		if r.Path == "/v27.0/"+igUser+"/media_publish" && r.Form.Get("creation_id") != "17900000000000001" {
			t.Fatalf("publish form %v", r.Form)
		}
	}
}

// 2. Content publishing, "Carousel posts": item containers carry
// is_carousel_item and no caption; the carousel carries
// media_type=CAROUSEL, children in post order and the caption.
func TestInstagramCarousel(t *testing.T) {
	m := newIG(t)
	d, paths, alts := igPost(t, 4)
	if _, err := Publish(t.Context(), d, Content{Body: "four", Media: paths, Alt: alts}, igFresh()); err != nil {
		t.Fatal(err)
	}
	cs := m.containers()
	if len(cs) != 5 {
		t.Fatalf("%d containers", len(cs))
	}
	for i, c := range cs[:4] {
		if c.Get("is_carousel_item") != "true" || c.Get("alt_text") != alts[i] || c.Has("caption") ||
			c.Get("image_url") != d.MediaBase+url.PathEscape(filepath.Base(paths[i])) {
			t.Fatalf("item %d %v", i, c)
		}
	}
	car := cs[4]
	if car.Get("media_type") != "CAROUSEL" || car.Get("caption") != "four" || car.Has("image_url") ||
		car.Get("children") != "17900000000000001,17900000000000002,17900000000000003,17900000000000004" {
		t.Fatalf("carousel %v", car)
	}
}

// 3. A post with no image is refused before any request.
func TestInstagramNeedsAnImage(t *testing.T) {
	m := newIG(t)
	_, err := Publish(t.Context(), igChannel("https://example.com/k/"), Content{Body: "words only"}, igFresh())
	if codeOf(err) != "MEDIA_NOT_ALLOWED" || !strings.Contains(err.Error(), "needs at least one image") || len(m.calls()) != 0 {
		t.Fatalf("%v, %d requests", err, len(m.calls()))
	}
	if err := CheckMedia(igChannel(""), Content{Body: "x"}); err == nil {
		t.Fatal("CheckMedia passed a post with no image")
	}
}

// 4. The token is in no URL outside the refresh (the stand-in fails a
// query with access_token), no error and no dry-run text.
func TestInstagramTokenStaysHidden(t *testing.T) {
	m := newIG(t)
	d, paths, _ := igPost(t, 2)
	plan, err := InstagramPlan(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh())
	if err != nil || strings.Contains(plan, igToken) {
		t.Fatalf("plan %q %v", plan, err)
	}
	if _, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); err != nil {
		t.Fatal(err)
	}
	for _, r := range m.calls() {
		if strings.Contains(r.Path+"?"+r.Query, igToken) || bytes.Contains(r.Body, []byte(igToken)) {
			t.Fatalf("token in %s %s", r.Method, r.Path)
		}
	}
	m.fail["/v27.0/me"] = `{"error":{"message":"bad token ` + igToken + `","type":"OAuthException","code":190,"fbtrace_id":"AbC"}}`
	_, err = Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh())
	if err == nil || strings.Contains(err.Error(), igToken) || !strings.Contains(err.Error(), "fbtrace_id AbC") {
		t.Fatalf("error %v", err)
	}
}

// 5. A redirect from the Instagram host is not followed.
func TestInstagramRedirectIsNotFollowed(t *testing.T) {
	m := newIG(t)
	var other int
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { other++ }))
	t.Cleanup(elsewhere.Close)
	m.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/me", http.StatusFound)
	})
	d, paths, _ := igPost(t, 1)
	if _, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); err == nil || other != 0 {
		t.Fatalf("err %v, %d requests reached the other host", err, other)
	}
}

// 6. IG User media: a caption of at most 2200 characters, 30 hashtags and
// 20 @ tags. Kongkow counts UTF-16 units.
func TestInstagramCaption(t *testing.T) {
	d := igChannel("")
	emoji := "😀" // 2 UTF-16 units
	for total, ok := range map[int]bool{2200: true, 2201: false} {
		text := emoji + strings.Repeat("a", total-2)
		if err := CheckLength(d, Content{Body: text}); (err == nil) != ok {
			t.Errorf("%d units: %v", total, err)
		}
	}
	tags := func(mark string, n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "%sw%d ", mark, i)
		}
		return b.String()
	}
	for _, c := range []struct {
		text string
		want string
	}{
		{tags("#", 30), ""},
		{tags("#", 31), "hashtags"},
		{tags("@", 20), ""},
		{tags("@", 21), "mentions"},
		{tags("#", 30) + "me@example.com a#b c#d " + strings.Repeat("x@y ", 30), ""},
		{"#_ok #1 #é @a.b " + tags("#", 26), ""},
	} {
		err := CheckLength(d, Content{Body: c.text})
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%.40q: %v, want %q", c.text, err, c.want)
		}
	}
	if n, h, m := instagramCaption("#a b#c #d @e f@g\n#h\t@i"); n != 22 || h != 3 || m != 2 {
		t.Fatalf("caption %d %d %d", n, h, m)
	}
}

// 7. Content publishing and IG User media: JPEG only, 8 MiB, ratio 4:5 to
// 1.91:1, alt text 1000 characters, Kongkow's own 4 images.
func TestInstagramImageRules(t *testing.T) {
	d := igChannel("https://example.com/k/")
	file := func(name string, data []byte) string { return writeFile(t, name, data) }
	ok := []string{
		file("max.jpg", jpegOf(t, 100, 100, instagramImageSize)),
		file("tall.jpg", jpegOf(t, 80, 100, 0)),
		file("wide.jpg", jpegOf(t, 191, 100, 0)),
	}
	for _, p := range ok {
		if err := CheckMedia(d, Content{Media: []string{p}}); err != nil {
			t.Errorf("%s: %v", filepath.Base(p), err)
		}
	}
	bad := map[string]string{
		file("over.jpg", jpegOf(t, 100, 100, instagramImageSize+1)):      "at most",
		file("a.png", append(append([]byte(nil), pngHeader...), 1)):      "JPEG",
		file("a.gif", []byte("GIF89a\x01\x00\x01\x00")):                  "JPEG",
		file("a.webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")):           "JPEG",
		file("narrow.jpg", jpegOf(t, 79, 100, 0)):                        "aspect ratio",
		file("flat.jpg", jpegOf(t, 192, 100, 0)):                         "aspect ratio",
		file("broken.jpg", []byte("\xff\xd8\xff\xe0 not really a jpeg")): "size cannot be read",
	}
	m := newIG(t)
	for p, want := range bad {
		err := CheckMedia(d, Content{Media: []string{p}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", filepath.Base(p), err, want)
		}
		_, err = Publish(t.Context(), d, Content{Body: "x", Media: []string{p}}, igFresh())
		if codeOf(err) != "MEDIA_NOT_ALLOWED" {
			t.Errorf("publish %s: %v", filepath.Base(p), err)
		}
	}
	five := []string{ok[1], ok[1], ok[1], ok[1], ok[1]}
	if err := CheckMedia(d, Content{Media: five}); err == nil {
		t.Error("a fifth image passed")
	}
	if err := CheckMedia(d, Content{Media: ok[1:2], Alt: []string{strings.Repeat("é", 1000)}}); err != nil {
		t.Errorf("1000 alt: %v", err)
	}
	if err := CheckMedia(d, Content{Media: ok[1:2], Alt: []string{strings.Repeat("é", 1001)}}); err == nil {
		t.Error("1001 alt passed")
	}
	if len(m.calls()) != 0 {
		t.Fatalf("%d requests for refused images", len(m.calls()))
	}
}

// 8. The image check: a host that serves image/png for a JPEG name,
// other bytes, a 404 or a redirect to a private address is refused
// before any container.
func TestInstagramImageCheck(t *testing.T) {
	data := jpegOf(t, 100, 100, 0)
	img := writeFile(t, "a.jpg", data)
	changed := append([]byte(nil), data...)
	changed[len(changed)-3] ^= 1
	routes := map[string]http.HandlerFunc{
		"/ok/a.jpg": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(data)
		},
		"/png/a.jpg": pngAnswer(data),
		"/changed/a.jpg": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(changed)
		},
		"/inside/a.jpg": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://10.0.0.1/a.jpg", http.StatusFound)
		},
	}
	s := newSite(t, routes)
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	m := newIG(t)
	for dir, want := range map[string]string{"ok": "", "png": "not a JPEG image", "changed": "other bytes", "missing": "answered 404", "inside": "not public"} {
		m.mu.Lock()
		m.reqs = nil
		m.mu.Unlock()
		_, err := Publish(t.Context(), igChannel(s.base+"/"+dir+"/"), Content{Body: "pic", Media: []string{img}}, igFresh())
		switch {
		case want == "" && err != nil:
			t.Errorf("%s: %v", dir, err)
		case want != "" && (codeOf(err) != "MEDIA_NOT_ALLOWED" || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: want MEDIA_NOT_ALLOWED with %q, got %v", dir, want, err)
		case want != "" && len(m.containers()) != 0:
			t.Errorf("%s: a container was made", dir)
		}
	}
	if _, err := Publish(t.Context(), igChannel(""), Content{Body: "pic", Media: []string{img}}, igFresh()); codeOf(err) != "MEDIA_NOT_ALLOWED" {
		t.Fatalf("no media base: %v", err)
	}
}

// 10. Content publishing, "Publishing limit": 100 of 100 used gives
// QUOTA_REACHED and no container.
func TestInstagramQuota(t *testing.T) {
	m := newIG(t)
	d, paths, _ := igPost(t, 1)
	m.quota = [2]int{100, 100}
	_, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh())
	if codeOf(err) != "QUOTA_REACHED" || !strings.Contains(err.Error(), "instagram") || len(m.containers()) != 0 {
		t.Fatalf("%v, %d containers", err, len(m.containers()))
	}
	if _, err := InstagramPlan(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); codeOf(err) != "QUOTA_REACHED" {
		t.Fatalf("plan: %v", err)
	}
	q, err := ReadQuota(t.Context(), d, igFresh())
	if err != nil || q.Used != 100 || q.Total != 100 {
		t.Fatalf("quota %+v %v", q, err)
	}
}

// 11. Content publishing: the status poll, and the one resend after
// 9007/2207027 (not ready), within 5 minutes on a fake clock.
func TestInstagramStatusPollAndNotReady(t *testing.T) {
	m := newIG(t)
	d, paths, _ := igPost(t, 1)
	m.statuses = []string{"IN_PROGRESS", "IN_PROGRESS", "FINISHED"}
	if _, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); err != nil {
		t.Fatal(err)
	}
	if n := m.count("POST /" + igUser + "/media_publish"); n != 1 {
		t.Fatalf("%d publishes", n)
	}

	m.reqs, m.publish, m.statuses = nil, []string{"notready"}, []string{"FINISHED", "IN_PROGRESS", "FINISHED"}
	if _, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); err != nil {
		t.Fatal(err)
	}
	if n := m.count("POST /" + igUser + "/media_publish"); n != 2 {
		t.Fatalf("not ready: %d publishes, want 2", n)
	}

	// a second not ready is not resent again
	m.reqs, m.publish = nil, []string{"notready", "notready"}
	_, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh())
	if codeOf(err) != "REMOTE_REFUSED" || m.count("POST /"+igUser+"/media_publish") != 2 {
		t.Fatalf("twice not ready: %v, %d publishes", err, m.count("POST /"+igUser+"/media_publish"))
	}

	// the 5-minute cap
	now := fakeClock(t)
	start := *now
	m.reqs = nil
	m.statuses = make([]string, 1000)
	for i := range m.statuses {
		m.statuses[i] = "IN_PROGRESS"
	}
	_, err = Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh())
	if codeOf(err) != "TIMEOUT" || now.Sub(start) > instagramPollMost || m.count("POST /"+igUser+"/media_publish") != 0 {
		t.Fatalf("cap: %v after %s", err, now.Sub(start))
	}

	// ERROR and EXPIRED fail the send
	m.statuses = []string{"ERROR"}
	if _, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); codeOf(err) != "REMOTE_REFUSED" {
		t.Fatalf("error status: %v", err)
	}
	m.statuses = []string{"EXPIRED"}
	if _, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); !errors.Is(err, errExpired) {
		t.Fatalf("expired status: %v", err)
	}
}

// 12. media_publish is never resent after an unclear answer: a timeout, a
// connection closed after the request was written, or a 5xx.
func TestInstagramPublishIsNeverResent(t *testing.T) {
	m := newIG(t)
	d, paths, _ := igPost(t, 1)
	for _, how := range []string{"hang", "close", "500", "500notready"} {
		m.mu.Lock()
		m.reqs, m.publish = nil, []string{how, "ok"}
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		_, err := Publish(ctx, d, Content{Body: "hi", Media: paths}, igFresh())
		cancel()
		if codeOf(err) != "TIMEOUT" || !strings.Contains(errHint(err), "channel instagram feed NAME") {
			t.Errorf("%s: %v (%s)", how, err, errHint(err))
		}
		if n := m.count("POST /" + igUser + "/media_publish"); n != 1 {
			t.Errorf("%s: %d publishes", how, n)
		}
	}
}

// 13. Resume: a saved container is read first. FINISHED publishes it
// with no new container; PUBLISHED sends nothing and clears it; EXPIRED
// clears it and starts over.
func TestInstagramResume(t *testing.T) {
	m := newIG(t)
	d, paths, _ := igPost(t, 1)
	var told []string
	content := func(ref string) Content {
		return Content{Body: "hi", Media: paths, Resume: ref, Prepared: func(r string) { told = append(told, r) }}
	}
	if _, err := Publish(t.Context(), d, content("17900000000000077"), igFresh()); err != nil {
		t.Fatal(err)
	}
	if len(m.containers()) != 0 || m.count("POST /"+igUser+"/media_publish") != 1 {
		t.Fatalf("FINISHED: %v", m.steps())
	}

	m.reqs, told = nil, nil
	m.statuses = []string{"PUBLISHED"}
	_, err := Publish(t.Context(), d, content("17900000000000078"), igFresh())
	if codeOf(err) != "REMOTE_REFUSED" || !strings.Contains(err.Error(), "already on Instagram") || strings.Join(told, ",") != "" ||
		len(told) != 1 || m.count("POST /"+igUser+"/media_publish") != 0 || len(m.containers()) != 0 {
		t.Fatalf("PUBLISHED: %v, told %q, %v", err, told, m.steps())
	}

	for _, gone := range []string{"EXPIRED", "fail"} {
		m.reqs, told = nil, nil
		m.statuses = []string{gone}
		if gone == "fail" {
			m.statuses = nil
			m.fail["/v27.0/17900000000000079"] = `{"error":{"message":"The media container has expired","type":"OAuthException","code":24,"error_subcode":2207008}}`
		}
		if _, err := Publish(t.Context(), d, content("17900000000000079"), igFresh()); err != nil {
			t.Fatalf("%s: %v", gone, err)
		}
		if len(m.containers()) != 1 || len(told) != 2 || told[0] != "" || told[1] == "" {
			t.Fatalf("%s: %d containers, told %q", gone, len(m.containers()), told)
		}
	}
	// a saved ID that is not digits never reaches a path
	m.reqs = nil
	if _, err := Publish(t.Context(), d, content("1/../media"), igFresh()); err == nil || len(m.containers()) != 0 {
		t.Fatalf("bad saved ID: %v", err)
	}
}

// 14. Refresh access token: a token 24 hours old with fewer than 30 days
// left is refreshed, with the header; only a refusal that says no token
// was passed sends it once more in the query, whose URL no error names.
func TestInstagramRefresh(t *testing.T) {
	m := newIG(t)
	d, paths, _ := igPost(t, 1)
	m.refresh = `{"access_token":"IGREFRESHEDTOKEN555","token_type":"bearer","expires_in":5184000}`
	var saved []string
	old := SaveRefreshed
	SaveRefreshed = func(ref, provider, host, value string, _, exp time.Time) error {
		saved = append(saved, ref+" "+provider+" "+value+" "+exp.Sub(threadsNow()).String())
		return nil
	}
	t.Cleanup(func() { SaveRefreshed = old })
	now := threadsNow()
	left := 29 * 24 * time.Hour
	c := Content{Body: "hi", Media: paths}

	if _, err := Publish(t.Context(), d, c, igResolve(now.Add(-23*time.Hour), now.Add(left))); err != nil || len(saved) != 0 {
		t.Fatalf("23 hours old: %v %v", err, saved)
	}
	m.reqs = nil
	if _, err := Publish(t.Context(), d, c, igResolve(now.Add(-25*time.Hour), now.Add(left))); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0] != "credential:ig instagram IGREFRESHEDTOKEN555 1440h0m0s" {
		t.Fatalf("saved %v", saved)
	}
	calls := m.calls()
	if calls[0].Path != "/refresh_access_token" || calls[0].Auth != "Bearer "+igToken || strings.Contains(calls[0].Query, igToken) ||
		calls[0].Query != "grant_type=ig_refresh_token" {
		t.Fatalf("refresh %+v", calls[0])
	}
	for _, r := range calls[1:] {
		if r.Auth != "Bearer IGREFRESHEDTOKEN555" {
			t.Fatalf("%s used %q after the refresh", r.Path, r.Auth)
		}
	}

	// the header refused as no token passed: once more in the query
	m.reqs, saved, m.noHeader = nil, nil, true
	if _, err := Publish(t.Context(), d, c, igResolve(now.Add(-25*time.Hour), now.Add(left))); err != nil || len(saved) != 1 {
		t.Fatalf("fallback: %v %v", err, saved)
	}
	calls = m.calls()
	if q, _ := url.ParseQuery(calls[1].Query); calls[1].Path != "/refresh_access_token" || q.Get("access_token") != igToken || calls[1].Auth != "" {
		t.Fatalf("fallback request %+v", calls[1])
	}

	// code 190 is the expired-token row, never the fallback
	m.reqs, saved, m.noHeader, m.refresh = nil, nil, false, ""
	res, err := Publish(t.Context(), d, c, igResolve(now.Add(-25*time.Hour), now.Add(left)))
	if err != nil || !strings.Contains(res.Warning, "refresh failed") || len(saved) != 0 || m.count("GET /refresh_access_token") != 1 {
		t.Fatalf("190: %+v %v %v", res, err, m.steps())
	}

	// a transport failure of the query fallback names no token and no query
	_, _, err = instagramRefreshQuery(t.Context(), "http://127.0.0.1:1", igToken)
	if err == nil || strings.Contains(err.Error(), igToken) || strings.Contains(err.Error(), "access_token=") || strings.Contains(err.Error(), "?") {
		t.Fatalf("transport error %v", err)
	}
	var e *out.Error
	if errors.As(err, &e) && strings.Contains(e.Hint, igToken) {
		t.Fatalf("hint %q", e.Hint)
	}
}

// 15. IG User media and IG Media: the feed's fields, cleaned text, the
// cursor, and a bad cursor refused before any call.
func TestInstagramFeed(t *testing.T) {
	m := newIG(t)
	m.feed = `{"data":[` +
		`{"id":"18000000000000011","caption":"Our news\u0007 #shop","media_type":"CAROUSEL_ALBUM","permalink":"https://www.instagram.com/p/A1/","timestamp":"2026-12-27T08:00:00+0000","username":"example_shop"},` +
		`{"id":"18000000000000012","media_type":"IMAGE","permalink":"http://evil.example/x","timestamp":"2026-12-26T08:00:00+0000","username":"example_shop"}],` +
		`"paging":{"cursors":{"before":"QVFIUa","after":"QVFIUb"},"next":"https://graph.instagram.com/v27.0/x"}}`
	f, err := ReadFeed(t.Context(), igChannel(""), igFresh(), 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Posts) != 2 || f.NextCursor != "QVFIUb" {
		t.Fatalf("feed %+v", f)
	}
	p := f.Posts[0]
	if p.ID != "18000000000000011" || p.Text != "Our news #shop" || p.MediaType != "CAROUSEL_ALBUM" || p.URL != "https://www.instagram.com/p/A1/" ||
		p.Author != "example_shop" || p.CreatedAt != "2026-12-27T08:00:00+0000" {
		t.Fatalf("post %+v", p)
	}
	if f.Posts[1].URL != "" || f.Warning == "" {
		t.Fatalf("second post %+v, warning %q", f.Posts[1], f.Warning)
	}
	q, _ := url.ParseQuery(m.calls()[1].Query)
	if q.Get("fields") != "id,caption,media_type,permalink,timestamp,username" || q.Get("limit") != "2" {
		t.Fatalf("query %v", q)
	}
	m.reqs = nil
	if _, err := ReadFeed(t.Context(), igChannel(""), igFresh(), 2, "QVFIUb"); err != nil {
		t.Fatal(err)
	}
	if q, _ := url.ParseQuery(m.calls()[1].Query); q.Get("after") != "QVFIUb" {
		t.Fatalf("after %v", q)
	}
	// no cursors: the until of the oldest item
	m.feed = `{"data":[{"id":"18000000000000012","media_type":"IMAGE","timestamp":"2026-12-26T08:00:00+0000","username":"example_shop"}]}`
	f, err = ReadFeed(t.Context(), igChannel(""), igFresh(), 1, "")
	if err != nil || f.NextCursor != "until-1798271999" {
		t.Fatalf("until cursor %+v %v", f, err)
	}
	m.reqs = nil
	if _, err := ReadFeed(t.Context(), igChannel(""), igFresh(), 1, f.NextCursor); err != nil {
		t.Fatal(err)
	}
	if q, _ := url.ParseQuery(m.calls()[1].Query); q.Get("until") != "1798271999" || q.Has("after") {
		t.Fatalf("until query %v", q)
	}
	m.reqs = nil
	if _, err := ReadFeed(t.Context(), igChannel(""), igFresh(), 2, "a/b"); err == nil || len(m.calls()) != 0 {
		t.Fatalf("bad cursor: %v", err)
	}
	// an until cursor holds digits only
	m.reqs = nil
	if _, err := ReadFeed(t.Context(), igChannel(""), igFresh(), 2, "until-abc"); err == nil {
		t.Fatal("until-abc was taken")
	}
	for _, c := range m.calls() {
		if strings.Contains(c.Query, "until") {
			t.Fatalf("until-abc reached Meta: %v", c.Query)
		}
	}
}

// 16. Conversations API: platform=instagram; at most 20 message details;
// --limit 40 is lowered with a warning.
func TestInstagramMessages(t *testing.T) {
	m := newIG(t)
	cs, err := ReadConversations(t.Context(), igChannel(""), igFresh(), 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cs.Conversations) != 1 || cs.Conversations[0].ID != igConv || cs.NextCursor != "QVFIUc" {
		t.Fatalf("conversations %+v", cs)
	}
	q, _ := url.ParseQuery(m.calls()[1].Query)
	if q.Get("platform") != "instagram" {
		t.Fatalf("query %v", q)
	}
	m.reqs = nil
	ms, err := ReadMessages(t.Context(), igChannel(""), igFresh(), igConv, 40, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ms.Messages) != 20 || !strings.Contains(ms.Warning, "20") || ms.Messages[0].Text != "text 0" ||
		ms.Messages[0].From != igPerson || ms.Messages[0].FromName != "a_person" {
		t.Fatalf("messages %d %+v %q", len(ms.Messages), ms.Messages[0], ms.Warning)
	}
	if n := len(m.calls()); n != 22 { // /me, the conversation, 20 details
		t.Fatalf("%d calls", n)
	}
	if err := CheckMessagesArgs(store.Instagram, igConv, 10, "QVFI"); err == nil {
		t.Fatal("a cursor with a conversation passed")
	}
}

// 17. Messaging API: a reply inside the 24-hour window goes to the IGSID
// from from.id; at 24 hours or more nothing is sent; 1001 UTF-8 bytes are
// refused.
func TestInstagramReply(t *testing.T) {
	m := newIG(t)
	now := threadsNow()
	m.lastMsg = now.Add(-23 * time.Hour)
	r, err := SendReply(t.Context(), igChannel(""), igFresh(), igConv, "Thanks!")
	if err != nil {
		t.Fatal(err)
	}
	var sent []byte
	for _, c := range m.calls() {
		if c.Method == http.MethodPost {
			sent = c.Body
		}
	}
	var body struct {
		Recipient struct{ ID string }   `json:"recipient"`
		Message   struct{ Text string } `json:"message"`
	}
	if err := json.Unmarshal(sent, &body); err != nil || body.Recipient.ID != igPerson || body.Message.Text != "Thanks!" || r.ID == "" {
		t.Fatalf("reply %s %+v %v", sent, r, err)
	}
	m.reqs = nil
	m.lastMsg = now.Add(-24 * time.Hour)
	_, err = SendReply(t.Context(), igChannel(""), igFresh(), igConv, "Thanks!")
	if codeOf(err) != "REPLY_WINDOW_CLOSED" || m.count("POST /"+igUser+"/messages") != 0 {
		t.Fatalf("closed window: %v", err)
	}
	if err := CheckReplyArgs(store.Instagram, igConv, strings.Repeat("é", 500)+"a"); err == nil || !strings.Contains(err.Error(), "1000 bytes") {
		t.Fatalf("1001 bytes: %v", err)
	}
	if err := CheckReplyArgs(store.Instagram, igConv, strings.Repeat("é", 500)); err != nil {
		t.Fatalf("1000 bytes: %v", err)
	}
}

// 20. Error codes and Graph API, Handle errors: each row of the mapping.
func TestInstagramErrorMapping(t *testing.T) {
	body := func(code, sub int, typ string) string {
		return fmt.Sprintf(`{"error":{"message":"meta says no","type":%q,"code":%d,"error_subcode":%d,"fbtrace_id":"Ftr"}}`, typ, code, sub)
	}
	for _, c := range []struct {
		name      string
		status    int
		body      string
		messaging bool
		code      string
		hint      string
	}{
		{"limit", 400, body(9, 2207042, "OAuthException"), false, "QUOTA_REACHED", "publishing limit"},
		{"spam", 400, body(4, 2207051, "OAuthException"), false, "REMOTE_REFUSED", "restricted this activity"},
		{"ratio", 400, body(36003, 2207009, "OAuthException"), false, "MEDIA_NOT_ALLOWED", "aspect ratio"},
		{"size", 400, body(36000, 2207004, "OAuthException"), false, "MEDIA_NOT_ALLOWED", "larger file"},
		{"format", 400, body(36001, 2207005, "OAuthException"), false, "MEDIA_NOT_ALLOWED", "JPEG only"},
		{"fetch", 400, body(9004, 2207052, "OAuthException"), false, "MEDIA_NOT_ALLOWED", "could not fetch"},
		{"download", 400, body(-2, 2207003, "OAuthException"), false, "REMOTE_REFUSED", "timed out"},
		{"gone", 400, body(24, 2207008, "OAuthException"), false, "REMOTE_REFUSED", "container expired"},
		{"expired", 400, body(-2, 2207020, "OAuthException"), false, "REMOTE_REFUSED", "container expired"},
		{"token", 400, body(190, 0, "OAuthException"), false, "REMOTE_REFUSED", "token expired or was revoked"},
		{"throttle 4", 400, body(4, 0, "OAuthException"), false, "QUOTA_REACHED", "throttles"},
		{"throttle 17", 400, body(17, 0, "OAuthException"), false, "QUOTA_REACHED", "throttles"},
		{"throttle 613", 400, body(613, 0, "OAuthException"), false, "QUOTA_REACHED", "throttles"},
		{"permission 10", 403, body(10, 0, "OAuthException"), false, "REMOTE_REFUSED", "instagram_business_content_publish"},
		{"permission 200 messages", 403, body(200, 0, "OAuthException"), true, "REMOTE_REFUSED", "Advanced Access"},
		{"other", 500, body(1, 99, "Other"), false, "REMOTE_REFUSED", "Meta's message"},
		{"not json", 502, "<html>bad gateway</html>", false, "REMOTE_REFUSED", "Meta's message"},
	} {
		err := instagramError(c.messaging)(c.status, nil, []byte(c.body), igToken)
		if codeOf(err) != c.code || !strings.Contains(errHint(err), c.hint) {
			t.Errorf("%s: %v (hint %q)", c.name, err, errHint(err))
		}
		if !strings.Contains(err.Error(), "HTTP "+strconv.Itoa(c.status)) {
			t.Errorf("%s: no HTTP status in %v", c.name, err)
		}
	}
	if err := instagramError(false)(400, nil, []byte(body(24, 2207008, "OAuthException"))); !errors.Is(err, errExpired) {
		t.Fatalf("an expired container is not errExpired: %v", err)
	}
	if err := instagramError(false)(400, nil, []byte(body(9007, 2207027, "OAuthException"))); !errors.Is(err, errNotReady) {
		t.Fatalf("not ready: %v", err)
	}
	// a refused connection
	m := newIG(t)
	d, paths, _ := igPost(t, 1)
	m.srv.Close()
	if _, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("no answer: %v", err)
	}
}

// 21. IDs that do not match are refused before they reach a path.
func TestInstagramIDsAreChecked(t *testing.T) {
	m := newIG(t)
	d, paths, _ := igPost(t, 1)
	m.me = `{"user_id":"../../evil","username":"x","account_type":"Business"}`
	if _, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); err == nil || len(m.calls()) != 1 {
		t.Fatalf("user ID: %v after %d calls", err, len(m.calls()))
	}
	m.me = `{"user_id":"` + igUser + `","username":"x","account_type":"Business"}`
	m.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/media") {
			_, _ = w.Write([]byte(`{"id":"17900A"}`))
			return
		}
		m.serve(w, r)
	})
	m.reqs = nil
	if _, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh()); err == nil {
		t.Fatal("a media ID with a letter passed")
	}
	for _, r := range m.calls() {
		if strings.Contains(r.Path, "17900A") || strings.Contains(r.Path, "evil") {
			t.Fatalf("a bad ID reached a path: %s", r.Path)
		}
	}
	if _, err := ReadMessages(t.Context(), igChannel(""), igFresh(), "a/b", 5, ""); err == nil {
		t.Fatal("a conversation ID with / passed")
	}
}

// 22. A permalink on another host or on http is dropped with a warning.
func TestInstagramPermalink(t *testing.T) {
	m := newIG(t)
	d, paths, _ := igPost(t, 1)
	for link, keep := range map[string]bool{
		"https://www.instagram.com/p/C0ffee/":  true,
		"https://instagram.com/p/C0ffee/":      true,
		"http://www.instagram.com/p/C0ffee/":   false,
		"https://instagram.com.evil.example/p": false,
		"https://www.instagram.com:8443/p/x/":  false,
		"https://evil.example/p/":              false,
	} {
		m.link = link
		res, err := Publish(t.Context(), d, Content{Body: "hi", Media: paths}, igFresh())
		if err != nil {
			t.Fatal(err)
		}
		if keep && (res.URL != link || res.Warning != "") || !keep && (res.URL != "" || !strings.Contains(res.Warning, "no link")) {
			t.Errorf("%s: %+v", link, res)
		}
	}
}

// test and info: the account, the token, the quota, and a personal
// account refused.
func TestInstagramTestAndInfo(t *testing.T) {
	m := newIG(t)
	exp := threadsNow().Add(50 * 24 * time.Hour)
	res, err := Test(t.Context(), igChannel(""), igFresh())
	if err != nil || res.To != "@example_shop" || !strings.Contains(res.Detail, igUser+" (Business)") || !res.TokenExpiresAt.Equal(exp) ||
		res.PostsToday == nil || res.PostsToday.Used != 3 || res.PostsToday.Total != 100 {
		t.Fatalf("test %+v %v", res, err)
	}
	i, err := AccountInfo(t.Context(), igChannel(""), igFresh())
	if err != nil || i.Account != "@example_shop" || i.TextLimit != 2200 || i.Hashtags != 30 || i.Mentions != 20 || i.Images != 4 ||
		i.ImageBytes != 8388608 || strings.Join(i.ImageTypes, ",") != "image/jpeg" || i.AspectRatio != "4:5 to 1.91:1" ||
		i.APIVersion != "v27.0" || i.PostsToday == nil || i.PostsToday.Used != 3 || i.PublishTextLimit != 2200 {
		t.Fatalf("info %+v %v", i, err)
	}
	m.me = `{"user_id":"` + igUser + `","username":"someone","account_type":"Personal"}`
	if _, err := Test(t.Context(), igChannel(""), igFresh()); codeOf(err) != "REMOTE_REFUSED" || !strings.Contains(err.Error(), "professional") {
		t.Fatalf("personal account: %v", err)
	}
	m.me = `{"user_id":"` + igUser + `","username":"other","account_type":"Media_Creator"}`
	other := igChannel("")
	other.Account.ID = "17841400000000099"
	if res, err := Test(t.Context(), other, igFresh()); err != nil || !strings.Contains(res.Warning, "another account") {
		t.Fatalf("another account: %+v %v", res, err)
	}
	a, err := InstagramAccount(t.Context(), igChannel(""), igFresh())
	if err != nil || a.ID != igUser || a.Username != "other" {
		t.Fatalf("account %+v %v", a, err)
	}
}

// The dry run reads the quota and checks the images; it names a carousel
// whose ratios differ and the plain-text links.
func TestInstagramPlan(t *testing.T) {
	newIG(t)
	a, b := jpegOf(t, 100, 100, 0), jpegOf(t, 80, 100, 0)
	pa, pb := writeFile(t, "a.jpg", a), writeFile(t, "b.jpg", b)
	s := jpegSite(t, map[string][]byte{"a.jpg": a, "b.jpg": b})
	d := igChannel(s.base + "/k/")
	plan, err := InstagramPlan(t.Context(), d, Content{Body: "see https://example.com/notes", Media: []string{pa, pb}}, igFresh())
	if err != nil || !strings.Contains(plan, "carousel of 2 images from "+d.MediaBase) || !strings.Contains(plan, "cropped") ||
		!strings.Contains(plan, "plain text") {
		t.Fatalf("plan %q %v", plan, err)
	}
	plan, err = InstagramPlan(t.Context(), d, Content{Body: "one", Media: []string{pa}}, igFresh())
	if err != nil || !strings.Contains(plan, "one image from "+d.MediaBase) || strings.Contains(plan, "plain text") {
		t.Fatalf("one %q %v", plan, err)
	}
}

// The production host is graph.instagram.com, and nothing else.
func TestInstagramHostIsFixed(t *testing.T) {
	if instagramBase != "https://graph.instagram.com" {
		t.Fatalf("instagramBase %q", instagramBase)
	}
	if h, err := CredentialHost(igChannel("")); err != nil || h != "graph.instagram.com" {
		t.Fatalf("host %q %v", h, err)
	}
	b, err := os.ReadFile("instagram.go")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(b, []byte("instagramBase = ")) != 1 {
		t.Fatal("instagramBase is set outside its declaration")
	}
	if NoChain(igChannel("")).Error() == "" || CanChain(store.Instagram) {
		t.Fatal("instagram takes a chain")
	}
}
