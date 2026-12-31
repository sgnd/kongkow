package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// The Graph API for a Facebook Page, as docs/design/facebook-page-channel.md
// reads Meta's pages.
const (
	facebookVersion      = "v27.0" // changes only in a Kongkow release
	facebookImageSize    = 4 << 20 // bytes per image
	facebookMessageMost  = 20      // Meta details only the newest 20 messages of a conversation
	facebookUsageWarn    = 80      // percent of the Page's call budget: a warning
	facebookUsageStop    = 95      // percent: no write is sent
	facebookCallTime     = 30 * time.Second
	facebookUploadTime   = 120 * time.Second // counted in staleAfter of internal/cli
	facebookWindow       = 24 * time.Hour    // the standard messaging window
	facebookTimeForm     = "2006-01-02T15:04:05-0700"
	facebookAccountLimit = 25 // Pages per /me/accounts answer
	facebookAccountPages = 40 // answers read at most: 1,000 Pages
)

// facebookBase is the one host a Facebook token goes to. Only tests change
// it, from _test.go.
var facebookBase = "https://graph.facebook.com"

// facebookNow is the clock of the reply window. Tests replace it.
var facebookNow = time.Now

var (
	fbID     = regexp.MustCompile(`^[0-9]{1,32}$`)
	fbPostID = regexp.MustCompile(`^[0-9]{1,32}_[0-9]{1,32}$`)
	fbConvID = regexp.MustCompile(`^t_[A-Za-z0-9_-]{1,128}$`)
	fbCursor = regexp.MustCompile(`^[A-Za-z0-9_=-]{1,512}$`)
)

// facebookTypes are the image types Kongkow sends to Facebook.
var facebookTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true}

const (
	fbHintInvalid   = "the Page token is invalid; run kongkow credential token edit NAME --exchange --page PAGE_ID"
	fbHintLost      = "the post may be on the Page; run kongkow channel facebook feed NAME before you publish again"
	fbHintReplyLost = "the message may be sent; run kongkow channel facebook messages NAME --conversation ID before you reply again"
	fbHintPerms     = "the Meta app and the token need pages_show_list, pages_read_engagement, pages_manage_posts and pages_read_user_content " +
		"(pages_manage_metadata and pages_messaging for messages); grant them, then run kongkow credential token edit NAME --exchange --page PAGE_ID"
	fbHintAdvanced = "; reading or answering people who have no role on the app needs Advanced Access for pages_messaging, which a person requests in the App Dashboard"
)

// ReplyWindowClosed is the refusal of a reply outside the network's
// messaging window, before anything is sent.
func ReplyWindowClosed(conversation string, why out.Said) error {
	return out.Errf(out.ExitPolicy, "REPLY_WINDOW_CLOSED",
		"a Page may answer only within 24 hours of the person's last message; wait until they write again",
		"conversation %s: %s", conversation, why)
}

// Usage is the share of a Page's call budget Meta reports used, in percent
// (X-Business-Use-Case-Usage).
type Usage struct {
	CallCount    int `json:"call_count"`
	TotalTime    int `json:"total_time"`
	TotalCPUTime int `json:"total_cputime"`
}

// Most is the highest of the three shares.
func (u *Usage) Most() int { return max(u.CallCount, u.TotalTime, u.TotalCPUTime) }

// parseUsage reads Meta's X-Business-Use-Case-Usage header: per business,
// a list of entries; the highest share of each kind counts. nil when the
// header is absent or holds nothing Kongkow can read.
// https://developers.facebook.com/docs/graph-api/overview/rate-limiting
func parseUsage(h string) *Usage {
	if h == "" || len(h) > 8<<10 {
		return nil
	}
	var m map[string][]struct {
		CallCount    json.Number `json:"call_count"`
		TotalTime    json.Number `json:"total_time"`
		TotalCPUTime json.Number `json:"total_cputime"`
	}
	d := json.NewDecoder(strings.NewReader(h))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		return nil
	}
	pct := func(n json.Number) int {
		v, err := strconv.Atoi(n.String())
		if err != nil || v < 0 {
			return 0
		}
		return min(v, 100)
	}
	var u *Usage
	for _, list := range m {
		for _, e := range list {
			if u == nil {
				u = &Usage{}
			}
			u.CallCount = max(u.CallCount, pct(e.CallCount))
			u.TotalTime = max(u.TotalTime, pct(e.TotalTime))
			u.TotalCPUTime = max(u.TotalCPUTime, pct(e.TotalCPUTime))
		}
	}
	return u
}

