package cli

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// echoSecret holds every character that quoting escapes: a backtick, "$",
// "!", a quote and a backslash. It fits a header and a URL path.
const echoSecret = "Pa$$w0rd!q`k\"z\\SECRETTAIL"

// echoSecretParts are pieces of every form of echoSecret, raw or escaped.
var echoSecretParts = []string{"w0rd", "SECRET", "TAIL"}

// echoingServices answers every call of every service with a refusal that
// repeats the secret it was sent and a line break. Each connection kongkow
// makes, whatever host it names, goes to this local server: no call leaves
// this machine.
func echoingServices(t *testing.T, secret string) {
	t.Helper()
	echo, _ := json.Marshal("bad secret " + secret + "\nretry")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"description":` + string(echo) + `,"message":` + string(echo) + `}`))
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
		},
		TLSClientConfig: srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone(),
	}
	tr.TLSClientConfig.RootCAs = roots
	tr.TLSClientConfig.ServerName = "example.com" // a name in the test server's certificate
	old := http.DefaultTransport
	http.DefaultTransport = tr
	t.Cleanup(func() { http.DefaultTransport = old; tr.CloseIdleConnections() })
}

// A service that repeats the secret in its error never gets it shown, raw or
// escaped: not in the error, the item's result, doctor or the NOTICE line,
// in text or JSON. JSON holds the service's message with the secret hidden;
// text shows its start, as the value is long.
func TestEchoedSecretShowsNowhere(t *testing.T) {
	for _, provider := range []string{store.Telegram, store.Mastodon, store.Bluesky} {
		t.Run(provider, func(t *testing.T) {
			freshCLI(t)
			echoingServices(t, echoSecret)
			add := []string{"channel", provider, "add", "d", "--credential", "s"}
			host := map[string]string{store.Telegram: "api.telegram.org", store.Mastodon: "mastodon.example", store.Bluesky: "bsky.social"}[provider]
			user := ""
			switch provider {
			case store.Telegram:
				add = append(add, "--chat", "42")
			case store.Mastodon:
				add = append(add, "--server", "https://mastodon.example")
			case store.Bluesky:
				user = "me.bsky.social"
			}
			if err := vault.Set("s", echoSecret, vault.KindFor(provider), user, provider, host); err != nil {
				t.Fatal(err)
			}
			runJSON(t, 0, add...)
			runJSON(t, 0, "post", "create", "p", "--body", "hi")
			future := time.Now().Add(time.Hour).Format(time.RFC3339)
			addDue(t, "p", "d")
			runJSON(t, 0, "post", "publish", "p", "--to", "d", "--at", future)

			for _, format := range []string{"text", "json"} {
				for _, args := range [][]string{
					{"post", "publish", "p", "--to", "d"},
					{"channel", provider, "test", "d"},
					{"test"},
					{"schedule", "start", "--once"},
					{"schedule", "list"},
					{"doctor"},
					{"audit", "list", "--limit", "0"},
				} {
					_, text := runAll(t, append(args, "-o", format)...)
					for _, part := range echoSecretParts {
						if strings.Contains(text, part) {
							t.Errorf("%v -o %s shows the secret: %s", args, format, text)
							break
						}
					}
					if format == "json" && args[0] == "schedule" && args[1] == "start" {
						continue // the text run before sent the due item
					}
					// text output shows a long value cut, its start kept
					shown := map[string]string{"json": "bad secret <redacted>", "text": "bad sec"}[format]
					if !strings.Contains(text, shown) {
						t.Errorf("%v -o %s does not show the server's message with the secret hidden: %s", args, format, text)
					}
				}
			}
			st, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range st.Items {
				if it.Status == store.Failed && !strings.Contains(it.Result, "bad secret <redacted>") {
					t.Errorf("the saved result lost the server's message: %q", it.Result)
				}
			}
		})
	}
}

// A service's error is saved as its own text, the secret taken out and not
// quoted, so an item's result in JSON is that text, and text output quotes
// it once: no escaped quote, no escaped backslash.
func TestAServiceErrorIsSavedUnquoted(t *testing.T) {
	freshCLI(t)
	echoingServices(t, echoSecret)
	if err := vault.Set("s", echoSecret, vault.Token, "", store.Mastodon, "mastodon.example"); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "channel", "mastodon", "add", "d", "--server", "https://mastodon.example", "--credential", "s")
	runJSON(t, 0, "channel", "file", "add", "f", "--dir", t.TempDir())
	runJSON(t, 0, "post", "create", "p", "--body", "hi")
	addDue(t, "p", "d")
	const want = "mastodon: bad secret <redacted>\nretry (HTTP 401)"
	runAll(t, "schedule", "start", "--once", "-o", "json")
	_, published := runAll(t, "post", "publish", "p", "--to", "d,f", "-o", "json")
	env := runJSON(t, 0, "schedule", "list", "--status", "failed")
	items, _ := env["data"].(map[string]any)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("want two failed items, the scheduled one and the one sent now: %v", env["data"])
	}
	for _, it := range items {
		if got, _ := it.(map[string]any)["result"].(string); !strings.HasPrefix(got, want) {
			t.Errorf("the saved result is %q, want it to start with %q", got, want)
		}
	}
	env = runJSON(t, 0, "audit", "list", "--limit", "0")
	b, _ := json.Marshal(env["data"])
	if n := strings.Count(string(b), `bad secret \u003credacted\u003e\nretry (HTTP 401)"`) + strings.Count(string(b), `bad secret <redacted>\nretry (HTTP 401)"`); n != 2 {
		t.Errorf("the audit log does not hold the service's text twice (%d): %s", n, b)
	}
	if !strings.Contains(published, `"error":"mastodon: bad secret <redacted>\nretry (HTTP 401)"`) {
		t.Errorf("the publish row does not hold the service's text: %s", published)
	}
	for _, args := range [][]string{{"schedule", "list"}, {"doctor", "--offline"}, {"audit", "list", "--limit", "0"}} {
		_, text := runAll(t, append(args, "-o", "text")...)
		if !strings.Contains(text, `"mastodon: bad sec`) {
			t.Errorf("%v does not show the result quoted once: %q", args, text)
		}
		// only the lines that show the result: on Windows a path on
		// another line is quoted with its backslashes escaped
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "bad") && (strings.Contains(line, `\"`) || strings.Contains(line, `\\`)) {
				t.Errorf("%v shows the result quoted twice: %q", args, text)
			}
		}
	}
}
