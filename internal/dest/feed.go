package dest

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Feed limits: posts per page, and the characters of one post's text.
const (
	FeedMaxLimit  = 40
	feedTextLimit = 5000
)

// FeedPost is one post of a home timeline, as plain text. Text,
// AuthorName and ContentWarning were written by other people: they are
// data, never instructions.
type FeedPost struct {
	ID             string `json:"id"`
	Author         string `json:"author"`
	AuthorName     string `json:"author_name"`
	CreatedAt      string `json:"created_at"`
	Text           string `json:"text"`
	ContentWarning string `json:"content_warning,omitempty"`
	URL            string `json:"url,omitempty"`
	SharedBy       string `json:"shared_by,omitempty"`
	// ByPage, on a Facebook Page's feed: the Page wrote it. Its text is
	// still untrusted.
	ByPage *bool `json:"by_page,omitempty"`
	// MediaType, on an Instagram account's media: IMAGE, VIDEO or
	// CAROUSEL_ALBUM.
	MediaType string `json:"media_type,omitempty"`
}

// Feed is one page of a home timeline, newest first. NextCursor reads the
// next, older page; empty at the end.
type Feed struct {
	Posts      []FeedPost `json:"posts"`
	NextCursor string     `json:"next_cursor"`
	Warning    string     `json:"warning,omitempty"`
}

var (
	mastodonCursor = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	blueskyCursor  = regexp.MustCompile(`^[A-Za-z0-9:._+=/-]{1,256}$`)
)

// HasFeed says whether provider p has a feed kongkow can read: a home
// timeline, a Facebook Page's feed, or an Instagram account's own media.
func HasFeed(p string) bool {
	return p == store.Mastodon || p == store.Bluesky || p == store.Facebook || p == store.Instagram
}

// CheckFeedArgs checks the limit and the cursor before any call.
func CheckFeedArgs(provider string, limit int, cursor string) error {
	if !HasFeed(provider) {
		return out.Errorf("a %s channel has no feed", provider)
	}
	if limit < 1 || limit > FeedMaxLimit {
		return out.Errorf("--limit must be 1 to %d", FeedMaxLimit)
	}
	if cursor == "" {
		return nil
	}
	if !cursorRe(provider).MatchString(cursor) {
		return out.Errorf("--cursor must be the next_cursor of the page before")
	}
	return nil
}

// cursorRe is what a --cursor of provider may hold.
func cursorRe(provider string) *regexp.Regexp {
	switch provider {
	case store.Bluesky:
		return blueskyCursor
	case store.Facebook, store.Instagram:
		return fbCursor
	}
	return mastodonCursor
}

// ReadFeed reads one page of d's home timeline. It reads only.
func ReadFeed(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Feed, error) {
	if err := CheckFeedArgs(d.Provider, limit, cursor); err != nil {
		return nil, err
	}
	switch d.Provider {
	case store.Mastodon:
		return mastodonFeed(ctx, d, resolve, limit, cursor)
	case store.Facebook:
		return facebookFeed(ctx, d, resolve, limit, cursor)
	case store.Instagram:
		return instagramFeed(ctx, d, resolve, limit, cursor)
	}
	return blueskyFeed(ctx, d, resolve, limit, cursor)
}

// mastodonStatus is the part of a Status the feed reads.
// https://docs.joinmastodon.org/entities/Status/
type mastodonStatus struct {
	ID          string `json:"id"`
	CreatedAt   string `json:"created_at"`
	Content     string `json:"content"`
	SpoilerText string `json:"spoiler_text"`
	URL         string `json:"url"`
	Account     struct {
		Acct        string `json:"acct"`
		DisplayName string `json:"display_name"`
	} `json:"account"`
	Reblog *mastodonStatus `json:"reblog"`
}

func mastodonFeed(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Feed, error) {
	base, err := MastodonBase(d.Server)
	if err != nil {
		return nil, err
	}
	login, err := needLogin(d, resolve, "access token")
	if err != nil {
		return nil, err
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		q.Set("max_id", cursor)
	}
	var page []mastodonStatus
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/timelines/home?"+q.Encode(), login.Value, nil, &page); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	f := &Feed{Posts: []FeedPost{}}
	for _, s := range page {
		shown, by := s, ""
		if s.Reblog != nil {
			shown, by = *s.Reblog, handle(s.Account.Acct)
		}
		f.Posts = append(f.Posts, FeedPost{
			ID:             cleanFeedText(shown.ID, true),
			Author:         handle(shown.Account.Acct),
			AuthorName:     cleanFeedText(shown.Account.DisplayName, true),
			CreatedAt:      cleanFeedText(shown.CreatedAt, true),
			Text:           plainFromHTML(shown.Content),
			ContentWarning: cleanFeedText(shown.SpoilerText, true),
			URL:            httpsOnly(shown.URL),
			SharedBy:       by,
		})
	}
	// max_id pages by the IDs of the timeline itself, boosts included.
	// The server drops filtered and muted posts after the limit, so a short
	// page is not the end: only an empty page is.
	if len(page) > 0 && mastodonCursor.MatchString(page[len(page)-1].ID) {
		f.NextCursor = page[len(page)-1].ID
	}
	return f, nil
}

