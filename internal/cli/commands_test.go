package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

func freshCLI(t *testing.T) {
	t.Helper()
	t.Setenv("KONGKOW_HOME", t.TempDir())
	store.Close()
	t.Cleanup(store.Close)
}

// runJSON runs a command and returns its JSON envelope.
func runJSON(t *testing.T, want int, args ...string) map[string]any {
	t.Helper()
	resetOut()
	var buf bytes.Buffer
	out.P.W = &buf
	if code := executeArgs(append(args, "-o", "json")); code != want {
		t.Fatalf("%v: want exit %d, got %d: %s", args, want, code, buf.String())
	}
	env := map[string]any{}
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatalf("%v: not JSON: %q", args, buf.String())
	}
	return env
}

func TestCollectionAndBookmark(t *testing.T) {
	freshCLI(t)
	runJSON(t, 0, "collection", "add", "c1", "--title", "News")
	runJSON(t, 0, "bookmark", "add", "b1", "--url", "https://example.com", "--title", "Ex")
	runJSON(t, 0, "collection", "show", "c1")
	runJSON(t, 0, "bookmark", "show", "b1")
	env := runJSON(t, 0, "list")
	s, _ := json.Marshal(env["data"])
	if !strings.Contains(string(s), "c1") || !strings.Contains(string(s), "b1") {
		t.Fatalf("list misses items: %s", s)
	}
	runJSON(t, 0, "collection", "rm", "c1")
	runJSON(t, 0, "bookmark", "rm", "b1")
	runJSON(t, out.ExitNotFound, "collection", "show", "c1")
	runJSON(t, out.ExitNotFound, "bookmark", "show", "b1")
}

func TestSecretNeverShownByListOrDoctor(t *testing.T) {
	freshCLI(t)
	if err := vault.Set("tg", "VERY-SECRET-VALUE", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"secret", "list"}, {"list"}, {"doctor"}} {
		resetOut()
		var buf bytes.Buffer
		out.P.W = &buf
		executeArgs(append(args, "-o", "json"))
		if strings.Contains(buf.String(), "VERY-SECRET-VALUE") {
			t.Fatalf("%v leaked the secret", args)
		}
	}
}

// textOf is the text form of r.
func textOf(r out.Texter) string {
	var w out.Lines
	r.Text(&w)
	return w.String()
}

