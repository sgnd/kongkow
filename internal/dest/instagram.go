package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	stdimage "image"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// The Instagram API with Instagram Login, as
// docs/design/instagram-channel.md reads Meta's pages.
const (
	instagramVersion     = "v27.0" // changes only in a Kongkow release
	instagramLimit       = 2200    // caption, counted in UTF-16 units
	instagramHashtags    = 30
	instagramMentions    = 20
	instagramImageSize   = 8 << 20 // bytes per image
	instagramAlt         = 1000    // characters of alt text
	instagramPollMost    = 5 * time.Minute
	instagramMessageMost = 20 // Meta details only the newest 20 messages of a conversation
	instagramReplyBytes  = 1000
	instagramCallTime    = 30 * time.Second
	instagramWindow      = 24 * time.Hour      // the standard messaging window
	InstagramTokenLife   = 60 * 24 * time.Hour // a dashboard token's life, from when it is added
	instagramAspect      = "4:5 to 1.91:1"
	instagramUntil       = "until-" // a feed cursor Kongkow builds from the oldest item's time
)

// instagramBase is the one host an Instagram token goes to. Only tests
// change it, from _test.go.
var instagramBase = "https://graph.instagram.com"

var (
	// igConvID is what a conversation or message ID may hold; its form is
	// not confirmed in Meta's pages, so anything with / . ? % or & fails.
	igConvID = regexp.MustCompile(`^[A-Za-z0-9_=-]{1,256}$`)
	// instagramTypes are the image types Instagram takes.
	instagramTypes = map[string]bool{"image/jpeg": true}
	instagramKinds = imageKinds{instagramTypes, "a JPEG image"}
)

const (
	igHintExpired = "the Instagram token expired or was revoked; generate a new one and run kongkow credential token edit NAME"
	igHintLost    = "the post may be on Instagram; run kongkow channel instagram feed NAME before you publish again"
	igHintReply   = "the message may be sent; run kongkow channel instagram messages NAME --conversation ID before you reply again"
	igHintPerms   = "the Meta app and the token need instagram_business_basic and instagram_business_content_publish " +
		"(instagram_business_manage_messages for messages); grant them, generate a new token and run kongkow credential token edit NAME"
	igHintAdvanced = "; reading or answering people who have no role on the app may need Advanced Access for instagram_business_manage_messages, which a person requests in the App Dashboard"
)

// errNotReady is what errors.Is reports for a media_publish Meta refused
// as not ready (9007/2207027): nothing was published.
var errNotReady = errors.New("the Instagram container is not ready")

type notReady struct{ refused }

func (e *notReady) Is(target error) bool { return target == errNotReady || target == ErrRefused }

// errNoToken is a refusal that says no token was passed: only the refresh
// reads it, to send the token once more in the query.
var errNoToken = errors.New("no token was passed")

type noToken struct{ refused }

func (e *noToken) Is(target error) bool { return target == errNoToken || target == ErrRefused }

// instagramError maps a refusal to Kongkow's codes
// (docs/design/instagram-channel.md, "Errors"): subcodes first, then
// codes, then the type. messaging adds what reading other people's
// messages needs.
func instagramError(messaging bool) func(int, http.Header, []byte, ...string) error {
	return func(status int, h http.Header, raw []byte, secrets ...string) error {
		f := graphError(status, raw, secrets...)
		refuse := func(code string, exit int, hint out.Said) error { return f.refusal("instagram", exit, code, hint) }
		switch f.Subcode {
		case 2207042:
			// a moving 24-hour window has no reset time: the backoff,
			// at least an hour
			s := slow(f.errOf("instagram", out.ExitRemote, "QUOTA_REACHED", "Instagram's publishing limit for the last 24 hours is reached; try again later"))
			s.long, s.why = true, "Instagram's publishing limit for 24 hours is reached"
			return s
		case 2207051:
			return refuse("REMOTE_REFUSED", out.ExitRemote, "Instagram restricted this activity; do not retry at once")
		case 2207009:
			return refuse("MEDIA_NOT_ALLOWED", out.ExitUsage, "Meta refused the aspect ratio; Instagram takes 4:5 to 1.91:1, which Kongkow checks before sending")
		case 2207004:
			return refuse("MEDIA_NOT_ALLOWED", out.ExitUsage, "the image host serves a larger file than the local one; Instagram takes at most 8 MiB")
		case 2207005:
			return refuse("MEDIA_NOT_ALLOWED", out.ExitUsage, "Meta refused the image format; Instagram takes JPEG only")
		case 2207052:
			return refuse("MEDIA_NOT_ALLOWED", out.ExitUsage, "Meta could not fetch the image from the media base; check that the host answers outside your network")
		case 2207003:
			return refuse("REMOTE_REFUSED", out.ExitRemote, "Meta's download of the image timed out; publish again")
		case 2207027:
			return &notReady{refused{f.refusal("instagram", out.ExitRemote, "REMOTE_REFUSED", "Meta was still preparing the post after 5 minutes; publish again later")}}
		case 2207008, 2207020:
			return &expired{refused{f.refusal("instagram", out.ExitRemote, "REMOTE_REFUSED", "the Instagram container expired; publish again")}}
		}
		if f.Code == 190 {
			return refuse("REMOTE_REFUSED", out.ExitRemote, igHintExpired)
		}
		if s := f.metaSlow("instagram", h, []int{4, 17, 613, 80002}, "instagram", "account", "Meta throttles this app now; try again later"); s != nil {
			return s
		}
		switch {
		case f.Code == 10 || f.Code >= 200 && f.Code <= 299:
			hint := out.Said(igHintPerms)
			if messaging {
				hint += igHintAdvanced
			}
			return refuse("REMOTE_REFUSED", out.ExitRemote, hint)
		}
		return refuse("REMOTE_REFUSED", out.ExitRemote, "read Meta's message; a refused token is fixed by a person with kongkow credential token edit NAME")
	}
}

