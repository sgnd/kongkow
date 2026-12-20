package vault

import (
	"bytes"
	"context"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/sealrow"
	"github.com/sgnd/kongkow/internal/store"
)

// Secrets stored by kongkow v0.2.0 and older are tied to no host. The first
// time this kongkow opens such a store, it ties an old secret to a host
// only when that is certain: the value itself has the shape of one kind's
// credential, that kind sends to one fixed host, and every destination
// that names the secret is of that kind. That holds for a Telegram bot
// token and a Bluesky app password. A destination's own fields are not
// enough, because under v0.2.0 any caller could write them: a Mastodon
// secret, and every other old secret, stays tied to no host, and kongkow
// sends it nowhere until a person sets it again. The run that upgrades the
// store names those secrets once; `secret list` and `doctor` keep showing
// them.
//
// The upgrade runs once, in one write step that holds the store's write
// lock from its start to its commit: a record marks it done, the store's
// format goes up (so kongkow v0.2.0 refuses the store), and nothing is
// bound later. Before it changes anything, the step copies the store
// through SQLite to a temporary file and compares the copy record by
// record; after the bindings it reads the store back against the copy.
// Only then does the copy get its kept name, and the step commit. A stop
// at any point before the commit leaves the store as it was.

// keptStoreName is the store as it was before the upgrade. kongkow never
// reads it again; a person removes it once kongkow works.
const keptStoreName = "store-before-v0.3.0.db"

// keptTemp is the kept copy while it is made: a file under this name was
// cut off and is removed by the next upgrade.
const keptTemp = keptStoreName + ".new"

const upgradeType, upgradeID = "upgrade", "secret-hosts"

// migrateFault lets a test stop or change the upgrade after a step. Nil in
// the program.
var migrateFault func(step string, tx *sealdb.Tx) error

func init() { store.Upgrade = bindOldSecrets }

// recordKinds are the record kinds compared between the store and its copy.
var recordKinds = []string{secretType, store.KindPost, store.KindDest, store.KindCollection, store.KindBookmark, store.KindJob, store.KindSettings}

type binding struct{ kind, host string }

// shapes are the values that prove their kind. Only kinds with one fixed
// host are here. A Telegram bot token is the bot's number, a colon and 35
// letters, digits, '-' or '_'; a Bluesky app password is four groups of
// four lower-case letters or digits. Anything else is not certain.
var shapes = map[string]*regexp.Regexp{
	store.DestTelegram: regexp.MustCompile(`^[0-9]{5,20}:[A-Za-z0-9_-]{35}$`),
	store.DestBluesky:  regexp.MustCompile(`^[a-z0-9]{4}-[a-z0-9]{4}-[a-z0-9]{4}-[a-z0-9]{4}$`),
}

// plan is what the upgrade does: the secrets it ties to a host, and the
// old secrets it leaves tied to none, by name.
type plan struct {
	bind    map[string]binding
	unbound []string
}

// previews holds, for a dry run, the bindings the first real run would
// make, by data folder, so the dry run's checks see the store as that run
// leaves it.
var (
	previewMu sync.Mutex
	previews  = map[string]map[string]binding{}
)

