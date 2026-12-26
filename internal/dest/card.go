package dest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// A link card is fetched from a URL in the post text, so every rule here
// treats that URL as hostile. docs/design/bluesky-link-card.md lists them.
const (
	cardTimeout       = 10 * time.Second
	cardPageBytes     = 1 << 20 // HTML read past this is cut off
	cardRedirects     = 3
	cardTitleChars    = 300
	cardDescChars     = 1000
	cardUserAgent     = "Kongkow link card"
	cardDefaultScheme = "https"
)

// errCardAddress is returned when a dial would reach an address that is
// not public.
var errCardAddress = errors.New("the link points to an address that is not public")

// card is what an app.bsky.embed.external embed shows.
type card struct {
	URI         string
	Title       string
	Description string
	Image       *image // nil when the page has none or it failed a check
	ImageNote   string // why an og:image was skipped
}

// lookupIP resolves a host name; net.DefaultResolver is one.
type lookupIP interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// cardFetcher fetches pages for link cards. Production uses the zero
// config: the system resolver and roots, and only public addresses. Tests
// give their own resolver, roots and address rule.
type cardFetcher struct {
	client  *http.Client
	resolve lookupIP
	allowed func(netip.AddrPort) bool
}

type cardConfig struct {
	Resolver lookupIP
	RootCAs  *x509.CertPool
	Allowed  func(netip.AddrPort) bool
}

func newCardFetcher(cfg cardConfig) *cardFetcher {
	f := &cardFetcher{resolve: cfg.Resolver, allowed: cfg.Allowed}
	if f.resolve == nil {
		f.resolve = net.DefaultResolver
	}
	if f.allowed == nil {
		f.allowed = func(ap netip.AddrPort) bool { return publicAddr(ap.Addr()) }
	}
	dialer := &net.Dialer{
		Timeout: cardTimeout,
		// the one address check: it sees the IP the socket connects to,
		// after any DNS answer, so a name that resolves to an inside
		// address (DNS rebinding included) is refused here
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !f.allowed(netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())) {
				return errCardAddress
			}
			return nil
		},
	}
	tr := &http.Transport{
		Proxy: nil, // a proxy would make the dial check see the proxy, not the target
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := f.resolve.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			var last error = errCardAddress
			for _, ip := range ips {
				c, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if err == nil {
					return c, nil
				}
				last = err
			}
			return nil, last
		},
		TLSClientConfig:        &tls.Config{RootCAs: cfg.RootCAs, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    cardTimeout,
		ResponseHeaderTimeout:  cardTimeout,
		MaxResponseHeaderBytes: 64 << 10,
		DisableKeepAlives:      true,
	}
	f.client = &http.Client{
		Transport: tr,
		Timeout:   cardTimeout,
		Jar:       nil, // no cookies
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > cardRedirects {
				return out.Errorf("more than %d redirects", cardRedirects)
			}
			return checkCardURL(req.URL)
		},
	}
	return f
}

// cardFetch builds link cards; tests replace it.
var cardFetch = newCardFetcher(cardConfig{})

// publicAddr reports whether a is an address on the public internet.
func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() || a.IsLoopback() || a.IsPrivate() ||
		a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() ||
		a.IsMulticast() || !a.IsGlobalUnicast() {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// nonPublic are ranges the netip methods do not cover.
var nonPublic = func() []netip.Prefix {
	var ps []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "255.255.255.255/32",
		"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "fc00::/7",
	} {
		ps = append(ps, netip.MustParsePrefix(s))
	}
	return ps
}()

// checkCardURL refuses a URL a card may not be fetched from: only https,
// no user name or password, and no IP literal outside the public internet.
func checkCardURL(u *url.URL) error {
	if u.Scheme != cardDefaultScheme {
		return out.Errorf("only https links get a card")
	}
	if u.User != nil {
		return out.Errorf("a link with a user name gets no card")
	}
	if u.Hostname() == "" {
		return out.Errorf("the link has no host")
	}
	if a, err := netip.ParseAddr(strings.Trim(u.Hostname(), "[]")); err == nil && !publicAddr(a) {
		return errCardAddress
	}
	return nil
}

// cardLink is the first link in text, as the facet code finds it.
func cardLink(text string) string {
	m := linkRe.FindStringIndex(text)
	if m == nil {
		return ""
	}
	return strings.TrimRight(text[m[0]:m[1]], ".,;:!?)'")
}

// fetched is what do read: the status, the headers, at most the limit of
// the body, and whether the body went on past it.
type fetched struct {
	Status int
	Header http.Header
	Body   []byte
	Cut    bool
}

