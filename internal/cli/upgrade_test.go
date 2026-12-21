package cli

import (
	"encoding/json"
	"errors"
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

// v3Store is a fresh data folder holding a copy of the store made by the
// commands of kongkow v0.3.0 (internal/vault/testdata/v0-3-0-store).
func v3Store(t *testing.T) string {
	t.Helper()
	home := oldStore(t)
	b, err := os.ReadFile(filepath.Join("..", "vault", "testdata", "v0-3-0-store", "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, store.StoreFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONGKOW_VAULT_PASS", "made-up v0.3.0 fixture passphrase")
	vault.TakeUnlockEnv()
	return home
}

// doctor names every credential that is tied to no host, says how to add
// it again, and does not call kongkow ready while one is there.
func TestDoctorNamesCredentialsTiedToNoHost(t *testing.T) {
	for _, c := range []struct {
		args []string
		exit int
	}{
		{[]string{"doctor", "--offline"}, 0},
		// the scheduled item's channel uses a credential tied to no host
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
				if r.Checks[i].Name == "credentials" {
					c = &r.Checks[i]
				}
			}
			if c == nil || c.OK {
				t.Fatalf("no failing credentials check: %+v", r.Checks)
			}
			for _, name := range []string{"masto", "planted", "wrongkind"} {
				if !strings.Contains(string(c.Detail), name) {
					t.Errorf("the check does not name %s: %q", name, string(c.Detail))
				}
			}
			if strings.Contains(string(c.Detail), "tg-bot") || !strings.Contains(string(c.Detail), "kongkow credential token edit") {
				t.Errorf("detail %q", string(c.Detail))
			}
			_, text := runAll(t, append(args, "-o", "text")...)
			if strings.Contains(text, "All good") {
				t.Errorf("doctor says all good: %s", text)
			}
		})
	}
}

// With every credential tied to its host, the credentials check passes.
func TestDoctorCredentialsCheckPassesWhenAllAreTied(t *testing.T) {
	freshCLI(t)
	if err := vault.Set("tg", "MADE-UP", vault.Token, "", "telegram", "api.telegram.org"); err != nil {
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
		if c.Name == "credentials" {
			found = c.OK
		}
	}
	if !found {
		t.Fatalf("no passing credentials check: %s", b)
	}
}

// A dry run on a store of an older kongkow changes nothing: it stops with
// MIGRATION_PENDING, says what the first real run moves, and exits 8.
func TestADryRunBeforeTheMoveChangesNothing(t *testing.T) {
	for name, open := range map[string]func(*testing.T) string{"v0.2.0": oldStore, "v0.3.0": v3Store} {
		t.Run(name, func(t *testing.T) {
			home := open(t)
			before, err := os.ReadFile(filepath.Join(home, store.StoreFile))
			if err != nil {
				t.Fatal(err)
			}
			env := runJSON(t, out.ExitConflict, "post", "publish", "hello", "--to", "tg", "--dry-run")
			e, _ := env["error"].(map[string]any)
			if e["code"] != "MIGRATION_PENDING" || !strings.Contains(e["message"].(string), "channels") {
				t.Fatalf("error %v", e)
			}
			after, _ := os.ReadFile(filepath.Join(home, store.StoreFile))
			if string(after) != string(before) {
				t.Fatal("a dry run changed the store")
			}
		})
	}
}

