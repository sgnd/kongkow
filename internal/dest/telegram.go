package dest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// httpClient makes every call to a network. It follows no redirect: each
// call carries a token, a password or a session, and a redirect would take
// it to wherever the answer points. These services need none.
var httpClient = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// noReplay makes a write unrewindable: Go's transport resends a request
// whose body it can rewind when a reused connection drops after the
// request was written, if the method is idempotent or the request carries
// an Idempotency-Key. A post may then be made twice. Without GetBody the
// transport cannot resend it; the error is a lost answer, and the saved
// key or the lookup of the next run decides whether to send again.
func noReplay(req *http.Request) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		req.GetBody = nil
	}
}

// redirected is the error for an answer that points elsewhere.
func redirected(resp *http.Response) error {
	if resp.StatusCode/100 != 3 {
		return nil
	}
	return out.Errorf("the service answered with a redirect (HTTP %d), which kongkow does not follow", resp.StatusCode)
}

// telegramBase is the Bot API address; tests point it at a fake server.
var telegramBase = "https://api.telegram.org"

type tgAPI struct {
	OK          bool            `json:"ok"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
	// Parameters says why a request failed: retry_after is "the number of
	// seconds left to wait before the request can be repeated" (Bot API,
	// ResponseParameters).
	Parameters struct {
		RetryAfter json.RawMessage `json:"retry_after"`
	} `json:"parameters"`
}

func telegramGetMe(ctx context.Context, token string) (string, error) {
	var res struct {
		Username string `json:"username"`
	}
	if err := tgCall(ctx, token, "getMe", nil, &res); err != nil {
		return "", err
	}
	return res.Username, nil
}

func publishTelegram(ctx context.Context, d *store.Channel, c Content, resolve ResolveToken) (*Result, error) {
	login, err := needLogin(d, resolve, "bot token")
	if err != nil {
		return nil, err
	}
	token := login.Value
	payload := map[string]any{
		"chat_id": d.Chat,
		"text":    postText(d, c),
	}
	var sent struct {
		MessageID int64 `json:"message_id"`
		Chat      struct {
			Username string `json:"username"`
		} `json:"chat"`
	}
	if err := tgCall(ctx, token, "sendMessage", payload, &sent); err != nil {
		return nil, err
	}
	r := &Result{Channel: d.Name, Provider: d.Provider, To: d.Chat, Detail: "sent message"}
	if sent.MessageID > 0 {
		r.Detail = "sent message " + strconv.FormatInt(sent.MessageID, 10)
		// only a public channel or group has a page anyone can open
		if sent.Chat.Username != "" {
			r.URL = "https://t.me/" + sent.Chat.Username + "/" + strconv.FormatInt(sent.MessageID, 10)
		}
	}
	return r, nil
}

func tgCall(ctx context.Context, token, method string, payload any, dst any) (err error) {
	defer func() { err = scrubErr(err, telegramBase+"/bot<redacted>/"+method, token) }()
	url := telegramBase + "/bot" + token + "/" + method
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
	if err != nil {
		return err
	}
	noReplay(req)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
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
	var api tgAPI
	if err := json.Unmarshal(raw, &api); err != nil {
		return out.Errorf("telegram: could not read answer (%w)", err)
	}
	if !api.OK {
		msg := api.Description
		if msg == "" {
			msg = string(raw)
		}
		if api.ErrorCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusTooManyRequests || len(api.Parameters.RetryAfter) > 0 {
			s := slow(out.Errf(out.ExitRemote, "QUOTA_REACHED", "Telegram asks to slow down; try again later", "telegram: %s", hide(msg, token)))
			s.fromTelegram(api.Parameters.RetryAfter)
			return s
		}
		return &refused{out.Errorf("telegram: %s", hide(msg, token))}
	}
	if dst != nil && len(api.Result) > 0 {
		return json.Unmarshal(api.Result, dst)
	}
	return nil
}
