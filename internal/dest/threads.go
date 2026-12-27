package dest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// The Threads API, as docs/design/threads-channel.md reads Meta's pages.
const (
	threadsVersion    = "v1.0"
	threadsLimit      = 500     // characters, counted by threadsLength
	threadsLinks      = 5       // unique links per post
	threadsImageSize  = 8 << 20 // bytes per image
	threadsAlt        = 1000    // characters of alt text
	threadsCarousel   = 20      // images Meta takes in one carousel
	threadsAnswer     = 64 << 10
	threadsPollFirst  = 2 * time.Second
	threadsPollEvery  = 10 * time.Second
	threadsPollMost   = 3 * time.Minute
	threadsRefreshAge = 24 * time.Hour      // a token younger than this is not refreshed
	threadsRefreshDue = 30 * 24 * time.Hour // refresh when fewer days than this are left
	threadsReuseFor   = 24 * time.Hour      // a container older than this has expired
	threadsUserAgent  = "Kongkow image check"
)

// threadsBase is the one host a Threads token goes to. Only tests change
// it, from _test.go.
var threadsBase = "https://graph.threads.net"

// threadsSleep waits d or until ctx ends; tests give a fake clock with
// threadsNow.
var (
	threadsSleep = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
	threadsNow = time.Now
)

// SaveRefreshed writes a refreshed token over the old one of credential
// ref (provider and host as it was read with, read the UpdatedAt of the
// value that was refreshed) and records it in the audit
// log, without the value. The CLI sets it; nil skips the refresh.
var SaveRefreshed func(ref, provider, host, value string, read, expires time.Time) error

// threadsID is what a Threads user, container or media ID holds.
var threadsID = regexp.MustCompile(`^[0-9]{1,32}$`)

// threadsLength counts text by a rule that cannot count lower than Meta's:
// an ASCII character counts 1 and every other character its UTF-8 bytes
// (2 to 4). That is the byte length of the UTF-8 text.
func threadsLength(text string) int { return len(text) }

// textLength is the length of text as d's network counts it.
func textLength(d *store.Channel, text string) int {
	switch d.Provider {
	case store.Threads:
		return threadsLength(text)
	case store.LinkedIn:
		return linkedinLength(text)
	}
	return runeCount(text)
}

// uniqueLinks are the distinct links in text, found and trimmed as the
// Bluesky facets find them, compared case-sensitively.
func uniqueLinks(text string) []string {
	var links []string
	for _, m := range linkRe.FindAllStringIndex(text, -1) {
		l := strings.TrimRight(text[m[0]:m[1]], ".,;:!?)'")
		if !slices.Contains(links, l) {
			links = append(links, l)
		}
	}
	return links
}

// ErrTooManyLinks is what errors.Is reports for a post with more unique
// links than the network takes.
var ErrTooManyLinks = errors.New("too many links")

// CheckLinks says whether c has no more unique links than d's network
// takes. Only Threads has such a limit.
func CheckLinks(d *store.Channel, c Content) error {
	if d.Provider != store.Threads {
		return nil
	}
	if n := len(uniqueLinks(postText(d, c))); n > threadsLinks {
		return out.Errf(out.ExitUsage, "TOO_MANY_LINKS",
			"remove links with `kongkow post edit NAME`, or give the channel its own text with `kongkow post edit NAME --for CHANNEL --body TEXT`",
			"threads takes at most %d unique links in a post; this post has %d (channel %s)", threadsLinks, n, store.ShowName(d.Name))
	}
	return nil
}

// --- the media base and the image check ---

