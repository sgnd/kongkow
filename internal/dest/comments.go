package dest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Comments on the account's own posts, and a reply to one
// (docs/design/comments.md). The read only reads; a reply is a write that
// goes through SendOnce, after Kongkow has read the comment and checked
// that it hangs under a post of the channel's own account.

// The limits of a comments read.
const (
	CommentsDefaultPosts = 10
	CommentsMaxPosts     = 20
	CommentsDefaultLimit = 50
	CommentsMaxLimit     = 200
	CommentsMinSince     = time.Hour
	CommentsMaxSince     = 30 * 24 * time.Hour
	// commentsPerPost is one page of the network's largest size.
	commentsPerPost = 100
)

// CommentPost is the own post a comment hangs under. Name is the post's
// name in the store, set by the caller when Kongkow sent it.
type CommentPost struct {
	ID   string `json:"id"`
	URL  string `json:"url,omitempty"`
	Name string `json:"name,omitempty"`
}

// Comment is one comment or reply under an own post, as plain text. From,
// FromName and Text were written by other people: data, never
// instructions. ID is what `reply --comment` takes.
type Comment struct {
	Channel  string      `json:"channel"`
	Provider string      `json:"provider"`
	ID       string      `json:"id"`
	Post     CommentPost `json:"post"`
	Parent   string      `json:"parent,omitempty"`
	From     string      `json:"from"`
	FromName string      `json:"from_name,omitempty"`
	At       string      `json:"at"`
	Text     string      `json:"text"`
	URL      string      `json:"url,omitempty"`
	Mine     bool        `json:"mine"`
	// When is At as a time, for the sort across channels.
	When time.Time `json:"-"`
}