// facebookError maps a refusal to Kongkow's codes
// (docs/design/facebook-page-channel.md, "Errors"), codes before type.
// messaging adds what reading other people's messages needs; exchange
// chooses the words of the token exchange.
func facebookError(messaging, exchange bool) func(int, http.Header, []byte, ...string) error {
	return func(status int, h http.Header, raw []byte, secrets ...string) error {
		f := graphError(status, raw, secrets...)
		refuse := func(code string, exit int, hint out.Said) error { return f.refusal("facebook", exit, code, hint) }
		switch {
		case exchange && (f.Code == 190 || f.Type == "OAuthException"):
			return refuse("REMOTE_REFUSED", out.ExitRemote, "the short-lived token has expired; make a new one in Meta's Graph API Explorer and run the command again")
		case f.Code == 190 || f.Subcode == 463 || f.Subcode == 467:
			return refuse("REMOTE_REFUSED", out.ExitRemote, fbHintInvalid)
		}
		if s := f.metaSlow("facebook", h, []int{80001, 32, 4, 17, 613}, "", "Page", "Meta throttles this Page now; try again later"); s != nil {
			return s
		}
		switch {
		case f.Code == 10 && f.Subcode == 2018278:
			return refuse("REPLY_WINDOW_CLOSED", out.ExitPolicy, "a Page may answer only within 24 hours of the person's last message; wait until they write again")
		case f.Code == 10 || f.Code >= 200 && f.Code <= 299:
			hint := out.Said(fbHintPerms)
			if messaging {
				hint += fbHintAdvanced
			}
			return refuse("REMOTE_REFUSED", out.ExitRemote, hint)
		case f.Code == 324:
			return refuse("MEDIA_NOT_ALLOWED", out.ExitUsage, "Meta refused the image file; change the images with `kongkow post edit NAME --media a.jpg,b.png`")
		}
		return refuse("REMOTE_REFUSED", out.ExitRemote, "read Meta's message; a refused token is fixed by a person with kongkow credential token edit NAME --exchange --page PAGE_ID")
	}
}

// fbGetID reads an ID of an answer that must match re before it goes into
// a path or a body.
func fbGetID(re *regexp.Regexp, what, id string) (string, error) {
	if !re.MatchString(id) {
		return "", &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "this is not an answer Kongkow knows; try again later",
			"facebook: the %s in the answer is not an ID", what)}
	}
	return id, nil
}

// fbSession is one command's calls with a Page token. It keeps the newest
// usage Meta reported, and refuses a write when it is too high.
type fbSession struct {
	d         *store.Channel
	tok       string
	messaging bool
	usage     *Usage
	header    http.Header // the answer that reported usage
}

// fbCall is one call of a session.
type fbCall struct {
	method, path string // path after the version, with its query; never a secret
	contentType  string
	body         []byte
	timeout      time.Duration
	post         bool     // the feed post or a reply: never resent
	lostHint     out.Said // what a lost answer to a post means; fbHintLost when empty
	dst          any
}

func (s *fbSession) call(ctx context.Context, c fbCall) error {
	u := facebookBase + "/" + facebookVersion + c.path
	shown := u
	if i := strings.IndexByte(shown, '?'); i >= 0 {
		shown = shown[:i]
	}
	if c.timeout == 0 {
		c.timeout = facebookCallTime
	}
	var hdr http.Header
	lost := c.lostHint
	if lost == "" {
		lost = fbHintLost
	}
	_, err := graphDo(ctx, graphReq{network: "facebook", method: c.method, url: u, shown: shown, contentType: c.contentType,
		body: c.body, tok: s.tok, dst: c.dst, timeout: c.timeout, post: c.post, lostHint: lost, header: &hdr,
		refuse: facebookError(s.messaging, false)})
	if u := parseUsage(hdr.Get("X-Business-Use-Case-Usage")); u != nil {
		s.usage, s.header = u, hdr
	}
	return err
}

