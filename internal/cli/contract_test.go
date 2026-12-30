package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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
	// an unknown command or flag fails before the same setup
	for _, args := range [][]string{{"-o", "text", "bogus"}, {"--output=text", "bogus"}, {"-o", "text", "post", "list", "--nope"}, {"post", "list", "--nope", "-otext"}} {
		code, stdout, stderr := runBoth(t, args...)
		if code != out.ExitUsage || strings.Contains(stdout, `"ok"`) || !strings.Contains(stderr, "Error: ") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}

// A mistyped command or flag is one plain line: the word the person typed in
// quotes and escaped, the rest kongkow's own words. JSON carries the same
// message, quoted once by JSON only. The code stays USAGE, exit 2.
func TestUnknownCommandAndFlagArePlain(t *testing.T) {
	freshCLI(t)
	for _, c := range []struct {
		args          []string
		message, hint string
	}{
		{[]string{"nope"}, `unknown command "nope" for kongkow`, out.UsageHint},
		{[]string{"pots"}, `unknown command "pots" for kongkow`, "did you mean `kongkow post`? " + out.UsageHint},
		{[]string{""}, `unknown command "" for kongkow`, out.UsageHint},
		{[]string{"help", "nope"}, `unknown command "nope" for kongkow`, out.UsageHint},
		{[]string{"help", "pots"}, `unknown command "pots" for kongkow`, "did you mean `kongkow post`? " + out.UsageHint},
		{[]string{"кино"}, `unknown command "кино" for kongkow`, out.UsageHint},
		{[]string{"post", "creat"}, `unknown command "creat" for kongkow post`, "did you mean `kongkow post create`? " + out.UsageHint},
		{[]string{"post", "bogus"}, `unknown command "bogus" for kongkow post`, out.UsageHint},
		{[]string{"a\x1b[31mb"}, `unknown command "a\x1b[31mb" for kongkow`, out.UsageHint},
		{[]string{"--nope"}, `unknown flag "--nope" for kongkow`, out.UsageHint},
		{[]string{"--nope", "post"}, `unknown flag "--nope" for kongkow`, out.UsageHint},
		{[]string{"post", "--nope"}, `unknown flag "--nope" for kongkow post`, out.UsageHint},
		{[]string{"post", "list", "--nope=1"}, `unknown flag "--nope" for kongkow post list`, out.UsageHint},
		{[]string{"-x"}, `unknown flag "-x" for kongkow`, out.UsageHint},
		{[]string{"post", "list", "-ux"}, `unknown flag "-u" in "-ux" for kongkow post list`, out.UsageHint},
		{[]string{"audit", "list", "--limit", "abc"}, `invalid value "abc" for flag --limit: want int`, out.UsageHint},
		{[]string{"post", "list", "---x"}, `bad flag syntax "---x" for kongkow post list`, out.UsageHint},
	} {
		env := runJSON(t, out.ExitUsage, c.args...)
		e, _ := env["error"].(map[string]any)
		if e["code"] != "USAGE" || e["message"] != c.message || e["hint"] != c.hint {
			t.Errorf("%q -o json: got %v, want message %q, hint %q", c.args, e, c.message, c.hint)
		}
		code, stdout, stderr := runBoth(t, append(c.args, "-o", "text")...)
		want := "Error: " + c.message + "\nHint: " + c.hint + "\n(code USAGE, exit 2)\n"
		if code != out.ExitUsage || stdout != "" || stderr != want {
			t.Errorf("%q -o text: exit %d, stdout %q, stderr %q, want %q", c.args, code, stdout, stderr, want)
		}
	}
	// a value missing at the end of the line, so no -o: the format is the
	// one for a pipe, JSON
	for args, want := range map[string]string{"audit list --limit": "flag --limit needs a value", "post list -o": "flag -o needs a value"} {
		resetOut()
		var buf bytes.Buffer
		out.P.W = &buf
		if code := executeArgs(strings.Fields(args)); code != out.ExitUsage || !strings.Contains(buf.String(), `"message":"`+want+`"`) {
			t.Errorf("%s: exit %d, %s", args, code, buf.String())
		}
	}
}