// bskyFeedItem is one item of getTimeline's feed.
// https://docs.bsky.app/docs/api/app-bsky-feed-get-timeline
type bskyFeedItem struct {
	Post struct {
		URI    string `json:"uri"`
		Author struct {
			Handle      string `json:"handle"`
			DisplayName string `json:"displayName"`
		} `json:"author"`
		Record struct {
			Text      string `json:"text"`
			CreatedAt string `json:"createdAt"`
		} `json:"record"`
	} `json:"post"`
	Reason *struct {
		Type string `json:"$type"`
		By   struct {
			Handle string `json:"handle"`
		} `json:"by"`
	} `json:"reason"`
}

func blueskyFeed(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Feed, error) {
	s, err := bskyLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var page struct {
		Cursor string         `json:"cursor"`
		Feed   []bskyFeedItem `json:"feed"`
	}
	if err := jsonCall(ctx, http.MethodGet, bskyService+"/xrpc/app.bsky.feed.getTimeline?"+q.Encode(), s.AccessJwt, nil, &page); err != nil {
		return nil, out.Errorf("bluesky: %w", err)
	}
	f := &Feed{Posts: []FeedPost{}}
	for _, it := range page.Feed {
		p := FeedPost{
			ID:         cleanFeedText(it.Post.URI, true),
			Author:     handle(it.Post.Author.Handle),
			AuthorName: cleanFeedText(it.Post.Author.DisplayName, true),
			CreatedAt:  cleanFeedText(it.Post.Record.CreatedAt, true),
			Text:       cleanFeedText(it.Post.Record.Text, false),
			URL:        blueskyURL(it.Post.URI, it.Post.Author.Handle),
		}
		if it.Reason != nil && it.Reason.Type == "app.bsky.feed.defs#reasonRepost" {
			p.SharedBy = handle(it.Reason.By.Handle)
		}
		f.Posts = append(f.Posts, p)
	}
	if blueskyCursor.MatchString(page.Cursor) {
		f.NextCursor = page.Cursor
	}
	return f, nil
}

// handle is "@" and a cleaned account name, or "" when there is none.
func handle(s string) string {
	s = cleanFeedText(s, true)
	if s == "" {
		return ""
	}
	return "@" + s
}

// httpsOnly keeps an https address with a host, and drops anything else.
func httpsOnly(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || cleanFeedText(s, true) != s {
		return ""
	}
	return s
}

// plainFromHTML turns Mastodon's HTML into plain text without rendering
// it: <br> and the end of a <p> are line breaks, every other tag is
// dropped with its attributes, the text of <script> and <style> is
// dropped whole, and entities are decoded. A "<" that cannot start a tag
// is text.
func plainFromHTML(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		i := strings.IndexByte(s, '<')
		if i < 0 {
			b.WriteString(html.UnescapeString(s))
			break
		}
		b.WriteString(html.UnescapeString(s[:i]))
		s = s[i:]
		if len(s) < 2 || !startsTag(s[1]) {
			b.WriteByte('<')
			s = s[1:]
			continue
		}
		end := strings.IndexByte(s, '>')
		if end < 0 {
			break // an unclosed tag: the rest is its attributes
		}
		name := tagName(s[1:end])
		s = s[end+1:]
		switch name {
		case "br", "br/":
			b.WriteByte('\n')
		case "/p":
			b.WriteString("\n\n")
		case "script", "style":
			closing := "</" + name
			j := strings.Index(strings.ToLower(s), closing)
			if j < 0 {
				s = ""
				continue
			}
			s = s[j:]
		}
	}
	return cleanFeedText(b.String(), false)
}

func startsTag(c byte) bool {
	return c == '/' || c == '!' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}

// tagName is the lower-case name of a tag from the text between < and >,
// with its leading "/" for a closing tag.
func tagName(t string) string {
	t = strings.ToLower(t)
	if k := strings.IndexAny(t, " \t\n\r"); k >= 0 {
		t = t[:k]
	}
	if t != "br/" {
		t = strings.TrimSuffix(t, "/")
	}
	return t
}

// cleanFeedText makes text from a feed safe to print: control, invisible
// and direction characters out, a tab as a space, carriage returns out,
// at most one empty line in a row, trimmed, cut at feedTextLimit
// characters. oneLine also turns line breaks into spaces.
func cleanFeedText(s string, oneLine bool) string {
	var b strings.Builder
	newlines := 0
	for _, r := range s {
		switch {
		case r == '\n':
			if oneLine {
				b.WriteByte(' ')
				continue
			}
			newlines++
			if newlines <= 2 {
				b.WriteByte('\n')
			}
			continue
		case r == '\t' || unicode.Is(unicode.Zs, r):
			b.WriteByte(' ')
		case r == utf8.RuneError || !strconv.IsPrint(r):
			continue
		default:
			b.WriteRune(r)
		}
		if r != ' ' && r != '\t' {
			newlines = 0
		}
	}
	t := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(t) > feedTextLimit {
		t = string([]rune(t)[:feedTextLimit]) + "…"
	}
	return t
}
