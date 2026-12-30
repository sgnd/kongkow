package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	stdimage "image"
	_ "image/gif" // image.DecodeConfig reads the size of each kind LinkedIn takes
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// LinkedIn's member post API, as docs/design/linkedin-member-channel.md
// reads LinkedIn's pages.
const (
	linkedinVersion    = "202611"   // Linkedin-Version; changes only in a Kongkow release
	linkedinRestli     = "2.0.0"    // X-Restli-Protocol-Version
	linkedinLimit      = 3000       // UTF-16 units of the text, before escaping
	linkedinImageSize  = 10 << 20   // Kongkow's own cap per image
	linkedinPixels     = 36_152_320 // an image has fewer pixels than this
	linkedinFrames     = 250        // frames of a GIF
	linkedinAlt        = 4086       // characters of alt text
	linkedinAnswer     = 64 << 10   // bytes of an answer read
	linkedinMessage    = 300        // characters of LinkedIn's error message shown
	linkedinDayCalls   = 150        // calls per member per app, UTC day
	linkedinTokenLife  = 60 * 24 * time.Hour
	linkedinCallTime   = 30 * time.Second
	linkedinUploadTime = 60 * time.Second
	linkedinSettle     = 3 * time.Second // wait after the last upload; the status cannot be read
	linkedinCallsShown = "UTC day, counted by Kongkow"
)

// linkedinBase is the one host a LinkedIn token is sent to for API calls.
// Only tests change it, from _test.go.
var linkedinBase = "https://api.linkedin.com"

// linkedinUploadHosts are the starts (host and path) of the upload
// addresses Kongkow sends the token to: the two shapes LinkedIn's pages
// show. Only tests change it, from _test.go.
var linkedinUploadHosts = []string{"api.linkedin.com/mediaUpload/", "www.linkedin.com/dms-uploads/"}

// linkedinSleep waits d or until ctx ends; linkedinNow is the clock. Tests
// replace both.
var (
	linkedinSleep = threadsSleep
	linkedinNow   = time.Now
)

var (
	linkedinSub   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	linkedinPost  = regexp.MustCompile(`^urn:li:(share|ugcPost):[0-9]+$`)
	linkedinImage = regexp.MustCompile(`^urn:li:image:[A-Za-z0-9_-]+$`)
)

// LinkedInTokenLife is how long a LinkedIn token lasts from when it is
// made: `credential token add` and `edit` keep the add time plus this as
// an upper bound of its life.
const LinkedInTokenLife = linkedinTokenLife

// LinkedInDayCalls is the number of calls a LinkedIn member may make with
// one app in a UTC day.
const LinkedInDayCalls = linkedinDayCalls

// CallBook keeps the count of the calls made with each LinkedIn credential
// in a UTC day (docs/design/linkedin-member-channel.md, "Limits"). The CLI
// sets LinkedInCalls to its record in the store.
type CallBook interface {
	// Used is how many calls credential made on day (YYYY-MM-DD, UTC).
	Used(credential, day string) (int, error)
	// Take counts one call of credential on day before it is made. It
	// returns ErrCallBudget, and counts nothing, when limit calls are made.
	Take(credential, day string, limit int) error
}

// LinkedInCalls is the record every LinkedIn call is counted in. nil
// refuses every LinkedIn call: a count that cannot be kept is no count.
var LinkedInCalls CallBook

// ErrCallBudget is what CallBook.Take returns when the day's calls are
// made.
var ErrCallBudget = errors.New("the day's calls are made")