// CheckMediaBase checks a --media-base address and returns it ending in
// "/": https, no user name or password, no query or fragment, no IP
// literal, and a host whose every address is public, under the link
// card's rules.
func CheckMediaBase(ctx context.Context, raw string) (string, error) {
	bad := func(why string) error {
		return out.Usage("--media-base %s: %s", out.Quote(raw), why)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", bad("it must be the https address of a folder, like https://media.example.com/k/")
	}
	switch {
	case u.Scheme != "https":
		return "", bad("it must use https")
	case u.User != nil:
		return "", bad("it holds a user name or password")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#"):
		return "", bad("it holds a query or a fragment; a signed or expiring link leaks and stops working")
	}
	host := strings.Trim(u.Hostname(), "[]")
	if _, err := netip.ParseAddr(host); err == nil {
		return "", bad("it is an IP address; give a host name")
	}
	lctx, cancel := context.WithTimeout(ctx, cardTimeout)
	defer cancel()
	ips, err := cardFetch.resolve.LookupNetIP(lctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return "", bad("its host does not resolve")
	}
	for _, ip := range ips {
		if !cardFetch.allowed(netip.AddrPortFrom(ip.Unmap(), 443)) {
			return "", bad("its host resolves to an address that is not public")
		}
	}
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	u.RawPath = ""
	return u.String(), nil
}

// threadsImageURL is the public address of a post's image: the channel's
// media base and the file's base name, percent-encoded.
func threadsImageURL(base, path string) string {
	return base + url.PathEscape(filepath.Base(path))
}

// threadsImages are the image URLs Meta gets for imgs, after Kongkow has
// fetched each and found the same bytes as the local file.
func threadsImages(ctx context.Context, d *store.Channel, imgs []image) ([]string, error) {
	if len(imgs) == 0 {
		return nil, nil
	}
	if d.MediaBase == "" {
		return nil, out.Errf(out.ExitUsage, "MEDIA_NOT_ALLOWED", "a person sets one with `kongkow channel threads edit NAME --media-base URL`",
			"channel %s has no --media-base, and Threads fetches images from a public address", store.ShowName(d.Name))
	}
	var urls []string
	for _, img := range imgs {
		u := threadsImageURL(d.MediaBase, img.Path)
		if err := cardFetch.checkImage(ctx, u, img.Data); err != nil {
			return nil, out.Errf(out.ExitUsage, "MEDIA_NOT_ALLOWED",
				"put the file at its address on the image host, or change the images with `kongkow post edit NAME --media a.jpg,b.png`",
				"media %s at %s: %v", img.Path, u, err)
		}
		urls = append(urls, u)
	}
	return urls, nil
}

// checkImage fetches u under the link card's rules, with no credential,
// and says whether it served want: a 2xx answer, JPEG or PNG, at most
// 8 MiB, and the same SHA-256. It proves only what this fetch got.
func (f *cardFetcher) checkImage(ctx context.Context, raw string, want []byte) error {
	ctx, cancel := context.WithTimeout(ctx, cardTimeout)
	defer cancel()
	u, err := url.Parse(raw)
	if err != nil {
		return out.Errorf("the address is not a URL")
	}
	r, err := f.do(ctx, u, threadsImageSize, http.Header{"User-Agent": {threadsUserAgent}})
	if err != nil {
		return out.Errorf("%s", cardReason(err))
	}
	if r.Status/100 != 2 {
		return out.Errorf("the image host answered %d", r.Status)
	}
	if r.Cut {
		return out.Errorf("the image host serves more than %d bytes", threadsImageSize)
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "image/jpeg" && mt != "image/png" {
		return out.Errorf("the image host says it is %s, not a JPEG or PNG image", out.Quote(mt))
	}
	if sha256.Sum256(r.Body) != sha256.Sum256(want) {
		return out.Errorf("the image host serves other bytes than the file")
	}
	return nil
}

// --- calls ---

// threadsCall sends one request to the Threads API with the token in the
// Authorization header only, and reads at most 64 KiB of JSON into dst.
// form goes as a form body; the path carries no secret. A redirect is not
// followed. The HTTP status is returned with the error.
func threadsCall(ctx context.Context, method, path string, form url.Values, tok string, dst any, hidden ...string) (int, error) {
	u := threadsBase + "/" + threadsVersion + path
	return threadsDo(ctx, method, u, u, form, tok, dst, false, hidden...)
}

// threadsDo is threadsCall for a full address. shown is the address an
// error may name: the address without its query when the query holds a
// secret. exchange chooses the error words of the token exchange.
func threadsDo(ctx context.Context, method, u, shown string, form url.Values, tok string, dst any, exchange bool, hidden ...string) (status int, err error) {
	secrets := append([]string{tok}, hidden...)
	defer func() { err = scrubErr(err, shown, secrets...) }()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return 0, errors.New("the request could not be made")
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, err // scrubErr puts shown in place of the address
	}
	defer resp.Body.Close()
	if err := redirected(resp); err != nil {
		return resp.StatusCode, err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, threadsAnswer+1))
	if err != nil {
		return resp.StatusCode, err
	}
	if len(raw) > threadsAnswer {
		return resp.StatusCode, out.Errorf("threads: the answer is longer than %d bytes", threadsAnswer)
	}
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, threadsError(resp.StatusCode, raw, exchange, secrets...)
	}
	if dst != nil {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(dst); err != nil {
			return resp.StatusCode, out.Errorf("threads: could not read the answer")
		}
	}
	return resp.StatusCode, nil
}

