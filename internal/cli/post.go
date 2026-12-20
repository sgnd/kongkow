package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

func postCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "post",
		Short: "Manage local posts and publish them",
	}
	c.AddCommand(
		postDraftCmd(),
		postComposeCmd(),
		postListCmd(),
		postShowCmd(),
		postEditCmd(),
		postRmCmd(),
		postPublishCmd(),
		postScheduleCmd(),
		postQueueCmd(),
		postStatusCmd(),
		postCancelCmd(),
	)
	return c
}

func postDraftCmd() *cobra.Command {
	var title, body, bodyFile, collection, media, tags string
	var alt []string
	c := &cobra.Command{
		Use:   "draft NAME",
		Short: "Create a local post draft",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if err := store.CheckName("post", name); err != nil {
				return err
			}
			text, err := readBodyFlag(body, bodyFile)
			if err != nil {
				return err
			}
			if err := checkPostText(title, text, splitCSV(media), alt, splitCSV(tags), &store.Post{}); err != nil {
				return err
			}
			now := time.Now().UTC()
			err = store.Update(func(s *store.State) error {
				if s.Posts[name] != nil {
					return out.Errf(out.ExitConflict, "EXISTS", "change it with `kongkow post edit NAME`, or pick another name",
						"post %s already exists", out.Quote(name))
				}
				if collection != "" && s.Collections[collection] == nil {
					return out.Errf(out.ExitNotFound, "COLLECTION_NOT_FOUND",
						"check the name; `kongkow collection list` shows collections",
						"collection %s is not in the store", out.Quote(collection))
				}
				post := &store.Post{
					Name: name, Title: title, Body: text, Collection: collection,
					Media: splitCSV(media), Alt: alt, Tags: splitCSV(tags),
					CreatedAt: now, UpdatedAt: now,
				}
				if err := checkAlt(post); err != nil {
					return err
				}
				s.Posts[name] = post
				return nil
			})
			if err != nil {
				return err
			}
			st, _ := store.Load()
			audit(st, "post draft", true, map[string]any{"name": name})
			out.P.Print("post draft", map[string]any{"name": name, "action": "created"}, nil)
			return nil
		},
	}
	c.Flags().StringVar(&title, "title", "", "post title")
	c.Flags().StringVar(&body, "body", "", "post body")
	c.Flags().StringVar(&bodyFile, "body-file", "", "read body from a file")
	c.Flags().StringVar(&collection, "collection", "", "collection name")
	c.Flags().StringVar(&media, "media", "", "comma-separated local media paths")
	c.Flags().StringArrayVar(&alt, "alt", nil, "alt text for the images, once per image in --media order")
	c.Flags().StringVar(&tags, "tags", "", "comma-separated tags")
	return c
}

func postComposeCmd() *cobra.Command {
	// compose is an alias for draft with the same flags (person-friendly name)
	c := postDraftCmd()
	c.Use = "compose NAME"
	c.Short = "Compose a local post (same as draft)"
	return c
}

type postListResult struct {
	Posts []postRow `json:"posts"`
}

