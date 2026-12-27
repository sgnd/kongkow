package dest

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// Sending a thread chain (docs/design/thread-chains.md, "The chain
// sequence"): one login, then each part in order, each saved as sending
// with its own handle before it goes out and as sent after.

// SaveParts keeps the state of every part. PublishChain stops before the
// next part when it fails, so no part goes out that the store does not
// know of.
type SaveParts func(parts []store.Part) error

// chainNow is the clock of the record keys and the tries; tests change it.
var chainNow = time.Now

// PublishChain sends parts, the texts SplitChain made, to d as a chain:
// part 1 as a post with c's images and link card, each later part as a
// reply to the one before. state holds a part per text, as saved; a part
// already sent is skipped, so a resume goes on from the first that is
// not. again marks the parts a resume sends once more although they may
// be live. key is the item the chain belongs to: with the part number it
// makes the Mastodon Idempotency-Key.
func PublishChain(ctx context.Context, d *store.Channel, c Content, parts []string, state []store.Part, again map[int]bool, key string, save SaveParts, resolve ResolveToken) (*Result, error) {
	if !CanChain(d.Provider) {
		return nil, NoChain(d)
	}
	if len(parts) != len(state) || len(parts) == 0 {
		return nil, out.Errorf("the chain holds %d parts and %d saved states", len(parts), len(state))
	}
	state = slices.Clone(state)
	send, err0 := chainSender(ctx, d, resolve)
	if err0 != nil {
		return nil, err0
	}
	n := len(parts)
	first := true
	var err error
	for i := range parts {
		p := &state[i]
		if p.Status == store.PartSent {
			continue
		}
		if d.Provider == store.Bluesky && p.RKey == "" {
			if p.RKey, err = newTID(); err != nil {
				return nil, err
			}
		}
		link, err := chainLink(d, state, i, key, again[i+1])
		if err != nil {
			return nil, err
		}
		if first && d.Provider == store.Threads {
			link.Replies = n - i - 1
			if i > 0 {
				link.Replies = n - i
			}
		}
		first = false
		part := Content{Name: c.Name, Body: parts[i], NoCard: c.NoCard || i > 0, Chain: link}
		if i == 0 {
			part.Media, part.Alt = c.Media, c.Alt
		}
		if d.Provider == store.Threads {
			if p.Ref != "" && chainNow().Sub(p.TriedAt) < threadsReuseFor {
				part.Resume = p.Ref
			}
			part.Prepared = func(ref string) {
				p.Ref = ref
				_ = save(slices.Clone(state)) // the container is kept for a resume
			}
		}
		p.Status, p.Error, p.TriedAt = store.PartSending, "", chainNow().UTC()
		if err := save(slices.Clone(state)); err != nil {
			return nil, err
		}
		res, sendErr := send(part)
		if sendErr == nil && res.RemoteID == "" {
			sendErr = &refused{out.Errf(out.ExitRemote, "REMOTE_REFUSED",
				"look at the account: the part may be live; then a person runs `kongkow post publish NAME --to CHANNEL --resume`",
				"%s: the answer to part %d of %d holds no ID of this account; the chain stops", d.Provider, i+1, n)}
			p.Status, p.URL = store.PartUnknown, res.URL
		}
		if sendErr != nil {
			if p.Status != store.PartUnknown {
				p.Status = partFailure(sendErr)
			}
			p.Error = Redact(out.Plain(sendErr))
			_ = save(slices.Clone(state)) // the error is what the caller reports
			return nil, partError(d, sendErr, i+1, n)
		}
		p.Status, p.RemoteID, p.CID, p.URL = store.PartSent, res.RemoteID, res.CID, res.URL
		if err := save(slices.Clone(state)); err != nil {
			return nil, err
		}
	}
	r := &Result{Channel: d.Name, Provider: d.Provider, URL: state[0].URL, RemoteID: state[0].RemoteID,
		Detail: out.Plain(out.Errorf("posted a chain of %d parts", n))}
	if r.URL != "" {
		r.Detail += " " + r.URL
	}
	return r, nil
}