// form is a form body for c.
func (c fbCall) form(v url.Values) fbCall {
	c.contentType, c.body = "application/x-www-form-urlencoded", []byte(v.Encode())
	return c
}

// canWrite refuses a write when Meta's usage is at 95% or more: a
// slow-down whose time is Meta's estimated_time_to_regain_access.
func (s *fbSession) canWrite() error {
	if s.usage != nil && s.usage.Most() >= facebookUsageStop {
		sd := slow(out.Errf(out.ExitRemote, "QUOTA_REACHED", "Meta throttles this Page near its limit; try again later, or schedule this one later with --at TIME",
			"channel %s: Meta reports %d%% of the Page's call budget used; Kongkow sends no write at %d%% or more",
			store.ShowName(s.d.Name), s.usage.Most(), facebookUsageStop))
		sd.fromMeta(s.header, "", "Page")
		return sd
	}
	return nil
}

// warning is what a high usage says, or "".
func (s *fbSession) warning() string {
	if s.usage != nil && s.usage.Most() >= facebookUsageWarn {
		return string(out.Sayf("Meta reports %d%% of the Page's call budget used", s.usage.Most()))
	}
	return ""
}

// facebookLogin opens a session with d's Page token, for the Page d holds.
func facebookLogin(d *store.Channel, resolve ResolveToken) (*fbSession, string, error) {
	login, err := needLogin(d, resolve, "Page access token")
	if err != nil {
		return nil, "", err
	}
	if d.Page == nil || !fbID.MatchString(d.Page.ID) {
		return nil, "", out.Errorf("facebook: channel %s holds no Page ID Kongkow uses; a person adds the channel again", store.ShowName(d.Name))
	}
	return &fbSession{d: d, tok: login.Value}, d.Page.ID, nil
}

type fbMe struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// who asks /me for the Page of the token.
func (s *fbSession) who(ctx context.Context) (*fbMe, error) {
	var me fbMe
	if err := s.call(ctx, fbCall{method: http.MethodGet, path: "/me?fields=id,name", dst: &me}); err != nil {
		return nil, err
	}
	id, err := fbGetID(fbID, "Page ID", me.ID)
	if err != nil {
		return nil, err
	}
	me.ID, me.Name = id, cleanFeedText(me.Name, true)
	return &me, nil
}

// debug asks Meta's debug_token about the session's token. Meta takes it
// in the query (input_token), so errors name the path only.
func (s *fbSession) debug(ctx context.Context) (*tokenFacts, error) {
	var res debugAnswer
	if err := s.call(ctx, fbCall{method: http.MethodGet, path: "/debug_token?" + url.Values{"input_token": {s.tok}}.Encode(), dst: &res}); err != nil {
		return nil, err
	}
	f := res.facts()
	if !f.Valid {
		return nil, &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED",
			"the Page token was invalidated; run kongkow credential token edit NAME --exchange --page PAGE_ID", "facebook: Meta says the token is not valid")}
	}
	return f, nil
}

// FacebookPage asks Meta which Page d's token posts as, for `channel
// facebook add`.
func FacebookPage(ctx context.Context, d *store.Channel, resolve ResolveToken) (*store.Page, error) {
	login, err := needLogin(d, resolve, "Page access token")
	if err != nil {
		return nil, err
	}
	me, err := (&fbSession{d: d, tok: login.Value}).who(ctx)
	if err != nil {
		return nil, err
	}
	return &store.Page{ID: me.ID, Name: me.Name}, nil
}

