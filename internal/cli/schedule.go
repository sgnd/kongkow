package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

func scheduleCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "schedule",
		Short: "Look after scheduled items and run the scheduler",
		Long: `A scheduled item is one post going to one channel at one time; ` + "`kongkow post publish`" + ` makes
them. The scheduler runs on this computer and sends what is due.`,
	}
	c.AddCommand(scheduleListCmd(), scheduleShowCmd(), scheduleEditCmd(), scheduleRemoveCmd(), scheduleRetryCmd(), scheduleStartCmd(), scheduleStopCmd())
	return c
}

// parseSlots turns "13:00, 9:00" into sorted, unique ["09:00","13:00"].
func parseSlots(s string) ([]string, error) {
	seen := map[string]bool{}
	var slots []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		t, err := time.Parse("15:04", p)
		if err != nil {
			return nil, out.Usage("slot %s is not a time like 09:00", out.Quote(p))
		}
		v := t.Format("15:04")
		if !seen[v] {
			seen[v] = true
			slots = append(slots, v)
		}
	}
	sort.Strings(slots)
	return slots, nil
}

// nextFreeSlot is the first slot of c after now that no pending or running
// item of c already uses, inside the setting schedule.horizon-days.
func nextFreeSlot(s *store.State, c *store.Channel, now time.Time) (time.Time, error) {
	if len(c.Slots) == 0 {
		return time.Time{}, out.Errf(out.ExitUsage, "NO_SLOTS",
			"set times with `kongkow channel PROVIDER edit NAME --slots 09:00,13:00`, NAME being the channel's name",
			"channel %s has no slots", store.ShowName(c.Name))
	}
	taken := map[time.Time]bool{}
	for _, it := range s.Items {
		if it.Channel == c.Name && (it.Status == store.Pending || it.Status == store.Running) {
			taken[it.At.UTC()] = true
		}
	}
	days := s.Settings.HorizonDays
	local := now.Local()
	for day := 0; day <= days; day++ {
		date := local.AddDate(0, 0, day)
		for _, slot := range c.Slots {
			t, _ := time.Parse("15:04", slot)
			at := time.Date(date.Year(), date.Month(), date.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
			if at.After(now) && !taken[at.UTC()] {
				return at, nil
			}
		}
	}
	return time.Time{}, out.Errf(out.ExitConflict, "QUEUE_FULL",
		"add slots, remove scheduled items, or look further ahead with `kongkow config set schedule.horizon-days N`",
		"every slot of %s in the next %d days is taken", store.ShowName(c.Name), days)
}

func newItemID() (string, error) {
	id, err := storeNewID()
	if err != nil {
		return "", err
	}
	if len(id) > 12 {
		id = id[:12]
	}
	return "sch_" + id, nil
}

// addItems adds one pending item of post p per channel, at the time at
// gives it.
func addItems(s *store.State, p *store.Post, chs []*store.Channel, noSignature, noCard bool, k chainChoice, at func(*store.Channel) (time.Time, error)) ([]publishRow, error) {
	var rows []publishRow
	now := time.Now().UTC()
	for _, c := range chs {
		when, err := at(c)
		if err != nil {
			return nil, err
		}
		id, err := newItemID()
		if err != nil {
			return nil, err
		}
		s.Items[id] = &store.Item{
			ID: id, Post: p.Name, Channel: c.Name, At: when.UTC(), Status: store.Pending, HeldBy: store.HeldLocal,
			NoSignature: noSignature, NoCard: noCard, Thread: k.Thread, NoCounter: k.NoCounter, Break: k.Break, Parts: freshParts(1), CreatedAt: now, UpdatedAt: now,
		}
		if c.Protected {
			s.Items[id].Approved = itemApproval(p, c, s.Items[id]) // checkTargets let it through: a person's yes
		}
		row := publishRow{Channel: c.Name, Provider: c.Provider, Status: "scheduled", ID: id, At: when.UTC()}
		if g.dryRun && k.Thread {
			plan, err := chainPlan(p, c, noSignature, k)
			if err != nil {
				return nil, err
			}
			row.Status, row.Text, row.Parts, row.Detail = "would_schedule", plan.Text, plan.Parts, plan.Detail
		} else if g.dryRun {
			content := sendContent(p, c, noSignature, noCard)
			row.Status, row.Text = "would_schedule", dest.PostText(c, content)
			row.Detail = cardPlan(c, content)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

type itemListResult struct {
	Items []*store.Item `json:"items"`
}

func (r itemListResult) Text(w *out.Lines) {
	if len(r.Items) == 0 {
		w.Fixed("No scheduled items. Make one with `kongkow post publish NAME --to CHANNEL --at TIME`.\n")
		return
	}
	for _, it := range r.Items {
		w.Fullf("%s", itemLine(it))
	}
}

// itemLine is one item for people: what it was, when, how it ended, and the
// proof (the live link, the file, or the reason it failed).
func itemLine(it *store.Item) out.Said {
	line := out.Sayf("%s  %s → %s  %s  %s", it.ID, store.ShowName(it.Post), store.ShowName(it.Channel), out.Time(it.At, "2006-01-02 15:04"), it.Status)
	switch {
	case it.Status == store.Waiting:
		if p := lastPart(it); p != nil && !p.WaitUntil.IsZero() {
			line = out.Sayf("%s until %s  %s", line, out.Time(p.WaitUntil, "2006-01-02 15:04:05"), noticeText(it.Result))
		}
	case it.URL != "":
		line = out.Sayf("%s  %s", line, it.URL)
	case it.Result != "" && it.Status != store.Pending:
		line = out.Sayf("%s  %s", line, noticeText(it.Result))
	}
	return line
}

// shown is it as output gives it: the result with tokens taken out.
func shown(it *store.Item) *store.Item {
	c := *it
	c.Result = dest.Redact(c.Result)
	return &c
}

func scheduleListCmd() *cobra.Command {
	var status, channel, post string
	c := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List scheduled items, soonest first",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			switch status {
			case "", store.Pending, store.Running, store.Waiting, store.Done, store.Failed, store.Cancelled:
			default:
				return out.Usage("--status is pending, running, waiting, done, failed or cancelled, not %s", out.Quote(status))
			}
			scrubSavedResults()
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := itemListResult{Items: []*store.Item{}}
			for _, it := range st.SortedItems() {
				if (status != "" && it.Status != status) || (channel != "" && it.Channel != channel) || (post != "" && it.Post != post) {
					continue
				}
				r.Items = append(r.Items, shown(it))
			}
			out.P.Print("schedule list", r, nil)
			return nil
		},
	}
	c.Flags().StringVar(&status, "status", "", "only items in this state: pending, running, waiting, done, failed or cancelled")
	c.Flags().StringVar(&channel, "channel", "", "only the items of this channel")
	c.Flags().StringVar(&post, "post", "", "only the items of this post")
	return c
}

type itemView struct{ *store.Item }

// Text is the item with every time in local time, as schedule list shows
// it, and without held_by when it is local: an item this computer sends,
// as every item is today, so it tells a person nothing. JSON keeps both
// as they are.
func (v itemView) Text(w *out.Lines) {
	b, err := json.Marshal(v.Item)
	var m map[string]any
	if err != nil || json.Unmarshal(b, &m) != nil {
		w.Record(v.Item)
		return
	}
	if m["held_by"] == store.HeldLocal {
		delete(m, "held_by")
	}
	localTimes(m)
	w.Record(m)
}

// localTimes writes every time in v, a value read from JSON, in local
// time: a string under the key at, or a key that ends in _at or _until.
func localTimes(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			s, ok := x.(string)
			if !ok {
				localTimes(x)
				continue
			}
			if k != "at" && !strings.HasSuffix(k, "_at") && !strings.HasSuffix(k, "_until") {
				continue
			}
			if tm, err := time.Parse(time.RFC3339Nano, s); err == nil {
				t[k] = tm.Local().Format(time.RFC3339)
			}
		}
	case []any:
		for _, x := range t {
			localTimes(x)
		}
	}
}

func scheduleShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show ID",
		Short: "Show one scheduled item: post, channel, time, state, result and the live link",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			it := st.Items[args[0]]
			if it == nil {
				return itemNotFound(args[0])
			}
			out.P.Print("schedule show", itemView{shown(it)}, nil)
			return nil
		},
	}
}

func scheduleEditCmd() *cobra.Command {
	var at string
	var nextSlot bool
	c := &cobra.Command{
		Use:   "edit ID",
		Short: "Move a pending item to --at TIME or to its channel's --next-slot",
		Long:  "Moves a pending item. An item of a protected channel needs a person's --yes, and an AI agent cannot move one.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (at == "") == !nextSlot {
				return out.Usage("give one of --at TIME and --next-slot")
			}
			var when time.Time
			if at != "" {
				var err error
				if when, err = parseTime(at); err != nil {
					return err
				}
				if !when.After(time.Now()) {
					return out.Usage("--at %s is in the past", out.Quote(at))
				}
			}
			id := args[0]
			err := store.Update(func(s *store.State) error {
				it := s.Items[id]
				if it == nil {
					return itemNotFound(id)
				}
				if it.Status != store.Pending {
					return out.Errf(out.ExitConflict, "SCHEDULE_NOT_PENDING",
						"only a pending item can be moved; publish the post again with `kongkow post publish NAME`",
						"scheduled item %s is %s", it.ID, it.Status)
				}
				c := s.Channels[it.Channel]
				if err := protectChannel(cmd, c, "moving a post to it"); err != nil {
					return err
				}
				if nextSlot {
					if c == nil {
						return channelNotFound(it.Channel)
					}
					it.Status = store.Cancelled // its own slot is free for it
					t, err := nextFreeSlot(s, c, time.Now())
					it.Status = store.Pending
					if err != nil {
						return err
					}
					when = t
				}
				it.At, it.UpdatedAt = when.UTC(), time.Now().UTC()
				if p := s.Posts[it.Post]; c != nil && c.Protected && p != nil {
					it.Approved = itemApproval(p, c, it) // protectChannel let it through: a person's yes
				}
				return nil
			})
			if err != nil {
				return err
			}
			audit("schedule edit", true, map[string]any{"id": id, "at": when.UTC()})
			out.P.Print("schedule edit", map[string]any{"id": id, "at": when.UTC(), "action": "moved"}, nil)
			return nil
		},
	}
	c.Flags().StringVar(&at, "at", "", "the new time (RFC 3339 or 2006-01-02 15:04, local)")
	c.Flags().BoolVar(&nextSlot, "next-slot", false, "the next free slot of the item's channel")
	return depends(c)
}