// igGetID reads an ID of an answer that must match re before it goes into
// a path or a body.
func igGetID(re *regexp.Regexp, what, id string) (string, error) {
	if !re.MatchString(id) {
		return "", &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "this is not an answer Kongkow knows; try again later",
			"instagram: the %s in the answer is not an ID", what)}
	}
	return id, nil
}

// --- the caption ---

// instagramCaption counts text as Kongkow checks it against Instagram's
// limits: UTF-16 units, which are never fewer than characters by any
// reading; hashtags; and mentions. A tag is '#' or '@' at the start or
// after a space, followed by a letter, a digit or '_' ('.' too for '@').
func instagramCaption(text string) (units, hashtags, mentions int) {
	units = len(utf16.Encode([]rune(text)))
	rs := []rune(text)
	for i, r := range rs {
		if i > 0 && !unicode.IsSpace(rs[i-1]) || i+1 == len(rs) {
			continue
		}
		next := rs[i+1]
		word := unicode.IsLetter(next) || unicode.IsDigit(next) || next == '_'
		switch {
		case r == '#' && word:
			hashtags++
		case r == '@' && (word || next == '.'):
			mentions++
		}
	}
	return units, hashtags, mentions
}

// checkCaption refuses a caption past Instagram's limits.
func checkCaption(text string) error {
	n, tags, at := instagramCaption(text)
	switch {
	case n > instagramLimit:
		return out.Errorf("instagram allows %d characters, counted in UTF-16 units; this post counts %d", instagramLimit, n)
	case tags > instagramHashtags:
		return out.Errorf("instagram allows %d hashtags; this post has %d", instagramHashtags, tags)
	case at > instagramMentions:
		return out.Errorf("instagram allows %d mentions (@ tags); this post has %d", instagramMentions, at)
	}
	return nil
}

// --- images ---

// instagramImageCheck refuses an image whose aspect ratio is outside 4:5
// to 1.91:1, both ends in.
func instagramImageCheck(data []byte) error {
	cfg, _, err := stdimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return out.Errorf("instagram: its size cannot be read")
	}
	w, h := int64(cfg.Width), int64(cfg.Height)
	if w*100 < h*80 || w*100 > h*191 {
		return out.Errorf("it is %dx%d; instagram takes an aspect ratio of %s", w, h, out.Said(instagramAspect))
	}
	return nil
}

// --- the session ---

// igSession is one command's calls with an Instagram token. It keeps the
// newest usage Meta reported, and refuses a write when it is too high.
type igSession struct {
	d         *store.Channel
	tok       string
	messaging bool
	usage     *Usage
	header    http.Header // the answer that reported usage
}

// igCall is one call of a session.
type igCall struct {
	method, path string // path after the version, with its query; never a secret
	contentType  string
	body         []byte
	post         bool     // media_publish or a reply: never resent
	lostHint     out.Said // what a lost answer to a post means; igHintLost when empty
	dst          any
}

func (s *igSession) call(ctx context.Context, c igCall) (int, error) {
	u := instagramBase + "/" + instagramVersion + c.path
	shown := u
	if i := strings.IndexByte(shown, '?'); i >= 0 {
		shown = shown[:i]
	}
	lost := c.lostHint
	if lost == "" {
		lost = igHintLost
	}
	var hdr http.Header
	status, err := graphDo(ctx, graphReq{network: "instagram", method: c.method, url: u, shown: shown, contentType: c.contentType,
		body: c.body, tok: s.tok, dst: c.dst, timeout: instagramCallTime, post: c.post, lostHint: lost, header: &hdr,
		refuse: instagramError(s.messaging)})
	if u := parseUsage(hdr.Get("X-Business-Use-Case-Usage")); u != nil {
		s.usage, s.header = u, hdr
	}
	return status, err
}

