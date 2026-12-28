package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Text limits per network, counted in characters (runes).
const (
	mastodonLimit = 500
	blueskyLimit  = 300
)

// bskyService is the Bluesky PDS address; tests point it at a fake server.
var bskyService = "https://bsky.social"

// postText is the text sent to a network: title, body, then media paths,
// except where the network gets the images themselves.
func postText(d *store.Channel, c Content) string {
	text := c.Body
	if c.Title != "" {
		text = c.Title + "\n\n" + c.Body
	}
	if len(c.Media) > 0 && !takesImages(d) {
		text += "\n\nMedia:\n" + strings.Join(c.Media, "\n")
	}
	if strings.TrimSpace(text) == "" {
		text = c.Name
	}
	return text
}

// publishLimits are what publish checks before it sends to a network of
// provider p: characters, images per post, bytes per image; 0 checks none.
// They are kongkow's own, also where a Mastodon server reports others.
func publishLimits(p string) (text, images, imageBytes int) {
	switch p {
	case store.Mastodon:
		return mastodonLimit, maxImages, mastodonImageSize
	case store.Bluesky:
		return blueskyLimit, maxImages, blueskyImageSize
	case store.Threads:
		return threadsLimit, maxImages, threadsImageSize
	case store.LinkedIn:
		return linkedinLimit, maxImages, linkedinImageSize
	case store.Facebook:
		return 0, maxImages, facebookImageSize // no text limit in Meta's pages
	case store.Instagram:
		return instagramLimit, maxImages, instagramImageSize
	}
	return 0, 0, 0
}

// PostText is the text a post sends to d: the title, the body and, where
// d cannot take the images, their paths.
func PostText(d *store.Channel, c Content) string { return postText(d, c) }

// CheckLength says whether c fits the text limit of d's network. Threads
// counts an ASCII character 1 and every other character its UTF-8 bytes;
// LinkedIn counts UTF-16 units; Instagram counts UTF-16 units, hashtags
// and mentions.
func CheckLength(d *store.Channel, c Content) error {
	if d.Provider == store.Instagram {
		return checkCaption(postText(d, c))
	}
	limit, _, _ := publishLimits(d.Provider)
	n := textLength(d, postText(d, c))
	switch {
	case limit == 0 || n <= limit:
		return nil
	case d.Provider == store.LinkedIn:
		return out.Errorf("linkedin allows %d, counted in UTF-16 units before escaping; this post counts %d", limit, n)
	case d.Provider == store.Threads:
		return out.Errorf("threads allows %d, counting an ASCII character 1 and every other character its UTF-8 bytes; this post counts %d", limit, n)
	}
	return out.Errorf("%s allows %d characters; this post has %d", d.Provider, limit, n)
}

func runeCount(s string) int { return utf8.RuneCountInString(s) }

// needLogin resolves d's credential for the host d sends it to. The
// resolver refuses a credential that was added for another provider or
// host, so the check sits right before the value is read.
func needLogin(d *store.Channel, resolve ResolveToken, what string) (Login, error) {
	if d.Provider == store.Telegram && d.Chat == "" {
		return Login{}, out.Errorf("a telegram channel needs --chat")
	}
	if d.Credential == "" {
		return Login{}, out.Errorf("a %s channel needs --credential NAME for the %s", d.Provider, what)
	}
	host, err := CredentialHost(d)
	if err != nil {
		return Login{}, err
	}
	login, err := resolve(d.Credential, d.Provider, host)
	if err != nil {
		return Login{}, err
	}
	if login.Value == "" {
		return Login{}, out.Errorf("the %s %s is empty", d.Provider, what)
	}
	return login, nil
}

