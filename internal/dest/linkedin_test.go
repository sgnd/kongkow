package dest

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	stdimage "image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// The stand-in answers with the shapes LinkedIn documents on Microsoft
// Learn. Each test names the page its shapes come from.

const (
	liToken = "LINKEDINMEMBERTOKEN0123456789"
	liSub   = "AbC123xYz"
)

type liReq struct {
	Method, Path, Query, Auth, Version, Restli, Type string
	Body                                             []byte
}

// lin is a stand-in LinkedIn API and upload host.
type lin struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	reqs     []liReq
	images   int
	upload   string // the uploadUrl answered; "" is the stand-in's own
	restliID string // x-restli-id of a post; "-" sends none
	sub      string
	status   map[string]int    // path -> status answered
	body     map[string]string // path -> error body
	postHang bool              // POST /rest/posts never answers
	postDrop bool              // POST /rest/posts drops the connection
}

// memBook is an in-memory call record.
type memBook struct {
	mu   sync.Mutex
	used map[string]int // credential|day -> calls
}

func (b *memBook) Used(c, day string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used[c+"|"+day], nil
}

func (b *memBook) Take(c, day string, limit int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used[c+"|"+day] >= limit {
		return ErrCallBudget
	}
	b.used[c+"|"+day]++
	return nil
}

func newLin(t *testing.T) (*lin, *memBook, *time.Time) {
	t.Helper()
	l := &lin{t: t, restliID: "urn:li:share:7000000000000000001", sub: liSub, status: map[string]int{}, body: map[string]string{}}
	l.srv = httptest.NewTLSServer(http.HandlerFunc(l.serve))
	t.Cleanup(l.srv.Close)
	trustTestServer(t, l.srv)
	host := strings.TrimPrefix(l.srv.URL, "https://")
	oldBase, oldHosts := linkedinBase, linkedinUploadHosts
	linkedinBase = l.srv.URL
	linkedinUploadHosts = []string{host + "/mediaUpload/", "www.linkedin.com/dms-uploads/"}
	book := &memBook{used: map[string]int{}}
	oldBook, oldSleep, oldNow := LinkedInCalls, linkedinSleep, linkedinNow
	LinkedInCalls = book
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	linkedinNow = func() time.Time { return now }
	linkedinSleep = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() {
		linkedinBase, linkedinUploadHosts = oldBase, oldHosts
		LinkedInCalls, linkedinSleep, linkedinNow = oldBook, oldSleep, oldNow
	})
	return l, book, &now
}

