package dest

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseFixture(t *testing.T, name string) ([]WebFeedItem, bool) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "webfeed", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	items, more, err := ParseWebFeed(f)
	if err != nil {
		t.Fatal(err)
	}
	return items, more
}

// RSS 2.0 (https://www.rssboard.org/rss-specification): the guid is the
// key, a permalink guid stands for a missing link, isPermaLink="false"
// does not, an element of another namespace with the same local name is
// not RSS's own, an http link is skipped, and an item with neither guid
// nor link is skipped.
func TestParseRSS2(t *testing.T) {
	items, more := parseFixture(t, "rss2.xml")
	if more {
		t.Fatal("more is set for 6 items")
	}
	want := []WebFeedItem{
		{Key: "https://liftoff.example/2003/06/03.html#item573", Title: "Star City & the \u201cnew\u201d crew", Link: "https://liftoff.example/news/2003/06/03.html"},
		{Key: "liftoff-572", Title: "A guid that is no permalink", Link: "https://liftoff.example/news/2003/05/30.html"},
		{Key: "https://liftoff.example/2003/05/27.html", Title: "Only a permalink guid", Link: "https://liftoff.example/2003/05/27.html"},
		{Key: "https://liftoff.example/news/2003/05/20.html", Title: "No guid, the link is the key", Link: "https://liftoff.example/news/2003/05/20.html"},
		{Key: "liftoff-570", Title: "An http link", Skip: "the item's link is not https"},
		{Title: "Neither guid nor link", Skip: "the item has no id and no link"},
	}
	if len(items) != len(want) {
		t.Fatalf("got %d items: %+v", len(items), items)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("item %d:\n got %+v\nwant %+v", i, items[i], want[i])
		}
	}
}

// Atom (RFC 4287): atom:id is the key; the link is rel="alternate", which
// a link without rel is (section 4.2.7.2); an html title is made plain
// (section 3.1.1.2), and so is an xhtml one (section 3.1.1.3); an entry with
// no alternate link is skipped.
func TestParseAtom(t *testing.T) {
	items, _ := parseFixture(t, "atom.xml")
	want := []WebFeedItem{
		{Key: "urn:uuid:1225c695-cfb8-4ebb-aaaa-80da344efa6a", Title: "Atom-Powered Robots Run Amok", Link: "https://example.org/2003/12/13/atom03"},
		{Key: "tag:example.org,2003:3.2397", Title: "Less than obvious", Link: "https://example.org/2003/12/14/two"},
		{Key: "tag:example.org,2003:3.2398", Title: "An xhtml title", Skip: "the item has no link"},
	}
	if len(items) != len(want) {
		t.Fatalf("got %d items: %+v", len(items), items)
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("item %d:\n got %+v\nwant %+v", i, items[i], want[i])
		}
	}
}

// A document type declaration is refused before anything it declares is
// read, so no external or internal entity is ever expanded; an entity XML
// does not define is an error.
func TestParseRefusesDTDAndEntities(t *testing.T) {
	for name, doc := range map[string]string{
		"external entity": `<?xml version="1.0"?><!DOCTYPE rss [<!ENTITY x SYSTEM "file:///etc/passwd">]><rss><channel><item><title>&x;</title><link>https://a.example/</link></item></channel></rss>`,
		"billion laughs":  `<?xml version="1.0"?><!DOCTYPE rss [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;&a;">]><rss><channel><item><title>&b;</title></item></channel></rss>`,
		"bare doctype":    `<!DOCTYPE rss><rss><channel></channel></rss>`,
		"unknown entity":  `<rss><channel><item><title>&nbsp;</title><link>https://a.example/</link></item></channel></rss>`,
	} {
		t.Run(name, func(t *testing.T) {
			items, _, err := ParseWebFeed(strings.NewReader(doc))
			if err == nil {
				t.Fatalf("parsed: %+v", items)
			}
			if strings.Contains(err.Error(), "passwd") || strings.Contains(err.Error(), "aaaa") {
				t.Fatalf("the error holds what an entity named: %v", err)
			}
		})
	}
}

func TestParseRefusesWhatIsNoFeed(t *testing.T) {
	for name, doc := range map[string]string{
		"html":           `<html><body>hi</body></html>`,
		"atom outside":   `<feed><entry><id>x</id></entry></feed>`, // no Atom namespace
		"empty":          ``,
		"not xml":        `{"items": []}`,
		"latin-1":        `<?xml version="1.0" encoding="ISO-8859-1"?><rss><channel></channel></rss>`,
		"too deep":       `<rss>` + strings.Repeat("<x>", webFeedDepth+1) + strings.Repeat("</x>", webFeedDepth+1) + `</rss>`,
		"cut in an item": `<rss><channel><item><title>half`,
	} {
		t.Run(name, func(t *testing.T) {
			if items, _, err := ParseWebFeed(strings.NewReader(doc)); err == nil {
				t.Fatalf("parsed: %+v", items)
			}
		})
	}
}