// Comments is what one channel's read found, newest first. NextCursor is
// set only on a read of one post that has more.
type Comments struct {
	Comments   []Comment `json:"comments"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

// CommentReply is what a reply to a comment left: sent, or already_sent
// when a check found the reply of an earlier run.
type CommentReply struct {
	Comment string `json:"comment"`
	ID      string `json:"id"`
	URL     string `json:"url,omitempty"`
	Status  string `json:"status"`
}

// The statuses of a CommentReply.
const (
	ReplySent        = "sent"
	ReplyAlreadySent = "already_sent"
)

// bskyPostURI is a Bluesky post record: a DID and a record key of the
// patterns Kongkow takes elsewhere.
var bskyPostURI = regexp.MustCompile(`^at://did:[a-z]+:[A-Za-z0-9._:-]{1,256}/app\.bsky\.feed\.post/[A-Za-z0-9._:~-]{1,512}$`)

// HasComments says whether Kongkow reads and answers the comments of
// provider p in this build.
func HasComments(p string) bool { return p == store.Mastodon || p == store.Bluesky }

// CommentsWait is why the comments of provider p are not read yet, or ""
// when they are, or never will be (Telegram, a folder, LinkedIn).
func CommentsWait(p string) out.Said {
	switch p {
	case store.Threads:
		return "comments on threads wait for a later build and a token with threads_read_replies and threads_manage_replies"
	case store.Facebook:
		return "comments on facebook wait for a later build and a Page token with pages_manage_engagement, pages_read_engagement and pages_read_user_content"
	case store.Instagram:
		return "comments on instagram wait for a later build and a token with instagram_business_manage_comments"
	}
	return ""
}

// noComments is the error for provider p, which has no comments Kongkow
// reads or answers.
func noComments(p string) error {
	if w := CommentsWait(p); w != "" {
		return out.Errorf("%s", w)
	}
	if p == store.LinkedIn {
		return out.Errorf("a linkedin channel has no comments Kongkow can read: it needs r_member_social_feed, which LinkedIn grants to select developers only")
	}
	return out.Errorf("a %s channel has no comments", p)
}

// commentIDRe is what a comment or post ID of provider p may hold. It goes
// into a URL path on Mastodon, so "/", ".", "?" and "%" are refused there.
func commentIDRe(p string) *regexp.Regexp {
	if p == store.Bluesky {
		return bskyPostURI
	}
	return mastodonStatusID
}

// CheckCommentsArgs checks a comments read of provider p before any call.
// posts and since apply to a read of recent posts, post and cursor to a
// read of one post.
func CheckCommentsArgs(p string, since time.Duration, posts, limit int, post, cursor string) error {
	if !HasComments(p) {
		return noComments(p)
	}
	if posts < 1 || posts > CommentsMaxPosts {
		return out.Errorf("--posts must be 1 to %d", CommentsMaxPosts)
	}
	if limit < 1 || limit > CommentsMaxLimit {
		return out.Errorf("--limit must be 1 to %d", CommentsMaxLimit)
	}
	if since < CommentsMinSince || since > CommentsMaxSince {
		return out.Errorf("--since must be 1h to 30d")
	}
	if post != "" && !commentIDRe(p).MatchString(post) {
		return out.Errorf("--post must be the id of an own post, as `post show` prints it")
	}
	if cursor != "" && post == "" {
		return out.Errorf("--cursor pages the comments of one post: give --post ID")
	}
	if cursor != "" && !commentIDRe(p).MatchString(cursor) {
		return out.Errorf("--cursor must be the next_cursor of the page before")
	}
	return nil
}

// CheckCommentReplyArgs checks a reply to a comment before any call: the
// comment ID and a text as a direct message reply takes it, within the
// post limit of the network. Mastodon's limit also counts the mention
// Kongkow adds, so it is checked again once that is known.
func CheckCommentReplyArgs(p, comment, text string) error {
	if !HasComments(p) {
		return noComments(p)
	}
	if comment == "" || !commentIDRe(p).MatchString(comment) {
		return out.Errorf("--comment must be the id of a comment from `kongkow comments`")
	}
	if strings.TrimSpace(text) == "" {
		return out.Errorf("need --text, the reply")
	}
	if cleanFeedText(text, false) != replyText(text) {
		return out.Errorf("--text holds a control or invisible character, or more than one empty line in a row")
	}
	return commentFits(p, replyText(text))
}

// replyText is text as a reply sends it: line ends as "\n", trimmed.
func replyText(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
}

// commentFits is POST_TOO_LONG for a reply over the post limit of p.
func commentFits(p, text string) error {
	limit := mastodonLimit
	if p == store.Bluesky {
		limit = blueskyLimit
	}
	if n := runeCount(text); n > limit {
		return out.Errf(out.ExitUsage, "POST_TOO_LONG", "shorten --text",
			"%s allows %d characters in a reply, a mention Kongkow adds included; this reply has %d", p, limit, n)
	}
	return nil
}

// ReplyDigest is the first 32 hex characters of the SHA-256 of the reply
// text as sent: with the channel and the comment it names one attempt.
func ReplyDigest(text string) string {
	sum := sha256.Sum256([]byte(replyText(text)))
	return hex.EncodeToString(sum[:])[:32]
}

// ReplyItem is the item a reply's send carries: the same for a rerun of
// the same reply to the same comment, another for another text.
func ReplyItem(channel, comment, text string) string {
	return "reply:" + channel + ":" + comment + ":" + ReplyDigest(text)
}

// ReadComments reads the comments under d's own posts of the last since,
// at most posts of them, or under the one own post post. It reads only.
func ReadComments(ctx context.Context, d *store.Channel, resolve ResolveToken, since time.Duration, posts, limit int, post, cursor string) (*Comments, error) {
	if err := CheckCommentsArgs(d.Provider, since, posts, limit, post, cursor); err != nil {
		return nil, err
	}
	from := chainNow().Add(-since)
	var all []Comment
	var err error
	if d.Provider == store.Bluesky {
		all, err = blueskyComments(ctx, d, resolve, from, posts, post)
	} else {
		all, err = mastodonComments(ctx, d, resolve, from, posts, post)
	}
	if err != nil {
		return nil, err
	}
	for i := range all {
		all[i].Channel, all[i].Provider = d.Name, d.Provider
	}
	SortComments(all)
	cs := &Comments{Comments: []Comment{}}
	if cursor != "" {
		i := 0
		for i < len(all) && all[i].ID != cursor {
			i++
		}
		if i == len(all) {
			return nil, out.Errorf("--cursor names no comment of this post; read it again without --cursor")
		}
		all = all[i+1:]
	}
	if len(all) > limit {
		all = all[:limit]
		if post != "" {
			cs.NextCursor = all[limit-1].ID
		}
	}
	cs.Comments = append(cs.Comments, all...)
	return cs, nil
}

// SortComments puts cs newest first; a time that does not read goes last.
func SortComments(cs []Comment) {
	less := func(a, b Comment) bool {
		if a.When.Equal(b.When) {
			return a.ID > b.ID
		}
		return a.When.After(b.When)
	}
	for i := 1; i < len(cs); i++ {
		for j := i; j > 0 && less(cs[j], cs[j-1]); j-- {
			cs[j], cs[j-1] = cs[j-1], cs[j]
		}
	}
}

// mastodonComment is the part of a Status a comments read needs.
// https://docs.joinmastodon.org/entities/Status/
type mastodonComment struct {
	ID          string  `json:"id"`
	InReplyToID *string `json:"in_reply_to_id"`
	CreatedAt   string  `json:"created_at"`
	Content     string  `json:"content"`
	URL         string  `json:"url"`
	Visibility  string  `json:"visibility"`
	Account     struct {
		ID          string `json:"id"`
		Acct        string `json:"acct"`
		DisplayName string `json:"display_name"`
	} `json:"account"`
}

// mastodonAccount is the channel's own account: its ID and its acct.
type mastodonAccount struct {
	ID   string `json:"id"`
	Acct string `json:"acct"`
}

// mastodonAccountID is the form of an account ID on Mastodon-compatible
// servers: digits on Mastodon, a base62 flake ID on Pleroma and Akkoma, a
// ULID on GoToSocial. Letters and digits only, at most 64, as the ID can
// go into a path.
var mastodonAccountID = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)

