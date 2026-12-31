package cli

import (
	"context"
	"sort"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// A send the network refused with a clear "slow down"
// (docs/design/retry-waiting.md): its item waits, the scheduler sends it
// after its time, and `schedule retry ID` sends it on request. A send
// whose answer was lost is never one of them.

func scheduleRetryCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "retry ID",
		Short: "Send a waiting item again, once the network's wait has passed",
		Long: `Sends a waiting item again: one a network refused with "slow down", whose
wait has passed. It goes through the same send as the scheduler, and checks
first that the post did not change since. Too early is QUOTA_REACHED with the
time. An item that failed after 5 slow-downs in a row is sent again by a
person only, with 5 more tries. A send whose answer was lost is never
retried: it is CONFIRM_REQUIRED, and a person runs post publish --resume. An
item of a protected channel needs a person's --yes, and the post must still
be what the person said yes to; an AI agent cannot retry one.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return retryItem(cmd, args[0])
		},
	}
	return depends(c)
}

// retryItem is `schedule retry ID`: the checks of the design's table
// "Limits and the checks before sending", in its order, then the send.
func retryItem(cmd *cobra.Command, id string) error {
	st, err := store.Load()
	if err != nil {
		return err
	}
	it := st.Items[id]
	if it == nil {
		return itemNotFound(id)
	}
	last := lastPart(it)
	if last != nil && last.Status == store.PartUnknown {
		return out.Errf(out.ExitPolicy, "CONFIRM_REQUIRED",
			out.Sayf("a person runs `kongkow post publish %s --to %s --resume`, which checks first", store.ShowName(it.Post), store.ShowName(it.Channel)),
			"the send of item %s had no answer, so it may be live", it.ID).NoFlag()
	}
	capped := afterTheCap(it)
	if it.Status != store.Waiting && !capped {
		return out.Errf(out.ExitConflict, "SCHEDULE_NOT_PENDING",
			"only an item that waits after a slow-down can be retried; publish the post again with `kongkow post publish NAME --to CHANNEL`",
			"scheduled item %s is %s", it.ID, it.Status)
	}
	if capped && isAgent() {
		return needsPerson(cmd, out.Sayf("sending item %s again after %d slow-downs in a row", it.ID, dest.WaitsCap))
	}
	if err := tooEarly(it, time.Now()); err != nil {
		return err
	}
	p, c := st.Posts[it.Post], st.Channels[it.Channel]
	if p == nil {
		return postNotFound(it.Post)
	}
	if c == nil {
		return channelNotFound(it.Channel)
	}
	if last != nil && !sameAsSent(p, c, it, last) {
		return changedSinceWait(it)
	}
	if err := checkChannel(c); err != nil {
		return err
	}
	if err := protectChannel(cmd, c, "publishing to it"); err != nil {
		return err
	}
	if c.Protected {
		if err := unapproved(it, p, c); err != nil {
			return out.Errf(out.ExitPolicy, "PROTECTED_CHANNEL", "a person publishes the post again with --yes", "%s", out.Plain(err))
		}
	}
	if err := checkSendText(c, p, contentFor(p, c, it.NoSignature), it.NoSignature, choiceOf(it)); err != nil {
		return err
	}
	if err := checkMedia(c, p, contentFor(p, c, it.NoSignature)); err != nil {
		return err
	}
	row := publishRow{Channel: c.Name, Provider: c.Provider, ID: it.ID}
	if g.dryRun {
		row.Status, row.Detail = "would_publish", "would send the waiting item again"
		out.P.Print("schedule retry", publishResult{Post: p.Name, Results: []publishRow{row}}, nil)
		return nil
	}
	if err := claimRetry(id, it); err != nil {
		return err
	}
	cur := *it
	res, err := resendWaiting(cmd.Context(), id, p, c, &cur)
	if err != nil {
		audit("schedule retry", false, map[string]any{"id": id, "error": dest.Redact(out.Plain(err))})
		return waitError(id, err)
	}
	row.Status, row.URL, row.Path, row.Detail, row.Warning = store.Done, res.URL, res.Path, res.Detail, res.Warning
	audit("schedule retry", true, map[string]any{"id": id, "channel": c.Name, "provider": c.Provider})
	out.P.Print("schedule retry", publishResult{Post: p.Name, Results: []publishRow{row}}, nil)
	return nil
}

// afterTheCap says whether it failed on the last slow-down allowed in a
// row: only a person sends it again.
func afterTheCap(it *store.Item) bool {
	last := lastPart(it)
	return it.Status == store.Failed && last != nil && last.Status == store.PartFailed && last.Waits >= dest.WaitsCap
}

// tooEarly refuses a retry of a waiting item whose wait has not passed at
// now; nil when it may go.
func tooEarly(it *store.Item, now time.Time) error {
	last := lastPart(it)
	if it.Status != store.Waiting || last == nil || !last.WaitUntil.After(now) {
		return nil
	}
	return out.Errf(out.ExitRemote, "QUOTA_REACHED",
		out.Sayf("run `kongkow schedule retry %s` after %s, or let the scheduler send it", it.ID, out.Time(last.WaitUntil, "15:04:05")),
		"item %s waits until %s (%s)", it.ID, out.Time(last.WaitUntil, "15:04:05"), dest.Redact(it.Result)).Until(last.WaitUntil)
}

// claimRetry makes item id running for a retry that read it as was. It
// checks the item again as the store holds it now: a scheduler round or
// another retry may have sent it since, and left it with a new wait, or
// failed with an answer that was lost; or another run may be sending the
// same post there.
func claimRetry(id string, was *store.Item) error {
	capped := afterTheCap(was)
	return store.Update(func(s *store.State) error {
		cur := s.Items[id]
		if cur == nil || cur.Status != was.Status || afterTheCap(cur) != capped {
			return out.Errf(out.ExitConflict, "SCHEDULE_NOT_PENDING", "", "scheduled item %s changed while the retry started", id)
		}
		if err := sending(s, cur.Post, cur.Channel); err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := tooEarly(cur, now); err != nil {
			return err
		}
		if capped {
			// a person's retry grants as many tries again, and the part
			// goes as a waiting one does: on Mastodon with a new key
			lp := lastPart(cur)
			lp.Status, lp.Waits = store.PartWaiting, 0
		}
		cur.Status, cur.UpdatedAt = store.Running, now
		return nil
	})
}

// resendWaiting sends the claimed item id again from its stopped part: a
// single post through sendItem, a chain through runChain from its first
// part not sent. Each records how it ended on the item.
func resendWaiting(ctx context.Context, id string, p *store.Post, c *store.Channel, it *store.Item) (*dest.Result, error) {
	if it.Thread && len(it.Parts) > 1 {
		ch, err := splitFor(p, c, it.NoSignature, choiceOf(it))
		if err == nil && len(ch.Parts) != len(it.Parts) {
			err = out.Errorf("the chain holds %d parts and the post splits into %d", len(it.Parts), len(ch.Parts))
		}
		if err != nil {
			_ = store.Update(func(s *store.State) error {
				if cur := s.Items[id]; cur != nil {
					applyResult(cur, nil, err, time.Now().UTC())
				}
				return nil
			})
			return nil, err
		}
		return runChain(ctx, id, p, c, ch, nil)
	}
	res, pubErr := sendItem(ctx, id, c, sendContent(p, c, it.NoSignature, it.NoCard))
	keepMember(c.Name, c.Credential, res)
	if err := store.Update(func(s *store.State) error {
		if cur := s.Items[id]; cur != nil {
			applyResult(cur, res, pubErr, time.Now().UTC())
		}
		return nil
	}); err != nil && pubErr == nil {
		return nil, err
	}
	return res, pubErr
}

// runWaiting is the scheduler's send of waiting item id, whose wait has
// passed: claimed as runItem claims a pending one, checked as it checks
// one (the credential, a person's yes, the text, and the post against
// what was sent: a changed post fails the item for a person), then sent
// again. nil: another scheduler took it first.
func runWaiting(ctx context.Context, id string, bad map[string]error) (*store.Item, error) {
	mediaFail := dueMedia(id)
	var it store.Item
	var c *store.Channel
	var p *store.Post
	claimed := false
	err := store.Update(func(s *store.State) error {
		cur := s.Items[id]
		now := time.Now().UTC()
		if cur == nil || cur.Status != store.Waiting {
			return nil
		}
		last := lastPart(cur)
		if last == nil || last.WaitUntil.After(now) {
			return nil
		}
		claimed = true
		c, p = s.Channels[cur.Channel], s.Posts[cur.Post]
		var fail error
		switch {
		case p == nil || c == nil:
			fail = out.Errorf("the post or the channel is no longer there")
		case bad[c.Name] != nil:
			fail = bad[c.Name]
		case !sameAsSent(p, c, cur, last):
			fail = changedSinceWait(cur)
		case c.Protected:
			fail = unapproved(cur, p, c)
		}
		if fail == nil {
			fail = checkSendText(c, p, contentFor(p, c, cur.NoSignature), cur.NoSignature, choiceOf(cur))
		}
		if fail == nil {
			fail = mediaFail
		}
		if fail != nil {
			applyResult(cur, nil, fail, now)
		} else {
			cur.Status, cur.UpdatedAt = store.Running, now
		}
		it = *cur
		return nil
	})
	if err != nil || !claimed {
		return nil, err
	}
	if it.Status == store.Failed {
		audit("schedule start", false, map[string]any{"id": id, "error": it.Result})
		return shown(&it), nil
	}
	_, pubErr := resendWaiting(ctx, id, p, c, &it)
	if err := store.Update(func(s *store.State) error {
		if cur := s.Items[id]; cur != nil {
			it = *cur
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if pubErr != nil {
		audit("schedule start", false, map[string]any{"id": id, "error": it.Result})
	} else {
		audit("schedule start", true, map[string]any{"id": id, "channel": it.Channel})
	}
	return shown(&it), nil
}

// changedSinceWait is the refusal of a waiting item whose post changed
// since its send was refused.
func changedSinceWait(it *store.Item) error {
	return out.Errf(out.ExitPolicy, "CONFIRM_REQUIRED",
		out.Sayf("look at the post; publish it again with `kongkow post publish %s --to %s`, or give up with `kongkow schedule remove %s`", store.ShowName(it.Post), store.ShowName(it.Channel), it.ID),
		"post %s changed since its send to %s waited (scheduled item %s)", store.ShowName(it.Post), store.ShowName(it.Channel), it.ID).NoFlag()
}

// waitError is err of a send of item id that ended waiting, in the words
// of a person who reads it: until when, why, and what comes next; or at
// the cap, that a person may retry it. Any other err is kept.
func waitError(id string, err error) error {
	w, ok := dest.WaitOf(err)
	if !ok {
		return err
	}
	if w.Capped {
		return out.Errf(out.ExitRemote, "QUOTA_REACHED",
			out.Sayf("a person runs `kongkow schedule retry %s` later, which grants %d more tries", id, dest.WaitsCap),
			"scheduled item %s failed after %d slow-downs in a row (%s)", id, dest.WaitsCap, w.Reason)
	}
	e := out.Errf(out.ExitRemote, "QUOTA_REACHED",
		out.Sayf("the scheduler sends it then; or `kongkow schedule retry %s` after that time; `kongkow schedule remove %s` gives up", id, id),
		"scheduled item %s waits until %s (%s)", id, out.Time(w.Until, "15:04:05"), w.Reason)
	return e.Until(w.Until)
}

// waitKeys are what a wait of an item of channel c holds back: the
// channel, and its credential when it has one.
func waitKeys(name string, c *store.Channel) []string {
	keys := []string{"channel:" + name}
	if c != nil && c.Credential != "" {
		keys = append(keys, c.Credential)
	}
	return keys
}

func anyOf(keys []string, set map[string]bool) bool {
	for _, k := range keys {
		if set[k] {
			return true
		}
	}
	return false
}

// waitOrder is the waiting items of st, the oldest wait_until first.
func waitOrder(st *store.State) []*store.Item {
	var its []*store.Item
	for _, it := range st.SortedItems() {
		if it.Status == store.Waiting && lastPart(it) != nil {
			its = append(its, it)
		}
	}
	sort.SliceStable(its, func(i, j int) bool { return lastPart(its[i]).WaitUntil.Before(lastPart(its[j]).WaitUntil) })
	return its
}

// channelWait is the waiting item that holds back a send to c: of c, or
// of a channel with the same credential; the latest wait_until. nil when
// none waits.
func channelWait(st *store.State, c *store.Channel) *store.Item {
	mine := map[string]bool{}
	for _, k := range waitKeys(c.Name, c) {
		mine[k] = true
	}
	var best *store.Item
	for _, it := range waitOrder(st) {
		if anyOf(waitKeys(it.Channel, st.Channels[it.Channel]), mine) {
			best = it
		}
	}
	return best
}

// checkWaits refuses a send now to a channel in chs that waits, before
// anything is sent.
func checkWaits(st *store.State, chs []*store.Channel) error {
	for _, c := range chs {
		it := channelWait(st, c)
		if it == nil {
			continue
		}
		return waitsFor(c.Name, it)
	}
	return nil
}

// waitsFor refuses a send to channel while item it waits.
func waitsFor(channel string, it *store.Item) error {
	until := lastPart(it).WaitUntil
	return out.Errf(out.ExitRemote, "QUOTA_REACHED",
		out.Sayf("publish after %s, once item %s went out, or schedule this one with --at TIME", out.Time(until, "15:04:05"), it.ID),
		"channel %s waits until %s: scheduled item %s waits (%s)", store.ShowName(channel), out.Time(until, "15:04:05"), it.ID, dest.Redact(it.Result)).Until(until)
}