// LinkedInDay is the UTC day of t, as the call record keeps it.
func LinkedInDay(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// LinkedInCost is the number of calls a post with images images costs: the
// post, and for each image its start and its upload, and userinfo first
// when the channel has no member yet.
func LinkedInCost(images int, noMember bool) int {
	n := 1 + 2*images
	if noMember {
		n++
	}
	return n
}

// CallsReached is the refusal of a LinkedIn post that would pass the day's
// calls: used made, pending due the same day on channels that share the
// credential, cost of this one.
func CallsReached(channel string, used, pending, cost int) error {
	what := out.Sayf("%d of %d calls used today", used, linkedinDayCalls)
	if pending > 0 {
		what = out.Sayf("%s, %d more for posts scheduled that day", what, pending)
	}
	calls := out.Sayf("%d calls", cost)
	if cost == 1 {
		calls = "1 call"
	}
	return out.Errf(out.ExitRemote, "QUOTA_REACHED",
		"LinkedIn's daily limit resets at midnight UTC; publish after it, or schedule this one for another day with --at TIME",
		"channel %s: this needs %s of LinkedIn's daily %d (%s): %s", store.ShowName(channel), calls, linkedinDayCalls, out.Said(linkedinCallsShown), what)
}

// linkedinUsed is how many calls d's credential made today.
func linkedinUsed(d *store.Channel) (int, error) {
	if LinkedInCalls == nil {
		return 0, out.Errorf("linkedin: Kongkow keeps no count of the calls, so it makes none")
	}
	return LinkedInCalls.Used(d.Credential, LinkedInDay(linkedinNow()))
}

// linkedinTake counts one call of d's credential before it is made.
func linkedinTake(d *store.Channel) error {
	if LinkedInCalls == nil {
		return out.Errorf("linkedin: Kongkow keeps no count of the calls, so it makes none")
	}
	err := LinkedInCalls.Take(d.Credential, LinkedInDay(linkedinNow()), linkedinDayCalls)
	if errors.Is(err, ErrCallBudget) {
		return dayWait(CallsReached(d.Name, linkedinDayCalls, 0, 1))
	}
	return err
}

// linkedinLength is the length of text in UTF-16 code units: never lower
// than a count by characters.
func linkedinLength(text string) int { return len(utf16.Encode([]rune(text))) }

// linkedinReserved are the characters of LinkedIn's little text format
// that are escaped with a backslash.
const linkedinReserved = `|{}@[]()<>#\*_~`

// linkedinEscape escapes every reserved character of the little text
// format in text, and the fullwidth hashtag sign. A '#' at the start or
// after whitespace, followed by a letter or a digit, stays: it makes a
// hashtag. An '@' is always escaped: Kongkow makes no mentions.
func linkedinEscape(text string) string {
	rs := []rune(text)
	var b strings.Builder
	for i, r := range rs {
		switch {
		case r == '#' && (i == 0 || unicode.IsSpace(rs[i-1])) && i+1 < len(rs) && (unicode.IsLetter(rs[i+1]) || unicode.IsDigit(rs[i+1])):
			b.WriteRune(r)
		case r == '\uFF03' || strings.ContainsRune(linkedinReserved, r):
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// linkedinUploadOK says whether u is an upload address Kongkow sends the
// token to: https, no user info, and its host and path start in
// linkedinUploadHosts.
func linkedinUploadOK(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Host == "" {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." || seg == "." {
			return false
		}
	}
	at := strings.ToLower(u.Host) + u.Path
	for _, p := range linkedinUploadHosts {
		if strings.HasPrefix(at, p) {
			return true
		}
	}
	return false
}

// linkedinImageCheck refuses an image LinkedIn does not take: its pixels
// (width times height) and, for a GIF, its frames.
func linkedinImageCheck(data []byte, typ string) error {
	cfg, _, err := stdimage.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return out.Errorf("linkedin: its size cannot be read")
	}
	if px := int64(cfg.Width) * int64(cfg.Height); px >= linkedinPixels {
		return out.Errorf("it has %d pixels; linkedin takes fewer than %d", px, linkedinPixels)
	}
	if typ == "image/gif" {
		n, err := gifFrames(data)
		if err != nil {
			return out.Errorf("linkedin: its frames cannot be counted")
		}
		if n > linkedinFrames {
			return out.Errorf("it has more than %d frames; linkedin takes at most %d", linkedinFrames, linkedinFrames)
		}
	}
	return nil
}

var errBadGIF = errors.New("not a GIF Kongkow can read")

// gifFrames counts the image descriptors of a GIF, without decoding them.
// It stops counting past linkedinFrames.
func gifFrames(b []byte) (int, error) {
	if len(b) < 13 {
		return 0, errBadGIF
	}
	i := 13
	if b[10]&0x80 != 0 {
		i += 3 << (b[10]&7 + 1)
	}
	skip := func(i int) (int, error) { // data sub-blocks up to the empty one
		for {
			if i >= len(b) {
				return 0, errBadGIF
			}
			n := int(b[i])
			i++
			if n == 0 {
				return i, nil
			}
			i += n
		}
	}
	frames := 0
	for i < len(b) && frames <= linkedinFrames {
		var err error
		switch b[i] {
		case 0x2C: // image descriptor
			if i+10 > len(b) {
				return 0, errBadGIF
			}
			flags := b[i+9]
			i += 10
			if flags&0x80 != 0 {
				i += 3 << (flags&7 + 1)
			}
			frames++
			i, err = skip(i + 1) // the LZW code size, then the data
		case 0x21: // extension
			i, err = skip(i + 2)
		case 0x3B: // trailer
			return frames, nil
		default:
			return 0, errBadGIF
		}
		if err != nil {
			return 0, err
		}
	}
	return frames, nil
}

// --- calls ---

// liCall is one LinkedIn request.
type liCall struct {
	method, url   string
	rest          bool // a versioned REST call: the version headers go with it
	contentType   string
	body          []byte
	timeout       time.Duration
	post          bool // POST /rest/posts: never resent, a lost answer is TIMEOUT
	stored        bool // the body names the member the channel was added with
	dst           any
	headerOfReply *http.Header
}

const (
	liHintExpired = "the LinkedIn token expired or was revoked; make a new one in the Token Generator and run kongkow credential token edit NAME"
	liHintScope   = "the token lacks w_member_social, or the app lacks Share on LinkedIn; make a token with openid profile w_member_social"
	liHintMember  = "; or the token belongs to another member than the one the channel was added with: `kongkow channel linkedin test NAME` tells"
	liHintTimeout = "the post may be on LinkedIn; look at your profile before you publish again"
)

// linkedinDo counts the call for d's credential, then sends it with the
// token in the Authorization header only, follows no redirect and reads at
// most 64 KiB of JSON into c.dst. Every error is cleaned of the token.
func linkedinDo(ctx context.Context, d *store.Channel, tok string, c liCall) (err error) {
	shown := c.url
	if u, perr := url.Parse(c.url); perr == nil {
		u.RawQuery, u.Fragment = "", ""
		shown = u.String()
	}
	defer func() {
		lost := errors.Is(err, errLost)
		err = scrubErr(err, shown, tok)
		// Kongkow never resends a post: a late or lost answer is TIMEOUT
		if c.post && err != nil && (lost || errors.Is(err, ErrTimeout)) {
			err = out.Errf(out.ExitTimeout, "TIMEOUT", liHintTimeout, "linkedin: no answer to the post: %s", out.Plain(err))
		}
	}()
	if err := linkedinTake(d); err != nil {
		return err
	}
	var body io.Reader
	if c.body != nil {
		body = bytes.NewReader(c.body)
	}
	req, err := http.NewRequestWithContext(ctx, c.method, c.url, body)
	if err != nil {
		return errors.New("the request could not be made")
	}
	noReplay(req)
	if c.contentType != "" {
		req.Header.Set("Content-Type", c.contentType)
	}
	if c.rest {
		req.Header.Set("Linkedin-Version", linkedinVersion)
		req.Header.Set("X-Restli-Protocol-Version", linkedinRestli)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	client := *httpClient // no redirect is followed
	client.Timeout = c.timeout
	resp, err := client.Do(req)
	if err != nil {
		return dialOrLost(err, c.post)
	}
	defer resp.Body.Close()
	if err := redirected(resp); err != nil {
		return &refused{err}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, linkedinAnswer+1))
	if err != nil {
		return dialOrLost(err, c.post)
	}
	if len(raw) > linkedinAnswer {
		return &refused{out.Errorf("linkedin: the answer is longer than %d bytes", linkedinAnswer)}
	}
	if resp.StatusCode/100 != 2 {
		return liWait(d, linkedinError(resp.StatusCode, raw, tok, c.stored), resp.Header)
	}
	if c.headerOfReply != nil {
		*c.headerOfReply = resp.Header
	}
	if c.dst != nil {
		if err := json.Unmarshal(raw, c.dst); err != nil {
			return &refused{out.Errorf("linkedin: could not read the answer")}
		}
	}
	return nil
}

// liWait gives the time of a LinkedIn 429: Retry-After when sent; else
// the next midnight UTC when Kongkow's own count of d's calls is spent,
// and the backoff when it is not, as a 429 under the daily limit is
// LinkedIn's "infrastructure protection", which states no length
// (https://learn.microsoft.com/en-us/linkedin/shared/api-guide/concepts/rate-limits).
func liWait(d *store.Channel, err error, h http.Header) error {
	s := asSlow(err)
	if s == nil || s.fromRetryAfter(h) {
		return err
	}
	if used, uerr := linkedinUsed(d); uerr == nil && used >= linkedinDayCalls {
		s.kind = waitMidnight
	}
	return err
}

// errLost marks a post call whose answer was lost after it was sent: the
// post may exist.
var errLost = errors.New("the answer was lost")

// dialOrLost keeps err, and marks one of the post call that did not fail
// at connecting: the request may have been written.
func dialOrLost(err error, post bool) error {
	if !post {
		return err
	}
	var op *net.OpError
	var dns *net.DNSError
	if errors.As(err, &dns) || errors.As(err, &op) && op.Op == "dial" {
		return err
	}
	return &lostAnswer{err}
}

// lostAnswer is an error of the post call after the request may have
// been written.
type lostAnswer struct{ error }

func (e *lostAnswer) Unwrap() error        { return e.error }
func (e *lostAnswer) Is(target error) bool { return target == errLost }

// linkedinError maps a refusal to Kongkow's codes
// (docs/design/linkedin-member-channel.md, "Errors"). The message is
// cleaned: control characters out, the token hidden. stored says the call
// named the member the channel was added with, who may not be the token's.
func linkedinError(status int, raw []byte, tok string, stored bool) error {
	var e struct {
		Message          string `json:"message"`
		ServiceErrorCode int    `json:"serviceErrorCode"`
		Status           int    `json:"status"`
	}
	_ = json.Unmarshal(raw, &e)
	msg := cleanFeedText(hide(strings.TrimSpace(e.Message), tok), true)
	if r := []rune(msg); len(r) > linkedinMessage {
		msg = string(r[:linkedinMessage])
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	what := out.Sayf("linkedin: %s (HTTP %d, serviceErrorCode %d)", msg, status, e.ServiceErrorCode)
	refuse := func(code string, exit int, hint out.Said) error {
		return &refused{out.Errf(exit, code, hint, "%s", what)}
	}
	switch {
	case status == http.StatusUnauthorized:
		return refuse("REMOTE_REFUSED", out.ExitRemote, liHintExpired)
	case status == http.StatusForbidden:
		hint := out.Said(liHintScope)
		if stored {
			hint += liHintMember
		}
		return refuse("REMOTE_REFUSED", out.ExitRemote, hint)
	case status == http.StatusTooManyRequests:
		return slow(out.Errf(out.ExitRemote, "QUOTA_REACHED", "LinkedIn's daily limit is reached; it resets at midnight UTC", "%s", what))
	case status == http.StatusUpgradeRequired:
		return refuse("REMOTE_REFUSED", out.ExitRemote, "this Kongkow uses a LinkedIn API version that LinkedIn retired; update Kongkow")
	case status == http.StatusBadRequest && strings.Contains(e.Message, "FIELD_LENGTH_TOO_LONG"):
		return refuse("POST_TOO_LONG", out.ExitUsage, "shorten the post with `kongkow post edit NAME`, or give the channel its own text with `kongkow post edit NAME --for CHANNEL --body TEXT`")
	case status == http.StatusConflict:
		return refuse("REMOTE_REFUSED", out.ExitRemote, "a write conflict; publish again")
	case status/100 == 5:
		return refuse("REMOTE_REFUSED", out.ExitRemote, "LinkedIn failed; Kongkow does not resend a post, so look at your profile, then publish again")
	}
	return refuse("REMOTE_REFUSED", out.ExitRemote, "read LinkedIn's message; a refused token is fixed by a person with kongkow credential token edit NAME")
}

// linkedinLogin is d's token, refused before any call when its ExpiresAt
// has passed.
func linkedinLogin(d *store.Channel, resolve ResolveToken) (Login, error) {
	login, err := needLogin(d, resolve, "access token")
	if err != nil {
		return Login{}, err
	}
	if !login.ExpiresAt.IsZero() && !linkedinNow().Before(login.ExpiresAt) {
		return Login{}, &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", liHintExpired,
			"linkedin: the token of channel %s expired by %s", store.ShowName(d.Name), out.Time(login.ExpiresAt, time.DateOnly))}
	}
	return login, nil
}

type linkedinMe struct {
	Sub  string `json:"sub"`
	Name string `json:"name"`
}

// linkedinWho asks userinfo for the member's ID and name.
func linkedinWho(ctx context.Context, d *store.Channel, tok string) (*linkedinMe, error) {
	var me linkedinMe
	if err := linkedinDo(ctx, d, tok, liCall{method: http.MethodGet, url: linkedinBase + "/v2/userinfo", timeout: linkedinCallTime, dst: &me}); err != nil {
		return nil, err
	}
	if !linkedinSub.MatchString(me.Sub) {
		return nil, &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "this is not an answer Kongkow knows; try again later",
			"linkedin: the member ID in the userinfo answer is not one Kongkow uses")}
	}
	me.Name = cleanFeedText(me.Name, true)
	return &me, nil
}