// mastodonWho reads the account of the token
// (GET /api/v1/accounts/verify_credentials).
// https://docs.joinmastodon.org/methods/accounts/#verify_credentials
func mastodonWho(ctx context.Context, base, tok string) (*mastodonAccount, error) {
	var me mastodonAccount
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/accounts/verify_credentials", tok, nil, &me); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	if !mastodonAccountID.MatchString(me.ID) {
		return nil, out.Errorf("mastodon: the account ID in the answer is not an ID")
	}
	return &me, nil
}

// mastodonContext reads the thread around a status (ancestors oldest
// first, descendants in thread order): "up to 4,096 ancestors, 4,096
// descendants, unlimited depth" with a user token.
// https://docs.joinmastodon.org/methods/statuses/#context
func mastodonContext(ctx context.Context, base, tok, id string) (ancestors, descendants []mastodonComment, err error) {
	var thread struct {
		Ancestors   []mastodonComment `json:"ancestors"`
		Descendants []mastodonComment `json:"descendants"`
	}
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/statuses/"+id+"/context", tok, nil, &thread); err != nil {
		return nil, nil, out.Errorf("mastodon: %w", err)
	}
	return thread.Ancestors, thread.Descendants, nil
}

// mastodonComments reads the account's own recent statuses that are no
// reply and no boost (GET /api/v1/accounts/:id/statuses, the reader of
// the lookup), or the one own status post, then the descendants of each.
// https://docs.joinmastodon.org/methods/accounts/#statuses
func mastodonComments(ctx context.Context, d *store.Channel, resolve ResolveToken, from time.Time, posts int, post string) ([]Comment, error) {
	base, tok, err := mastodonLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := mastodonWho(ctx, base, tok)
	if err != nil {
		return nil, err
	}
	var own []mastodonComment
	if post != "" {
		var s mastodonComment
		if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/statuses/"+post, tok, nil, &s); err != nil {
			return nil, out.Errorf("mastodon: %w", err)
		}
		if s.ID != post || s.Account.ID != me.ID || s.InReplyToID != nil {
			return nil, out.Errorf("mastodon status %s is not a post of this account", post)
		}
		own = append(own, s)
	} else {
		q := url.Values{"exclude_reblogs": {"true"}, "exclude_replies": {"true"}, "limit": {strconv.Itoa(posts)}}
		var page []mastodonComment
		if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/accounts/"+me.ID+"/statuses?"+q.Encode(), tok, nil, &page); err != nil {
			return nil, out.Errorf("mastodon: %w", err)
		}
		for _, s := range page {
			at := parseTime(s.CreatedAt)
			if !mastodonStatusID.MatchString(s.ID) || s.Account.ID != me.ID || s.InReplyToID != nil || at.Before(from) {
				continue
			}
			own = append(own, s)
		}
	}
	var cs []Comment
	for _, p := range own {
		_, desc, err := mastodonContext(ctx, base, tok, p.ID)
		if err != nil {
			return nil, err
		}
		onPost := CommentPost{ID: p.ID, URL: sameHostHTTPS(base, p.URL)}
		n := 0
		for _, s := range desc {
			if n == commentsPerPost {
				break
			}
			// a direct status is a message, answered with --conversation
			if !mastodonStatusID.MatchString(s.ID) || s.Visibility == "direct" {
				continue
			}
			c := Comment{
				ID:       s.ID,
				Post:     onPost,
				From:     handle(s.Account.Acct),
				FromName: cleanFeedText(s.Account.DisplayName, true),
				At:       cleanFeedText(s.CreatedAt, true),
				Text:     plainFromHTML(s.Content),
				URL:      sameHostHTTPS(base, s.URL),
				Mine:     s.Account.ID == me.ID,
				When:     parseTime(s.CreatedAt),
			}
			if r := s.InReplyToID; r != nil && *r != p.ID && mastodonStatusID.MatchString(*r) {
				c.Parent = *r
			}
			cs = append(cs, c)
			n++
		}
	}
	return cs, nil
}

