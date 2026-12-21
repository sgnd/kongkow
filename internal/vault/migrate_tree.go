package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/store"
)

// The step of kongkow v0.4.0 (format 2 to 3). It moves the records of
// kongkow v0.3.0 to those of this kongkow, each to its new kind:
//
//   - a destination becomes a channel: its kind is the provider, and its
//     target the chat (telegram), the server (mastodon) or the folder
//     (file); a Bluesky destination's target, the handle, becomes the user
//     of its credential;
//   - a secret becomes a credential, with the same sealed value and the
//     same provider and host it was tied to (a secret tied to no host stays
//     tied to none). Its kind is the one its provider logs in with; a
//     secret tied to no host takes the kind of the channels that name it,
//     a token when they need none or several;
//   - a collection becomes a group that holds the posts that named it;
//   - a job becomes a scheduled item held by this computer.
//
// Posts, bookmarks and settings keep their kind. The step keeps the store
// as it was in backupDir, which kongkow never reads and never removes.

// backupDir is the folder in the data folder that keeps the store as it
// was before this step.
const backupDir = "backup-before-v0-4-0"

// keptTree is the store as it was, in backupDir.
const keptTree = "store.db"

// v3Destination is a destination as kongkow v0.3.0 kept it.
type v3Destination struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Target    string    `json:"target,omitempty"`
	SecretRef string    `json:"secret_ref,omitempty"`
	Protected bool      `json:"protected,omitempty"`
	Slots     []string  `json:"slots,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	Notes     string    `json:"notes,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// v3RefName is the secret name in a reference "secret:NAME".
func v3RefName(ref string) (string, bool) {
	if len(ref) <= len("secret:") || ref[:len("secret:")] != "secret:" {
		return "", false
	}
	return ref[len("secret:"):], true
}

// v3Post is a post as kongkow v0.3.0 kept it: with the collection it
// belonged to.
type v3Post struct {
	store.Post
	Collection string `json:"collection,omitempty"`
}