// chainSender logs in to d once and returns what sends one part.
func chainSender(ctx context.Context, d *store.Channel, resolve ResolveToken) (func(Content) (*Result, error), error) {
	switch d.Provider {
	case store.Bluesky:
		s, err := bskyLogin(ctx, d, resolve)
		if err != nil {
			return nil, err
		}
		return func(c Content) (*Result, error) {
			imgs, err := loadImages(d, c)
			if err != nil {
				return nil, err
			}
			return bskySend(ctx, d, c, s, imgs)
		}, nil
	case store.Mastodon:
		base, err := MastodonBase(d.Server)
		if err != nil {
			return nil, err
		}
		login, err := needLogin(d, resolve, "access token")
		if err != nil {
			return nil, err
		}
		return func(c Content) (*Result, error) {
			imgs, err := loadImages(d, c)
			if err != nil {
				return nil, err
			}
			return mastodonSend(ctx, d, c, base, login.Value, imgs)
		}, nil
	case store.Threads:
		login, _, warning, err := threadsLogin(ctx, d, resolve)
		if err != nil {
			return nil, err
		}
		me, err := threadsWho(ctx, login.Value)
		if err != nil {
			return nil, err
		}
		return func(c Content) (*Result, error) {
			imgs, err := loadImages(d, c)
			if err != nil {
				return nil, err
			}
			return threadsSend(ctx, d, c, login.Value, me, imgs, warning)
		}, nil
	}
	return nil, NoChain(d)
}

// chainLink is what part i carries: its handles, and the refs of part 1
// and of the part before, which must be sent.
func chainLink(d *store.Channel, state []store.Part, i int, key string, again bool) (*ChainLink, error) {
	l := &ChainLink{Again: again, RKey: state[i].RKey}
	if d.Provider == store.Mastodon && key != "" {
		l.Key = key + "-" + strconv.Itoa(i+1)
	}
	if i == 0 {
		return l, nil
	}
	root, parent := state[0], state[i-1]
	if root.Status != store.PartSent || parent.Status != store.PartSent || parent.RemoteID == "" {
		return nil, out.Errorf("part %d cannot be sent: the part before it is not sent", i+1)
	}
	l.ParentID = parent.RemoteID
	if d.Provider == store.Bluesky {
		l.RootURI, l.RootCID, l.ParentURI, l.ParentCID = root.RemoteID, root.CID, parent.RemoteID, parent.CID
		l.ParentID = ""
	}
	return l, nil
}

// partFailure is the state of a part whose send ended in err: unknown
// when the request went out and no answer came (it may be live), not
// sent when it failed before the request went out, failed when the
// network refused it.
func partFailure(err error) string {
	var e *out.Error
	switch {
	case errors.Is(err, errNotSent):
		return store.PartNotSent
	case errors.Is(err, ErrTimeout), errors.Is(err, errLost), errors.Is(err, ErrUnreachable), errors.As(err, &e) && e.Code == "TIMEOUT":
		return store.PartUnknown
	}
	return store.PartFailed
}

// partError is err with the part named: "could not send part 3 of 5".
func partError(d *store.Channel, err error, n, total int) error {
	why := out.Plain(err)
	var oe *out.Error
	if errors.As(err, &oe) {
		why = strings.TrimPrefix(why, oe.Code+": ")
	}
	msg := out.Sayf("could not send part %d of %d to %s: %s", n, total, store.ShowName(d.Name), why)
	switch partFailure(err) {
	case store.PartUnknown:
		return out.Errf(out.ExitTimeout, "TIMEOUT",
			out.Sayf("the network may have part %d; look at the link of part %d before a person runs `kongkow post publish NAME --to CHANNEL --resume`", n, n-1),
			"%s", msg)
	case store.PartNotSent:
		return out.Errf(out.ExitConnect, "CONNECT_FAILED", "check the network, then a person runs `kongkow post publish NAME --to CHANNEL --resume`", "%s", msg)
	}
	var e *out.Error
	if errors.As(err, &e) && e.Code != "" && e.Code != "TIMEOUT" {
		return out.Errf(e.Exit, e.Code, "fix the cause, then a person runs `kongkow post publish NAME --to CHANNEL --resume`", "%s", msg)
	}
	return out.Errf(out.ExitRemote, "REMOTE_REFUSED", "fix the cause, then a person runs `kongkow post publish NAME --to CHANNEL --resume`", "%s", msg)
}

// tidChars is the alphabet of an AT Protocol TID (base32-sortable).
const tidChars = "234567abcdefghijklmnopqrstuvwxyz"

// newTID is a record key in the TID form: 13 characters, the clock in
// microseconds and 10 random bits, top bit 0.
func newTID() (string, error) {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	v := uint64(chainNow().UnixMicro())<<10 | uint64(binary.BigEndian.Uint16(b[:])&0x3ff)
	v &^= 1 << 63
	out := make([]byte, 13)
	for i := 12; i >= 0; i-- {
		out[i] = tidChars[v&31]
		v >>= 5
	}
	return string(out), nil
}