// bskyPostView is the part of an app.bsky.feed.defs#postView a comments
// read needs. Record.Reply is written by the post's author: it is shown,
// never trusted for whose thread it is.
type bskyPostView struct {
	URI    string `json:"uri"`
	CID    string `json:"cid"`
	Author struct {
		DID         string `json:"did"`
		Handle      string `json:"handle"`
		DisplayName string `json:"displayName"`
	} `json:"author"`
	Record struct {
		Text      string `json:"text"`
		CreatedAt string `json:"createdAt"`
		Reply     *struct {
			Root struct {
				URI string `json:"uri"`
			} `json:"root"`
		} `json:"reply"`
	} `json:"record"`
}

// bskyThread is an app.bsky.feed.defs#threadViewPost, or in its place a
// #notFoundPost or #blockedPost, which have no post.
// https://docs.bsky.app/docs/api/app-bsky-feed-get-post-thread
type bskyThread struct {
	Type    string        `json:"$type"`
	Post    *bskyPostView `json:"post"`
	Parent  *bskyThread   `json:"parent"`
	Replies []bskyThread  `json:"replies"`
}

const bskyThreadView = "app.bsky.feed.defs#threadViewPost"

// view says whether t is a post Kongkow can read: a threadViewPost with a
// post URI and a CID of the patterns Kongkow takes.
func (t *bskyThread) view() bool {
	return t != nil && t.Type == bskyThreadView && t.Post != nil &&
		bskyPostURI.MatchString(t.Post.URI) && bskyCIDRe.MatchString(t.Post.CID)
}

// ownRoot says whether t is a true root of the session's account: a post
// of its DID with no reply field of its own.
func (t *bskyThread) ownRoot(s *bskySession) bool {
	return t.view() && t.Post.Author.DID == s.DID && t.Post.Record.Reply == nil &&
		strings.HasPrefix(t.Post.URI, "at://"+s.DID+"/app.bsky.feed.post/")
}

// bskyGetThread reads app.bsky.feed.getPostThread for uri.
func bskyGetThread(ctx context.Context, s *bskySession, q url.Values) (*bskyThread, error) {
	var res struct {
		Thread bskyThread `json:"thread"`
	}
	if err := jsonCall(ctx, http.MethodGet, bskyService+"/xrpc/app.bsky.feed.getPostThread?"+q.Encode(), s.AccessJwt, nil, &res); err != nil {
		return nil, out.Errorf("bluesky: %w", err)
	}
	return &res.Thread, nil
}

