package vault

import (
	"bytes"
	"context"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/store"
)

// The step of kongkow v0.3.0 (format 1 to 2). Secrets stored by kongkow
// v0.2.0 and older are tied to no host. The step ties an old secret to a
// host only when that is certain: the value itself has the shape of one
// kind's credential, that kind sends to one fixed host, and every
// destination that names the secret is of that kind. That holds for a
// Telegram bot token and a Bluesky app password. A destination's own fields
// are not enough, because under v0.2.0 any caller could write them: a
// Mastodon secret, and every other old secret, stays tied to no host, and
// kongkow sends it nowhere until a person adds it again. The step runs
// once: a record marks it done, the format goes up (so kongkow v0.2.0
// refuses the store), and nothing is bound later.
//
// The step reads and writes the records as kongkow v0.2.0 and v0.3.0 kept
// them; migrate_tree.go moves them to the records of this kongkow right
// after.

// keptHosts is the store as it was before this step. kongkow never reads
// it again; a person removes it once kongkow works.
const keptHosts = "store-before-v0.3.0.db"

// keptHostsTemp is the kept copy while it is made: a file under this name
// was cut off and is removed by the next run of the step.
const keptHostsTemp = keptHosts + ".new"

const upgradeType, upgradeID = "upgrade", "secret-hosts"

// The record kinds of a format 1 or 2 store.
const (
	v3Secret     = "secret"
	v3Dest       = "dest"
	v3Collection = "collection"
	v3Job        = "job"
)

// v3Kinds are the record kinds of a format 1 or 2 store, compared between
// the store and its copy.
var v3Kinds = []string{v3Secret, store.KindPost, v3Dest, v3Collection, store.KindBookmark, v3Job, store.KindSettings}

// v3Entry is a secret as kongkow v0.3.0 kept it: Kind is the destination
// kind it is for, "" when tied to no host.
type v3Entry struct {
	Name      string    `json:"name"`
	Nonce     []byte    `json:"nonce"`
	Data      []byte    `json:"data"`
	UpdatedAt time.Time `json:"updated_at"`
	Kind      string    `json:"kind,omitempty"`
	Host      string    `json:"host,omitempty"`

	id string
}

// v3Secrets is the secrets of a format 1 or 2 store, by name.
func v3Secrets(tx *sealdb.Tx) (map[string]*v3Entry, error) {
	rows, err := tx.List(v3Secret)
	if err != nil {
		return nil, err
	}
	es := map[string]*v3Entry{}
	for _, r := range rows {
		e := &v3Entry{id: r.ID}
		if err := json.Unmarshal(r.Data, e); err != nil {
			return nil, err
		}
		if e.Name == "" || es[e.Name] != nil {
			return nil, sealdb.ErrTampered
		}
		es[e.Name] = e
	}
	return es, nil
}

type binding struct{ kind, host string }

// shapes are the values that prove their kind. Only kinds with one fixed
// host are here. A Telegram bot token is the bot's number, a colon and 35
// letters, digits, '-' or '_'; a Bluesky app password is four groups of
// four lower-case letters or digits. Anything else is not certain.
var shapes = map[string]*regexp.Regexp{
	store.Telegram: regexp.MustCompile(`^[0-9]{5,20}:[A-Za-z0-9_-]{35}$`),
	store.Bluesky:  regexp.MustCompile(`^[a-z0-9]{4}-[a-z0-9]{4}-[a-z0-9]{4}-[a-z0-9]{4}$`),
}

// plan is what the step does: the secrets it ties to a host, and the old
// secrets it leaves tied to none, by name.
type plan struct {
	bind    map[string]binding
	unbound []string
}