// At most WebFeedItems items are read, the first in the feed's order, and
// more says there were others.
func TestParseCapsItems(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<rss><channel>`)
	for i := range WebFeedItems + 10 {
		fmt.Fprintf(&b, `<item><title>t%d</title><link>https://a.example/%d</link></item>`, i, i)
	}
	b.WriteString(`</channel></rss>`)
	items, more, err := ParseWebFeed(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != WebFeedItems || !more || items[0].Title != "t0" || items[WebFeedItems-1].Title != fmt.Sprintf("t%d", WebFeedItems-1) {
		t.Fatalf("got %d items, more %v", len(items), more)
	}
}

// Fields are cleaned and capped: control and reordering characters out, a
// title cut at 300 characters, a key at 1024 bytes, a link over 2048 bytes
// skipped.
func TestParseCleansAndCapsFields(t *testing.T) {
	long := "https://a.example/" + strings.Repeat("p", 2100)
	doc := `<rss><channel>
<item><title>bad&#x202E;title&#x200F;[31m` + strings.Repeat("x", 400) + `</title><link>https://a.example/1</link><guid>` + strings.Repeat("g", 2000) + `</guid></item>
<item><title>long link</title><link>` + long + `</link></item>
</channel></rss>`
	items, _, err := ParseWebFeed(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if got := items[0].Title; strings.ContainsAny(got, "\u202e\u200f") || len([]rune(got)) != webFeedTitleChars || !strings.HasPrefix(got, "badtitle[31m") {
		t.Fatalf("title %q", got)
	}
	if !strings.HasPrefix(items[0].Key, "sha256:") || len(items[0].Key) > webFeedIDBytes {
		t.Fatalf("key of %d bytes", len(items[0].Key))
	}
	if items[1].Skip == "" || items[1].Link != "" {
		t.Fatalf("long link kept: %+v", items[1])
	}
}

func TestCheckWebFeedURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://blog.example/feed.xml":                     true,
		"http://blog.example/feed.xml":                      false,
		"https://user:pw@blog.example/feed":                 false,
		"https://127.0.0.1/feed":                            false,
		"https://[::1]/feed":                                false,
		"https://10.0.0.1/feed":                             false,
		"file:///etc/passwd":                                false,
		"https:///nohost":                                   false,
		"https://blog.example/a b":                          false,
		"https://blog.example/" + strings.Repeat("a", 2100): false,
	} {
		if err := CheckWebFeedURL(raw); (err == nil) != ok {
			t.Errorf("%.60s: err %v, want ok %v", raw, err, ok)
		}
	}
}

func rssPage(body string, hdr map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		for k, v := range hdr {
			w.Header().Set(k, v)
		}
		_, _ = w.Write([]byte(body))
	}
}

const oneItem = `<rss><channel><item><title>one</title><link>https://a.example/1</link></item></channel></rss>`

// The validators the server gave are sent back as If-None-Match and
// If-Modified-Since; a 304 reads as not modified and keeps them.
func TestFetchWebFeedSendsValidators(t *testing.T) {
	var gotINM, gotIMS []string
	s := newSite(t, map[string]http.HandlerFunc{
		"/feed": func(w http.ResponseWriter, r *http.Request) {
			gotINM = append(gotINM, r.Header.Get("If-None-Match"))
			gotIMS = append(gotIMS, r.Header.Get("If-Modified-Since"))
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			rssPage(oneItem, map[string]string{"ETag": `"v1"`, "Last-Modified": "Wed, 21 Oct 2015 07:28:00 GMT"})(w, r)
		},
	})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	f, err := FetchWebFeed(context.Background(), s.base+"/feed", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if f.NotModified || len(f.Items) != 1 || f.ETag != `"v1"` || f.LastModified != "Wed, 21 Oct 2015 07:28:00 GMT" {
		t.Fatalf("first fetch %+v", f)
	}
	f, err = FetchWebFeed(context.Background(), s.base+"/feed", f.ETag, f.LastModified)
	if err != nil {
		t.Fatal(err)
	}
	if !f.NotModified || len(f.Items) != 0 || f.ETag != `"v1"` || f.LastModified == "" {
		t.Fatalf("second fetch %+v", f)
	}
	if gotINM[0] != "" || gotIMS[0] != "" || gotINM[1] != `"v1"` || gotIMS[1] != "Wed, 21 Oct 2015 07:28:00 GMT" {
		t.Fatalf("validators sent: %q %q", gotINM, gotIMS)
	}
}

// A validator that is not one line of printable ASCII is not kept, so it
// is never sent back.
func TestFetchWebFeedDropsBadValidators(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{"/feed": rssPage(oneItem, map[string]string{"ETag": "\"v1\u00e9\""})})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	f, err := FetchWebFeed(context.Background(), s.base+"/feed", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if f.ETag != "" {
		t.Fatalf("etag kept: %q", f.ETag)
	}
}

// A feed larger than the cap is refused whole, not parsed in part.
func TestFetchWebFeedRefusesOversize(t *testing.T) {
	big := `<rss><channel>` + strings.Repeat(`<item><title>t</title><link>https://a.example/1</link></item>`, webFeedBytes/50) + `</channel></rss>`
	s := newSite(t, map[string]http.HandlerFunc{"/feed": rssPage(big, nil)})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	_, err := FetchWebFeed(context.Background(), s.base+"/feed", "", "")
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err %v", err)
	}
}