// help, help with a command and --help still print the help, exit 0.
func TestHelpStillWorks(t *testing.T) {
	freshCLI(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"help"}, "kongkow [command]"},
		{[]string{"help", "post"}, "kongkow post [command]"},
		{[]string{"--help"}, "kongkow [command]"},
		{[]string{"post", "--help"}, "kongkow post [command]"},
	} {
		resetOut()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		old := os.Stdout
		os.Stdout = w
		code := func() int {
			defer func() { os.Stdout = old; w.Close() }()
			return executeArgs(c.args)
		}()
		b, _ := io.ReadAll(r)
		r.Close()
		if code != 0 || !strings.Contains(string(b), "Usage:") || !strings.Contains(string(b), c.want) {
			t.Errorf("%q: exit %d, printed %q", c.args, code, b)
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

// pathsOf adds the field paths of v, written as dataFields writes them.
func pathsOf(v any, prefix string, paths map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			paths[prefix+k] = true
			pathsOf(x, prefix+k+".", paths)
		}
	case []any:
		p := strings.TrimSuffix(prefix, ".") + "[]."
		for _, x := range v {
			pathsOf(x, p, paths)
		}
	}
}

// listed reports whether path is in fields, or sits inside a listed field
// that lists no fields of its own (a map, whose keys vary).
func listed(path string, fields []string) bool {
	if slices.Contains(fields, path) {
		return true
	}
	for _, f := range fields {
		inside := strings.HasPrefix(path, f+".") || strings.HasPrefix(path, f+"[].")
		if inside && !slices.ContainsFunc(fields, func(g string) bool { return strings.HasPrefix(g, f+".") || strings.HasPrefix(g, f+"[].") }) {
			return true
		}
	}
	return false
}

// Every command of the schema lists the fields of its data, and what each
// command prints holds no field its list lacks.
func TestSchemaListsTheDataFields(t *testing.T) {
	sc := schemaOf(newRoot())
	used := map[string]bool{}
	for _, c := range sc.Commands {
		used[dataKey(c.Path)] = true
		if len(c.Data) == 0 {
			t.Errorf("%s lists no data fields", c.Path)
		}
	}
	for k := range printed {
		if !used[k] {
			t.Errorf("printed names %q, which is no command", k)
		}
	}

	outDir := setupJobs(t)
	setCred(t, "tg", "MADE-UP", "telegram")
	run(t, 0, "channel", "telegram", "add", "tg", "--chat", "1", "--credential", "tg")
	run(t, 0, "group", "create", "g", "--title", "G")
	run(t, 0, "group", "edit", "g", "--add", "n1,f1")
	run(t, 0, "post", "publish", "n1", "--to", "@g")
	future := time.Now().Add(48 * time.Hour).Format("2006-01-02 15:04")
	runs := [][]string{
		{"list"}, {"status"}, {"version"}, {"schema"}, {"doctor", "--offline"}, {"config", "show"}, {"config", "get", "audit"},
		{"bookmark", "add", "b", "--url", "https://example.com"}, {"bookmark", "edit", "b", "--title", "B"},
		{"bookmark", "show", "b"}, {"bookmark", "list"}, {"bookmark", "rename", "b", "b2"}, {"bookmark", "remove", "b2"},
		{"channel", "file", "add", "f2", "--dir", outDir}, {"channel", "file", "edit", "f2", "--notes", "x"},
		{"channel", "file", "show", "f1"}, {"channel", "telegram", "show", "tg"}, {"channel", "file", "list"},
		{"channel", "file", "test", "f1"}, {"channel", "file", "rename", "f2", "f3"}, {"channel", "file", "remove", "f3"},
		{"channel", "telegram", "info", "tg", "--dry-run"},
		{"credential", "list"}, {"credential", "token", "list"}, {"credential", "token", "show", "tg"},
		{"group", "show", "g"}, {"group", "list"}, {"group", "create", "g2"}, {"group", "rename", "g2", "g3"}, {"group", "remove", "g3"},
		{"post", "create", "p2", "--body", "x"}, {"post", "edit", "p2", "--title", "T"}, {"post", "list"}, {"post", "show", "n1"},
		{"post", "rename", "p2", "p3"}, {"post", "remove", "p3"}, {"post", "publish", "n1", "--to", "f1", "--dry-run"},
		{"post", "publish", "n1", "--to", "f1", "--at", future}, {"schedule", "list"}, {"schedule", "start", "--once"},
		{"schedule", "stop"}, {"test", "f1"}, {"audit", "list"}, {"audit", "check"},
		{"audit", "export", "--file", filepath.Join(t.TempDir(), "audit.jsonl")},
	}
	for _, args := range runs {
		env := runJSON(t, 0, args...)
		path, _ := env["command"].(string)
		paths := map[string]bool{}
		pathsOf(env["data"], "", paths)
		want := dataFields(path)
		for p := range paths {
			if !listed(p, want) {
				t.Errorf("%v prints %s, which the schema of %q does not list (%v)", args, p, path, want)
			}
		}
	}
	id := addDue(t, "n1", "f1")
	if err := store.Update(func(s *store.State) error { s.Items[id].At = time.Now().Add(time.Hour); return nil }); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"schedule", "show", id}, {"schedule", "edit", id, "--at", future}, {"schedule", "remove", id}} {
		env := runJSON(t, 0, args...)
		paths := map[string]bool{}
		pathsOf(env["data"], "", paths)
		for p := range paths {
			if want := dataFields(args[0] + " " + args[1]); !listed(p, want) {
				t.Errorf("%v prints %s, which the schema does not list (%v)", args, p, want)
			}
		}
	}
}

