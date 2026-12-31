package dest

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// One send, for a single post and for every part of a chain
// (docs/design/idempotent-publish.md, "The send sequence"): the part is
// saved as sending with its handle before it goes out, and with its
// outcome after.

// The proof a network offers after a lost answer.
const (
	// ProofHandle: Kongkow sends with a handle it chose and saved first,
	// and reads by it or repeats it.
	ProofHandle = "handle"
	// ProofLookup: Kongkow reads the account's own posts and matches the
	// text.
	ProofLookup = "lookup"
	// ProofNone: the network offers neither; a person decides.
	ProofNone = "none"
)

// Proofs says which proofs provider p offers: by handle, and by a lookup
// of the account's own posts (Mastodon, Threads and Instagram after their
// handle's window, Facebook always).
func Proofs(p string) (handle, lookup bool) {
	switch p {
	case store.File, store.Bluesky:
		return true, false
	case store.Mastodon, store.Threads, store.Instagram:
		return true, true
	case store.Facebook:
		return false, true
	}
	return false, false
}

// handleWindow is how long after HandleAt the handle of provider p still
// proves something: Mastodon keeps an Idempotency-Key "for up to 1 hour",
// which Kongkow counts as 55 minutes for clock skew and a slow send; a Threads or Instagram container expires after 24 hours. 0: the handle
// never expires (a Bluesky record key, a file path).
func handleWindow(p string) time.Duration {
	switch p {
	case store.Mastodon:
		return mastodonKeyKept
	case store.Threads, store.Instagram:
		return 24 * time.Hour
	}
	return 0
}

// InWindow says whether the handle of part p on provider still holds at
// now. An empty HandleAt counts as past the window: Kongkow never repeats
// a key it cannot date.
func InWindow(provider string, p store.Part, now time.Time) bool {
	if p.HandleAt.IsZero() {
		return false
	}
	w := handleWindow(provider)
	return w == 0 || now.Sub(p.HandleAt) < w
}

// mastodonKeyKept is how long Kongkow counts on a server keeping a key.
const mastodonKeyKept = 55 * time.Minute

// newKey is a Mastodon Idempotency-Key: 128 random bits.
func newKey() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Prepare gives part p of item the handle its next send to d carries, and
// the times of the try. name is the post's name, for a file. A part that
// may be live keeps its handle: a Mastodon part without a key that was
// tried before this field existed takes the key it went out with, the
// item ID and the part number.
func Prepare(d *store.Channel, name string, p *store.Part, item string, now time.Time) error {
	now = now.UTC()
	var err error
	switch d.Provider {
	case store.Bluesky:
		if p.RKey == "" {
			p.RKey, err = newTID()
		}
	case store.Mastodon:
		if p.Status == store.PartWaiting {
			// what a server keeps for a key whose send it refused is not
			// described: a waiting part goes with a new key
			p.Key, p.HandleAt = "", time.Time{}
		}
		if p.Key == "" {
			if p.Status == store.PartUnknown || p.Status == store.PartSending {
				p.Key = item + "-" + strconv.Itoa(p.N)
			} else {
				p.Key, err = newKey()
			}
		}
	case store.File:
		if p.Path == "" {
			p.Path, err = FilePath(d, name, now)
		}
	case store.Threads, store.Instagram:
		// a container past its 24 hours has expired: a new one is made
		if p.Ref != "" && !InWindow(d.Provider, *p, now) {
			p.Ref, p.HandleAt = "", time.Time{}
		}
	}
	if err != nil {
		return err
	}
	if p.FirstTriedAt.IsZero() {
		p.FirstTriedAt = now
	}
	p.TriedAt = now
	if p.HandleAt.IsZero() && (p.RKey != "" || p.Key != "" || p.Path != "") {
		p.HandleAt = now
	}
	return nil
}

// containerUnsaved is the warning of a post whose container could not be
// saved before the post went out.
const containerUnsaved = "posted, but Kongkow could not save the container before the post went out; look at the data folder's disk space and rights"

// keyOnly says whether nothing but p's Mastodon key keeps the next send of
// p from making a second post: the send before had no answer, and the
// check read nothing, as the key was still kept.
func keyOnly(provider string, p store.Part) bool {
	return provider == store.Mastodon && (p.Status == store.PartUnknown || p.Status == store.PartSending) && p.Check == string(AbsentByHandle)
}

// stillLost keeps p unknown after a repeat under the same key failed with
// err: that says nothing of the send before, which may be live. So p does
// not wait for a send with a new key; the next one checks first. A
// slow-down becomes an error that is none, with its time.
func stillLost(p *store.Part, err error) error {
	p.Status, p.Waits, p.WaitUntil = store.PartUnknown, 0, time.Time{}
	s := asSlow(err)
	if s == nil {
		return err
	}
	e := out.Errf(out.ExitRemote, "QUOTA_REACHED", "run the same command again after that time; it checks first",
		"%s asked to slow down until %s; the send before had no answer, so it may be live", s.who, out.Time(s.until, "15:04:05")).Until(s.until)
	p.Error = Redact(out.Plain(e))
	return e
}

// SendOnce sends c to d as part p of item: it gives the part its handle,
// saves it as sending, sends it with send, and saves the outcome. save
// keeps the part as it is; a failed save before the send stops it, so
// nothing goes out that the store does not know of. A Threads or
// Instagram container is saved on the part as soon as it is made. A part
// whose earlier send may be live stays unknown when its repeat fails
// (stillLost).
func SendOnce(d *store.Channel, c Content, p *store.Part, item string, save func() error, send func(Content) (*Result, error)) (*Result, error) {
	lost := keyOnly(d.Provider, *p)
	if err := Prepare(d, c.Name, p, item, chainNow()); err != nil {
		return nil, err
	}
	l := Link{}
	if c.Link != nil {
		l = *c.Link
	}
	l.RKey, l.Key, l.Path = p.RKey, p.Key, p.Path
	c.Link = &l
	var unsaved bool // the last save of the container did not work
	if d.Provider == store.Threads || d.Provider == store.Instagram {
		c.Resume = p.Ref
		c.Prepared = func(ref string) {
			if ref != p.Ref {
				p.Ref, p.HandleAt = ref, time.Time{}
				if ref != "" {
					p.HandleAt = chainNow().UTC()
				}
			}
			// the container is kept for a check or a resend; one that
			// cannot be kept does not stop the send, and the result says so
			unsaved = save() != nil
		}
	}
	p.Status, p.Error = store.PartSending, ""
	if err := save(); err != nil {
		return nil, err
	}
	res, err := send(c)
	if err != nil {
		p.Error = Redact(out.Plain(err))
		p.WaitUntil = time.Time{}
		if s := asSlow(err); s != nil {
			if s.who == "" {
				s.who = networkName(d.Provider)
			}
			s.settle(chainNow(), p.Waits)
			p.Waits++
			s.capped = p.Waits >= WaitsCap
			p.Error = Redact(string(s.reason))
			if !s.capped {
				p.WaitUntil = s.until
			}
		} else {
			p.Waits = 0
		}
		p.Status = partFailure(err)
		if lost {
			err = stillLost(p, err)
		}
		_ = save() // the error is what the caller reports
		return nil, err
	}
	p.Waits, p.WaitUntil = 0, time.Time{}
	p.Status, p.RemoteID, p.CID, p.URL = store.PartSent, res.RemoteID, res.CID, res.URL
	if res.Path != "" {
		p.Path = res.Path
	}
	if unsaved {
		res.Warning = joinWarning(res.Warning, containerUnsaved)
	}
	return res, save()
}