func (l *lin) serve(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	l.mu.Lock()
	l.reqs = append(l.reqs, liReq{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"),
		r.Header.Get("Linkedin-Version"), r.Header.Get("X-Restli-Protocol-Version"), r.Header.Get("Content-Type"), b})
	l.mu.Unlock()
	if strings.Contains(r.URL.RawQuery, liToken) || strings.Contains(r.URL.Path, liToken) {
		l.t.Errorf("%s %s: the token is in the URL", r.Method, r.URL.Path)
	}
	if st, ok := l.status[r.URL.Path]; ok {
		w.WriteHeader(st)
		_, _ = w.Write([]byte(l.body[r.URL.Path]))
		return
	}
	switch {
	// Sign In with OpenID Connect: GET /v2/userinfo answers sub and name
	case r.URL.Path == "/v2/userinfo":
		fmt.Fprintf(w, `{"sub":%q,"name":"Example Name","email_verified":true}`, l.sub)
	// Images API: initializeUpload answers value.uploadUrl, value.image
	case r.URL.Path == "/rest/images" && r.URL.Query().Get("action") == "initializeUpload":
		l.mu.Lock()
		l.images++
		n := l.images
		l.mu.Unlock()
		up := l.upload
		if up == "" {
			up = l.srv.URL + fmt.Sprintf("/mediaUpload/C5522AQ/%d", n)
		}
		fmt.Fprintf(w, `{"value":{"uploadUrlExpiresAt":1767000000000,"uploadUrl":%q,"image":"urn:li:image:C4E10AQ%d"}}`, up, n)
	// Vector Asset API, Upload the image: PUT answers 201
	case strings.HasPrefix(r.URL.Path, "/mediaUpload/") && r.Method == http.MethodPut:
		w.WriteHeader(http.StatusCreated)
	// Posts API: 201 with the post's URN in x-restli-id
	case r.URL.Path == "/rest/posts" && r.Method == http.MethodPost:
		if l.postHang {
			<-r.Context().Done()
			return
		}
		if l.postDrop {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		if l.restliID != "-" {
			w.Header().Set("X-RestLi-Id", l.restliID)
		}
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (l *lin) calls() []liReq {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]liReq(nil), l.reqs...)
}

func (l *lin) steps() string {
	var s []string
	for _, r := range l.calls() {
		p := r.Path
		if r.Query != "" {
			p += "?" + r.Query
		}
		if strings.HasPrefix(p, "/mediaUpload/") {
			p = "/mediaUpload"
		}
		s = append(s, r.Method+" "+p)
	}
	return strings.Join(s, "|")
}

func (l *lin) posts() []map[string]any {
	var ps []map[string]any
	for _, r := range l.calls() {
		if r.Path == "/rest/posts" {
			var m map[string]any
			if err := json.Unmarshal(r.Body, &m); err != nil {
				l.t.Fatalf("post body %s: %v", r.Body, err)
			}
			ps = append(ps, m)
		}
	}
	return ps
}

func liChannel() *store.Channel {
	return &store.Channel{Name: "news", Provider: store.LinkedIn, Credential: "credential:li", Member: liSub}
}

func liResolve(expires time.Time) ResolveToken {
	return func(_, provider, host string) (Login, error) {
		if provider != store.LinkedIn || host != "127.0.0.1" && !strings.HasPrefix(host, "127.0.0.1:") {
			return Login{}, fmt.Errorf("wrong provider or host %s %s", provider, host)
		}
		return Login{Value: liToken, ExpiresAt: expires}, nil
	}
}

func liFresh() ResolveToken { return liResolve(linkedinNow().Add(50 * 24 * time.Hour)) }

// pngHead is a PNG of w by h pixels as far as image.DecodeConfig reads it:
// the signature and the IHDR chunk.
func pngHead(w, h uint32) []byte {
	ihdr := binary.BigEndian.AppendUint32(nil, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 0, 0, 0, 0)
	chunk := append([]byte("IHDR"), ihdr...)
	b := append([]byte("\x89PNG\r\n\x1a\n"), binary.BigEndian.AppendUint32(nil, 13)...)
	b = append(b, chunk...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(chunk))
}

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, stdimage.NewGray(stdimage.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// 1. Posts API (https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api):
// one POST /rest/posts with the version headers, the author, the channel's
// visibility, the escaped text with the signature; the link from
// x-restli-id.
func TestLinkedInTextPost(t *testing.T) {
	l, book, _ := newLin(t)
	d := liChannel()
	d.Visibility = "connections"
	// the CLI adds the channel's signature to the body before it calls
	res, err := Publish(t.Context(), d, Content{Body: "Hi (all) @team\n\n#kongkow"}, liFresh())
	if err != nil {
		t.Fatal(err)
	}
	if got := l.steps(); got != "POST /rest/posts" {
		t.Fatalf("calls %s", got)
	}
	r := l.calls()[0]
	if r.Version != "202611" || r.Restli != "2.0.0" || r.Auth != "Bearer "+liToken || r.Type != "application/json" {
		t.Fatalf("headers %+v", r)
	}
	var p map[string]any
	_ = json.Unmarshal(r.Body, &p)
	dist, _ := p["distribution"].(map[string]any)
	if p["author"] != "urn:li:person:"+liSub || p["visibility"] != "CONNECTIONS" || p["commentary"] != `Hi \(all\) \@team`+"\n\n#kongkow" ||
		p["lifecycleState"] != "PUBLISHED" || p["isReshareDisabledByAuthor"] != false || dist["feedDistribution"] != "MAIN_FEED" || p["content"] != nil {
		t.Fatalf("body %s", r.Body)
	}
	if res.URL != "https://www.linkedin.com/feed/update/urn:li:share:7000000000000000001/" || res.Warning != "" || res.Member != "" {
		t.Fatalf("result %+v", res)
	}
	if n, _ := book.Used("credential:li", "2026-12-27"); n != 1 {
		t.Fatalf("%d calls counted", n)
	}
	// absent visibility is public
	_, _ = Publish(t.Context(), liChannel(), Content{Body: "x"}, liFresh())
	if v := l.posts()[1]["visibility"]; v != "PUBLIC" {
		t.Fatalf("visibility %v", v)
	}
}

// 2. Images API (https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api)
// and MultiImage API (https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/multiimage-post-api):
// initializeUpload with the owner, a PUT of the bytes per image, then one
// post with content.media or content.multiImage.images in order.
func TestLinkedInImages(t *testing.T) {
	l, _, _ := newLin(t)
	var paths, alts []string
	var data [][]byte
	for i := 1; i <= 4; i++ {
		b := pngOf(t, i, i)
		data = append(data, b)
		paths = append(paths, writeFile(t, fmt.Sprintf("%d.png", i), b))
		alts = append(alts, fmt.Sprintf("alt %d", i))
	}
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "one", Media: paths[:1], Alt: alts[:1]}, liFresh()); err != nil {
		t.Fatal(err)
	}
	if got := l.steps(); got != "POST /rest/images?action=initializeUpload|PUT /mediaUpload|POST /rest/posts" {
		t.Fatalf("one image: %s", got)
	}
	c := l.calls()
	if string(c[0].Body) != `{"initializeUploadRequest":{"owner":"urn:li:person:`+liSub+`"}}` || c[0].Version != "202611" {
		t.Fatalf("initialize %s", c[0].Body)
	}
	if !bytes.Equal(c[1].Body, data[0]) || c[1].Type != "image/png" || c[1].Auth != "Bearer "+liToken {
		t.Fatalf("upload %+v", c[1].Type)
	}
	media := l.posts()[0]["content"].(map[string]any)["media"].(map[string]any)
	if media["id"] != "urn:li:image:C4E10AQ1" || media["altText"] != "alt 1" {
		t.Fatalf("media %v", media)
	}
	l.reqs = nil
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "four", Media: paths, Alt: alts}, liFresh()); err != nil {
		t.Fatal(err)
	}
	var puts int
	for _, r := range l.calls() {
		if r.Method == http.MethodPut {
			if !bytes.Equal(r.Body, data[puts]) {
				t.Fatalf("upload %d sent other bytes", puts)
			}
			puts++
		}
	}
	imgs := l.posts()[0]["content"].(map[string]any)["multiImage"].(map[string]any)["images"].([]any)
	if puts != 4 || len(imgs) != 4 {
		t.Fatalf("%d uploads, %d images", puts, len(imgs))
	}
	for i, im := range imgs {
		m := im.(map[string]any)
		if m["id"] != fmt.Sprintf("urn:li:image:C4E10AQ%d", i+2) || m["altText"] != alts[i] {
			t.Fatalf("image %d: %v", i, m)
		}
	}
}

