package cli

import (
	"context"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// A send whose answer was lost (docs/design/idempotent-publish.md): every
// single post goes out through dest.SendOnce with its handle saved first,
// and a later publish of the same post to the same channel, a person's
// --resume, or the scheduler first checks whether it is live.

// superseded is the check of an unknown send a person replaced with a
// changed post (post publish --yes): it no longer blocks a publish.
const superseded = "superseded"

// lostAge is how old an unknown send may be for a plain publish to check
// it; an older one is left as it is.
const lostAge = 24 * time.Hour

// checkAfter is how long the scheduler waits after a send ended unknown
// before it checks it, once.
const checkAfter = 2 * time.Minute

// checkSend checks whether a send whose answer was lost is live. Tests
// replace it.
var checkSend = func(ctx context.Context, c *store.Channel, content dest.Content, p store.Part) (*dest.Checked, error) {
	return dest.Check(ctx, c, content, p, vault.ResolveFor)
}

// sendItem sends content to c as the one part of item id, through
// dest.SendOnce: the part is saved with its handle before it goes out.
func sendItem(ctx context.Context, id string, c *store.Channel, content dest.Content) (*dest.Result, error) {
	var part store.Part
	if err := store.Update(func(s *store.State) error {
		it := s.Items[id]
		if it == nil {
			return out.Errorf("scheduled item %s is no longer there", id)
		}
		if len(it.Parts) == 0 {
			it.Parts = freshParts(1)
		}
		part = it.Parts[0]
		return nil
	}); err != nil {
		return nil, err
	}
	save := func() error {
		return store.Update(func(s *store.State) error {
			it := s.Items[id]
			if it == nil {
				return out.Errorf("scheduled item %s is no longer there", id)
			}
			it.Parts, it.UpdatedAt = []store.Part{part}, time.Now().UTC()
			return nil
		})
	}
	return dest.SendOnce(c, content, &part, id, save, func(ct dest.Content) (*dest.Result, error) { return publish(ctx, c, ct) })
}

// lastPart is the part of it a check reads: the first one not sent.
func lastPart(it *store.Item) *store.Part {
	for i := range it.Parts {
		if it.Parts[i].Status != store.PartSent {
			return &it.Parts[i]
		}
	}
	return nil
}

// isUnknown says whether it is a failed item whose last send may be live.
func isUnknown(it *store.Item) bool {
	p := lastPart(it)
	return it.Status == store.Failed && p != nil && p.Status == store.PartUnknown
}

// earlier is the newest failed single item of post to channel that a new
// send takes over or checks first: one whose send may be live (unknown),
// or whose Threads or Instagram container may be published again, less
// than lostAge old.
func earlier(s *store.State, post, channel string, now time.Time) *store.Item {
	var best *store.Item
	for _, it := range s.Items {
		if it.Post != post || it.Channel != channel || it.Status != store.Failed || len(it.Parts) != 1 {
			continue
		}
		p := it.Parts[0]
		if p.Status != store.PartUnknown && p.Ref == "" || p.Check == superseded || now.Sub(it.UpdatedAt) >= lostAge {
			continue
		}
		if best == nil || it.UpdatedAt.After(best.UpdatedAt) {
			best = it
		}
	}
	return best
}

// noteCheck keeps what a check of part n of item id found, and on found
// the live post: the part is sent, and a single post's item done.
func noteCheck(id string, n int, chk *dest.Checked) error {
	return store.Update(func(s *store.State) error {
		it := s.Items[id]
		if it == nil || n < 1 || n > len(it.Parts) {
			return nil
		}
		now := time.Now().UTC()
		p := &it.Parts[n-1]
		p.CheckedAt, p.Check = now, string(chk.Outcome)
		if chk.Outcome != dest.Found {
			return nil
		}
		p.Status, p.Error = store.PartSent, ""
		if chk.RemoteID != "" {
			p.RemoteID, p.CID = chk.RemoteID, chk.CID
		}
		if chk.URL != "" {
			p.URL = chk.URL
		}
		if chk.Path != "" {
			p.Path = chk.Path
		}
		if len(it.Parts) == 1 {
			it.Status, it.URL, it.UpdatedAt = store.Done, p.URL, now
			it.Result = "found after a lost answer; nothing sent again"
			if p.URL != "" {
				it.Result += " " + p.URL
			} else if p.Path != "" {
				it.Result = p.Path
			}
		}
		return nil
	})
}

// cannotTell is CONFIRM_REQUIRED for a send Kongkow could not prove absent.
func cannotTell(post string, c *store.Channel, chk *dest.Checked, then out.Said) error {
	return out.Errf(out.ExitPolicy, "CONFIRM_REQUIRED",
		out.Sayf("%s; then %s, or `kongkow schedule remove ID` if it is live", chk.Why, then),
		"could not tell whether %s is on %s (%s)", store.ShowName(post), store.ShowName(c.Name), c.Provider).NoFlag()
}

// takeOver moves the part of item old to item it, whole: its handle and
// its times go with it, and old keeps none of them, so one handle lives
// on one item.
func takeOver(old, it *store.Item) {
	if len(old.Parts) == 0 {
		return
	}
	p := old.Parts[0]
	if p.Status == store.PartSent {
		return
	}
	it.Parts = []store.Part{p}
	old.Parts[0] = store.Part{N: 1, Status: p.Status, Error: p.Error, URL: p.URL}
}

// underWay stops a send of post to channel while another run sends the
// same post there, or while an item of it waits after a slow-down: one of
// the two would post it twice. A send that found the store free claims it
// in the same store write, by its running item. A run that was stopped
// holds the post only until its item counts as stuck (isStale).
func underWay(s *store.State, post, channel string) error {
	if err := sending(s, post, channel); err != nil {
		return err
	}
	for _, it := range s.SortedItems() {
		if it.Post == post && it.Channel == channel && it.Status == store.Waiting && lastPart(it) != nil {
			return waitsFor(channel, it)
		}
	}
	return nil
}

// sending is the half of underWay about a run that sends now. A retry asks
// only this: its own item waits, and so may another one.
func sending(s *store.State, post, channel string) error {
	for _, it := range s.SortedItems() {
		if it.Post == post && it.Channel == channel && it.Status == store.Running && !isStale(it) {
			return out.Errf(out.ExitConflict, "SCHEDULE_NOT_PENDING",
				out.Sayf("wait until it ends, then look at `kongkow post show %s`; if that run was stopped, look at the account, then run this again after %s", store.ShowName(post), out.Time(it.UpdatedAt.Add(staleAfter), "15:04:05")),
				"another run is sending post %s to %s (scheduled item %s); nothing was sent", store.ShowName(post), store.ShowName(channel), it.ID)
		}
	}
	return nil
}

// sameSend says whether a and b, two reads of the store, hold the same
// send: the same item, whose part was not sent, taken over or settled in
// between. What a check noted on it does not count.
func sameSend(a, b *store.Item) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.ID != b.ID || len(a.Parts) != 1 || len(b.Parts) != 1 {
		return false
	}
	p, q := a.Parts[0], b.Parts[0]
	return p.Status == q.Status && p.TriedAt.Equal(q.TriedAt) && p.SentDigest == q.SentDigest &&
		p.Key == q.Key && p.RKey == q.RKey && p.Path == q.Path && p.Ref == q.Ref
}