type postRow struct {
	Name       string   `json:"name"`
	Title      string   `json:"title,omitempty"`
	Collection string   `json:"collection,omitempty"`
	Media      []string `json:"media,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Bytes      int      `json:"bytes"`
}

func (r postListResult) Text(w *out.Lines) {
	if len(r.Posts) == 0 {
		w.Fixed("No posts yet: kongkow post draft NAME --body '...'\n")
		return
	}
	for _, p := range r.Posts {
		line := out.Sayf("%s  %s", store.ShowName(p.Name), p.Title)
		if p.Title == "" {
			line = out.Sayf("%s  %d bytes", store.ShowName(p.Name), p.Bytes)
		}
		if p.Collection != "" {
			line = out.Sayf("%s  [%s]", line, store.ShowName(p.Collection))
		}
		w.Linef("%s", line)
	}
}

func postListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List local posts",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := postListResult{Posts: []postRow{}}
			for _, p := range st.SortedPosts() {
				r.Posts = append(r.Posts, postRow{
					Name: p.Name, Title: p.Title, Collection: p.Collection,
					Media: p.Media, Tags: p.Tags, Bytes: len(p.Body),
				})
			}
			out.P.Print("post list", r, nil)
			return nil
		},
	}
}

func postShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show NAME",
		Short: "Show one post",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			p := st.Posts[args[0]]
			if p == nil {
				return out.Errf(out.ExitNotFound, "POST_NOT_FOUND",
					"check the name; `kongkow post list` shows posts",
					"post %s is not in the store", out.Quote(args[0]))
			}
			out.P.Print("post show", postView{p}, nil)
			return nil
		},
	}
}

// postView is a post as `post show` prints it: the JSON is the post as
// stored, and the text writes the body as the person's content, every row
// marked, so a body cannot draw a line that looks like kongkow's own. A
// long field is written whole on marked rows too (out.Lines.Record).
type postView struct{ *store.Post }

func (v postView) Text(w *out.Lines) {
	p := *v.Post
	p.Body = ""
	w.Record(&p)
	if v.Body != "" {
		w.Fixed("body:\n")
		w.Content(v.Body)
	}
}

// checkPostText refuses new text of a post that holds a control character
// (checkText, checkBody); text equal to what p holds can be set again.
func checkPostText(title, body string, media, alt, tags []string, p *store.Post) error {
	if err := checkText("title", title, p.Title); err != nil {
		return err
	}
	if err := checkBody(body, p.Body); err != nil {
		return err
	}
	if err := checkTexts("media", media, p.Media); err != nil {
		return err
	}
	if err := checkTexts("alt", alt, p.Alt); err != nil {
		return err
	}
	return checkTexts("tags", tags, p.Tags)
}

func postEditCmd() *cobra.Command {
	var title, body, bodyFile, collection, media, tags string
	var alt []string
	var setTitle, setBody, setCollection, setMedia, setTags bool
	c := &cobra.Command{
		Use:   "edit NAME",
		Short: "Edit a local post",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			setTitle = cmd.Flags().Changed("title")
			setBody = cmd.Flags().Changed("body") || cmd.Flags().Changed("body-file")
			setCollection = cmd.Flags().Changed("collection")
			setMedia = cmd.Flags().Changed("media")
			setTags = cmd.Flags().Changed("tags")
			text, err := readBodyFlag(body, bodyFile)
			if err != nil {
				return err
			}
			name := args[0]
			err = store.Update(func(s *store.State) error {
				p := s.Posts[name]
				if p == nil {
					return out.Errf(out.ExitNotFound, "POST_NOT_FOUND",
						"check the name; `kongkow post list` shows posts",
						"post %s is not in the store", out.Quote(name))
				}
				if err := checkPostText(title, text, splitCSV(media), alt, splitCSV(tags), p); err != nil {
					return err
				}
				if setTitle {
					p.Title = title
				}
				if setBody {
					p.Body = text
				}
				if setCollection {
					if collection != "" && s.Collections[collection] == nil {
						return out.Errf(out.ExitNotFound, "COLLECTION_NOT_FOUND",
							"check the name; `kongkow collection list` shows collections",
							"collection %s is not in the store", out.Quote(collection))
					}
					p.Collection = collection
				}
				if setMedia {
					p.Media = splitCSV(media)
					p.Alt = nil
				}
				if cmd.Flags().Changed("alt") {
					p.Alt = alt
				}
				if err := checkAlt(p); err != nil {
					return err
				}
				if setTags {
					p.Tags = splitCSV(tags)
				}
				p.UpdatedAt = time.Now().UTC()
				return nil
			})
			if err != nil {
				return err
			}
			st, _ := store.Load()
			audit(st, "post edit", true, map[string]any{"name": name})
			out.P.Print("post edit", map[string]any{"name": name, "action": "changed"}, nil)
			return nil
		},
	}
	c.Flags().StringVar(&title, "title", "", "post title")
	c.Flags().StringVar(&body, "body", "", "post body")
	c.Flags().StringVar(&bodyFile, "body-file", "", "read body from a file")
	c.Flags().StringVar(&collection, "collection", "", "collection name (empty clears)")
	c.Flags().StringVar(&media, "media", "", "comma-separated local media paths")
	c.Flags().StringArrayVar(&alt, "alt", nil, "alt text for the images, once per image in --media order")
	c.Flags().StringVar(&tags, "tags", "", "comma-separated tags")
	return c
}

func postRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm NAME",
		Short: "Remove a local post",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			err := store.Update(func(s *store.State) error {
				if s.Posts[name] == nil {
					return out.Errf(out.ExitNotFound, "POST_NOT_FOUND",
						"check the name; `kongkow post list` shows posts",
						"post %s is not in the store", out.Quote(name))
				}
				delete(s.Posts, name)
				return nil
			})
			if err != nil {
				return err
			}
			st, _ := store.Load()
			audit(st, "post rm", true, map[string]any{"name": name})
			out.P.Print("post rm", map[string]any{"name": name, "action": "removed"}, nil)
			return nil
		},
	}
}

func postPublishCmd() *cobra.Command {
	var to string
	c := &cobra.Command{
		Use:   "publish NAME",
		Short: "Publish a post to one or more destinations",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			names, err := destNames(to)
			if err != nil {
				return err
			}
			st, err := store.Load()
			if err != nil {
				return err
			}
			p := st.Posts[args[0]]
			if p == nil {
				return out.Errf(out.ExitNotFound, "POST_NOT_FOUND",
					"check the name; `kongkow post list` shows posts",
					"post %s is not in the store", out.Quote(args[0]))
			}
			content := contentOf(p)
			// Every destination is checked before anything is sent, so a
			// bad name or a too-long post never leaves a half-done publish.
			dests, err := checkDests(st, names, content, "publishing")
			if err != nil {
				return err
			}
			if g.dryRun {
				rows := []map[string]any{}
				for _, d := range dests {
					rows = append(rows, map[string]any{
						"name": p.Name, "dest": d.Name, "kind": d.Kind, "action": "would_publish",
					})
				}
				printPublish(rows)
				return nil
			}
			rows := []map[string]any{}
			failed := 0
			var lastErr error
			for _, d := range dests {
				res, err := dest.Publish(context.Background(), d, content, vault.ResolveFor)
				if err != nil {
					failed++
					lastErr = err
					audit(st, "post publish", false, map[string]any{"name": p.Name, "dest": d.Name, "error": dest.Redact(out.Plain(err))})
					rows = append(rows, map[string]any{
						"name": p.Name, "dest": d.Name, "kind": d.Kind, "action": "failed", "error": dest.Redact(out.Plain(err)),
					})
					continue
				}
				audit(st, "post publish", true, map[string]any{"name": p.Name, "dest": d.Name, "kind": d.Kind})
				rows = append(rows, publishedRow(p.Name, d, res))
			}
			if len(dests) == 1 && lastErr != nil {
				return lastErr
			}
			printPublish(rows)
			if failed > 0 {
				return exitCode(1) // the rows above say which destination failed and why
			}
			return nil
		},
	}
	c.Flags().StringVar(&to, "to", "", "destination name, or several separated by commas")
	return c
}

// printPublish prints one row as before, or all rows under "results".
func printPublish(rows []map[string]any) {
	if len(rows) == 1 {
		out.P.Print("post publish", rows[0], nil)
		return
	}
	out.P.Print("post publish", map[string]any{"results": rows}, nil)
}

// destNames splits --to A,B into names, without blanks or repeats.
func destNames(to string) ([]string, error) {
	var names []string
	seen := map[string]bool{}
	for _, n := range strings.Split(to, ",") {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		names = append(names, n)
	}
	if len(names) == 0 {
		return nil, out.Usage("need --to DEST (or --to A,B for several)")
	}
	return names, nil
}

// checkDests finds each destination and checks its target and secret,
// protection and length.
func checkDests(s *store.State, names []string, c dest.Content, doing string) ([]*store.Dest, error) {
	var ds []*store.Dest
	for _, n := range names {
		d := s.Dests[n]
		if d == nil {
			return nil, out.Errf(out.ExitNotFound, "DEST_NOT_FOUND",
				"check the name; `kongkow dest list` shows destinations",
				"destination %s is not in the store", out.Quote(n))
		}
		if err := validateDestKind(d.Kind, d.Target, d.SecretRef); err != nil {
			return nil, err
		}
		if err := protectDest(d, doing); err != nil {
			return nil, err
		}
		if err := checkLength(d, c); err != nil {
			return nil, err
		}
		if err := checkMedia(d, c); err != nil {
			return nil, err
		}
		ds = append(ds, d)
	}
	return ds, nil
}

func postScheduleCmd() *cobra.Command {
	var to, at string
	c := &cobra.Command{
		Use:   "schedule NAME",
		Short: "Schedule a local publish job (one per destination)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if at == "" {
				return out.Usage("need --to DEST and --at TIME")
			}
			names, err := destNames(to)
			if err != nil {
				return err
			}
			when, err := parseTime(at)
			if err != nil {
				return err
			}
			var rows []map[string]any
			err = store.Update(func(s *store.State) error {
				p := s.Posts[args[0]]
				if p == nil {
					return out.Errf(out.ExitNotFound, "POST_NOT_FOUND",
						"check the name; `kongkow post list` shows posts",
						"post %s is not in the store", out.Quote(args[0]))
				}
				content := contentOf(p)
				dests, err := checkDests(s, names, content, "scheduling a publish")
				if err != nil {
					return err
				}
				rows, err = addJobs(s, args[0], dests, func(*store.Dest) (time.Time, error) { return when, nil })
				return err
			})
			if err != nil {
				return err
			}
			printJobs("post schedule", rows)
			return nil
		},
	}
	c.Flags().StringVar(&to, "to", "", "destination name, or several separated by commas")
	c.Flags().StringVar(&at, "at", "", "when to publish (RFC3339 or 2006-01-02 15:04)")
	return c
}

type jobRow struct {
	ID     string    `json:"id"`
	Post   string    `json:"post"`
	Dest   string    `json:"dest"`
	At     time.Time `json:"at"`
	Status string    `json:"status"`
	Result string    `json:"result,omitempty"`
	URL    string    `json:"url,omitempty"`
}

type statusResult struct {
	Jobs    []jobRow `json:"jobs"`
	Ran     []jobRow `json:"ran,omitempty"`
	Pending int      `json:"pending"`
}

func (r statusResult) Text(w *out.Lines) {
	if len(r.Ran) > 0 {
		w.Fixed("Ran:\n")
		for _, j := range r.Ran {
			w.Linef("  %s", jobLine(j, false))
		}
	}
	if len(r.Jobs) == 0 {
		w.Fixed("No jobs.\n")
		return
	}
	for _, j := range r.Jobs {
		w.Linef("%s", jobLine(j, true))
	}
}

// jobLine is one job for people: what it was, when, how it ended, and the
// proof (the live link, the file, or the reason it failed), each value
// shown by out.Show.
func jobLine(j jobRow, withTime bool) out.Said {
	line := out.Sayf("%s  %s → %s  %s", j.ID, store.ShowName(j.Post), store.ShowName(j.Dest), j.Status)
	if withTime {
		line = out.Sayf("%s  %s → %s  %s  %s", j.ID, store.ShowName(j.Post), store.ShowName(j.Dest), out.Time(j.At, "2006-01-02 15:04"), j.Status)
	}
	switch {
	case j.URL != "":
		line = out.Sayf("%s  %s", line, j.URL)
	case j.Result != "" && j.Status != store.JobPending:
		line = out.Sayf("%s  %s", line, dest.Redact(j.Result))
	}
	return line
}

// publishedRow is the row `post publish` prints for one destination.
func publishedRow(post string, d *store.Dest, res *dest.Result) map[string]any {
	row := map[string]any{
		"name": post, "dest": d.Name, "kind": d.Kind, "action": "published",
		"path": res.Path, "detail": res.Detail, "target": res.Target,
	}
	if res.URL != "" {
		row["url"] = res.URL
	}
	return row
}

// applyResult records how a publish attempt ended on its job.
func applyResult(j *store.Job, res *dest.Result, pubErr error, now time.Time) {
	j.UpdatedAt = now
	if pubErr != nil {
		j.Status, j.Result, j.URL = store.JobFailed, dest.Redact(out.Plain(pubErr)), ""
		return
	}
	j.Status, j.Result, j.URL = store.JobDone, res.Detail, res.URL
	if res.Path != "" {
		j.Result = res.Path
	}
}

func rowOf(j *store.Job) jobRow {
	return jobRow{ID: j.ID, Post: j.Post, Dest: j.Dest, At: j.At, Status: j.Status, Result: dest.Redact(j.Result), URL: j.URL}
}

// scrubSavedResults removes bot tokens from the results that an earlier
// version saved on failed jobs (it put the request URL in the error text).
func scrubSavedResults() {
	warnScrub(errors.Join(scrubAuditLog(), scrubJobResults()))
}

func scrubJobResults() error {
	st, err := store.Load()
	if err != nil {
		return nil // the command loads the store too, and reports it
	}
	dirty := false
	for _, j := range st.Jobs {
		if dest.Redact(j.Result) != j.Result {
			dirty = true
		}
	}
	if !dirty || g.dryRun {
		return nil
	}
	return store.Update(func(s *store.State) error {
		for _, j := range s.Jobs {
			j.Result = dest.Redact(j.Result)
		}
		return nil
	})
}

func postStatusCmd() *cobra.Command {
	var run bool
	var every time.Duration
	c := &cobra.Command{
		Use:   "status",
		Short: "Show scheduled publish jobs (optionally run due ones)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if every != 0 {
				if !run {
					return out.Usage("--every needs --run")
				}
				if every < minEvery {
					return out.Usage("--every must be at least %s", minEvery)
				}
				if g.dryRun {
					return out.Usage("--every does not combine with --dry-run")
				}
				ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
				defer stop()
				scrubSavedResults()
				return watchJobs(ctx, every)
			}
			scrubSavedResults()
			var ran []jobRow
			if run && !g.dryRun {
				var err error
				ran, err = runDueJobs()
				if err != nil {
					return err
				}
				printNotices(ran)
			}
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := statusResult{Jobs: []jobRow{}, Ran: ran}
			for _, j := range st.SortedJobs() {
				r.Jobs = append(r.Jobs, rowOf(j))
				if j.Status == store.JobPending {
					r.Pending++
				}
			}
			if g.dryRun && run {
				out.P.Print("post status", map[string]any{"action": "would_run_due", "pending": r.Pending, "jobs": r.Jobs}, nil)
				return nil
			}
			out.P.Print("post status", r, nil)
			for _, j := range ran {
				if j.Status == store.JobFailed {
					return exitCode(1) // the envelope above lists which job failed and why
				}
			}
			return nil
		},
	}
	c.Flags().BoolVar(&run, "run", false, "publish jobs whose --at time has passed")
	c.Flags().DurationVar(&every, "every", 0, "with --run: keep running, checking this often (like 1m); stop with Ctrl-C")
	return c
}

// minEvery keeps a watch loop from hammering the store; tests lower it.
var minEvery = 10 * time.Second

// watchJobs runs due jobs now and then every interval until ctx ends. It
// prints one envelope per round in which a job ran; a failed job does not
// stop the loop, a broken store does.
func watchJobs(ctx context.Context, every time.Duration) error {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		ran, err := runDueJobs()
		if err != nil {
			return err
		}
		if len(ran) > 0 {
			out.P.Print("post status", statusResult{Jobs: []jobRow{}, Ran: ran}, nil)
			printNotices(ran)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func runDueJobs() ([]jobRow, error) {
	st, err := store.Load()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var due []string
	for _, j := range st.SortedJobs() {
		if j.Status == store.JobPending && !j.At.After(now) {
			due = append(due, j.ID)
		}
	}
	var ran []jobRow
	for _, id := range due {
		st, err = store.Load()
		if err != nil {
			return ran, err
		}
		j := st.Jobs[id]
		if j == nil {
			continue
		}
		p := st.Posts[j.Post]
		d := st.Dests[j.Dest]
		row := jobRow{ID: j.ID, Post: j.Post, Dest: j.Dest, At: j.At}
		if p == nil || d == nil {
			_ = store.Update(func(s *store.State) error {
				jj := s.Jobs[id]
				if jj == nil {
					return nil
				}
				jj.Status = store.JobFailed
				jj.Result = "post or destination missing"
				jj.UpdatedAt = time.Now().UTC()
				return nil
			})
			row.Status = store.JobFailed
			row.Result = "post or destination missing"
			ran = append(ran, row)
			continue
		}
		if err := protectDest(d, "publishing"); err != nil {
			row.Status = store.JobFailed
			row.Result = out.Plain(err)
			ran = append(ran, row)
			continue
		}
		claimed := false
		if err := store.Update(func(s *store.State) error {
			jj := s.Jobs[id]
			if jj == nil || jj.Status != store.JobPending {
				return nil
			}
			jj.Status = store.JobRunning
			jj.UpdatedAt = time.Now().UTC()
			claimed = true
			return nil
		}); err != nil {
			return ran, err
		}
		if !claimed {
			continue
		}
		res, pubErr := dest.Publish(context.Background(), d, contentOf(p), vault.ResolveFor)
		_ = store.Update(func(s *store.State) error {
			jj := s.Jobs[id]
			if jj == nil {
				return nil
			}
			applyResult(jj, res, pubErr, time.Now().UTC())
			return nil
		})
		if pubErr != nil {
			row.Status = store.JobFailed
			row.Result = dest.Redact(out.Plain(pubErr))
			audit(st, "post status --run", false, map[string]any{"id": id, "error": dest.Redact(out.Plain(pubErr))})
		} else {
			row.Status = store.JobDone
			row.Result = res.Detail
			row.URL = res.URL
			if res.Path != "" {
				row.Result = res.Path
			}
			audit(st, "post status --run", true, map[string]any{"id": id, "dest": d.Name})
		}
		ran = append(ran, row)
	}
	return ran, nil
}

func newJobID() (string, error) {
	id, err := storeNewID()
	if err != nil {
		return "", err
	}
	if len(id) > 12 {
		id = id[:12]
	}
	return "job_" + id, nil
}

func postCancelCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cancel JOB",
		Short: "Cancel a pending or stuck scheduled publish",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id := args[0]
			err := store.Update(func(s *store.State) error {
				j := s.Jobs[id]
				if j == nil {
					return out.Errf(out.ExitNotFound, "JOB_NOT_FOUND",
						"check the id; `kongkow post status` shows jobs",
						"job %s is not in the store", out.Quote(id))
				}
				if j.Status != store.JobPending && !isStale(j) {
					return out.Errf(out.ExitConflict, "JOB_NOT_PENDING",
						"only a pending job, or one stuck running (see `kongkow doctor`), can be cancelled",
						"job %s is %s", out.Quote(id), j.Status)
				}
				j.Status = store.JobCancelled
				j.UpdatedAt = time.Now().UTC()
				return nil
			})
			if err != nil {
				return err
			}
			st, _ := store.Load()
			audit(st, "post cancel", true, map[string]any{"id": id})
			out.P.Print("post cancel", map[string]any{"id": id, "action": "cancelled"}, nil)
			return nil
		},
	}
}

// staleAfter is how long a job may stay running before doctor calls it
// stuck. A publish takes seconds; this leaves room for a slow network.
const staleAfter = 10 * time.Minute

func isStale(j *store.Job) bool {
	return j.Status == store.JobRunning && time.Since(j.UpdatedAt) > staleAfter
}

func staleJobs(st *store.State) []string {
	var ids []string
	for _, j := range st.SortedJobs() {
		if isStale(j) {
			ids = append(ids, j.ID)
		}
	}
	return ids
}

// checkLength refuses a post that is too long for d's network, before
// anything is sent or scheduled.
func checkLength(d *store.Dest, c dest.Content) error {
	if err := dest.CheckLength(d, c); err != nil {
		return out.Errf(out.ExitUsage, "POST_TOO_LONG",
			"shorten the post with `kongkow post edit NAME`", "%v", err)
	}
	return nil
}

// checkMedia refuses media d's network cannot take, before anything is sent.
func checkMedia(d *store.Dest, c dest.Content) error {
	if err := dest.CheckMedia(d, c); err != nil {
		return out.Errf(out.ExitUsage, "MEDIA_NOT_ALLOWED",
			"change the images with `kongkow post edit NAME --media a.jpg,b.png`", "%v", err)
	}
	return nil
}

// addJobs adds one pending job per destination, at the time at gives it.
func addJobs(s *store.State, post string, dests []*store.Dest, at func(*store.Dest) (time.Time, error)) ([]map[string]any, error) {
	var rows []map[string]any
	now := time.Now().UTC()
	for _, d := range dests {
		when, err := at(d)
		if err != nil {
			return nil, err
		}
		id, err := newJobID()
		if err != nil {
			return nil, err
		}
		s.Jobs[id] = &store.Job{
			ID: id, Post: post, Dest: d.Name, At: when.UTC(),
			Status: store.JobPending, CreatedAt: now, UpdatedAt: now,
		}
		rows = append(rows, map[string]any{
			"id": id, "post": post, "dest": d.Name, "at": when.UTC(), "action": "scheduled",
		})
	}
	return rows, nil
}

// printJobs audits and prints new jobs: one row as before, several under "jobs".
func printJobs(command string, rows []map[string]any) {
	st, _ := store.Load()
	for _, r := range rows {
		audit(st, command, true, map[string]any{"id": r["id"], "post": r["post"], "dest": r["dest"], "at": r["at"]})
	}
	if len(rows) == 1 {
		out.P.Print(command, rows[0], nil)
		return
	}
	out.P.Print(command, map[string]any{"jobs": rows}, nil)
}

// contentOf is what a post sends to a destination.
func contentOf(p *store.Post) dest.Content {
	return dest.Content{Name: p.Name, Title: p.Title, Body: p.Body, Media: p.Media, Alt: p.Alt}
}

// checkAlt refuses more alt texts than images.
func checkAlt(p *store.Post) error {
	if len(p.Alt) > len(p.Media) {
		return out.Usage("%d --alt texts for %d images; give one --alt per --media file, in order", len(p.Alt), len(p.Media))
	}
	return nil
}
