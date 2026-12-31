package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// Thread chains in the CLI (docs/design/thread-chains.md): the choices of
// post publish, the split each channel gets, the digest of the parts, and
// a person's resume of a stopped chain.

// chainChoice is what --thread, --no-counter and --break chose.
type chainChoice struct {
	Thread    bool
	NoCounter bool
	Break     string
}

// choiceOf is the chain choice an item keeps.
func choiceOf(it *store.Item) chainChoice {
	return chainChoice{Thread: it.Thread, NoCounter: it.NoCounter, Break: it.Break}
}

// check refuses --break and --no-counter without --thread, and a --break
// that is not one short line.
func (k chainChoice) check() error {
	if !k.Thread {
		if k.Break != "" {
			return out.Usage("--break needs --thread")
		}
		if k.NoCounter {
			return out.Usage("--no-counter needs --thread")
		}
		return nil
	}
	if k.Break != "" {
		return dest.CheckBreak(k.Break)
	}
	return nil
}

// splitFor cuts what post p sends to channel c into the parts of a chain.
func splitFor(p *store.Post, c *store.Channel, noSignature bool, k chainChoice) (*dest.Chain, error) {
	if !dest.CanChain(c.Provider) {
		return nil, dest.NoChain(c)
	}
	return dest.SplitChain(c, contentFor(p, c, noSignature),
		dest.ChainOptions{Break: k.Break, NoCounter: k.NoCounter, Signature: sentSignature(c, noSignature)})
}