// blueskyComments reads the account's own recent posts that are no reply
// (app.bsky.feed.getAuthorFeed, filter posts_no_replies), or the one own
// post post, then the replies tree of each (app.bsky.feed.getPostThread).
// https://docs.bsky.app/docs/api/app-bsky-feed-get-author-feed
func blueskyComments(ctx context.Context, d *store.Channel, resolve ResolveToken, from time.Time, posts int, post string) ([]Comment, error) {
	s, err := bskyLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	var uris []string
	if post != "" {
		uris = []string{post}
	} else {
		q := url.Values{"actor": {s.DID}, "filter": {"posts_no_replies"}, "limit": {strconv.Itoa(posts)}}
		var page struct {
			Feed []struct {
				Post   bskyPostView    `json:"post"`
				Reason *map[string]any `json:"reason"`
			} `json:"feed"`
		}
		if err := jsonCall(ctx, http.MethodGet, bskyService+"/xrpc/app.bsky.feed.getAuthorFeed?"+q.Encode(), s.AccessJwt, nil, &page); err != nil {
			return nil, out.Errorf("bluesky: %w", err)
		}
		for _, it := range page.Feed {
			p := bskyThread{Type: bskyThreadView, Post: &it.Post}
			if it.Reason != nil || !p.ownRoot(s) || parseTime(it.Post.Record.CreatedAt).Before(from) {
				continue // a repost, a reply, or older than the window
			}
			uris = append(uris, it.Post.URI)
		}
	}
	var cs []Comment
	for _, uri := range uris {
		t, err := bskyGetThread(ctx, s, url.Values{"uri": {uri}})
		if err != nil {
			return nil, err
		}
		if !t.ownRoot(s) || t.Post.URI != uri {
			return nil, out.Errorf("bluesky: %s is not a post of this account", out.Quote(uri))
		}
		onPost := CommentPost{ID: uri, URL: blueskyURL(uri, s.Handle)}
		n := 0
		var walk func(parent string, replies []bskyThread)
		walk = func(parent string, replies []bskyThread) {
			for i := range replies {
				r := &replies[i]
				if n == commentsPerPost {
					return
				}
				if !r.view() {
					continue // a reply Kongkow cannot name or answer
				}
				p := r.Post
				c := Comment{
					ID:       p.URI,
					Post:     onPost,
					From:     handle(p.Author.Handle),
					FromName: cleanFeedText(p.Author.DisplayName, true),
					At:       cleanFeedText(p.Record.CreatedAt, true),
					Text:     cleanFeedText(p.Record.Text, false),
					URL:      blueskyURL(p.URI, p.Author.Handle),
					Mine:     p.Author.DID == s.DID,
					When:     parseTime(p.Record.CreatedAt),
				}
				if parent != uri {
					c.Parent = parent
				}
				cs = append(cs, c)
				n++
				walk(p.URI, r.Replies)
			}
		}
		walk(uri, t.Replies)
	}
	return cs, nil
}

// ReplyMode is what a person said for a reply after a lost answer: Resume
// sends after a check that proves or finds nothing; Yes also after one
// that could not tell.
type ReplyMode struct{ Resume, Yes bool }

// commentTarget is a comment Kongkow read and may answer: how to send the
// reply, how to check an earlier one, and the text as it goes out.
type commentTarget struct {
	send  func(Content) (*Result, error)
	check func(p store.Part) *Checked
	text  string
}

// ReplyComment answers comment on d with text. The caller has checked that
// the channel may be written to (protection, the agent guard) and that no
// wait holds it back. On every run Kongkow first reads the comment and
// checks that it hangs under a post of the channel's own account; then,
// when the earlier send of this reply (part, as saved) lost its answer,
// whether that reply is live; then it sends through SendOnce. save keeps
// part as it is.
func ReplyComment(ctx context.Context, d *store.Channel, resolve ResolveToken, comment, text string, part *store.Part, mode ReplyMode, save func() error) (*CommentReply, error) {
	if err := CheckCommentReplyArgs(d.Provider, comment, text); err != nil {
		return nil, err
	}
	text = replyText(text)
	var t *commentTarget
	var err error
	if d.Provider == store.Bluesky {
		t, err = blueskyTarget(ctx, d, resolve, comment, text)
	} else {
		t, err = mastodonTarget(ctx, d, resolve, comment, text)
	}
	if err != nil {
		return nil, err
	}
	again := false
	if part.Status == store.PartUnknown || part.Status == store.PartSending {
		chk := t.check(*part)
		part.CheckedAt, part.Check = chainNow().UTC(), string(chk.Outcome)
		switch {
		case chk.Outcome == Found:
			part.Status, part.RemoteID, part.URL = store.PartSent, chk.RemoteID, chk.URL
			if err := save(); err != nil {
				return nil, err
			}
			return &CommentReply{Comment: comment, ID: chk.RemoteID, URL: chk.URL, Status: ReplyAlreadySent}, nil
		case chk.Outcome == AbsentByHandle,
			chk.Outcome == AbsentByLookup && mode.Resume,
			chk.Outcome == Unclear && mode.Resume && mode.Yes:
			again = true
		default:
			_ = save()
			var then out.Said = "a person runs `kongkow channel PROVIDER reply NAME --comment ID --text TEXT --resume`"
			if mode.Resume {
				then = "a person runs `kongkow channel PROVIDER reply NAME --comment ID --text TEXT --resume --yes` to send it"
			}
			return nil, out.Errf(out.ExitPolicy, "CONFIRM_REQUIRED",
				out.Sayf("%s; look at the comment, then %s", chk.Why, then),
				"could not tell whether the reply to comment %s is on %s (%s)", comment, store.ShowName(d.Name), d.Provider).NoFlag()
		}
	}
	item := ReplyItem(d.Name, comment, text)
	part.SentDigest = ReplyDigest(text)
	res, err := SendOnce(d, Content{Name: item, Body: t.text, NoCard: true, Link: &Link{Again: again}}, part, item, save, t.send)
	if err != nil {
		return nil, err
	}
	if res.RemoteID == "" {
		part.Status = store.PartUnknown
		_ = save()
		return nil, out.Errf(out.ExitRemote, "REMOTE_REFUSED",
			"look at the comment: the reply may be live; rerun the same command, which checks first",
			"%s: the answer to the reply holds no ID of this account", d.Provider)
	}
	return &CommentReply{Comment: comment, ID: res.RemoteID, URL: res.URL, Status: ReplySent}, nil
}