func (s *igSession) get(ctx context.Context, path string, dst any) error {
	_, err := s.call(ctx, igCall{method: http.MethodGet, path: path, dst: dst})
	return err
}

// canWrite refuses a write when Meta's usage is at 95% or more: a
// slow-down whose time is the instagram entry's
// estimated_time_to_regain_access.
func (s *igSession) canWrite() error {
	if s.usage != nil && s.usage.Most() >= facebookUsageStop {
		sd := slow(out.Errf(out.ExitRemote, "QUOTA_REACHED", "Meta throttles this app near its limit; try again later, or schedule this one later with --at TIME",
			"channel %s: Meta reports %d%% of the call budget used; Kongkow sends no write at %d%% or more",
			store.ShowName(s.d.Name), s.usage.Most(), facebookUsageStop))
		sd.fromMeta(s.header, "instagram", "account")
		return sd
	}
	return nil
}

// warning is what a high usage says, or "".
func (s *igSession) warning() string {
	if s.usage != nil && s.usage.Most() >= facebookUsageWarn {
		return string(out.Sayf("Meta reports %d%% of the call budget used", s.usage.Most()))
	}
	return ""
}

// igMe is the account of a token.
type igMe struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	AccountType string `json:"account_type"`
}

// who asks /me for the account of the token.
func (s *igSession) who(ctx context.Context) (*igMe, error) {
	var me igMe
	if err := s.get(ctx, "/me?fields=user_id,username,account_type", &me); err != nil {
		return nil, err
	}
	id, err := igGetID(threadsID, "user ID", me.UserID)
	if err != nil {
		return nil, err
	}
	me.UserID, me.Username, me.AccountType = id, cleanFeedText(me.Username, true), cleanFeedText(me.AccountType, true)
	return &me, nil
}

// quota reads the account's publishing limit.
func (s *igSession) quota(ctx context.Context, uid string) (*Quota, error) {
	var res struct {
		Data []struct {
			QuotaUsage json.Number `json:"quota_usage"`
			Config     struct {
				QuotaTotal json.Number `json:"quota_total"`
			} `json:"config"`
		} `json:"data"`
	}
	if err := s.get(ctx, "/"+uid+"/content_publishing_limit?fields=quota_usage,config", &res); err != nil {
		return nil, err
	}
	if len(res.Data) == 0 {
		return nil, &refused{out.Errorf("instagram: the publishing limit answer is empty")}
	}
	used, err1 := strconv.Atoi(res.Data[0].QuotaUsage.String())
	total, err2 := strconv.Atoi(res.Data[0].Config.QuotaTotal.String())
	if err1 != nil || err2 != nil || used < 0 || total <= 0 {
		return nil, &refused{out.Errorf("instagram: the publishing limit answer has no numbers Kongkow can read")}
	}
	return &Quota{Used: used, Total: total, Window: "rolling 24 hours"}, nil
}

// --- the token ---

// instagramRefresh asks for a new long-lived token for tok, with tok in
// the Authorization header. Only a 400 or 401 that says no token was
// passed sends it once more in the query; code 190 is an expired token.
func instagramRefresh(ctx context.Context, tok string) (string, time.Time, error) {
	u := instagramBase + "/refresh_access_token?grant_type=ig_refresh_token"
	var a tokenAnswer
	_, err := graphDo(ctx, graphReq{network: "instagram", method: http.MethodGet, url: u, shown: u, tok: tok, dst: &a, timeout: instagramCallTime,
		refuse: func(status int, h http.Header, raw []byte, secrets ...string) error {
			if noTokenPassed(status, graphError(status, raw, secrets...)) {
				return &noToken{refused{out.Errorf("instagram: Meta says no token was passed")}}
			}
			return instagramError(false)(status, h, raw, secrets...)
		}})
	if errors.Is(err, errNoToken) {
		return instagramRefreshQuery(ctx, instagramBase, tok)
	}
	if err != nil {
		return "", time.Time{}, err
	}
	return a.token()
}

// noTokenPassed says whether a refusal says the request carried no token:
// a 400 or 401 with Graph code 104 ("An access token is required") or
// 2500 ("An active access token must be used"). Code 190 never is.
func noTokenPassed(status int, f graphFault) bool {
	return (status == http.StatusBadRequest || status == http.StatusUnauthorized) && (f.Code == 104 || f.Code == 2500)
}