// FacebookExchange swaps a short-lived user token for a long-lived one,
// and that for the access token of Page page, which it returns. Meta takes
// the app secret and the short token in the query of the exchange, so its
// address is never shown. Neither user token nor the secret is kept.
func FacebookExchange(ctx context.Context, short, appID, secret, page string) (string, error) {
	if !fbID.MatchString(appID) {
		return "", out.Usage("the app ID must be the digits of the Meta app's ID")
	}
	if !fbID.MatchString(page) {
		return "", out.Usage("--page must be the digits of the Page's ID")
	}
	path := "/" + facebookVersion + "/oauth/access_token"
	q := url.Values{"grant_type": {"fb_exchange_token"}, "client_id": {appID}, "client_secret": {secret}, "fb_exchange_token": {short}}
	var a tokenAnswer
	if _, err := graphDo(ctx, graphReq{network: "facebook", method: http.MethodGet, url: facebookBase + path + "?" + q.Encode(),
		shown: facebookBase + path, hidden: []string{short, secret}, dst: &a, timeout: facebookCallTime, refuse: facebookError(false, true)}); err != nil {
		return "", err
	}
	if a.AccessToken == "" {
		return "", &refused{out.Errorf("facebook: the exchange answer holds no token")}
	}
	// /me/accounts pages its list: small pages keep each answer under the
	// 64 KiB cap, and the cursor is followed until the Page is found.
	path = "/" + facebookVersion + "/me/accounts"
	after := ""
	for range facebookAccountPages {
		q := url.Values{"fields": {"id,name,access_token,tasks"}, "limit": {strconv.Itoa(facebookAccountLimit)}}
		if after != "" {
			q.Set("after", after)
		}
		var res struct {
			Data []struct {
				ID          string `json:"id"`
				AccessToken string `json:"access_token"`
			} `json:"data"`
			Paging fbPaging `json:"paging"`
		}
		if _, err := graphDo(ctx, graphReq{network: "facebook", method: http.MethodGet, url: facebookBase + path + "?" + q.Encode(),
			shown: facebookBase + path, tok: a.AccessToken, hidden: []string{short, secret}, dst: &res, timeout: facebookCallTime,
			refuse: facebookError(false, false)}); err != nil {
			return "", err
		}
		for _, p := range res.Data {
			if p.ID == page && p.AccessToken != "" {
				return p.AccessToken, nil
			}
		}
		if after = res.Paging.after(); after == "" {
			break
		}
	}
	return "", out.Usage("the token manages no Page with ID %s; give --page the ID of a Page you have a role on", page)
}

// --- test, info ---

func testFacebook(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Result, error) {
	s, page, err := facebookLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	facts, err := s.debug(ctx)
	if err != nil {
		return nil, err
	}
	me, err := s.who(ctx)
	if err != nil {
		return nil, err
	}
	r := &Result{Channel: d.Name, Provider: d.Provider, To: me.Name, Detail: "page " + me.Name + " (" + me.ID + ")",
		Scopes: facts.Scopes, DataAccessExpiresAt: facts.DataAccessExpiry, Usage: s.usage, Warning: s.warning()}
	if me.ID != page {
		r.Warning = joinWarning(r.Warning, "the token belongs to another Page than the one the channel was added with; a person adds the channel again")
	}
	return r, nil
}

func facebookInfo(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Info, error) {
	s, _, err := facebookLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := s.who(ctx)
	if err != nil {
		return nil, err
	}
	i := &Info{Account: me.Name, Images: maxImages, ImageBytes: facebookImageSize, APIVersion: facebookVersion, Usage: s.usage, Warning: s.warning()}
	if facts, err := s.debug(ctx); err == nil {
		i.Scopes = facts.Scopes
	}
	return i, nil
}

// --- publish ---

// facebookLink is the link a text post sends as link, for Meta's preview:
// the first link of the text, none with images or --no-card.
func facebookLink(text string, c Content, images int) string {
	if images > 0 || c.NoCard {
		return ""
	}
	if links := uniqueLinks(text); len(links) > 0 {
		return links[0]
	}
	return ""
}

