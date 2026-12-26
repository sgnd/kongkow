package dest

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/store"
)

// fakeDNS answers from a fixed table; a name not in it has no address.
type fakeDNS map[string][]netip.Addr

func (f fakeDNS) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := f[host]; ok {
		return a, nil
	}
	return nil, errors.New("no such host")
}

var loopback = netip.MustParseAddr("127.0.0.1")

// site is a stand-in web site on https://example.com:PORT, which the fake
// DNS sends to 127.0.0.1 (httptest's certificate covers example.com).
type site struct {
	srv  *httptest.Server
	base string // https://example.com:PORT
	mu   sync.Mutex
	hits []*http.Request
}

func newSite(t *testing.T, routes map[string]http.HandlerFunc) *site {
	t.Helper()
	s := &site{}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits = append(s.hits, r)
		s.mu.Unlock()
		if h, ok := routes[r.URL.Path]; ok {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(s.srv.Close)
	s.base = "https://example.com:" + s.port()
	return s
}

func (s *site) port() string {
	return strings.TrimPrefix(s.srv.URL[strings.LastIndexByte(s.srv.URL, ':'):], ":")
}

func (s *site) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.hits)
}

func (s *site) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(s.srv.Certificate())
	return p
}

// useFetcher sets cardFetch for one test. With onlyPublic the production
// address rule holds; without it the stand-in site's own address is let
// through as well, and nothing else that is not public.
func useFetcher(t *testing.T, s *site, dns fakeDNS, onlyPublic bool) {
	t.Helper()
	cfg := cardConfig{Resolver: dns, RootCAs: s.pool()}
	if !onlyPublic {
		self := netip.MustParseAddrPort(strings.TrimPrefix(s.srv.URL, "https://"))
		cfg.Allowed = func(ap netip.AddrPort) bool { return ap == self || publicAddr(ap.Addr()) }
	}
	old := cardFetch
	cardFetch = newCardFetcher(cfg)
	t.Cleanup(func() { cardFetch = old })
}

func htmlPage(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		http.SetCookie(w, &http.Cookie{Name: "track", Value: "1"})
		_, _ = w.Write([]byte(body))
	}
}

func pngImage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(pngHeader)
}

const ogPage = `<!doctype html><html><head>
<title>Fallback</title>
<!-- <meta property="og:title" content="in a comment"> -->
<script>var s = '<meta property="og:title" content="in a script">';</script>
<meta property="og:title" content="Hello &amp; welcome">
<meta property="og:description" content="A page
about things">
<meta property="og:image" content="/img.png">
</head><body><meta property="og:description" content="in the body"></body></html>`

func bskyFake(t *testing.T) *fakeAPI {
	t.Helper()
	f := newFakeAPI(t, map[string]string{
		"/xrpc/com.atproto.server.createSession": `{"accessJwt":"JWT","did":"did:plc:me","handle":"me"}`,
		"/xrpc/com.atproto.repo.uploadBlob":      `{"blob":{"$type":"blob","ref":{"$link":"bafy"},"mimeType":"image/png","size":16}}`,
		"/xrpc/com.atproto.repo.createRecord":    `{"uri":"at://did:plc:me/app.bsky.feed.post/2"}`,
	})
	old := bskyService
	bskyService = f.srv.URL
	t.Cleanup(func() { bskyService = old })
	return f
}

var bsChannel = &store.Channel{Name: "b", Provider: store.Bluesky, Credential: "credential:b"}

func publishedEmbed(t *testing.T, f *fakeAPI) map[string]any {
	t.Helper()
	record := f.got["/xrpc/com.atproto.repo.createRecord"]["record"].(map[string]any)
	e, _ := record["embed"].(map[string]any)
	return e
}

