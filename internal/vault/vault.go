// Package vault keeps credentials: values encrypted with AES-256-GCM, each
// bound to its name. The key is derived with scrypt from $KONGKOW_VAULT_PASS
// when set, otherwise from the sealed store's key (key file beside the store).
//
// A credential has a kind (token, or password with a user name) and is tied
// to the one provider and host it was added for; ResolveFor gives it out for
// that provider and host only. A credential that is tied to no host (stored
// by kongkow v0.2.0 or older, and not bound by the upgrade in
// migrate_hosts.go) is given out for none.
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

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// The kinds of credential.
const (
	Token    = "token"    // one value
	Password = "password" // a user name and a value
)

// Kinds are the kinds of credential, in the order help lists them.
var Kinds = []string{Token, Password}

// KindFor is the kind of credential a channel of provider logs in with, ""
// for a provider that needs none.
func KindFor(provider string) string {
	switch provider {
	case store.Telegram, store.Mastodon, store.Threads, store.LinkedIn, store.Facebook, store.Instagram:
		return Token
	case store.Bluesky:
		return Password
	}
	return ""
}

type file struct {
	Entries map[string]*entry
}

var PassphraseN = 1 << 17

type entry struct {
	Nonce     []byte
	Data      []byte
	UpdatedAt time.Time
	Kind      string    // token | password
	User      string    // password: the user name
	Provider  string    // the provider it is for; "" when tied to no host
	Host      string    // the host it is sent to, as dest.CredentialHost names it
	ExpiresAt time.Time // when the network says the value stops working; zero when unknown
	id        string
}

