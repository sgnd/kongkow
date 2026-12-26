package dest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/sgnd/kongkow/internal/out"
)

// A web feed (RSS 2.0 or Atom) is fetched from an address a person or an
// agent gave, and written by whoever runs that site, so every rule here
// treats it as hostile. docs/design/posts-from-feed.md lists them. The
// fetch goes through the link card's fetcher: https only, public
// addresses checked at dial time, at most three redirects, no proxy, no
// cookies, ten seconds.
const (
	webFeedBytes      = 2 << 20 // a feed larger than this is refused
	WebFeedItems      = 50      // items read from one fetch, the newest
	webFeedTitleChars = 300
	webFeedLinkBytes  = 2048
	webFeedIDBytes    = 1024
	webFeedDepth      = 32   // elements nested deeper make the feed refused
	webFeedParsed     = 5000 // items parsed for the date sort; a 2 MiB feed holds fewer
	webFeedUserAgent  = "Kongkow feed reader"
	atomNS            = "http://www.w3.org/2005/Atom"
)

// WebFeedItem is one item of a feed. Key says which item it is: the RSS
// guid or the Atom id, else its link; empty when it has neither. Skip says
// why the item gives no post; empty when it gives one.
type WebFeedItem struct {
	Key   string
	Title string
	Link  string
	Skip  string
}

// WebFeed is one fetch of a feed. NotModified: the server answered 304
// to the validators sent, and Items is empty. More: the feed held more
// than WebFeedItems items and only the first were read.
type WebFeed struct {
	NotModified  bool
	Items        []WebFeedItem
	More         bool
	ETag         string
	LastModified string
}

// CheckWebFeedURL refuses an address a feed may not be read from: only
// https, a host, no user name or password, no address outside the public
// internet written as a number, at most 2048 bytes.
func CheckWebFeedURL(raw string) error {
	if len(raw) > webFeedLinkBytes || strings.ContainsFunc(raw, unicode.IsSpace) || cleanFeedText(raw, true) != raw {
		return out.Errorf("the feed address is longer than %d bytes or holds a space or a control character", webFeedLinkBytes)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return out.Errorf("the feed address is not a URL")
	}
	if err := checkCardURL(u); err != nil {
		if errors.Is(err, errCardAddress) {
			return out.Errorf("the feed address points to an address that is not public")
		}
		return out.Errorf("the feed address must be https with a host and no user name")
	}
	return nil
}

// FetchWebFeed reads the feed at raw. etag and lastModified are the
// validators of the last fetch, sent as If-None-Match and
// If-Modified-Since so an unchanged feed costs the server a 304.
func FetchWebFeed(ctx context.Context, raw, etag, lastModified string) (*WebFeed, error) {
	if err := CheckWebFeedURL(raw); err != nil {
		return nil, err
	}
	u, _ := url.Parse(raw) // CheckWebFeedURL parsed it
	ctx, cancel := context.WithTimeout(ctx, cardTimeout)
	defer cancel()
	hdr := http.Header{
		"User-Agent": {webFeedUserAgent},
		"Accept":     {"application/rss+xml, application/atom+xml, application/xml;q=0.9, text/xml;q=0.8"},
	}
	if etag != "" {
		hdr.Set("If-None-Match", etag)
	}
	if lastModified != "" {
		hdr.Set("If-Modified-Since", lastModified)
	}
	r, err := cardFetch.do(ctx, u, webFeedBytes, hdr)
	if err != nil {
		return nil, out.Errorf("%s", feedReason(err))
	}
	f := &WebFeed{ETag: validator(r.Header.Get("ETag")), LastModified: validator(r.Header.Get("Last-Modified"))}
	switch r.Status {
	case http.StatusNotModified:
		f.NotModified = true
		if f.ETag == "" {
			f.ETag = etag
		}
		if f.LastModified == "" {
			f.LastModified = lastModified
		}
		return f, nil
	case http.StatusOK:
	default:
		return nil, out.Errorf("the feed answered %d", r.Status)
	}
	if r.Cut {
		return nil, out.Errorf("the feed is larger than %d bytes", webFeedBytes)
	}
	f.Items, f.More, err = ParseWebFeed(bytes.NewReader(r.Body))
	if err != nil {
		return nil, err
	}
	return f, nil
}

// validator keeps an ETag or Last-Modified value that is one short line
// of printable ASCII, so it can be sent back as it came; else "".
func validator(v string) string {
	if len(v) > 256 {
		return ""
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return ""
		}
	}
	return v
}