// CredentialHost is the host that d sends its credential to: the Bot API
// for Telegram, the instance for Mastodon, the Bluesky service for Bluesky,
// graph.threads.net for Threads, api.linkedin.com for LinkedIn,
// graph.facebook.com for Facebook, graph.instagram.com for Instagram.
func CredentialHost(d *store.Channel) (string, error) {
	base := ""
	switch d.Provider {
	case store.Telegram:
		base = telegramBase
	case store.Bluesky:
		base = bskyService
	case store.Threads:
		base = threadsBase
	case store.LinkedIn:
		base = linkedinBase
	case store.Facebook:
		base = facebookBase
	case store.Instagram:
		base = instagramBase
	case store.Mastodon:
		var err error
		if base, err = MastodonBase(d.Server); err != nil {
			return "", err
		}
	default:
		return "", out.Errorf("a %s channel sends no credential", d.Provider)
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", out.Errorf("kongkow cannot read the %s address", d.Provider)
	}
	// one name per server: lower case, and no https port
	return strings.TrimSuffix(strings.ToLower(u.Host), ":443"), nil
}

// MastodonBase checks a Mastodon instance address: https only.
func MastodonBase(target string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(target))
	if err != nil || u.Host == "" {
		return "", out.Errorf("mastodon --server must be the instance address, like https://mastodon.social")
	}
	if u.Scheme != "https" {
		return "", out.Errorf("mastodon --server must use https")
	}
	return u.Scheme + "://" + u.Host, nil
}