// graphError holds both error shapes Meta answers with: the Graph API's
// {"error": {...}} and the token exchange's flat one.
type graphError struct {
	Error struct {
		Message      string `json:"message"`
		Type         string `json:"type"`
		Code         int    `json:"code"`
		ErrorSubcode int    `json:"error_subcode"`
		ErrorUserMsg string `json:"error_user_msg"`
		FbtraceID    string `json:"fbtrace_id"`
	} `json:"error"`
	ErrorType    string `json:"error_type"`
	Code         int    `json:"code"`
	ErrorMessage string `json:"error_message"`
}

const expiredHint = "the Threads token expired or was revoked; run kongkow credential token edit NAME --exchange"

// threadsError maps a refusal to Kongkow's codes
// (docs/design/threads-channel.md, "Errors"). The message is cleaned:
// control characters out, every secret hidden.
func threadsError(status int, raw []byte, exchange bool, secrets ...string) error {
	var g graphError
	_ = json.Unmarshal(raw, &g)
	e := g.Error
	if e.Code == 0 && e.Type == "" && e.Message == "" {
		e.Code, e.Type, e.Message = g.Code, g.ErrorType, g.ErrorMessage
	}
	msg := strings.TrimSpace(e.Message)
	if e.ErrorUserMsg != "" && e.ErrorUserMsg != msg {
		msg = strings.TrimSpace(msg + " " + e.ErrorUserMsg)
	}
	msg = cleanFeedText(hide(msg, secrets...), true)
	if msg == "" {
		msg = http.StatusText(status)
	}
	trace := cleanFeedText(e.FbtraceID, true)
	refuse := func(hint out.Said) error {
		if trace != "" && len(trace) <= 64 {
			return &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", hint, "threads: %s (HTTP %d, code %d, fbtrace_id %s)", msg, status, e.Code, trace)}
		}
		return &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", hint, "threads: %s (HTTP %d, code %d)", msg, status, e.Code)}
	}
	switch {
	case strings.Contains(e.Message, "THREADS_API__LINK_LIMIT_EXCEEDED"):
		return out.Errf(out.ExitUsage, "TOO_MANY_LINKS",
			"remove links with `kongkow post edit NAME`; Threads takes at most 5", "threads: %s (HTTP %d)", msg, status)
	case exchange && (e.Code == 190 || e.Type == "OAuthException"):
		return refuse("the short-lived token has expired; make a new one in Meta's Graph API Explorer and run the command again")
	case e.Code == 190 || e.ErrorSubcode == 463 || e.ErrorSubcode == 467:
		return refuse(expiredHint)
	// the codes come before the type: Meta sends a throttle (code 4) or a
	// missing permission as an OAuthException too
	case e.Code == 4 || e.Code == 17 || e.Code == 341:
		return refuse("Meta throttles this app now; try again later")
	case e.Code == 10 || e.Code >= 200 && e.Code <= 299:
		return refuse("the token lacks a permission: the Meta app and the token need threads_basic and threads_content_publish; grant them, then run kongkow credential token edit NAME --exchange")
	case e.Type == "OAuthException" && e.ErrorSubcode == 0:
		return refuse(expiredHint)
	}
	return refuse("read Meta's message; a refused token is fixed by a person with kongkow credential token edit NAME --exchange")
}