// A post with an https link gets an external embed with the page's Open
// Graph title, description and image, sent without cookies and with the
// plain User-Agent.
func TestBlueskyLinkCardAttached(t *testing.T) {
	f := bskyFake(t)
	s := newSite(t, map[string]http.HandlerFunc{"/p": htmlPage(ogPage), "/img.png": pngImage})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)

	res, err := Publish(t.Context(), bsChannel, Content{Body: "read " + s.base + "/p."}, secretResolver)
	if err != nil {
		t.Fatal(err)
	}
	if res.Warning != "" {
		t.Fatalf("warning %q", res.Warning)
	}
	e := publishedEmbed(t, f)
	if e["$type"] != "app.bsky.embed.external" {
		t.Fatalf("embed %v", e)
	}
	ext := e["external"].(map[string]any)
	if ext["uri"] != s.base+"/p" || ext["title"] != "Hello & welcome" || ext["description"] != "A page about things" {
		t.Fatalf("external %v", ext)
	}
	if th, _ := ext["thumb"].(map[string]any); th["mimeType"] != "image/png" {
		t.Fatalf("thumb %v", ext["thumb"])
	}
	if s.count() != 2 {
		t.Fatalf("site hits %d", s.count())
	}
	for _, r := range s.hits {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("User-Agent") != cardUserAgent {
			t.Fatalf("request headers %v", r.Header)
		}
	}
}

// --no-card, a post without a link and a post with images send no card
// and fetch nothing.
func TestBlueskyNoCard(t *testing.T) {
	img := writeFile(t, "a.png", pngHeader)
	for name, c := range map[string]Content{
		"no-card": {Body: "read https://example.com/p", NoCard: true},
		"no link": {Body: "nothing to see"},
		"images":  {Body: "read https://example.com/p", Media: []string{img}},
	} {
		t.Run(name, func(t *testing.T) {
			f := bskyFake(t)
			s := newSite(t, map[string]http.HandlerFunc{"/p": htmlPage(ogPage)})
			useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
			res, err := Publish(t.Context(), bsChannel, c, secretResolver)
			if err != nil {
				t.Fatal(err)
			}
			if e := publishedEmbed(t, f); e != nil && e["$type"] == "app.bsky.embed.external" {
				t.Fatalf("embed %v", e)
			}
			if s.count() != 0 || res.Warning != "" {
				t.Fatalf("hits %d, warning %q", s.count(), res.Warning)
			}
		})
	}
}

// A card that cannot be built never fails the post: it goes without the
// card, and the result says why.
func TestBlueskyCardFailurePostsWithWarning(t *testing.T) {
	cases := map[string]struct{ body, want string }{
		"http link":   {"read http://example.com/p", "only https"},
		"server 500":  {"read {base}/broken", "answered 500"},
		"private dns": {"read https://inside.test/p", "not public"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := bskyFake(t)
			s := newSite(t, map[string]http.HandlerFunc{"/broken": func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}})
			useFetcher(t, s, fakeDNS{"example.com": {loopback}, "inside.test": {netip.MustParseAddr("10.1.2.3")}}, false)
			res, err := Publish(t.Context(), bsChannel, Content{Body: strings.ReplaceAll(c.body, "{base}", s.base)}, secretResolver)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(res.Warning, "without a link card") || !strings.Contains(res.Warning, c.want) {
				t.Fatalf("warning %q", res.Warning)
			}
			if e := publishedEmbed(t, f); e != nil {
				t.Fatalf("embed %v", e)
			}
		})
	}
}

// With the production address rule, a name that resolves to 127.0.0.1 is
// refused when the socket would connect, and the site gets no request.
// This is the dial-time check: without it the fetch reaches the site.
func TestCardRefusesNameResolvingToLoopback(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{"/p": htmlPage(ogPage)})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, true)
	_, err := cardFetch.fetch(t.Context(), s.base+"/p")
	if !errors.Is(err, errCardAddress) {
		t.Fatalf("err %v", err)
	}
	if s.count() != 0 {
		t.Fatalf("site hits %d", s.count())
	}
}