// sentSince says whether an item of post to channel other than except
// ended in s since first, the store as the run read it when it started:
// two runs that overlap, however late the second one claims. An item that
// had ended by then is no reason to stop. It compares the two reads, not
// the clock, so a run right after another is never taken for an overlap.
func sentSince(s, first *store.State, post, channel, except string) bool {
	for _, it := range s.Items {
		if it.Post != post || it.Channel != channel || it.ID == except || it.Status != store.Done && it.Status != store.Failed {
			continue
		}
		if was := first.Items[it.ID]; was == nil || was.Status != it.Status || !was.UpdatedAt.Equal(it.UpdatedAt) {
			return true
		}
	}
	return false
}

// claimEarlier is the send before that a new send of post to channel goes
// on from, as the store holds it now; read is what the run read at now, and
// checked, and first the store as it was when the run started. It stops
// when another run sends the post, or did since: that send was not checked.
func claimEarlier(s, first *store.State, post, channel string, read *store.Item, now time.Time) (*store.Item, error) {
	if err := underWay(s, post, channel); err != nil {
		return nil, err
	}
	cur := earlier(s, post, channel, now)
	if !sameSend(read, cur) || sentSince(s, first, post, channel, itemID(read)) {
		return nil, changedMeanwhile(post, channel)
	}
	return cur, nil
}

// itemID is the ID of it, "" for none.
func itemID(it *store.Item) string {
	if it == nil {
		return ""
	}
	return it.ID
}

// changedMeanwhile stops a send whose post another run sent, or tried to,
// since this one started.
func changedMeanwhile(post, channel string) error {
	return out.Errf(out.ExitConflict, "SCHEDULE_NOT_PENDING",
		out.Sayf("look at `kongkow post show %s`; if the post is not out, run this again: it checks first", store.ShowName(post)),
		"another run sent post %s to %s, or tried to, since this one started; nothing was sent", store.ShowName(post), store.ShowName(channel))
}

// foundRow is what post publish says of a send found live.
func foundRow(row publishRow, id string, chk *dest.Checked) publishRow {
	row.Status, row.ID, row.URL, row.Path, row.Check = store.Done, id, chk.URL, chk.Path, string(chk.Outcome)
	row.Detail = "the send before had no answer; found the post, nothing sent again"
	return row
}