// 3. Authorization code flow, step 4 (https://learn.microsoft.com/en-us/linkedin/shared/authentication/authorization-code-flow):
// the token goes in the Authorization header only. It is in no URL (the
// stand-in fails the test), no error, no dry-run plan.
func TestLinkedInTokenStaysInTheHeader(t *testing.T) {
	l, _, _ := newLin(t)
	img := writeFile(t, "a.png", pngOf(t, 2, 2))
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "hi", Media: []string{img}}, liFresh()); err != nil {
		t.Fatal(err)
	}
	for _, r := range l.calls() {
		if r.Auth != "Bearer "+liToken {
			t.Fatalf("%s %s: Authorization %q", r.Method, r.Path, r.Auth)
		}
	}
	plan, err := LinkedInPlan(liChannel(), Content{Body: "hi", Media: []string{img}})
	if err != nil || strings.Contains(plan, liToken) {
		t.Fatalf("plan %q %v", plan, err)
	}
	// Error handling (https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/error-handling):
	// a refusal that quotes the token
	l.status["/rest/posts"] = 400
	l.body["/rest/posts"] = `{"message":"bad token ` + liToken + "\x1b[31m" + `","serviceErrorCode":65600,"status":400}`
	_, err = Publish(t.Context(), liChannel(), Content{Body: "hi"}, liFresh())
	if err == nil || strings.Contains(err.Error(), liToken) || strings.Contains(out.Plain(err), liToken) || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("error %q", err)
	}
	// a transport failure names no token
	l.srv.Close()
	_, err = Publish(t.Context(), liChannel(), Content{Body: "hi"}, liFresh())
	if err == nil || strings.Contains(err.Error(), liToken) {
		t.Fatalf("transport error %v", err)
	}
}

