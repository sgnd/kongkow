package dest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// The check after a lost answer (docs/design/idempotent-publish.md, "The
// check after a lost answer"): before anything is sent again, Kongkow
// finds out whether the post is live, by its handle or by a lookup of the
// account's own posts. It only reads.

// Outcome is what a check found.
type Outcome string

const (
	// Found: the post is live; nothing is sent again.
	Found Outcome = "found"
	// AbsentByHandle: the handle proves the post is not live, or a repeat
	// with the same handle cannot make a second post.
	AbsentByHandle Outcome = "absent_by_handle"
	// AbsentByLookup: a complete read of the account's own posts holds no
	// post with the text; a text match can miss a post the network
	// changed, so only a person sends after it.
	AbsentByLookup Outcome = "absent_by_lookup"
	// Unclear: Kongkow cannot tell; a person looks and decides.
	Unclear Outcome = "unclear"
)

// Checked is the outcome of a check, with the live post when found and
// what Kongkow found or could not tell.
type Checked struct {
	Outcome  Outcome
	RemoteID string
	CID      string
	URL      string
	Path     string
	Why      out.Said
}

// The lookup's rules: the window around the tries, the settle time, and
// the pages one check reads. Kongkow's own choices, to be measured once
// per network on a test account before a release.
const (
	lookupBefore = 2 * time.Minute
	lookupAfter  = 10 * time.Minute
	lookupSettle = 2 * time.Minute
	lookupPages  = 3
	lookupLimit  = 40 // Mastodon's largest page; the Graph reads ask for as many
)

// Check finds out whether the send of part p of content c to d is live.
// It reads only. A read the network refuses is Unclear, with the refusal
// in Why; only a used-up call budget is an error.
func Check(ctx context.Context, d *store.Channel, c Content, p store.Part, resolve ResolveToken) (*Checked, error) {
	now := chainNow()
	text := postText(d, c)
	switch d.Provider {
	case store.File:
		return checkFile(d, c, p), nil
	case store.Bluesky:
		return checkBluesky(ctx, d, p, resolve), nil
	case store.Mastodon:
		if p.Key != "" && InWindow(d.Provider, p, now) {
			return &Checked{Outcome: AbsentByHandle, Why: "within the 55 minutes Kongkow counts on Mastodon keeping the key, the same key cannot make a second post"}, nil
		}
		return lookup(ctx, mastodonOwn(d, resolve), text, p, now)
	case store.Threads:
		if p.Ref != "" && InWindow(d.Provider, p, now) {
			return &Checked{Outcome: AbsentByHandle, Why: "the container is younger than 24 hours: publishing it again returns the post Meta already made"}, nil
		}
		return lookup(ctx, threadsOwn(d, resolve), text, p, now)
	case store.Instagram:
		return checkInstagram(ctx, d, text, p, now, resolve)
	case store.Facebook:
		return lookup(ctx, facebookOwn(d, resolve), text, p, now)
	case store.LinkedIn:
		return &Checked{Outcome: Unclear, Why: "LinkedIn gives Kongkow no read of your posts; look at your profile"}, nil
	case store.Telegram:
		return &Checked{Outcome: Unclear, Why: "the Telegram Bot API cannot read a chat's history; look at the chat"}, nil
	}
	return nil, out.Errorf("provider %s is not supported", out.Quote(d.Provider))
}

// checkFile reads the saved path: the same bytes are found, no file is
// absent, anything else (other bytes, a link, a path outside the folder)
// is unclear. Missing means absent only while nothing else moves files out
// of the folder.
func checkFile(d *store.Channel, c Content, p store.Part) *Checked {
	if p.Path == "" {
		return &Checked{Outcome: Unclear, Why: "the send kept no file path; look in the folder"}
	}
	if err := inFolder(strings.TrimSpace(d.Dir), p.Path); err != nil {
		return &Checked{Outcome: Unclear, Why: out.Sayf("the saved file is not in the folder of the channel: %v", err)}
	}
	fi, err := os.Lstat(p.Path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return &Checked{Outcome: AbsentByHandle, Why: "the saved file is not there"}
	case err != nil:
		return &Checked{Outcome: Unclear, Why: out.Sayf("could not read the saved file: %v", err)}
	case !fi.Mode().IsRegular():
		return &Checked{Outcome: Unclear, Why: "the saved path is not a plain file"}
	}
	f, err := os.Open(p.Path)
	if err != nil {
		return &Checked{Outcome: Unclear, Why: out.Sayf("could not read the saved file: %v", err)}
	}
	defer f.Close()
	want := fileBytes(c)
	got, err := io.ReadAll(io.LimitReader(f, int64(len(want))+1))
	if err != nil || !bytes.Equal(got, want) {
		return &Checked{Outcome: Unclear, Why: "the saved file holds other text"}
	}
	return &Checked{Outcome: Found, Path: p.Path, Why: "the file is there with the same text"}
}