// do fetches u under the rules of this file with the request headers hdr,
// and reads at most limit bytes of the body.
func (f *cardFetcher) do(ctx context.Context, u *url.URL, limit int64, hdr http.Header) (*fetched, error) {
	if err := checkCardURL(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	for k, vs := range hdr {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	r := &fetched{Status: resp.StatusCode, Header: resp.Header}
	if resp.StatusCode != http.StatusOK {
		return r, nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		b, r.Cut = b[:limit], true
	}
	r.Body = b
	return r, nil
}

// get fetches u and returns at most limit bytes of its body and its
// Content-Type; cut says whether the body went on past limit.
func (f *cardFetcher) get(ctx context.Context, u *url.URL, limit int64) (body []byte, ctype string, cut bool, err error) {
	r, err := f.do(ctx, u, limit, http.Header{"User-Agent": {cardUserAgent}})
	if err != nil {
		return nil, "", false, err
	}
	if r.Status != http.StatusOK {
		return nil, "", false, out.Errorf("the page answered %d", r.Status)
	}
	return r.Body, r.Header.Get("Content-Type"), r.Cut, nil
}

// fetch builds the card for link: the page's og:title, og:description and
// og:image, with <title> when there is no og:title. An image that fails a
// check is left out and named in ImageNote; anything else that fails
// returns an error and no card.
func (f *cardFetcher) fetch(ctx context.Context, link string) (*card, error) {
	ctx, cancel := context.WithTimeout(ctx, cardTimeout)
	defer cancel()
	u, err := url.Parse(link)
	if err != nil {
		return nil, out.Errorf("the link is not a URL")
	}
	body, ctype, _, err := f.get(ctx, u, cardPageBytes)
	if err != nil {
		return nil, err
	}
	if mt, _, _ := mime.ParseMediaType(ctype); mt != "text/html" {
		return nil, out.Errorf("the page is not HTML")
	}
	if !strings.HasPrefix(http.DetectContentType(body), "text/html") {
		return nil, out.Errorf("the page is not HTML")
	}
	m := scanHead(body)
	c := &card{URI: link, Title: m["og:title"], Description: m["og:description"]}
	if c.Title == "" {
		c.Title = m["title"]
	}
	c.Title = capRunes(cleanFeedText(c.Title, true), cardTitleChars)
	c.Description = capRunes(cleanFeedText(c.Description, true), cardDescChars)
	if c.Title == "" {
		c.Title = link
	}
	if src := m["og:image"]; src != "" {
		img, err := f.image(ctx, u, src)
		if err != nil {
			c.ImageNote = "card image skipped: " + err.Error()
		} else {
			c.Image = img
		}
	}
	return c, nil
}

// image fetches the og:image src, relative to page, under the same rules
// as the page, and checks its bytes are an image Bluesky takes.
func (f *cardFetcher) image(ctx context.Context, page *url.URL, src string) (*image, error) {
	ref, err := url.Parse(strings.TrimSpace(src))
	if err != nil {
		return nil, out.Errorf("og:image is not a URL")
	}
	u := page.ResolveReference(ref)
	body, ctype, cut, err := f.get(ctx, u, blueskyImageSize)
	if err != nil {
		return nil, err
	}
	if cut {
		return nil, out.Errorf("the image is over %d bytes", blueskyImageSize)
	}
	mt, _, _ := mime.ParseMediaType(ctype)
	typ := http.DetectContentType(body)
	if !strings.HasPrefix(mt, "image/") || !imageTypes[typ] {
		return nil, out.Errorf("og:image is not a JPEG, PNG, GIF or WebP image")
	}
	return &image{Path: u.Redacted(), Type: typ, Data: body}, nil
}

func capRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// Caps of the head scan, so a hostile page costs linear time.
const (
	maxHeadTags = 4096    // tags read before the scan stops
	maxTagBytes = 8 << 10 // a longer tag is skipped
)

// scanHead reads the <meta> tags and the <title> of an HTML head, without
// running anything: it stops at <body> or </head>, skips comments, scripts
// and styles, and keeps the first og:title, og:description, og:image and
// title it meets. A tag ends at its first '>'. Every search moves forward
// only, so the scan is linear in the page; it reads at most maxHeadTags
// tags and skips a tag longer than maxTagBytes.
func scanHead(b []byte) map[string]string {
	m := map[string]string{}
	s := string(b)
	lower := asciiLower(b)
	tags := 0
	for i := 0; i < len(s) && tags < maxHeadTags; {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			break
		}
		i += lt
		if strings.HasPrefix(s[i:], "<!--") {
			end := strings.Index(s[i:], "-->")
			if end < 0 {
				break
			}
			i += end + 3
			continue
		}
		gt := strings.IndexByte(s[i:], '>')
		if gt < 0 {
			break // no tag after this one can close
		}
		tags++
		if gt+1 > maxTagBytes {
			i += gt + 1
			continue
		}
		name, attrs := readTag(s[i : i+gt+1])
		if name == "" {
			i++
			continue
		}
		i += gt + 1
		switch name {
		case "body", "/head":
			return m
		case "script", "style", "title":
			end := strings.Index(lower[i:], "</"+name)
			if end < 0 {
				return m
			}
			if name == "title" && m["title"] == "" {
				m["title"] = html.UnescapeString(s[i : i+end])
			}
			i += end
		case "meta":
			key := strings.ToLower(attrs["property"])
			if key == "" {
				key = strings.ToLower(attrs["name"])
			}
			switch key {
			case "og:title", "og:description", "og:image":
				if m[key] == "" {
					m[key] = attrs["content"]
				}
			}
		}
	}
	return m
}

// asciiLower lower-cases A to Z only, so every byte keeps its offset.
func asciiLower(b []byte) string {
	l := make([]byte, len(b))
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		l[i] = c
	}
	return string(l)
}