func bindOldSecrets(d *sealdb.DB, master []byte) error {
	ctx := context.Background()
	done := false
	var p plan
	err := d.View(ctx, func(tx *sealdb.Tx) error {
		var err error
		if done, err = upgraded(tx); err != nil || done || !store.DryRun {
			return err
		}
		p, err = planUpgrade(tx, master)
		return err
	})
	if err != nil || done {
		return err
	}
	if store.DryRun {
		previewMu.Lock()
		previews[store.Home()] = p.bind
		previewMu.Unlock()
		if len(p.bind)+len(p.unbound) == 0 {
			return nil
		}
		out.P.Warnf("the first run without --dry-run ties %s to %s and leaves %s tied to no host%s; this dry run checks as if it had",
			countOf(len(p.bind), "secret"), plural(len(p.bind), "its host", "their hosts"), countOf(len(p.unbound), "secret"), listed(p.unbound))
		return nil
	}
	kept, placed := "", false
	err = d.Update(ctx, func(tx *sealdb.Tx) error {
		// again under the write lock: another kongkow may have done it
		if done, err := upgraded(tx); err != nil || done {
			return err
		}
		// a copy cut off by an earlier run that stopped
		if err := os.Remove(store.Path(keptTemp)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return &copyError{err}
		}
		f, err := loadSealedTx(tx)
		if err != nil {
			return err
		}
		if p, err = planFor(tx, f, master); err != nil {
			return err
		}
		if len(p.bind) > 0 {
			tmp, err := keepCopy(tx, master)
			if err != nil {
				return err
			}
			if err := bind(tx, f, p.bind); err != nil {
				return err
			}
			if err := fault("bound", tx); err != nil {
				return err
			}
			if err := readBack(tx, tmp, master, p.bind); err != nil {
				return err
			}
			if kept, placed, err = placeKept(tmp); err != nil {
				return &copyError{err}
			}
			if err := fault("placed", tx); err != nil {
				return err
			}
		}
		if err := tx.RaiseFormat(); err != nil {
			return err
		}
		_, err = tx.Put(upgradeType, upgradeID, []byte("done"))
		return err
	})
	if err != nil {
		// the store was not changed, so a copy made by this run is not needed
		os.Remove(store.Path(keptTemp))
		if placed {
			os.Remove(kept)
		}
		var ce *copyError
		if errors.As(err, &ce) {
			return out.Errf(out.ExitError, "WRITE_FAILED",
				out.Sayf("free disk space, and check that you may write in %s; if %s is a folder, remove or rename it; then run kongkow again", store.Home(), store.Path(keptTemp)),
				"kongkow could not tie the vault's secrets to their hosts, and changed nothing: it could not write its copy of the store: %v", ce.err)
		}
		return out.Errorf("kongkow could not tie the vault's secrets to their hosts, and changed nothing: %w", err)
	}
	if len(p.unbound) > 0 {
		out.P.Warnf("kongkow now sends each secret only to the host it was set for. It could not be sure of the host of %s, so it sends %s nowhere%s. A person who knows each value sets it again with `kongkow secret set NAME --kind telegram`, `--kind bluesky`, or `--kind mastodon --target https://INSTANCE`. `kongkow secret list` and `kongkow doctor` show the secrets tied to no host until then.",
			countOf(len(p.unbound), "secret"), plural(len(p.unbound), "it", "them"), listed(p.unbound))
	}
	return nil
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

// preview is the dry run's bindings for the store in the data folder, nil
// outside a dry run.
func preview() map[string]binding {
	if !store.DryRun {
		return nil
	}
	previewMu.Lock()
	defer previewMu.Unlock()
	return previews[store.Home()]
}

func upgraded(tx *sealdb.Tx) (bool, error) {
	_, err := tx.Get(upgradeID)
	if errors.Is(err, sealdb.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func fault(step string, tx *sealdb.Tx) error {
	if migrateFault == nil {
		return nil
	}
	return migrateFault(step, tx)
}

func planUpgrade(tx *sealdb.Tx, master []byte) (plan, error) {
	f, err := loadSealedTx(tx)
	if err != nil {
		return plan{}, err
	}
	return planFor(tx, f, master)
}

// planFor ties each secret that has no host to the one kind its value
// proves, when every destination that names it is of that kind.
func planFor(tx *sealdb.Tx, f *file, master []byte) (plan, error) {
	rows, err := tx.List(store.KindDest)
	if err != nil {
		return plan{}, err
	}
	kinds := map[string]map[string]bool{}
	for _, r := range rows {
		var d store.Dest
		if err := json.Unmarshal(r.Data, &d); err != nil {
			return plan{}, err
		}
		name, ok := RefName(d.SecretRef)
		if !ok || d.Kind == store.DestFile {
			continue
		}
		if kinds[name] == nil {
			kinds[name] = map[string]bool{}
		}
		kinds[name][d.Kind] = true
	}
	a, err := masterAEAD(master)
	if err != nil {
		return plan{}, err
	}
	p := plan{bind: map[string]binding{}}
	for name, e := range f.Entries {
		if e.Kind != "" {
			continue
		}
		b, ok, err := certain(a, name, e, kinds[name])
		if err != nil {
			return plan{}, err
		}
		if ok {
			p.bind[name] = b
		} else {
			p.unbound = append(p.unbound, name)
		}
	}
	slices.Sort(p.unbound)
	return p, nil
}

// certain says the one kind and host secret name is for, when its value
// proves its kind and kinds, the kinds of the destinations that name it,
// is that kind alone.
func certain(a cipher.AEAD, name string, e *entry, kinds map[string]bool) (binding, bool, error) {
	if len(kinds) != 1 {
		return binding{}, false, nil
	}
	kind := ""
	for k := range kinds {
		kind = k
	}
	shape := shapes[kind]
	if shape == nil {
		return binding{}, false, nil
	}
	v, err := a.Open(nil, e.Nonce, e.Data, []byte(name))
	if err != nil {
		return binding{}, false, out.Errorf("%w %s (wrong KONGKOW_VAULT_PASS or store.key?)", ErrDecrypt, out.Quote(name))
	}
	ok := shape.Match(v)
	clear(v)
	if !ok {
		return binding{}, false, nil
	}
	host, err := dest.SecretHost(&store.Dest{Kind: kind})
	if err != nil {
		return binding{}, false, err
	}
	return binding{kind, host}, true, nil
}

func bind(tx *sealdb.Tx, f *file, plan map[string]binding) error {
	for name, b := range plan {
		e := f.Entries[name]
		e.Kind, e.Host = b.kind, b.host
		data, err := json.Marshal(e.sealed(name))
		if err != nil {
			return err
		}
		if _, err := tx.Put(secretType, e.id, data); err != nil {
			return err
		}
	}
	return nil
}

// copyError is a failure to write the kept copy of the store: the disk is
// full, or kongkow may not write in the data folder, or something else
// holds the copy's name.
type copyError struct{ err error }

func (e *copyError) Error() string { return e.err.Error() }
func (e *copyError) Unwrap() error { return e.err }

// keepCopy copies the store under keptTemp while tx holds the write lock
// and before tx changes anything, so the copy is the store as last
// committed, and proves the copy opens and holds every record the store
// holds.
func keepCopy(tx *sealdb.Tx, master []byte) (string, error) {
	path := store.Path(keptTemp)
	if err := tx.CopyTo(path); err != nil {
		return "", &copyError{err}
	}
	err := fault("copied", tx)
	if err == nil {
		var live, cp map[string]sealdb.Record
		if live, err = records(tx); err == nil {
			cp, err = fileRecords(path, master)
		}
		if err == nil && !sameRecords(live, cp, nil) {
			err = errors.New("the copy of the store does not match the store")
		}
	}
	if err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// placeKept gives the whole copy tmp its kept name. When a file under that
// name is the same copy (an earlier run stopped after this point and
// before its commit), tmp is dropped and that file is kept; another file
// under that name is left alone and the copy takes the next free name
// (-2, -3 and so on). placed says whether the kept file is this run's.
func placeKept(tmp string) (kept string, placed bool, err error) {
	want := store.Path(keptStoreName)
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
			if err := os.Rename(tmp, path); err != nil {
				return "", false, err
			}
			return path, true, syncDir(filepath.Dir(path))
		case err != nil:
			return "", false, err
		case bytes.Equal(old, b):
			return path, false, os.Remove(tmp)
		}
	}
	return "", false, out.Errorf("%s and 99 numbered names after it already exist", want)
}

// readBack proves that, after the bindings, the store holds every entry of
// the copy: the same records, and the same secrets with only the planned
// hosts added.
func readBack(tx *sealdb.Tx, kept string, master []byte, plan map[string]binding) error {
	cp, err := fileRecords(kept, master)
	if err != nil {
		return err
	}
	live, err := records(tx)
	if err != nil {
		return err
	}
	if !sameRecords(live, cp, func(r sealdb.Record) bool { return r.Type == secretType }) {
		return errors.New("after binding, the store's records do not match its copy")
	}
	d, err := openFile(kept, master)
	if err != nil {
		return err
	}
	old, err := entryRows(d)
	d.Close()
	if err != nil {
		return err
	}
	f, err := loadSealedTx(tx)
	if err != nil {
		return err
	}
	if len(f.Entries) != len(old) {
		return out.Errorf("after binding, the store holds %d secrets, its copy %d", len(f.Entries), len(old))
	}
	for name, o := range old {
		n := f.Entries[name]
		want := binding{o.Kind, o.Host}
		if b, ok := plan[name]; ok {
			want = b
		}
		if n == nil || !bytes.Equal(n.Nonce, o.Nonce) || !bytes.Equal(n.Data, o.Data) || !n.UpdatedAt.Equal(o.UpdatedAt) || (binding{n.Kind, n.Host}) != want {
			return out.Errorf("after binding, secret %s does not match its copy", out.Quote(name))
		}
	}
	return nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func openFile(path string, master []byte) (*sealdb.DB, error) {
	k, err := sealrow.NewKey(master)
	if err != nil {
		return nil, err
	}
	return sealdb.Open(context.Background(), path, k)
}

// records is every record of recordKinds, by ID.
func records(tx *sealdb.Tx) (map[string]sealdb.Record, error) {
	all := map[string]sealdb.Record{}
	for _, kind := range recordKinds {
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

func fileRecords(path string, master []byte) (map[string]sealdb.Record, error) {
	d, err := openFile(path, master)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	var all map[string]sealdb.Record
	err = d.View(context.Background(), func(tx *sealdb.Tx) error {
		var err error
		all, err = records(tx)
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

// entryRows is the secrets of an open store, by name.
func entryRows(d *sealdb.DB) (map[string]sealedEntry, error) {
	var f *file
	err := d.View(context.Background(), func(tx *sealdb.Tx) error {
		var err error
		f, err = loadSealedTx(tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	rows := map[string]sealedEntry{}
	for name, e := range f.Entries {
		rows[name] = e.sealed(name)
	}
	return rows, nil
}
