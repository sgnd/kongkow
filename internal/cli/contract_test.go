package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// A wrong number of arguments is a usage error, exit 2, in the format asked
// for.
func TestWrongArgumentCountIsUsage(t *testing.T) {
	freshCLI(t)
	for _, args := range [][]string{{"post", "show", "a", "b"}, {"post", "create"}, {"schema", "extra"}} {
		env := runJSON(t, out.ExitUsage, args...)
		e, _ := env["error"].(map[string]any)
		if e["code"] != "USAGE" {
			t.Errorf("%v: code %v, want USAGE", args, e["code"])
		}
		if msg, _ := e["message"].(string); strings.HasPrefix(msg, `"`) || !strings.Contains(msg, "kongkow "+args[0]) {
			t.Errorf("%v: message %q should name the command, unquoted", args, msg)
		}
		code, stdout, stderr := runBoth(t, append(args, "-o", "text")...)
		if code != out.ExitUsage || strings.Contains(stdout, `"ok"`) || !strings.Contains(stderr, "Error: ") {
			t.Errorf("%v -o text: exit %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}

// services points every call kongkow makes at addr, through a transport
// that trusts srv's certificate and waits at most wait for an answer. No
// call leaves this machine.
func services(t *testing.T, srv *httptest.Server, addr string, wait time.Duration) {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
		},
		TLSClientConfig:       &tls.Config{RootCAs: roots, ServerName: "example.com"},
		ResponseHeaderTimeout: wait,
	}
	old := http.DefaultTransport
	http.DefaultTransport = tr
	t.Cleanup(func() { http.DefaultTransport = old; tr.CloseIdleConnections() })
}

// A network failure gives the exit code the schema names: 4 when nothing
// answers, 7 when the answer does not come in time, 5 when the service
// refuses. Every command that calls one service gives the same.
func TestNetworkFailuresHaveTheirExitCodes(t *testing.T) {
	stall := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer stall-token-1" {
			select {
			case <-stall:
			case <-r.Context().Done():
			}
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"the token is not valid"}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stall) })
	closed := httptest.NewUnstartedServer(nil)
	closedAddr := closed.Listener.Addr().String()
	closed.Listener.Close()

	cases := []struct {
		name, addr, token, code string
		exit                    int
	}{
		{"no answer", closedAddr, "refused-token-1", "CONNECT_FAILED", out.ExitConnect},
		{"too slow", srv.Listener.Addr().String(), "stall-token-1", "TIMEOUT", out.ExitTimeout},
		{"refused", srv.Listener.Addr().String(), "refused-token-1", "REMOTE_REFUSED", out.ExitRemote},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			freshCLI(t)
			services(t, srv, c.addr, 200*time.Millisecond)
			if err := vault.Set("s", c.token, vault.Token, "", store.Mastodon, "mastodon.example"); err != nil {
				t.Fatal(err)
			}
			runJSON(t, 0, "channel", "mastodon", "add", "d", "--server", "https://mastodon.example", "--credential", "s")
			runJSON(t, 0, "post", "create", "p", "--body", "hi")
			for _, args := range [][]string{{"post", "publish", "p", "--to", "d"}, {"channel", "mastodon", "info", "d"}} {
				env := runJSON(t, c.exit, args...)
				if e, _ := env["error"].(map[string]any); e["code"] != c.code || strings.Contains(fmt.Sprint(e["hint"]), "--timeout") {
					t.Errorf("%v: error %v, want code %s and no hint for a flag that does not exist", args, e, c.code)
				}
			}
			env := runJSON(t, out.ExitError, "test", "d")
			if b, _ := json.Marshal(env["data"]); !strings.Contains(string(b), `"code":"`+c.code+`"`) {
				t.Errorf("test: the row lacks code %s: %s", c.code, b)
			}
		})
	}
}

// usePassphrase makes p the vault passphrase of the commands that follow.
func usePassphrase(t *testing.T, p string) {
	t.Helper()
	store.Close()
	t.Setenv("KONGKOW_VAULT_PASS", p)
	vault.TakeUnlockEnv()
	t.Cleanup(func() {
		store.Close()
		os.Setenv("KONGKOW_VAULT_PASS", "") // later tests make key-file stores
		vault.TakeUnlockEnv()
	})
}

// A passphrase store opened without its passphrase, or with another one, is
// VAULT_LOCKED: not a damaged store, and nothing tells the person to restore
// a backup. A passphrase shorter than vault.MinPassphrase makes no store.
func TestAPassphraseStoreSaysItIsLocked(t *testing.T) {
	freshCLI(t)
	usePassphrase(t, "fourteen chars")
	env := runJSON(t, out.ExitUsage, "post", "create", "p", "--body", "hi")
	if e, _ := env["error"].(map[string]any); !strings.Contains(fmt.Sprint(e["message"]), "15") {
		t.Errorf("a short passphrase: %v", e)
	}
	if _, err := os.Stat(store.DBPath()); !os.IsNotExist(err) {
		t.Fatalf("a short passphrase made a store: %v", err)
	}

	usePassphrase(t, "a made-up passphrase of some length")
	runJSON(t, 0, "post", "create", "p", "--body", "hi")
	for _, p := range []string{"", "another made-up passphrase"} {
		usePassphrase(t, p)
		env := runJSON(t, out.ExitError, "list")
		e, _ := env["error"].(map[string]any)
		if e["code"] != "VAULT_LOCKED" || !strings.Contains(fmt.Sprint(e["hint"]), "KONGKOW_VAULT_PASS") || strings.Contains(fmt.Sprint(e["hint"]), "backup") {
			t.Errorf("passphrase %q: %v", p, e)
		}
	}
	usePassphrase(t, "a made-up passphrase of some length")
	runJSON(t, 0, "post", "show", "p")
}