// checkBluesky reads the record by its key (com.atproto.repo.getRecord):
// a record of this account is found, RecordNotFound is absent.
func checkBluesky(ctx context.Context, d *store.Channel, p store.Part, resolve ResolveToken) *Checked {
	if p.RKey == "" {
		return &Checked{Outcome: Unclear, Why: "the send kept no record key; look at the account"}
	}
	s, err := bskyLogin(ctx, d, resolve)
	if err != nil {
		return refusedRead(err)
	}
	var res struct {
		URI string `json:"uri"`
		CID string `json:"cid"`
	}
	q := url.Values{"repo": {s.DID}, "collection": {"app.bsky.feed.post"}, "rkey": {p.RKey}}
	err = jsonCall(ctx, http.MethodGet, bskyService+"/xrpc/com.atproto.repo.getRecord?"+q.Encode(), s.AccessJwt, nil, &res)
	switch {
	case err != nil && errors.Is(err, ErrRefused) && strings.Contains(err.Error(), "RecordNotFound"):
		return &Checked{Outcome: AbsentByHandle, Why: "Bluesky holds no record with the saved key"}
	case err != nil:
		return refusedRead(err)
	}
	own := "at://" + s.DID + "/app.bsky.feed.post/" + p.RKey
	if res.URI != own || !bskyID.MatchString(s.DID) || !bskyCIDRe.MatchString(res.CID) {
		return &Checked{Outcome: Unclear, Why: "the record Bluesky answered is not one Kongkow knows"}
	}
	return &Checked{Outcome: Found, RemoteID: res.URI, CID: res.CID, URL: blueskyURL(res.URI, s.Handle), Why: "the record with the saved key is on Bluesky"}
}

// checkInstagram reads a container younger than 24 hours: FINISHED or
// IN_PROGRESS is not published, so it may be published; PUBLISHED is
// live, and its media comes from a lookup. EXPIRED, or a container past
// 24 hours, leaves the lookup.
func checkInstagram(ctx context.Context, d *store.Channel, text string, p store.Part, now time.Time, resolve ResolveToken) (*Checked, error) {
	if p.Ref == "" || !InWindow(d.Provider, p, now) {
		return lookup(ctx, instagramOwn(d, resolve), text, p, now)
	}
	s, _, _, err := instagramLogin(ctx, d, resolve)
	if err != nil {
		return refusedRead(err), nil
	}
	cid, err := igGetID(threadsID, "saved container ID", p.Ref)
	if err != nil {
		return refusedRead(err), nil
	}
	st, err := s.status(ctx, cid)
	if err != nil {
		return refusedRead(err), nil
	}
	switch st {
	case "FINISHED", "IN_PROGRESS":
		return &Checked{Outcome: AbsentByHandle, Why: "the container is not published yet"}, nil
	case "PUBLISHED":
		c, err := lookup(ctx, instagramOwn(d, resolve), text, p, now)
		if err != nil || c.Outcome == Found {
			return c, err
		}
		return &Checked{Outcome: Unclear, Why: "Meta says the container is published, but Kongkow did not find the post among the account's media; look at the account"}, nil
	}
	return lookup(ctx, instagramOwn(d, resolve), text, p, now)
}

// refusedRead is the outcome of a read that failed: Kongkow cannot tell.
func refusedRead(err error) *Checked {
	return &Checked{Outcome: Unclear, Why: out.Sayf("the read was refused: %s", Redact(out.Plain(err)))}
}

// ownPost is one post of the account's own posts, as a lookup reads it.
// Other marks a post of another author: it counts for the window and
// never matches. BadID marks an own post whose ID does not read: it
// could be the post, so in the window it makes the lookup unclear.
type ownPost struct {
	ID, Text, URL string
	At            time.Time
	Other         bool
	BadID         bool
}

// ownReader reads one page of the account's own posts, newest first, and
// the cursor of the next, older page ("" at the end).
type ownReader func(ctx context.Context, cursor string) ([]ownPost, string, error)

// matchText is text as a lookup compares it: line ends as "\n", made
// plain and trimmed as the feed readers make it.
func matchText(s string) string {
	return cleanFeedText(strings.ReplaceAll(s, "\r\n", "\n"), false)
}