// 4. Images API (https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api):
// an uploadUrl outside the upload hosts gets no request and no post is
// made; a redirect from the API host is not followed.
func TestLinkedInUploadHosts(t *testing.T) {
	var other int
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { other++ }))
	t.Cleanup(elsewhere.Close)
	img := writeFile(t, "a.png", pngOf(t, 2, 2))
	for _, up := range []string{
		elsewhere.URL + "/mediaUpload/x",
		"http://" + "HOST" + "/mediaUpload/x",
		"https://user:pass@" + "HOST" + "/mediaUpload/x",
		"https://www.linkedin.com/other/x",
		"https://www.linkedin.com.example.org/dms-uploads/x",
		"https://" + "HOST" + "/mediaUpload/../rest/posts",
	} {
		l, _, _ := newLin(t)
		l.upload = strings.ReplaceAll(up, "HOST", strings.TrimPrefix(l.srv.URL, "https://"))
		_, err := Publish(t.Context(), liChannel(), Content{Body: "hi", Media: []string{img}}, liFresh())
		if codeOf(err) != "REMOTE_REFUSED" || !strings.Contains(out.Plain(err), "upload address") {
			t.Errorf("%s: %v", up, err)
		}
		if got := l.steps(); got != "POST /rest/images?action=initializeUpload" {
			t.Errorf("%s: calls %s", up, got)
		}
	}
	if other != 0 {
		t.Fatalf("%d requests reached the other host", other)
	}
	for _, ok := range []string{"https://www.linkedin.com/dms-uploads/sp/abc", "https://WWW.LINKEDIN.COM/dms-uploads/x"} {
		if !linkedinUploadOK(ok) {
			t.Errorf("%s refused", ok)
		}
	}
	l, _, _ := newLin(t)
	l.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/rest/posts", http.StatusTemporaryRedirect)
	})
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "hi"}, liFresh()); err == nil || other != 0 {
		t.Fatalf("redirect: %v, %d requests elsewhere", err, other)
	}
}

// 5. Posts API, errors (https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api):
// 3,000 UTF-16 units before escaping; 3,001 is POST_TOO_LONG with no
// request.
func TestLinkedInLength(t *testing.T) {
	l, _, _ := newLin(t)
	d := liChannel()
	fill := func(n int, tail string) string { return strings.Repeat("a", n-linkedinLength(tail)) + tail }
	for _, c := range []struct {
		text string
		ok   bool
	}{
		{fill(2999, "😀🇮🇩漢"), true},
		{fill(3000, "😀"), true},
		{fill(3000, strings.Repeat("#(", 500)), true}, // escaping does not count
		{fill(3001, "😀"), false},
		{fill(3001, "漢"), false},
		{strings.Repeat("😀", 1501), false}, // 1,501 characters, 3,002 units
	} {
		err := CheckLength(d, Content{Body: c.text})
		if (err == nil) != c.ok {
			t.Errorf("%d units: %v", linkedinLength(c.text), err)
		}
		if !c.ok {
			if _, err := Publish(t.Context(), d, Content{Body: c.text}, liFresh()); codeOf(err) != "POST_TOO_LONG" {
				t.Errorf("publish %d units: %v", linkedinLength(c.text), err)
			}
		}
	}
	if got := l.steps(); got != "" {
		t.Fatalf("calls %s", got)
	}
}