func linkedinPerson(sub string) string { return "urn:li:person:" + sub }

// LinkedInMember asks LinkedIn for the member ID of d's token, for
// `channel linkedin add`.
func LinkedInMember(ctx context.Context, d *store.Channel, resolve ResolveToken) (string, error) {
	login, err := linkedinLogin(d, resolve)
	if err != nil {
		return "", err
	}
	me, err := linkedinWho(ctx, d, login.Value)
	if err != nil {
		return "", err
	}
	return me.Sub, nil
}

// linkedinUpload starts the upload of img for the member and sends its
// bytes, and returns the image URN.
func linkedinUpload(ctx context.Context, d *store.Channel, tok, sub string, img image) (string, error) {
	body, err := json.Marshal(map[string]any{"initializeUploadRequest": map[string]string{"owner": linkedinPerson(sub)}})
	if err != nil {
		return "", err
	}
	var res struct {
		Value struct {
			UploadURL          string `json:"uploadUrl"`
			Image              string `json:"image"`
			UploadURLExpiresAt int64  `json:"uploadUrlExpiresAt"`
		} `json:"value"`
	}
	if err := linkedinDo(ctx, d, tok, liCall{method: http.MethodPost, url: linkedinBase + "/rest/images?action=initializeUpload", rest: true,
		contentType: "application/json", body: body, timeout: linkedinCallTime, stored: d.Member != "", dst: &res}); err != nil {
		return "", err
	}
	if !linkedinImage.MatchString(res.Value.Image) {
		return "", &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "this is not an answer Kongkow knows; try again later",
			"linkedin: the image ID in the answer is not one Kongkow uses")}
	}
	if !linkedinUploadOK(res.Value.UploadURL) {
		return "", &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "LinkedIn returned an upload address Kongkow does not send the token to",
			"linkedin: the upload address for %s is not on a LinkedIn upload host", img.Path)}
	}
	if err := linkedinDo(ctx, d, tok, liCall{method: http.MethodPut, url: res.Value.UploadURL, contentType: img.Type,
		body: img.Data, timeout: linkedinUploadTime}); err != nil {
		return "", out.Errorf("upload %s: %w", img.Path, err)
	}
	return res.Value.Image, nil
}