// instagramRefreshQuery is the refresh with the token in the query, as
// Meta documents it. The address of this one request is never shown:
// errors name the host and the path only.
func instagramRefreshQuery(ctx context.Context, base, tok string) (string, time.Time, error) {
	path := base + "/refresh_access_token"
	u := path + "?" + url.Values{"grant_type": {"ig_refresh_token"}, "access_token": {tok}}.Encode()
	var a tokenAnswer
	if _, err := graphDo(ctx, graphReq{network: "instagram", method: http.MethodGet, url: u, shown: path, hidden: []string{tok}, dst: &a,
		timeout: instagramCallTime, refuse: instagramError(false)}); err != nil {
		return "", time.Time{}, err
	}
	return a.token()
}

// token is the refreshed value and when it expires.
func (a *tokenAnswer) token() (string, time.Time, error) {
	if a.AccessToken == "" {
		return "", time.Time{}, &refused{out.Errorf("instagram: the refresh answer holds no token")}
	}
	return a.AccessToken, a.expires(), nil
}

// instagramLogin opens a session with d's token, refreshed first when it
// is due: at least 24 hours old and fewer than 30 days left. A failed
// refresh keeps the old token while it is valid and says so in warning.
func instagramLogin(ctx context.Context, d *store.Channel, resolve ResolveToken) (s *igSession, login Login, warning string, err error) {
	login, err = needLogin(d, resolve, "access token")
	if err != nil {
		return nil, Login{}, "", err
	}
	now := threadsNow()
	due := !login.ExpiresAt.IsZero() && login.ExpiresAt.After(now) &&
		now.Sub(login.UpdatedAt) >= threadsRefreshAge && login.ExpiresAt.Sub(now) < threadsRefreshDue
	if due && SaveRefreshed != nil {
		tok, exp, err := instagramRefresh(ctx, login.Value)
		if err == nil {
			host, _ := CredentialHost(d)
			err = SaveRefreshed(d.Credential, d.Provider, host, tok, login.UpdatedAt, exp)
		}
		if err != nil {
			warning = "the token refresh failed, the old token was used: " + out.Plain(err)
		} else {
			login.Value, login.ExpiresAt, login.UpdatedAt = tok, exp, now
		}
	}
	return &igSession{d: d, tok: login.Value}, login, warning, nil
}

// InstagramAccount asks Meta which account d's token posts as, for
// `channel instagram add`.
func InstagramAccount(ctx context.Context, d *store.Channel, resolve ResolveToken) (*store.Account, error) {
	login, err := needLogin(d, resolve, "access token")
	if err != nil {
		return nil, err
	}
	me, err := (&igSession{d: d, tok: login.Value}).who(ctx)
	if err != nil {
		return nil, err
	}
	return &store.Account{ID: me.UserID, Username: me.Username}, nil
}

// --- test, info ---

func testInstagram(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Result, error) {
	s, login, warning, err := instagramLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := s.who(ctx)
	if err != nil {
		return nil, err
	}
	if me.AccountType != "" && me.AccountType != "Business" && me.AccountType != "Media_Creator" {
		return nil, &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED",
			"turn the account into a professional account (Business or Creator) in the Instagram app",
			"instagram: the account is not a professional account (account_type %s)", me.AccountType)}
	}
	q, err := s.quota(ctx, me.UserID)
	if err != nil {
		return nil, err
	}
	detail := "account @" + me.Username + " " + me.UserID
	if me.AccountType != "" {
		detail += " (" + me.AccountType + ")"
	}
	if d.Account != nil && d.Account.ID != me.UserID {
		warning = joinWarning(warning, "the token belongs to another account than the one the channel was added with; a person adds the channel again")
	}
	return &Result{Channel: d.Name, Provider: d.Provider, To: "@" + me.Username, Detail: detail, Warning: joinWarning(warning, s.warning()),
		TokenExpiresAt: login.ExpiresAt, TokenRefreshedAt: login.UpdatedAt, PostsToday: q, Usage: s.usage}, nil
}

func instagramInfo(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Info, error) {
	s, login, _, err := instagramLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := s.who(ctx)
	if err != nil {
		return nil, err
	}
	q, err := s.quota(ctx, me.UserID)
	if err != nil {
		return nil, err
	}
	i := &Info{Account: "@" + me.Username, TextLimit: instagramLimit, Hashtags: instagramHashtags, Mentions: instagramMentions,
		Images: maxImages, ImageBytes: instagramImageSize, ImageTypes: []string{"image/jpeg"}, AspectRatio: instagramAspect,
		APIVersion: instagramVersion, PostsToday: q, Usage: s.usage, Warning: s.warning()}
	if !login.ExpiresAt.IsZero() {
		exp := login.ExpiresAt
		i.TokenExpiresAt = &exp
	}
	return i, nil
}

