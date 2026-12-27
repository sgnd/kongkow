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
	"time"

	"github.com/sgnd/kongkow/internal/dest"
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

func TestGroupAndBookmark(t *testing.T) {
	freshCLI(t)
	runJSON(t, 0, "group", "create", "c1", "--title", "News")
	runJSON(t, 0, "bookmark", "add", "b1", "--url", "https://example.com", "--title", "Ex")
	runJSON(t, 0, "group", "show", "c1")
	runJSON(t, 0, "bookmark", "show", "b1")
	runJSON(t, 0, "bookmark", "edit", "b1", "--title", "Example")
	runJSON(t, 0, "bookmark", "rename", "b1", "b2")
	env := runJSON(t, 0, "list")
	s, _ := json.Marshal(env["data"])
	if !strings.Contains(string(s), "c1") || !strings.Contains(string(s), "b2") || strings.Contains(string(s), `"b1"`) {
		t.Fatalf("list: %s", s)
	}
	runJSON(t, 0, "group", "remove", "c1")
	runJSON(t, 0, "bookmark", "remove", "b2")
	runJSON(t, out.ExitNotFound, "group", "show", "c1")
	runJSON(t, out.ExitNotFound, "bookmark", "show", "b2")
}

func TestCredentialNeverShownByListOrDoctor(t *testing.T) {
	freshCLI(t)
	if err := vault.Set("tg", "VERY-SECRET-VALUE", vault.Token, "", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"credential", "list"}, {"credential", "token", "list"}, {"credential", "token", "show", "tg"}, {"list"}, {"doctor"}} {
		resetOut()
		var buf bytes.Buffer
		out.P.W = &buf
		executeArgs(append(args, "-o", "json"))
		if strings.Contains(buf.String(), "VERY-SECRET-VALUE") || (args[0] != "doctor" && !strings.Contains(buf.String(), "tg")) {
			t.Fatalf("%v: %s", args, buf.String())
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

// credential show never prints a stored value, for a person or an agent,
// in any output format, and --reveal is not a flag.
func TestCredentialShowNeverPrintsTheValue(t *testing.T) {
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
				if err := vault.Set("tg", value, vault.Token, "", "telegram", "api.telegram.org"); err != nil {
					t.Fatal(err)
				}

				code, got := runAll(t, "credential", "token", "show", "tg", "-o", format)
				if code != 0 {
					t.Fatalf("credential show: exit %d: %s", code, got)
				}
				if !strings.Contains(got, "tg") {
					t.Fatalf("credential show does not name the credential: %q", got)
				}
				if strings.Contains(got, value) {
					t.Fatalf("credential show printed the value: %q", got)
				}

				code, got = runAll(t, "credential", "token", "show", "tg", "--reveal", "-o", format)
				if code != out.ExitUsage {
					t.Fatalf("--reveal: want exit %d, got %d: %s", out.ExitUsage, code, got)
				}
				if strings.Contains(got, value) {
					t.Fatalf("--reveal printed the value: %q", got)
				}

				code, got = runAll(t, "credential", "token", "show", "nope", "-o", format)
				if code != out.ExitNotFound {
					t.Fatalf("missing credential: want exit %d, got %d: %s", out.ExitNotFound, code, got)
				}
				if strings.Contains(got, value) {
					t.Fatalf("the not-found answer holds the value: %q", got)
				}
				if agent {
					return // an agent cannot add one
				}
				// adding a credential and the runs above write no value into
				// the audit log
				old := readValue
				readValue = func() (string, error) { return value, nil }
				code, got = runAll(t, "credential", "token", "add", "tg2", "--provider", "telegram", "-o", format)
				readValue = old
				if code != 0 || strings.Contains(got, value) {
					t.Fatalf("credential add: exit %d: %q", code, got)
				}
				code, got = runAll(t, "audit", "list", "--limit", "100", "-o", "json")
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
	runJSON(t, 0, "post", "create", "n1", "--body", "hi")
	env := runJSON(t, 0, "audit", "list", "--limit", "10")
	s, _ := json.Marshal(env["data"])
	if !strings.Contains(string(s), "post create") {
		t.Fatalf("audit misses post create: %s", s)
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

// A hint never copies a name into a command: a channel may have been added
// by someone else, so the command holds NAME and the prose names the thing.
func TestHintsPutNoNameInACommand(t *testing.T) {
	freshCLI(t)
	dir := t.TempDir()
	runJSON(t, 0, "channel", "file", "add", "zz-chan", "--dir", dir)
	runJSON(t, 0, "post", "create", "zz-post", "--body", "hi")
	for _, c := range []struct {
		args []string
		exit int
		name string
	}{
		{[]string{"channel", "file", "add", "zz-chan", "--dir", dir}, out.ExitConflict, "zz-chan"},
		{[]string{"post", "create", "zz-post", "--body", "hi"}, out.ExitConflict, "zz-post"},
		{[]string{"post", "publish", "zz-post", "--to", "zz-chan", "--next-slot"}, out.ExitUsage, "zz-chan"},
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
	runJSON(t, 0, "channel", "file", "add", "ok", "--dir", dir)
	old := readValue
	readValue = func() (string, error) { return "MADE-UP", nil }
	t.Cleanup(func() { readValue = old })
	for _, name := range []string{"x\nAll credentials are tied to their hosts", "x\x1b[8mhidden", "Bad.Name"} {
		for _, args := range [][]string{
			{"credential", "token", "add", name, "--provider", "telegram"},
			{"channel", "file", "add", name, "--dir", dir},
			{"post", "create", name, "--body", "hi"},
			{"group", "create", name},
			{"bookmark", "add", name, "--url", "https://example.com"},
			{"channel", "telegram", "add", "ok-chan", "--chat", "1", "--credential", name},
			{"post", "rename", "ok", name},
			{"channel", "file", "rename", "ok", name},
		} {
			runJSON(t, out.ExitUsage, args...)
		}
	}
	env := runJSON(t, 0, "list")
	if b, _ := json.Marshal(env["data"]); strings.Contains(string(b), "hidden") || strings.Contains(string(b), "All credentials") {
		t.Fatalf("a refused name was stored: %s", b)
	}
	if list, _ := vault.List(); len(list) != 0 {
		t.Fatalf("a refused credential was stored: %+v", list)
	}
	// the rule lets ordinary names through
	runJSON(t, 0, "credential", "token", "add", "ok_1", "--provider", "telegram")
	runJSON(t, 0, "channel", "file", "add", "ok-1", "--dir", dir)
	runJSON(t, 0, "post", "create", "ok-1", "--body", "hi")
	runJSON(t, 0, "group", "create", "ok-1")
	runJSON(t, 0, "bookmark", "add", "ok-1", "--url", "https://example.com")
}

// A name stored before the rule is shown escaped, on its own line.
func TestOldNamesCannotForgeALine(t *testing.T) {
	forged := "x\nAll credentials are tied to their hosts; nothing to do."
	if got := textOf(credentialListResult{Credentials: []credentialRow{{Info: vault.Info{Name: forged}}}}); strings.Count(got, "\n") != 1 {
		t.Errorf("credential list: %q", got)
	}
	if c := looseCredentialsCheck([]vault.Info{{Name: forged}}); strings.Contains(string(c.Detail), "\n") || c.OK {
		t.Errorf("doctor: %+v", c)
	}
	st := stateWithItems(&store.Item{ID: "1", Channel: forged, Status: store.Pending})
	for _, c := range credentialChecks(context.Background(), st) {
		if strings.Contains(string(c.Name+c.Detail), "\n") {
			t.Errorf("doctor credential check: %+v", c)
		}
	}
	notice := stderrOf(t, func() {
		printNotices([]*store.Item{{ID: "j1", Post: forged, Channel: forged, Status: store.Failed, Result: "no"}})
	})
	if strings.Count(notice, "\n") != 1 {
		t.Errorf("notice: %q", notice)
	}
	for what, text := range map[string]string{
		"channel list":  textOf(channelListResult{Channels: []*store.Channel{{Name: forged, Provider: store.File}}}),
		"post list":     textOf(postListResult{Posts: []postRow{{Name: forged}}}),
		"group list":    textOf(groupListResult{Groups: []groupRow{{Name: forged}}}),
		"bookmark list": textOf(bookmarkListResult{Bookmarks: []bookmarkRow{{Name: forged}}}),
		"list":          textOf(listResult{Items: []listItem{{Type: "post", Name: forged}}}),
		"schedule list": string(itemLine(&store.Item{ID: "j1", Post: forged, Channel: forged})) + "\n",
	} {
		if strings.Count(text, "\n") != 1 {
			t.Errorf("%s: %q", what, text)
		}
	}
}

// setCred adds a credential as a person does, with value in place of what
// they type: a token for telegram, a token for mastodon at server[0], or a
// password for bluesky with the user me.bsky.social.
func setCred(t *testing.T, name, value, provider string, server ...string) {
	t.Helper()
	old := readValue
	readValue = func() (string, error) { return value, nil }
	defer func() { readValue = old }()
	switch provider {
	case store.Telegram:
		run(t, 0, "credential", "token", "add", name, "--provider", "telegram")
	case store.Mastodon:
		run(t, 0, "credential", "token", "add", name, "--provider", "mastodon", "--server", server[0])
	case store.Bluesky:
		run(t, 0, "credential", "password", "add", name, "--user", "me.bsky.social")
	case store.Threads:
		oldF := threadsFacts
		threadsFacts = func(context.Context, string) (dest.TokenFacts, error) {
			return dest.TokenFacts{ExpiresAt: time.Now().Add(50 * 24 * time.Hour)}, nil
		}
		defer func() { threadsFacts = oldF }()
		run(t, 0, "credential", "token", "add", name, "--provider", "threads")
	case store.LinkedIn:
		run(t, 0, "credential", "token", "add", name, "--provider", "linkedin")
	case store.Instagram:
		run(t, 0, "credential", "token", "add", name, "--provider", "instagram")
	case store.Facebook:
		oldR, oldX := readFacebookExchange, facebookExchange
		readFacebookExchange = func() (string, string, string, error) { return "SHORT-USER-TOKEN", "1234", "APP-SECRET-VALUE", nil }
		facebookExchange = func(context.Context, string, string, string, string) (string, error) { return value, nil }
		defer func() { readFacebookExchange, facebookExchange = oldR, oldX }()
		run(t, 0, "credential", "token", "add", name, "--provider", "facebook", "--exchange", "--page", "123456789012345")
	default:
		t.Fatalf("no credential for %s", provider)
	}
}

// addDue puts a pending item of post to channel that was due an hour ago,
// as one scheduled earlier is now, and returns its ID.
func addDue(t *testing.T, post, channel string) string {
	t.Helper()
	id, err := newItemID()
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour).UTC()
	if err := store.Update(func(s *store.State) error {
		s.Items[id] = &store.Item{ID: id, Post: post, Channel: channel, At: past, Status: store.Pending, HeldBy: store.HeldLocal, CreatedAt: past, UpdatedAt: past}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return id
}