type liMedia struct {
	ID      string `json:"id"`
	AltText string `json:"altText,omitempty"`
}

type liMulti struct {
	Images []liMedia `json:"images"`
}

type liContent struct {
	Media      *liMedia `json:"media,omitempty"`
	MultiImage *liMulti `json:"multiImage,omitempty"`
}

type liDistribution struct {
	FeedDistribution string `json:"feedDistribution"`
}

type liPostBody struct {
	Author                    string         `json:"author"`
	Commentary                string         `json:"commentary"`
	Visibility                string         `json:"visibility"`
	Distribution              liDistribution `json:"distribution"`
	Content                   *liContent     `json:"content,omitempty"`
	LifecycleState            string         `json:"lifecycleState"`
	IsReshareDisabledByAuthor bool           `json:"isReshareDisabledByAuthor"`
}

// LinkedInVisibility is the visibility of d's posts: public or
// connections.
func LinkedInVisibility(d *store.Channel) string {
	if d.Visibility == "" {
		return "public"
	}
	return d.Visibility
}

// CheckLinkedInVisibility refuses a --visibility other than public or
// connections; "" is public.
func CheckLinkedInVisibility(v string) error {
	switch v {
	case "", "public", "connections":
		return nil
	}
	return out.Usage("--visibility %s: give public or connections", out.Quote(v))
}