// threadsGetID reads a field that must be a Threads ID: digits only, so
// that it can go into a path.
func threadsGetID(what, id string) (string, error) {
	if !threadsID.MatchString(id) {
		return "", &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "this is not an answer Kongkow knows; try again later",
			"threads: the %s in the answer is not an ID", what)}
	}
	return id, nil
}

type threadsMe struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

func threadsWho(ctx context.Context, tok string) (*threadsMe, error) {
	var me threadsMe
	if _, err := threadsCall(ctx, http.MethodGet, "/me?fields=id,username", nil, tok, &me); err != nil {
		return nil, err
	}
	id, err := threadsGetID("user ID", me.ID)
	if err != nil {
		return nil, err
	}
	me.ID, me.Username = id, cleanFeedText(me.Username, true)
	return &me, nil
}

// Quota is a profile's publishing quota: posts in the rolling window.
type Quota struct {
	Used   int    `json:"used"`
	Total  int    `json:"total"`
	Window string `json:"window"`
}

func threadsQuota(ctx context.Context, tok, uid string) (*Quota, error) {
	var res struct {
		Data []struct {
			QuotaUsage json.Number `json:"quota_usage"`
			Config     struct {
				QuotaTotal    json.Number `json:"quota_total"`
				QuotaDuration json.Number `json:"quota_duration"`
			} `json:"config"`
		} `json:"data"`
	}
	if _, err := threadsCall(ctx, http.MethodGet, "/"+uid+"/threads_publishing_limit?fields=quota_usage,config", nil, tok, &res); err != nil {
		return nil, err
	}
	if len(res.Data) == 0 {
		return nil, &refused{out.Errorf("threads: the publishing limit answer is empty")}
	}
	d := res.Data[0]
	used, err1 := strconv.Atoi(d.QuotaUsage.String())
	total, err2 := strconv.Atoi(d.Config.QuotaTotal.String())
	if err1 != nil || err2 != nil || used < 0 || total <= 0 {
		return nil, &refused{out.Errorf("threads: the publishing limit answer has no numbers Kongkow can read")}
	}
	q := &Quota{Used: used, Total: total, Window: "rolling 24 hours"}
	if secs, err := strconv.Atoi(d.Config.QuotaDuration.String()); err == nil && secs > 0 && secs != 86400 {
		q.Window = "rolling " + (time.Duration(secs) * time.Second).String()
	}
	return q, nil
}

// QuotaReached is the refusal of a post past the network's own quota.
func QuotaReached(channel string, q *Quota, pending int) error {
	what := out.Sayf("%d of %d posts used in the %s", q.Used, q.Total, q.Window)
	if pending > 0 {
		what = out.Sayf("%s, and %d more scheduled in that window", what, pending)
	}
	return out.Errf(out.ExitRemote, "QUOTA_REACHED",
		"wait until older posts leave the window, or schedule this one later with --at TIME",
		"channel %s: Threads' publishing quota is used up: %s", store.ShowName(channel), what)
}

// tokenFacts are what debug_token says about a token.
type tokenFacts struct {
	Valid            bool
	IssuedAt         time.Time
	ExpiresAt        time.Time
	DataAccessExpiry time.Time
	Scopes           []string
}

