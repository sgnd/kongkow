// Package vault stores secrets encrypted with AES-256-GCM, each bound to its
// name. The key is derived with scrypt from $KONGKOW_VAULT_PASS when set,
// otherwise from the sealed store's key (key file beside the store).
//
// Each secret is tied to the one destination kind and host it was set for,
// and ResolveFor gives it out for that kind and host only. A secret that is
// tied to no host (stored by kongkow v0.2.0 or older, and not bound by the
// upgrade in migrate.go) is given out for none.
package vault

import (
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

type file struct {
	Entries map[string]*entry
}

var PassphraseN = 1 << 17

type entry struct {
	Nonce     []byte
	Data      []byte
	UpdatedAt time.Time
	Kind      string // the destination kind the secret is for; "" when tied to no host
	Host      string // the host it is sent to, as dest.SecretHost names it
	id        string
}

type Info struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind,omitempty"`
	Host      string    `json:"host,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

var (
	passMu sync.Mutex
	pass   string
)

func Passphrase() string {
	passMu.Lock()
	defer passMu.Unlock()
	if p, ok := os.LookupEnv("KONGKOW_VAULT_PASS"); ok {
		pass = p
		_ = os.Unsetenv("KONGKOW_VAULT_PASS")
	}
	return pass
}

func TakeUnlockEnv() { Passphrase() }

func load() (*file, error) {
	if err := store.EnsureHome(); err != nil {
		return nil, err
	}
	return loadSealed()
}

func (f *file) aead() (cipher.AEAD, error) { return sealedAEAD() }

const keyLen = 32

func change(fn func(f *file) error) error {
	if store.DryRun {
		return store.ErrDryRun
	}
	return changeSealed(fn)
}

type Strength struct {
	Mode       string `json:"mode"`
	ScryptN    int    `json:"scrypt_n"`
	ShortPass  bool   `json:"short_passphrase,omitempty"`
	OldKDF     bool   `json:"old_kdf,omitempty"`
	NoVaultYet bool   `json:"no_vault_yet,omitempty"`
}

const MinPassphrase = 15

func Check() (Strength, error) { return sealedStrength() }

// Set stores value under name, for destinations of kind that send it to
// host. Setting a name again replaces its value and its host.
func Set(name, value, kind, host string) error {
	if kind == "" || host == "" {
		return errors.New("vault: a secret needs the kind and host it is for")
	}
	return change(func(f *file) error {
		a, err := f.aead()
		if err != nil {
			return err
		}
		if err := f.checkKey(a); err != nil {
			return err
		}
		nonce := make([]byte, a.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		f.Entries[name] = &entry{Nonce: nonce, Data: a.Seal(nil, nonce, []byte(value), []byte(name)), UpdatedAt: time.Now().UTC(), Kind: kind, Host: host}
		return nil
	})
}

func (f *file) checkKey(a cipher.AEAD) error {
	for name, e := range f.Entries {
		if _, err := a.Open(nil, e.Nonce, e.Data, []byte(name)); err != nil {
			return out.Errorf("%w %s (wrong KONGKOW_VAULT_PASS or store.key?): nothing was saved", ErrDecrypt, out.Quote(name))
		}
		return nil
	}
	return nil
}

var ErrNotFound = errors.New("secret not found")

var (
	ErrLocked  = errors.New("the vault is locked with a passphrase; set KONGKOW_VAULT_PASS")
	ErrKey     = errors.New("the vault's key cannot be used")
	ErrDecrypt = errors.New("cannot decrypt secret")
)

// open decrypts entry e of name. The program calls it only through
// ResolveFor, after the host check.
func (f *file) open(name string, e *entry) (string, error) {
	a, err := f.aead()
	if err != nil {
		return "", err
	}
	pt, err := a.Open(nil, e.Nonce, e.Data, []byte(name))
	if err != nil {
		return "", out.Errorf("%w %s (wrong KONGKOW_VAULT_PASS or store.key?)", ErrDecrypt, out.Quote(name))
	}
	return string(pt), nil
}

func Delete(name string) error {
	return change(func(f *file) error {
		if _, ok := f.Entries[name]; !ok {
			return ErrNotFound
		}
		delete(f.Entries, name)
		return nil
	})
}

func List() ([]Info, error) {
	f, err := load()
	if err != nil {
		return nil, err
	}
	infos := []Info{}
	for n, e := range f.Entries {
		infos = append(infos, Info{Name: n, Kind: e.Kind, Host: e.Host, UpdatedAt: e.UpdatedAt})
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos, nil
}

// Has says whether a secret named name is in the vault.
func Has(name string) (bool, error) {
	f, err := load()
	if err != nil {
		return false, err
	}
	_, ok := f.Entries[name]
	return ok, nil
}

// RefName is the secret name in a reference "secret:NAME".
func RefName(ref string) (string, bool) {
	name, ok := strings.CutPrefix(ref, "secret:")
	return name, ok && name != ""
}

// CheckFor says whether the secret ref names may be sent to host by a
// destination of kind, without reading its value. A secret that is not in
// the vault is ErrNotFound.
func CheckFor(ref, kind, host string) error {
	_, _, _, err := lookupFor(ref, kind, host)
	return err
}

// ResolveFor gives the value of the secret ref names to a destination of
// kind that sends it to host. Every command that sends a secret gets it
// here, so a secret goes to no other host, whatever the destination says.
// The value opened is the entry that was checked, read once.
func ResolveFor(ref, kind, host string) (string, error) {
	f, name, e, err := lookupFor(ref, kind, host)
	if err != nil {
		return "", err
	}
	return f.open(name, e)
}

func lookupFor(ref, kind, host string) (*file, string, *entry, error) {
	name, ok := RefName(ref)
	if !ok {
		return nil, "", nil, notForHost(ref, kind, host, nil)
	}
	f, err := load()
	if err != nil {
		return nil, "", nil, err
	}
	e, ok := f.Entries[name]
	if !ok {
		return nil, "", nil, out.Errorf("secret %s: %w", out.Quote(name), ErrNotFound)
	}
	if e.Kind != kind || e.Host != host {
		return nil, "", nil, notForHost(name, kind, host, e)
	}
	return f, name, e, nil
}

// notForHost is the refusal to send a secret to host. No flag lets it
// through: a person who knows the value sets it again for that host.
//
// A destination may have been added by someone else, so no command in the
// refusal is built from its fields or from the secret's name: a command
// holds placeholders the person fills from what they know, and the prose
// names the secret and the host the destination sends to, through
// out.Show, so that no stored text reads as a command.
func notForHost(name, kind, host string, e *entry) error {
	var set, check out.Said = "`kongkow secret set NAME --kind KIND`", ""
	switch kind {
	case store.DestTelegram:
		set = "`kongkow secret set NAME --kind telegram`"
	case store.DestBluesky:
		set = "`kongkow secret set NAME --kind bluesky`"
	case store.DestMastodon:
		set = "`kongkow secret set NAME --kind mastodon --target https://YOUR-INSTANCE`"
		check = out.Sayf(". This destination sends to %s: if you did not add it, remove it with `kongkow dest rm NAME`, NAME being the destination's name", out.Quote(host))
	}
	var err *out.Error
	switch {
	case e == nil:
		err = out.Errf(out.ExitPolicy, "SECRET_NOT_FOR_HOST",
			"a person stores the value with "+set+" and points the destination at secret:NAME"+check,
			"%s is not a secret of the vault: kongkow sends only vault secrets, each to the host it was set for", out.Quote(name))
	case e.Kind == "":
		err = out.Errf(out.ExitPolicy, "SECRET_NOT_FOR_HOST",
			out.Sayf("a person who knows the value sets it again with %s, NAME being the secret's name %s%s", set, out.Quote(name), check),
			"secret %s is not tied to a host, so kongkow sends it nowhere", out.Quote(name))
	default:
		err = out.Errf(out.ExitPolicy, "SECRET_NOT_FOR_HOST",
			"a secret goes only to the host it was set for; a person who knows the value for this host stores it under a name of its own with "+set+" and points the destination at secret:NAME"+check,
			"secret %s was set for %s at %s, and this destination sends to %s at %s", out.Quote(name), store.ShowName(e.Kind), out.Quote(e.Host), store.ShowName(kind), out.Quote(host))
	}
	return err.NoFlag()
}
