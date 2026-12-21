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
// escaped: not in the error, the job result, doctor or the NOTICE line, in
// text or JSON. JSON holds the service's message with the secret hidden;
// text shows its start, as the value is long.
func TestEchoedSecretShowsNowhere(t *testing.T) {
	for _, kind := range []string{store.DestTelegram, store.DestMastodon, store.DestBluesky} {
		t.Run(kind, func(t *testing.T) {
			freshCLI(t)
			echoingServices(t, echoSecret)
			add := []string{"dest", "add", "d", "--kind", kind, "--secret-ref", "secret:s"}
			host := map[string]string{store.DestTelegram: "api.telegram.org", store.DestMastodon: "mastodon.example", store.DestBluesky: "bsky.social"}[kind]
			switch kind {
			case store.DestTelegram:
				add = append(add, "--target", "42")
			case store.DestMastodon:
				add = append(add, "--target", "https://mastodon.example")
			case store.DestBluesky:
				add = append(add, "--target", "me.bsky.social")
			}
			if err := vault.Set("s", echoSecret, kind, host); err != nil {
				t.Fatal(err)
			}
			runJSON(t, 0, add...)
			runJSON(t, 0, "post", "draft", "p", "--body", "hi")
			past := time.Now().Add(-time.Hour).Format(time.RFC3339)
			future := time.Now().Add(time.Hour).Format(time.RFC3339)
			runJSON(t, 0, "post", "schedule", "p", "--to", "d", "--at", past)
			runJSON(t, 0, "post", "schedule", "p", "--to", "d", "--at", future)

			for _, format := range []string{"text", "json"} {
				for _, args := range [][]string{
					{"post", "publish", "p", "--to", "d"},
					{"dest", "test", "d"},
					{"post", "status", "--run"},
					{"post", "status"},
					{"doctor"},
					{"audit", "--limit", "0"},
				} {
					_, text := runAll(t, append(args, "-o", format)...)
					for _, part := range echoSecretParts {
						if strings.Contains(text, part) {
							t.Errorf("%v -o %s shows the secret: %s", args, format, text)
							break
						}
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
			for _, j := range st.Jobs {
				if j.Status == store.JobFailed && !strings.Contains(j.Result, "bad secret <redacted>") {
					t.Errorf("the saved job result lost the server's message: %q", j.Result)
				}
			}
		})
	}
}

// A service's error is saved as its own text, the secret taken out and not
// quoted, so the job result in JSON is that text, and text output quotes it
// once: no escaped quote, no escaped backslash.
func TestAServiceErrorIsSavedUnquoted(t *testing.T) {
	freshCLI(t)
	echoingServices(t, echoSecret)
	if err := vault.Set("s", echoSecret, store.DestMastodon, "mastodon.example"); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "dest", "add", "d", "--kind", store.DestMastodon, "--target", "https://mastodon.example", "--secret-ref", "secret:s")
	runJSON(t, 0, "dest", "add", "f", "--kind", store.DestFile, "--target", t.TempDir())
	runJSON(t, 0, "post", "draft", "p", "--body", "hi")
	runJSON(t, 0, "post", "schedule", "p", "--to", "d", "--at", time.Now().Add(-time.Hour).Format(time.RFC3339))
	const want = "mastodon: bad secret <redacted>\nretry (HTTP 401)"
	runAll(t, "post", "status", "--run", "-o", "json")
	_, published := runAll(t, "post", "publish", "p", "--to", "d,f", "-o", "json")
	env := runJSON(t, 0, "post", "status")
	data, _ := env["data"].(map[string]any)
	jobs, _ := data["jobs"].([]any)
	if len(jobs) != 1 {
		t.Fatalf("want one job: %v", data)
	}
	if got, _ := jobs[0].(map[string]any)["result"].(string); got != want {
		t.Errorf("the saved result is %q, want %q", got, want)
	}
	env = runJSON(t, 0, "audit", "--limit", "0")
	b, _ := json.Marshal(env["data"])
	if strings.Count(string(b), `"error":"mastodon: bad secret \u003credacted\u003e\nretry (HTTP 401)"`)+strings.Count(string(b), `"error":"mastodon: bad secret <redacted>\nretry (HTTP 401)"`) != 2 {
		t.Errorf("the audit log does not hold the service's text twice: %s", b)
	}
	if !strings.Contains(published, `"error":"mastodon: bad secret <redacted>\nretry (HTTP 401)"`) {
		t.Errorf("the publish row does not hold the service's text: %s", published)
	}
	for _, args := range [][]string{{"post", "status"}, {"doctor", "--offline"}, {"audit", "--limit", "0"}} {
		_, text := runAll(t, append(args, "-o", "text")...)
		if !strings.Contains(text, `"mastodon: bad sec`) {
			t.Errorf("%v does not show the result quoted once: %q", args, text)
		}
		// only the lines that show the result: on Windows a path on
		// another line is quoted with its backslashes escaped
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "mastodon: bad") && (strings.Contains(line, `\"`) || strings.Contains(line, `\\`)) {
				t.Errorf("%v shows the result quoted twice: %q", args, text)
			}
		}
	}
}
