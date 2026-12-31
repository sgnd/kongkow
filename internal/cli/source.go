package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// A source is a web feed whose new items become posts
// (docs/design/posts-from-feed.md).

// minSourceEvery is the shortest time between two reads of one feed, so
// Kongkow stays polite to the site; tests lower it.
var minSourceEvery = 15 * time.Minute

// maxSourcePosts is the most posts one read makes. A feed that changes the
// key of every item at once would else send WebFeedItems posts per read.
const maxSourcePosts = 10

// defaultSourceEvery is how often the scheduler reads a feed unless
// --every says otherwise.
const defaultSourceEvery = time.Hour

// fetchWebFeed reads a feed. Tests replace it.
var fetchWebFeed = dest.FetchWebFeed

func sourceCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "source",
		Short: "Turn the new items of an RSS or Atom feed into posts",
		Long: `A source is an RSS 2.0 or Atom feed. The scheduler reads it every --every
and turns each item it has not seen into a post (the item's title and link),
published to the source's channels, or kept with --no-publish. The first read takes
the items there are and posts none, so adding a feed does not flood.`,
	}
	c.AddCommand(sourceAddCmd(), sourceListCmd(), sourceShowCmd(), sourcePullCmd(), sourceRemoveCmd())
	return c
}

func sourceNotFound(name string) error {
	return out.Errf(out.ExitNotFound, "SOURCE_NOT_FOUND",
		"check the name; `kongkow source list` shows sources",
		"source %s is not in the store", store.ShowName(name))
}

func sourceAddCmd() *cobra.Command {
	var url, to, notes string
	var noPublish bool
	var every time.Duration
	c := &cobra.Command{
		Use:   "add NAME",
		Short: "Add a feed whose new items become posts published to --to channels",
		Long: `Adds an RSS 2.0 or Atom feed. It is read by the scheduler every --every
(at least 15 minutes, default 1 hour), or now with ` + "`kongkow source pull NAME`" + `.
Nothing is fetched when it is added. The first read takes the items there
are and posts none; from then on each new item becomes a post with its
title and link, published to the channels of --to; with --no-publish the
posts are kept and nothing is sent. A post is never sent by itself to a
protected channel: it is kept for a person to publish. A protected channel in --to needs a person's --yes, and
an AI agent cannot add one.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := store.CheckName("source", name); err != nil {
				return err
			}
			if strings.TrimSpace(url) == "" {
				return out.Usage("need --url with the address of the feed")
			}
			if err := checkText("url", url, ""); err != nil {
				return err
			}
			if err := dest.CheckWebFeedURL(url); err != nil {
				return out.Usage("--url: %v", err)
			}
			if err := checkText("notes", notes, ""); err != nil {
				return err
			}
			if every < minSourceEvery {
				return out.Usage("--every must be at least %s, so the site is read politely", minSourceEvery)
			}
			names, err := targetNames(to)
			if err != nil {
				return err
			}
			err = store.Update(func(s *store.State) error {
				if s.Sources[name] != nil {
					return exists("source", name, "pick another name, or remove it with `kongkow source remove NAME`")
				}
				for _, n := range names {
					if strings.HasPrefix(n, "@") {
						return out.Usage("--to takes channel names; a source does not take a group")
					}
					c := s.Channels[n]
					if c == nil {
						return channelNotFound(n)
					}
					if err := checkChannel(c); err != nil {
						return err
					}
					if err := protectChannel(cmd, c, "a feed that posts to it"); err != nil {
						return err
					}
				}
				now := time.Now().UTC()
				s.Sources[name] = &store.Source{
					Name: name, URL: url, To: names, NoPublish: noPublish, Every: int(every / time.Minute),
					Notes: notes, CreatedAt: now, UpdatedAt: now,
				}
				return nil
			})
			if err != nil {
				return err
			}
			audit("source add", true, map[string]any{"name": name, "to": names, "no_publish": noPublish})
			out.P.Print("source add", map[string]any{"name": name, "action": "added"}, nil)
			return nil
		},
	}
	c.Flags().StringVar(&url, "url", "", "the https address of the RSS or Atom feed")
	c.Flags().StringVar(&to, "to", "", "channel names separated by commas")
	c.Flags().BoolVar(&noPublish, "no-publish", false, "keep the posts the feed makes; send nothing")
	c.Flags().DurationVar(&every, "every", defaultSourceEvery, "how often the scheduler reads the feed, at least 15m")
	c.Flags().StringVar(&notes, "notes", "", "free text")
	return depends(c)
}

type sourceRow struct {
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	To        []string  `json:"to"`
	NoPublish bool      `json:"no_publish"`
	LastCheck time.Time `json:"last_check,omitzero"`
	LastError string    `json:"last_error,omitempty"`
}

type sourceListResult struct {
	Sources []sourceRow `json:"sources"`
}

func (r sourceListResult) Text(w *out.Lines) {
	if len(r.Sources) == 0 {
		w.Fixed("No sources yet: kongkow source add NAME --url URL --to CHANNEL\n")
		return
	}
	for _, v := range r.Sources {
		line := out.Sayf("%s  %s → %s", store.ShowName(v.Name), v.URL, out.List(v.To))
		if v.NoPublish {
			line = out.Sayf("%s  no-publish", line)
		}
		if v.LastError != "" {
			line = out.Sayf("%s  failed: %s", line, noticeText(v.LastError))
		}
		w.Fullf("%s", line)
	}
}

func sourceListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List sources",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := sourceListResult{Sources: []sourceRow{}}
			for _, v := range st.SortedSources() {
				r.Sources = append(r.Sources, sourceRow{Name: v.Name, URL: v.URL, To: v.To, NoPublish: v.NoPublish, LastCheck: v.LastCheck, LastError: v.LastError})
			}
			out.P.Print("source list", r, nil)
			return nil
		},
	}
}

// sourceView is a source as `source show` prints it: the count of items
// seen, not their digests.
type sourceView struct {
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	To        []string  `json:"to"`
	NoPublish bool      `json:"no_publish"`
	Every     int       `json:"every_minutes"`
	Seeded    bool      `json:"seeded"`
	Seen      int       `json:"seen"`
	Posted    int       `json:"posted"`
	More      bool      `json:"more"`
	LastCheck time.Time `json:"last_check,omitzero"`
	LastError string    `json:"last_error,omitempty"`
	Notes     string    `json:"notes,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (v sourceView) Text(w *out.Lines) { w.Record(v) }

func sourceShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show NAME",
		Short: "Show one source: its feed, channels, last read, last error and the items seen",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			v := st.Sources[args[0]]
			if v == nil {
				return sourceNotFound(args[0])
			}
			out.P.Print("source show", sourceView{
				Name: v.Name, URL: v.URL, To: v.To, NoPublish: v.NoPublish, Every: v.Every, Seeded: v.Seeded,
				Seen: len(v.Seen), Posted: v.Posted, More: v.More, LastCheck: v.LastCheck, LastError: v.LastError,
				Notes: v.Notes, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
			}, nil)
			return nil
		},
	}
}

func sourceRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove NAME",
		Aliases: []string{"rm"},
		Short:   "Forget a source; the posts it made stay",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			err := store.Update(func(s *store.State) error {
				if s.Sources[name] == nil {
					return sourceNotFound(name)
				}
				delete(s.Sources, name)
				return nil
			})
			if err != nil {
				return err
			}
			audit("source remove", true, map[string]any{"name": name})
			out.P.Print("source remove", map[string]any{"name": name, "action": "removed"}, nil)
			return nil
		},
	}
}

// sourceResult is what one read of a source did, or would do in a dry
// run.
type sourceResult struct {
	Source string `json:"source"`
	// Status: seeded (the first read: items taken, none posted), read,
	// not_modified, failed; would_seed and would_read in a dry run.
	Status string `json:"status"`
	New    int    `json:"new"`
	// More: the feed held more than one read takes; the newest were read.
	More    bool         `json:"more,omitempty"`
	Posts   []sourcePost `json:"posts"`
	Skipped []sourceSkip `json:"skipped,omitempty"`
	Error   string       `json:"error,omitempty"`
}

// sourcePost is one post a read made: the channels it is scheduled to
// now, and the channels it is not sent to, each with the reason.
type sourcePost struct {
	Post      string    `json:"post"`
	Title     string    `json:"title,omitempty"`
	Link      string    `json:"link"`
	Scheduled []string  `json:"scheduled"`
	NotSent   []notSent `json:"not_sent,omitempty"`
	Text      string    `json:"text,omitempty"` // a dry run: the text of the post
}

type notSent struct {
	Channel string `json:"channel"`
	Reason  string `json:"reason"`
}

// sourceSkip is a new item that gave no post, and why.
type sourceSkip struct {
	Title  string `json:"title,omitempty"`
	Reason string `json:"reason"`
}

func (r sourceResult) Text(w *out.Lines) {
	switch r.Status {
	case "failed":
		w.Fullf("%s  failed: %s", store.ShowName(r.Source), noticeText(r.Error))
		return
	case "seeded", "would_seed":
		w.Linef("%s  %s: %s taken, none posted (the first read)", store.ShowName(r.Source), out.Sayf("%s", r.Status), countOf(r.New, "item"))
		return
	case "not_modified":
		w.Linef("%s  not changed since the last read", store.ShowName(r.Source))
		return
	}
	w.Linef("%s  %s: %s", store.ShowName(r.Source), out.Sayf("%s", r.Status), countOf(r.New, "new item"))
	for _, p := range r.Posts {
		w.Linef("  post %s  %s", store.ShowName(p.Post), p.Link)
		if len(p.Scheduled) > 0 {
			w.Linef("    scheduled now to %s", out.List(p.Scheduled))
		}
		for _, d := range p.NotSent {
			w.Fullf("    not sent to %s: %s", store.ShowName(d.Channel), noticeText(d.Reason))
		}
		if p.Text != "" {
			w.Content(p.Text)
		}
	}
	for _, s := range r.Skipped {
		w.Fullf("  skipped %s: %s", s.Title, noticeText(s.Reason))
	}
}

func sourcePullCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pull NAME",
		Short: "Read a source now and turn its new items into posts; --dry-run shows them and posts nothing",
		Long: `Reads the feed now, at most once in 15 minutes, and turns each item not seen
before into a post, scheduled now to the source's channels: the scheduler
sends it on its next round, under the rules of ` + "`kongkow post publish`" + `
(length, signature, protected channels). The first read takes the items
there are and posts none. --dry-run reads the feed and shows what would be
posted, and changes nothing: it records no read, so it does not count
toward the 15 minutes.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			src := st.Sources[args[0]]
			if src == nil {
				return sourceNotFound(args[0])
			}
			now := time.Now().UTC()
			if wait := src.LastCheck.Add(minSourceEvery).Sub(now); !src.LastCheck.IsZero() && wait > 0 {
				return out.Errf(out.ExitConflict, "SOURCE_TOO_SOON",
					out.Sayf("read it again after %s; the scheduler reads it every %d minutes", out.Time(src.LastCheck.Add(minSourceEvery), "15:04"), src.Every),
					"source %s was read less than %s ago", store.ShowName(src.Name), minSourceEvery)
			}
			r, err := readSource(cmd.Context(), src.Name, now)
			if err != nil {
				return err
			}
			if r.Status == "failed" {
				audit("source pull", false, map[string]any{"name": src.Name, "error": r.Error})
				return out.Errf(out.ExitError, "ERROR", "check the address with `kongkow source show NAME`; the scheduler tries again at its next read",
					"source %s could not be read: %s", store.ShowName(src.Name), r.Error)
			}
			audit("source pull", true, map[string]any{"name": src.Name, "new": r.New, "posts": len(r.Posts)})
			out.P.Print("source pull", r, nil)
			return nil
		},
	}
}

// itemDigest is how a source remembers an item: a digest of its key, so
// the store keeps a fixed size per item whatever the feed sends.
func itemDigest(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:16])
}

// readSource reads source name once and records what it took: each new
// item becomes a post, scheduled now to each channel of the source that
// takes it. The fetch runs outside the store's lock; the items
// seen are read again inside it, so two reads at once post an item once.
// A dry run (g.dryRun) writes nothing.
func readSource(ctx context.Context, name string, now time.Time) (sourceResult, error) {
	st, err := store.Load()
	if err != nil {
		return sourceResult{}, err
	}
	src := st.Sources[name]
	if src == nil {
		return sourceResult{}, sourceNotFound(name)
	}
	r := sourceResult{Source: name, Posts: []sourcePost{}}
	feed, fetchErr := fetchWebFeed(ctx, src.URL, src.ETag, src.LastModified)
	err = store.Update(func(s *store.State) error {
		cur := s.Sources[name]
		if cur == nil {
			return sourceNotFound(name)
		}
		cur.LastCheck, cur.UpdatedAt = now, now
		if fetchErr != nil {
			r.Status, r.Error = "failed", dest.Redact(out.Plain(fetchErr))
			cur.LastError = r.Error
			return nil
		}
		cur.LastError = ""
		cur.ETag, cur.LastModified = feed.ETag, feed.LastModified
		if feed.NotModified {
			r.Status = "not_modified"
			return nil
		}
		cur.More, r.More = feed.More, feed.More
		takeItems(s, cur, feed.Items, now, &r)
		return nil
	})
	return r, err
}

// takeItems marks the new items of a read as seen, oldest first, and makes
// a post of each unless this is the first read.
func takeItems(s *store.State, src *store.Source, items []dest.WebFeedItem, now time.Time, r *sourceResult) {
	seen := map[string]bool{}
	for _, d := range src.Seen {
		seen[d] = true
	}
	first := !src.Seeded
	for i := len(items) - 1; i >= 0; i-- { // a feed lists the newest first
		it := items[i]
		d := itemDigest(it.Key)
		if seen[d] {
			continue
		}
		seen[d] = true
		src.Seen = append(src.Seen, d)
		r.New++
		if first {
			continue
		}
		if it.Skip != "" {
			r.Skipped = append(r.Skipped, sourceSkip{Title: it.Title, Reason: it.Skip})
			continue
		}
		if len(r.Posts) == maxSourcePosts {
			r.Skipped = append(r.Skipped, sourceSkip{Title: it.Title, Reason: "more than 10 new items in one read; the newest are left out"})
			continue
		}
		r.Posts = append(r.Posts, feedPost(s, src, it, d, now))
	}
	if n := len(src.Seen) - store.SourceSeenMax; n > 0 {
		src.Seen = slices.Clone(src.Seen[n:])
	}
	src.Seeded = true
	src.Posted += len(r.Posts)
	switch {
	case first && g.dryRun:
		r.Status = "would_seed"
	case first:
		r.Status = "seeded"
	case g.dryRun:
		r.Status = "would_read"
	default:
		r.Status = "read"
	}
}

// feedPost saves item it of src as a post and schedules it now to each
// channel of src, under the checks of `post publish`. A channel is left
// out when the source has --no-publish, when it is protected (no person
// said yes to this post), or when the post does not pass its check; the
// post stays for a person to publish.
func feedPost(s *store.State, src *store.Source, it dest.WebFeedItem, digest string, now time.Time) sourcePost {
	body := it.Link
	if it.Title != "" {
		body = it.Title + "\n" + it.Link
	}
	name := feedPostName(s, src.Name, digest)
	p := &store.Post{Name: name, Title: it.Title, Body: body, Notes: "from source " + src.Name, CreatedAt: now, UpdatedAt: now}
	s.Posts[name] = p
	sp := sourcePost{Post: name, Title: it.Title, Link: it.Link, Scheduled: []string{}}
	if g.dryRun {
		sp.Text = body
	}
	for _, n := range src.To {
		c := s.Channels[n]
		reason := ""
		switch {
		case c == nil:
			reason = "the channel is no longer there"
		case src.NoPublish:
			reason = "the source has --no-publish"
		case c.Protected:
			reason = "the channel is protected; a person publishes it with `kongkow post publish NAME --to CHANNEL --yes`"
		default:
			if err := checkChannel(c); err != nil {
				reason = out.Plain(err)
			} else if err := checkLength(c, contentFor(p, c, false), false); err != nil {
				reason = out.Plain(err)
			}
		}
		if reason != "" {
			sp.NotSent = append(sp.NotSent, notSent{Channel: n, Reason: reason})
			continue
		}
		id, err := newItemID()
		if err != nil {
			sp.NotSent = append(sp.NotSent, notSent{Channel: n, Reason: "no ID for the scheduled item: " + out.Plain(err)})
			continue
		}
		s.Items[id] = &store.Item{ID: id, Post: name, Channel: n, At: now, Status: store.Pending, HeldBy: store.HeldLocal, Parts: freshParts(1), CreatedAt: now, UpdatedAt: now}
		sp.Scheduled = append(sp.Scheduled, n)
	}
	return sp
}

// feedPostName is a free post name for an item of source src: the source's
// name and the start of the item's digest.
func feedPostName(s *store.State, src, digest string) string {
	if len(src) > 40 {
		src = strings.TrimRight(src[:40], "-_")
	}
	for n := 8; ; n += 4 {
		name := src + "-" + digest[:min(n, len(digest))]
		if s.Posts[name] == nil || n >= len(digest) {
			return name
		}
	}
}

// dueSources are the sources the scheduler reads this round: never read,
// or read at least their --every ago (and never less than the minimum).
func dueSources(st *store.State, now time.Time) []string {
	var names []string
	for _, v := range st.SortedSources() {
		every := max(time.Duration(v.Every)*time.Minute, minSourceEvery)
		if v.LastCheck.IsZero() || !now.Before(v.LastCheck.Add(every)) {
			names = append(names, v.Name)
		}
	}
	return names
}

// readDueSources reads each due source once; a failed read is recorded on
// the source and said in a NOTICE line, and does not stop the round. A
// source removed meanwhile is skipped; only a store error stops it.
func readDueSources(ctx context.Context) ([]sourceResult, error) {
	st, err := store.Load()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var rs []sourceResult
	for _, name := range dueSources(st, now) {
		r, err := readSource(ctx, name, now)
		var gone *out.Error
		if errors.As(err, &gone) && gone.Code == "SOURCE_NOT_FOUND" {
			continue // removed while the round ran
		}
		if err != nil {
			return rs, err
		}
		if r.Status == "failed" {
			out.Notef(os.Stderr, "NOTICE: source %s could not be read: %s. See `kongkow source show NAME`; the scheduler tries again at its next read.",
				store.ShowName(name), noticeText(r.Error))
			audit("source pull", false, map[string]any{"name": name, "error": r.Error})
		} else {
			audit("source pull", true, map[string]any{"name": name, "new": r.New, "posts": len(r.Posts)})
		}
		rs = append(rs, r)
	}
	return rs, nil
}
