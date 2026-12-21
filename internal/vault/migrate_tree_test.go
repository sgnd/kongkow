package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/store"
)

// The store in testdata/v0-3-0-store was made by the commands of kongkow
// v0.3.0 (see make.go.txt there), in passphrase mode, with these made-up
// values.
const v3Pass = "made-up v0.3.0 fixture passphrase"

var v3Values = map[string]string{
	"tg-bot":    "123456789:MADEupMADEupMADEupMADEupMADEup12345",
	"masto":     "MADE-UP-MASTODON",
	"bsky-pass": "abcd-efgh-ijkl-mnop",
	"unused":    "444444444:UNUSEDunusedUNUSEDunusedUNUSEDun123",
}

func v3Bytes(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "v0-3-0-store", "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// v3Home is a fresh data folder holding a copy of the v0.3.0 store.
func v3Home(t *testing.T) string {
	t.Helper()
	home := homeWith(t, v3Bytes(t))
	passMu.Lock()
	pass = v3Pass
	passMu.Unlock()
	return home
}

// recordsOf is the records of kind in the store file at path, as JSON.
func recordsOf(t *testing.T, path, kind string) []map[string]any {
	t.Helper()
	d := openAt(t, path)
	defer d.Close()
	var got []map[string]any
	if err := d.View(context.Background(), func(tx *sealdb.Tx) error {
		rows, err := tx.List(kind)
		for _, r := range rows {
			m := map[string]any{}
			if err := json.Unmarshal(r.Data, &m); err != nil {
				return err
			}
			got = append(got, m)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return got
}

// The first open of a v0.3.0 store moves every record to its v0.4.0 kind:
// destinations to channels, secrets to credentials with the same sealed
// value, provider and host, collections to groups that hold their posts,
// and jobs in every state to scheduled items. Posts lose the collection
// field, bookmarks stay the same records, and the store as it was is kept
// in backup-before-v0-4-0.
func TestTheMoveOfAV030Store(t *testing.T) {
	home := v3Home(t)
	path := filepath.Join(home, store.StoreFile)
	if f := formatOf(t, path); f != "2" {
		t.Fatalf("the fixture is format %s", f)
	}
	notice := stderrOf(t, func() {
		if _, err := store.Load(); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(notice, "moved this store to v0.4.0: 6 channels, 4 credentials, 2 groups and 6 scheduled items") {
		t.Errorf("the move does not say what it moved: %q", notice)
	}
	for _, v := range v3Values {
		if strings.Contains(notice, v) {
			t.Fatal("the notice holds a value")
		}
	}
	if f := formatOf(t, path); f != "3" {
		t.Fatalf("after the move the format is %s", f)
	}

	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	type where struct{ provider, chat, server, dir, credential string }
	wantChannels := map[string]where{
		"tg":     {store.Telegram, "-1001", "", "", "credential:tg-bot"},
		"masto":  {store.Mastodon, "", "https://mastodon.example", "", "credential:masto"},
		"bsky":   {store.Bluesky, "", "", "", "credential:bsky-pass"},
		"out":    {store.File, "", "", "/tmp/kk42/fixture030b/out", ""},
		"safe":   {store.File, "", "", "/tmp/kk42/fixture030b/out", ""},
		"broken": {store.File, "", "", "/dev/null/kongkow-fixture", ""},
	}
	if len(st.Channels) != len(wantChannels) {
		t.Fatalf("%d channels", len(st.Channels))
	}
	for name, w := range wantChannels {
		c := st.Channels[name]
		if c == nil || (where{c.Provider, c.Chat, c.Server, c.Dir, c.Credential}) != w {
			t.Errorf("channel %s: %+v, want %+v", name, c, w)
		}
	}
	if c := st.Channels["masto"]; !slices.Equal(c.Slots, []string{"09:00", "18:00"}) {
		t.Errorf("masto slots %v", c.Slots)
	}
	if !st.Channels["safe"].Protected || st.Channels["out"].Protected || st.Channels["tg"].Notes != "made up" {
		t.Error("protection or notes did not arrive")
	}

	creds, err := List()
	if err != nil {
		t.Fatal(err)
	}
	wantCreds := map[string]Info{
		"tg-bot":    {Kind: Token, Provider: "telegram", Host: "api.telegram.org"},
		"masto":     {Kind: Token, Provider: "mastodon", Host: "mastodon.example"},
		"bsky-pass": {Kind: Password, User: "me.bsky.social", Provider: "bluesky", Host: "bsky.social"},
		"unused":    {Kind: Token, Provider: "telegram", Host: "api.telegram.org"},
	}
	if len(creds) != len(wantCreds) {
		t.Fatalf("credentials %+v", creds)
	}
	for _, c := range creds {
		w := wantCreds[c.Name]
		if c.Kind != w.Kind || c.User != w.User || c.Provider != w.Provider || c.Host != w.Host {
			t.Errorf("credential %s: %+v, want %+v", c.Name, c, w)
		}
	}
	for name, v := range v3Values {
		if got, err := get(name); err != nil || got != v {
			t.Errorf("%s: the value changed: %v", name, err)
		}
	}
	if c, err := ResolveFor("credential:bsky-pass", "bluesky", "bsky.social"); err != nil || c.User != "me.bsky.social" {
		t.Fatalf("bsky-pass: %+v %v", c, err)
	}

	// each credential is the old secret: the same sealed value, provider
	// and host
	kept := filepath.Join(home, backupDir, keptTree)
	old := v3Rows(t, kept)
	now := credentialRows(t, path)
	for name, o := range old {
		n := now[name]
		if !bytes.Equal(n.Nonce, o.Nonce) || !bytes.Equal(n.Data, o.Data) || !n.UpdatedAt.Equal(o.UpdatedAt) || n.Provider != o.Kind || n.Host != o.Host {
			t.Errorf("%s: old %+v, now %+v", name, o, n)
		}
	}

	news := st.Groups["news"]
	if len(st.Groups) != 2 || news == nil || news.Title != "News" || !slices.Equal(news.Posts, []string{"hello", "second"}) ||
		!slices.Equal(news.Tags, []string{"a"}) || len(st.Groups["empty"].Posts) != 0 {
		t.Fatalf("groups %+v", st.Groups)
	}
	for _, p := range recordsOf(t, path, store.KindPost) {
		if _, ok := p["collection"]; ok {
			t.Errorf("post %v still names a collection", p["name"])
		}
	}
	if len(st.Posts) != 3 || !slices.Equal(st.Posts["second"].Tags, []string{"x", "y"}) {
		t.Fatalf("posts %+v", st.Posts)
	}

	statuses := map[string]int{}
	for _, it := range st.Items {
		statuses[it.Status]++
		if it.HeldBy != store.HeldLocal || st.Channels[it.Channel] == nil || st.Posts[it.Post] == nil {
			t.Errorf("item %+v", it)
		}
		if it.Status == store.Done && !strings.HasSuffix(it.Result, "_alone.md") {
			t.Errorf("the done item lost its result: %q", it.Result)
		}
		if it.Status == store.Failed && !strings.Contains(it.Result, "not a directory") {
			t.Errorf("the failed item lost its result: %q", it.Result)
		}
	}
	if statuses[store.Pending] != 3 || statuses[store.Done] != 1 || statuses[store.Failed] != 1 || statuses[store.Cancelled] != 1 {
		t.Fatalf("items by state %v", statuses)
	}
	if b := st.Bookmarks["site"]; b == nil || b.URL != "https://example.com" || b.Title != "Example" {
		t.Fatalf("bookmark %+v", b)
	}
	if !st.Settings.Audit || st.Settings.HorizonDays != 30 {
		t.Fatalf("settings %+v", st.Settings)
	}

	// no record of an old kind is left, and the store as it was is kept,
	// private, beside it
	for _, kind := range []string{v3Dest, v3Secret, v3Collection, v3Job} {
		if rows := recordsOf(t, path, kind); len(rows) != 0 {
			t.Errorf("%d %s records are left", len(rows), kind)
		}
	}
	keptAs(t, kept)
	if !strings.Contains(auditOf(t, path, fileMaster(t, path)), `"command":"store move v0.4.0"`) {
		t.Error("the move left no audit entry")
	}

	// the move runs once
	store.Close()
	if again := stderrOf(t, func() {
		if _, err := store.Load(); err != nil {
			t.Error(err)
		}
	}); again != "" {
		t.Errorf("a second open said %q", again)
	}
}

// keptAs checks that the file at kept is the v0.3.0 store, whole, mode 0600.
func keptAs(t *testing.T, kept string) {
	t.Helper()
	fi, err := os.Stat(kept)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("kept store mode %v", fi.Mode())
	}
	orig := filepath.Join(t.TempDir(), "orig.db")
	if err := os.WriteFile(orig, v3Bytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	m := fileMaster(t, orig)
	want, err := fileRecords(orig, m, v3Kinds)
	if err != nil {
		t.Fatal(err)
	}
	got, err := fileRecords(kept, m, v3Kinds)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) == 0 || !sameRecords(got, want, nil) {
		t.Error("the kept store does not hold the records of the v0.3.0 store")
	}
	if formatOf(t, kept) != "2" {
		t.Error("the kept store is not format 2")
	}
}

// A move cut off at any point leaves the store as it was, which kongkow
// v0.3.0 still opens (format 2), and no copy; the next open moves it.
func TestAMoveCutOffLeavesTheOldStore(t *testing.T) {
	for _, step := range []string{"tree-copied", "tree-moved", "tree-placed"} {
		t.Run(step, func(t *testing.T) {
			home := v3Home(t)
			migrateFault = func(s string, _ *sealdb.Tx) error {
				if s == step {
					return errors.New("cut off by the test")
				}
				return nil
			}
			t.Cleanup(func() { migrateFault = nil })
			_, err := store.Load()
			var e *out.Error
			if !errors.As(err, &e) || e.Code != "STATE_CORRUPT" || !strings.Contains(e.Message, "changed nothing") {
				t.Fatalf("want STATE_CORRUPT that says nothing changed, got %v", err)
			}
			path := filepath.Join(home, store.StoreFile)
			if b, _ := os.ReadFile(path); !bytes.Equal(b, v3Bytes(t)) {
				t.Fatal("the store changed")
			}
			if f := formatOf(t, path); f != "2" {
				t.Fatalf("format %s", f)
			}
			if names, _ := filepath.Glob(filepath.Join(home, backupDir, "*")); len(names) != 0 {
				t.Fatalf("a copy of a cut-off move was left: %v", names)
			}

			migrateFault = nil
			store.Close()
			st, err := store.Load()
			if err != nil || len(st.Channels) != 6 {
				t.Fatalf("the next open: %v", err)
			}
			keptAs(t, filepath.Join(home, backupDir, keptTree))
		})
	}
}

// The move reads the store back against its copy before it commits: a
// record that does not arrive as the copy says stops it, and nothing
// changes.
func TestAMoveThatDoesNotReadBackStops(t *testing.T) {
	home := v3Home(t)
	migrateFault = func(step string, tx *sealdb.Tx) error {
		if step != "tree-moved" {
			return nil
		}
		_, err := tx.Put(store.KindChannel, "", []byte(`{"name":"planted","provider":"file","dir":"/tmp"}`))
		return err
	}
	t.Cleanup(func() { migrateFault = nil })
	_, err := store.Load()
	if err == nil || !strings.Contains(err.Error(), "channel records do not match the copy") {
		t.Fatalf("want the read-back to stop it, got %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, store.StoreFile)); !bytes.Equal(b, v3Bytes(t)) {
		t.Fatal("the store changed")
	}
}

// A copy cut off by a run that was killed while it copied is removed, and
// the kept copy is whole; a run that stopped after its copy got the kept
// name makes no second copy.
func TestAMoveKeepsOneWholeCopy(t *testing.T) {
	home := v3Home(t)
	if err := os.MkdirAll(filepath.Join(home, backupDir), 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(home, backupDir, keptTree+".new")
	if err := os.WriteFile(tmp, v3Bytes(t)[:4096], 0o600); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(home, backupDir, keptTree)
	var saved []byte
	migrateFault = func(step string, _ *sealdb.Tx) error {
		if step != "tree-placed" {
			return nil
		}
		var err error
		if saved, err = os.ReadFile(kept); err == nil {
			err = errors.New("stopped by the test")
		}
		return err
	}
	t.Cleanup(func() { migrateFault = nil })
	if _, err := store.Load(); err == nil {
		t.Fatal("want the stop to show")
	}
	migrateFault = nil
	// a kill leaves the file the stopped run had placed
	if err := os.WriteFile(kept, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if _, err := store.Load(); err != nil {
		t.Fatal(err)
	}
	names, _ := filepath.Glob(filepath.Join(home, backupDir, "*"))
	if len(names) != 1 || names[0] != kept {
		t.Fatalf("copies %v", names)
	}
	keptAs(t, kept)
}

// The move waits for no scheduler: while one holds the data folder's
// scheduler lock it refuses, and changes nothing.
func TestTheMoveRefusesWhileASchedulerRuns(t *testing.T) {
	home := v3Home(t)
	unlock, ok, err := store.TryLock(store.SchedulerLock)
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	_, err = store.Load()
	unlock()
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "SCHEDULER_RUNNING" {
		t.Fatalf("want SCHEDULER_RUNNING, got %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, store.StoreFile)); !bytes.Equal(b, v3Bytes(t)) {
		t.Fatal("the store changed")
	}
	store.Close()
	if _, err := store.Load(); err != nil {
		t.Fatalf("after the scheduler stopped: %v", err)
	}
}

// A dry run on a v0.3.0 store says what the move would do and changes
// nothing.
func TestADryRunOfTheMoveChangesNothing(t *testing.T) {
	home := v3Home(t)
	store.DryRun = true
	t.Cleanup(func() { store.DryRun = false })
	_, err := store.Load()
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "MIGRATION_PENDING" || !strings.Contains(e.Message, "6 channels, 4 credentials, 2 groups and 6 scheduled items") {
		t.Fatalf("want MIGRATION_PENDING with the counts, got %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, store.StoreFile)); !bytes.Equal(b, v3Bytes(t)) {
		t.Fatal("a dry run changed the store")
	}
	if _, err := os.Stat(filepath.Join(home, backupDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a dry run made the backup folder: %v", err)
	}
}

// A v0.2.0 store gets both steps on its first open: its secrets are tied to
// their hosts where that is certain, then everything moves; a password
// that no Bluesky destination named, or several did with different
// handles, has no user, and the move says so.
func TestAV020StoreGetsBothSteps(t *testing.T) {
	home := fixtureHome(t)
	notice := stderrOf(t, func() {
		if _, err := store.Load(); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(notice, "moved this store to v0.4.0") || !strings.Contains(notice, "kongkow credential token edit NAME") {
		t.Errorf("notice %q", notice)
	}
	if f := formatOf(t, filepath.Join(home, store.StoreFile)); f != "3" {
		t.Fatalf("format %s", f)
	}
	for _, kept := range []string{keptHosts, filepath.Join(backupDir, keptTree)} {
		if _, err := os.Stat(filepath.Join(home, kept)); err != nil {
			t.Errorf("no %s: %v", kept, err)
		}
	}
	want := map[string]Info{
		"tg-bot":    {Kind: Token, Provider: "telegram", Host: "api.telegram.org"},
		"bsky-pass": {Kind: Password, User: "me.bsky.social", Provider: "bluesky", Host: "bsky.social"},
		"bsky-main": {Kind: Password, User: "main.bsky.social"},
		"mixed":     {Kind: Token},
		"wrongkind": {Kind: Token},
		"tg-unused": {Kind: Token},
	}
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		w, ok := want[c.Name]
		if ok && (c.Kind != w.Kind || c.User != w.User || c.Provider != w.Provider || c.Host != w.Host) {
			t.Errorf("%s: %+v, want %+v", c.Name, c, w)
		}
	}
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if b := st.Channels["b"]; b == nil || b.Provider != store.Bluesky || b.Credential != "credential:bsky-pass" || b.Server != "" {
		t.Fatalf("channel b %+v", b)
	}
	if m := st.Channels["m"]; m == nil || m.Server != "https://Mastodon.Example/" {
		t.Fatalf("channel m %+v", m)
	}
	if it := st.Items["j1"]; it == nil || it.Channel != "m" || it.Status != store.Pending || !it.At.Equal(time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("item j1 %+v", it)
	}
}

// A run that does not get the store's write lock (another kongkow holds it
// past the busy timeout, maybe in the middle of its own move) leaves the
// copy of the same name alone: that copy is the other run's.
func TestAMoveWithoutTheLockLeavesTheCopyAlone(t *testing.T) {
	for _, c := range []struct {
		name, tmp string
		home      func(*testing.T) string
		step      func(*sealdb.DB, []byte) error
	}{
		{"v0.4.0 move", filepath.Join(backupDir, keptTree+".new"), v3Home, moveTree},
		{"v0.3.0 hosts", keptHostsTemp, fixtureHome, func(d *sealdb.DB, m []byte) error {
			_, err := bindOldSecrets(d, m)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := c.home(t)
			path := filepath.Join(home, store.StoreFile)
			d := openAt(t, path)
			defer d.Close()
			tmp := filepath.Join(home, c.tmp)
			if err := os.MkdirAll(filepath.Dir(tmp), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tmp, []byte("the other run's copy"), 0o600); err != nil {
				t.Fatal(err)
			}
			d.NoWrites = errors.New("database is locked")
			if err := c.step(d, fileMaster(t, path)); err == nil {
				t.Fatal("want the step to fail")
			}
			if b, err := os.ReadFile(tmp); err != nil || string(b) != "the other run's copy" {
				t.Fatalf("the other run's copy: %q %v", b, err)
			}
		})
	}
}

// A v0.3.0 scheduler holds no lock of this kongkow, but the item it sends
// is "running". The move refuses while an item was claimed in the last 10
// minutes (v0.3.0's own limit for a stuck item), and changes nothing; an
// older one is stuck, and moves as it is.
func TestTheMoveRefusesWhileAV030SchedulerSends(t *testing.T) {
	home := v3Home(t)
	path := filepath.Join(home, store.StoreFile)
	claimed := ""
	claim := func(at time.Time) {
		t.Helper()
		d := openAt(t, path)
		defer d.Close()
		if err := d.Update(context.Background(), func(tx *sealdb.Tx) error {
			jobs, err := listAs[v3JobRecord](tx, v3Job)
			if err != nil || len(jobs) == 0 {
				return fmt.Errorf("no job: %v", err)
			}
			i := slices.IndexFunc(jobs, func(j rowOf[v3JobRecord]) bool {
				return j.id == claimed || claimed == "" && j.v.Status == "pending"
			})
			if i < 0 {
				return errors.New("no pending job")
			}
			j := jobs[i].v
			j.Status, j.UpdatedAt = "running", at
			b, err := json.Marshal(j)
			if err != nil {
				return err
			}
			claimed = jobs[i].id
			_, err = tx.Put(v3Job, claimed, b)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	claim(time.Now().UTC().Add(-time.Minute))
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Load()
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "SCHEDULER_RUNNING" || !strings.Contains(e.Message, "v0.3.0") {
		t.Fatalf("want SCHEDULER_RUNNING for a v0.3.0 scheduler, got %v", err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, before) {
		t.Fatal("the store changed")
	}
	store.Close()
	claim(time.Now().UTC().Add(-11 * time.Minute))
	if _, err := store.Load(); err != nil {
		t.Fatalf("a stuck item stops the move: %v", err)
	}
}

// Two Bluesky destinations with different handles name one password: the
// move cannot tell its handle, so it gives it none and says so. A file
// destination that names a secret (v0.3.0 let one) sends with none, so its
// channel names no credential.
func TestTheMoveGuessesNoHandleAndNoFileCredential(t *testing.T) {
	home := v3Home(t)
	path := filepath.Join(home, store.StoreFile)
	d := openAt(t, path)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if err := d.Update(context.Background(), func(tx *sealdb.Tx) error {
		for _, v := range []v3Destination{
			{Name: "bsky2", Kind: store.Bluesky, Target: "other.bsky.social", SecretRef: "secret:bsky-pass"},
			{Name: "fsec", Kind: store.File, Target: t.TempDir(), SecretRef: "secret:tg-bot"},
		} {
			v.CreatedAt, v.UpdatedAt = now, now
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			if _, err := tx.Put(v3Dest, "", b); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	d.Close()
	notice := stderrOf(t, func() {
		if _, err := store.Load(); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(notice, "1 password has no user name") || !strings.Contains(notice, "bsky-pass") {
		t.Errorf("the notice does not name the password with no handle: %q", notice)
	}
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.Name == "bsky-pass" && (c.Kind != Password || c.User != "") {
			t.Errorf("bsky-pass: %+v, want a password with no user", c)
		}
	}
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if f := st.Channels["fsec"]; f == nil || f.Provider != store.File || f.Credential != "" {
		t.Fatalf("channel fsec %+v", f)
	}
}