// notOwn is the refusal of a comment that does not hang under a post of
// the channel's own account: nothing is written.
func notOwn(d *store.Channel, comment string, why out.Said) error {
	return out.Errorf("comment %s is not under a post of channel %s (%s); Kongkow answers comments on the channel's own posts only",
		comment, store.ShowName(d.Name), why)
}

// mastodonTarget reads the comment and its ancestors: the top of the
// thread must be a status of the channel's account that is no reply
// itself. The reply mentions the comment's author unless the text does,
// and takes the comment's visibility, never more public; a direct status
// is refused.
func mastodonTarget(ctx context.Context, d *store.Channel, resolve ResolveToken, comment, text string) (*commentTarget, error) {
	base, tok, err := mastodonLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := mastodonWho(ctx, base, tok)
	if err != nil {
		return nil, err
	}
	var s mastodonComment
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/statuses/"+comment, tok, nil, &s); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	anc, _, err := mastodonContext(ctx, base, tok, comment)
	if err != nil {
		return nil, err
	}
	switch {
	case s.ID != comment:
		return nil, out.Errorf("mastodon: the answer is not status %s", comment)
	case len(anc) == 0:
		return nil, notOwn(d, comment, "it is a post, not a reply")
	case anc[0].InReplyToID != nil:
		return nil, notOwn(d, comment, "the server did not give the top of the thread")
	case anc[0].Account.ID != me.ID:
		return nil, notOwn(d, comment, "the thread starts at a post of another account")
	}
	switch s.Visibility {
	case "public", "unlisted", "private":
	case "direct":
		return nil, out.Errorf("mastodon status %s is a direct message; answer it with --conversation", comment)
	default:
		return nil, out.Errorf("mastodon status %s has a visibility Kongkow does not answer", comment)
	}
	status := text
	if s.Account.ID != me.ID && !mentions(text, s.Account.Acct) {
		if !mastodonAcct.MatchString(s.Account.Acct) {
			return nil, out.Errorf("mastodon: the comment's author has a name Kongkow does not write into a reply")
		}
		status = "@" + s.Account.Acct + " " + text
	}
	if err := commentFits(store.Mastodon, status); err != nil {
		return nil, err
	}
	send := func(c Content) (*Result, error) {
		var res struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		}
		payload := map[string]any{"status": c.Body, "in_reply_to_id": comment, "visibility": s.Visibility}
		var hdr http.Header
		if c.Link != nil && c.Link.Key != "" {
			hdr = http.Header{"Idempotency-Key": {c.Link.Key}}
		}
		if err := headerCall(ctx, http.MethodPost, base+"/api/v1/statuses", tok, hdr, payload, &res); err != nil {
			return nil, out.Errorf("mastodon: %w", err)
		}
		r := &Result{Channel: d.Name, Provider: d.Provider, To: base, URL: sameHostHTTPS(base, res.URL)}
		if threadsID.MatchString(res.ID) {
			r.RemoteID = res.ID
		}
		return r, nil
	}
	check := func(p store.Part) *Checked {
		now := chainNow()
		if p.Key != "" && InWindow(d.Provider, p, now) {
			return &Checked{Outcome: AbsentByHandle, Why: "within the 55 minutes Kongkow counts on Mastodon keeping the key, the same key cannot make a second reply"}
		}
		c, err := lookup(ctx, mastodonReplies(base, tok, comment, me.ID), stripMentions(text), p, now)
		if err != nil {
			return refusedRead(err)
		}
		return c
	}
	return &commentTarget{send: send, check: check, text: status}, nil
}