// What a person sees on the first command after the update to v0.4.0: the
// notice of the move, then the store in the new words.
// The data folder's path has a space and a letter outside ASCII, so a path
// that the notice quoted would be cut; the kept store is named whole.
func TestTheFirstCommandAfterTheUpdate(t *testing.T) {
	home := filepath.Join(t.TempDir(), "my kongkow data é", "a folder deep enough to be cut")
	if err := os.MkdirAll(filepath.Dir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if err := os.Rename(v3Store(t), home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONGKOW_HOME", home)
	code, text := runAll(t, "channel", "telegram", "list", "-o", "text")
	if code != 0 || !strings.Contains(text, "Warning: kongkow moved this store to v0.4.0: 6 channels, 4 credentials, 2 groups and 6 scheduled items") ||
		!strings.Contains(text, " backup-before-v0-4-0/store.db ") || !strings.Contains(text, "tg  telegram  -1001") {
		t.Fatalf("exit %d: %s", code, text)
	}
	// the notice sends the person to config show for the data folder
	if _, text := runAll(t, "config", "show", "-o", "text"); !strings.Contains(strings.ReplaceAll(text, "\n  | ", ""), strings.Trim(out.Show(home), `"`)) {
		t.Fatalf("config show does not name the data folder whole: %s", text)
	}
	env := runJSON(t, 0, "post", "show", "hello")
	got, _ := json.Marshal(env["data"])
	if !strings.Contains(string(got), `"groups":["news"]`) || !strings.Contains(string(got), `"scheduled":["job_`) {
		t.Fatalf("post show: %s", got)
	}
	env = runJSON(t, 0, "credential", "password", "show", "bsky-pass")
	if got, _ := json.Marshal(env["data"]); !strings.Contains(string(got), `"user":"me.bsky.social"`) || !strings.Contains(string(got), `"used_by":["bsky"]`) {
		t.Fatalf("credential show: %s", got)
	}
	if _, err := os.Stat(filepath.Join(home, "backup-before-v0-4-0", "store.db")); err != nil {
		t.Fatal(err)
	}
	// the protected channel stays protected
	run(t, out.ExitPolicy, "post", "publish", "alone", "--to", "safe")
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
			env := runJSON(t, out.ExitError, "credential", "list")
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

// The move to v0.4.0 that cannot make its backup folder says what to do,
// and leaves the store as it was.
func TestTheMoveSaysWhatToDoWhenTheBackupCannotBeWritten(t *testing.T) {
	home := v3Store(t)
	before, err := os.ReadFile(filepath.Join(home, store.StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "backup-before-v0-4-0"), []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := runJSON(t, out.ExitError, "credential", "list")
	e, _ := env["error"].(map[string]any)
	if e["code"] != "WRITE_FAILED" || !strings.Contains(e["message"].(string), "move the store") || !strings.Contains(e["message"].(string), "changed nothing") {
		t.Errorf("error %v", e)
	}
	if after, _ := os.ReadFile(filepath.Join(home, store.StoreFile)); string(after) != string(before) {
		t.Fatal("the store changed")
	}
}

// oldNamesStore is a fresh data folder holding a copy of the v0.2.0 store
// whose secret names break the name rule. Its channels "news", "sp" and
// "dot" use credentials the upgrade ties to no host, so a command refuses
// them before any network call; "tg" uses one the upgrade ties to
// Telegram, so no test here sends to it.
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
	"kongkow credential token edit NAME --provider telegram":                               true,
	"kongkow credential token edit NAME --provider mastodon --server https://INSTANCE":     true,
	"kongkow credential password edit NAME --user HANDLE":                                  true,
	"kongkow credential token edit NAME":                                                   true,
	"kongkow credential token add NAME --provider mastodon --server https://YOUR-INSTANCE": true,
	"kongkow channel mastodon remove NAME":                                                 true,
	"--provider mastodon --server https://INSTANCE":                                        true,
	"kongkow credential list":                                                              true,
	"kongkow doctor":                                                                       true,
	"kongkow config show":                                                                  true,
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
// The refusal (text and JSON), the upgrade notice, credential list and doctor
// show that name escaped, so none of them gives a command built from it.
func TestAnOldNameIsNeverShownAsACommand(t *testing.T) {
	check := func(t *testing.T, what, text string) {
		t.Helper()
		// text output shows the long name cut, its start kept
		if !strings.Contains(text, "kongkow secret set mine") && !strings.Contains(text, "kongkow secre"+out.Marks("…")) {
			t.Errorf("%s does not name the credential: %q", what, text)
		}
		for _, c := range commandsIn(text) {
			if !fixedCommands[c] {
				t.Errorf("%s gives a command built from a stored name: %q in %q", what, c, text)
			}
		}
	}
	t.Run("upgrade notice", func(t *testing.T) {
		oldNamesStore(t)
		_, text := runAll(t, "credential", "list", "-o", "json")
		_, notice, found := strings.Cut(text, "Warning:")
		if !found {
			t.Fatalf("no upgrade notice: %s", text)
		}
		check(t, "the upgrade notice", notice)
	})
	t.Run("refusal text", func(t *testing.T) {
		oldNamesStore(t)
		code, text := runAll(t, "channel", "mastodon", "test", "news", "-o", "text")
		if code != out.ExitPolicy || !strings.Contains(text, "CREDENTIAL_NOT_FOR_HOST") {
			t.Fatalf("exit %d: %s", code, text)
		}
		_, refusal, _ := strings.Cut(text, "Stopped:")
		check(t, "the refusal", refusal)
	})
	t.Run("refusal JSON", func(t *testing.T) {
		oldNamesStore(t)
		runAll(t, "credential", "list")
		env := runJSON(t, out.ExitPolicy, "channel", "mastodon", "test", "news")
		e, _ := env["error"].(map[string]any)
		msg, _ := e["message"].(string)
		hint, _ := e["hint"].(string)
		check(t, "the refusal", msg+" "+hint)
	})
	t.Run("credential list", func(t *testing.T) {
		oldNamesStore(t)
		runAll(t, "credential", "list")
		_, text := runAll(t, "credential", "list", "-o", "text")
		check(t, "credential list", text)
	})
	t.Run("doctor", func(t *testing.T) {
		oldNamesStore(t)
		runAll(t, "credential", "list")
		_, text := runAll(t, "doctor", "--offline", "-o", "text")
		check(t, "doctor", text)
		env := runJSON(t, 0, "doctor", "--offline")
		b, _ := json.Marshal(env["data"])
		var r doctorReport
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		for _, c := range r.Checks {
			if c.Name == "credentials" {
				check(t, "doctor JSON", string(c.Detail))
			}
		}
	})
}

// A name stored by v0.2.0 that breaks the name rule keeps working where a
// person names an existing credential: it is added again under its own name
// with edit (how a credential tied to no host is repaired), and --credential
// takes it on channel add and edit. A name that is not in the vault must
// follow the rule.
func TestAnOldNameCanBeAddedAgainAndReferenced(t *testing.T) {
	for _, name := range []string{"has space", "Masto.Token"} {
		t.Run(name, func(t *testing.T) {
			oldNamesStore(t)
			old := readValue
			readValue = func() (string, error) { return "MADE-UP-NEW", nil }
			t.Cleanup(func() { readValue = old })
			runJSON(t, 0, "credential", "token", "edit", name, "--provider", "mastodon", "--server", "https://new.example")
			list, err := vault.List()
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, s := range list {
				if s.Name == name {
					found = s.Provider == "mastodon" && s.Host == "new.example"
				}
			}
			if !found {
				t.Fatalf("%q was not added again: %+v", name, list)
			}
			runJSON(t, 0, "channel", "mastodon", "add", "again", "--server", "https://new.example", "--credential", name)
			runJSON(t, 0, "channel", "mastodon", "edit", "dot", "--server", "https://new.example", "--credential", name, "--yes")
		})
	}
	t.Run("a new name follows the rule", func(t *testing.T) {
		oldNamesStore(t)
		old := readValue
		readValue = func() (string, error) { return "MADE-UP", nil }
		t.Cleanup(func() { readValue = old })
		for _, args := range [][]string{
			{"credential", "token", "add", "New.Name", "--provider", "telegram"},
			{"credential", "token", "add", "new name", "--provider", "telegram"},
			{"channel", "telegram", "add", "again", "--chat", "1", "--credential", "New.Name"},
			{"channel", "mastodon", "edit", "sp", "--credential", "New.Name", "--yes"},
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

// The refusal of a credential tied to no host names a command that works:
// run as the hint gives it, with its placeholders filled, it exits 0, and
// the channel's credential then passes. A token named by a Bluesky channel
// cannot become a password, so that hint adds one.
func TestTheHintForACredentialOfNoHostWorks(t *testing.T) {
	for _, c := range []struct {
		name, cred, provider, host, fixed string
	}{
		{"telegram token", "mixed", "telegram", "api.telegram.org", "mixed"},
		{"mastodon token", "masto", "mastodon", "mastodon.example", "masto"},
		{"bluesky password", "bsky-main", "bluesky", "bsky.social", "bsky-main"},
		{"bluesky channel, token", "mixed", "bluesky", "bsky.social", "new-pass"},
	} {
		t.Run(c.name, func(t *testing.T) {
			oldStore(t)
			err := vault.CheckFor("credential:"+c.cred, c.provider, c.host)
			var e *out.Error
			if !errors.As(err, &e) || e.Code != "CREDENTIAL_NOT_FOR_HOST" {
				t.Fatalf("want CREDENTIAL_NOT_FOR_HOST, got %v", err)
			}
			cmds := commandsIn(e.Hint)
			if len(cmds) == 0 || !strings.Contains(e.Hint, "asks for") {
				t.Fatalf("the hint names no command, or not that it asks for the value: %q", e.Hint)
			}
			line := strings.NewReplacer("NAME", c.fixed, "HANDLE", "me.bsky.social", "https://INSTANCE", "https://mastodon.example").Replace(cmds[0])
			old := readValue
			readValue = func() (string, error) { return "MADE-UP-VALUE", nil }
			defer func() { readValue = old }()
			run(t, 0, strings.Fields(strings.TrimPrefix(line, "kongkow "))...)
			if err := vault.CheckFor("credential:"+c.fixed, c.provider, c.host); err != nil {
				t.Fatalf("after %s: %v", line, err)
			}
		})
	}
}
