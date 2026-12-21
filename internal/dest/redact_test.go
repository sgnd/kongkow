package dest

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/store"
)

// fakeToken has the shape of a Telegram bot token and is not one.
const fakeToken = "123456789:AAFAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE_-x"

func tokenResolverFake(string, string, string) (Login, error) {
	return Login{User: "me.bsky.social", Value: fakeToken}, nil
}

func TestRedact(t *testing.T) {
	cases := []struct{ in, want string }{
		{`Post "https://api.telegram.org/bot` + fakeToken + `/sendMessage": dial tcp: refused`, `Post "https://api.telegram.org/bot<redacted>/sendMessage": dial tcp: refused`},
		{"no token here", "no token here"},
		{"/bot" + fakeToken + "/getMe and /bot" + fakeToken + "/sendMessage", "/bot<redacted>/getMe and /bot<redacted>/sendMessage"},
		{"a /bot-like path /bot/x", "a /bot-like path /bot/x"},
		// all of the token is hidden
		{`parse "/bot` + fakeToken + `\nTAIL/getMe": bad`, `parse "/bot<redacted>/getMe": bad`},
		{"/bot" + fakeToken + "%20TAIL/getMe", "/bot<redacted>/getMe"},
		{"/bot%20" + fakeToken + "/getMe", "/bot<redacted>/getMe"},
		{`/bot\n` + fakeToken + `/getMe`, "/bot<redacted>/getMe"},
		{"/botbot" + fakeToken + "/getMe", "/bot<redacted>/getMe"},
		{"/bottles/12:30 and /bot-like 12:30", "/bottles/12:30 and /bot-like 12:30"},
		// text in JSON stays valid JSON: the quote that ends it is kept
		{`{"error":"parse \"/bot` + fakeToken + `\\nTAIL\" failed"}`, `{"error":"parse \"/bot<redacted>\" failed"}`},
	}
	for _, c := range cases {
		if got := Redact(c.in); got != c.want {
			t.Errorf("Redact(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A network failure must not put the bot token in the error: Go prints the
// whole URL of a failed request, and the token is part of Telegram's URL.
func TestTelegramNetworkErrorHasNoToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	telegramBaseWas := telegramBase
	telegramBase = srv.URL
	srv.Close() // nothing listens there now
	t.Cleanup(func() { telegramBase = telegramBaseWas })

	d := tgDest()
	_, err := Publish(t.Context(), d, Content{Name: "n", Body: "x"}, tokenResolverFake)
	if err == nil {
		t.Fatal("a closed server must fail")
	}
	if strings.Contains(err.Error(), fakeToken) || strings.Contains(err.Error(), "AAFAKE") {
		t.Fatalf("publish error holds the token: %v", err)
	}
	if !strings.Contains(err.Error(), "/bot<redacted>/sendMessage") {
		t.Errorf("error should still say which call failed: %v", err)
	}
	_, err = Test(t.Context(), d, tokenResolverFake)
	if err == nil || strings.Contains(err.Error(), "AAFAKE") {
		t.Fatalf("test error: %v", err)
	}
}

func TestOtherDestinationErrorsHaveNoToken(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	trustTestServer(t, srv)
	base := srv.URL
	srv.Close()
	old := bskyService
	bskyService = base
	t.Cleanup(func() { bskyService = old })

	for _, d := range []*store.Channel{
		{Name: "m", Provider: store.Mastodon, Server: base, Credential: "credential:m"},
		{Name: "b", Provider: store.Bluesky, Credential: "credential:b"},
	} {
		_, err := Publish(t.Context(), d, Content{Body: "x"}, tokenResolverFake)
		if err == nil {
			t.Fatalf("%s: a closed server must fail", d.Provider)
		}
		if strings.Contains(err.Error(), "AAFAKE") {
			t.Errorf("%s error holds the token: %v", d.Provider, err)
		}
	}
}

func TestMastodonURLMustBeHTTPSOnTheDestinationsHost(t *testing.T) {
	cases := []struct{ name, url, want string }{
		{"same host", "https://HOST/@me/1", "https://HOST/@me/1"},
		{"other host", "https://evil.example/@me/1", ""},
		{"plain http", "http://HOST/@me/1", ""},
		{"script", "javascript:alert(1)", ""},
		{"with credentials", "https://user:pw@HOST/@me/1", ""},
		{"empty", "", ""},
	}
	for _, c := range cases {
		replies := map[string]string{}
		f := newFakeAPI(t, replies)
		host := strings.TrimPrefix(f.srv.URL, "https://")
		url := strings.ReplaceAll(c.url, "HOST", host)
		replies["/api/v1/statuses"] = `{"url":"` + url + `"}`
		d := &store.Channel{Name: "m", Provider: store.Mastodon, Server: f.srv.URL, Credential: "credential:m"}
		r, err := Publish(t.Context(), d, Content{Body: "x"}, secretResolver)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		want := strings.ReplaceAll(c.want, "HOST", host)
		if r.URL != want {
			t.Errorf("%s: url %q, want %q", c.name, r.URL, want)
		}
		if want == "" && strings.Contains(r.Detail, "evil.example") {
			t.Errorf("%s: the refused address is still in the detail: %q", c.name, r.Detail)
		}
	}
}

// Every way a Telegram call can fail keeps the whole token out of the error.
func TestTelegramErrorsHoldNoPartOfTheToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	old := telegramBase
	telegramBase = srv.URL
	srv.Close() // nothing listens there now
	t.Cleanup(func() { telegramBase = old })

	tokens := map[string]string{
		"control character": fakeToken + "\x01TAIL",
		"line break":        fakeToken + "\nTAIL",
		"leading break":     "\n" + fakeToken + "TAIL",
		"bad escape":        fakeToken + "%TAIL",
		"space":             fakeToken + " TAIL",
		"question mark":     fakeToken + "?TAIL",
		"hash":              fakeToken + "#TAIL",
		"slash":             fakeToken + "/TAIL",
		"quote":             fakeToken + `"TAIL`,
		"backslash":         fakeToken + `\TAIL`,
	}
	for name, tok := range tokens {
		resolve := func(string, string, string) (Login, error) { return Login{User: "me.bsky.social", Value: tok}, nil }
		_, pubErr := Publish(t.Context(), tgDest(), Content{Name: "n", Body: "x"}, resolve)
		_, testErr := Test(t.Context(), tgDest(), resolve)
		for call, err := range map[string]error{"publish": pubErr, "test": testErr} {
			if err == nil {
				t.Errorf("%s, %s: want an error", name, call)
				continue
			}
			for _, part := range []string{"123456789", "AAFAKE", "TAIL", "%TA"} {
				if strings.Contains(err.Error(), part) {
					t.Errorf("%s, %s: the error holds %q of the token: %v", name, call, part, err)
				}
			}
			if !strings.Contains(err.Error(), "/bot<redacted>/") {
				t.Errorf("%s, %s: the error should say which call failed: %v", name, call, err)
			}
		}
	}
}

// A server's own message is shown, without the secret it may repeat.
func TestServerMessagesHoldNoSecret(t *testing.T) {
	msg := "refused " + fakeToken + " today"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"description":"` + msg + `","message":"` + msg + `"}`))
	}))
	t.Cleanup(srv.Close)
	trustTestServer(t, srv)
	oldTG, oldBsky := telegramBase, bskyService
	telegramBase, bskyService = srv.URL, srv.URL
	t.Cleanup(func() { telegramBase, bskyService = oldTG, oldBsky })

	for _, d := range []*store.Channel{
		tgDest(),
		{Name: "m", Provider: store.Mastodon, Server: srv.URL, Credential: "credential:m"},
		{Name: "b", Provider: store.Bluesky, Credential: "credential:b"},
	} {
		_, err := Test(t.Context(), d, tokenResolverFake)
		if err == nil {
			t.Fatalf("%s: want an error", d.Provider)
		}
		if strings.Contains(err.Error(), "AAFAKE") {
			t.Errorf("%s error holds the secret: %v", d.Provider, err)
		}
		if !strings.Contains(err.Error(), "refused <redacted> today") {
			t.Errorf("%s error lost the server's message: %v", d.Provider, err)
		}
	}
}

// The request-building error of the other networks follows the same rule.
func TestOtherDestinationBuildErrorIsScrubbed(t *testing.T) {
	old := bskyService
	bskyService = "http://127.0.0.1/\x7f/bot" + fakeToken
	t.Cleanup(func() { bskyService = old })
	d := &store.Channel{Name: "b", Provider: store.Bluesky, Credential: "credential:b"}
	_, err := Test(t.Context(), d, tokenResolverFake)
	if err == nil || strings.Contains(err.Error(), "AAFAKE") {
		t.Fatalf("error: %v", err)
	}
}

// A very short value is no secret, and hiding it would spoil the message.
func TestHideErrLeavesShortValuesAlone(t *testing.T) {
	err := errors.New("not found")
	if got := hideErr(err, "o"); got != err {
		t.Errorf("got %v", got)
	}
	if got := hideErr(errors.New("no abcdef here"), "abcdef").Error(); got != "no <redacted> here" {
		t.Errorf("got %q", got)
	}
}

func TestNoAnswerIsToldApartFromARefusedToken(t *testing.T) {
	const token = "123456:AAsecretsecretsecret"
	sent := &url.Error{Op: "Post", URL: "https://api.telegram.org/bot" + token + "/getMe", Err: errors.New("dial tcp: no route to host")}
	err := scrubErr(sent, "https://api.telegram.org/bot<redacted>/getMe", token)
	if !errors.Is(err, ErrUnreachable) {
		t.Errorf("a call that got no answer should be ErrUnreachable: %v", err)
	}
	if strings.Contains(err.Error(), token) || errors.Unwrap(err) != nil {
		t.Errorf("the error holds or wraps the token: %v", err)
	}
	for _, other := range []error{
		errors.New("telegram: Unauthorized"),
		&url.Error{Op: "parse", URL: "https://x/bot" + token, Err: errors.New("invalid character")},
	} {
		if errors.Is(scrubErr(other, "https://x", token), ErrUnreachable) {
			t.Errorf("%v is not a call without an answer", other)
		}
	}
}

func TestSameHostIgnoresLetterCase(t *testing.T) {
	if got := sameHostHTTPS("https://Mastodon.Social", "https://mastodon.social/@me/1"); got == "" {
		t.Error("the same host in another letter case lost its link")
	}
	if got := sameHostHTTPS("https://mastodon.social", "https://mastodon.social.evil.example/@me/1"); got != "" {
		t.Errorf("another host kept its link: %q", got)
	}
}

// echoSecrets holds secrets with every character that quoting escapes. The
// first fits a header and a URL path; the second, with a line break, only a
// request body.
var echoSecrets = []string{
	"Pa$$w0rd!q`k\"z\\SECRETTAIL",
	"Pa$$w0rd!q`k\"z\\SECRET\nTAIL",
}

// secretParts are pieces of every form of the secrets above, raw or escaped.
var secretParts = []string{"w0rd", "SECRET", "TAIL"}

// A service that echoes the secret in its error gets it back hidden, never
// in an escaped form: the secret is taken out before the text is quoted.
func TestEchoedSecretIsHiddenBeforeQuoting(t *testing.T) {
	for _, secret := range echoSecrets {
		echo, _ := json.Marshal("bad secret " + secret + "\nretry")
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"ok":false,"description":` + string(echo) + `,"message":` + string(echo) + `}`))
		}))
		trustTestServer(t, srv)
		oldTG, oldBsky := telegramBase, bskyService
		telegramBase, bskyService = srv.URL, srv.URL
		resolve := func(string, string, string) (Login, error) { return Login{User: "me.bsky.social", Value: secret}, nil }

		for _, d := range []*store.Channel{
			tgDest(),
			{Name: "m", Provider: store.Mastodon, Server: srv.URL, Credential: "credential:m"},
			{Name: "b", Provider: store.Bluesky, Credential: "credential:b"},
		} {
			_, testErr := Test(t.Context(), d, resolve)
			_, pubErr := Publish(t.Context(), d, Content{Body: "x"}, resolve)
			for call, err := range map[string]error{"test": testErr, "publish": pubErr} {
				if err == nil {
					t.Errorf("%s %s %q: want an error", d.Provider, call, secret)
					continue
				}
				js, _ := json.Marshal(err.Error())
				for _, text := range []string{err.Error(), string(js)} {
					for _, part := range secretParts {
						if strings.Contains(text, part) {
							t.Errorf("%s %s: the error shows the secret: %s", d.Provider, call, text)
						}
					}
				}
				if strings.Contains(err.Error(), "bad secret") && !strings.Contains(err.Error(), "bad secret <redacted>") {
					t.Errorf("%s %s: the echo lost its redaction mark: %s", d.Provider, call, err)
				}
			}
		}
		telegramBase, bskyService = oldTG, oldBsky
		srv.Close()
	}
}