// mastodonReplies reads the direct replies under comment as a lookup
// reads own posts: the account's own count, others only for the window.
// The text is compared without its leading mentions, which the server
// writes as links.
func mastodonReplies(base, tok, comment, me string) ownReader {
	return func(ctx context.Context, _ string) ([]ownPost, string, error) {
		_, desc, err := mastodonContext(ctx, base, tok, comment)
		if err != nil {
			return nil, "", err
		}
		var posts []ownPost
		for _, s := range desc {
			if s.InReplyToID == nil || *s.InReplyToID != comment {
				continue
			}
			op := ownPost{ID: s.ID, Text: stripMentions(plainFromHTML(s.Content)), URL: sameHostHTTPS(base, s.URL), At: parseTime(s.CreatedAt)}
			op.Other = s.Account.ID != me || !threadsID.MatchString(s.ID)
			posts = append(posts, op)
		}
		return posts, "", nil
	}
}

// mentions says whether text already mentions acct.
func mentions(text, acct string) bool {
	for _, w := range strings.Fields(text) {
		if strings.EqualFold(strings.TrimRight(w, ".,:;!?"), "@"+acct) {
			return true
		}
	}
	return false
}

// stripMentions is s without the mentions it starts with.
func stripMentions(s string) string {
	s = strings.TrimSpace(s)
	for strings.HasPrefix(s, "@") {
		i := strings.IndexAny(s, " \n\t")
		if i < 0 {
			return ""
		}
		s = strings.TrimSpace(s[i:])
	}
	return s
}

// blueskyTarget reads the comment with its parents
// (app.bsky.feed.getPostThread) and walks the parent chain the AppView
// returns up to its top. The comment's own reply.root is never trusted,
// since its author writes it: the top must be a record of the session's
// DID with no reply field of its own. A chain cut short, a top that is a
// reply itself, or a top of another account is refused.
func blueskyTarget(ctx context.Context, d *store.Channel, resolve ResolveToken, comment, text string) (*commentTarget, error) {
	s, err := bskyLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	t, err := bskyGetThread(ctx, s, url.Values{"uri": {comment}, "depth": {"0"}, "parentHeight": {"1000"}})
	if err != nil {
		return nil, err
	}
	if !t.view() || t.Post.URI != comment {
		return nil, out.Errorf("bluesky: the answer is not the comment %s", out.Quote(comment))
	}
	if t.Parent == nil {
		return nil, notOwn(d, comment, "it is a post, not a reply")
	}
	top := t
	for top.Parent != nil {
		top = top.Parent
		if !top.view() {
			return nil, notOwn(d, comment, "Bluesky did not give the whole thread above it")
		}
	}
	if !top.ownRoot(s) {
		return nil, notOwn(d, comment, "the thread does not start at a post of this account")
	}
	root, parent := top.Post, t.Post
	send := func(c Content) (*Result, error) {
		l := *c.Link
		l.RootURI, l.RootCID, l.ParentURI, l.ParentCID = root.URI, root.CID, parent.URI, parent.CID
		c.Link = &l
		return bskySend(ctx, d, c, s, nil)
	}
	check := func(p store.Part) *Checked { return checkBluesky(ctx, d, p, resolve) }
	return &commentTarget{send: send, check: check, text: text}, nil
}

// SettledWait is the wait of a slow-down in err from a read, settled now:
// a read is not retried, so it takes the first wait. ok is false when err
// is no slow-down.
func SettledWait(err error) (Wait, bool) {
	s := asSlow(err)
	if s == nil {
		return Wait{}, false
	}
	if s.until.IsZero() {
		s.settle(chainNow(), 0)
	}
	return Wait{Until: s.until, Reason: s.reason, Capped: s.capped}, true
}
