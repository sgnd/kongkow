package vault

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/sealrow"
	"github.com/sgnd/kongkow/internal/store"
)

// A store made by an older kongkow is brought up to date the first time
// this kongkow opens it, in steps, each in one write step of its own that
// holds the store's write lock from its start to its commit:
//
//   - migrate_hosts.go (kongkow v0.3.0, format 1 to 2) ties each old secret
//     to its host when that is certain;
//   - migrate_tree.go (kongkow v0.4.0, format 2 to 3) moves destinations,
//     secrets, collections and jobs to channels, credentials, groups and
//     scheduled items;
//   - migrate_parts.go (kongkow v1.2.0, format 3 to 4) keeps the sends of
//     every scheduled item as parts, with the handle each send carries.
//
// Before a step changes anything it copies the store through SQLite to a
// temporary file and compares the copy record by record; after its changes
// it reads the store back against the copy. Only then does the copy get its
// kept name, and the step commit. A stop at any point before the commit
// leaves the store as it was, and the next run does the step again. Each
// step raises the format, so the kongkow before it refuses the store.

// migrateFault lets a test stop or change a step after a point. Nil in the
// program.
var migrateFault func(step string, tx *sealdb.Tx) error

func init() { store.Upgrade = upgradeStore }

func upgradeStore(d *sealdb.DB, master []byte) error {
	if store.DryRun {
		return pending(d)
	}
	unbound, err := bindOldSecrets(d, master)
	if err != nil {
		return err
	}
	if err := moveTree(d, master); err != nil {
		return err
	}
	if err := moveParts(d, master); err != nil {
		return err
	}
	if len(unbound) > 0 {
		out.P.Warnf("kongkow now sends each credential only to the host it was added for. It could not be sure of the host of %s, so it sends %s nowhere%s. A person who knows each value adds it again with `kongkow credential token edit NAME --provider telegram`, `kongkow credential token edit NAME --provider mastodon --server https://INSTANCE`, or `kongkow credential password edit NAME --user HANDLE`. `kongkow credential list` and `kongkow doctor` show the credentials tied to no host until then.",
			countOf(len(unbound), "credential"), plural(len(unbound), "it", "them"), listed(unbound))
	}
	return nil
}

// pending stops a dry run on a store that a step would change: the dry run
// changes nothing, and the commands of this kongkow read only an up to date
// store. It says what the first run without --dry-run moves.
func pending(d *sealdb.DB) error {
	var n, items int
	var counts map[string]int
	err := d.View(context.Background(), func(tx *sealdb.Tx) error {
		var err error
		if n, err = tx.Format(); err != nil || n >= sealdb.Format {
			return err
		}
		if n >= 3 {
			rows, err := tx.List(store.KindSchedule)
			items = len(rows)
			return err
		}
		counts, err = oldCounts(tx)
		return err
	})
	if err != nil || n >= sealdb.Format {
		return err
	}
	kept, moves := out.Sayf("%s/%s", backupDir, keptTree), movedCounts(counts)
	if n >= 3 {
		kept, moves = out.Sayf("%s/%s", backupParts, keptTree), out.Sayf("the sends of %s move to parts", countOf(items, "scheduled item"))
	}
	return out.Errf(out.ExitConflict, "MIGRATION_PENDING",
		out.Sayf("run `kongkow doctor` once without --dry-run: it moves the store and keeps the old one in %s in the data folder", kept),
		"this store was made by an older kongkow; the first command without --dry-run moves it to this version (%s), so a dry run cannot show its result",
		moves)
}

// copyError is a failure to write the kept copy of the store: the disk is
// full, or kongkow may not write in the data folder, or something else
// holds the copy's name.
type copyError struct{ err error }

func (e *copyError) Error() string { return e.err.Error() }
func (e *copyError) Unwrap() error { return e.err }

// writeFailed is what a step that could not write its copy says.
func writeFailed(doing out.Said, ce *copyError, temp string) error {
	return out.Errf(out.ExitError, "WRITE_FAILED",
		out.Sayf("free disk space, and check that you may write in %s; if %s is a folder, remove or rename it; then run kongkow again", store.Home(), inHome(temp)),
		"kongkow could not %s, and changed nothing: it could not write its copy of the store: %v", doing, ce.err)
}

// inHome is path, a file kongkow made in the data folder, named from
// there with forward slashes. Every part of that name is kongkow's own, so
// it is bare (see out.Show) and a notice shows it whole, where the full
// path, with a space or a backslash in it, would be quoted and cut.
func inHome(path string) string {
	rel, err := filepath.Rel(store.Home(), path)
	if err != nil || !filepath.IsLocal(rel) {
		return path
	}
	return filepath.ToSlash(rel)
}