// readTag parses one whole tag, "<name attr=value ...>", ending at its
// only '>'. It returns the lower-case name and the attributes with
// entities decoded; an empty name when it is not a tag.
func readTag(t string) (string, map[string]string) {
	if len(t) < 3 || t[0] != '<' || t[len(t)-1] != '>' {
		return "", nil
	}
	s := t[:len(t)-1]
	j := 1
	for j < len(s) && (isNameByte(s[j]) || s[j] == '/' && j == 1) {
		j++
	}
	if j == 1 {
		return "", nil
	}
	name := strings.ToLower(s[1:j])
	attrs := map[string]string{}
	space := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }
	for j < len(s) {
		for j < len(s) && (space(s[j]) || s[j] == '/') {
			j++
		}
		k := j
		for k < len(s) && !space(s[k]) && s[k] != '/' && s[k] != '=' {
			k++
		}
		key := strings.ToLower(s[j:k])
		j = k
		for j < len(s) && space(s[j]) {
			j++
		}
		val := ""
		if j < len(s) && s[j] == '=' {
			j++
			for j < len(s) && space(s[j]) {
				j++
			}
			if j < len(s) && (s[j] == '"' || s[j] == '\'') {
				e := strings.IndexByte(s[j+1:], s[j])
				if e < 0 {
					return name, attrs // an unclosed quote ends the tag
				}
				val = s[j+1 : j+1+e]
				j += e + 2
			} else {
				k := j
				for k < len(s) && !space(s[k]) {
					k++
				}
				val = s[j:k]
				j = k
			}
		}
		if key != "" {
			if _, seen := attrs[key]; !seen {
				attrs[key] = html.UnescapeString(val)
			}
		}
	}
	return name, attrs
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == ':'
}

// CardLink is the link a Bluesky post of c to d would get a card for, and
// why there is none when link is empty but note is not. Nothing is fetched.
func CardLink(d *store.Channel, c Content) (link, note string) {
	if d.Provider != store.Bluesky || c.NoCard || len(c.Media) > 0 {
		return "", ""
	}
	link = cardLink(postText(d, c))
	if link == "" {
		return "", ""
	}
	u, err := url.Parse(link)
	if err != nil {
		return "", "no link card: the link is not a URL"
	}
	if err := checkCardURL(u); err != nil {
		return "", "no link card: " + err.Error()
	}
	return link, ""
}

// bskyCard builds the card for the post text, or nil when the post gets
// none (--no-card, no link). An error means a card was due and failed;
// the post is still sent.
func bskyCard(ctx context.Context, d *store.Channel, c Content, text string) (*card, error) {
	if c.NoCard {
		return nil, nil
	}
	link := cardLink(text)
	if link == "" {
		return nil, nil
	}
	cd, err := cardFetch.fetch(ctx, link)
	if err != nil {
		if errors.Is(err, errCardAddress) {
			return nil, errCardAddress
		}
		return nil, out.Errorf("%s", cardReason(err))
	}
	return cd, nil
}

// cardReason is a short reason for a failed card, without the server's
// text or the full URL.
func cardReason(err error) string {
	var ue *url.Error
	switch {
	case errors.Is(err, errCardAddress):
		return errCardAddress.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "the page took longer than 10 seconds"
	case errors.As(err, &ue):
		if errors.Is(ue.Err, errCardAddress) {
			return errCardAddress.Error()
		}
		return "the page could not be fetched: " + Redact(ue.Err.Error())
	}
	return err.Error()
}