func publishMastodon(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (*Result, error) {
	if err := CheckLength(d, c); err != nil {
		return nil, err
	}
	base, err := MastodonBase(d.Server)
	if err != nil {
		return nil, err
	}
	imgs, err := loadImages(d, c)
	if err != nil {
		return nil, err
	}
	login, err := needLogin(d, resolve, "access token")
	if err != nil {
		return nil, err
	}
	return mastodonSend(ctx, d, c, base, login.Value, imgs)
}

// mastodonSend posts c to the server at base with token tok. A part of a
// chain replies to the part before (in_reply_to_id) and carries its own
// Idempotency-Key: the server posts no second status with the same key
// for up to an hour (https://docs.joinmastodon.org/methods/statuses/).
func mastodonSend(ctx context.Context, d *store.Channel, c Content, base, tok string, imgs []image) (*Result, error) {
	var res struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	payload := map[string]any{"status": postText(d, c)}
	var ids []string
	for _, img := range imgs {
		id, err := mastodonUpload(ctx, base, tok, img)
		if err != nil {
			return nil, out.Errorf("mastodon: %w", err)
		}
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		payload["media_ids"] = ids
	}
	var hdr http.Header
	if l := c.Link; l != nil {
		if l.ParentID != "" {
			payload["in_reply_to_id"] = l.ParentID
		}
		if l.Key != "" {
			hdr = http.Header{"Idempotency-Key": {l.Key}}
		}
	}
	if err := headerCall(ctx, http.MethodPost, base+"/api/v1/statuses", tok, hdr, payload, &res); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	link := sameHostHTTPS(base, res.URL)
	detail := "posted"
	if link != "" {
		detail += " " + link
	}
	r := &Result{Channel: d.Name, Provider: d.Provider, To: base, URL: link, Detail: detail}
	if threadsID.MatchString(res.ID) { // digits only, as Mastodon's IDs
		r.RemoteID = res.ID
	}
	return r, nil
}

func testMastodon(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Result, error) {
	base, err := MastodonBase(d.Server)
	if err != nil {
		return nil, err
	}
	login, err := needLogin(d, resolve, "access token")
	if err != nil {
		return nil, err
	}
	tok := login.Value
	var me struct {
		Acct string `json:"acct"`
	}
	if err := jsonCall(ctx, http.MethodGet, base+"/api/v1/accounts/verify_credentials", tok, nil, &me); err != nil {
		return nil, out.Errorf("mastodon: %w", err)
	}
	return &Result{Channel: d.Name, Provider: d.Provider, To: base, Detail: "account @" + me.Acct}, nil
}

type bskySession struct {
	AccessJwt string `json:"accessJwt"`
	DID       string `json:"did"`
	Handle    string `json:"handle"`
}

func bskyLogin(ctx context.Context, d *store.Channel, resolve ResolveToken) (*bskySession, error) {
	login, err := needLogin(d, resolve, "app password")
	if err != nil {
		return nil, err
	}
	if login.User == "" {
		return nil, out.Errorf("the bluesky credential has no user name: a person sets the handle with `kongkow credential password edit NAME --user HANDLE`")
	}
	pass := login.Value
	var s bskySession
	body := map[string]any{"identifier": login.User, "password": pass}
	if err := jsonCall(ctx, http.MethodPost, bskyService+"/xrpc/com.atproto.server.createSession", "", body, &s, pass); err != nil {
		return nil, out.Errorf("bluesky: %w", err)
	}
	return &s, nil
}

func publishBluesky(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (*Result, error) {
	if err := CheckLength(d, c); err != nil {
		return nil, err
	}
	imgs, err := loadImages(d, c)
	if err != nil {
		return nil, err
	}
	s, err := bskyLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	return bskySend(ctx, d, c, s, imgs)
}

// bskyCIDRe is what a CID in an answer may hold: base32 letters and digits.
var bskyCIDRe = regexp.MustCompile(`^[a-z2-7]{8,128}$`)

// bskySend posts c in session s. A part of a chain carries its record key
// and its reply refs (app.bsky.feed.post#replyRef: root and parent, both
// com.atproto.repo.strongRef).
func bskySend(ctx context.Context, d *store.Channel, c Content, s *bskySession, imgs []image) (*Result, error) {
	var res struct {
		URI string `json:"uri"`
		CID string `json:"cid"`
	}
	text := postText(d, c)
	record := map[string]any{
		"$type":     "app.bsky.feed.post",
		"text":      text,
		"createdAt": time.Now().UTC().Format(time.RFC3339),
	}
	if fs := bskyFacets(text, func(h string) (string, error) { return bskyResolveHandle(ctx, h) }); len(fs) > 0 {
		record["facets"] = fs
	}
	l := c.Link
	if l != nil && l.ParentURI != "" {
		record["reply"] = map[string]any{
			"root":   map[string]any{"uri": l.RootURI, "cid": l.RootCID},
			"parent": map[string]any{"uri": l.ParentURI, "cid": l.ParentCID},
		}
	}
	var warning string
	if len(imgs) == 0 {
		var thumb json.RawMessage
		cd, err := bskyCard(ctx, d, c, text)
		if err != nil {
			warning = "posted without a link card: " + err.Error()
		} else if cd != nil {
			warning = cd.ImageNote
			if cd.Image != nil {
				if thumb, err = bskyUpload(ctx, s.AccessJwt, *cd.Image); err != nil {
					warning = "card image skipped: the upload failed"
					thumb = nil
				}
			}
			ext := map[string]any{"uri": cd.URI, "title": cd.Title, "description": cd.Description}
			if thumb != nil {
				ext["thumb"] = thumb
			}
			record["embed"] = map[string]any{"$type": "app.bsky.embed.external", "external": ext}
		}
	}
	if len(imgs) > 0 {
		var embeds []map[string]any
		for _, img := range imgs {
			blob, err := bskyUpload(ctx, s.AccessJwt, img)
			if err != nil {
				return nil, out.Errorf("bluesky: %w", err)
			}
			embeds = append(embeds, map[string]any{"alt": img.Alt, "image": blob})
		}
		record["embed"] = map[string]any{"$type": "app.bsky.embed.images", "images": embeds}
	}
	body := map[string]any{"repo": s.DID, "collection": "app.bsky.feed.post", "record": record}
	if l != nil && l.RKey != "" {
		body["rkey"] = l.RKey
	}
	err := jsonCall(ctx, http.MethodPost, bskyService+"/xrpc/com.atproto.repo.createRecord", s.AccessJwt, body, &res)
	if err != nil && l != nil && l.Again && l.RKey != "" && errors.Is(err, ErrRefused) {
		// the part may be live from the try before: a record with its key
		// is read back instead (com.atproto.repo.getRecord)
		q := url.Values{"repo": {s.DID}, "collection": {"app.bsky.feed.post"}, "rkey": {l.RKey}}
		if jsonCall(ctx, http.MethodGet, bskyService+"/xrpc/com.atproto.repo.getRecord?"+q.Encode(), s.AccessJwt, nil, &res) == nil {
			err = nil
		}
	}
	if err != nil {
		return nil, out.Errorf("bluesky: %w", err)
	}
	r := &Result{Channel: d.Name, Provider: d.Provider, To: s.Handle, URL: blueskyURL(res.URI, s.Handle), Detail: "posted " + res.URI, Warning: warning}
	// a reply may only point at a record of this account
	own := "at://" + s.DID + "/app.bsky.feed.post/"
	if rkey, ok := strings.CutPrefix(res.URI, own); ok && bskyID.MatchString(rkey) && bskyID.MatchString(s.DID) && bskyCIDRe.MatchString(res.CID) {
		r.RemoteID, r.CID = res.URI, res.CID
	}
	return r, nil
}

func testBluesky(ctx context.Context, d *store.Channel, resolve ResolveToken) (*Result, error) {
	s, err := bskyLogin(ctx, d, resolve)
	if err != nil {
		return nil, err
	}
	return &Result{Channel: d.Name, Provider: d.Provider, To: s.Handle, Detail: "account @" + s.Handle}, nil
}

// jsonCall sends JSON (when body is set) with an optional bearer token and
// reads a JSON answer into dst. A non-2xx answer becomes an error with the
// server's message, the bearer and each secret in hidden taken out.
func jsonCall(ctx context.Context, method, u, bearer string, body, dst any, hidden ...string) error {
	return headerCall(ctx, method, u, bearer, nil, body, dst, hidden...)
}

// headerCall is jsonCall with extra request headers.
func headerCall(ctx context.Context, method, u, bearer string, hdr http.Header, body, dst any, hidden ...string) error {
	if body == nil {
		return rawCall(ctx, method, u, bearer, "", hdr, nil, dst, hidden...)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return rawCall(ctx, method, u, bearer, "application/json", hdr, bytes.NewReader(b), dst, hidden...)
}

// rawCall sends body as contentType and reads a JSON answer into dst. The
// bearer and each secret in hidden are taken out of any error it returns.
func rawCall(ctx context.Context, method, u, bearer, contentType string, hdr http.Header, body io.Reader, dst any, hidden ...string) (err error) {
	secrets := append([]string{bearer}, hidden...)
	defer func() { err = scrubErr(err, Redact(u), secrets...) }()
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	noReplay(req)
	for k, v := range hdr {
		req.Header[k] = v
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := redirected(resp); err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := strings.TrimSpace(e.Message + " " + e.Error)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		qe := out.Errf(out.ExitRemote, "QUOTA_REACHED", "the server asks to slow down; try again later", "%s (HTTP %d)", hide(msg, secrets...), resp.StatusCode)
		if s := rawSlow(resp.StatusCode, resp.Header, qe); s != nil {
			return s
		}
		return &refused{out.Errorf("%s (HTTP %d)", hide(msg, secrets...), resp.StatusCode)}
	}
	if dst != nil {
		if err := json.Unmarshal(raw, dst); err != nil {
			return out.Errorf("could not read answer (%w)", err)
		}
	}
	return nil
}

// bskyID is what a DID, a handle or a record key may hold.
var bskyID = regexp.MustCompile(`^[A-Za-z0-9:._-]+$`)

// blueskyURL is the web address of a post from its at:// URI. who is the
// account's handle; without one the DID in the URI stands in. Anything that
// is not an at:// post URI gives "".
func blueskyURL(uri, who string) string {
	rest, ok := strings.CutPrefix(uri, "at://")
	if !ok {
		return ""
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[1] != "app.bsky.feed.post" || !bskyID.MatchString(parts[0]) || !bskyID.MatchString(parts[2]) {
		return ""
	}
	if who == "" {
		who = parts[0]
	}
	if !bskyID.MatchString(who) {
		return ""
	}
	return "https://bsky.app/profile/" + who + "/post/" + parts[2]
}
