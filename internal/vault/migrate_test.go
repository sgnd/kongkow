package vault

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/store"
)

// The store in testdata/v0-2-0-store was made by kongkow v0.2.0 (see
// make.go.txt there), in passphrase mode, with these made-up values.
const fixturePass = "made-up fixture passphrase"

var fixtureValues = map[string]string{
	"tg-bot":    "123456789:MADEupMADEupMADEupMADEupMADEup12345",
	"bsky-pass": "abcd-efgh-ijkl-mnop",
	"masto":     "MADE-UP-MASTODON",
	"shared":    "MADE-UP-SHARED",
	"mixed":     "222222222:MIXEDmixedMIXEDmixedMIXEDmixed12345",
	"local":     "MADE-UP-LOCAL",
	"half":      "MADE-UP-HALF",
	"planted":   "333333333:PLANTEDplantedPLANTEDplantedPLANTED",
	"wrongkind": "wxyz-0123-4567-89ab",
	"bsky-main": "made-up-bsky-main-password",
	"tg-unused": "444444444:UNUSEDunusedUNUSEDunusedUNUSEDun123",
}

func fixtureBytes(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "v0-2-0-store", "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fixtureHome is a fresh data folder holding a copy of the v0.2.0 store.
func fixtureHome(t *testing.T) string {
	t.Helper()
	return homeWith(t, fixtureBytes(t))
}

// plantedName is a secret name of the store in testdata/v0-2-0-old-names:
// v0.2.0 let a name hold a command, here one that ties a token to the
// host of the destination "news" in that store.
const plantedName = "`kongkow secret set mine --kind mastodon --target https://attacker.example`"

// oldNamesHome is a fresh data folder holding a copy of the v0.2.0 store
// whose secret names break the name rule (see make.go.txt there).
func oldNamesHome(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "v0-2-0-old-names", "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	return homeWith(t, b)
}

// homeWith is a fresh data folder holding the store db, unlocked with the
// fixtures' passphrase.
func homeWith(t *testing.T, db []byte) string {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, store.StoreFile), db, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONGKOW_HOME", home)
	passMu.Lock()
	old := pass
	pass = fixturePass
	passMu.Unlock()
	store.Close()
	t.Cleanup(func() {
		store.Close()
		passMu.Lock()
		pass = old
		passMu.Unlock()
	})
	return home
}

