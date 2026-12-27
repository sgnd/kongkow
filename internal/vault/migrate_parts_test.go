package vault

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/store"
)

// partsAt is the time the items of the format 3 store were tried.
var partsAt = time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

// format3Items are scheduled items as kongkow v1.1.0 kept them, one per
// row of the table under "Store migration", by ID.
var format3Items = map[string]string{
	// no parts, no remote_ref
	"sch_done": `{"id":"sch_done","post":"p","channel":"c","at":"2026-12-27T09:00:00Z","status":"done","held_by":"local","result":"posted 12345","url":"https://social.example/@me/12345","created_at":"2026-12-27T09:00:00Z","updated_at":"2026-12-27T09:00:00Z"}`,
	"sch_run":  `{"id":"sch_run","post":"p","channel":"c","at":"2026-12-27T09:00:00Z","status":"running","held_by":"local","created_at":"2026-12-27T09:00:00Z","updated_at":"2026-12-27T09:00:00Z"}`,
	"sch_pend": `{"id":"sch_pend","post":"p","channel":"c","at":"2026-12-29T09:00:00Z","status":"pending","held_by":"local","created_at":"2026-12-27T09:00:00Z","updated_at":"2026-12-27T09:00:00Z"}`,
	// no parts, with remote_ref (a Threads container)
	"sch_ref": `{"id":"sch_ref","post":"p","channel":"th","at":"2026-12-27T09:00:00Z","status":"failed","held_by":"local","result":"threads: the container was not ready","remote_ref":"90123","remote_ref_at":"2026-12-27T09:00:00Z","remote_digest":"sha256:abc","created_at":"2026-12-27T09:00:00Z","updated_at":"2026-12-27T09:00:00Z"}`,
	// parts already (a chain)
	"sch_chain": `{"id":"sch_chain","post":"p","channel":"sky","at":"2026-12-27T09:00:00Z","status":"failed","held_by":"local","thread":true,"parts":[{"n":1,"status":"sent","remote_id":"at://did:plc:me/app.bsky.feed.post/3k","rkey":"3k","tried_at":"2026-12-27T09:00:00Z"},{"n":2,"status":"unknown","tried_at":"2026-12-27T09:01:00Z"}],"parts_digest":"sha256:d","created_at":"2026-12-27T09:00:00Z","updated_at":"2026-12-27T09:01:00Z"}`,
	// both, part 1 without a ref; both, part 1 with another ref
	"sch_both":  `{"id":"sch_both","post":"p","channel":"th","at":"2026-12-27T09:00:00Z","status":"failed","held_by":"local","thread":true,"remote_ref":"90200","remote_ref_at":"2026-12-27T09:00:00Z","remote_digest":"sha256:b","parts":[{"n":1,"status":"unknown","tried_at":"2026-12-27T09:00:00Z"}],"created_at":"2026-12-27T09:00:00Z","updated_at":"2026-12-27T09:00:00Z"}`,
	"sch_clash": `{"id":"sch_clash","post":"p","channel":"th","at":"2026-12-27T09:00:00Z","status":"failed","held_by":"local","thread":true,"remote_ref":"90300","remote_ref_at":"2026-12-27T09:00:00Z","parts":[{"n":1,"status":"unknown","ref":"90301","tried_at":"2026-12-27T09:00:00Z"}],"created_at":"2026-12-27T09:00:00Z","updated_at":"2026-12-27T09:00:00Z"}`,
}