// The fetch keeps the link card's address rule: a name that resolves to
// an inside address is refused at dial time, and nothing is fetched.
func TestFetchWebFeedRefusesInsideAddress(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{"/feed": rssPage(oneItem, nil)})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, true)
	_, err := FetchWebFeed(context.Background(), s.base+"/feed", "", "")
	if err == nil || !strings.Contains(err.Error(), "not public") {
		t.Fatalf("err %v", err)
	}
	if s.count() != 0 {
		t.Fatal("the feed was fetched")
	}
	if publicAddr(netip.MustParseAddr("192.168.1.1")) {
		t.Fatal("a private address counts as public")
	}
}

func TestFetchWebFeedNon200(t *testing.T) {
	s := newSite(t, map[string]http.HandlerFunc{})
	useFetcher(t, s, fakeDNS{"example.com": {loopback}}, false)
	_, err := FetchWebFeed(context.Background(), s.base+"/feed", "", "")
	if err == nil || !strings.Contains(err.Error(), "answered 404") {
		t.Fatalf("err %v", err)
	}
}

// A feed title is the site's text: it may not mention an account or carry
// a link of its own. In the post body (title, line break, item link) the
// only facet is the item's link, and the link card is built for it.
func TestFeedTitleMakesNoMentionOrLink(t *testing.T) {
	doc := `<rss><channel><item><title>@alice.bsky.social and @bob@mastodon.social, see https://evil.example/x or http://evil.example/y</title><link>https://blog.example/a</link></item></channel></rss>`
	items, _, err := ParseWebFeed(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	it := items[0]
	body := it.Title + "\n" + it.Link
	fs := bskyFacets(body, func(string) (string, error) { return "did:plc:someone", nil })
	if len(fs) != 1 || fs[0].Features[0]["uri"] != "https://blog.example/a" {
		t.Fatalf("facets %+v for %q", fs, body)
	}
	if got := cardLink(body); got != "https://blog.example/a" {
		t.Fatalf("card link %q", got)
	}
	if strings.Contains(it.Title, "@") || strings.Contains(it.Title, "://") {
		t.Fatalf("title %q", it.Title)
	}
}

// Items are kept newest first by their date, whatever the feed's order,
// so a feed listed oldest first still gives its newest items.
func TestParseSortsByDate(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<rss><channel>`)
	for i := 1; i <= WebFeedItems+1; i++ { // oldest first
		fmt.Fprintf(&b, `<item><title>t%d</title><link>https://a.example/%d</link><pubDate>Mon, 02 Jan 2006 15:%02d:00 +0000</pubDate></item>`, i, i, i)
	}
	b.WriteString(`</channel></rss>`)
	items, more, err := ParseWebFeed(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if !more || len(items) != WebFeedItems || items[0].Title != fmt.Sprintf("t%d", WebFeedItems+1) || items[WebFeedItems-1].Title != "t2" {
		t.Fatalf("more %v, first %q, last %q", more, items[0].Title, items[len(items)-1].Title)
	}
	atom := `<feed xmlns="http://www.w3.org/2005/Atom">
<entry><id>a</id><title>old</title><link href="https://a.example/a"/><updated>2020-01-01T00:00:00Z</updated></entry>
<entry><id>b</id><title>new</title><link href="https://a.example/b"/><published>2021-01-01T00:00:00Z</published><updated>2021-01-02T00:00:00Z</updated></entry>
</feed>`
	items, _, err = ParseWebFeed(strings.NewReader(atom))
	if err != nil || items[0].Title != "new" {
		t.Fatalf("atom %+v %v", items, err)
	}
	// one item without a date: the feed's order stands
	undated := `<rss><channel><item><title>x</title><link>https://a.example/x</link></item><item><title>y</title><link>https://a.example/y</link><pubDate>Mon, 02 Jan 2006 15:04:05 +0000</pubDate></item></channel></rss>`
	items, _, _ = ParseWebFeed(strings.NewReader(undated))
	if items[0].Title != "x" {
		t.Fatalf("undated order %+v", items)
	}
}

// Two keys longer than the cap that differ only past it are two items.
func TestLongKeysAreHashedWhole(t *testing.T) {
	long := strings.Repeat("g", 2000)
	doc := `<rss><channel><item><title>a</title><link>https://a.example/1</link><guid>` + long + `1</guid></item><item><title>b</title><link>https://a.example/2</link><guid>` + long + `2</guid></item></channel></rss>`
	items, _, err := ParseWebFeed(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if items[0].Key == items[1].Key || len(items[0].Key) > webFeedIDBytes {
		t.Fatalf("keys %q %q", items[0].Key[:20], items[1].Key[:20])
	}
}