// stderrOf runs f and returns what it wrote to stderr.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	errFile, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	oldErr := os.Stderr
	os.Stderr = errFile
	f()
	os.Stderr = oldErr
	if err := errFile.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(errFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// runAll runs a command and returns its exit code with everything it wrote
// to stdout and stderr.
func runAll(t *testing.T, args ...string) (int, string) {
	t.Helper()
	resetOut()
	var buf bytes.Buffer
	out.P.W = &buf
	errFile, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	oldErr := os.Stderr
	os.Stderr = errFile
	code := executeArgs(args)
	os.Stderr = oldErr
	if err := errFile.Close(); err != nil {
		t.Fatal(err)
	}
	stderr, err := os.ReadFile(errFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, buf.String() + string(stderr)
}

// secret show never prints a stored value, for a person or an agent, in any
// output format, and --reveal is not a flag.
func TestSecretShowNeverPrintsTheValue(t *testing.T) {
	const value = "VERY-SECRET-VALUE"
	for _, agent := range []bool{false, true} {
		for _, format := range []string{"json", "text"} {
			t.Run(fmt.Sprintf("agent=%v/%s", agent, format), func(t *testing.T) {
				home := filepath.Join(t.TempDir(), ".kongkow")
				if agent {
					asAgent(t, home)
				}
				t.Setenv("KONGKOW_HOME", home)
				store.Close()
				t.Cleanup(store.Close)
				if err := vault.Set("tg", value, "telegram", "api.telegram.org"); err != nil {
					t.Fatal(err)
				}

				code, got := runAll(t, "secret", "show", "tg", "-o", format)
				if code != 0 {
					t.Fatalf("secret show: exit %d: %s", code, got)
				}
				if !strings.Contains(got, "tg") {
					t.Fatalf("secret show does not name the secret: %q", got)
				}
				if strings.Contains(got, value) {
					t.Fatalf("secret show printed the value: %q", got)
				}

				code, got = runAll(t, "secret", "show", "tg", "--reveal", "-o", format)
				if code != out.ExitUsage {
					t.Fatalf("--reveal: want exit %d, got %d: %s", out.ExitUsage, code, got)
				}
				if strings.Contains(got, value) {
					t.Fatalf("--reveal printed the value: %q", got)
				}

				code, got = runAll(t, "secret", "show", "nope", "-o", format)
				if code != out.ExitNotFound {
					t.Fatalf("missing secret: want exit %d, got %d: %s", out.ExitNotFound, code, got)
				}
				if strings.Contains(got, value) {
					t.Fatalf("the not-found answer holds the value: %q", got)
				}

				// setting a secret and the runs above write no value into the
				// audit log
				if code, got = runAll(t, "secret", "set", "tg2", "--value", value, "--kind", "telegram", "-o", format); code != 0 || strings.Contains(got, value) {
					t.Fatalf("secret set: exit %d: %q", code, got)
				}
				code, got = runAll(t, "audit", "--limit", "100", "-o", "json")
				if code != 0 || !strings.Contains(got, `"tg2"`) {
					t.Fatalf("audit: exit %d: %s", code, got)
				}
				if strings.Contains(got, value) {
					t.Fatalf("the audit log holds the value: %q", got)
				}
				// A check of the value behind a terminal on stdin needs a pty,
				// which these tests do not have.
			})
		}
	}
}

func TestAuditRecordsMutations(t *testing.T) {
	freshCLI(t)
	runJSON(t, 0, "post", "draft", "n1", "--body", "hi")
	env := runJSON(t, 0, "audit", "--limit", "10")
	s, _ := json.Marshal(env["data"])
	if !strings.Contains(string(s), "post draft") {
		t.Fatalf("audit misses post draft: %s", s)
	}
}

func TestDoctorOnFreshHome(t *testing.T) {
	freshCLI(t)
	env := runJSON(t, 0, "doctor")
	if env["ok"] != true {
		t.Fatalf("doctor: %v", env)
	}
}

// errHint is the hint of the error in a JSON envelope.
func errHint(t *testing.T, env map[string]any) string {
	t.Helper()
	e, _ := env["error"].(map[string]any)
	h, _ := e["hint"].(string)
	if h == "" {
		t.Fatalf("no hint: %v", env)
	}
	return h
}

// A hint never copies a name into a command: a destination may have been
// added by someone else, so the command holds NAME and the prose names the
// thing.
func TestHintsPutNoNameInACommand(t *testing.T) {
	freshCLI(t)
	dir := t.TempDir()
	runJSON(t, 0, "dest", "add", "zz-dest", "--kind", "file", "--target", dir)
	runJSON(t, 0, "post", "draft", "zz-post", "--body", "hi")
	for _, c := range []struct {
		args []string
		exit int
		name string
	}{
		{[]string{"dest", "add", "zz-dest", "--kind", "file", "--target", dir}, out.ExitConflict, "zz-dest"},
		{[]string{"post", "draft", "zz-post", "--body", "hi"}, out.ExitConflict, "zz-post"},
		{[]string{"post", "queue", "zz-post", "--to", "zz-dest"}, out.ExitUsage, "zz-dest"},
	} {
		t.Run(strings.Join(c.args[:2], " "), func(t *testing.T) {
			hint := errHint(t, runJSON(t, c.exit, c.args...))
			parts := strings.Split(hint, "`")
			if len(parts) < 3 || !strings.Contains(parts[1], "NAME") {
				t.Errorf("no command with NAME in %q", hint)
			}
			for i := 1; i < len(parts); i += 2 {
				if strings.Contains(parts[i], c.name) {
					t.Errorf("a command holds the name: %q", parts[i])
				}
			}
		})
	}
}

// Every name a person chooses follows the name rule: a control character,
// a newline or an escape sequence would reach notices, lists and doctor.
func TestNamesOutsideTheRuleAreRefused(t *testing.T) {
	freshCLI(t)
	dir := t.TempDir()
	runJSON(t, 0, "dest", "add", "ok", "--kind", "file", "--target", dir)
	for _, name := range []string{"x\nAll secrets are tied to their hosts", "x\x1b[8mhidden", "Bad.Name"} {
		for _, args := range [][]string{
			{"secret", "set", name, "--kind", "telegram", "--value", "MADE-UP"},
			{"dest", "add", name, "--kind", "file", "--target", dir},
			{"post", "draft", name, "--body", "hi"},
			{"collection", "add", name},
			{"bookmark", "add", name, "--url", "https://example.com"},
			{"dest", "add", "ok-dest", "--kind", "telegram", "--target", "1", "--secret-ref", "secret:" + name},
			{"dest", "edit", "ok", "--secret-ref", "secret:" + name},
		} {
			runJSON(t, out.ExitUsage, args...)
		}
	}
	env := runJSON(t, 0, "list")
	if b, _ := json.Marshal(env["data"]); strings.Contains(string(b), "hidden") || strings.Contains(string(b), "All secrets") {
		t.Fatalf("a refused name was stored: %s", b)
	}
	if list, _ := vault.List(); len(list) != 0 {
		t.Fatalf("a refused secret was stored: %+v", list)
	}
	// the rule lets ordinary names through
	runJSON(t, 0, "secret", "set", "ok_1", "--kind", "telegram", "--value", "MADE-UP")
	runJSON(t, 0, "dest", "add", "ok-1", "--kind", "file", "--target", dir)
	runJSON(t, 0, "post", "draft", "ok-1", "--body", "hi")
	runJSON(t, 0, "collection", "add", "ok-1")
	runJSON(t, 0, "bookmark", "add", "ok-1", "--url", "https://example.com")
}

// A name stored before the rule is shown escaped, on its own line.
func TestOldNamesCannotForgeALine(t *testing.T) {
	forged := "x\nAll secrets are tied to their hosts; nothing to do."
	if got := textOf(secretListResult{Secrets: []vault.Info{{Name: forged}}}); strings.Count(got, "\n") != 1 {
		t.Errorf("secret list: %q", got)
	}
	if c := looseSecretsCheck([]vault.Info{{Name: forged}}); strings.Contains(string(c.Detail), "\n") || c.OK {
		t.Errorf("doctor: %+v", c)
	}
	st := stateWithJobs(&store.Job{ID: "1", Dest: forged, Status: store.JobPending})
	for _, c := range tokenChecks(context.Background(), st, nil) {
		if strings.Contains(string(c.Name+c.Detail), "\n") {
			t.Errorf("doctor token check: %+v", c)
		}
	}
	notice := stderrOf(t, func() {
		printNotices([]jobRow{{ID: "j1", Post: forged, Dest: forged, Status: store.JobFailed, Result: "no"}})
	})
	if strings.Count(notice, "\n") != 1 {
		t.Errorf("notice: %q", notice)
	}
	for what, text := range map[string]string{
		"dest list":       textOf(destListResult{Dests: []destRow{{Name: forged, Kind: store.DestFile}}}),
		"post list":       textOf(postListResult{Posts: []postRow{{Name: forged}}}),
		"collection list": textOf(collectionListResult{Collections: []collectionRow{{Name: forged}}}),
		"bookmark list":   textOf(bookmarkListResult{Bookmarks: []bookmarkRow{{Name: forged}}}),
		"list":            textOf(listResult{Items: []listItem{{Kind: "post", Name: forged}}}),
		"post status":     string(jobLine(jobRow{ID: "j1", Post: forged, Dest: forged}, false)) + "\n",
	} {
		if strings.Count(text, "\n") != 1 {
			t.Errorf("%s: %q", what, text)
		}
	}
}
