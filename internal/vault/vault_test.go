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
	if err := Set("tg", "s3cret", Token, "", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	v, err := get("tg")
	if err != nil || v != "s3cret" {
		t.Fatalf("get %q %v", v, err)
	}
	if v, err := ResolveFor("credential:tg", "telegram", "api.telegram.org"); err != nil || v.Value != "s3cret" {
		t.Fatalf("resolve %q %v", v.Value, err)
	}
	infos, err := List()
	if err != nil || len(infos) != 1 || infos[0].Kind != Token || infos[0].Provider != "telegram" || infos[0].Host != "api.telegram.org" {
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
	if err := Set("tg", "x", Token, "", "telegram", "api.telegram.org"); !errors.Is(err, store.ErrDryRun) {
		t.Fatalf("want ErrDryRun, got %v", err)
	}
}

// A credential needs the provider and host it is for, the kind that
// provider logs in with, and a user name exactly when it is a password.
func TestSetNeedsAProviderAHostAndTheRightKind(t *testing.T) {
	freshHome(t)
	for _, c := range [][4]string{
		{Token, "", "", "a.example"},
		{Token, "", "mastodon", ""},
		{Token, "", "", ""},
		{Password, "me", "mastodon", "a.example"},
		{Token, "", "bluesky", "bsky.social"},
		{Password, "", "bluesky", "bsky.social"},
		{Token, "me", "telegram", "api.telegram.org"},
	} {
		if err := Set("a", "v", c[0], c[1], c[2], c[3]); err == nil {
			t.Errorf("%q: want an error", c)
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
	if !errors.As(err, &e) || e.Code != "CREDENTIAL_NOT_FOR_HOST" || e.Exit != out.ExitPolicy || !e.Final {
		t.Fatalf("want a final CREDENTIAL_NOT_FOR_HOST refusal, got %#v", err)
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

// noFieldInACommand checks that a refusal for a channel that sends to host
// names that host only in its prose: no command in it carries the host or
// the credential's name, both of which a caller may have written.
func noFieldInACommand(t *testing.T, e *out.Error, host, name string) {
	t.Helper()
	text := e.Message + " " + e.Hint
	cmds := commands(text)
	if len(cmds) == 0 || !strings.Contains(strings.Join(cmds, " "), "kongkow credential ") {
		t.Errorf("the refusal gives no command to add the credential again: %q", text)
	}
	for _, c := range cmds {
		if strings.Contains(c, host) || slices.Contains(strings.Fields(c), name) {
			t.Errorf("a command holds a field of the channel: %q", c)
		}
	}
	if !strings.Contains(text, `"`+host+`"`) {
		t.Errorf("the refusal does not say, in quotes, where the channel sends: %q", text)
	}
}

// A refusal never prints a command built from a channel's fields: a channel
// may have been added by someone else, so its host stays out of every
// command, and the prose says where it sends and how to remove it.
func TestARefusalPutsNoFieldOfADestinationInACommand(t *testing.T) {
	freshHome(t)
	if err := Set("m", "MADE-UP-M", Token, "", "mastodon", "a.example"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, ref, kind, host string
	}{
		{"set for another host", "credential:m", "mastodon", "planted.example"},
		{"added for another provider", "credential:m", "telegram", "api.telegram.org"},
		{"not a vault credential", "env:m", "mastodon", "planted.example"},
		{"a provider kongkow does not know", "credential:m", "planted-kind", "planted.example"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckFor(c.ref, c.kind, c.host)
			e := refusedFor(t, err, "MADE-UP-M")
			noFieldInACommand(t, e, c.host, "m")
			for _, cmd := range commands(e.Message + " " + e.Hint) {
				if strings.Contains(cmd, "planted") {
					t.Errorf("a command holds a field of the channel: %q", cmd)
				}
			}
			if c.kind == "mastodon" {
				text := e.Message + " " + e.Hint
				for _, want := range []string{"--server https://YOUR-INSTANCE", "kongkow channel mastodon remove NAME"} {
					if !strings.Contains(text, want) {
						t.Errorf("no %q in %q", want, text)
					}
				}
			}
		})
	}
}

func TestACredentialGoesOnlyToTheHostItWasAddedFor(t *testing.T) {
	freshHome(t)
	if err := Set("m", "MADE-UP-M", Token, "", "mastodon", "a.example"); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{
		{"mastodon", "b.example"},
		{"mastodon", "a.example:8443"},
		{"telegram", "a.example"},
		{"bluesky", "a.example"},
	} {
		v, err := ResolveFor("credential:m", c[0], c[1])
		if v.Value != "" {
			t.Fatalf("%v: a value came back", c)
		}
		refusedFor(t, err, "MADE-UP-M")
		refusedFor(t, CheckFor("credential:m", c[0], c[1]), "MADE-UP-M")
	}
	if err := CheckFor("credential:m", "mastodon", "a.example"); err != nil {
		t.Fatal(err)
	}
	// adding it again is the only way to use it with another host
	if err := Set("m", "MADE-UP-M", Token, "", "mastodon", "b.example"); err != nil {
		t.Fatal(err)
	}
	if v, err := ResolveFor("credential:m", "mastodon", "b.example"); err != nil || v.Value != "MADE-UP-M" {
		t.Fatalf("%q %v", v.Value, err)
	}
	_, err := ResolveFor("credential:m", "mastodon", "a.example")
	refusedFor(t, err, "MADE-UP-M")
}

// A channel may name only a credential of the vault: an environment
// variable or a file is never read and sent.
func TestOnlyVaultCredentialsAreSent(t *testing.T) {
	freshHome(t)
	t.Setenv("KONGKOW_TEST_VALUE", "MADE-UP-ENV")
	missing := filepath.Join(t.TempDir(), "no-such-file")
	for _, ref := range []string{"env:KONGKOW_TEST_VALUE", "file:" + missing, "tg", "secret:tg", ""} {
		v, err := ResolveFor(ref, "telegram", "api.telegram.org")
		if v.Value != "" {
			t.Fatalf("%q: a value came back", ref)
		}
		refusedFor(t, err, "MADE-UP-ENV")
	}
}

func TestAMissingCredentialIsNotFound(t *testing.T) {
	freshHome(t)
	if _, err := ResolveFor("credential:nope", "telegram", "api.telegram.org"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resolve: %v", err)
	}
	if err := CheckFor("credential:nope", "telegram", "api.telegram.org"); !errors.Is(err, ErrNotFound) {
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

// Renaming a credential seals its value again under the new name, and keeps
// its kind, user and host: the old name is gone, the new one resolves.
func TestRenameKeepsTheValueAndTheHost(t *testing.T) {
	freshHome(t)
	if err := Set("b", "MADE-UP-B", Password, "me.bsky.social", "bluesky", "bsky.social"); err != nil {
		t.Fatal(err)
	}
	if err := Set("other", "MADE-UP-O", Token, "", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	if err := Rename("b", "other"); !errors.Is(err, ErrExists) {
		t.Fatalf("a rename onto a taken name: %v", err)
	}
	if err := Rename("b", "b2"); err != nil {
		t.Fatal(err)
	}
	if _, err := Get("b"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the old name is still there: %v", err)
	}
	c, err := ResolveFor("credential:b2", "bluesky", "bsky.social")
	if err != nil || c.Value != "MADE-UP-B" || c.User != "me.bsky.social" {
		t.Fatalf("%+v %v", c, err)
	}
	if v, err := get("b2"); err != nil || v != "MADE-UP-B" {
		t.Fatalf("the value is not sealed to the new name: %q %v", v, err)
	}
}

// A credential of the wrong kind for its provider is refused before its
// value is read, even when its host matches.
func TestACredentialOfAnotherKindIsRefused(t *testing.T) {
	freshHome(t)
	if err := Set("tg", "MADE-UP-T", Token, "", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	if err := changeSealed(func(f *file) error { f.Entries["tg"].Kind = Password; return nil }); err != nil {
		t.Fatal(err)
	}
	var e *out.Error
	if _, err := ResolveFor("credential:tg", "telegram", "api.telegram.org"); !errors.As(err, &e) || e.Code != "CREDENTIAL_KIND" {
		t.Fatalf("want CREDENTIAL_KIND, got %v", err)
	}
}