// staleAfter is how long an item may stay running, with no save, before it
// counts as stuck; until then it holds its post back (underWay). The
// longest send with no save is a Facebook post with 4 images: 4 uploads of
// 120 seconds and 3 calls of 30, 9.5 minutes in all. 15 minutes leave half
// as much again, and a person waits no longer than that after a crash. A
// longer upload time or more images need a new sum.
const staleAfter = 15 * time.Minute

func isStale(it *store.Item) bool {
	return it.Status == store.Running && time.Since(it.UpdatedAt) > staleAfter
}

func staleItems(st *store.State) []string {
	var ids []string
	for _, it := range st.SortedItems() {
		if isStale(it) {
			ids = append(ids, it.ID)
		}
	}
	return ids
}

func scheduleRemoveCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "remove ID",
		Aliases: []string{"rm"},
		Short:   "Cancel a pending, waiting or stuck item; a done item stays as history",
		Long:    "Cancels a pending, waiting or stuck item. An item of a protected channel needs a person's --yes, and an AI agent cannot cancel one.",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			err := store.Update(func(s *store.State) error {
				it := s.Items[id]
				if it == nil {
					return itemNotFound(id)
				}
				if it.Status != store.Pending && it.Status != store.Waiting && !isStale(it) {
					return out.Errf(out.ExitConflict, "SCHEDULE_NOT_PENDING",
						"only a pending or waiting item, or one stuck running (see `kongkow doctor`), can be cancelled",
						"scheduled item %s is %s", it.ID, it.Status)
				}
				if err := protectChannel(cmd, s.Channels[it.Channel], "cancelling a post to it"); err != nil {
					return err
				}
				it.Status, it.UpdatedAt = store.Cancelled, time.Now().UTC()
				return nil
			})
			if err != nil {
				return err
			}
			audit("schedule remove", true, map[string]any{"id": id})
			out.P.Print("schedule remove", map[string]any{"id": id, "action": "cancelled"}, nil)
			return nil
		},
	}
	return depends(c)
}