// partsDigest is the digest of a chain as split: the digest of the post a
// person says yes to, the choice, and the text of every part. A changed
// split after a yes holds the item, as a changed post does.
func partsDigest(p *store.Post, c *store.Channel, noSignature, noCard bool, k chainChoice) string {
	h := sha256.New()
	parts := []any{approval(p, c, noSignature, noCard), "thread", k.NoCounter, k.Break}
	if ch, err := splitFor(p, c, noSignature, k); err == nil {
		parts = append(parts, ch.Parts)
	} else {
		parts = append(parts, out.Plain(err))
	}
	_ = json.NewEncoder(h).Encode(parts) // a hash never fails a write
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// itemApproval is the digest a person's yes to item it covers: the post,
// and for a chain the parts as split.
func itemApproval(p *store.Post, c *store.Channel, it *store.Item) string {
	if it.Thread {
		return partsDigest(p, c, it.NoSignature, it.NoCard, choiceOf(it))
	}
	return approval(p, c, it.NoSignature, it.NoCard)
}

// publishChain sends the parts of a chain to c. Tests replace it.
var publishChain = func(ctx context.Context, c *store.Channel, content dest.Content, parts []string, state []store.Part, again map[int]bool, key string, save dest.SaveParts) (*dest.Result, error) {
	return dest.PublishChain(ctx, c, content, parts, state, again, key, save, vault.ResolveFor)
}

// runChain sends the chain of item id, whose state the store holds, and
// records how it ended. Every part's state is saved on the item as it
// changes.
func runChain(ctx context.Context, id string, p *store.Post, c *store.Channel, ch *dest.Chain, again map[int]bool) (*dest.Result, error) {
	var state []store.Part
	var it store.Item
	if err := store.Update(func(s *store.State) error {
		if cur := s.Items[id]; cur != nil {
			it, state = *cur, slices.Clone(cur.Parts)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	save := func(parts []store.Part) error {
		return store.Update(func(s *store.State) error {
			cur := s.Items[id]
			if cur == nil {
				return out.Errorf("scheduled item %s is no longer there", id)
			}
			cur.Parts, cur.UpdatedAt = slices.Clone(parts), time.Now().UTC()
			return nil
		})
	}
	res, pubErr := publishChain(ctx, c, sendContent(p, c, it.NoSignature, it.NoCard), ch.Parts, state, again, id, save)
	err := store.Update(func(s *store.State) error {
		if cur := s.Items[id]; cur != nil {
			applyResult(cur, res, pubErr, time.Now().UTC())
		}
		return nil
	})
	if pubErr != nil {
		return nil, pubErr
	}
	return res, err
}

// freshParts is the state of a chain of n parts before it starts.
func freshParts(n int) []store.Part {
	ps := make([]store.Part, n)
	for i := range ps {
		ps[i] = store.Part{N: i + 1, Status: store.PartNotSent}
	}
	return ps
}

// sendChainNow publishes p to c as a chain and keeps it as an item, as
// sendNow does for one post. A text that fits in one part goes as one
// post.
func sendChainNow(ctx context.Context, first *store.State, p *store.Post, c *store.Channel, noSignature, noCard bool, k chainChoice) (publishRow, error) {
	ch, err := splitFor(p, c, noSignature, k)
	if err != nil {
		return publishRow{Channel: c.Name, Provider: c.Provider}, err
	}
	if len(ch.Parts) == 1 {
		return sendNow(ctx, first, p, c, noSignature, noCard)
	}
	row := publishRow{Channel: c.Name, Provider: c.Provider}
	id, err := newItemID()
	if err != nil {
		return row, err
	}
	now := time.Now().UTC()
	if err := store.Update(func(s *store.State) error {
		if err := underWay(s, p.Name, c.Name); err != nil {
			return err
		}
		if sentSince(s, first, p.Name, c.Name, "") {
			return changedMeanwhile(p.Name, c.Name)
		}
		s.Items[id] = &store.Item{ID: id, Post: p.Name, Channel: c.Name, At: now, Status: store.Running,
			HeldBy: store.HeldLocal, NoSignature: noSignature, NoCard: noCard, Thread: true, NoCounter: k.NoCounter, Break: k.Break,
			Parts: freshParts(len(ch.Parts)), PartsDigest: partsDigest(p, c, noSignature, noCard, k), CreatedAt: now, UpdatedAt: now}
		if c.Protected {
			s.Items[id].Approved = itemApproval(p, c, s.Items[id]) // checkTargets let it through: a person's yes
		}
		return nil
	}); err != nil {
		row.Status, row.Error = store.Failed, errText(err)
		return row, err
	}
	row.ID = id
	return chainRow(ctx, row, p, c, ch, id, nil)
}

// chainRow runs the chain of item id and says how it ended.
func chainRow(ctx context.Context, row publishRow, p *store.Post, c *store.Channel, ch *dest.Chain, id string, again map[int]bool) (publishRow, error) {
	res, err := runChain(ctx, id, p, c, ch, again)
	if err != nil {
		return failedRow(row, p, c, err)
	}
	row.Status, row.URL, row.Detail, row.Warning = store.Done, res.URL, res.Detail, res.Warning
	audit("post publish", true, map[string]any{"name": p.Name, "channel": c.Name, "provider": c.Provider, "thread": true, "parts": len(ch.Parts)})
	return row, nil
}

// chainPlan is what a dry run says about the chain p sends to c.
func chainPlan(p *store.Post, c *store.Channel, noSignature bool, k chainChoice) (publishRow, error) {
	row := publishRow{Channel: c.Name, Provider: c.Provider, Status: "would_publish"}
	ch, err := splitFor(p, c, noSignature, k)
	if err != nil {
		return row, err
	}
	if len(ch.Parts) == 1 {
		row.Detail, row.Text = "one post: the text fits in one part", ch.Parts[0]
		return row, nil
	}
	how := "split by the limit"
	if k.Break != "" {
		how = "split at the --break lines"
	}
	counter := "counter on"
	if k.NoCounter {
		counter = "counter off"
	}
	row.Detail = out.Plain(out.Errorf("%d parts, %s, %s: part 1 as a post, the rest as replies", len(ch.Parts), how, counter))
	row.Parts = ch.Parts
	return row, nil
}

// resumeChain goes on with the stopped chain of post on the one channel
// names gives, from its first part not sent; a single post whose send
// may be live is checked and sent again only when that is safe
// (resumeOne). A person only.
func resumeChain(cmd *cobra.Command, post string, names []string) error {
	if isAgent() {
		return needsPerson(cmd, "--resume")
	}
	st, err := store.Load()
	if err != nil {
		return err
	}
	p := st.Posts[post]
	if p == nil {
		return postNotFound(post)
	}
	chs, err := channelsOf(st, names)
	if err != nil {
		return err
	}
	if len(chs) != 1 {
		return out.Usage("--resume goes on with one channel at a time; give --to CHANNEL")
	}
	c := chs[0]
	if err := checkChannel(c); err != nil {
		return err
	}
	if err := protectChannel(cmd, c, "publishing to it"); err != nil {
		return err
	}
	if err := underWay(st, p.Name, c.Name); err != nil {
		return err
	}
	it := newestFailed(st, p.Name, c.Name, func(i *store.Item) bool { return i.Thread && len(i.Parts) > 1 })
	if it == nil {
		one := newestFailed(st, p.Name, c.Name, func(i *store.Item) bool { return len(i.Parts) == 1 && isUnknown(i) })
		if one == nil {
			return out.Usage("post %s has no stopped chain and no send whose answer was lost on channel %s; --resume goes on with one", store.ShowName(p.Name), store.ShowName(c.Name))
		}
		return resumeOne(cmd, p, c, one, st)
	}
	k := choiceOf(it)
	if partsDigest(p, c, it.NoSignature, it.NoCard, k) != it.PartsDigest {
		return out.Errf(out.ExitPolicy, "CONFIRM_REQUIRED",
			"the parts already out no longer match; look at the chain with `kongkow post show NAME`, then publish the post again with --thread as a new chain",
			"post %s or the signature of channel %s changed since the chain started", store.ShowName(p.Name), store.ShowName(c.Name)).NoFlag()
	}
	ch, err := splitFor(p, c, it.NoSignature, k)
	if err != nil {
		return err
	}
	if len(ch.Parts) != len(it.Parts) {
		return out.Errorf("the chain holds %d parts and the post splits into %d", len(it.Parts), len(ch.Parts))
	}
	if g.dryRun {
		row := publishRow{Channel: c.Name, Provider: c.Provider, Status: "would_publish", ID: it.ID,
			Detail: out.Plain(out.Errorf("would check a part whose answer was lost, then go on at part %d of %d", firstNotSent(it.Parts), len(it.Parts)))}
		out.P.Print("post publish", publishResult{Post: p.Name, Results: []publishRow{row}}, nil)
		return nil
	}
	again, err := resumeAgain(cmd.Context(), it, p, c)
	if err != nil {
		return err
	}
	if err := claimResume(it, "", st); err != nil {
		return err
	}
	row, err := chainRow(cmd.Context(), publishRow{Channel: c.Name, Provider: c.Provider, ID: it.ID}, p, c, ch, it.ID, again)
	if err != nil {
		return err
	}
	out.P.Print("post publish", publishResult{Post: p.Name, Results: []publishRow{row}}, nil)
	return nil
}

// resumeAgain checks each unknown part of it first: a part found live is
// kept as sent and the chain goes on after it; any other is sent once
// more only as mayResend lets it.
func resumeAgain(ctx context.Context, it *store.Item, p *store.Post, c *store.Channel) (map[int]bool, error) {
	again := map[int]bool{}
	for _, part := range it.Parts {
		if part.Status != store.PartUnknown {
			continue
		}
		content, ok := partContent(p, c, it, part.N)
		if !ok {
			return nil, out.Errorf("the chain holds %d parts and the post no longer splits into as many", len(it.Parts))
		}
		chk, err := checkSend(ctx, c, content, part)
		if err != nil {
			return nil, err
		}
		if chk.Outcome == dest.Found && chk.RemoteID == "" {
			chk = &dest.Checked{Outcome: dest.Unclear, Why: out.Sayf("found part %d, but with no ID a reply can point at", part.N)}
		}
		if err := noteCheck(it.ID, part.N, chk); err != nil {
			return nil, err
		}
		if chk.Outcome == dest.Found {
			continue
		}
		if err := mayResend(p.Name, c, chk); err != nil {
			return nil, err
		}
		again[part.N] = true
	}
	return again, nil
}

// firstNotSent is the number of the first part not sent.
func firstNotSent(parts []store.Part) int {
	for _, p := range parts {
		if p.Status != store.PartSent {
			return p.N
		}
	}
	return len(parts)
}

// chainView is a chain in `post show`: its item and its parts.
type chainView struct {
	ID       string       `json:"id"`
	Channel  string       `json:"channel"`
	Provider string       `json:"provider"`
	Status   string       `json:"status"`
	At       time.Time    `json:"at"`
	Parts    []store.Part `json:"parts"`
}

// partWords are the states of a part as `post show` writes them.
var partWords = map[string]out.Said{
	store.PartNotSent: "not sent", store.PartSending: "sending", store.PartSent: "sent",
	store.PartFailed: "failed", store.PartUnknown: "unknown", store.PartWaiting: "waiting",
}

// chainLines writes v as `post show` shows it: a chain with its parts, or
// a single send whose answer was lost with what the check found.
func chainLines(w *out.Lines, post string, v chainView) {
	if len(v.Parts) == 1 {
		p := v.Parts[0]
		w.Linef("send to %s (%s)  %s  %s", store.ShowName(v.Channel), v.Provider, partWords[p.Status], out.Time(p.TriedAt, "2006-01-02 15:04"))
		checkLine(w, p)
		waitLine(w, v.ID, p)
		if p.Status == store.PartUnknown {
			w.Linef("  hint    the network may have it; `kongkow post publish %s --to %s --resume` checks first and sends only if it is not live", store.ShowName(post), store.ShowName(v.Channel))
		}
		return
	}
	w.Linef("chain to %s (%s)  %s  %s", store.ShowName(v.Channel), v.Provider, v.Status, out.Time(v.At, "2006-01-02 15:04"))
	for _, p := range v.Parts {
		status := partWords[p.Status]
		switch {
		case p.URL != "":
			w.Linef("  part %d  %s  %s", p.N, status, p.URL)
		case p.Error != "":
			w.Fullf("  part %d  %s  %s", p.N, status, noticeText(p.Error))
		default:
			w.Linef("  part %d  %s", p.N, status)
		}
		checkLine(w, p)
		waitLine(w, v.ID, p)
		if p.Status == store.PartUnknown {
			w.Linef("  hint    the network may have it; look at the link of part %d before --resume", p.N-1)
		}
	}
	if v.Status == store.Failed {
		w.Linef("  hint    fix the cause, then: kongkow post publish %s --to %s --resume", store.ShowName(post), store.ShowName(v.Channel))
	}
}

// checkLine says what the check of a lost answer found, and when.
func checkLine(w *out.Lines, p store.Part) {
	if p.Check == "" {
		return
	}
	w.Linef("  check   %s at %s", checkWords[p.Check], out.Time(p.CheckedAt, "2006-01-02 15:04"))
	if p.URL != "" && p.Status == store.PartSent {
		w.Linef("          %s", p.URL)
	}
}

// waitLine says until when a waiting part waits, and what sends it.
func waitLine(w *out.Lines, id string, p store.Part) {
	if p.Status != store.PartWaiting || p.WaitUntil.IsZero() {
		return
	}
	w.Fullf("  wait    until %s (%s)", out.Time(p.WaitUntil, "2006-01-02 15:04:05"), noticeText(p.Error))
	w.Linef("  hint    the scheduler sends it then; or `kongkow schedule retry %s` after that time", id)
}

// checkWords are the outcomes of a check as `post show` writes them.
var checkWords = map[string]out.Said{
	string(dest.Found): "found the post, nothing sent again", string(dest.AbsentByHandle): "absent: the handle proves it",
	string(dest.AbsentByLookup): "absent from the account's own posts", string(dest.Unclear): "could not tell",
	superseded: "replaced by a changed post a person sent",
}

// chainSize is how many parts p sends to c with the choice k: 1 for one
// post, and for a text that cannot be split.
func chainSize(p *store.Post, c *store.Channel, noSignature bool, k chainChoice) int {
	if !k.Thread {
		return 1
	}
	ch, err := splitFor(p, c, noSignature, k)
	if err != nil {
		return 1
	}
	return len(ch.Parts)
}

// readReplyQuota reads a Threads channel's reply quota. Tests replace it.
var readReplyQuota = func(ctx context.Context, c *store.Channel) (*dest.Quota, error) {
	return dest.ThreadsReplyQuota(ctx, c, vault.ResolveFor)
}

// scheduleReplyQuotas reads the reply quota of every Threads channel in
// names, before a chain is scheduled to it.
func scheduleReplyQuotas(ctx context.Context, names []string) (map[string]*dest.Quota, error) {
	st, err := store.Load()
	if err != nil {
		return nil, err
	}
	chs, err := channelsOf(st, names)
	if err != nil {
		return nil, err
	}
	qs := map[string]*dest.Quota{}
	for _, c := range chs {
		if c.Provider != store.Threads {
			continue
		}
		if qs[c.Name], err = readReplyQuota(ctx, c); err != nil {
			return nil, err
		}
	}
	return qs, nil
}

// checkReplies refuses a chain of c at time at whose replies, with the
// replies used now (when at falls within the window from now) and those
// of the pending chains of c within 24 hours of at, would pass the reply
// quota.
func checkReplies(s *store.State, c *store.Channel, at time.Time, q *dest.Quota, now time.Time, replies int) error {
	if q == nil || replies <= 0 {
		return nil
	}
	const window = 24 * time.Hour
	used := 0
	if at.Sub(now) < window {
		used = q.Used
	}
	pending := 0
	for _, it := range s.Items {
		if it.Channel != c.Name || it.Status != store.Pending || !it.Thread {
			continue
		}
		if d := it.At.Sub(at); d < window && d > -window {
			if p := s.Posts[it.Post]; p != nil {
				pending += chainSize(p, c, it.NoSignature, choiceOf(it)) - 1
			}
		}
	}
	if used+pending+replies > q.Total {
		return out.Errf(out.ExitRemote, "QUOTA_REACHED",
			"wait until older replies leave the window, schedule the chain later with --at TIME, or split the post into fewer parts",
			"channel %s: Threads' reply quota is too small for this chain: %d of %d replies used in the %s, %d more in scheduled chains, and this chain needs %d",
			store.ShowName(c.Name), used, q.Total, q.Window, pending, replies)
	}
	return nil
}