// audit list and audit export give each entry's time in UTC, as every other
// time kongkow prints, whatever the computer's zone.
func TestAuditTimeIsUTC(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("east", 7*3600)
	t.Cleanup(func() { time.Local = old })
	freshCLI(t)
	runJSON(t, 0, "post", "create", "p", "--body", "hi")
	env := runJSON(t, 0, "audit", "list")
	entries, _ := env["data"].(map[string]any)["entries"].([]any)
	if len(entries) == 0 {
		t.Fatal("no audit entry")
	}
	for _, e := range entries {
		if tm := fmt.Sprint(e.(map[string]any)["time"]); !strings.HasSuffix(tm, "Z") {
			t.Errorf("audit time %s is not UTC", tm)
		}
	}
}

// A relative --dir or --media is kept as a full path, so the scheduler,
// which runs in another folder, finds it; a --media file that is not
// there is refused when the post is made or changed.
func TestPathsAreKeptWhole(t *testing.T) {
	freshCLI(t)
	work := t.TempDir()
	t.Chdir(work)
	if err := os.Mkdir("out", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("a.png", []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantDir, wantImg := filepath.Join(work, "out"), filepath.Join(work, "a.png")
	runJSON(t, 0, "channel", "file", "add", "f", "--dir", "out")
	runJSON(t, 0, "channel", "file", "add", "g", "--dir", wantDir)
	runJSON(t, 0, "channel", "file", "edit", "g", "--dir", "./out", "--yes")
	for _, name := range []string{"f", "g"} {
		env := runJSON(t, 0, "channel", "file", "show", name)
		if d := env["data"].(map[string]any)["dir"]; d != wantDir {
			t.Errorf("channel %s: dir %v, want %s", name, d, wantDir)
		}
	}
	runJSON(t, 0, "post", "create", "p", "--body", "hi", "--media", "a.png")
	runJSON(t, 0, "post", "create", "q", "--body", "hi")
	runJSON(t, 0, "post", "edit", "q", "--media", "a.png")
	for _, name := range []string{"p", "q"} {
		env := runJSON(t, 0, "post", "show", name)
		if m := fmt.Sprint(env["data"].(map[string]any)["media"]); m != "["+wantImg+"]" {
			t.Errorf("post %s: media %s, want [%s]", name, m, wantImg)
		}
	}
	runJSON(t, out.ExitUsage, "post", "create", "r", "--body", "hi", "--media", "missing.png")
	runJSON(t, out.ExitUsage, "post", "edit", "q", "--media", "a.png,missing.png")
	runJSON(t, out.ExitUsage, "post", "edit", "q", "--media", "out")
	runJSON(t, out.ExitNotFound, "post", "show", "r")
}

// An audit entry that cannot be written is said on stderr, once, and the
// command still does its work.
func TestAFailedAuditWriteIsSaid(t *testing.T) {
	setupJobs(t)
	store.Close()
	db, err := sql.Open("sqlite", store.Path(store.StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER no_audit BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT, 'made-up full disk'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runBoth(t, "post", "create", "p", "--body", "hi", "-o", "json")
	if code != 0 || !strings.Contains(stdout, `"warnings"`) || !strings.Contains(stdout, "made-up full disk") {
		t.Fatalf("exit %d: %s", code, stdout)
	}
	if n := strings.Count(stderr, "\n"); n != 1 || !strings.Contains(stderr, "Warning: the audit log has no entry") {
		t.Errorf("want one line that says the audit entry is missing, got %d: %q", n, stderr)
	}
	runJSON(t, 0, "post", "show", "p")
}

// kongkow --version is kongkow version: the same envelope, for an AI agent
// in another home too.
func TestVersionFlagIsVersion(t *testing.T) {
	freshCLI(t)
	want := runJSON(t, 0, "version")
	got := runJSON(t, 0, "--version")
	if got["command"] != "version" || fmt.Sprint(got["data"]) != fmt.Sprint(want["data"]) {
		t.Errorf("--version gave %v, version gave %v", got, want)
	}
	asAgent(t, filepath.Join(t.TempDir(), ".kongkow"))
	if env := runJSON(t, 0, "--version"); env["command"] != "version" {
		t.Errorf("an agent's --version gave %v", env)
	}
	runJSON(t, out.ExitUsage, "list", "--version")
}