// stopFile asks a running scheduler to finish its round and exit;
// lastRoundFile holds the time of its last round.
const (
	stopFile      = ".scheduler.stop"
	lastRoundFile = ".scheduler.last"
)

// minEvery keeps the scheduler from hammering the store; tests lower it.
var minEvery = 10 * time.Second

// stopPoll is how often a waiting scheduler looks for a stop request.
var stopPoll = time.Second

type roundResult struct {
	Ran     []*store.Item `json:"ran"`
	Pending int           `json:"pending"`
	// Sources are the feeds read this round (docs/design/posts-from-feed.md).
	Sources []sourceResult `json:"sources,omitempty"`
}

func (r roundResult) Text(w *out.Lines) {
	for _, s := range r.Sources {
		s.Text(w)
	}
	if len(r.Ran) == 0 {
		w.Linef("nothing was due; %s pending", countOf(r.Pending, "item"))
		return
	}
	for _, it := range r.Ran {
		w.Fullf("%s", itemLine(it))
	}
}

func scheduleStartCmd() *cobra.Command {
	var every time.Duration
	var once bool
	c := &cobra.Command{
		Use:   "start",
		Short: "Run the scheduler in the foreground: send what is due, then wait",
		Long: `Runs the scheduler: it sends what is due, waits --every, and goes on
until ` + "`kongkow schedule stop`" + ` or Ctrl-C. --once runs one round and exits, for
cron or launchd. One scheduler runs per data folder. Before each round it
tests the credential of every channel with a due item; a bad one fails
those items without sending. An item for a protected channel is sent only
when a person said yes to it and the post, its image files included, has
not changed since; the scheduler's own --yes does not count. A failed item
writes a NOTICE line and is never retried by itself. An item the network
asked to slow down waits, and the scheduler sends it in the first round
after its time, before the due items; while it waits, no due item of its
channel, or of a channel with the same credential, is sent. Each round first reads
the sources that are due (` + "`kongkow source`" + `) and schedules their new items
for the same round.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !once && every < minEvery {
				return out.Usage("--every must be at least %s", minEvery)
			}
			if !once && g.dryRun {
				return out.Usage("--dry-run goes with --once")
			}
			scrubSavedResults()
			if _, err := store.Load(); err != nil {
				return err
			}
			if g.dryRun {
				return dryRound()
			}
			release, ok, err := store.HoldScheduler()
			if err != nil {
				return err
			}
			if !ok {
				return out.Errf(out.ExitConflict, "SCHEDULER_RUNNING",
					"one scheduler runs per data folder; `kongkow status` shows it, `kongkow schedule stop` stops it",
					"a scheduler runs on this data folder already")
			}
			defer release()
			_ = os.Remove(store.Path(stopFile))
			if once {
				return oneRound(cmd.Context(), true)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runScheduler(ctx, every)
		},
	}
	c.Flags().DurationVar(&every, "every", time.Minute, "how long to wait between rounds, at least 10s")
	c.Flags().BoolVar(&once, "once", false, "run one round and exit")
	return c
}

// dryRound says what a round would send now, and sends nothing.
func dryRound() error {
	st, err := store.Load()
	if err != nil {
		return err
	}
	r := roundResult{Ran: []*store.Item{}}
	now := time.Now()
	for _, it := range st.SortedItems() {
		if it.Status == store.Pending {
			if !it.At.After(now) {
				r.Ran = append(r.Ran, shown(it))
			} else {
				r.Pending++
			}
		}
	}
	out.P.Print("schedule start", r, nil)
	return nil
}

// runScheduler runs rounds every interval until ctx ends or a stop is
// asked for. It prints one envelope per round in which an item ran; a
// failed item does not stop it, a broken store does.
func runScheduler(ctx context.Context, every time.Duration) error {
	last := time.Time{}
	tick := time.NewTicker(stopPoll)
	defer tick.Stop()
	for {
		if _, err := os.Stat(store.Path(stopFile)); err == nil {
			_ = os.Remove(store.Path(stopFile))
			return nil
		}
		if time.Since(last) >= every {
			last = time.Now()
			if err := oneRound(ctx, false); err != nil {
				var ec exitCode
				if !errors.As(err, &ec) {
					return err
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// oneRound sends what is due. With always it prints its result even when
// nothing ran; it exits 1 when an item failed.
func oneRound(ctx context.Context, always bool) error {
	srcs, err := readDueSources(ctx)
	if err != nil {
		return err
	}
	ran, err := runDue(ctx)
	if err == nil {
		err = checkLost(ctx)
	}
	_ = store.WriteFileAtomic(store.Path(lastRoundFile), []byte(time.Now().UTC().Format(time.RFC3339)), 0o600)
	if err != nil {
		return err
	}
	st, err := store.Load()
	if err != nil {
		return err
	}
	r := roundResult{Ran: ran, Sources: srcs}
	for _, it := range st.Items {
		if it.Status == store.Pending {
			r.Pending++
		}
	}
	if always || len(ran) > 0 || len(srcs) > 0 {
		out.P.Print("schedule start", r, nil)
	}
	printNotices(ran)
	for _, it := range ran {
		if it.Status == store.Failed {
			return exitCode(1) // the envelope above lists which item failed and why
		}
	}
	return nil
}

// runDue sends what is due: first each waiting item whose wait has
// passed, at most one per channel and per credential, then every pending
// item whose time has come, but none to a channel (or a channel with the
// same credential) one of whose items waits: those stay pending for a
// later round. The credential of each channel with an item to send is
// tested first, once; a bad one fails the items of that channel without
// sending.
func runDue(ctx context.Context) ([]*store.Item, error) {
	st, err := store.Load()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	bad := map[string]error{}
	tested := map[string]bool{}
	test := func(c *store.Channel) {
		if c == nil || tested[c.Name] {
			return
		}
		tested[c.Name] = true
		if err := checkChannel(c); err != nil {
			bad[c.Name] = err
			return
		}
		tctx, cancel := context.WithTimeout(ctx, tokenTestTimeout)
		_, err := testChannel(tctx, c)
		cancel()
		if err != nil {
			bad[c.Name] = err
		}
	}
	held, picked := map[string]bool{}, map[string]bool{}
	var waiting, due []string
	for _, it := range waitOrder(st) {
		keys := waitKeys(it.Channel, st.Channels[it.Channel])
		for _, k := range keys {
			held[k] = true
		}
		if p := lastPart(it); p == nil || p.WaitUntil.After(now) || anyOf(keys, picked) {
			continue
		}
		for _, k := range keys {
			picked[k] = true
		}
		waiting = append(waiting, it.ID)
		test(st.Channels[it.Channel])
	}
	for _, it := range st.SortedItems() {
		if it.Status != store.Pending || it.At.After(now) || anyOf(waitKeys(it.Channel, st.Channels[it.Channel]), held) {
			continue
		}
		due = append(due, it.ID)
		test(st.Channels[it.Channel])
	}
	ran := []*store.Item{}
	for _, id := range waiting {
		it, err := runWaiting(ctx, id, bad)
		if err != nil {
			return ran, err
		}
		if it != nil {
			ran = append(ran, it)
		}
	}
	for _, id := range due {
		it, err := runItem(ctx, id, bad)
		if err != nil {
			return ran, err
		}
		if it != nil {
			ran = append(ran, it)
		}
	}
	return ran, nil
}

// runItem claims item id, sends it and records how it ended. nil: another
// scheduler took it first.
func runItem(ctx context.Context, id string, bad map[string]error) (*store.Item, error) {
	mediaFail := dueMedia(id)
	var it store.Item
	var c *store.Channel
	var p *store.Post
	claimed := false
	err := store.Update(func(s *store.State) error {
		cur := s.Items[id]
		if cur == nil || cur.Status != store.Pending {
			return nil
		}
		now := time.Now().UTC()
		claimed = true
		c, p = s.Channels[cur.Channel], s.Posts[cur.Post]
		var fail error
		switch {
		case p == nil || c == nil:
			fail = out.Errorf("the post or the channel is no longer there")
		case bad[c.Name] != nil:
			fail = bad[c.Name] // the test before the round failed: nothing is sent
		case c.Protected:
			fail = unapproved(cur, p, c)
		}
		if fail == nil {
			// a signature made longer after scheduling fails here, not on
			// the network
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
	if it.Thread {
		if ch, err := splitFor(p, c, it.NoSignature, choiceOf(&it)); err == nil && len(ch.Parts) > 1 {
			return runChainItem(ctx, id, p, c, ch)
		}
	}
	if err := store.Update(func(s *store.State) error {
		if cur := s.Items[id]; cur != nil {
			if len(cur.Parts) != 1 {
				cur.Parts = freshParts(1)
			}
			cur.Parts[0].SentDigest = approval(p, c, cur.NoSignature, cur.NoCard)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	res, pubErr := sendItem(ctx, id, c, sendContent(p, c, it.NoSignature, it.NoCard))
	keepMember(c.Name, c.Credential, res)
	err = store.Update(func(s *store.State) error {
		if cur := s.Items[id]; cur != nil {
			applyResult(cur, res, pubErr, time.Now().UTC())
			it = *cur
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if pubErr != nil {
		audit("schedule start", false, map[string]any{"id": id, "error": it.Result})
	} else {
		audit("schedule start", true, map[string]any{"id": id, "channel": it.Channel})
	}
	return shown(&it), nil
}

// dueMedia checks the images item id would send, before the store is held
// to claim it: it reads the files. A set changed between this check and
// the claim is refused by the send itself, which checks the bytes it
// sends, with that check's own error. nil when the item, its post or its
// channel is not there: the claim says so.
func dueMedia(id string) error {
	st, err := store.Load()
	if err != nil {
		return nil // the claim loads the store too, and reports it
	}
	it := st.Items[id]
	if it == nil {
		return nil
	}
	p, c := st.Posts[it.Post], st.Channels[it.Channel]
	if p == nil || c == nil {
		return nil
	}
	return checkMedia(c, p, contentFor(p, c, it.NoSignature))
}

// runChainItem sends a claimed item as a chain. The scheduler never
// resumes one: a chain that stops stays failed for a person.
func runChainItem(ctx context.Context, id string, p *store.Post, c *store.Channel, ch *dest.Chain) (*store.Item, error) {
	if err := store.Update(func(s *store.State) error {
		if cur := s.Items[id]; cur != nil {
			cur.Parts, cur.PartsDigest = freshParts(len(ch.Parts)), partsDigest(p, c, cur.NoSignature, cur.NoCard, choiceOf(cur))
		}
		return nil
	}); err != nil {
		return nil, err
	}
	_, pubErr := runChain(ctx, id, p, c, ch, nil)
	var it store.Item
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
		audit("schedule start", true, map[string]any{"id": id, "channel": it.Channel, "parts": len(ch.Parts)})
	}
	return shown(&it), nil
}

// unapproved says why item it of protected channel c may not be sent, nil
// when it may: a person said yes to it, and post p, its image files
// included, is still what that person said yes to. Who runs the scheduler,
// and its --yes, do not count.
func unapproved(it *store.Item, p *store.Post, c *store.Channel) error {
	again := out.Sayf("a person publishes post %s to it again with `kongkow post publish NAME --to CHANNEL --at TIME --yes`",
		store.ShowName(p.Name))
	switch {
	case it.Approved == "":
		return out.Errorf("channel %s is protected, and no person said yes to this item; %s", store.ShowName(c.Name), again)
	case it.Approved != itemApproval(p, c, it):
		return out.Errorf("post %s, its text for channel %s, its images for channel %s or one of its image files changed, or the signature of channel %s did, after a person said yes to sending it to protected channel %s; %s",
			store.ShowName(p.Name), store.ShowName(c.Name), store.ShowName(c.Name), store.ShowName(c.Name), store.ShowName(c.Name), again)
	}
	return nil
}

// approval is the digest of what post p sends to channel c: its name,
// title, the text c gets (its variant for c, else the body), the post's
// media list and alt texts, the signature of c unless noSignature, noCard
// when set, c's own image set when it has one, and the bytes of each
// media file as they are now, the post's then the set's. A person's yes
// to a protected channel keeps it with the item, and the item is sent
// only while the digest is the same. Without a variant, a signature and
// an image set the digest is the one items approved before them carry.
func approval(p *store.Post, c *store.Channel, noSignature, noCard bool) string {
	sig := sentSignature(c, noSignature)
	h := sha256.New()
	text := p.Body
	if c != nil {
		text = textFor(p, c)
	}
	parts := []any{p.Name, p.Title, text, p.Media, p.Alt}
	if sig != "" {
		parts = append(parts, sig)
	}
	if noCard {
		parts = append(parts, "no_card")
	}
	var own []string
	if c != nil {
		if set, ok := p.MediaVariants[c.Name]; ok {
			own = set.Media
			parts = append(parts, map[string]any{"media_for": []any{nonNil(set.Media), nonNil(set.Alt)}})
		}
	}
	_ = json.NewEncoder(h).Encode(parts) // a hash never fails a write
	for _, files := range [][]string{p.Media, own} {
		for _, m := range files {
			h.Write([]byte(fileDigest(m) + "\n"))
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// nonNil is list, or an empty list for none: both hash as [].
func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// sentSignature is the signature channel c adds to a post: none with
// noSignature.
func sentSignature(c *store.Channel, noSignature bool) string {
	if c == nil || noSignature {
		return ""
	}
	return c.Signature
}

// fileDigest is the SHA-256 of the regular file at path, or a word for why
// there is none: a file that is missing now and later is the same.
func fileDigest(path string) string {
	fi, err := os.Stat(path)
	switch {
	case err != nil:
		return "missing"
	case !fi.Mode().IsRegular():
		return "not a regular file"
	}
	f, err := os.Open(path)
	if err != nil {
		return "unreadable"
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "unreadable"
	}
	return hex.EncodeToString(h.Sum(nil))
}

// applyResult records how a publish attempt ended on its item. A
// slow-down leaves it waiting, with the reason as its result.
func applyResult(it *store.Item, res *dest.Result, pubErr error, now time.Time) {
	it.UpdatedAt = now
	if w, ok := dest.WaitOf(pubErr); ok && !w.Capped {
		it.Status, it.Result, it.URL = store.Waiting, dest.Redact(string(w.Reason)), ""
		return
	}
	if pubErr != nil {
		it.Status, it.Result, it.URL = store.Failed, dest.Redact(out.Plain(pubErr)), ""
		return
	}
	it.Status, it.Result, it.URL = store.Done, res.Detail, res.URL
	if res.Path != "" {
		it.Result = res.Path
	}
	if res.Warning != "" {
		it.Result += "; " + res.Warning
	}
}

func scheduleStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Tell the running scheduler to finish its round and exit",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			running, err := schedulerRuns()
			if err != nil {
				return err
			}
			if !running {
				out.P.Print("schedule stop", map[string]any{"action": "none_running"}, nil)
				return nil
			}
			if !g.dryRun {
				if err := store.WriteFileAtomic(store.Path(stopFile), []byte("stop\n"), 0o600); err != nil {
					return err
				}
			}
			out.P.Print("schedule stop", map[string]any{"action": "asked_to_stop"}, nil)
			return nil
		},
	}
}

// scrubSavedResults removes bot tokens from the results that an earlier
// version saved on failed items (it put the request URL in the error text)
// and from the audit log.
func scrubSavedResults() {
	warnScrub(errors.Join(scrubAuditLog(), scrubItemResults()))
}

func scrubItemResults() error {
	st, err := store.Load()
	if err != nil {
		return nil // the command loads the store too, and reports it
	}
	dirty := false
	for _, it := range st.Items {
		if dest.Redact(it.Result) != it.Result {
			dirty = true
		}
	}
	if !dirty || g.dryRun {
		return nil
	}
	return store.Update(func(s *store.State) error {
		for _, it := range s.Items {
			it.Result = dest.Redact(it.Result)
		}
		return nil
	})
}