// linkedinCheck is what a LinkedIn post passes before any call: the text,
// the images, and the day's calls.
func linkedinCheck(d *store.Channel, c Content) ([]image, int, int, error) {
	if err := CheckLength(d, c); err != nil {
		return nil, 0, 0, out.Errf(out.ExitUsage, "POST_TOO_LONG",
			"shorten the post with `kongkow post edit NAME`, or give the channel its own text with `kongkow post edit NAME --for CHANNEL --body TEXT`",
			"%v (channel %s)", err, store.ShowName(d.Name))
	}
	if err := CheckLinkedInVisibility(d.Visibility); err != nil {
		return nil, 0, 0, err
	}
	imgs, err := loadImages(d, c)
	if err != nil {
		return nil, 0, 0, out.Errf(out.ExitUsage, "MEDIA_NOT_ALLOWED", "change the images with `kongkow post edit NAME --media a.jpg,b.png`", "%v", err)
	}
	used, err := linkedinUsed(d)
	if err != nil {
		return nil, 0, 0, err
	}
	cost := LinkedInCost(len(imgs), d.Member == "")
	if used+cost > linkedinDayCalls {
		return nil, 0, 0, dayWait(CallsReached(d.Name, used, 0, cost))
	}
	return imgs, used, cost, nil
}

