package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// oldStore is a fresh data folder holding a copy of the store made by
// kongkow v0.2.0 (internal/vault/testdata), unlocked with its made-up
// passphrase.
func oldStore(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "vault", "testdata", "v0-2-0-store", "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, store.StoreFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONGKOW_HOME", home)
	t.Setenv("KONGKOW_VAULT_PASS", "made-up fixture passphrase")
	store.Close()
	t.Cleanup(func() {
		store.Close()
		// forget the passphrase, so later tests make key-file stores
		os.Setenv("KONGKOW_VAULT_PASS", "")
		vault.TakeUnlockEnv()
	})
	return home
}

// doctor names every secret that is tied to no host, says how to set it
// again, and does not call kongkow ready while one is there.
func TestDoctorNamesSecretsTiedToNoHost(t *testing.T) {
	for _, c := range []struct {
		args []string
		exit int
	}{
		{[]string{"doctor", "--offline"}, 0},
		// the scheduled job's destination uses a secret tied to no host
		{[]string{"doctor"}, 1},
	} {
		args := c.args
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			oldStore(t)
			env := runJSON(t, c.exit, args...)
			b, _ := json.Marshal(env["data"])
			var r doctorReport
			if err := json.Unmarshal(b, &r); err != nil {
				t.Fatal(err)
			}
			var c *doctorCheck
			for i := range r.Checks {
				if r.Checks[i].Name == "secrets" {
					c = &r.Checks[i]
				}
			}
			if c == nil || c.OK {
				t.Fatalf("no failing secrets check: %+v", r.Checks)
			}
			for _, name := range []string{"masto", "planted", "wrongkind"} {
				if !strings.Contains(string(c.Detail), name) {
					t.Errorf("the check does not name %s: %q", name, string(c.Detail))
				}
			}
			if strings.Contains(string(c.Detail), "tg-bot") || !strings.Contains(string(c.Detail), "kongkow secret set") {
				t.Errorf("detail %q", string(c.Detail))
			}
			_, text := runAll(t, append(args, "-o", "text")...)
			if strings.Contains(text, "All good") {
				t.Errorf("doctor says all good: %s", text)
			}
		})
	}
}