// bindOldSecrets is the step. It returns the names of the secrets it left
// tied to no host.
func bindOldSecrets(d *sealdb.DB, master []byte) ([]string, error) {
	var p plan
	kept, placed := "", false
	err := d.Update(context.Background(), func(tx *sealdb.Tx) error {
		// under the write lock: another kongkow may have done it
		if done, err := hostsDone(tx); err != nil || done {
			return err
		}
		// a copy cut off by an earlier run that stopped
		if err := os.Remove(store.Path(keptHostsTemp)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return &copyError{err}
		}
		es, err := v3Secrets(tx)
		if err != nil {
			return err
		}
		if p, err = planFor(tx, es, master); err != nil {
			return err
		}
		if len(p.bind) > 0 {
			tmp := store.Path(keptHostsTemp)
			if err := keepCopy(tx, master, tmp, v3Kinds, "copied"); err != nil {
				return err
			}
			if err := bind(tx, es, p.bind); err != nil {
				return err
			}
			if err := fault("bound", tx); err != nil {
				return err
			}
			if err := readBackHosts(tx, tmp, master, p.bind); err != nil {
				return err
			}
			if kept, placed, err = placeKept(tmp, store.Path(keptHosts)); err != nil {
				return &copyError{err}
			}
			if err := fault("placed", tx); err != nil {
				return err
			}
		}
		if err := tx.RaiseFormat(2); err != nil {
			return err
		}
		_, err = tx.Put(upgradeType, upgradeID, []byte("done"))
		return err
	})
	if err != nil {
		// the store was not changed, so a copy made by this run is not needed
		os.Remove(store.Path(keptHostsTemp))
		if placed {
			os.Remove(kept)
		}
		var ce *copyError
		if errors.As(err, &ce) {
			return nil, writeFailed("tie the vault's credentials to their hosts", ce, store.Path(keptHostsTemp))
		}
		return nil, out.Errorf("kongkow could not tie the vault's credentials to their hosts, and changed nothing: %w", err)
	}
	return p.unbound, nil
}

// hostsDone says whether the step ran: its record is there, or the store
// was made by kongkow v0.3.0 or later.
func hostsDone(tx *sealdb.Tx) (bool, error) {
	_, err := tx.Get(upgradeID)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, sealdb.ErrNotFound) {
		return false, err
	}
	n, err := tx.Format()
	return n >= 2, err
}

// planFor ties each secret that has no host to the one kind its value
// proves, when every destination that names it is of that kind.
func planFor(tx *sealdb.Tx, es map[string]*v3Entry, master []byte) (plan, error) {
	rows, err := tx.List(v3Dest)
	if err != nil {
		return plan{}, err
	}
	kinds := map[string]map[string]bool{}
	for _, r := range rows {
		var d v3Destination
		if err := json.Unmarshal(r.Data, &d); err != nil {
			return plan{}, err
		}
		name, ok := v3RefName(d.SecretRef)
		if !ok || d.Kind == store.File {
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
	for name, e := range es {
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
func certain(a cipher.AEAD, name string, e *v3Entry, kinds map[string]bool) (binding, bool, error) {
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
	host, err := dest.CredentialHost(&store.Channel{Provider: kind})
	if err != nil {
		return binding{}, false, err
	}
	return binding{kind, host}, true, nil
}

func bind(tx *sealdb.Tx, es map[string]*v3Entry, plan map[string]binding) error {
	for name, b := range plan {
		e := es[name]
		e.Kind, e.Host = b.kind, b.host
		data, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, err := tx.Put(v3Secret, e.id, data); err != nil {
			return err
		}
	}
	return nil
}

// readBackHosts proves that, after the bindings, the store holds every
// entry of the copy: the same records, and the same secrets with only the
// planned hosts added.
func readBackHosts(tx *sealdb.Tx, kept string, master []byte, plan map[string]binding) error {
	cp, err := fileRecords(kept, master, v3Kinds)
	if err != nil {
		return err
	}
	live, err := records(tx, v3Kinds)
	if err != nil {
		return err
	}
	if !sameRecords(live, cp, func(r sealdb.Record) bool { return r.Type == v3Secret }) {
		return errors.New("after binding, the store's records do not match its copy")
	}
	d, err := openFile(kept, master)
	if err != nil {
		return err
	}
	var old map[string]*v3Entry
	err = d.View(context.Background(), func(tx *sealdb.Tx) error {
		var err error
		old, err = v3Secrets(tx)
		return err
	})
	d.Close()
	if err != nil {
		return err
	}
	now, err := v3Secrets(tx)
	if err != nil {
		return err
	}
	if len(now) != len(old) {
		return out.Errorf("after binding, the store holds %d secrets, its copy %d", len(now), len(old))
	}
	for name, o := range old {
		n := now[name]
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