// dropCopies removes, when *err is set, the copy a step was making at tmp
// and the kept copy it placed: the store was not changed, so neither is
// needed. A step defers it inside its write step, so it runs under the
// store's write lock: a run that never got the lock (another kongkow held
// it, maybe while making a copy of the same name) removes nothing.
func dropCopies(err *error, tmp string, kept *string, placed *bool) {
	if *err == nil {
		return
	}
	os.Remove(tmp)
	if *placed {
		os.Remove(*kept)
	}
}

func fault(step string, tx *sealdb.Tx) error {
	if migrateFault == nil {
		return nil
	}
	return migrateFault(step, tx)
}

func countOf(n int, singular out.Said) out.Said {
	return out.Sayf("%d %s", n, plural(n, singular, singular+"s"))
}

func plural(n int, one, many out.Said) out.Said {
	if n == 1 {
		return one
	}
	return many
}

// listed is ": a, b, c" for names, "" for none.
func listed(names []string) out.Said {
	if len(names) == 0 {
		return ""
	}
	safe := make([]out.Said, len(names))
	for i, n := range names {
		safe[i] = store.ShowName(n)
	}
	return out.Sayf(": %s", out.Join(safe, ", "))
}

// keepCopy copies the store to path while tx holds the write lock and
// before tx changes anything, so the copy is the store as last committed,
// and proves the copy opens and holds every record of kinds the store holds.
func keepCopy(tx *sealdb.Tx, master []byte, path string, kinds []string, after string) error {
	if err := tx.CopyTo(path); err != nil {
		return &copyError{err}
	}
	err := fault(after, tx)
	if err == nil {
		var live, cp map[string]sealdb.Record
		if live, err = records(tx, kinds); err == nil {
			cp, err = fileRecords(path, master, kinds)
		}
		if err == nil && !sameRecords(live, cp, nil) {
			err = errors.New("the copy of the store does not match the store")
		}
	}
	if err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

// placeKept gives the whole copy tmp the name want. When a file under that
// name is the same copy (an earlier run stopped after this point and
// before its commit), tmp is dropped and that file is kept; another file
// under that name is left alone and the copy takes the next free name
// (-2, -3 and so on). placed says whether the kept file is this run's.
func placeKept(tmp, want string) (kept string, placed bool, err error) {
	ext := filepath.Ext(want)
	base := strings.TrimSuffix(want, ext)
	b, err := os.ReadFile(tmp)
	if err != nil {
		return "", false, err
	}
	for i := 1; i <= 100; i++ {
		path := want
		if i > 1 {
			path = base + "-" + strconv.Itoa(i) + ext
		}
		old, err := os.ReadFile(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if err := placeFile(tmp, path); err != nil {
				return "", false, err
			}
			return path, true, nil
		case err != nil:
			return "", false, err
		case bytes.Equal(old, b):
			return path, false, os.Remove(tmp)
		}
	}
	return "", false, out.Errorf("%s and 99 numbered names after it already exist", want)
}

func openFile(path string, master []byte) (*sealdb.DB, error) {
	k, err := sealrow.NewKey(master)
	if err != nil {
		return nil, err
	}
	return sealdb.Open(context.Background(), path, k)
}

// records is every record of kinds, by ID.
func records(tx *sealdb.Tx, kinds []string) (map[string]sealdb.Record, error) {
	all := map[string]sealdb.Record{}
	for _, kind := range kinds {
		rows, err := tx.List(kind)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			all[r.ID] = r
		}
	}
	return all, nil
}

func fileRecords(path string, master []byte, kinds []string) (map[string]sealdb.Record, error) {
	d, err := openFile(path, master)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	var all map[string]sealdb.Record
	err = d.View(context.Background(), func(tx *sealdb.Tx) error {
		var err error
		all, err = records(tx, kinds)
		return err
	})
	return all, err
}

// sameRecords says whether a and b hold the same records, leaving out
// those skip names.
func sameRecords(a, b map[string]sealdb.Record, skip func(sealdb.Record) bool) bool {
	keep := func(m map[string]sealdb.Record) map[string]sealdb.Record {
		out := maps.Clone(m)
		if skip != nil {
			maps.DeleteFunc(out, func(_ string, r sealdb.Record) bool { return skip(r) })
		}
		return out
	}
	return maps.EqualFunc(keep(a), keep(b), func(x, y sealdb.Record) bool {
		return x.Type == y.Type && x.Version == y.Version && bytes.Equal(x.Data, y.Data)
	})
}
