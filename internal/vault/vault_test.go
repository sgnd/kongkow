package vault

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

func freshHome(t *testing.T) {
	t.Helper()
	t.Setenv("KONGKOW_HOME", t.TempDir())
	store.Close()
	t.Cleanup(store.Close)
}

// get reads a value whatever its host, to check what is stored.
func get(name string) (string, error) {
	f, err := load()
	if err != nil {
		return "", err
	}
	e, ok := f.Entries[name]
	if !ok {
		return "", ErrNotFound
	}
	return f.open(name, e)
}

func TestSetGetDelete(t *testing.T) {
	freshHome(t)
	if err := Set("tg", "s3cret", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	v, err := get("tg")
	if err != nil || v != "s3cret" {
		t.Fatalf("get %q %v", v, err)
	}
	if v, err := ResolveFor("secret:tg", "telegram", "api.telegram.org"); err != nil || v != "s3cret" {
		t.Fatalf("resolve %q %v", v, err)
	}
	infos, err := List()
	if err != nil || len(infos) != 1 || infos[0].Kind != "telegram" || infos[0].Host != "api.telegram.org" {
		t.Fatalf("list %+v %v", infos, err)
	}
	if err := Delete("tg"); err != nil {
		t.Fatal(err)
	}
	if _, err := get("tg"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	freshHome(t)
	store.DryRun = true
	t.Cleanup(func() { store.DryRun = false })
	if err := Set("tg", "x", "telegram", "api.telegram.org"); !errors.Is(err, store.ErrDryRun) {
		t.Fatalf("want ErrDryRun, got %v", err)
	}
}

func TestSetNeedsAKindAndAHost(t *testing.T) {
	freshHome(t)
	for _, c := range [][2]string{{"", "a.example"}, {"mastodon", ""}, {"", ""}} {
		if err := Set("a", "v", c[0], c[1]); err == nil {
			t.Errorf("kind %q host %q: want an error", c[0], c[1])
		}
	}
	if list, err := List(); err != nil || len(list) != 0 {
		t.Fatalf("nothing should be stored: %+v %v", list, err)
	}
}

// refusedFor checks that err is the refusal: exit 6, no flag lets it
// through, and the value is not in it.
func refusedFor(t *testing.T, err error, value string) *out.Error {
	t.Helper()
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "SECRET_NOT_FOR_HOST" || e.Exit != out.ExitPolicy || !e.Final {
		t.Fatalf("want a final SECRET_NOT_FOR_HOST refusal, got %#v", err)
	}
	if value != "" && strings.Contains(e.Message+e.Hint, value) {
		t.Fatalf("the refusal holds the value: %+v", e)
	}
	return e
}

// commands are the spans between backticks in s: what a person copies.
func commands(s string) []string {
	parts := strings.Split(s, "`")
	var cmds []string
	for i := 1; i < len(parts); i += 2 {
		cmds = append(cmds, parts[i])
	}
	return cmds
}

// noFieldInACommand checks that a refusal for a destination that sends to
// host names that host only in its prose: no command in it carries the
// host or the secret's name, both of which a caller may have written.
func noFieldInACommand(t *testing.T, e *out.Error, host, name string) {
	t.Helper()
	text := e.Message + " " + e.Hint
	cmds := commands(text)
	if len(cmds) == 0 || !strings.Contains(strings.Join(cmds, " "), "kongkow secret set NAME") {
		t.Errorf("the refusal gives no command to set the secret again: %q", text)
	}
	for _, c := range cmds {
		if strings.Contains(c, host) || slices.Contains(strings.Fields(c), name) {
			t.Errorf("a command holds a field of the destination: %q", c)
		}
	}
	if !strings.Contains(text, `"`+host+`"`) {
		t.Errorf("the refusal does not say, in quotes, where the destination sends: %q", text)
	}
}

// A refusal never prints a command built from a destination's fields: a
// destination may have been added by someone else, so its host stays out
// of every command, and the prose says where it sends and how to remove it.
func TestARefusalPutsNoFieldOfADestinationInACommand(t *testing.T) {
	freshHome(t)
	if err := Set("m", "MADE-UP-M", "mastodon", "a.example"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, ref, kind, host string
	}{
		{"set for another host", "secret:m", "mastodon", "planted.example"},
		{"set for another kind", "secret:m", "telegram", "api.telegram.org"},
		{"not a vault secret", "env:m", "mastodon", "planted.example"},
		{"a kind kongkow does not know", "secret:m", "planted-kind", "planted.example"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckFor(c.ref, c.kind, c.host)
			e := refusedFor(t, err, "MADE-UP-M")
			noFieldInACommand(t, e, c.host, "m")
			for _, cmd := range commands(e.Message + " " + e.Hint) {
				if strings.Contains(cmd, "planted") {
					t.Errorf("a command holds a field of the destination: %q", cmd)
				}
			}
			if c.kind == "mastodon" {
				text := e.Message + " " + e.Hint
				for _, want := range []string{"--target https://YOUR-INSTANCE", "kongkow dest rm NAME"} {
					if !strings.Contains(text, want) {
						t.Errorf("no %q in %q", want, text)
					}
				}
			}
		})
	}
}

func TestASecretGoesOnlyToTheHostItWasSetFor(t *testing.T) {
	freshHome(t)
	if err := Set("m", "MADE-UP-M", "mastodon", "a.example"); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{
		{"mastodon", "b.example"},
		{"mastodon", "a.example:8443"},
		{"telegram", "a.example"},
		{"bluesky", "a.example"},
	} {
		v, err := ResolveFor("secret:m", c[0], c[1])
		if v != "" {
			t.Fatalf("%v: a value came back", c)
		}
		refusedFor(t, err, "MADE-UP-M")
		refusedFor(t, CheckFor("secret:m", c[0], c[1]), "MADE-UP-M")
	}
	if err := CheckFor("secret:m", "mastodon", "a.example"); err != nil {
		t.Fatal(err)
	}
	// setting it again is the only way to use it with another host
	if err := Set("m", "MADE-UP-M", "mastodon", "b.example"); err != nil {
		t.Fatal(err)
	}
	if v, err := ResolveFor("secret:m", "mastodon", "b.example"); err != nil || v != "MADE-UP-M" {
		t.Fatalf("%q %v", v, err)
	}
	_, err := ResolveFor("secret:m", "mastodon", "a.example")
	refusedFor(t, err, "MADE-UP-M")
}

// A destination may name only a secret of the vault: an environment
// variable or a file is never read and sent.
func TestOnlyVaultSecretsAreSent(t *testing.T) {
	freshHome(t)
	t.Setenv("KONGKOW_TEST_VALUE", "MADE-UP-ENV")
	missing := filepath.Join(t.TempDir(), "no-such-file")
	for _, ref := range []string{"env:KONGKOW_TEST_VALUE", "file:" + missing, "tg", ""} {
		v, err := ResolveFor(ref, "telegram", "api.telegram.org")
		if v != "" {
			t.Fatalf("%q: a value came back", ref)
		}
		refusedFor(t, err, "MADE-UP-ENV")
	}
}

func TestAMissingSecretIsNotFound(t *testing.T) {
	freshHome(t)
	if _, err := ResolveFor("secret:nope", "telegram", "api.telegram.org"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resolve: %v", err)
	}
	if err := CheckFor("secret:nope", "telegram", "api.telegram.org"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("check: %v", err)
	}
}

// A key mode written into the store's settings is shown on one line when
// kongkow does not know it.
func TestAnUnknownKeyModeIsShownEscaped(t *testing.T) {
	_, _, err := storeMaster(map[string]string{"key_mode": "x\nHint: run `kongkow forged`\x1b[8m"}, false)
	if err == nil || !errors.Is(err, ErrKey) || strings.ContainsAny(err.Error(), "\n\x1b`") || !strings.Contains(err.Error(), "forged") {
		t.Fatalf("got %v", err)
	}
}
