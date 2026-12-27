package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/sealrow"
)

const KindSettings = "settings"

func mapStoreErr(err error) error {
	switch {
	case errors.Is(err, sealdb.ErrNewerFormat), errors.Is(err, sealrow.ErrNewerFormat):
		return out.Errf(out.ExitError, "STORE_NEWER", "a newer kongkow made or changed this store; update this one",
			"%s was made by a newer kongkow", Path(StoreFile))
	case errors.Is(err, sealdb.ErrKeyChanged):
		return out.Errf(out.ExitError, "STORE_KEY_CHANGED", "run it again: another kongkow changed the store's key while this one ran",
			"%s: %v", Path(StoreFile), err)
	case errors.Is(err, sealdb.ErrTampered), errors.Is(err, sealdb.ErrWrongKey), errors.Is(err, sealrow.ErrOpen):
		return out.Errf(out.ExitError, "STATE_CORRUPT",
			"the store does not open with this key or was changed outside kongkow; restore the kongkow folder from a backup",
			"%s: %v", Path(StoreFile), err)
	}
	return err
}

// RecordKinds are the record kinds of the store, settings last.
var RecordKinds = []string{KindPost, KindChannel, KindGroup, KindBookmark, KindSchedule, KindSource, KindCalls, KindSettings}

// load reads the record r of kind into m, keyed by name.
func load[T any](m map[string]*T, kind string, r sealdb.Record, name func(*T) string, rec func(*T) *Rec) error {
	v := new(T)
	if err := json.Unmarshal(r.Data, v); err != nil {
		return err
	}
	n := name(v)
	if n == "" {
		return out.Errorf("a %s record without a name: %w", kind, sealdb.ErrTampered)
	}
	if m[n] != nil {
		return dupName(kind, n)
	}
	m[n] = v
	*rec(v) = Rec{ID: r.ID, Version: r.Version}
	return nil
}

func loadSealed(tx *sealdb.Tx) (*State, error) {
	s := &State{Settings: DefaultSettings()}
	s.init()
	put := func(kind string, r sealdb.Record) error {
		switch kind {
		case KindPost:
			return load(s.Posts, kind, r, func(v *Post) string { return v.Name }, func(v *Post) *Rec { return &v.Rec })
		case KindChannel:
			return load(s.Channels, kind, r, func(v *Channel) string { return v.Name }, func(v *Channel) *Rec { return &v.Rec })
		case KindGroup:
			return load(s.Groups, kind, r, func(v *Group) string { return v.Name }, func(v *Group) *Rec { return &v.Rec })
		case KindBookmark:
			return load(s.Bookmarks, kind, r, func(v *Bookmark) string { return v.Name }, func(v *Bookmark) *Rec { return &v.Rec })
		case KindSchedule:
			return load(s.Items, kind, r, func(v *Item) string { return v.ID }, func(v *Item) *Rec { return &v.Rec })
		case KindSource:
			return load(s.Sources, kind, r, func(v *Source) string { return v.Name }, func(v *Source) *Rec { return &v.Rec })
		case KindCalls:
			return load(s.Calls, kind, r, func(v *Calls) string { return v.Credential }, func(v *Calls) *Rec { return &v.Rec })
		}
		return nil
	}
	for _, kind := range RecordKinds[:len(RecordKinds)-1] {
		rows, err := tx.List(kind)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if err := put(kind, r); err != nil {
				return nil, err
			}
		}
	}
	rows, err := tx.List(KindSettings)
	if err != nil {
		return nil, err
	}
	switch len(rows) {
	case 0:
	case 1:
		if err := json.Unmarshal(rows[0].Data, &s.Settings); err != nil {
			return nil, err
		}
		s.settingsRec = Rec{ID: rows[0].ID, Version: rows[0].Version}
	default:
		return nil, out.Errorf("%d settings records: %w", len(rows), sealdb.ErrTampered)
	}
	s.init()
	return s, nil
}

func dupName(kind, name string) error {
	return out.Errorf("two %s records named %s: %w", kind, out.Quote(name), sealdb.ErrTampered)
}

func Load() (*State, error) {
	if err := ensureHome(); err != nil {
		return nil, err
	}
	d, err := DB(false)
	if errors.Is(err, ErrNoStore) {
		s := &State{Settings: DefaultSettings()}
		s.init()
		return s, nil
	}
	if err != nil {
		return nil, mapStoreErr(err)
	}
	var s *State
	err = d.View(context.Background(), func(tx *sealdb.Tx) error {
		var err error
		s, err = loadSealed(tx)
		return err
	})
	if err != nil {
		return nil, mapStoreErr(err)
	}
	return s, nil
}

func updateStore(fn func(*State) error) error {
	if err := ensureHome(); err != nil {
		return err
	}
	d, err := DB(true)
	if err != nil {
		return mapStoreErr(err)
	}
	var s *State
	err = d.Update(context.Background(), func(tx *sealdb.Tx) error {
		var err error
		if s, err = loadSealed(tx); err != nil {
			return err
		}
		before := s.recSnapshot()
		setBefore, err := json.Marshal(&s.Settings)
		if err != nil {
			return err
		}
		if err := fn(s); err != nil {
			return err
		}
		return s.writeSealed(tx, before, setBefore)
	})
	if err != nil {
		var oe *out.Error
		if errors.As(err, &oe) {
			return err
		}
		return mapStoreErr(err)
	}
	return nil
}

func (s *State) writeSealed(tx *sealdb.Tx, before map[string]recSnap, setBefore []byte) error {
	if err := s.bumpRecs(before); err != nil {
		return err
	}
	kept := map[string]bool{}
	for _, r := range s.recs() {
		kept[r.rec.ID] = true
		old, had := before[r.rec.ID]
		b, err := json.Marshal(r.v)
		if err != nil {
			return err
		}
		if had && old.kind == r.kind && old.name == r.name && bytes.Equal(old.body, b) {
			r.rec.Version = old.rec.Version
			continue
		}
		rec, err := tx.Put(r.kind, r.rec.ID, b)
		if err != nil {
			return err
		}
		r.rec.Version = rec.Version
	}
	for id := range before {
		if !kept[id] {
			if err := tx.Delete(id); err != nil && !errors.Is(err, sealdb.ErrNotFound) {
				return err
			}
		}
	}
	b, err := json.Marshal(&s.Settings)
	if err != nil {
		return err
	}
	if s.settingsRec.ID == "" || !bytes.Equal(b, setBefore) {
		rec, err := tx.Put(KindSettings, s.settingsRec.ID, b)
		if err != nil {
			return err
		}
		s.settingsRec = Rec{ID: rec.ID, Version: rec.Version}
	}
	return nil
}