// With every secret tied to its host, the secrets check passes.
func TestDoctorSecretsCheckPassesWhenAllAreTied(t *testing.T) {
	freshCLI(t)
	if err := vault.Set("tg", "MADE-UP", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	env := runJSON(t, 0, "doctor", "--offline")
	b, _ := json.Marshal(env["data"])
	var r doctorReport
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range r.Checks {
		if c.Name == "secrets" {
			found = c.OK
		}
	}
	if !found {
		t.Fatalf("no passing secrets check: %s", b)
	}
}

// A dry run before the first real run is not refused for a secret the real
// run ties to its host, and writes nothing.
func TestDryRunBeforeTheUpgradeIsNotRefused(t *testing.T) {
	home := oldStore(t)
	before, err := os.ReadFile(filepath.Join(home, store.StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	code, text := runAll(t, "post", "publish", "hello", "--to", "tg", "--dry-run", "-o", "text")
	if code == out.ExitPolicy || strings.Contains(text, "SECRET_NOT_FOR_HOST") {
		t.Fatalf("exit %d: %s", code, text)
	}
	if !strings.Contains(text, "first run without --dry-run ties 2 secrets") {
		t.Errorf("the dry run does not say what the upgrade does: %s", text)
	}
	after, _ := os.ReadFile(filepath.Join(home, store.StoreFile))
	if string(after) != string(before) {
		t.Fatal("a dry run changed the store")
	}
}

// When the upgrade cannot write its copy of the store, the error says
// which file it could not write and what the person does about it, and
// the store is left as it was.
func TestUpgradeSaysWhatToDoWhenTheCopyCannotBeWritten(t *testing.T) {
	for _, c := range []struct {
		name  string
		block func(t *testing.T, home string)
	}{
		{"a folder under the copy's name", func(t *testing.T, home string) {
			dir := filepath.Join(home, "store-before-v0.3.0.db.new")
			if err := os.MkdirAll(filepath.Join(dir, "x"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"a folder kongkow may not write in", func(t *testing.T, home string) {
			if runtime.GOOS == "windows" {
				// Chmod sets only the read-only mark, which Windows does
				// not apply to a folder; only its ACL could refuse a write
				t.Skip("no folder mode refuses a write on Windows")
			}
			if err := os.Chmod(home, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(home, 0o700) })
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := oldStore(t)
			before, err := os.ReadFile(filepath.Join(home, store.StoreFile))
			if err != nil {
				t.Fatal(err)
			}
			c.block(t, home)
			env := runJSON(t, out.ExitError, "secret", "list")
			e, _ := env["error"].(map[string]any)
			msg, _ := e["message"].(string)
			hint, _ := e["hint"].(string)
			if e["code"] != "WRITE_FAILED" || !strings.Contains(msg, "store-before-v0.3.0.db") || !strings.Contains(msg, "changed nothing") {
				t.Errorf("error %v", e)
			}
			// the hint shows the folder as it shows any path: on Windows
			// quoted, with each backslash escaped
			for _, want := range []string{"free disk space", out.Show(home)} {
				if !strings.Contains(hint, want) {
					t.Errorf("no %q in the hint %q", want, hint)
				}
			}
			if after, _ := os.ReadFile(filepath.Join(home, store.StoreFile)); string(after) != string(before) {
				t.Fatal("the store changed")
			}
		})
	}
}

// oldNamesStore is a fresh data folder holding a copy of the v0.2.0 store
// whose secret names break the name rule. Its destinations "news", "sp" and
// "dot" use secrets the upgrade ties to no host, so a command refuses them
// before any network call; "tg" uses a secret the upgrade ties to Telegram,
// so no test here sends to it.
func oldNamesStore(t *testing.T) string {
	t.Helper()
	home := oldStore(t)
	b, err := os.ReadFile(filepath.Join("..", "vault", "testdata", "v0-2-0-old-names", "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, store.StoreFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// fixedCommands are the commands kongkow's own text gives in the outputs
// that show an old name; none is built from a stored field.
var fixedCommands = map[string]bool{
	"kongkow secret set NAME --kind mastodon --target https://YOUR-INSTANCE": true,
	"kongkow secret set NAME --kind telegram":                                true,
	"kongkow secret set NAME":                                                true,
	"kongkow dest rm NAME":                                                   true,
	"--kind bluesky":                                                         true,
	"--kind mastodon --target https://INSTANCE":                              true,
	"kongkow secret list":                                                    true,
	"kongkow doctor":                                                         true,
}

// commandsIn are the spans between backticks in s: what a person or an
// agent copies.
func commandsIn(s string) []string {
	parts := strings.Split(s, "`")
	var cmds []string
	for i := 1; i < len(parts); i += 2 {
		cmds = append(cmds, parts[i])
	}
	return cmds
}

// A name written into a v0.2.0 store can hold a command between backticks.
// The refusal (text and JSON), the upgrade notice, secret list and doctor
// show that name escaped, so none of them gives a command built from it.
func TestAnOldNameIsNeverShownAsACommand(t *testing.T) {
	check := func(t *testing.T, what, text string) {
		t.Helper()
		// text output shows the long name cut, its start kept
		if !strings.Contains(text, "kongkow secret set mine") && !strings.Contains(text, "kongkow secre"+out.Marks("…")) {
			t.Errorf("%s does not name the secret: %q", what, text)
		}
		for _, c := range commandsIn(text) {
			if !fixedCommands[c] {
				t.Errorf("%s gives a command built from a stored name: %q in %q", what, c, text)
			}
		}
	}
	t.Run("upgrade notice", func(t *testing.T) {
		oldNamesStore(t)
		_, text := runAll(t, "secret", "list", "-o", "json")
		_, notice, found := strings.Cut(text, "Warning:")
		if !found {
			t.Fatalf("no upgrade notice: %s", text)
		}
		check(t, "the upgrade notice", notice)
	})
	t.Run("refusal text", func(t *testing.T) {
		oldNamesStore(t)
		code, text := runAll(t, "dest", "test", "news", "-o", "text")
		if code != out.ExitPolicy || !strings.Contains(text, "SECRET_NOT_FOR_HOST") {
			t.Fatalf("exit %d: %s", code, text)
		}
		_, refusal, _ := strings.Cut(text, "Stopped:")
		check(t, "the refusal", refusal)
	})
	t.Run("refusal JSON", func(t *testing.T) {
		oldNamesStore(t)
		runAll(t, "secret", "list")
		env := runJSON(t, out.ExitPolicy, "dest", "test", "news")
		e, _ := env["error"].(map[string]any)
		msg, _ := e["message"].(string)
		hint, _ := e["hint"].(string)
		check(t, "the refusal", msg+" "+hint)
	})
	t.Run("secret list", func(t *testing.T) {
		oldNamesStore(t)
		runAll(t, "secret", "list")
		_, text := runAll(t, "secret", "list", "-o", "text")
		check(t, "secret list", text)
	})
	t.Run("doctor", func(t *testing.T) {
		oldNamesStore(t)
		runAll(t, "secret", "list")
		_, text := runAll(t, "doctor", "--offline", "-o", "text")
		check(t, "doctor", text)
		env := runJSON(t, 0, "doctor", "--offline")
		b, _ := json.Marshal(env["data"])
		var r doctorReport
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		for _, c := range r.Checks {
			if c.Name == "secrets" {
				check(t, "doctor JSON", string(c.Detail))
			}
		}
	})
}

// A name stored by v0.2.0 that breaks the name rule keeps working where a
// person names an existing secret: it is set again under its own name (how
// a secret tied to no host is repaired), and --secret-ref takes it on
// dest add and dest edit. A name that is not in the vault must follow the
// rule.
func TestAnOldNameCanBeSetAgainAndReferenced(t *testing.T) {
	for _, name := range []string{"has space", "Masto.Token"} {
		t.Run(name, func(t *testing.T) {
			oldNamesStore(t)
			runJSON(t, 0, "secret", "set", name, "--kind", "mastodon", "--target", "https://new.example", "--value", "MADE-UP-NEW")
			list, err := vault.List()
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, s := range list {
				if s.Name == name {
					found = s.Kind == "mastodon" && s.Host == "new.example"
				}
			}
			if !found {
				t.Fatalf("%q was not set again: %+v", name, list)
			}
			runJSON(t, 0, "dest", "add", "again", "--kind", "mastodon", "--target", "https://new.example", "--secret-ref", "secret:"+name)
			runJSON(t, 0, "dest", "edit", "dot", "--target", "https://new.example", "--secret-ref", "secret:"+name)
		})
	}
	t.Run("a new name follows the rule", func(t *testing.T) {
		oldNamesStore(t)
		for _, args := range [][]string{
			{"secret", "set", "New.Name", "--kind", "telegram", "--value", "MADE-UP"},
			{"secret", "set", "new name", "--kind", "telegram", "--value", "MADE-UP"},
			{"dest", "add", "again", "--kind", "telegram", "--target", "1", "--secret-ref", "secret:New.Name"},
			{"dest", "edit", "sp", "--secret-ref", "secret:New.Name"},
		} {
			env := runJSON(t, out.ExitUsage, args...)
			e, _ := env["error"].(map[string]any)
			hint, _ := e["hint"].(string)
			if strings.Contains(hint, "New.Name") || strings.Contains(hint, "new name") {
				t.Errorf("%v: the hint holds the name: %q", args, hint)
			}
		}
	})
}