// --- publish ---

// instagramCheck is what an Instagram post passes before any call: the
// caption and at least one image Instagram takes.
func instagramCheck(d *store.Channel, c Content) ([]image, error) {
	if err := checkCaption(postText(d, c)); err != nil {
		return nil, out.Errf(out.ExitUsage, "POST_TOO_LONG", "shorten the post with `kongkow post edit NAME`, or give the channel its own text with `kongkow post edit NAME --for CHANNEL --body TEXT`",
			"%v (channel %s)", err, store.ShowName(d.Name))
	}
	if err := CheckMedia(d, c); err != nil {
		return nil, out.Errf(out.ExitUsage, "MEDIA_NOT_ALLOWED", "change the images with `kongkow post edit NAME --media a.jpg,b.jpg`", "%v", err)
	}
	return loadImages(d, c)
}

// InstagramPlan is what a dry run says of c on d: the quota is read and
// each image URL checked against its file, and no container is made.
func InstagramPlan(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (string, error) {
	imgs, err := instagramCheck(d, c)
	if err != nil {
		return "", err
	}
	q, err := ReadQuota(ctx, d, resolve)
	if err != nil {
		return "", err
	}
	if q.Used >= q.Total {
		return "", QuotaReached(d, q, 0)
	}
	if _, err := mediaImages(ctx, d, imgs, instagramKinds); err != nil {
		return "", err
	}
	plan := "one image from " + d.MediaBase + "; it served the same bytes"
	if len(imgs) > 1 {
		plan = "carousel of " + strconv.Itoa(len(imgs)) + " images from " + d.MediaBase + "; each served the same bytes"
		if !sameRatio(imgs) {
			plan += "; the images have other ratios, and Instagram has every image of a carousel cropped to the first one's"
		}
	}
	if len(uniqueLinks(postText(d, c))) > 0 {
		plan += "; Instagram shows links in a caption as plain text"
	}
	return plan, nil
}

// sameRatio says whether every image has the first one's aspect ratio.
func sameRatio(imgs []image) bool {
	var w0, h0 int64
	for i, img := range imgs {
		cfg, _, err := stdimage.DecodeConfig(bytes.NewReader(img.Data))
		if err != nil {
			return false
		}
		w, h := int64(cfg.Width), int64(cfg.Height)
		if i == 0 {
			w0, h0 = w, h
		} else if w*h0 != h*w0 {
			return false
		}
	}
	return true
}

// container makes one container and returns its ID.
func (s *igSession) container(ctx context.Context, uid string, form url.Values) (string, error) {
	var res struct {
		ID string `json:"id"`
	}
	if _, err := s.call(ctx, igCall{method: http.MethodPost, path: "/" + uid + "/media", contentType: "application/x-www-form-urlencoded",
		body: []byte(form.Encode()), dst: &res}); err != nil {
		return "", err
	}
	return igGetID(threadsID, "container ID", res.ID)
}

// containers makes the containers of a post and returns the one to
// publish: one image, or a carousel of its items in post order.
func (s *igSession) containers(ctx context.Context, uid, caption string, imgs []image, urls []string) (string, error) {
	item := func(i int) url.Values {
		f := url.Values{"image_url": {urls[i]}}
		if imgs[i].Alt != "" {
			f.Set("alt_text", imgs[i].Alt)
		}
		return f
	}
	if len(urls) == 1 {
		f := item(0)
		f.Set("caption", caption)
		return s.container(ctx, uid, f)
	}
	var children []string
	for i := range urls {
		f := item(i)
		f.Set("is_carousel_item", "true")
		id, err := s.container(ctx, uid, f)
		if err != nil {
			return "", err
		}
		children = append(children, id)
	}
	return s.container(ctx, uid, url.Values{"media_type": {"CAROUSEL"}, "children": {strings.Join(children, ",")}, "caption": {caption}})
}

// errPublished is a container Meta already published.
var errPublished = &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "see kongkow channel instagram feed NAME",
	"instagram: this post is already on Instagram")}

// status reads a container's status_code.
func (s *igSession) status(ctx context.Context, cid string) (string, error) {
	var res struct {
		StatusCode string `json:"status_code"`
	}
	if err := s.get(ctx, "/"+cid+"?fields=status_code", &res); err != nil {
		return "", err
	}
	return res.StatusCode, nil
}