// feedReason is a short reason for a failed fetch, without the server's
// text.
func feedReason(err error) string {
	r := cardReason(err)
	return strings.Replace(r, "the page", "the feed", 1)
}

// xmlText is an element read for its text, with its name so the parser
// can tell RSS's own <title> from another namespace's.
type xmlText struct {
	XMLName     xml.Name
	Text        string `xml:",chardata"`
	IsPermaLink string `xml:"isPermaLink,attr"`
}

type rssItem struct {
	Titles []xmlText `xml:"title"`
	Links  []xmlText `xml:"link"`
	GUIDs  []xmlText `xml:"guid"`
	Dates  []xmlText `xml:"pubDate"`
}

type atomText struct {
	Type  string `xml:"type,attr"`
	Text  string `xml:",chardata"`
	Inner string `xml:",innerxml"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
}

type atomEntry struct {
	ID        string     `xml:"http://www.w3.org/2005/Atom id"`
	Title     atomText   `xml:"http://www.w3.org/2005/Atom title"`
	Links     []atomLink `xml:"http://www.w3.org/2005/Atom link"`
	Updated   string     `xml:"http://www.w3.org/2005/Atom updated"`
	Published string     `xml:"http://www.w3.org/2005/Atom published"`
}

// ParseWebFeed reads an RSS 2.0 or Atom feed strictly: a document type
// declaration (and so any entity it declares) is refused, an entity other
// than XML's five is an error, the text must be UTF-8, and elements nest at
// most webFeedDepth deep. When every item has a date the items are sorted
// newest first (a feed may list the oldest first); else the feed's order
// stands. The first WebFeedItems are kept; more says the feed held more.
func ParseWebFeed(r io.Reader) (items []WebFeedItem, more bool, err error) {
	d := xml.NewDecoder(r)
	d.Strict = true
	// Entity stays nil: only &lt; &gt; &amp; &apos; &quot; and character
	// references. CharsetReader stays nil: a feed in another encoding is
	// refused rather than guessed.
	kind := ""
	depth := 0
	items = []WebFeedItem{}
	var dates []time.Time
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, out.Errorf("the feed is not well-formed XML in UTF-8")
		}
		switch t := tok.(type) {
		case xml.Directive:
			return nil, false, out.Errorf("the feed has a document type declaration; Kongkow reads none")
		case xml.EndElement:
			depth--
		case xml.StartElement:
			depth++
			if depth > webFeedDepth {
				return nil, false, out.Errorf("the feed nests elements more than %d deep", webFeedDepth)
			}
			if kind == "" {
				switch {
				case t.Name.Local == "rss" && t.Name.Space == "":
					kind = "rss"
				case t.Name.Local == "feed" && t.Name.Space == atomNS:
					kind = "atom"
				default:
					return nil, false, out.Errorf("the address is not an RSS 2.0 or Atom feed")
				}
				continue
			}
			var it WebFeedItem
			switch {
			case kind == "rss" && t.Name.Local == "item" && t.Name.Space == "":
				var ri rssItem
				if err := d.DecodeElement(&ri, &t); err != nil {
					return nil, false, out.Errorf("the feed is not well-formed XML in UTF-8")
				}
				it = rssToItem(ri)
				dates = append(dates, rssDate(ri))
			case kind == "atom" && t.Name.Local == "entry" && t.Name.Space == atomNS:
				var ae atomEntry
				if err := d.DecodeElement(&ae, &t); err != nil {
					return nil, false, out.Errorf("the feed is not well-formed XML in UTF-8")
				}
				it = atomToItem(ae)
				dates = append(dates, atomDate(ae))
			default:
				continue
			}
			depth-- // DecodeElement read the end of the element
			if len(items) == webFeedParsed {
				return newest(items, dates), true, nil
			}
			items = append(items, it)
		}
	}
	if kind == "" {
		return nil, false, out.Errorf("the address is not an RSS 2.0 or Atom feed")
	}
	more = len(items) > WebFeedItems
	return newest(items, dates), more, nil
}

// newest is the first WebFeedItems of items, newest first by dates when
// every item has one, else in the feed's order.
func newest(items []WebFeedItem, dates []time.Time) []WebFeedItem {
	if !slices.ContainsFunc(dates, time.Time.IsZero) {
		idx := make([]int, len(items))
		for i := range idx {
			idx[i] = i
		}
		slices.SortStableFunc(idx, func(a, b int) int { return dates[b].Compare(dates[a]) })
		sorted := make([]WebFeedItem, len(items))
		for i, j := range idx {
			sorted[i] = items[j]
		}
		items = sorted
	}
	if len(items) > WebFeedItems {
		items = items[:WebFeedItems]
	}
	return items
}

// rssDates are the forms of RFC 822 dates feeds use for pubDate.
var rssDates = []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822,
	"Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", "2 Jan 2006 15:04:05 -0700", "Mon, 02 Jan 2006 15:04 -0700"}

func rssDate(ri rssItem) time.Time {
	d, _ := own(ri.Dates)
	v := strings.TrimSpace(d.Text)
	for _, f := range rssDates {
		if t, err := time.Parse(f, v); err == nil {
			return t
		}
	}
	return time.Time{}
}

// atomDate is atom:updated, which every entry has (RFC 4287, 4.1.2), else
// atom:published.
func atomDate(ae atomEntry) time.Time {
	for _, v := range []string{ae.Updated, ae.Published} {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(v)); err == nil {
			return t
		}
	}
	return time.Time{}
}

// inert keeps a feed title from acting in a post: "@" becomes the
// full-width "＠" and "://" becomes "：//", so the title mentions no account
// and holds no link a network would turn into a mention, a link or a card.
// The item's link, after the title, is the only link of the post.
func inert(s string) string {
	return strings.NewReplacer("@", "\uff20", "://", "\uff1a//").Replace(s)
}

// own is the text of the first element of list in no namespace.
func own(list []xmlText) (xmlText, bool) {
	for _, e := range list {
		if e.XMLName.Space == "" {
			return e, true
		}
	}
	return xmlText{}, false
}

// rssToItem reads an RSS 2.0 item (https://www.rssboard.org/rss-specification):
// the guid is its key, else its link; a guid that is a permalink (the
// default) stands for a missing link.
func rssToItem(ri rssItem) WebFeedItem {
	var it WebFeedItem
	title, _ := own(ri.Titles)
	link, _ := own(ri.Links)
	guid, hasGUID := own(ri.GUIDs)
	it.Title = title.Text
	it.Link = strings.TrimSpace(link.Text)
	if hasGUID {
		it.Key = strings.TrimSpace(guid.Text)
		if it.Link == "" && !strings.EqualFold(strings.TrimSpace(guid.IsPermaLink), "false") {
			it.Link = it.Key
		}
	}
	return finish(it)
}

// atomToItem reads an Atom entry (RFC 4287): atom:id is its key, else its
// link; the link is the one with rel "alternate", which a link without rel
// is (section 4.2.7.2).
func atomToItem(ae atomEntry) WebFeedItem {
	it := WebFeedItem{Key: strings.TrimSpace(ae.ID)}
	switch strings.TrimSpace(ae.Title.Type) {
	case "html":
		it.Title = plainFromHTML(ae.Title.Text)
	case "xhtml":
		it.Title = plainFromHTML(ae.Title.Inner)
	default:
		it.Title = ae.Title.Text
	}
	for _, l := range ae.Links {
		if rel := strings.TrimSpace(l.Rel); rel == "" || rel == "alternate" {
			it.Link = strings.TrimSpace(l.Href)
			break
		}
	}
	return finish(it)
}

// finish cleans and caps an item's fields and says why it gives no post:
// no link, a link that is not https, or one too long. A key longer than
// webFeedIDBytes is replaced by the digest of all of it.
func finish(it WebFeedItem) WebFeedItem {
	if it.Key == "" {
		it.Key = it.Link
	}
	if len(it.Key) > webFeedIDBytes {
		h := sha256.Sum256([]byte(it.Key))
		it.Key = "sha256:" + hex.EncodeToString(h[:])
	}
	it.Title = capRunes(inert(cleanFeedText(it.Title, true)), webFeedTitleChars)
	switch {
	case it.Key == "":
		it.Skip = "the item has no id and no link"
	case it.Link == "":
		it.Skip = "the item has no link"
	case len(it.Link) > webFeedLinkBytes:
		it.Link, it.Skip = "", "the item's link is longer than 2048 bytes"
	case httpsOnly(it.Link) == "":
		it.Link, it.Skip = "", "the item's link is not https"
	}
	return it
}