// v3CollectionRecord is a collection as kongkow v0.3.0 kept it.
type v3CollectionRecord struct {
	Name      string    `json:"name"`
	Title     string    `json:"title,omitempty"`
	Notes     string    `json:"notes,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// v3JobRecord is a job as kongkow v0.3.0 kept it.
type v3JobRecord struct {
	ID        string    `json:"id"`
	Post      string    `json:"post"`
	Dest      string    `json:"dest"`
	At        time.Time `json:"at"`
	Status    string    `json:"status"`
	Result    string    `json:"result,omitempty"`
	URL       string    `json:"url,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// moved is the store of this kongkow that the step makes from a v0.3.0
// store, record by record.
type moved struct {
	channels    []store.Channel
	credentials []sealedEntry
	groups      []store.Group
	posts       []postRow
	items       []store.Item
	settings    *settingsRow

	// noUser are the passwords the step could give no user name: no
	// Bluesky destination named them, or several with different handles.
	noUser []string
}

type postRow struct {
	id   string
	post store.Post
}

type settingsRow struct {
	id       string
	settings store.Settings
}

// oldCounts is how many records of each moved kind a v0.3.0 store holds.
func oldCounts(tx *sealdb.Tx) (map[string]int, error) {
	counts := map[string]int{}
	for _, kind := range []string{v3Dest, v3Secret, v3Collection, v3Job} {
		rows, err := tx.List(kind)
		if err != nil {
			return nil, err
		}
		counts[kind] = len(rows)
	}
	return counts, nil
}

// movedCounts says how many records become what.
func movedCounts(c map[string]int) out.Said {
	return out.Sayf("%s, %s, %s and %s",
		countOf(c[v3Dest], "channel"), countOf(c[v3Secret], "credential"), countOf(c[v3Collection], "group"), countOf(c[v3Job], "scheduled item"))
}

// moveTree is the step.
func moveTree(d *sealdb.DB, master []byte) error {
	var counts map[string]int
	var noUser []string
	kept, placed, ran := "", false, false
	tmp := store.Path(backupDir, keptTree+".new")
	err := d.Update(context.Background(), func(tx *sealdb.Tx) (err error) {
		defer dropCopies(&err, tmp, &kept, &placed)
		// under the write lock: another kongkow may have done it
		if n, err := tx.Format(); err != nil || n >= 3 {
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
		// a kongkow v0.3.0 scheduler holds none of this kongkow's locks:
		// the item it sends shows it
		if n, err := v3Sending(tx, time.Now()); err != nil || n > 0 {
			if err != nil {
				return err
			}
			return out.Errf(out.ExitConflict, "SCHEDULER_RUNNING",
				"stop the scheduler of kongkow v0.3.0 (its post status --run --every loop, or the service that runs it), then run the command again",
				"a scheduler of kongkow v0.3.0 is sending %s on this data folder, and kongkow moves the store only while none does",
				countOf(n, "scheduled item"))
		}
		if counts, err = oldCounts(tx); err != nil {
			return err
		}
		// a copy cut off by an earlier run that stopped
		if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
			return &copyError{err}
		}
		if err := os.MkdirAll(store.Path(backupDir), 0o700); err != nil {
			return &copyError{err}
		}
		if err := keepCopy(tx, master, tmp, v3Kinds, "tree-copied"); err != nil {
			return err
		}
		m, err := convert(tx)
		if err != nil {
			return err
		}
		noUser = m.noUser
		if err := write(tx, m); err != nil {
			return err
		}
		if err := fault("tree-moved", tx); err != nil {
			return err
		}
		if err := readBackTree(tx, tmp, master); err != nil {
			return err
		}
		if kept, placed, err = placeKept(tmp, store.Path(backupDir, keptTree)); err != nil {
			return &copyError{err}
		}
		if err := fault("tree-placed", tx); err != nil {
			return err
		}
		if err := tx.RaiseFormat(3); err != nil {
			return err
		}
		entry, err := json.Marshal(map[string]any{
			"ts": time.Now().UTC().Format(time.RFC3339Nano), "command": "store move v0.4.0", "ok": true, "actor": "kongkow",
			"channels": counts[v3Dest], "credentials": counts[v3Secret], "groups": counts[v3Collection], "scheduled_items": counts[v3Job],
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
	if !ran {
		return nil
	}
	out.P.Warnf("kongkow moved this store to v0.4.0: %s. The store as it was is kept in %s in the data folder (`kongkow config show` names it); kongkow never reads it, and you remove it once this version works for you.",
		movedCounts(counts), inHome(kept))
	if len(noUser) > 0 {
		out.P.Warnf("%s %s no user name: no Bluesky channel named %s, or several with different handles%s. A person sets the handle with `kongkow credential password edit NAME --user HANDLE`, which asks for the app password again.",
			countOf(len(noUser), "password"), plural(len(noUser), "has", "have"), plural(len(noUser), "it", "them"), listed(noUser))
	}
	return nil
}

// v3StaleAfter is how long kongkow v0.3.0 lets a job stay running before
// its doctor calls it stuck: a job claimed later than that is being sent.
const v3StaleAfter = 10 * time.Minute

// v3Sending is the number of jobs a v0.3.0 scheduler claimed less than
// v3StaleAfter before now.
func v3Sending(tx *sealdb.Tx, now time.Time) (int, error) {
	jobs, err := listAs[v3JobRecord](tx, v3Job)
	n := 0
	for _, j := range jobs {
		if j.v.Status == "running" && now.Sub(j.v.UpdatedAt) < v3StaleAfter {
			n++
		}
	}
	return n, err
}

// convert reads the records of a v0.3.0 store and makes those of this
// kongkow from them. It changes nothing.
func convert(tx *sealdb.Tx) (*moved, error) {
	m := &moved{}
	dests, err := listAs[v3Destination](tx, v3Dest)
	if err != nil {
		return nil, err
	}
	// what the destinations that name each secret need from it
	kinds, handles := map[string]map[string]bool{}, map[string]map[string]bool{}
	for _, d := range dests {
		c := store.Channel{
			Name: d.v.Name, Provider: d.v.Kind, Protected: d.v.Protected, Slots: d.v.Slots,
			Tags: d.v.Tags, Notes: d.v.Notes, CreatedAt: d.v.CreatedAt, UpdatedAt: d.v.UpdatedAt,
		}
		switch d.v.Kind {
		case store.Telegram:
			c.Chat = d.v.Target
		case store.Mastodon:
			c.Server = d.v.Target
		case store.File:
			c.Dir = d.v.Target
		}
		if name, ok := v3RefName(d.v.SecretRef); ok && d.v.Kind != store.File {
			c.Credential = Ref(name)
			if kinds[name] == nil {
				kinds[name], handles[name] = map[string]bool{}, map[string]bool{}
			}
			kinds[name][KindFor(d.v.Kind)] = true
			if d.v.Kind == store.Bluesky {
				handles[name][d.v.Target] = true
			}
		}
		m.channels = append(m.channels, c)
	}
	secrets, err := v3Secrets(tx)
	if err != nil {
		return nil, err
	}
	for name, e := range secrets {
		n := sealedEntry{Name: name, Nonce: e.Nonce, Data: e.Data, UpdatedAt: e.UpdatedAt, Provider: e.Kind, Host: e.Host}
		switch {
		case e.Kind != "":
			n.Kind = KindFor(e.Kind)
		case len(kinds[name]) == 1:
			for k := range kinds[name] {
				n.Kind = k
			}
		default:
			n.Kind = Token
		}
		if n.Kind == Password {
			if len(handles[name]) == 1 {
				for h := range handles[name] {
					n.User = h
				}
			} else {
				m.noUser = append(m.noUser, name)
			}
		}
		m.credentials = append(m.credentials, n)
	}
	slices.SortFunc(m.credentials, func(a, b sealedEntry) int { return compare(a.Name, b.Name) })
	slices.Sort(m.noUser)
	posts, err := listAs[v3Post](tx, store.KindPost)
	if err != nil {
		return nil, err
	}
	members := map[string][]string{}
	for _, p := range posts {
		if p.v.Collection != "" {
			members[p.v.Collection] = append(members[p.v.Collection], p.v.Name)
		}
		m.posts = append(m.posts, postRow{id: p.id, post: p.v.Post})
	}
	cols, err := listAs[v3CollectionRecord](tx, v3Collection)
	if err != nil {
		return nil, err
	}
	for _, c := range cols {
		ps := members[c.v.Name]
		slices.Sort(ps)
		m.groups = append(m.groups, store.Group{
			Name: c.v.Name, Title: c.v.Title, Posts: ps, Notes: c.v.Notes, Tags: c.v.Tags,
			CreatedAt: c.v.CreatedAt, UpdatedAt: c.v.UpdatedAt,
		})
	}
	jobs, err := listAs[v3JobRecord](tx, v3Job)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		m.items = append(m.items, store.Item{
			ID: j.v.ID, Post: j.v.Post, Channel: j.v.Dest, At: j.v.At, Status: j.v.Status, HeldBy: store.HeldLocal,
			Result: j.v.Result, URL: j.v.URL, CreatedAt: j.v.CreatedAt, UpdatedAt: j.v.UpdatedAt,
		})
	}
	rows, err := tx.List(store.KindSettings)
	if err != nil {
		return nil, err
	}
	if len(rows) == 1 {
		s := store.DefaultSettings()
		if err := json.Unmarshal(rows[0].Data, &s); err != nil {
			return nil, err
		}
		m.settings = &settingsRow{id: rows[0].ID, settings: s}
	}
	return m, nil
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

type rowOf[T any] struct {
	id string
	v  T
}

// listAs reads every record of kind as T, oldest change first.
func listAs[T any](tx *sealdb.Tx, kind string) ([]rowOf[T], error) {
	rows, err := tx.List(kind)
	if err != nil {
		return nil, err
	}
	vs := make([]rowOf[T], 0, len(rows))
	for _, r := range rows {
		var v T
		if err := json.Unmarshal(r.Data, &v); err != nil {
			return nil, out.Errorf("a %s record: %w", kind, err)
		}
		vs = append(vs, rowOf[T]{r.ID, v})
	}
	return vs, nil
}

// write puts the records of m in the store and removes the old ones of the
// kinds that moved.
func write(tx *sealdb.Tx, m *moved) error {
	put := func(kind, id string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = tx.Put(kind, id, b)
		return err
	}
	for _, kind := range []string{v3Dest, v3Secret, v3Collection, v3Job} {
		rows, err := tx.List(kind)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := tx.Delete(r.ID); err != nil {
				return err
			}
		}
	}
	for _, c := range m.channels {
		if err := put(store.KindChannel, "", c); err != nil {
			return err
		}
	}
	for _, e := range m.credentials {
		if err := put(credentialType, "", e); err != nil {
			return err
		}
	}
	for _, g := range m.groups {
		if err := put(store.KindGroup, "", g); err != nil {
			return err
		}
	}
	for _, it := range m.items {
		if err := put(store.KindSchedule, "", it); err != nil {
			return err
		}
	}
	for _, p := range m.posts {
		if err := put(store.KindPost, p.id, p.post); err != nil {
			return err
		}
	}
	if m.settings != nil {
		return put(store.KindSettings, m.settings.id, m.settings.settings)
	}
	return nil
}

// readBackTree proves that the store holds, record for record, what the
// step makes from the copy kept: every record arrived, none is left of a
// kind that moved, and the bookmarks are the same records.
func readBackTree(tx *sealdb.Tx, kept string, master []byte) error {
	d, err := openFile(kept, master)
	if err != nil {
		return err
	}
	var want *moved
	var oldBookmarks map[string]sealdb.Record
	err = d.View(context.Background(), func(ktx *sealdb.Tx) error {
		var err error
		if want, err = convert(ktx); err != nil {
			return err
		}
		oldBookmarks, err = records(ktx, []string{store.KindBookmark})
		return err
	})
	d.Close()
	if err != nil {
		return err
	}
	left, err := oldCounts(tx)
	if err != nil {
		return err
	}
	for kind, n := range left {
		if n != 0 {
			return out.Errorf("after the move, %d %s records are left", n, kind)
		}
	}
	bookmarks, err := records(tx, []string{store.KindBookmark})
	if err != nil {
		return err
	}
	if !sameRecords(bookmarks, oldBookmarks, nil) {
		return errors.New("after the move, the bookmarks do not match the copy")
	}
	checks := []struct {
		kind string
		want []any
	}{
		{store.KindChannel, anys(want.channels)},
		{credentialType, anys(want.credentials)},
		{store.KindGroup, anys(want.groups)},
		{store.KindSchedule, anys(want.items)},
	}
	posts := make([]any, len(want.posts))
	for i, p := range want.posts {
		posts[i] = p.post
	}
	checks = append(checks, struct {
		kind string
		want []any
	}{store.KindPost, posts})
	if want.settings != nil {
		checks = append(checks, struct {
			kind string
			want []any
		}{store.KindSettings, []any{want.settings.settings}})
	}
	for _, c := range checks {
		if err := sameJSON(tx, c.kind, c.want); err != nil {
			return err
		}
	}
	return nil
}

func anys[T any](vs []T) []any {
	as := make([]any, len(vs))
	for i, v := range vs {
		as[i] = v
	}
	return as
}

// sameJSON says whether the records of kind in the store are, as JSON,
// exactly the values want, in any order.
func sameJSON(tx *sealdb.Tx, kind string, want []any) error {
	rows, err := tx.List(kind)
	if err != nil {
		return err
	}
	var got, exp [][]byte
	for _, r := range rows {
		got = append(got, r.Data)
	}
	for _, v := range want {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		exp = append(exp, b)
	}
	slices.SortFunc(got, bytes.Compare)
	slices.SortFunc(exp, bytes.Compare)
	if !slices.EqualFunc(got, exp, bytes.Equal) {
		return out.Errorf("after the move, the %s records do not match the copy (%d, want %d)", kind, len(got), len(want))
	}
	return nil
}