// lookup reads the account's own posts newest first, at most lookupPages
// pages, and matches want in the window from FirstTriedAt minus
// lookupBefore to TriedAt plus lookupAfter.
func lookup(ctx context.Context, read ownReader, want string, p store.Part, now time.Time) (*Checked, error) {
	if p.TriedAt.IsZero() {
		return &Checked{Outcome: Unclear, Why: "Kongkow kept no time of the send; look at the account"}, nil
	}
	first := p.FirstTriedAt
	if first.IsZero() {
		first = p.TriedAt
	}
	start, end := first.Add(-lookupBefore), p.TriedAt.Add(lookupAfter)
	want = matchText(want)
	var hits []ownPost
	complete, cursor := false, ""
	for page := 0; page < lookupPages && !complete; page++ {
		posts, next, err := read(ctx, cursor)
		if err != nil {
			var e *out.Error
			if errors.As(err, &e) && e.Code == "QUOTA_REACHED" {
				return nil, err
			}
			return refusedRead(err), nil
		}
		for _, op := range posts {
			if op.At.IsZero() {
				// a time that does not read could be inside the window
				return &Checked{Outcome: Unclear, Why: "a post on the account has a time Kongkow cannot read; look at the account"}, nil
			}
			if op.At.Before(start) {
				complete = true
				continue
			}
			if op.BadID && !op.At.After(end) {
				return &Checked{Outcome: Unclear, Why: "a post on the account has an ID Kongkow cannot read; look at the account"}, nil
			}
			if !op.Other && !op.At.After(end) && matchText(op.Text) == want {
				hits = append(hits, op)
			}
		}
		if next == "" {
			complete = true
		}
		cursor = next
	}
	switch {
	case len(hits) == 1:
		return &Checked{Outcome: Found, RemoteID: hits[0].ID, URL: hits[0].URL, Why: "found the post on the account"}, nil
	case len(hits) > 1:
		return &Checked{Outcome: Unclear, Why: out.Sayf("%d posts on the account hold the same text; look at the account", len(hits))}, nil
	case !complete:
		return &Checked{Outcome: Unclear, Why: out.Sayf("%d pages of the account's posts did not reach the time of the first try; look at the account", lookupPages)}, nil
	case now.Before(p.TriedAt.Add(lookupSettle)):
		return &Checked{Outcome: Unclear, Why: "the send is too recent for the account's posts to show it; look again in a few minutes"}, nil
	}
	return &Checked{Outcome: AbsentByLookup, Why: "the account's own posts hold no post with this text"}, nil
}

// parseTime reads a time a network answered: RFC 3339, or Meta's form.
func parseTime(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	t, _ := time.Parse(facebookTimeForm, s)
	return t
}

// mastodonOwn reads the account's own statuses
// (GET /api/v1/accounts/:id/statuses, https://docs.joinmastodon.org/methods/accounts/),
// paged by max_id. Boosts are not the account's posts.
func mastodonOwn(d *store.Channel, resolve ResolveToken) ownReader {
	var base, tok, id string
	return func(ctx context.Context, cursor string) ([]ownPost, string, error) {
		if id == "" {
			var err error
			if base, err = MastodonBase(d.Server); err != nil {
				return nil, "", err
			}
			login, err := needLogin(d, resolve, "access token")
			if err != nil {
				return nil, "", err
			}
			tok = login.Value
			me, err := mastodonWho(ctx, base, tok)
			if err != nil {
				return nil, "", err
			}
			id = me.ID
		}
		q := url.Values{"limit": {strconv.Itoa(lookupLimit)}}
		if cursor != "" {
			q.Set("max_id", cursor)
		}
		var page []mastodonStatus
		if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/accounts/"+id+"/statuses?"+q.Encode(), tok, nil, &page); err != nil {
			return nil, "", out.Errorf("mastodon: %w", err)
		}
		var posts []ownPost
		for _, s := range page {
			if s.Reblog != nil {
				continue
			}
			if !threadsID.MatchString(s.ID) {
				posts = append(posts, ownPost{At: parseTime(s.CreatedAt), BadID: true})
				continue
			}
			posts = append(posts, ownPost{ID: s.ID, Text: plainFromHTML(s.Content), URL: sameHostHTTPS(base, s.URL), At: parseTime(s.CreatedAt)})
		}
		next := ""
		if len(page) > 0 && mastodonCursor.MatchString(page[len(page)-1].ID) {
			next = page[len(page)-1].ID
		}
		return posts, next, nil
	}
}