// threadsDebug asks Meta about tok. Meta's endpoint takes the token in the
// query (input_token), so the address of this one request is never shown:
// errors name the host and the path only.
func threadsDebug(ctx context.Context, tok string) (*tokenFacts, error) {
	var res struct {
		Data struct {
			IsValid             bool        `json:"is_valid"`
			IssuedAt            json.Number `json:"issued_at"`
			ExpiresAt           json.Number `json:"expires_at"`
			DataAccessExpiresAt json.Number `json:"data_access_expires_at"`
			Scopes              []string    `json:"scopes"`
		} `json:"data"`
	}
	path := "/" + threadsVersion + "/debug_token"
	u := threadsBase + path + "?" + url.Values{"input_token": {tok}}.Encode()
	if _, err := threadsDo(ctx, http.MethodGet, u, threadsBase+path, nil, tok, &res, false); err != nil {
		return nil, err
	}
	f := &tokenFacts{Valid: res.Data.IsValid}
	stamp := func(n json.Number) time.Time {
		if s, err := n.Int64(); err == nil && s > 0 {
			return time.Unix(s, 0).UTC()
		}
		return time.Time{}
	}
	f.IssuedAt, f.ExpiresAt, f.DataAccessExpiry = stamp(res.Data.IssuedAt), stamp(res.Data.ExpiresAt), stamp(res.Data.DataAccessExpiresAt)
	for _, s := range res.Data.Scopes {
		if s = cleanFeedText(s, true); s != "" && len(f.Scopes) < 64 {
			f.Scopes = append(f.Scopes, s)
		}
	}
	return f, nil
}

// shortLived says whether facts describe a one-hour token.
func (f *tokenFacts) shortLived() bool {
	if f.ExpiresAt.IsZero() {
		return false // a token that does not expire
	}
	if !f.IssuedAt.IsZero() {
		return f.ExpiresAt.Sub(f.IssuedAt) <= 2*time.Hour
	}
	return f.ExpiresAt.Sub(threadsNow()) <= time.Hour
}

// TokenFacts are what Meta says about a Threads token, for `credential
// token add`: when it expires, and whether it is the one-hour kind.
type TokenFacts struct {
	ExpiresAt  time.Time
	ShortLived bool
}

// ThreadsTokenFacts asks Meta about tok, a token being added.
func ThreadsTokenFacts(ctx context.Context, tok string) (TokenFacts, error) {
	f, err := threadsDebug(ctx, tok)
	if err != nil {
		return TokenFacts{}, err
	}
	return TokenFacts{ExpiresAt: f.ExpiresAt, ShortLived: f.shortLived()}, nil
}

// tokenAnswer is the answer of the exchange and of the refresh.
type tokenAnswer struct {
	AccessToken string      `json:"access_token"`
	TokenType   string      `json:"token_type"`
	ExpiresIn   json.Number `json:"expires_in"`
}

func (a *tokenAnswer) expires() time.Time {
	if s, err := a.ExpiresIn.Int64(); err == nil && s > 0 {
		return threadsNow().Add(time.Duration(s) * time.Second).UTC()
	}
	return time.Time{}
}

// ThreadsExchange swaps a short-lived token for a long-lived one. Meta
// takes the app secret and the short token in the query of this one
// request, so its address is never shown: errors name the host and path
// only. Neither value is kept.
func ThreadsExchange(ctx context.Context, short, secret string) (string, time.Time, error) {
	q := url.Values{"grant_type": {"th_exchange_token"}, "client_secret": {secret}, "access_token": {short}}
	u := threadsBase + "/access_token?" + q.Encode()
	var a tokenAnswer
	if _, err := threadsDo(ctx, http.MethodGet, u, threadsBase+"/access_token", nil, "", &a, true, short, secret); err != nil {
		return "", time.Time{}, err
	}
	if a.AccessToken == "" {
		return "", time.Time{}, &refused{out.Errorf("threads: the exchange answer holds no token")}
	}
	return a.AccessToken, a.expires(), nil
}

// threadsRefresh asks for a new long-lived token for tok, with tok in the
// Authorization header.
func threadsRefresh(ctx context.Context, tok string) (string, time.Time, error) {
	u := threadsBase + "/refresh_access_token?grant_type=th_refresh_token"
	var a tokenAnswer
	if _, err := threadsDo(ctx, http.MethodGet, u, u, nil, tok, &a, false); err != nil {
		return "", time.Time{}, err
	}
	if a.AccessToken == "" {
		return "", time.Time{}, &refused{out.Errorf("threads: the refresh answer holds no token")}
	}
	return a.AccessToken, a.expires(), nil
}