// 6. Little text format (https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/little-text-format):
// every reserved character is escaped; a hashtag at the start or after
// whitespace stays.
func TestLinkedInEscape(t *testing.T) {
	for in, want := range map[string]string{
		`|{}@[]()<>#\*_~`:         `\|\{\}\@\[\]\(\)\<\>\#\\\*\_\~`,
		"#tag":                    "#tag",
		"a #tag\n#next\t#3d":      "a #tag\n#next\t#3d",
		"# tag":                   `\# tag`,
		"end #":                   `end \#`,
		"C#":                      `C\#`,
		"C#x":                     `C\#x`,
		"https://example.com/a#b": `https://example.com/a\#b`,
		"＃tag":                    `\＃tag`,
		"a ＃tag":                  `a \＃tag`,
		"@name":                   `\@name`,
		"see https://e.com/a_(b)": `see https://e.com/a\_\(b\)`,
		"##tag":                   `\#\#tag`,
		"plain text, 100% 😀 漢字!":  "plain text, 100% 😀 漢字!",
	} {
		if got := linkedinEscape(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// 7. Share on LinkedIn, Rate limits (https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/share-on-linkedin)
// and Rate limits (https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/rate-limits):
// 150 calls per member per UTC day. 146 used and a post with 2 images
// (cost 5) is refused with no request; the count resets at the UTC day
// change; a 429 is QUOTA_REACHED.
func TestLinkedInCallBudget(t *testing.T) {
	l, book, now := newLin(t)
	img := writeFile(t, "a.png", pngOf(t, 2, 2))
	two := Content{Body: "hi", Media: []string{img, img}}
	book.used["credential:li|2026-12-27"] = 146
	_, err := Publish(t.Context(), liChannel(), two, liFresh())
	if codeOf(err) != "QUOTA_REACHED" || l.steps() != "" {
		t.Fatalf("146 + 5: %v, calls %s", err, l.steps())
	}
	if _, err := LinkedInPlan(liChannel(), two); codeOf(err) != "QUOTA_REACHED" {
		t.Fatalf("plan: %v", err)
	}
	book.used["credential:li|2026-12-27"] = 145
	if _, err := Publish(t.Context(), liChannel(), two, liFresh()); err != nil {
		t.Fatalf("145 + 5: %v", err)
	}
	if n, _ := book.Used("credential:li", "2026-12-27"); n != 150 {
		t.Fatalf("%d calls counted", n)
	}
	// one minute before midnight UTC the day is full; one minute after, it is new
	*now = time.Date(2026, 12, 27, 23, 59, 0, 0, time.UTC)
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "x"}, liFresh()); codeOf(err) != "QUOTA_REACHED" {
		t.Fatalf("full day: %v", err)
	}
	*now = time.Date(2026, 12, 28, 0, 1, 0, 0, time.UTC)
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "x"}, liFresh()); err != nil {
		t.Fatalf("new day: %v", err)
	}
	if n, _ := book.Used("credential:li", "2026-12-28"); n != 1 {
		t.Fatalf("new day: %d calls", n)
	}
	// a channel with no member pays for userinfo too
	if got := LinkedInCost(2, true); got != 6 {
		t.Fatalf("cost %d", got)
	}
	// no record: no call
	LinkedInCalls = nil
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "x"}, liFresh()); err == nil {
		t.Fatal("a call without a record")
	}
	LinkedInCalls = book
	l.status["/rest/posts"] = 429
	l.body["/rest/posts"] = `{"message":"Resource level throttle APPLICATION DAY limit for calls to this resource is reached.","status":429}`
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "x"}, liFresh()); codeOf(err) != "QUOTA_REACHED" {
		t.Fatalf("429: %v", err)
	}
}