// Info is a credential without its value.
type Info struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	User      string    `json:"user,omitempty"`
	Provider  string    `json:"provider,omitempty"`
	Host      string    `json:"host,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

// Credential is what a channel logs in with.
type Credential = dest.Login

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

// Set stores a credential under name: value, of kind (with user for a
// password), for channels of provider that send it to host. Setting a name
// again replaces its value, its user and its host.
func Set(name, value, kind, user, provider, host string) error {
	return SetExpiring(name, value, kind, user, provider, host, time.Time{})
}

// SetExpiring is Set for a value the network says stops working at
// expires (zero: unknown).
func SetExpiring(name, value, kind, user, provider, host string, expires time.Time) error {
	if provider == "" || host == "" {
		return errors.New("vault: a credential needs the provider and host it is for")
	}
	if kind != KindFor(provider) {
		return out.Errorf("vault: a %s channel logs in with a %s, not a %s", provider, KindFor(provider), kind)
	}
	if (kind == Password) != (user != "") {
		return errors.New("vault: a password has a user name, a token has none")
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
		f.Entries[name] = &entry{Nonce: nonce, Data: a.Seal(nil, nonce, []byte(value), []byte(name)), UpdatedAt: time.Now().UTC(),
			Kind: kind, User: user, Provider: provider, Host: host, ExpiresAt: expires.UTC()}
		return nil
	})
}

// Refresh replaces the value of the credential name with one the network
// gave in exchange for it, in one write, and keeps nothing of the old
// value. The credential must still be the one that was read: the same
// provider and host, and the same value: read is the UpdatedAt the old
// value was read with, and a credential written since (a person's edit
// during the run) is kept and ErrChanged returned. Its kind and user stay.
func Refresh(name, provider, host, value string, read, expires time.Time) error {
	if value == "" {
		return errors.New("vault: a refreshed value is empty")
	}
	return change(func(f *file) error {
		e, ok := f.Entries[name]
		if !ok {
			return ErrNotFound
		}
		if e.Provider != provider || e.Host != host {
			return notForHost(name, provider, host, e)
		}
		if !e.UpdatedAt.Equal(read) {
			return ErrChanged
		}
		a, err := f.aead()
		if err != nil {
			return err
		}
		nonce := make([]byte, a.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		n := *e
		n.Nonce, n.Data = nonce, a.Seal(nil, nonce, []byte(value), []byte(name))
		n.UpdatedAt, n.ExpiresAt = time.Now().UTC(), expires.UTC()
		f.Entries[name] = &n
		return nil
	})
}

// Rename gives the credential old the name to. Its value is sealed to its
// name, so it is sealed again under to, with its kind, user and host kept.
func Rename(old, to string) error {
	return change(func(f *file) error {
		e, ok := f.Entries[old]
		if !ok {
			return ErrNotFound
		}
		if _, taken := f.Entries[to]; taken {
			return ErrExists
		}
		a, err := f.aead()
		if err != nil {
			return err
		}
		v, err := a.Open(nil, e.Nonce, e.Data, []byte(old))
		if err != nil {
			return out.Errorf("%w %s (wrong KONGKOW_VAULT_PASS or store.key?)", ErrDecrypt, out.Quote(old))
		}
		defer clear(v)
		nonce := make([]byte, a.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		n := *e
		n.Nonce, n.Data, n.id = nonce, a.Seal(nil, nonce, v, []byte(to)), ""
		delete(f.Entries, old)
		f.Entries[to] = &n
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

var (
	ErrNotFound = errors.New("credential not found")
	ErrExists   = errors.New("a credential of that name exists")
	// ErrChanged: the credential was written after its value was read, so
	// a refresh of the old value is not saved over it.
	ErrChanged = errors.New("the credential changed after it was read")
)

var (
	ErrKey     = errors.New("the vault's key cannot be used")
	ErrDecrypt = errors.New("cannot decrypt credential")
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

// List is every credential, without values, by name.
func List() ([]Info, error) {
	f, err := load()
	if err != nil {
		return nil, err
	}
	infos := []Info{}
	for n, e := range f.Entries {
		infos = append(infos, Info{Name: n, Kind: e.Kind, User: e.User, Provider: e.Provider, Host: e.Host, UpdatedAt: e.UpdatedAt, ExpiresAt: e.ExpiresAt})
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos, nil
}

// Get is the credential name without its value.
func Get(name string) (Info, error) {
	list, err := List()
	if err != nil {
		return Info{}, err
	}
	for _, i := range list {
		if i.Name == name {
			return i, nil
		}
	}
	return Info{}, ErrNotFound
}

// refPrefix starts a reference to a credential in a channel, in files and
// in JSON.
const refPrefix = "credential:"

// Ref is the reference to the credential name.
func Ref(name string) string { return refPrefix + name }

// RefName is the credential name in a reference "credential:NAME".
func RefName(ref string) (string, bool) {
	name, ok := strings.CutPrefix(ref, refPrefix)
	return name, ok && name != ""
}

// CheckFor says whether the credential ref names may be sent to host by a
// channel of provider, without reading its value. A credential that is not
// in the vault is ErrNotFound.
func CheckFor(ref, provider, host string) error {
	_, _, _, err := lookupFor(ref, provider, host)
	return err
}

// ResolveFor gives the credential ref names to a channel of provider that
// sends it to host. Every command that sends a credential gets it here, so
// a credential goes to no other host, whatever the channel says. The value
// opened is the entry that was checked, read once.
func ResolveFor(ref, provider, host string) (Credential, error) {
	f, name, e, err := lookupFor(ref, provider, host)
	if err != nil {
		return Credential{}, err
	}
	v, err := f.open(name, e)
	return Credential{User: e.User, Value: v, UpdatedAt: e.UpdatedAt, ExpiresAt: e.ExpiresAt}, err
}

func lookupFor(ref, provider, host string) (*file, string, *entry, error) {
	name, ok := RefName(ref)
	if !ok {
		return nil, "", nil, notForHost(ref, provider, host, nil)
	}
	f, err := load()
	if err != nil {
		return nil, "", nil, err
	}
	e, ok := f.Entries[name]
	if !ok {
		return nil, "", nil, out.Errorf("credential %s: %w", out.Quote(name), ErrNotFound)
	}
	if e.Provider != provider || e.Host != host {
		return nil, "", nil, notForHost(name, provider, host, e)
	}
	if want := KindFor(provider); e.Kind != want {
		return nil, "", nil, KindError(name, e.Kind, provider)
	}
	return f, name, e, nil
}

// KindError is the refusal of a credential of kind for a channel of
// provider, which logs in with another kind.
func KindError(name, kind, provider string) error {
	return out.Errf(out.ExitUsage, "CREDENTIAL_KIND",
		out.Sayf("a %s channel logs in with a %s credential: a person adds one with `kongkow credential %s add NAME`", provider, KindFor(provider), KindFor(provider)),
		"credential %s is a %s, and a %s channel needs a %s", store.ShowName(name), kind, provider, KindFor(provider))
}

// addCommand is the command, with placeholders, that adds a credential for
// a channel of provider.
func addCommand(provider string) out.Said {
	switch provider {
	case store.Telegram:
		return "`kongkow credential token add NAME --provider telegram`"
	case store.Mastodon:
		return "`kongkow credential token add NAME --provider mastodon --server https://YOUR-INSTANCE`"
	case store.Threads:
		return "`kongkow credential token add NAME --provider threads --exchange`"
	case store.LinkedIn:
		return "`kongkow credential token add NAME --provider linkedin`"
	case store.Facebook:
		return "`kongkow credential token add NAME --provider facebook --exchange --page PAGE_ID`"
	case store.Instagram:
		return "`kongkow credential token add NAME --provider instagram`"
	case store.Bluesky:
		return "`kongkow credential password add NAME --user HANDLE`"
	}
	return "`kongkow credential KIND add NAME`"
}