// facebookCheck is what a Facebook post passes before any call.
func facebookCheck(d *store.Channel, c Content) ([]image, error) {
	if strings.TrimSpace(c.Title+c.Body) == "" && len(c.Media) == 0 {
		return nil, out.Usage("a facebook post needs text, a link or an image (channel %s)", store.ShowName(d.Name))
	}
	imgs, err := loadImages(d, c)
	if err != nil {
		return nil, out.Errf(out.ExitUsage, "MEDIA_NOT_ALLOWED", "change the images with `kongkow post edit NAME --media a.jpg,b.png`", "%v", err)
	}
	return imgs, nil
}

// FacebookPlan is what a dry run says of c on d. It sends nothing to Meta.
func FacebookPlan(d *store.Channel, c Content) (string, error) {
	imgs, err := facebookCheck(d, c)
	if err != nil {
		return "", err
	}
	text := postText(d, c)
	switch {
	case len(imgs) == 1:
		return "1 image, uploaded unpublished then attached to one post; Facebook makes no link preview for a post with images", nil
	case len(imgs) > 1:
		return string(out.Sayf("%d images, uploaded unpublished then attached to one post; Facebook makes no link preview for a post with images", len(imgs))), nil
	case c.NoCard && len(uniqueLinks(text)) > 0:
		return "a text post; --no-card: the link stays in the text, with no preview", nil
	}
	if link := facebookLink(text, c, 0); link != "" {
		return string(out.Sayf("a text post; %s goes as its link, for Meta's preview", link)), nil
	}
	return "a text post", nil
}

// upload sends one image to the Page unpublished and returns its photo ID.
// https://developers.facebook.com/docs/graph-api/reference/page/photos/
func (s *fbSession) upload(ctx context.Context, page string, img image) (string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("source", filepath.Base(img.Path))
	if err == nil {
		_, err = part.Write(img.Data)
	}
	if err == nil {
		err = w.WriteField("published", "false")
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return "", err
	}
	var res struct {
		ID string `json:"id"`
	}
	if err := s.call(ctx, fbCall{method: http.MethodPost, path: "/" + page + "/photos", contentType: w.FormDataContentType(),
		body: buf.Bytes(), timeout: facebookUploadTime, dst: &res}); err != nil {
		return "", out.Errorf("upload %s: %w", img.Path, err)
	}
	return fbGetID(fbID, "photo ID", res.ID)
}

// facebookPermalink is the post's public link: https on facebook.com or
// www.facebook.com, or "".
func (s *fbSession) permalink(ctx context.Context, post string) string {
	var res struct {
		PermalinkURL string `json:"permalink_url"`
	}
	if err := s.call(ctx, fbCall{method: http.MethodGet, path: "/" + post + "?fields=permalink_url", dst: &res}); err != nil {
		return ""
	}
	return facebookURL(res.PermalinkURL)
}

// facebookURL keeps link when it is https on facebook.com or
// www.facebook.com.
func facebookURL(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || cleanFeedText(link, true) != link {
		return ""
	}
	if h := strings.ToLower(u.Host); h != "facebook.com" && h != "www.facebook.com" {
		return ""
	}
	return link
}