// 8. Images API (https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/images-api):
// JPG, GIF or PNG, fewer than 36,152,320 pixels, GIF up to 250 frames; alt
// text at most 4,086 characters; Kongkow's own 10 MiB. Each refusal comes
// before any request; a failed upload makes no post.
func TestLinkedInImageChecks(t *testing.T) {
	l, _, _ := newLin(t)
	gifOf := func(frames int) []byte {
		g := &gif.GIF{}
		for range frames {
			g.Image = append(g.Image, stdimage.NewPaletted(stdimage.Rect(0, 0, 1, 1), color.Palette{color.Black, color.White}))
			g.Delay = append(g.Delay, 1)
		}
		var b bytes.Buffer
		if err := gif.EncodeAll(&b, g); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	ok := writeFile(t, "ok.png", pngOf(t, 2, 2))
	for name, c := range map[string]Content{
		"webp":       {Media: []string{writeFile(t, "a.webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "))}},
		"pixels":     {Media: []string{writeFile(t, "wide.png", pngHead(36_152_320/2, 2))}},
		"frames":     {Media: []string{writeFile(t, "many.gif", gifOf(251))}},
		"bytes":      {Media: []string{writeFile(t, "big.png", append(pngOf(t, 2, 2), make([]byte, 10<<20)...))}},
		"alt":        {Media: []string{ok}, Alt: []string{strings.Repeat("a", 4087)}},
		"five":       {Media: []string{ok, ok, ok, ok, ok}},
		"not an img": {Media: []string{writeFile(t, "a.png", []byte("\x89PNG\r\n\x1a\nbroken"))}},
	} {
		c.Body = "hi"
		if _, err := Publish(t.Context(), liChannel(), c, liFresh()); codeOf(err) != "MEDIA_NOT_ALLOWED" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := l.steps(); got != "" {
		t.Fatalf("calls %s", got)
	}
	for name, c := range map[string]Content{
		"gif 250": {Media: []string{writeFile(t, "ok.gif", gifOf(250))}},
		"alt":     {Media: []string{ok}, Alt: []string{strings.Repeat("a", 4086)}},
		"pixels":  {Media: []string{writeFile(t, "w.png", pngHead(36_152_319, 1))}},
	} {
		if err := CheckMedia(liChannel(), c); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	l.status["/mediaUpload/C5522AQ/1"] = 500
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "hi", Media: []string{ok}}, liFresh()); err == nil || len(l.posts()) != 0 {
		t.Fatalf("failed upload: %v, %d posts", err, len(l.posts()))
	}
}

// 9. Posts API (https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api)
// documents no idempotency key: a post call that times out or loses its
// answer is TIMEOUT with the hint, and is not sent again.
func TestLinkedInPostIsNeverResent(t *testing.T) {
	for _, drop := range []bool{false, true} {
		l, _, _ := newLin(t)
		l.postHang, l.postDrop = !drop, drop
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		_, err := Publish(ctx, liChannel(), Content{Body: "hi"}, liFresh())
		cancel()
		var e *out.Error
		if !errors.As(err, &e) || e.Code != "TIMEOUT" || !strings.Contains(string(e.Hint), "may be on LinkedIn") {
			t.Fatalf("drop %v: %v", drop, err)
		}
		if n := len(l.posts()); n != 1 {
			t.Fatalf("drop %v: %d post requests", drop, n)
		}
	}
	// a refused connection is no lost post: nothing was written
	l, _, _ := newLin(t)
	l.srv.Close()
	_, err := Publish(t.Context(), liChannel(), Content{Body: "hi"}, liFresh())
	if !errors.Is(err, ErrUnreachable) || codeOf(err) == "TIMEOUT" {
		t.Fatalf("closed: %v", err)
	}
}

// 10. Sign In with OpenID Connect (https://learn.microsoft.com/en-us/linkedin/consumer/integrations/self-serve/sign-in-with-linkedin-v2):
// a channel with no member asks userinfo once and returns the sub; a sub
// with a '/' or longer than 64 characters is refused.
func TestLinkedInMemberFromUserinfo(t *testing.T) {
	l, _, _ := newLin(t)
	d := liChannel()
	d.Member = ""
	res, err := Publish(t.Context(), d, Content{Body: "hi"}, liFresh())
	if err != nil || res.Member != liSub {
		t.Fatalf("%+v %v", res, err)
	}
	if got := l.steps(); got != "GET /v2/userinfo|POST /rest/posts" {
		t.Fatalf("calls %s", got)
	}
	if m, err := LinkedInMember(t.Context(), d, liFresh()); m != liSub || err != nil {
		t.Fatalf("member %q %v", m, err)
	}
	for _, bad := range []string{"a/b", strings.Repeat("a", 65), "", "a b"} {
		l, _, _ := newLin(t)
		l.sub = bad
		if _, err := Publish(t.Context(), d, Content{Body: "hi"}, liFresh()); codeOf(err) != "REMOTE_REFUSED" || len(l.posts()) != 0 {
			t.Errorf("sub %q: %v", bad, err)
		}
	}
}