// IP literals outside the public internet are refused before any dial.
func TestCardRefusesPrivateLiterals(t *testing.T) {
	s := newSite(t, nil)
	useFetcher(t, s, fakeDNS{}, true)
	for _, u := range []string{
		"https://127.0.0.1:" + s.port() + "/p", "https://10.0.0.1/", "https://169.254.169.254/latest",
		"https://[::1]/", "https://[fe80::1]/", "https://0.0.0.0/", "https://224.0.0.1/", "https://[::ffff:127.0.0.1]/",
		"https://100.64.0.1/", "https://[fd00::1]/",
	} {
		if _, err := cardFetch.fetch(t.Context(), u); !errors.Is(err, errCardAddress) {
			t.Errorf("%s: %v", u, err)
		}
	}
	if s.count() != 0 {
		t.Fatalf("site hits %d", s.count())
	}
	if _, err := cardFetch.fetch(t.Context(), "https://user:pw@example.com/"); err == nil {
		t.Fatal("a link with a user name was fetched")
	}
}

// Each redirect is checked again: to a private name, a private literal or
// plain http it is refused, and so is a fourth hop.
func TestCardRedirects(t *testing.T) {
	redirect := func(to string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to, http.StatusFound) }
	}
	s := newSite(t, nil)
	routes := map[string]http.HandlerFunc{
		"/to-dns":     redirect("https://inside.test:" + s.port() + "/p"),
		"/to-literal": redirect("https://169.254.169.254/latest/meta-data"),
		"/to-http":    redirect("http://example.com/p"),
		"/hop1":       redirect("/hop2"),
		"/hop2":       redirect("/hop3"),
		"/hop3":       redirect("/hop4"),
		"/hop4":       redirect("/p"),
		"/ok1":        redirect("/ok2"),
		"/ok2":        redirect("/ok3"),
		"/ok3":        redirect("/p"),
		"/p":          htmlPage(ogPage),
	}
	s.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits = append(s.hits, r)
		s.mu.Unlock()
		if h, ok := routes[r.URL.Path]; ok {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}, "inside.test": {netip.MustParseAddr("192.168.1.10")}}, false)
	for path, want := range map[string]string{"/to-dns": "not public", "/to-literal": "not public", "/to-http": "only https", "/hop1": "redirects"} {
		if _, err := cardFetch.fetch(t.Context(), s.base+path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", path, err)
		}
	}
	if c, err := cardFetch.fetch(t.Context(), s.base+"/ok1"); err != nil || c.Title != "Hello & welcome" {
		t.Fatalf("three hops: %v %v", c, err)
	}
}

// A page over 1 MiB is read up to 1 MiB: tags before the cut count, tags
// after it do not.
func TestCardCutsOversizePage(t *testing.T) {
	pad := strings.Repeat("<!-- padding -->", (cardPageBytes/16)+10)
	s := newSite(t, map[string]http.HandlerFunc{
		"/early": htmlPage(`<html><head><meta property="og:title" content="Early">` + pad + `</head></html>`),
		"/late":  htmlPage(`<html><head>` + pad + `<meta property="og:title" content="Late"></head></html>`),
	})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	if c, err := cardFetch.fetch(t.Context(), s.base+"/early"); err != nil || c.Title != "Early" {
		t.Fatalf("early: %v %v", c, err)
	}
	if c, err := cardFetch.fetch(t.Context(), s.base+"/late"); err != nil || c.Title != s.base+"/late" {
		t.Fatalf("late: %v %v", c, err)
	}
}