// checkEarlier checks the unknown send old of post p to c before a plain
// publish: found ends it (done), a handle that proves absence lets the
// new send take it over, anything else stops with CONFIRM_REQUIRED for a
// person's --resume.
func checkEarlier(ctx context.Context, p *store.Post, c *store.Channel, old *store.Item, digest string, content dest.Content) (*dest.Checked, error) {
	part := old.Parts[0]
	if part.SentDigest != "" && part.SentDigest != digest {
		return nil, out.Errf(out.ExitPolicy, "CONFIRM_REQUIRED",
			out.Sayf("look at the account: the text sent at %s may be live; a person who sees it is not runs the command again with --yes", out.Time(part.TriedAt, "2006-01-02 15:04")),
			"post %s changed since a send to %s whose answer was lost (scheduled item %s)", store.ShowName(p.Name), store.ShowName(c.Name), old.ID).NoFlag()
	}
	chk, err := checkSend(ctx, c, content, part)
	if err != nil {
		return nil, err
	}
	if err := noteCheck(old.ID, 1, chk); err != nil {
		return nil, err
	}
	switch {
	case chk.Outcome == dest.Found:
		return chk, nil
	case chk.Outcome == dest.AbsentByHandle && c.Provider != store.Threads:
		return chk, nil
	}
	return nil, cannotTell(p.Name, c, chk, out.Sayf("a person runs `kongkow post publish %s --to %s --resume`", store.ShowName(p.Name), store.ShowName(c.Name)))
}

// mayResend decides a person's --resume after a check: found sends
// nothing; a handle that proves absence or a lookup that finds nothing
// sends; a Threads repeat, and anything Kongkow cannot tell, needs --yes.
func mayResend(post string, c *store.Channel, chk *dest.Checked) error {
	switch chk.Outcome {
	case dest.Found, dest.AbsentByLookup:
		return nil
	case dest.AbsentByHandle:
		if c.Provider != store.Threads || g.yes {
			return nil
		}
	default:
		if g.yes {
			return nil
		}
	}
	return cannotTell(post, c, chk, out.Sayf("a person runs `kongkow post publish %s --to %s --resume --yes` to send it", store.ShowName(post), store.ShowName(c.Name)))
}

// claimResume makes a failed item running for a --resume that read it as
// was and checked its lost sends. It checks the item again as the store
// holds it now: another run may be sending the post, or may have sent a part
// since and lost its answer, which this resume did not check. first is
// the store as the resume read it. digest is what a single post sends; ""
// for a chain.
func claimResume(was *store.Item, digest string, first *store.State) error {
	return store.Update(func(s *store.State) error {
		if err := underWay(s, was.Post, was.Channel); err != nil {
			return err
		}
		cur := s.Items[was.ID]
		if cur == nil || cur.Status != store.Failed || lostSince(was, cur) || sentSince(s, first, was.Post, was.Channel, was.ID) {
			return changedMeanwhile(was.Post, was.Channel)
		}
		if digest != "" {
			cur.Parts[0].SentDigest = digest
		}
		cur.Status, cur.UpdatedAt = store.Running, time.Now().UTC()
		return nil
	})
}

// lostSince says whether a part of cur lost the answer of a send made
// after the item was read as was.
func lostSince(was, cur *store.Item) bool {
	for i, p := range cur.Parts {
		if p.Status == store.PartUnknown && (i >= len(was.Parts) || !p.TriedAt.Equal(was.Parts[i].TriedAt)) {
			return true
		}
	}
	return false
}