// threadsLogin is d's token, refreshed first when it is due: at least 24
// hours old and fewer than 30 days left. A failed refresh keeps the old
// token while it is valid and says so in warning.
func threadsLogin(ctx context.Context, d *store.Channel, resolve ResolveToken) (login Login, refreshedAt time.Time, warning string, err error) {
	login, err = needLogin(d, resolve, "access token")
	if err != nil {
		return Login{}, time.Time{}, "", err
	}
	now := threadsNow()
	due := !login.ExpiresAt.IsZero() && login.ExpiresAt.After(now) &&
		now.Sub(login.UpdatedAt) >= threadsRefreshAge && login.ExpiresAt.Sub(now) < threadsRefreshDue
	if !due || SaveRefreshed == nil {
		return login, login.UpdatedAt, "", nil
	}
	tok, exp, err := threadsRefresh(ctx, login.Value)
	if err == nil {
		host, _ := CredentialHost(d)
		err = SaveRefreshed(d.Credential, d.Provider, host, tok, login.UpdatedAt, exp)
	}
	if err != nil {
		return login, login.UpdatedAt, "the token refresh failed, the old token was used: " + out.Plain(err), nil
	}
	login.Value, login.ExpiresAt, login.UpdatedAt = tok, exp, now
	return login, now, "", nil
}

// --- test, info, publish ---

func testThreads(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Result, error) {
	login, refreshed, warning, err := threadsLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := threadsWho(ctx, login.Value)
	if err != nil {
		return nil, err
	}
	facts, err := threadsDebug(ctx, login.Value)
	if err != nil {
		return nil, err
	}
	if err := checkFacts(facts); err != nil {
		return nil, err
	}
	exp := facts.ExpiresAt
	if exp.IsZero() {
		exp = login.ExpiresAt
	}
	r := &Result{Channel: d.Name, Provider: d.Provider, To: "@" + me.Username, Detail: "account @" + me.Username,
		Warning: warning, TokenExpiresAt: exp, TokenRefreshedAt: refreshed, Scopes: facts.Scopes, DataAccessExpiresAt: facts.DataAccessExpiry}
	return r, nil
}

// checkFacts refuses a token Kongkow cannot publish with: invalid, the
// one-hour kind, or without threads_content_publish.
func checkFacts(f *tokenFacts) error {
	switch {
	case !f.Valid:
		return &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED",
			"the Threads token expired or was revoked; run kongkow credential token edit NAME --exchange", "threads: Meta says the token is not valid")}
	case f.shortLived():
		return out.Errf(out.ExitUsage, "CREDENTIAL_KIND",
			"this Threads token lasts one hour; run kongkow credential token edit NAME --exchange",
			"the Threads token is a short-lived one, and a threads channel needs a long-lived token")
	case !slices.Contains(f.Scopes, "threads_content_publish"):
		return &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED",
			"add the permission threads_content_publish to the Meta app, grant it, then run kongkow credential token edit NAME --exchange",
			"threads: the token lacks the permission threads_content_publish")}
	}
	return nil
}

func threadsInfo(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Info, error) {
	login, _, _, err := threadsLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := threadsWho(ctx, login.Value)
	if err != nil {
		return nil, err
	}
	q, err := threadsQuota(ctx, login.Value, me.ID)
	if err != nil {
		return nil, err
	}
	i := &Info{Account: "@" + me.Username, TextLimit: threadsLimit, Images: threadsCarousel, ImageBytes: threadsImageSize, PostsToday: q}
	if !login.ExpiresAt.IsZero() {
		exp := login.ExpiresAt
		i.TokenExpiresAt = &exp
	}
	if facts, err := threadsDebug(ctx, login.Value); err == nil {
		i.Scopes = facts.Scopes
		if !facts.ExpiresAt.IsZero() {
			exp := facts.ExpiresAt
			i.TokenExpiresAt = &exp
		}
	}
	return i, nil
}