// Only HTML gets a card: by its header and by its bytes.
func TestCardRefusesNonHTML(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{
		"/json": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"a":1}`))
		},
		"/lying": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(pngHeader)
		},
	})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	for _, p := range []string{"/json", "/lying"} {
		if _, err := cardFetch.fetch(t.Context(), s.base+p); err == nil || !strings.Contains(err.Error(), "not HTML") {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// A bad og:image is left out, with a note; the card keeps its text.
func TestCardSkipsBadImage(t *testing.T) {
	page := func(img string) http.HandlerFunc {
		return htmlPage(`<head><meta property="og:title" content="T"><meta property="og:image" content="` + img + `"></head>`)
	}
	s := newSite(t, map[string]http.HandlerFunc{
		"/http":    page("http://example.com/img.png"),
		"/private": page("https://10.0.0.2/img.png"),
		"/text":    page("/text.png"),
		"/big":     page("/big.png"),
		"/text.png": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("not an image at all"))
		},
		"/big.png": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(append(pngHeader, make([]byte, blueskyImageSize)...))
		},
	})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	for p, want := range map[string]string{"/http": "only https", "/private": "not public", "/text": "not a JPEG", "/big": "over 1000000 bytes"} {
		c, err := cardFetch.fetch(t.Context(), s.base+p)
		if err != nil || c.Title != "T" || c.Image != nil || !strings.Contains(c.ImageNote, want) {
			t.Errorf("%s: %+v %v", p, c, err)
		}
	}
}

// The head scan keeps the first value of each tag, ignores comments,
// scripts and the body, and cleans and caps the text.
func TestScanHead(t *testing.T) {
	m := scanHead([]byte(ogPage))
	if m["og:title"] != "Hello & welcome" || m["og:image"] != "/img.png" || m["title"] != "Fallback" ||
		m["og:description"] != "A page\nabout things" {
		t.Fatalf("%q", m)
	}
	m = scanHead([]byte(`<meta name=og:title content=bare><meta property='og:title' content='second'>`))
	if m["og:title"] != "bare" {
		t.Fatalf("%q", m)
	}
	for _, junk := range []string{"", "<", "<meta", `<meta content="x`, "<<<>>>", "<!--", "<script>"} {
		_ = scanHead([]byte(junk)) // must not panic
	}
	if got := capRunes(strings.Repeat("é", 10), 4); got != "ééé…" {
		t.Fatalf("cap %q", got)
	}
}

// CardLink says what a dry run would do, without fetching.
func TestCardLink(t *testing.T) {
	cases := []struct {
		d    *store.Channel
		c    Content
		link string
		note string
	}{
		{bsChannel, Content{Body: "see https://example.com/a."}, "https://example.com/a", ""},
		{bsChannel, Content{Body: "see http://example.com/a"}, "", "no link card: only https links get a card"},
		{bsChannel, Content{Body: "see https://10.0.0.1/a"}, "", "no link card: " + errCardAddress.Error()},
		{bsChannel, Content{Body: "see https://example.com/a", NoCard: true}, "", ""},
		{bsChannel, Content{Body: "no link"}, "", ""},
		{&store.Channel{Provider: store.Mastodon}, Content{Body: "see https://example.com/a"}, "", ""},
	}
	for _, c := range cases {
		link, note := CardLink(c.d, c.c)
		if link != c.link || note != c.note {
			t.Errorf("%q: %q %q", c.c.Body, link, note)
		}
	}
}

func TestPublicAddr(t *testing.T) {
	for s, want := range map[string]bool{
		"1.1.1.1": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.0.0.1": false, "172.16.0.1": false, "192.168.0.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "::": false, "::1": false, "fe80::1": false, "fd00::1": false,
		"ff02::1": false, "224.0.0.1": false, "::ffff:10.0.0.1": false, "198.18.0.1": false, "255.255.255.255": false,
	} {
		if got := publicAddr(netip.MustParseAddr(s)); got != want {
			t.Errorf("%s: %v", s, got)
		}
	}
}

// Many script tags, or one tag with an unclosed quote, cost linear time:
// the scan finishes well under a second on a full 1 MiB page.
func TestScanHeadIsLinear(t *testing.T) {
	pages := map[string]string{
		"scripts":     strings.Repeat("<script></script>", 60000),
		"open quote":  `<meta content="` + strings.Repeat("a", cardPageBytes),
		"many quotes": strings.Repeat(`<meta a="`, 100000),
	}
	for name, p := range pages {
		start := time.Now()
		_ = scanHead([]byte(p))
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Errorf("%s: %v", name, d)
		}
	}
	m := scanHead([]byte(strings.Repeat("<meta>", maxHeadTags) + `<meta property="og:title" content="late">`))
	if m["og:title"] != "" {
		t.Fatalf("read past the tag cap: %q", m)
	}
	long := `<meta property="og:title" content="` + strings.Repeat("a", maxTagBytes) + `">`
	if m := scanHead([]byte(long + `<meta property="og:title" content="short">`)); m["og:title"] != "short" {
		t.Fatalf("an over-long tag was not skipped: %q", m)
	}
}