// resumeOne is a person's --resume of the single post item it of p on c,
// whose send may be live: it checks first, and sends only as mayResend
// lets it. first is the store it was read from.
func resumeOne(cmd *cobra.Command, p *store.Post, c *store.Channel, it *store.Item, first *store.State) error {
	content := sendContent(p, c, it.NoSignature, it.NoCard)
	digest := approval(p, c, it.NoSignature, it.NoCard)
	part := it.Parts[0]
	if part.SentDigest != "" && part.SentDigest != digest {
		return out.Errf(out.ExitPolicy, "CONFIRM_REQUIRED",
			"the text sent before no longer matches; look at the account, then publish the post again without --resume",
			"post %s or the signature of channel %s changed since the send whose answer was lost", store.ShowName(p.Name), store.ShowName(c.Name)).NoFlag()
	}
	row := publishRow{Channel: c.Name, Provider: c.Provider, ID: it.ID}
	if g.dryRun {
		row.Status, row.Detail = "would_publish", "would check whether the send before is live, then send only if it is not"
		out.P.Print("post publish", publishResult{Post: p.Name, Results: []publishRow{row}}, nil)
		return nil
	}
	chk, err := checkSend(cmd.Context(), c, content, part)
	if err != nil {
		return err
	}
	if err := noteCheck(it.ID, 1, chk); err != nil {
		return err
	}
	if chk.Outcome == dest.Found {
		audit("post publish", true, map[string]any{"name": p.Name, "channel": c.Name, "check": string(chk.Outcome)})
		out.P.Print("post publish", publishResult{Post: p.Name, Results: []publishRow{foundRow(row, it.ID, chk)}}, nil)
		return nil
	}
	if err := mayResend(p.Name, c, chk); err != nil {
		return err
	}
	if err := claimResume(it, digest, first); err != nil {
		return err
	}
	res, pubErr := sendItem(cmd.Context(), it.ID, c, content)
	keepMember(c.Name, c.Credential, res)
	_ = store.Update(func(s *store.State) error {
		if cur := s.Items[it.ID]; cur != nil {
			applyResult(cur, res, pubErr, time.Now().UTC())
		}
		return nil
	})
	if pubErr != nil {
		audit("post publish", false, map[string]any{"name": p.Name, "channel": c.Name, "error": dest.Redact(out.Plain(pubErr))})
		return pubErr
	}
	row.Status, row.URL, row.Path, row.Detail, row.Warning, row.Check = store.Done, res.URL, res.Path, res.Detail, res.Warning, string(chk.Outcome)
	audit("post publish", true, map[string]any{"name": p.Name, "channel": c.Name, "provider": c.Provider, "check": string(chk.Outcome)})
	out.P.Print("post publish", publishResult{Post: p.Name, Results: []publishRow{row}}, nil)
	return nil
}

// checkLost is the scheduler's one check of each send that ended unknown
// at least checkAfter ago and less than lostAge ago. It reads only: found
// makes the part sent (and a single post's item done); anything else,
// absent included, leaves the item failed for a person. Nothing is sent.
func checkLost(ctx context.Context) error {
	st, err := store.Load()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, it := range st.SortedItems() {
		p := lastPart(it)
		if !isUnknown(it) || !p.CheckedAt.IsZero() || p.TriedAt.IsZero() || now.Sub(p.TriedAt) < checkAfter || now.Sub(p.TriedAt) >= lostAge {
			continue
		}
		c, post := st.Channels[it.Channel], st.Posts[it.Post]
		if c == nil || post == nil {
			continue
		}
		if !sameAsSent(post, c, it, p) {
			continue // the post changed: its new text is not what went out
		}
		content, ok := partContent(post, c, it, p.N)
		if !ok {
			continue
		}
		chk, err := checkSend(ctx, c, content, *p)
		if err != nil {
			chk = &dest.Checked{Outcome: dest.Unclear, Why: out.Sayf("%s", dest.Redact(out.Plain(err)))}
		}
		if err := noteCheck(it.ID, p.N, chk); err != nil {
			return err
		}
		audit("schedule start", true, map[string]any{"id": it.ID, "check": string(chk.Outcome)})
	}
	return nil
}

// sameAsSent says whether post p still sends to c what part p of item it
// sent: the chain's digest, or the part's own digest of a single post.
func sameAsSent(post *store.Post, c *store.Channel, it *store.Item, p *store.Part) bool {
	if it.Thread && len(it.Parts) > 1 {
		return partsDigest(post, c, it.NoSignature, it.NoCard, choiceOf(it)) == it.PartsDigest
	}
	return p.SentDigest == approval(post, c, it.NoSignature, it.NoCard)
}

// partContent is what part n of item it sent: the post as one part, or
// the text of part n of its chain with the images on part 1. ok is false
// when the post no longer splits as it did.
func partContent(p *store.Post, c *store.Channel, it *store.Item, n int) (dest.Content, bool) {
	content := sendContent(p, c, it.NoSignature, it.NoCard)
	if !it.Thread || len(it.Parts) < 2 {
		return content, true
	}
	ch, err := splitFor(p, c, it.NoSignature, choiceOf(it))
	if err != nil || len(ch.Parts) != len(it.Parts) || n < 1 || n > len(ch.Parts) {
		return dest.Content{}, false
	}
	part := dest.Content{Name: content.Name, Body: ch.Parts[n-1], NoCard: content.NoCard || n > 1}
	if n == 1 {
		part.Media, part.Alt = content.Media, content.Alt
	}
	return part, true
}

// newestFailed is the newest failed item of post on channel that keep
// accepts.
func newestFailed(s *store.State, post, channel string, keep func(*store.Item) bool) *store.Item {
	var best *store.Item
	for _, it := range s.Items {
		if it.Post != post || it.Channel != channel || it.Status != store.Failed || !keep(it) {
			continue
		}
		if best == nil || it.UpdatedAt.After(best.UpdatedAt) {
			best = it
		}
	}
	return best
}