// ThreadsQuota reads d's publishing quota, for scheduling and dry runs.
func ThreadsQuota(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Quota, error) {
	login, _, _, err := threadsLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	me, err := threadsWho(ctx, login.Value)
	if err != nil {
		return nil, err
	}
	return threadsQuota(ctx, login.Value, me.ID)
}

// ThreadsPlan is what a dry run says about c on d: the quota is read and
// each image URL checked against its file, and no container is made.
func ThreadsPlan(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (string, error) {
	imgs, err := loadImages(d, c)
	if err != nil {
		return "", err
	}
	q, err := ThreadsQuota(ctx, d, resolve)
	if err != nil {
		return "", err
	}
	if q.Used >= q.Total {
		return "", QuotaReached(d.Name, q, 0)
	}
	urls, err := threadsImages(ctx, d, imgs)
	if err != nil {
		return "", err
	}
	var plan string
	switch len(urls) {
	case 0:
		if len(uniqueLinks(postText(d, c))) > 0 {
			return "a text post; Threads makes its first link a preview card", nil
		}
		return "a text post", nil
	case 1:
		plan = "one image: " + urls[0]
	default:
		plan = out.Plain(out.Errorf("carousel of %d images: %s", len(urls), strings.Join(urls, ", ")))
	}
	return plan + " (checked: same bytes as the files); Threads makes the first link in the text a preview card only on a post with no images", nil
}

// threadsContainer makes one container and returns its ID.
func threadsContainer(ctx context.Context, tok, uid string, form url.Values) (string, error) {
	var res struct {
		ID string `json:"id"`
	}
	if _, err := threadsCall(ctx, http.MethodPost, "/"+uid+"/threads", form, tok, &res); err != nil {
		return "", err
	}
	return threadsGetID("container ID", res.ID)
}

// threadsContainers makes the containers of a post and returns the one to
// publish: a text post, one image, or a carousel of its items in order.
func threadsContainers(ctx context.Context, tok, uid, text string, imgs []image, urls []string) (string, error) {
	switch len(urls) {
	case 0:
		return threadsContainer(ctx, tok, uid, url.Values{"media_type": {"TEXT"}, "text": {text}})
	case 1:
		f := url.Values{"media_type": {"IMAGE"}, "image_url": {urls[0]}, "text": {text}}
		if imgs[0].Alt != "" {
			f.Set("alt_text", imgs[0].Alt)
		}
		return threadsContainer(ctx, tok, uid, f)
	}
	var children []string
	for i, u := range urls {
		f := url.Values{"media_type": {"IMAGE"}, "image_url": {u}, "is_carousel_item": {"true"}}
		if imgs[i].Alt != "" {
			f.Set("alt_text", imgs[i].Alt)
		}
		id, err := threadsContainer(ctx, tok, uid, f)
		if err != nil {
			return "", err
		}
		children = append(children, id)
	}
	return threadsContainer(ctx, tok, uid, url.Values{"media_type": {"CAROUSEL"}, "children": {strings.Join(children, ",")}, "text": {text}})
}

// errExpired is what errors.Is reports for a container Meta marked
// EXPIRED.
var errExpired = errors.New("the Threads container expired")

// expired is that refusal.
type expired struct{ refused }

func (e *expired) Is(target error) bool { return target == errExpired || target == ErrRefused }

// threadsWait polls a container until it is FINISHED: after 2 seconds,
// then every 10 seconds, for at most 3 minutes.
func threadsWait(ctx context.Context, tok, cid string) error {
	start := threadsNow()
	wait := threadsPollFirst
	for {
		if err := threadsSleep(ctx, wait); err != nil {
			return err
		}
		var res struct {
			Status       string `json:"status"`
			ErrorMessage string `json:"error_message"`
		}
		if _, err := threadsCall(ctx, http.MethodGet, "/"+cid+"?fields=status,error_message", nil, tok, &res); err != nil {
			return err
		}
		switch res.Status {
		case "FINISHED", "PUBLISHED":
			return nil
		case "ERROR":
			msg := cleanFeedText(hide(res.ErrorMessage, tok), true)
			return &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "read Meta's message; for an image, check that its address serves the file",
				"threads: the container failed: %s", msg)}
		case "EXPIRED":
			return &expired{refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED", "the Threads container expired; publish again", "threads: the container expired")}}
		}
		if threadsNow().Sub(start)+threadsPollEvery > threadsPollMost {
			return out.Errf(out.ExitTimeout, "TIMEOUT", "Meta is still preparing the post; publish again later, and Kongkow reuses the container for 24 hours",
				"threads: the container was not ready after %s", threadsPollMost)
		}
		wait = threadsPollEvery
	}
}