func publishFacebook(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (*Result, error) {
	imgs, err := facebookCheck(d, c)
	if err != nil {
		return nil, err
	}
	s, page, err := facebookLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	if _, err := s.who(ctx); err != nil { // reads the usage before any write
		return nil, err
	}
	if err := s.canWrite(); err != nil {
		return nil, err
	}
	text := postText(d, c)
	form := url.Values{"message": {text}}
	if link := facebookLink(text, c, len(imgs)); link != "" {
		form.Set("link", link)
	}
	for i, img := range imgs {
		id, err := s.upload(ctx, page, img)
		if err != nil {
			return nil, err
		}
		if err := s.canWrite(); err != nil {
			return nil, err
		}
		form.Set("attached_media["+strconv.Itoa(i)+"]", `{"media_fbid":"`+id+`"}`)
	}
	var res struct {
		ID string `json:"id"`
	}
	if err := s.call(ctx, fbCall{method: http.MethodPost, path: "/" + page + "/feed", post: true, dst: &res}.form(form)); err != nil {
		return nil, err
	}
	post, err := fbGetID(fbPostID, "post ID", res.ID)
	if err != nil {
		return nil, err
	}
	warning := s.warning()
	link := s.permalink(ctx, post)
	if link == "" {
		link = "https://www.facebook.com/" + post
		warning = joinWarning(warning, "posted, but Meta gave no link Kongkow trusts; the link is built from the post ID")
	}
	return &Result{Channel: d.Name, Provider: d.Provider, To: d.Page.Name, URL: link, Detail: "posted " + link, Warning: warning, Usage: s.usage}, nil
}

// --- feed ---

// fbFrom is who wrote a post or a message.
type fbFrom struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// fbPaging is the cursor part of a Graph API list.
type fbPaging struct {
	Cursors struct {
		After string `json:"after"`
	} `json:"cursors"`
	Next string `json:"next"`
}

// after is the cursor of the next page, "" at the end.
func (p fbPaging) after() string {
	if p.Next == "" || !fbCursor.MatchString(p.Cursors.After) {
		return ""
	}
	return p.Cursors.After
}

// facebookFeed reads the Page's feed edge: its own posts, visitor posts
// and public posts that tag it.
// https://developers.facebook.com/docs/graph-api/reference/page/feed/
func facebookFeed(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Feed, error) {
	s, page, err := facebookLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	q := url.Values{"fields": {"id,message,created_time,permalink_url,from,is_published"}, "limit": {strconv.Itoa(limit)}}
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
		return nil, err
	}
	f := &Feed{Posts: []FeedPost{}, NextCursor: res.Paging.after()}
	for _, p := range res.Data {
		if p.IsPublished != nil && !*p.IsPublished {
			continue
		}
		byPage := p.From.ID == page
		f.Posts = append(f.Posts, FeedPost{
			ID:         cleanFeedText(p.ID, true),
			Author:     cleanFeedText(p.From.ID, true),
			AuthorName: cleanFeedText(p.From.Name, true),
			CreatedAt:  cleanFeedText(p.CreatedTime, true),
			Text:       cleanFeedText(p.Message, false),
			URL:        facebookURL(p.PermalinkURL),
			ByPage:     &byPage,
		})
	}
	return f, nil
}

// --- messages ---

// fbMessage is one Messenger message.
type fbMessage struct {
	ID          string `json:"id"`
	CreatedTime string `json:"created_time"`
	From        fbFrom `json:"from"`
	Message     string `json:"message"`
}

func (m fbMessage) message() Message {
	return Message{
		ID:       cleanFeedText(m.ID, true),
		From:     cleanFeedText(m.From.ID, true),
		FromName: cleanFeedText(m.From.Name, true),
		SentAt:   cleanFeedText(m.CreatedTime, true),
		Text:     cleanFeedText(m.Message, false),
	}
}

// fbConversation is a conversation with its participants and messages.
type fbConversation struct {
	ID           string `json:"id"`
	UpdatedTime  string `json:"updated_time"`
	UnreadCount  int    `json:"unread_count"`
	Participants struct {
		Data []fbFrom `json:"data"`
	} `json:"participants"`
	Messages struct {
		Data []fbMessage `json:"data"`
	} `json:"messages"`
}

// facebookConversations lists the Page's Messenger conversations.
// https://developers.facebook.com/docs/messenger-platform/conversations
func facebookConversations(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Conversations, error) {
	s, page, err := facebookLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	s.messaging = true
	q := url.Values{"platform": {"messenger"}, "fields": {"id,updated_time,participants,unread_count"}, "limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		q.Set("after", cursor)
	}
	var res struct {
		Data   []fbConversation `json:"data"`
		Paging fbPaging         `json:"paging"`
	}
	if err := s.call(ctx, fbCall{method: http.MethodGet, path: "/" + page + "/conversations?" + q.Encode(), dst: &res}); err != nil {
		return nil, err
	}
	cs := &Conversations{Conversations: []Conversation{}, NextCursor: res.Paging.after()}
	for _, c := range res.Data {
		if !fbConvID.MatchString(c.ID) {
			continue // a conversation Kongkow could not name or answer
		}
		conv := Conversation{ID: c.ID, With: []string{}, Unread: max(c.UnreadCount, 0)}
		for _, p := range c.Participants.Data {
			if p.ID != page {
				if n := cleanFeedText(p.Name, true); n != "" {
					conv.With = append(conv.With, n)
				}
			}
		}
		cs.Conversations = append(cs.Conversations, conv)
	}
	return cs, nil
}