// editCommand is the command, with placeholders, that ties a credential of
// the kind a channel of provider needs to that channel's host.
func editCommand(provider string) out.Said {
	switch provider {
	case store.Telegram:
		return "`kongkow credential token edit NAME --provider telegram`"
	case store.Mastodon:
		return "`kongkow credential token edit NAME --provider mastodon --server https://INSTANCE`"
	case store.Threads:
		return "`kongkow credential token edit NAME --provider threads --exchange`"
	case store.LinkedIn:
		return "`kongkow credential token edit NAME --provider linkedin`"
	case store.Facebook:
		return "`kongkow credential token edit NAME --provider facebook --exchange --page PAGE_ID`"
	case store.Instagram:
		return "`kongkow credential token edit NAME --provider instagram`"
	case store.Bluesky:
		return "`kongkow credential password edit NAME --user HANDLE`"
	}
	return "`kongkow credential KIND edit NAME`"
}

// notForHost is the refusal to send a credential to host. No flag lets it
// through: a person who knows the value adds it for that host.
//
// A channel may have been added by someone else, so no command in the
// refusal is built from its fields or from the credential's name: a command
// holds placeholders the person fills from what they know, and the prose
// names the credential and the host the channel sends to, through out.Show,
// so that no stored text reads as a command.
func notForHost(name, provider, host string, e *entry) error {
	add, check := addCommand(provider), out.Said("")
	if provider == store.Mastodon {
		check = out.Sayf(". This channel sends to %s: if you did not add it, remove it with `kongkow channel mastodon remove NAME`, NAME being the channel's name", out.Quote(host))
	}
	var err *out.Error
	switch {
	case e == nil:
		err = out.Errf(out.ExitPolicy, "CREDENTIAL_NOT_FOR_HOST",
			"a person adds the value with "+add+" and gives the channel --credential NAME"+check,
			"%s is not a credential of the vault: kongkow sends only vault credentials, each to the host it was added for", out.Quote(name))
	case e.Provider == "" && e.Kind == KindFor(provider):
		err = out.Errf(out.ExitPolicy, "CREDENTIAL_NOT_FOR_HOST",
			out.Sayf("a person who knows the value adds it again with %s, NAME being the credential's name %s; the command asks for the value%s", editCommand(provider), out.Quote(name), check),
			"credential %s is not tied to a host, so kongkow sends it nowhere", out.Quote(name))
	case e.Provider == "":
		err = out.Errf(out.ExitPolicy, "CREDENTIAL_NOT_FOR_HOST",
			out.Sayf("a %s channel logs in with a %s: a person adds one with %s, which asks for the value, and gives the channel --credential NAME%s", provider, KindFor(provider), add, check),
			"credential %s is a %s tied to no host, so kongkow sends it nowhere", out.Quote(name), e.Kind)
	default:
		err = out.Errf(out.ExitPolicy, "CREDENTIAL_NOT_FOR_HOST",
			"a credential goes only to the host it was added for; a person who knows the value for this host adds it under a name of its own with "+add+" and gives the channel --credential NAME"+check,
			"credential %s was added for %s at %s, and this channel sends to %s at %s", out.Quote(name), store.ShowName(e.Provider), out.Quote(e.Host), store.ShowName(provider), out.Quote(host))
	}
	return err.NoFlag()
}