// 11. Posts API (https://learn.microsoft.com/en-us/linkedin/marketing/community-management/shares/posts-api):
// a 201 whose x-restli-id is missing or malformed is ok, with a warning
// and no link.
func TestLinkedInMalformedPostID(t *testing.T) {
	for _, id := range []string{"-", "urn:li:share:12a", "urn:li:share:1/../x", "https://evil.example/"} {
		l, _, _ := newLin(t)
		l.restliID = id
		res, err := Publish(t.Context(), liChannel(), Content{Body: "hi"}, liFresh())
		if err != nil || res.URL != "" || res.Warning == "" {
			t.Errorf("%q: %+v %v", id, res, err)
		}
	}
	l, _, _ := newLin(t)
	l.restliID = "urn:li:ugcPost:42"
	if res, _ := Publish(t.Context(), liChannel(), Content{Body: "hi"}, liFresh()); res.URL != "https://www.linkedin.com/feed/update/urn:li:ugcPost:42/" {
		t.Fatalf("ugcPost: %+v", res)
	}
}

// 12. Error handling (https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/error-handling)
// and Posts API errors: each status in LinkedIn's body shape maps to
// Kongkow's code and hint.
func TestLinkedInErrorMapping(t *testing.T) {
	for _, c := range []struct {
		status        int
		message, code string
		hint          string
	}{
		{401, "Invalid access token", "REMOTE_REFUSED", "Token Generator"},
		{403, "ACCESS_DENIED", "REMOTE_REFUSED", "w_member_social"},
		{429, "Too Many Requests", "QUOTA_REACHED", "midnight UTC"},
		{426, "Requested version 20240101 is not active", "REMOTE_REFUSED", "update Kongkow"},
		{400, "FIELD_LENGTH_TOO_LONG", "POST_TOO_LONG", "shorten"},
		{400, "INVALID_FIELD_VALUE", "REMOTE_REFUSED", "LinkedIn's message"},
		{422, "UNPROCESSABLE_ENTITY", "REMOTE_REFUSED", "LinkedIn's message"},
		{409, "Conflict", "REMOTE_REFUSED", "publish again"},
		{500, "Internal Server Error", "REMOTE_REFUSED", "does not resend"},
		{503, "Service Unavailable", "REMOTE_REFUSED", "does not resend"},
	} {
		l, _, _ := newLin(t)
		l.status["/rest/posts"] = c.status
		l.body["/rest/posts"] = fmt.Sprintf(`{"message":%q,"serviceErrorCode":100,"status":%d}`, c.message, c.status)
		_, err := Publish(t.Context(), liChannel(), Content{Body: "hi"}, liFresh())
		var e *out.Error
		if !errors.As(err, &e) || e.Code != c.code || !strings.Contains(string(e.Hint), c.hint) || !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", c.status)) {
			t.Errorf("%d %s: %v (%v)", c.status, c.message, err, e)
		}
		if len(l.posts()) != 1 {
			t.Errorf("%d: %d post requests", c.status, len(l.posts()))
		}
	}
	l, _, _ := newLin(t)
	l.srv.Close()
	if _, err := Publish(t.Context(), liChannel(), Content{Body: "hi"}, liFresh()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("no answer: %v", err)
	}
}

// 13. Authorization code flow (https://learn.microsoft.com/en-us/linkedin/shared/authentication/authorization-code-flow):
// tokens last 60 days; one past its ExpiresAt is refused before any call.
func TestLinkedInExpiredToken(t *testing.T) {
	l, _, _ := newLin(t)
	_, err := Publish(t.Context(), liChannel(), Content{Body: "hi"}, liResolve(linkedinNow().Add(-time.Minute)))
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "REMOTE_REFUSED" || !strings.Contains(string(e.Hint), "credential token edit") || l.steps() != "" {
		t.Fatalf("%v, calls %s", err, l.steps())
	}
	if LinkedInTokenLife != 60*24*time.Hour {
		t.Fatal(LinkedInTokenLife)
	}
}