// LinkedInPlan is what a dry run says of c on d. It makes no call and
// counts none.
func LinkedInPlan(d *store.Channel, c Content) (string, error) {
	imgs, used, cost, err := linkedinCheck(d, c)
	if err != nil {
		return "", err
	}
	var what out.Said = "a text post"
	switch len(imgs) {
	case 0:
	case 1:
		what = "1 image"
	default:
		what = out.Sayf("%d images (multi-image post)", len(imgs))
	}
	vis := out.Said("public")
	if LinkedInVisibility(d) == "connections" {
		vis = "connections"
	}
	return string(out.Sayf("%s, visibility %s; costs %d of the %d calls left today; LinkedIn makes no link card from the text",
		what, vis, cost, linkedinDayCalls-used)), nil
}

func publishLinkedIn(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (*Result, error) {
	imgs, _, _, err := linkedinCheck(d, c)
	if err != nil {
		return nil, err
	}
	login, err := linkedinLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	tok, sub, newMember := login.Value, d.Member, ""
	if sub == "" {
		me, err := linkedinWho(ctx, d, tok)
		if err != nil {
			return nil, err
		}
		sub, newMember = me.Sub, me.Sub
	} else if !linkedinSub.MatchString(sub) {
		return nil, out.Errorf("linkedin: channel %s holds a member ID Kongkow does not use; a person adds the channel again", store.ShowName(d.Name))
	}
	var media []liMedia
	for _, img := range imgs {
		urn, err := linkedinUpload(ctx, d, tok, sub, img)
		if err != nil {
			return nil, err
		}
		media = append(media, liMedia{ID: urn, AltText: img.Alt})
	}
	if len(media) > 0 {
		if err := linkedinSleep(ctx, linkedinSettle); err != nil {
			return nil, err
		}
	}
	p := liPostBody{Author: linkedinPerson(sub), Commentary: linkedinEscape(postText(d, c)),
		Visibility: strings.ToUpper(LinkedInVisibility(d)), Distribution: liDistribution{"MAIN_FEED"}, LifecycleState: "PUBLISHED"}
	switch len(media) {
	case 0:
	case 1:
		p.Content = &liContent{Media: &media[0]}
	default:
		p.Content = &liContent{MultiImage: &liMulti{Images: media}}
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var hdr http.Header
	if err := linkedinDo(ctx, d, tok, liCall{method: http.MethodPost, url: linkedinBase + "/rest/posts", rest: true,
		contentType: "application/json", body: body, timeout: linkedinCallTime, post: true, stored: d.Member != "", headerOfReply: &hdr}); err != nil {
		return nil, err
	}
	r := &Result{Channel: d.Name, Provider: d.Provider, Member: newMember}
	if id := hdr.Get("X-Restli-Id"); linkedinPost.MatchString(id) {
		r.URL = "https://www.linkedin.com/feed/update/" + id + "/"
		r.Detail = "posted " + r.URL
	} else {
		r.Detail = "posted"
		r.Warning = "posted, but LinkedIn gave no post ID Kongkow trusts, so there is no link"
	}
	return r, nil
}

// linkedinCalls is the day's calls of d's credential, as Kongkow counts
// them.
func linkedinCalls(d *store.Channel) *Quota {
	used, err := linkedinUsed(d)
	if err != nil {
		return nil
	}
	return &Quota{Used: used, Total: linkedinDayCalls, Window: linkedinCallsShown}
}

func testLinkedIn(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Result, error) {
	login, err := linkedinLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := linkedinWho(ctx, d, login.Value)
	if err != nil {
		return nil, err
	}
	r := &Result{Channel: d.Name, Provider: d.Provider, To: me.Name, Detail: "account " + me.Name,
		Member: linkedinPerson(me.Sub), TokenExpiresAt: login.ExpiresAt, CallsToday: linkedinCalls(d)}
	if d.Member != "" && d.Member != me.Sub {
		r.Warning = "the token belongs to another member than the one the channel was added with, and posts still name that one, so LinkedIn may refuse them; a person sets the credential again with channel linkedin edit --credential"
	}
	return r, nil
}

func linkedinInfo(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Info, error) {
	login, err := linkedinLogin(d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := linkedinWho(ctx, d, login.Value)
	if err != nil {
		return nil, err
	}
	i := &Info{Account: me.Name, TextLimit: linkedinLimit, Images: maxImages, ImageBytes: linkedinImageSize,
		ImagePixels: linkedinPixels - 1, APIVersion: linkedinVersion, Visibility: LinkedInVisibility(d), CallsToday: linkedinCalls(d)}
	if !login.ExpiresAt.IsZero() {
		exp := login.ExpiresAt
		i.TokenExpiresAt = &exp
	}
	return i, nil
}
