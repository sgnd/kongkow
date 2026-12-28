package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/sgnd/kongkow/internal/out"
)

// Meta's Graph API calls, shared by Threads and Facebook: one request with
// the token in the Authorization header only, no redirect followed, at
// most 64 KiB of JSON read, and one decoding of Meta's error body.

// graphAnswer is the most bytes of an answer read.
const graphAnswer = 64 << 10

// graphReq is one Graph API request.
type graphReq struct {
	network     string // the word errors start with: threads, facebook
	method, url string
	shown       string // the address an error may name: url without a query that holds a secret
	contentType string
	body        []byte
	tok         string
	hidden      []string // more secrets an error never holds
	dst         any
	timeout     time.Duration // 0 keeps httpClient's
	// post marks a write Kongkow never sends again: a lost or late answer
	// is TIMEOUT with lostHint, as the write may have been done.
	post     bool
	lostHint out.Said
	header   *http.Header // gets the answer's headers, when set
	// refuse maps a non-2xx answer to Kongkow's codes; h is the answer's
	// headers, from which a slow-down reads its time.
	refuse func(status int, h http.Header, raw []byte, secrets ...string) error
}

// graphDo sends r and reads its answer into r.dst. Every error it returns
// is cleaned of the token and of r.hidden. The HTTP status is returned
// with the error.
func graphDo(ctx context.Context, r graphReq) (status int, err error) {
	secrets := append([]string{r.tok}, r.hidden...)
	defer func() {
		lost := errors.Is(err, errLost)
		err = scrubErr(err, r.shown, secrets...)
		// a slow-down is a complete answer: never a TIMEOUT
		if r.post && err != nil && asSlow(err) == nil && (lost || errors.Is(err, ErrTimeout)) {
			err = out.Errf(out.ExitTimeout, "TIMEOUT", r.lostHint, "%s: no answer to the post: %s", r.network, out.Plain(err))
		}
	}()
	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, r.url, body)
	if err != nil {
		return 0, errors.New("the request could not be made")
	}
	noReplay(req)
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	if r.tok != "" {
		req.Header.Set("Authorization", "Bearer "+r.tok)
	}
	client := httpClient // no redirect is followed
	if r.timeout > 0 {
		c := *httpClient
		c.Timeout = r.timeout
		client = &c
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, dialOrLost(err, r.post) // scrubErr puts shown in place of the address
	}
	defer resp.Body.Close()
	if err := redirected(resp); err != nil {
		return resp.StatusCode, err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, graphAnswer+1))
	if err != nil {
		return resp.StatusCode, dialOrLost(err, r.post)
	}
	if len(raw) > graphAnswer {
		return resp.StatusCode, out.Errorf("%s: the answer is longer than %d bytes", r.network, graphAnswer)
	}
	if r.header != nil {
		*r.header = resp.Header
	}
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, r.refuse(resp.StatusCode, resp.Header, raw, secrets...)
	}
	if r.dst != nil {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(r.dst); err != nil {
			return resp.StatusCode, out.Errorf("%s: could not read the answer", r.network)
		}
	}
	return resp.StatusCode, nil
}

// graphBody holds both error shapes Meta answers with: the Graph API's
// {"error": {...}} and the Threads token exchange's flat one.
type graphBody struct {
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

// graphFault is a decoded Graph API refusal.
type graphFault struct {
	Status  int
	Code    int
	Subcode int
	Type    string
	Raw     string // Meta's message as sent, for matching a marker in it
	Msg     string // the message to show: cleaned, every secret hidden
	Trace   string // fbtrace_id, cleaned; "" when absent or too long
}

// graphError decodes a Graph API error body (Graph API, Handle errors:
// https://developers.facebook.com/docs/graph-api/guides/error-handling/).
// The message is cleaned: control characters out, every secret hidden.
func graphError(status int, raw []byte, secrets ...string) graphFault {
	var g graphBody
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
	if len(trace) > 64 {
		trace = ""
	}
	return graphFault{Status: status, Code: e.Code, Subcode: e.ErrorSubcode, Type: e.Type, Raw: e.Message, Msg: msg, Trace: trace}
}

// metaSlow is the slow-down of refusal e of Meta answer f, when f is one
// of the throttles: an HTTP 429, or a code in codes. Its time is
// estimated_time_to_regain_access in the usage header h (the entries of
// type typ, when typ is set); what names what Meta throttles. nil when f
// is not a throttle.
func (f graphFault) metaSlow(network string, h http.Header, codes []int, typ string, what, hint out.Said) *slowDown {
	if f.Status != http.StatusTooManyRequests && !slices.Contains(codes, f.Code) {
		return nil
	}
	s := slow(f.errOf(network, out.ExitRemote, "QUOTA_REACHED", hint))
	s.fromMeta(h, typ, what)
	return s
}

// refusal is f as a refusal of network with code and hint.
func (f graphFault) refusal(network string, exit int, code string, hint out.Said) error {
	return &refused{f.errOf(network, exit, code, hint)}
}

// errOf is the error of refusal f.
func (f graphFault) errOf(network string, exit int, code string, hint out.Said) *out.Error {
	if f.Trace != "" {
		return out.Errf(exit, code, hint, "%s: %s (HTTP %d, code %d, fbtrace_id %s)", network, f.Msg, f.Status, f.Code, f.Trace)
	}
	return out.Errf(exit, code, hint, "%s: %s (HTTP %d, code %d)", network, f.Msg, f.Status, f.Code)
}