// wait polls container cid until it is FINISHED: after 2 seconds, then
// every 10 seconds, until deadline.
func (s *igSession) wait(ctx context.Context, cid string, deadline time.Time) error {
	wait := threadsPollFirst
	for {
		if err := threadsSleep(ctx, wait); err != nil {
			return err
		}
		st, err := s.status(ctx, cid)
		if err != nil {
			return err
		}
		switch st {
		case "FINISHED":
			return nil
		case "PUBLISHED":
			return errPublished
		case "ERROR":
			return &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "read Meta's message; check that the image address serves the file",
				"instagram: the container failed")}
		case "EXPIRED":
			return &expired{refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "the Instagram container expired; publish again", "instagram: the container expired")}}
		}
		if threadsNow().Add(threadsPollEvery).After(deadline) {
			return out.Errf(out.ExitTimeout, "TIMEOUT", "Meta is still preparing the post; publish again later, and Kongkow reuses the container for 24 hours",
				"instagram: the container was not ready after %s", instagramPollMost)
		}
		wait = threadsPollEvery
	}
}

// publish publishes container cid. It is sent once more only after Meta
// said it was not ready (9007/2207027), once the container is FINISHED
// within the same 5 minutes; a lost, late or unclear answer is TIMEOUT
// and never sent again: Meta documents no idempotency for it.
func (s *igSession) publish(ctx context.Context, uid, cid string, deadline time.Time) (string, error) {
	for try := 0; ; try++ {
		var res struct {
			ID string `json:"id"`
		}
		status, err := s.call(ctx, igCall{method: http.MethodPost, path: "/" + uid + "/media_publish", contentType: "application/x-www-form-urlencoded",
			body: []byte(url.Values{"creation_id": {cid}}.Encode()), post: true, dst: &res})
		switch {
		case err == nil:
			return igGetID(threadsID, "media ID", res.ID)
		case status/100 == 5:
			return "", out.Errf(out.ExitTimeout, "TIMEOUT", igHintLost, "instagram: an unclear answer to the post: %s", out.Plain(err))
		case errors.Is(err, errNotReady) && try == 0:
			if err := s.wait(ctx, cid, deadline); err != nil {
				return "", err
			}
			continue
		}
		return "", err
	}
}

// permalink is the post's public link: https on instagram.com or
// www.instagram.com, or "".
func (s *igSession) permalink(ctx context.Context, mid string) string {
	var res struct {
		Permalink string `json:"permalink"`
	}
	if err := s.get(ctx, "/"+mid+"?fields=permalink", &res); err != nil {
		return ""
	}
	return instagramURL(res.Permalink)
}

// instagramURL keeps link when it is https on instagram.com or
// www.instagram.com.
func instagramURL(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || cleanFeedText(link, true) != link {
		return ""
	}
	if h := strings.ToLower(u.Host); h != "instagram.com" && h != "www.instagram.com" {
		return ""
	}
	return link
}

// resume reads the status of a saved container: FINISHED reuses it,
// PUBLISHED refuses, and an expired or failed one is cleared so the send
// starts over (cid "").
func (s *igSession) resume(ctx context.Context, ref string, c Content) (string, error) {
	cid, err := igGetID(threadsID, "saved container ID", ref)
	if err != nil {
		return "", err
	}
	st, err := s.status(ctx, cid)
	switch {
	case errors.Is(err, errExpired):
		st = "EXPIRED"
	case err != nil:
		return "", err
	}
	clear := func() {
		if c.Prepared != nil {
			c.Prepared("")
		}
	}
	switch st {
	case "FINISHED", "IN_PROGRESS":
		return cid, nil
	case "PUBLISHED":
		clear()
		return "", errPublished
	}
	clear()
	return "", nil
}