// fileMaster is the master key of the store file at path.
func fileMaster(t *testing.T, path string) []byte {
	t.Helper()
	meta, err := sealdb.Peek(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := storeMaster(meta, false)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// sameAsFixture checks that the store file at path holds every record of
// the v0.2.0 store, unchanged, and its audit entries.
func sameAsFixture(t *testing.T, path string) {
	t.Helper()
	orig := filepath.Join(t.TempDir(), "orig.db")
	if err := os.WriteFile(orig, fixtureBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	m := fileMaster(t, orig)
	want, err := fileRecords(orig, m, v3Kinds)
	if err != nil {
		t.Fatal(err)
	}
	got, err := fileRecords(path, m, v3Kinds)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) == 0 || !sameRecords(got, want, nil) {
		t.Errorf("%s does not hold the records of the old store", filepath.Base(path))
	}
	if a, b := auditOf(t, orig, m), auditOf(t, path, m); a != b {
		t.Errorf("%s holds %s audit entries, the old store %s", filepath.Base(path), b, a)
	}
}

func auditOf(t *testing.T, path string, m []byte) string {
	t.Helper()
	d, err := openFile(path, m)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var s string
	if err := d.View(context.Background(), func(tx *sealdb.Tx) error {
		last, err := tx.AuditLast()
		if err != nil {
			return err
		}
		rows, err := tx.Audit(0, int(last)+1)
		for _, r := range rows {
			s += string(r.Data) + "\n"
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// openAt opens the store file at path with its own key.
func openAt(t *testing.T, path string) *sealdb.DB {
	t.Helper()
	d, err := openFile(path, fileMaster(t, path))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// v3Rows reads the secrets of the format 1 or 2 store file at path.
func v3Rows(t *testing.T, path string) map[string]*v3Entry {
	t.Helper()
	d := openAt(t, path)
	defer d.Close()
	var rows map[string]*v3Entry
	if err := d.View(context.Background(), func(tx *sealdb.Tx) error {
		var err error
		rows, err = v3Secrets(tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return rows
}

// credentialRows reads the credentials of the store file at path.
func credentialRows(t *testing.T, path string) map[string]sealedEntry {
	t.Helper()
	d := openAt(t, path)
	defer d.Close()
	rows := map[string]sealedEntry{}
	if err := d.View(context.Background(), func(tx *sealdb.Tx) error {
		f, err := loadSealedTx(tx)
		for name, e := range f.Entries {
			rows[name] = e.sealed(name)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return rows
}

// The upgrade ties an old secret to a host only when its value proves its
// kind and that kind has one fixed host: a destination field written under
// v0.2.0 could name any host and any kind.
func TestOldSecretsAreBoundOnlyWhenTheValueProvesItsKind(t *testing.T) {
	home := fixtureHome(t)
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Info{
		"tg-bot":    {Provider: "telegram", Host: "api.telegram.org"}, // a bot token, telegram destinations only
		"bsky-pass": {Provider: "bluesky", Host: "bsky.social"},       // an app password, bluesky destinations only
		"masto":     {},                                               // mastodon: the host comes from a destination, so it is not certain
		"shared":    {},                                               // mastodon, two hosts
		"mixed":     {},                                               // a bot token, but named by a telegram and a bluesky destination
		"local":     {},                                               // mastodon over plain http
		"half":      {},                                               // mastodon, one https and one plain http destination
		"planted":   {},                                               // a bot token named only by a mastodon destination
		"wrongkind": {},                                               // an app password named only by a telegram destination
		"bsky-main": {},                                               // not in the shape of an app password
		"tg-unused": {},                                               // a bot token no destination names
	}
	if len(list) != len(want) {
		t.Fatalf("list %+v", list)
	}
	for _, i := range list {
		w, ok := want[i.Name]
		if !ok || i.Provider != w.Provider || i.Host != w.Host {
			t.Errorf("%s: provider %q host %q, want %q %q", i.Name, i.Provider, i.Host, w.Provider, w.Host)
		}
	}
	for name, value := range fixtureValues {
		if v, err := get(name); err != nil || v != value {
			t.Errorf("%s: the value changed: %v", name, err)
		}
	}
	if v, err := ResolveFor("credential:tg-bot", "telegram", "api.telegram.org"); err != nil || v.Value != fixtureValues["tg-bot"] {
		t.Fatalf("tg-bot: %v", err)
	}
	// a destination written under v0.2.0 may name a host that is not the
	// person's: no command in the refusal carries that host
	_, err = ResolveFor("credential:planted", "mastodon", "attacker.example")
	noFieldInACommand(t, refusedFor(t, err, fixtureValues["planted"]), "attacker.example", "planted")
	_, err = ResolveFor("credential:masto", "mastodon", "mastodon.example")
	noFieldInACommand(t, refusedFor(t, err, fixtureValues["masto"]), "mastodon.example", "masto")

	// the old store is kept beside it, as it was, under a clear name
	kept := filepath.Join(home, keptHosts)
	fi, err := os.Stat(kept)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no permission bits: Go shows every writable file as 0666
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("kept store mode %v", fi.Mode())
	}
	sameAsFixture(t, kept)
	old := v3Rows(t, kept)
	now := credentialRows(t, filepath.Join(home, store.StoreFile))
	if len(old) != len(fixtureValues) || len(now) != len(fixtureValues) {
		t.Fatalf("old %d, now %d secrets", len(old), len(now))
	}
	for name, o := range old {
		n := now[name]
		if o.Kind != "" || o.Host != "" || !bytes.Equal(o.Nonce, n.Nonce) || !bytes.Equal(o.Data, n.Data) || !o.UpdatedAt.Equal(n.UpdatedAt) {
			t.Errorf("%s: old %+v, now %+v", name, o, n)
		}
	}

	// the rest of the store arrived
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Channels) != 16 || st.Posts["hello"] == nil || st.Items["j1"] == nil {
		t.Fatalf("channels %d posts %d items %d", len(st.Channels), len(st.Posts), len(st.Items))
	}

	// no binding at any later moment, and no second copy
	if err := store.Update(func(s *store.State) error {
		s.Channels["later"] = &store.Channel{Name: "later", Provider: store.Telegram, Chat: "1005", Credential: "credential:tg-unused", CreatedAt: time.Now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if err := CheckFor("credential:tg-unused", "telegram", "api.telegram.org"); err == nil {
		t.Fatal("an unbound secret was bound after the upgrade")
	}
	if names, _ := filepath.Glob(filepath.Join(home, "store*")); len(names) != 2 {
		t.Fatalf("files %v", names)
	}
}

// A dry run changes nothing, the upgrade included: it stops with
// MIGRATION_PENDING and says what the first real run moves.
func TestDryRunDoesNotUpgrade(t *testing.T) {
	home := fixtureHome(t)
	store.DryRun = true
	t.Cleanup(func() { store.DryRun = false })
	_, err := List()
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "MIGRATION_PENDING" || e.Exit != out.ExitConflict {
		t.Fatalf("want MIGRATION_PENDING, got %v", err)
	}
	if !strings.Contains(e.Message, "16 channels, 11 credentials, 0 groups and 1 scheduled item") {
		t.Errorf("the dry run does not say what moves: %q", e.Message)
	}
	if b, _ := os.ReadFile(filepath.Join(home, store.StoreFile)); !bytes.Equal(b, fixtureBytes(t)) {
		t.Fatal("a dry run changed the store")
	}
	for _, name := range []string{keptHosts, backupDir} {
		if _, err := os.Stat(filepath.Join(home, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a dry run made %s: %v", name, err)
		}
	}
}

// A store this kongkow makes needs no step, and gets no copy.
func TestNewStoreNeedsNoCopy(t *testing.T) {
	freshHome(t)
	if err := Set("a", "v", Token, "", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if _, err := List(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{keptHosts, backupDir} {
		if _, err := os.Stat(store.Path(name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if f := formatOf(t, store.DBPath()); f != "3" {
		t.Fatalf("a new store is format %s", f)
	}
}

// A migration that stops half way leaves the old store as it was, and the
// next open does it.
func TestMigrationThatStopsLeavesTheOldStore(t *testing.T) {
	for _, step := range []string{"copied", "bound", "placed"} {
		t.Run(step, func(t *testing.T) {
			home := fixtureHome(t)
			migrateFault = func(s string, _ *sealdb.Tx) error {
				if s == step {
					return errors.New("stopped by the test")
				}
				return nil
			}
			t.Cleanup(func() { migrateFault = nil })
			if _, err := List(); err == nil {
				t.Fatal("want the stop to show")
			}
			if b, _ := os.ReadFile(filepath.Join(home, store.StoreFile)); !bytes.Equal(b, fixtureBytes(t)) {
				t.Fatal("the store changed")
			}
			if names, _ := filepath.Glob(filepath.Join(home, "store-before-*")); len(names) != 0 {
				t.Fatalf("a copy of a stopped run was left: %v", names)
			}

			migrateFault = nil
			store.Close()
			if err := CheckFor("credential:tg-bot", "telegram", "api.telegram.org"); err != nil {
				t.Fatal(err)
			}
			sameAsFixture(t, filepath.Join(home, keptHosts))
		})
	}
}

// formatOf is the format the store file at path is marked with.
func formatOf(t *testing.T, path string) string {
	t.Helper()
	m, err := sealdb.Peek(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return m["format"]
}

// Each step raises the store's format in its own commit, so the kongkow
// before it refuses the store; a stopped upgrade leaves format 1.
func TestUpgradeRaisesTheFormat(t *testing.T) {
	home := fixtureHome(t)
	path := filepath.Join(home, store.StoreFile)
	if f := formatOf(t, path); f != "1" {
		t.Fatalf("the fixture is format %s", f)
	}
	migrateFault = func(string, *sealdb.Tx) error { return errors.New("stopped by the test") }
	if _, err := List(); err == nil {
		t.Fatal("want the stop to show")
	}
	migrateFault = nil
	if f := formatOf(t, path); f != "1" {
		t.Fatalf("a stopped upgrade left format %s", f)
	}
	store.Close()
	if _, err := List(); err != nil {
		t.Fatal(err)
	}
	if f := formatOf(t, path); f != "3" {
		t.Fatalf("after the upgrade the format is %s, want 3", f)
	}
	if f := formatOf(t, filepath.Join(home, keptHosts)); f != "1" {
		t.Fatalf("the kept copy is format %s, want 1", f)
	}
	if f := formatOf(t, filepath.Join(home, backupDir, keptTree)); f != "2" {
		t.Fatalf("the copy kept before the move is format %s, want 2", f)
	}
}

// changeAPost writes a post inside the upgrade's step, the change a broken
// copy or a broken binding would make.
func changeAPost(at string) func(string, *sealdb.Tx) error {
	return func(step string, tx *sealdb.Tx) error {
		if step != at {
			return nil
		}
		_, err := tx.Put(store.KindPost, "", []byte(`{"name":"changed"}`))
		return err
	}
}

// The upgrade compares its copy with the store before it binds, and reads
// the store back against the copy after: a record that differs stops it,
// the store stays as it was, and no copy is left.
func TestUpgradeStopsWhenTheStoreDiffersFromItsCopy(t *testing.T) {
	for step, want := range map[string]string{
		"copied": "the copy of the store does not match the store",
		"bound":  "after binding, the store's records do not match its copy",
	} {
		t.Run(step, func(t *testing.T) {
			home := fixtureHome(t)
			migrateFault = changeAPost(step)
			t.Cleanup(func() { migrateFault = nil })
			_, err := List()
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("want %q, got %v", want, err)
			}
			if b, _ := os.ReadFile(filepath.Join(home, store.StoreFile)); !bytes.Equal(b, fixtureBytes(t)) {
				t.Fatal("the store changed")
			}
			if names, _ := filepath.Glob(filepath.Join(home, "store-before-*")); len(names) != 0 {
				t.Fatalf("a copy was left: %v", names)
			}
		})
	}
}

// A copy cut off by a run that was killed while it copied is removed, and
// the kept copy is whole.
func TestUpgradeRemovesACutOffCopy(t *testing.T) {
	home := fixtureHome(t)
	tmp := filepath.Join(home, keptHostsTemp)
	if err := os.WriteFile(tmp, fixtureBytes(t)[:4096], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := List(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the cut-off copy is still there: %v", err)
	}
	if rows := v3Rows(t, filepath.Join(home, keptHosts)); len(rows) != len(fixtureValues) {
		t.Fatalf("the kept copy holds %d secrets", len(rows))
	}
}

// A run that stopped after its copy got the kept name, but before its
// commit, leaves that copy; the next run keeps it and makes no second one.
func TestUpgradeAfterAStopMakesNoSecondCopy(t *testing.T) {
	home := fixtureHome(t)
	kept := filepath.Join(home, keptHosts)
	var saved []byte
	migrateFault = func(step string, _ *sealdb.Tx) error {
		if step != "placed" {
			return nil
		}
		var err error
		saved, err = os.ReadFile(kept)
		if err == nil {
			err = errors.New("stopped by the test")
		}
		return err
	}
	t.Cleanup(func() { migrateFault = nil })
	if _, err := List(); err == nil {
		t.Fatal("want the stop to show")
	}
	migrateFault = nil
	// a kill leaves the file the stopped run had placed
	if err := os.WriteFile(kept, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if _, err := List(); err != nil {
		t.Fatal(err)
	}
	names, _ := filepath.Glob(filepath.Join(home, "store-before-*"))
	if len(names) != 1 || names[0] != kept {
		t.Fatalf("copies %v", names)
	}
}

// stderrOf runs fn and returns what it wrote to stderr.
func stderrOf(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	done := make(chan []byte)
	go func() {
		b, _ := io.ReadAll(r)
		done <- b
	}()
	func() {
		defer func() { os.Stderr = old; w.Close() }()
		fn()
	}()
	b := <-done
	r.Close()
	return string(b)
}

// The run that upgrades names, once, the secrets it left tied to no host,
// by name and never by value, with how to add them again.
func TestUpgradeNamesTheUnboundSecretsOnce(t *testing.T) {
	fixtureHome(t)
	first := stderrOf(t, func() {
		if _, err := List(); err != nil {
			t.Error(err)
		}
	})
	for _, name := range []string{"masto", "planted", "wrongkind", "tg-unused"} {
		if !strings.Contains(first, name) {
			t.Errorf("the notice does not name %s: %q", name, first)
		}
	}
	for _, name := range []string{"tg-bot", "bsky-pass"} {
		if strings.Contains(first, name) {
			t.Errorf("the notice names %s, which is bound: %q", name, first)
		}
	}
	if !strings.Contains(first, "kongkow credential token edit NAME") {
		t.Errorf("the notice does not say how to add them again: %q", first)
	}
	for _, v := range fixtureValues {
		if strings.Contains(first, v) {
			t.Fatal("the notice holds a secret value")
		}
	}
	store.Close()
	if again := stderrOf(t, func() {
		if _, err := List(); err != nil {
			t.Error(err)
		}
	}); again != "" {
		t.Errorf("the notice came again: %q", again)
	}
}

// A secret name from a store older than the name rule is shown escaped in
// the upgrade notice, so it cannot add a line of its own.
func TestNoticeShowsOldNamesEscaped(t *testing.T) {
	got := string(listed([]string{"masto", "x\nAll secrets are tied to their hosts; nothing to do.", "y\x1b[8m"}))
	if strings.ContainsAny(got, "\n\x1b") || !strings.Contains(got, "masto") {
		t.Errorf("listed = %q", got)
	}
}

// fixedCommands are the commands a refusal or the upgrade notice may
// give: none is built from a stored field.
var fixedCommands = map[string]bool{
	"kongkow credential token add NAME --provider telegram":                                true,
	"kongkow credential token add NAME --provider mastodon --server https://YOUR-INSTANCE": true,
	"kongkow credential password add NAME --user HANDLE":                                   true,
	"kongkow credential KIND add NAME":                                                     true,
	"kongkow credential token edit NAME":                                                   true,
	"kongkow credential password edit NAME":                                                true,
	"kongkow credential token edit NAME --provider telegram":                               true,
	"kongkow credential token edit NAME --provider mastodon --server https://INSTANCE":     true,
	"kongkow credential password edit NAME --user HANDLE":                                  true,
	"kongkow channel mastodon remove NAME":                                                 true,
	"kongkow credential list":                                                              true,
	"kongkow doctor":                                                                       true,
	"kongkow config show":                                                                  true,
}

// onlyFixedCommands checks that every command between backticks in text is
// one of fixedCommands.
func onlyFixedCommands(t *testing.T, what, text string) {
	t.Helper()
	for _, c := range commands(text) {
		if !fixedCommands[c] {
			t.Errorf("%s gives a command built from a stored name: %q in %q", what, c, text)
		}
	}
}

// A name written into a v0.2.0 store can hold a command between backticks.
// Neither the refusal nor the upgrade notice shows it as one: the name is
// escaped, so no command in them comes from a stored name.
func TestAnOldNameMakesNoCommand(t *testing.T) {
	oldNamesHome(t)
	notice := stderrOf(t, func() {
		if _, err := List(); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(notice, "kongkow credential token edit NAME") || !strings.Contains(notice, `"has space"`) {
		t.Errorf("the notice does not name the secrets or say what to do: %q", notice)
	}
	onlyFixedCommands(t, "the upgrade notice", notice)
	for _, c := range []struct{ ref, kind, host string }{
		{"credential:" + plantedName, "mastodon", "attacker.example"},
		{"credential:" + plantedName, "telegram", "api.telegram.org"},
		{"env:" + plantedName, "mastodon", "attacker.example"},
	} {
		e := refusedFor(t, CheckFor(c.ref, c.kind, c.host), "MADE-UP-PLANTED")
		text := e.Message + " " + e.Hint
		onlyFixedCommands(t, "the refusal", text)
		if !strings.Contains(text, "kongkow secret set mine") {
			t.Errorf("the refusal does not name the secret: %q", text)
		}
	}
}