// facebookConversation reads one conversation: its participants and its
// newest messages, newest first.
func (s *fbSession) conversation(ctx context.Context, id string) (*fbConversation, error) {
	q := url.Values{"fields": {"participants,messages{id,created_time,from,to,message}"}}
	var c fbConversation
	if err := s.call(ctx, fbCall{method: http.MethodGet, path: "/" + id + "?" + q.Encode(), dst: &c}); err != nil {
		return nil, err
	}
	return &c, nil
}

func facebookMessages(ctx context.Context, d *store.Channel, resolve ResolveToken, id string, limit int) (*Messages, error) {
	s, _, err := facebookLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	s.messaging = true
	ms := &Messages{Conversation: id, Messages: []Message{}}
	if limit > facebookMessageMost {
		limit = facebookMessageMost
		ms.Warning = string(out.Sayf("Meta gives the details of the newest %d messages only; --limit was lowered to %d", facebookMessageMost, facebookMessageMost))
	}
	c, err := s.conversation(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, m := range c.Messages.Data {
		if len(ms.Messages) == limit {
			break
		}
		ms.Messages = append(ms.Messages, m.message())
	}
	return ms, nil
}

// facebookReply answers a Messenger conversation inside the 24-hour
// window, read from the conversation first: nothing is sent when the
// other person's newest message is 24 hours old or more.
// https://developers.facebook.com/docs/messenger-platform/send-messages
func facebookReply(ctx context.Context, d *store.Channel, resolve ResolveToken, id, text string) (*Reply, error) {
	s, page, err := facebookLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	s.messaging = true
	c, err := s.conversation(ctx, id)
	if err != nil {
		return nil, err
	}
	var psid string
	for _, p := range c.Participants.Data {
		if p.ID == page {
			continue
		}
		if psid != "" {
			return nil, out.Errorf("facebook: conversation %s has more than one person besides the Page", id)
		}
		if psid, err = fbGetID(fbID, "person's ID", p.ID); err != nil {
			return nil, err
		}
	}
	if psid == "" {
		return nil, out.Errorf("facebook: conversation %s has no one to reply to but the Page", id)
	}
	var last time.Time
	for _, m := range c.Messages.Data {
		if m.From.ID == psid {
			if t, err := time.Parse(facebookTimeForm, m.CreatedTime); err == nil && t.After(last) {
				last = t
			}
		}
	}
	switch {
	case last.IsZero():
		return nil, ReplyWindowClosed(id, "the person has written no message Kongkow can date")
	case facebookNow().Sub(last) >= facebookWindow:
		return nil, ReplyWindowClosed(id, out.Sayf("the person's last message is from %s, 24 hours ago or more", out.Time(last, time.RFC3339)))
	}
	if err := s.canWrite(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{"recipient": map[string]string{"id": psid}, "messaging_type": "RESPONSE", "message": map[string]string{"text": text}})
	if err != nil {
		return nil, err
	}
	var res struct {
		RecipientID string `json:"recipient_id"`
		MessageID   string `json:"message_id"`
	}
	if err := s.call(ctx, fbCall{method: http.MethodPost, path: "/" + page + "/messages", contentType: "application/json", body: body,
		post: true, lostHint: fbHintReplyLost, dst: &res}); err != nil {
		return nil, err
	}
	return &Reply{Conversation: id, ID: cleanFeedText(res.MessageID, true), To: []string{psid}}, nil
}