func publishInstagram(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (*Result, error) {
	imgs, err := instagramCheck(d, c)
	if err != nil {
		return nil, err
	}
	s, _, warning, err := instagramLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := s.who(ctx)
	if err != nil {
		return nil, err
	}
	q, err := s.quota(ctx, me.UserID)
	if err != nil {
		return nil, err
	}
	if q.Used >= q.Total {
		return nil, quotaWait(QuotaReached(d, q, 0), "Instagram's publishing limit for 24 hours is reached")
	}
	if err := s.canWrite(); err != nil {
		return nil, err
	}
	cid := ""
	if c.Resume != "" {
		if cid, err = s.resume(ctx, c.Resume, c); err != nil {
			return nil, err
		}
	}
	if cid == "" {
		urls, err := mediaImages(ctx, d, imgs, instagramKinds)
		if err != nil {
			return nil, err
		}
		if cid, err = s.containers(ctx, me.UserID, postText(d, c), imgs, urls); err != nil {
			return nil, err
		}
	}
	if c.Prepared != nil {
		c.Prepared(cid)
	}
	deadline := threadsNow().Add(instagramPollMost)
	if err := s.wait(ctx, cid, deadline); err != nil {
		if (errors.Is(err, errExpired) || err == errPublished) && c.Prepared != nil {
			c.Prepared("")
		}
		return nil, err
	}
	mid, err := s.publish(ctx, me.UserID, cid, deadline)
	if err != nil {
		if errors.Is(err, errExpired) && c.Prepared != nil {
			c.Prepared("")
		}
		return nil, err
	}
	warning = joinWarning(warning, s.warning())
	link := s.permalink(ctx, mid)
	detail := "posted " + mid
	if link == "" {
		warning = joinWarning(warning, "posted, but Meta gave no link Kongkow trusts")
	} else {
		detail = "posted " + link
	}
	return &Result{Channel: d.Name, Provider: d.Provider, To: "@" + me.Username, URL: link, Detail: detail,
		Warning: warning, RemoteID: mid, Usage: s.usage}, nil
}

// --- feed ---

// instagramFeed reads the account's own media, newest first.
// https://developers.facebook.com/docs/instagram-platform/instagram-graph-api/reference/ig-user/media
func instagramFeed(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Feed, error) {
	s, _, _, err := instagramLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := s.who(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{"fields": {"id,caption,media_type,permalink,timestamp,username"}, "limit": {strconv.Itoa(limit)}}
	if until, ok := strings.CutPrefix(cursor, instagramUntil); ok {
		if _, err := strconv.ParseUint(until, 10, 63); err != nil {
			return nil, out.Errorf("--cursor must be the next_cursor of the page before")
		}
		q.Set("until", until)
	} else if cursor != "" {
		q.Set("after", cursor)
	}
	var res struct {
		Data []struct {
			ID        string  `json:"id"`
			Caption   *string `json:"caption"`
			MediaType string  `json:"media_type"`
			Permalink string  `json:"permalink"`
			Timestamp string  `json:"timestamp"`
			Username  string  `json:"username"`
		} `json:"data"`
		Paging *fbPaging `json:"paging"`
	}
	if err := s.get(ctx, "/"+me.UserID+"/media?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	f := &Feed{Posts: []FeedPost{}}
	noCaption := false
	var oldest time.Time
	for _, p := range res.Data {
		text := ""
		if p.Caption != nil {
			text = cleanFeedText(*p.Caption, false)
		} else {
			noCaption = true
		}
		f.Posts = append(f.Posts, FeedPost{
			ID:         cleanFeedText(p.ID, true),
			Author:     cleanFeedText(p.Username, true),
			AuthorName: cleanFeedText(p.Username, true),
			CreatedAt:  cleanFeedText(p.Timestamp, true),
			Text:       text,
			URL:        instagramURL(p.Permalink),
			MediaType:  cleanFeedText(p.MediaType, true),
		})
		if t, err := time.Parse(facebookTimeForm, p.Timestamp); err == nil && (oldest.IsZero() || t.Before(oldest)) {
			oldest = t
		}
	}
	switch {
	case res.Paging != nil && (res.Paging.Cursors.After != "" || res.Paging.Next != ""):
		f.NextCursor = res.Paging.after()
	case len(res.Data) == limit && !oldest.IsZero():
		// Meta's page names since and until only: the next page ends a
		// second before the oldest item of this one
		f.NextCursor = instagramUntil + strconv.FormatInt(oldest.Unix()-1, 10)
	}
	if noCaption {
		f.Warning = "Meta sent no caption for some posts; their text is empty"
	}
	return f, nil
}

// --- messages ---

// igMessage is one message's details.
type igMessage struct {
	ID          string `json:"id"`
	CreatedTime string `json:"created_time"`
	From        struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"from"`
	Message string `json:"message"`
}

func (m igMessage) message() Message {
	return Message{
		ID:       cleanFeedText(m.ID, true),
		From:     cleanFeedText(m.From.ID, true),
		FromName: cleanFeedText(m.From.Username, true),
		SentAt:   cleanFeedText(m.CreatedTime, true),
		Text:     cleanFeedText(m.Message, false),
	}
}

// messagingLogin is a messaging session and the account's IG ID.
func messagingLogin(ctx context.Context, d *store.Channel, resolve ResolveToken) (*igSession, string, error) {
	s, _, _, err := instagramLogin(ctx, d, resolve)
	if err != nil {
		return nil, "", err
	}
	s.messaging = true
	me, err := s.who(ctx)
	if err != nil {
		return nil, "", err
	}
	return s, me.UserID, nil
}

// instagramConversations lists the account's Instagram conversations.
// https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/conversations-api
func instagramConversations(ctx context.Context, d *store.Channel, resolve ResolveToken, limit int, cursor string) (*Conversations, error) {
	s, uid, err := messagingLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	q := url.Values{"platform": {"instagram"}, "limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		q.Set("after", cursor)
	}
	var res struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Paging fbPaging `json:"paging"`
	}
	if err := s.get(ctx, "/"+uid+"/conversations?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	cs := &Conversations{Conversations: []Conversation{}, NextCursor: res.Paging.after()}
	for _, c := range res.Data {
		if !igConvID.MatchString(c.ID) {
			continue // a conversation Kongkow could not name or answer
		}
		cs.Conversations = append(cs.Conversations, Conversation{ID: c.ID, With: []string{}})
	}
	return cs, nil
}

// messages reads up to most messages of conversation id, newest first:
// one call for the list, one per message.
func (s *igSession) messages(ctx context.Context, id string, most int) ([]igMessage, error) {
	var res struct {
		Messages struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"messages"`
	}
	if err := s.get(ctx, "/"+id+"?fields=messages", &res); err != nil {
		return nil, err
	}
	var ms []igMessage
	for _, m := range res.Messages.Data {
		if len(ms) == most {
			break
		}
		mid, err := igGetID(igConvID, "message ID", m.ID)
		if err != nil {
			return nil, err
		}
		var one igMessage
		if err := s.get(ctx, "/"+mid+"?fields=id,created_time,from,to,message", &one); err != nil {
			return nil, err
		}
		ms = append(ms, one)
	}
	return ms, nil
}

func instagramMessages(ctx context.Context, d *store.Channel, resolve ResolveToken, id string, limit int) (*Messages, error) {
	s, _, err := messagingLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	ms := &Messages{Conversation: id, Messages: []Message{}}
	if limit > instagramMessageMost {
		limit = instagramMessageMost
		ms.Warning = string(out.Sayf("Meta gives the details of the newest %d messages only; --limit was lowered to %d", instagramMessageMost, instagramMessageMost))
	}
	list, err := s.messages(ctx, id, limit)
	if err != nil {
		return nil, err
	}
	for _, m := range list {
		ms.Messages = append(ms.Messages, m.message())
	}
	return ms, nil
}

// instagramReply answers a conversation inside the 24-hour window, read
// from the conversation first: nothing is sent when the other person's
// newest message is 24 hours old or more.
// https://developers.facebook.com/docs/instagram-platform/instagram-api-with-instagram-login/messaging-api
func instagramReply(ctx context.Context, d *store.Channel, resolve ResolveToken, id, text string) (*Reply, error) {
	s, uid, err := messagingLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	list, err := s.messages(ctx, id, instagramMessageMost)
	if err != nil {
		return nil, err
	}
	var igsid string
	var last time.Time
	for _, m := range list {
		if m.From.ID == uid || m.From.ID == "" {
			continue
		}
		if igsid != "" && m.From.ID != igsid {
			return nil, out.Errorf("instagram: conversation %s has more than one person besides the account", id)
		}
		if igsid, err = igGetID(threadsID, "person's ID", m.From.ID); err != nil {
			return nil, err
		}
		if t, err := time.Parse(facebookTimeForm, m.CreatedTime); err == nil && t.After(last) {
			last = t
		}
	}
	switch {
	case igsid == "" || last.IsZero():
		return nil, igWindowClosed(id, "the person has written no message Kongkow can date among the newest 20")
	case threadsNow().Sub(last) >= instagramWindow:
		return nil, igWindowClosed(id, out.Sayf("the person's last message is from %s, 24 hours ago or more", out.Time(last, time.RFC3339)))
	}
	if err := s.canWrite(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{"recipient": map[string]string{"id": igsid}, "message": map[string]string{"text": text}})
	if err != nil {
		return nil, err
	}
	var res struct {
		RecipientID string `json:"recipient_id"`
		MessageID   string `json:"message_id"`
	}
	if _, err := s.call(ctx, igCall{method: http.MethodPost, path: "/" + uid + "/messages", contentType: "application/json", body: body,
		post: true, lostHint: igHintReply, dst: &res}); err != nil {
		return nil, err
	}
	return &Reply{Conversation: id, ID: cleanFeedText(res.MessageID, true), To: []string{igsid}}, nil
}

// igWindowClosed is the refusal of a reply outside Instagram's window.
func igWindowClosed(conversation string, why out.Said) error {
	return out.Errf(out.ExitPolicy, "REPLY_WINDOW_CLOSED",
		"an Instagram account may answer only within 24 hours of the person's last message; wait until they write again",
		"conversation %s: %s", conversation, why)
}
