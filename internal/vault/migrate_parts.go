package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/store"
)

// The step of kongkow v1.2.0 (format 3 to 4,
// docs/design/idempotent-publish.md, "Store migration"). Every scheduled
// item keeps its sends as parts: a single post gets one part, and the
// container a Threads or Instagram send left on the item (remote_ref,
// remote_ref_at, remote_digest) moves to that part. A chain keeps its
// parts and gets the times the check after a lost answer reads.
//
// This file is the one reader of the three old item fields. It stays until
// every home that runs Kongkow is known to be migrated.

// backupParts is the folder in the data folder that keeps the store as it
// was before this step.
const backupParts = "backup-before-v1-2-0"

// partsFormat is the format this step makes.
const partsFormat = 4

// v4Item is a scheduled item as format 3 kept it: with the container of a
// Threads or Instagram send on the item.
type v4Item struct {
	store.Item
	RemoteRef    string    `json:"remote_ref,omitempty"`
	RemoteRefAt  time.Time `json:"remote_ref_at,omitzero"`
	RemoteDigest string    `json:"remote_digest,omitempty"`
}

// partsRow is one scheduled item after the step. keep: the item is left
// as it was, for a person (it holds a container on the item and another
// on its part 1, which no version writes).
type partsRow struct {
	id   string
	item store.Item
	keep bool
	raw  []byte
	// ref is the container on the item of a row kept as it was: this
	// kongkow does not read it, so the step names it.
	ref string
}

// partStatus is the state of the one part of a single post, from the
// state of its item. A running item was cut off mid-send: it may be live.
// A failed item stays failed, also one that failed on a timeout: it was
// never sent with a handle, so there is nothing to check.
func partStatus(item string) string {
	switch item {
	case store.Done:
		return store.PartSent
	case store.Failed:
		return store.PartFailed
	case store.Running:
		return store.PartUnknown
	}
	return store.PartNotSent
}

// resultID reads the network's ID of a post from the result an older
// kongkow saved: "posted " and a Threads, Instagram or Mastodon ID
// (digits), or a Bluesky at:// post URI. Anything else gives "".
var resultID = regexp.MustCompile(`^posted ([0-9]{1,32}|at://[A-Za-z0-9:._-]+/app\.bsky\.feed\.post/[A-Za-z0-9._:~-]{1,512})$`)

func idFromResult(r string) string {
	if m := resultID.FindStringSubmatch(r); m != nil {
		return m[1]
	}
	return ""
}

// toParts is the item of format 3 old with its sends as parts.
func toParts(old v4Item) (it store.Item, keep bool) {
	it = old.Item
	it.Parts = slices.Clone(old.Parts)
	if len(it.Parts) == 0 {
		p := store.Part{N: 1, Status: partStatus(it.Status), URL: it.URL, RemoteID: idFromResult(it.Result)}
		if old.RemoteRef != "" {
			p.Ref, p.HandleAt, p.SentDigest = old.RemoteRef, old.RemoteRefAt, old.RemoteDigest
			p.FirstTriedAt, p.TriedAt = old.RemoteRefAt, old.RemoteRefAt
		}
		it.Parts = []store.Part{p}
		return it, false
	}
	for i := range it.Parts {
		p := &it.Parts[i]
		if p.FirstTriedAt.IsZero() {
			p.FirstTriedAt = p.TriedAt
		}
		// the key of an old Mastodon part stays the item ID and the part
		// number: Key is left empty so that form holds
		if p.HandleAt.IsZero() && (p.RKey != "" || p.Ref != "") {
			p.HandleAt = p.TriedAt
		}
	}
	if old.RemoteRef != "" {
		if it.Parts[0].Ref != "" {
			return old.Item, true
		}
		p := &it.Parts[0]
		p.Ref, p.HandleAt, p.SentDigest = old.RemoteRef, old.RemoteRefAt, old.RemoteDigest
	}
	return it, false
}

// convertParts reads the scheduled items of a format 3 store and makes
// those of format 4. It changes nothing.
func convertParts(tx *sealdb.Tx) ([]partsRow, error) {
	rows, err := tx.List(store.KindSchedule)
	if err != nil {
		return nil, err
	}
	conv := make([]partsRow, 0, len(rows))
	for _, r := range rows {
		var old v4Item
		if err := json.Unmarshal(r.Data, &old); err != nil {
			return nil, errors.New("a scheduled item record does not read")
		}
		it, keep := toParts(old)
		row := partsRow{id: r.ID, item: it, keep: keep, raw: r.Data}
		if keep {
			row.ref = old.RemoteRef
		}
		conv = append(conv, row)
	}
	return conv, nil
}

// partsKinds are the record kinds of a format 3 store.
func partsKinds() []string { return append(slices.Clone(store.RecordKinds), credentialType) }