// format3Home is a fresh data folder whose store is format 3 and holds
// format3Items.
func format3Home(t *testing.T) string {
	t.Helper()
	freshHome(t)
	if err := Set("a", "v", Token, "", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	store.Close()
	path := store.DBPath()
	d := openAt(t, path)
	if err := d.Update(context.Background(), func(tx *sealdb.Tx) error {
		for _, raw := range format3Items {
			if _, err := tx.Put(store.KindSchedule, "", []byte(raw)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	d.Close()
	setFormat(t, path, "3")
	return filepath.Dir(path)
}

// setFormat marks the store file at path with format v, as an older or a
// newer kongkow would have.
func setFormat(t *testing.T, path, v string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE meta SET v=? WHERE k='format'`, v); err != nil {
		t.Fatal(err)
	}
}

// scheduleRaw is the scheduled item records of the store file at path, by
// item ID, as stored.
func scheduleRaw(t *testing.T, path string) map[string][]byte {
	t.Helper()
	d := openAt(t, path)
	defer d.Close()
	got := map[string][]byte{}
	if err := d.View(context.Background(), func(tx *sealdb.Tx) error {
		rows, err := tx.List(store.KindSchedule)
		for _, r := range rows {
			var v struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(r.Data, &v); err != nil {
				return err
			}
			got[v.ID] = r.Data
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return got
}

// 14 and 19. Each row of the table: the step makes one part of a single
// post, moves a container to its part, dates a chain's handles, and leaves
// an item that holds two containers as it was; the kept copy matches the
// old store record by record, and the format goes up.
func TestThePartsStepMovesEachKindOfItem(t *testing.T) {
	home := format3Home(t)
	path := filepath.Join(home, store.StoreFile)
	before := scheduleRaw(t, path)
	notice := stderrOf(t, func() {
		if _, err := store.Load(); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(notice, "moved the sends of 7 scheduled items to parts") || !strings.Contains(notice, "sch_clash (container 90300 on the item)") {
		t.Errorf("notice %q", notice)
	}
	if f := formatOf(t, path); f != "4" {
		t.Fatalf("format %s", f)
	}
	if a := auditOf(t, path, fileMaster(t, path)); !strings.Contains(a, `"left_as_they_were":{"sch_clash":"90300"}`) {
		t.Errorf("the audit entry does not name the container: %s", a)
	}
	kept := filepath.Join(home, backupParts, keptTree)
	if f := formatOf(t, kept); f != "3" {
		t.Fatalf("the kept copy is format %s", f)
	}
	keptRaw := scheduleRaw(t, kept)
	for id, b := range before {
		if !bytes.Equal(keptRaw[id], b) {
			t.Errorf("the kept copy of %s differs", id)
		}
	}
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	one := func(id string) store.Part {
		t.Helper()
		it := st.Items[id]
		if it == nil || len(it.Parts) != 1 {
			t.Fatalf("%s: %+v", id, it)
		}
		return it.Parts[0]
	}
	if p := one("sch_done"); p.Status != store.PartSent || p.RemoteID != "12345" || p.URL != "https://social.example/@me/12345" || !p.HandleAt.IsZero() || !p.FirstTriedAt.IsZero() {
		t.Errorf("done: %+v", p)
	}
	if p := one("sch_run"); p.Status != store.PartUnknown || p.RemoteID != "" {
		t.Errorf("running: %+v", p)
	}
	if p := one("sch_pend"); p.Status != store.PartNotSent {
		t.Errorf("pending: %+v", p)
	}
	p := one("sch_ref")
	if p.Status != store.PartFailed || p.Ref != "90123" || !p.HandleAt.Equal(partsAt) || !p.TriedAt.Equal(partsAt) || !p.FirstTriedAt.Equal(partsAt) || p.SentDigest != "sha256:abc" {
		t.Errorf("container: %+v", p)
	}
	// a resend within 24 hours still publishes that container
	th := &store.Channel{Name: "th", Provider: store.Threads}
	if err := dest.Prepare(th, "p", &p, "sch_ref", partsAt.Add(23*time.Hour)); err != nil || p.Ref != "90123" {
		t.Errorf("a resend within 24 hours drops the container: %+v %v", p, err)
	}
	ch := st.Items["sch_chain"].Parts
	if !ch[0].FirstTriedAt.Equal(partsAt) || !ch[0].HandleAt.Equal(partsAt) || !ch[1].FirstTriedAt.Equal(partsAt.Add(time.Minute)) || !ch[1].HandleAt.IsZero() || ch[1].Key != "" {
		t.Errorf("chain: %+v", ch)
	}
	if b := st.Items["sch_both"].Parts[0]; b.Ref != "90200" || !b.HandleAt.Equal(partsAt) || b.SentDigest != "sha256:b" {
		t.Errorf("both: %+v", b)
	}
	if !bytes.Equal(scheduleRaw(t, path)["sch_clash"], before["sch_clash"]) {
		t.Error("the item with two containers was changed")
	}
}

// 19. A step that stops before its commit leaves the store as it was, and
// the next open does it.
func TestAPartsStepCutOffLeavesTheStore(t *testing.T) {
	for _, step := range []string{"parts-copied", "parts-moved", "parts-placed"} {
		t.Run(step, func(t *testing.T) {
			home := format3Home(t)
			path := filepath.Join(home, store.StoreFile)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			migrateFault = func(s string, _ *sealdb.Tx) error {
				if s == step {
					return errors.New("stopped by the test")
				}
				return nil
			}
			t.Cleanup(func() { migrateFault = nil })
			if _, err := store.Load(); err == nil {
				t.Fatal("want the stop to show")
			}
			if b, _ := os.ReadFile(path); !bytes.Equal(b, before) {
				t.Fatal("the store changed")
			}
			if _, err := os.Stat(filepath.Join(home, backupParts, keptTree)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a copy of a stopped run was left: %v", err)
			}
			migrateFault = nil
			store.Close()
			if _, err := store.Load(); err != nil {
				t.Fatal(err)
			}
			if f := formatOf(t, path); f != "4" {
				t.Fatalf("format %s", f)
			}
		})
	}
}

// 19. A dry run on a format 3 store is MIGRATION_PENDING and changes
// nothing; a store of a newer format than this kongkow's is STORE_NEWER,
// as the kongkow before this step meets a format 4 store.
func TestAPartsStepDryRunAndANewerStore(t *testing.T) {
	home := format3Home(t)
	path := filepath.Join(home, store.StoreFile)
	before, _ := os.ReadFile(path)
	store.DryRun = true
	_, err := store.Load()
	store.DryRun = false
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "MIGRATION_PENDING" || !strings.Contains(e.Message, "7 scheduled items") {
		t.Fatalf("dry run: %v", err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, before) {
		t.Fatal("a dry run changed the store")
	}
	store.Close()
	setFormat(t, path, "5")
	if _, err := store.Load(); !errors.As(err, &e) || e.Code != "STORE_NEWER" {
		t.Fatalf("newer: %v", err)
	}
}

// The step refuses while a scheduler holds the data folder.
func TestThePartsStepRefusesWhileASchedulerRuns(t *testing.T) {
	home := format3Home(t)
	unlock, ok, err := store.HoldScheduler()
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	_, err = store.Load()
	unlock()
	var e *out.Error
	if !errors.As(err, &e) || e.Code != "SCHEDULER_RUNNING" {
		t.Fatalf("want SCHEDULER_RUNNING, got %v", err)
	}
	if f := formatOf(t, filepath.Join(home, store.StoreFile)); f != "3" {
		t.Fatalf("format %s", f)
	}
}