// test and info read userinfo and say the day's calls; info names the
// limits Kongkow checks.
func TestLinkedInTestAndInfo(t *testing.T) {
	l, book, _ := newLin(t)
	book.used["credential:li|2026-12-27"] = 2
	res, err := Test(t.Context(), liChannel(), liFresh())
	if err != nil || res.To != "Example Name" || res.Member != "urn:li:person:"+liSub || res.CallsToday == nil || res.CallsToday.Used != 3 || res.TokenExpiresAt.IsZero() {
		t.Fatalf("test %+v %v", res, err)
	}
	i, err := AccountInfo(t.Context(), liChannel(), liFresh())
	if err != nil || i.TextLimit != 3000 || i.Images != 4 || i.ImageBytes != 10<<20 || i.ImagePixels != 36152319 || i.APIVersion != "202611" ||
		i.Visibility != "public" || i.CallsToday.Total != 150 || i.PublishTextLimit != 3000 {
		t.Fatalf("info %+v %v", i, err)
	}
	if got := l.steps(); got != "GET /v2/userinfo|GET /v2/userinfo" {
		t.Fatalf("calls %s", got)
	}
	if host, _ := CredentialHost(&store.Channel{Provider: store.LinkedIn}); !strings.HasPrefix(host, "127.0.0.1") {
		t.Fatalf("host %s", host)
	}
}

// The real base and upload hosts are LinkedIn's.
func TestLinkedInHostsAreLinkedIns(t *testing.T) {
	if linkedinBase != "https://api.linkedin.com" || strings.Join(linkedinUploadHosts, " ") != "api.linkedin.com/mediaUpload/ www.linkedin.com/dms-uploads/" {
		t.Fatalf("%s %v", linkedinBase, linkedinUploadHosts)
	}
	if h, _ := CredentialHost(&store.Channel{Provider: store.LinkedIn}); h != "api.linkedin.com" {
		t.Fatal(h)
	}
}

// LinkedIn's message is cut on a whole character: 299 letters and then
// characters of two bytes each.
func TestLinkedInMessageIsCutOnACharacter(t *testing.T) {
	msg := strings.Repeat("a", linkedinMessage-1) + "ééé"
	err := linkedinError(http.StatusBadRequest, []byte(fmt.Sprintf(`{"message":%q}`, msg)), "TOKEN", false)
	text := err.Error()
	if !strings.Contains(text, "aé") || strings.Contains(text, "éé") || strings.Contains(text, `\x`) {
		t.Fatalf("message %s", text)
	}
}

// A 403 to a call that names the member stored on the channel says that
// the token may be another member's; with the member just read from the
// token it does not.
func TestLinkedInForbiddenNamesTheMember(t *testing.T) {
	for _, c := range []struct {
		name, path, member string
		want               bool
	}{
		{"post, stored member", "/rest/posts", liSub, true},
		{"post, member just read", "/rest/posts", "", false},
		{"userinfo", "/v2/userinfo", "", false},
	} {
		l, _, _ := newLin(t)
		l.status[c.path] = http.StatusForbidden
		l.body[c.path] = `{"message":"ACCESS_DENIED","serviceErrorCode":100,"status":403}`
		d := liChannel()
		d.Member = c.member
		_, err := Publish(t.Context(), d, Content{Body: "hi"}, liFresh())
		var e *out.Error
		if !errors.As(err, &e) || e.Code != "REMOTE_REFUSED" || !strings.Contains(e.Hint, "w_member_social") {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := strings.Contains(e.Hint, "another member") && strings.Contains(e.Hint, "channel linkedin test"); got != c.want {
			t.Errorf("%s: names the member %v, want %v: %s", c.name, got, c.want, e.Hint)
		}
	}
}

// The test of a channel whose token is another member's says what a post
// does: it names the stored member.
func TestLinkedInTestNamesAnotherMember(t *testing.T) {
	l, _, _ := newLin(t)
	l.sub = "Other123"
	d := liChannel()
	d.Member = liSub
	r, err := Test(t.Context(), d, liFresh())
	if err != nil || !strings.Contains(r.Warning, "another member") || !strings.Contains(r.Warning, "channel linkedin edit --credential") {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := Publish(t.Context(), d, Content{Body: "hi"}, liFresh()); err != nil {
		t.Fatal(err)
	}
	if ps := l.posts(); len(ps) != 1 || ps[0]["author"] != linkedinPerson(liSub) {
		t.Fatalf("posts %v", ps)
	}
}