// moveParts is the step.
func moveParts(d *sealdb.DB, master []byte) error {
	var n int
	var held []partsRow
	kept, placed, ran := "", false, false
	tmp := store.Path(backupParts, keptTree+".new")
	err := d.Update(context.Background(), func(tx *sealdb.Tx) (err error) {
		defer dropCopies(&err, tmp, &kept, &placed)
		// under the write lock: another kongkow may have done it
		if f, err := tx.Format(); err != nil || f >= partsFormat {
			return err
		}
		ran = true
		unlock, ok, err := store.TryLock(store.SchedulerLock)
		if err != nil {
			return err
		}
		if !ok {
			return out.Errf(out.ExitConflict, "SCHEDULER_RUNNING",
				"stop the scheduler with `kongkow schedule stop`, then run the command again",
				"a scheduler runs on this data folder, and kongkow moves the store only while none does")
		}
		defer unlock()
		if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
			return &copyError{err}
		}
		if err := os.MkdirAll(store.Path(backupParts), 0o700); err != nil {
			return &copyError{err}
		}
		if err := keepCopy(tx, master, tmp, partsKinds(), "parts-copied"); err != nil {
			return err
		}
		rows, err := convertParts(tx)
		if err != nil {
			return err
		}
		n, held = len(rows), heldItems(rows)
		for _, r := range rows {
			if r.keep {
				continue
			}
			b, err := json.Marshal(r.item)
			if err != nil {
				return err
			}
			if _, err := tx.Put(store.KindSchedule, r.id, b); err != nil {
				return err
			}
		}
		if err := fault("parts-moved", tx); err != nil {
			return err
		}
		if err := readBackParts(tx, tmp, master); err != nil {
			return err
		}
		if kept, placed, err = placeKept(tmp, store.Path(backupParts, keptTree)); err != nil {
			return &copyError{err}
		}
		if err := fault("parts-placed", tx); err != nil {
			return err
		}
		if err := tx.RaiseFormat(partsFormat); err != nil {
			return err
		}
		entry, err := json.Marshal(map[string]any{
			"ts": time.Now().UTC().Format(time.RFC3339Nano), "command": "store move v1.2.0", "ok": true, "actor": "kongkow",
			"scheduled_items": n, "left_as_they_were": heldRefs(held),
		})
		if err != nil {
			return err
		}
		return tx.AppendAudit(entry)
	})
	if err != nil {
		var ce *copyError
		var oe *out.Error
		switch {
		case errors.As(err, &ce):
			return writeFailed("move the store to this version", ce, tmp)
		case errors.As(err, &oe) && oe.Code == "SCHEDULER_RUNNING":
			return err
		}
		return out.Errf(out.ExitError, "STATE_CORRUPT",
			"the store is as it was: run the command again, and if it stops again, keep the data folder as it is and report the message",
			"kongkow could not move the store to this version, and changed nothing: %v", err)
	}
	if !ran || n == 0 {
		return nil
	}
	out.P.Warnf("kongkow moved the sends of %s to parts. The store as it was is kept in %s in the data folder; kongkow never reads it, and you remove it once this version works for you.",
		countOf(n, "scheduled item"), inHome(kept))
	if len(held) > 0 {
		names := make([]out.Said, len(held))
		for i, r := range held {
			names[i] = out.Sayf("%s (container %s on the item)", store.ShowName(r.item.ID), store.ShowName(r.ref))
		}
		out.P.Warnf("%s %s a container on the item and another on its first part, and %s left as %s; this version does not read the container on the item, so it is named here and kept in %s: %s. A person looks at the account before sending the post again.",
			countOf(len(held), "scheduled item"), plural(len(held), "holds", "hold"), plural(len(held), "it is", "they are"),
			plural(len(held), "it was", "they were"), inHome(kept), out.Join(names, ", "))
	}
	return nil
}

// heldItems is the items the step leaves as they were, by ID.
func heldItems(rows []partsRow) []partsRow {
	var held []partsRow
	for _, r := range rows {
		if r.keep {
			held = append(held, r)
		}
	}
	slices.SortFunc(held, func(a, b partsRow) int { return compare(a.item.ID, b.item.ID) })
	return held
}

// heldRefs is the container on the item of each item left as it was, by
// item ID, for the audit entry.
func heldRefs(held []partsRow) map[string]string {
	m := map[string]string{}
	for _, r := range held {
		m[r.item.ID] = r.ref
	}
	return m
}

// readBackParts proves that the store holds what the step makes from the
// copy kept: every scheduled item as converted (an item left as it was,
// byte for byte), and every record of the other kinds unchanged.
func readBackParts(tx *sealdb.Tx, kept string, master []byte) error {
	d, err := openFile(kept, master)
	if err != nil {
		return err
	}
	var want []partsRow
	var others map[string]sealdb.Record
	otherKinds := slices.DeleteFunc(partsKinds(), func(k string) bool { return k == store.KindSchedule })
	err = d.View(context.Background(), func(ktx *sealdb.Tx) error {
		var err error
		if want, err = convertParts(ktx); err != nil {
			return err
		}
		others, err = records(ktx, otherKinds)
		return err
	})
	d.Close()
	if err != nil {
		return err
	}
	now, err := records(tx, otherKinds)
	if err != nil {
		return err
	}
	if !sameRecords(now, others, nil) {
		return errors.New("after the move, the records other than scheduled items do not match the copy")
	}
	rows, err := tx.List(store.KindSchedule)
	if err != nil {
		return err
	}
	got := map[string][]byte{}
	for _, r := range rows {
		got[r.ID] = r.Data
	}
	if len(got) != len(want) {
		return out.Errorf("after the move, %d scheduled items, want %d", len(got), len(want))
	}
	for _, w := range want {
		exp := w.raw
		if !w.keep {
			if exp, err = json.Marshal(w.item); err != nil {
				return err
			}
		}
		if !bytes.Equal(got[w.id], exp) {
			return out.Errorf("after the move, scheduled item %s does not match the copy", w.id)
		}
	}
	return nil
}
