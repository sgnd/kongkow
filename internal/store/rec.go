package store

// Rec is the sealed-store identity of an inventory item.
type Rec struct {
	ID      string
	Version uint64
}

type recSnap struct {
	kind string
	name string
	rec  Rec
	body []byte
}

type recRef struct {
	kind string
	name string
	rec  *Rec
	v    any
}

func (s *State) recs() []recRef {
	out := make([]recRef, 0, len(s.Posts)+len(s.Channels)+len(s.Groups)+len(s.Bookmarks)+len(s.Items)+len(s.Sources)+len(s.Calls))
	for _, p := range s.Posts {
		out = append(out, recRef{KindPost, p.Name, &p.Rec, p})
	}
	for _, c := range s.Channels {
		out = append(out, recRef{KindChannel, c.Name, &c.Rec, c})
	}
	for _, g := range s.Groups {
		out = append(out, recRef{KindGroup, g.Name, &g.Rec, g})
	}
	for _, b := range s.Bookmarks {
		out = append(out, recRef{KindBookmark, b.Name, &b.Rec, b})
	}
	for _, it := range s.Items {
		out = append(out, recRef{KindSchedule, it.ID, &it.Rec, it})
	}
	for _, v := range s.Sources {
		out = append(out, recRef{KindSource, v.Name, &v.Rec, v})
	}
	for _, v := range s.Calls {
		out = append(out, recRef{KindCalls, v.Credential, &v.Rec, v})
	}
	return out
}

func (s *State) recSnapshot() map[string]recSnap {
	m := map[string]recSnap{}
	for _, r := range s.recs() {
		if r.rec.ID == "" {
			continue
		}
		b, _ := jsonMarshal(r.v)
		m[r.rec.ID] = recSnap{kind: r.kind, name: r.name, rec: *r.rec, body: b}
	}
	return m
}

func (s *State) bumpRecs(before map[string]recSnap) error {
	for _, r := range s.recs() {
		if r.rec.ID == "" {
			id, err := newID()
			if err != nil {
				return err
			}
			r.rec.ID = id
		}
	}
	return nil
}