// threadsPublish publishes container cid, and sends it once more with the
// same ID after a timeout or a 5xx: Meta answers a repeat with the post
// it already made.
func threadsPublish(ctx context.Context, tok, uid, cid string) (string, error) {
	var err error
	for try := 0; try < 2; try++ {
		var res struct {
			ID string `json:"id"`
		}
		var status int
		status, err = threadsCall(ctx, http.MethodPost, "/"+uid+"/threads_publish", url.Values{"creation_id": {cid}}, tok, &res)
		if err == nil {
			return threadsGetID("post ID", res.ID)
		}
		if !errors.Is(err, ErrTimeout) && status/100 != 5 {
			return "", err
		}
	}
	return "", err
}

// threadsPermalink is the public link of a post: https on threads.com or
// threads.net, or "".
func threadsPermalink(ctx context.Context, tok, mid string) string {
	var res struct {
		Permalink string `json:"permalink"`
	}
	if _, err := threadsCall(ctx, http.MethodGet, "/"+mid+"?fields=permalink", nil, tok, &res); err != nil {
		return ""
	}
	u, err := url.Parse(res.Permalink)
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

func publishThreads(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (*Result, error) {
	if err := CheckLength(d, c); err != nil {
		return nil, err
	}
	if err := CheckLinks(d, c); err != nil {
		return nil, err
	}
	imgs, err := loadImages(d, c)
	if err != nil {
		return nil, err
	}
	login, _, warning, err := threadsLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	tok := login.Value
	me, err := threadsWho(ctx, tok)
	if err != nil {
		return nil, err
	}
	q, err := threadsQuota(ctx, tok, me.ID)
	if err != nil {
		return nil, err
	}
	if q.Used >= q.Total {
		return nil, QuotaReached(d.Name, q, 0)
	}
	cid := c.Resume
	if cid != "" {
		if cid, err = threadsGetID("saved container ID", cid); err != nil {
			return nil, err
		}
	} else {
		urls, err := threadsImages(ctx, d, imgs)
		if err != nil {
			return nil, err
		}
		if cid, err = threadsContainers(ctx, tok, me.ID, postText(d, c), imgs, urls); err != nil {
			return nil, err
		}
	}
	if c.Prepared != nil {
		c.Prepared(cid)
	}
	if err := threadsWait(ctx, tok, cid); err != nil {
		if errors.Is(err, errExpired) && c.Prepared != nil {
			c.Prepared("")
		}
		return nil, err
	}
	mid, err := threadsPublish(ctx, tok, me.ID, cid)
	if err != nil {
		return nil, err
	}
	link := threadsPermalink(ctx, tok, mid)
	if link == "" {
		warning = joinWarning(warning, "posted, but Meta gave no link Kongkow trusts")
	}
	detail := "posted " + mid
	if link != "" {
		detail = "posted " + link
	}
	return &Result{Channel: d.Name, Provider: d.Provider, To: "@" + me.Username, URL: link, Detail: detail, Warning: warning}, nil
}

func joinWarning(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