// threadsOwn reads the account's own threads (GET /{user-id}/threads with
// text and timestamp), paged by the after cursor.
func threadsOwn(d *store.Channel, resolve ResolveToken) ownReader {
	var tok, uid string
	return func(ctx context.Context, cursor string) ([]ownPost, string, error) {
		if uid == "" {
			login, _, _, err := threadsLogin(ctx, d, resolve)
			if err != nil {
				return nil, "", err
			}
			me, err := threadsWho(ctx, login.Value)
			if err != nil {
				return nil, "", err
			}
			tok, uid = login.Value, me.ID
		}
		q := url.Values{"fields": {"id,text,timestamp,permalink"}, "limit": {strconv.Itoa(lookupLimit)}}
		if cursor != "" {
			q.Set("after", cursor)
		}
		var res struct {
			Data []struct {
				ID        string `json:"id"`
				Text      string `json:"text"`
				Timestamp string `json:"timestamp"`
				Permalink string `json:"permalink"`
			} `json:"data"`
			Paging fbPaging `json:"paging"`
		}
		if _, err := threadsCall(ctx, http.MethodGet, "/"+uid+"/threads?"+q.Encode(), nil, tok, &res); err != nil {
			return nil, "", err
		}
		var posts []ownPost
		for _, t := range res.Data {
			if !threadsID.MatchString(t.ID) {
				posts = append(posts, ownPost{At: parseTime(t.Timestamp), BadID: true})
				continue
			}
			posts = append(posts, ownPost{ID: t.ID, Text: t.Text, URL: threadsLink(t.Permalink), At: parseTime(t.Timestamp)})
		}
		return posts, res.Paging.after(), nil
	}
}

// threadsLink keeps link when it is https on threads.com or threads.net.
func threadsLink(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	for _, ok := range []string{"threads.com", "threads.net"} {
		if h == ok || strings.HasSuffix(h, "."+ok) {
			return u.String()
		}
	}
	return ""
}

// instagramOwn reads the account's own media (GET /{ig-id}/media with
// caption and timestamp), paged by the after cursor.
func instagramOwn(d *store.Channel, resolve ResolveToken) ownReader {
	var s *igSession
	var uid string
	return func(ctx context.Context, cursor string) ([]ownPost, string, error) {
		if s == nil {
			sess, _, _, err := instagramLogin(ctx, d, resolve)
			if err != nil {
				return nil, "", err
			}
			me, err := sess.who(ctx)
			if err != nil {
				return nil, "", err
			}
			s, uid = sess, me.UserID
		}
		q := url.Values{"fields": {"id,caption,permalink,timestamp"}, "limit": {strconv.Itoa(lookupLimit)}}
		if cursor != "" {
			q.Set("after", cursor)
		}
		var res struct {
			Data []struct {
				ID        string `json:"id"`
				Caption   string `json:"caption"`
				Permalink string `json:"permalink"`
				Timestamp string `json:"timestamp"`
			} `json:"data"`
			Paging fbPaging `json:"paging"`
		}
		if err := s.get(ctx, "/"+uid+"/media?"+q.Encode(), &res); err != nil {
			return nil, "", err
		}
		var posts []ownPost
		for _, m := range res.Data {
			if !threadsID.MatchString(m.ID) {
				posts = append(posts, ownPost{At: parseTime(m.Timestamp), BadID: true})
				continue
			}
			posts = append(posts, ownPost{ID: m.ID, Text: m.Caption, URL: instagramURL(m.Permalink), At: parseTime(m.Timestamp)})
		}
		return posts, res.Paging.after(), nil
	}
}

// facebookOwn reads the Page's feed (GET /{page-id}/feed with message,
// created_time, is_published and from) and keeps only the Page's own
// published posts: the feed also holds visitor posts and posts that tag
// the Page.
func facebookOwn(d *store.Channel, resolve ResolveToken) ownReader {
	return func(ctx context.Context, cursor string) ([]ownPost, string, error) {
		s, page, err := facebookLogin(d, resolve)
		if err != nil {
			return nil, "", err
		}
		q := url.Values{"fields": {"id,message,created_time,is_published,from,permalink_url"}, "limit": {strconv.Itoa(lookupLimit)}}
		if cursor != "" {
			q.Set("after", cursor)
		}
		var res struct {
			Data []struct {
				ID           string `json:"id"`
				Message      string `json:"message"`
				CreatedTime  string `json:"created_time"`
				PermalinkURL string `json:"permalink_url"`
				From         fbFrom `json:"from"`
				IsPublished  *bool  `json:"is_published"`
			} `json:"data"`
			Paging fbPaging `json:"paging"`
		}
		if err := s.call(ctx, fbCall{method: http.MethodGet, path: "/" + page + "/feed?" + q.Encode(), dst: &res}); err != nil {
			return nil, "", err
		}
		var posts []ownPost
		for _, p := range res.Data {
			at := parseTime(p.CreatedTime)
			if p.From.ID != page || p.IsPublished != nil && !*p.IsPublished {
				// not the Page's own published post; it still counts for
				// the window, so the read knows where it stands
				posts = append(posts, ownPost{At: at, Other: true})
				continue
			}
			if !fbPostID.MatchString(p.ID) {
				posts = append(posts, ownPost{At: at, BadID: true})
				continue
			}
			link := facebookURL(p.PermalinkURL)
			if link == "" {
				link = "https://www.facebook.com/" + p.ID
			}
			posts = append(posts, ownPost{ID: p.ID, Text: p.Message, URL: link, At: at})
		}
		return posts, res.Paging.after(), nil
	}
}
