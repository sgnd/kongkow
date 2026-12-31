package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

func postCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "post",
		Short: "Write posts and publish them",
	}
	c.AddCommand(postCreateCmd(), postEditCmd(), postListCmd(), postShowCmd(), postRenameCmd(), postRemoveCmd(), postPublishCmd())
	return c
}

// postFlags are the flags of `create` and `edit`.
type postFlags struct {
	title, body, bodyFile, media, tags, group string
	alt                                       []string
	forChannel                                string // edit only
	noMedia                                   bool   // edit only, with --for
}

func (f *postFlags) bind(c *cobra.Command, edit bool) {
	c.Flags().StringVar(&f.title, "title", "", "title")
	c.Flags().StringVar(&f.body, "body", "", "the text of the post")
	c.Flags().StringVar(&f.bodyFile, "body-file", "", "read the text from a file; - reads stdin; not with --body")
	c.Flags().StringVar(&f.media, "media", "", "comma-separated image files, up to 4; each must be there and be a JPEG, PNG, GIF or WebP image, and is kept as a full path. "+
		"A network may take fewer types, which is checked before anything is sent; a folder channel lists the paths")
	c.Flags().StringArrayVar(&f.alt, "alt", nil, "alt text, once per image, in --media order")
	c.Flags().StringVar(&f.tags, "tags", "", "comma-separated tags")
	group := "put the post in this group"
	if edit {
		group += "; empty takes it out of every group"
	}
	c.Flags().StringVar(&f.group, "group", "", group)
	if edit {
		c.Flags().StringVar(&f.forChannel, "for", "", "with --body or --body-file, --media, --alt or --no-media: the text or images sent to this channel instead of the post's; an empty text or --media '' clears them")
		c.Flags().BoolVar(&f.noMedia, "no-media", false, "with --for: this channel gets no images while the post has some")
	}
}

// readBody is the text --body or --body-file gives. The two exclude each
// other: neither wins silently.
func readBody(cmd *cobra.Command, f *postFlags) (string, error) {
	if cmd.Flags().Changed("body") && cmd.Flags().Changed("body-file") {
		return "", out.Usage("--body and --body-file exclude each other; give the text one way")
	}
	switch f.bodyFile {
	case "":
		return f.body, nil
	case "-":
		b, err := io.ReadAll(io.LimitReader(os.Stdin, maxBody+1))
		if err != nil {
			return "", err
		}
		if len(b) > maxBody {
			return "", out.Usage("the text on stdin is longer than %d bytes", maxBody)
		}
		return string(b), nil
	}
	return readBodyFlag("", f.bodyFile)
}

// maxBody is the longest text a post takes from stdin.
const maxBody = 1 << 20

func postCreateCmd() *cobra.Command {
	var f postFlags
	c := &cobra.Command{
		Use:   "create NAME",
		Short: "Save a new post",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := store.CheckName("post", name); err != nil {
				return err
			}
			text, err := readBody(cmd, &f)
			if err != nil {
				return err
			}
			if emptyPost(f.title, text, splitCSV(f.media)) {
				return out.Usage("a post needs a --title, a text (--body or --body-file) or --media")
			}
			if err := checkPostText(f.title, text, splitCSV(f.media), f.alt, splitCSV(f.tags), &store.Post{}); err != nil {
				return err
			}
			media, err := mediaFiles(splitCSV(f.media))
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			err = store.Update(func(s *store.State) error {
				if s.Posts[name] != nil {
					return exists("post", name, "change it with `kongkow post edit NAME`, or pick another name")
				}
				p := &store.Post{
					Name: name, Title: f.title, Body: text, Media: media, Alt: f.alt,
					Tags: splitCSV(f.tags), CreatedAt: now, UpdatedAt: now,
				}
				if err := checkAlt(p); err != nil {
					return err
				}
				if f.group != "" {
					gr := s.Groups[f.group]
					if gr == nil {
						return groupNotFound(f.group)
					}
					gr.Posts = addName(gr.Posts, name)
				}
				s.Posts[name] = p
				return nil
			})
			if err != nil {
				return err
			}
			audit("post create", true, map[string]any{"name": name})
			out.P.Print("post create", map[string]any{"name": name, "action": "created"}, nil)
			return nil
		},
	}
	f.bind(c, false)
	return c
}

// emptyPost reports whether a post with this title, text and media holds
// nothing to send: no title, no text but spaces, no image.
func emptyPost(title, text string, media []string) bool {
	return strings.TrimSpace(title) == "" && strings.TrimSpace(text) == "" && len(media) == 0
}

// postEditFields are the flags of post edit that change something.
var postEditFields = []string{"title", "body", "body-file", "media", "alt", "tags", "group", "for", "no-media"}

// addName is names with name added, sorted, once.
func addName(names []string, name string) []string {
	if slices.Contains(names, name) {
		return names
	}
	names = append(names, name)
	slices.Sort(names)
	return names
}

func dropName(names []string, name string) []string {
	return slices.DeleteFunc(names, func(n string) bool { return n == name })
}

// mediaFiles is paths, each a full path to an image that is there: the
// scheduler, which runs in another folder, sends them later. A post saved
// before the type was checked keeps its files until --media changes them.
func mediaFiles(paths []string) ([]string, error) {
	var full []string
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, err
		}
		fi, err := os.Stat(abs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, out.Usage("--media %s: no such file", p)
		case err != nil:
			return nil, out.Usage("--media %s cannot be read: %v", p, err)
		case !fi.Mode().IsRegular():
			return nil, out.Usage("--media %s is not a file", p)
		}
		typ, ok, err := dest.ImageFile(abs)
		if err != nil {
			return nil, out.Usage("--media %s cannot be read: %v", p, err)
		}
		if !ok {
			return nil, out.Errf(out.ExitUsage, "USAGE", "give an image file, or save it as one of these types first; a link to any other file can go in the text",
				"--media %s is %s, not a JPEG, PNG, GIF or WebP image", p, typ)
		}
		full = append(full, abs)
	}
	return full, nil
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
	var f postFlags
	c := &cobra.Command{
		Use:   "edit NAME",
		Short: "Change a post; an empty value clears a field",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed
			if !slices.ContainsFunc(postEditFields, changed) {
				return out.Usage("nothing to change: give --title, --body, --body-file, --media, --alt, --tags, --group or --for")
			}
			text, err := readBody(cmd, &f)
			if err != nil {
				return err
			}
			name := args[0]
			if changed("for") {
				return editVariant(cmd, name, &f, text)
			}
			if changed("no-media") {
				return out.Usage("--no-media needs --for CHANNEL: the post's own images are cleared with --media ''")
			}
			var media []string
			if changed("media") {
				if media, err = mediaFiles(splitCSV(f.media)); err != nil {
					return err
				}
			}
			err = store.Update(func(s *store.State) error {
				p := s.Posts[name]
				if p == nil {
					return postNotFound(name)
				}
				if err := checkPostText(f.title, text, splitCSV(f.media), f.alt, splitCSV(f.tags), p); err != nil {
					return err
				}
				if changed("title") {
					p.Title = f.title
				}
				if changed("body") || changed("body-file") {
					p.Body = text
				}
				if changed("media") {
					p.Media, p.Alt = media, nil
				}
				if changed("alt") {
					p.Alt = f.alt
				}
				if err := checkAlt(p); err != nil {
					return err
				}
				if changed("tags") {
					p.Tags = splitCSV(f.tags)
				}
				if (changed("title") || changed("body") || changed("body-file") || changed("media")) && emptyPost(p.Title, p.Body, p.Media) {
					return out.Usage("this would leave the post empty: keep a title, a text or an image")
				}
				if changed("group") {
					if f.group != "" && s.Groups[f.group] == nil {
						return groupNotFound(f.group)
					}
					for _, gr := range s.Groups {
						if f.group == "" {
							gr.Posts = dropName(gr.Posts, name)
						}
					}
					if f.group != "" {
						s.Groups[f.group].Posts = addName(s.Groups[f.group].Posts, name)
					}
				}
				p.UpdatedAt = time.Now().UTC()
				return nil
			})
			if err != nil {
				return err
			}
			audit("post edit", true, map[string]any{"name": name})
			out.P.Print("post edit", map[string]any{"name": name, "action": "changed"}, nil)
			return nil
		},
	}
	f.bind(c, true)
	return c
}

// editVariant changes what post name sends to channel f.forChannel: its
// text (--body, --body-file) and its images (--media, --alt, --no-media),
// in one write. An empty text clears the channel's text and an empty
// --media its images; it then gets the post's. ch must be a channel now;
// a variant is typed text with the checks of a body, and not only spaces.
func editVariant(cmd *cobra.Command, name string, f *postFlags, text string) error {
	changed := cmd.Flags().Changed
	ch := f.forChannel
	for _, fl := range []string{"title", "tags", "group"} {
		if changed(fl) {
			return out.Usage("--for changes only the text and images of one channel; give --%s in its own `kongkow post edit NAME`", fl)
		}
	}
	setText := changed("body") || changed("body-file")
	setMedia, setAlt := changed("media"), changed("alt")
	if f.noMedia && (setMedia || setAlt) {
		return out.Usage("--no-media excludes --media and --alt: the channel gets no images")
	}
	if !setText && !setMedia && !setAlt && !f.noMedia {
		return out.Usage("--for needs --body TEXT, --body-file FILE, --media FILES, --alt TEXT or --no-media; an empty --body or --media '' clears the channel's own")
	}
	paths := splitCSV(f.media)
	var media []string
	if setMedia {
		var err error
		if media, err = mediaFiles(paths); err != nil {
			return err
		}
	}
	var did []string // what each part of the write did: changed, cleared or unchanged
	err := store.Update(func(s *store.State) error {
		p := s.Posts[name]
		if p == nil {
			return postNotFound(name)
		}
		if s.Channels[ch] == nil {
			return channelNotFound(ch)
		}
		did = nil
		if setText {
			a, err := setVariantText(p, ch, text)
			if err != nil {
				return err
			}
			did = append(did, a)
		}
		if setMedia || setAlt || f.noMedia {
			a, err := setMediaSet(p, ch, paths, media, f, setMedia, setAlt)
			if err != nil {
				return err
			}
			did = append(did, a)
		}
		if slices.ContainsFunc(did, func(a string) bool { return a != "unchanged" }) {
			p.UpdatedAt = time.Now().UTC()
		}
		return nil
	})
	if err != nil {
		return err
	}
	action := "changed"
	switch {
	case !slices.ContainsFunc(did, func(a string) bool { return a != "unchanged" }):
		action = "unchanged"
	case !slices.ContainsFunc(did, func(a string) bool { return a == "changed" }):
		action = "cleared"
	}
	audit("post edit", true, map[string]any{"name": name, "channel": ch})
	out.P.Print("post edit", map[string]any{"name": name, "action": action}, nil)
	return nil
}

// setVariantText stores text as what p sends to channel ch, or clears it
// when text is empty; it says changed, cleared or unchanged.
func setVariantText(p *store.Post, ch, text string) (string, error) {
	if text == "" {
		if _, ok := p.Variants[ch]; !ok {
			return "unchanged", nil
		}
		delete(p.Variants, ch)
		if len(p.Variants) == 0 {
			p.Variants = nil
		}
		return "cleared", nil
	}
	if err := checkBody(text, p.Variants[ch]); err != nil {
		return "", out.Usage("the text for channel %s holds a control character or one that reorders text; only line breaks and tabs are kept", store.ShowName(ch))
	}
	if strings.TrimSpace(text) == "" {
		return "", out.Usage("the text for channel %s holds only spaces; give text, or an empty --body to clear it", store.ShowName(ch))
	}
	if p.Variants == nil {
		p.Variants = map[string]string{}
	}
	p.Variants[ch] = text
	return "changed", nil
}

// setMediaSet changes the images p sends to channel ch: --media replaces
// the set and its alt texts (empty clears it), --alt sets the alt texts of
// the channel's own set, --no-media stores a set with no images. paths
// are the files as typed, media the same as full paths. It says changed,
// cleared or unchanged.
func setMediaSet(p *store.Post, ch string, paths, media []string, f *postFlags, setMedia, setAlt bool) (string, error) {
	old, has := p.MediaVariants[ch]
	if setMedia && len(media) == 0 {
		if len(f.alt) > 0 {
			return "", checkAlt(&store.Post{Alt: f.alt})
		}
		if !has {
			return "unchanged", nil
		}
		delete(p.MediaVariants, ch)
		if len(p.MediaVariants) == 0 {
			p.MediaVariants = nil
		}
		return "cleared", nil
	}
	if err := checkTexts("media", paths, old.Media); err != nil {
		return "", err
	}
	if err := checkTexts("alt", f.alt, old.Alt); err != nil {
		return "", err
	}
	var set store.MediaSet
	switch {
	case f.noMedia:
	case setMedia:
		set = store.MediaSet{Media: media}
		if setAlt {
			set.Alt = f.alt
		}
	default: // --alt alone
		if !has || len(old.Media) == 0 {
			return "", out.Usage("channel %s has no images of its own; give --media with --for first, then --alt", store.ShowName(ch))
		}
		set = store.MediaSet{Media: old.Media, Alt: f.alt}
	}
	if err := checkAlt(&store.Post{Media: set.Media, Alt: set.Alt}); err != nil {
		return "", err
	}
	if p.MediaVariants == nil {
		p.MediaVariants = map[string]store.MediaSet{}
	}
	p.MediaVariants[ch] = set
	return "changed", nil
}

type postListResult struct {
	Posts []postRow `json:"posts"`
}

type postRow struct {
	Name   string   `json:"name"`
	Title  string   `json:"title,omitempty"`
	Groups []string `json:"groups,omitempty"`
	Media  []string `json:"media,omitempty"`
	Tags   []string `json:"tags,omitempty"`
	Bytes  int      `json:"bytes"`
}

func (r postListResult) Text(w *out.Lines) {
	if len(r.Posts) == 0 {
		w.Fixed("No posts yet: kongkow post create NAME --body '...'\n")
		return
	}
	for _, p := range r.Posts {
		line := out.Sayf("%s  %s", store.ShowName(p.Name), p.Title)
		if p.Title == "" {
			line = out.Sayf("%s  %d bytes", store.ShowName(p.Name), p.Bytes)
		}
		if len(p.Groups) > 0 {
			line = out.Sayf("%s  [%s]", line, out.List(p.Groups))
		}
		w.Linef("%s", line)
	}
}

// hasTags says whether have holds every tag of want.
func hasTags(have, want []string) bool {
	for _, t := range want {
		if !slices.Contains(have, t) {
			return false
		}
	}
	return true
}

func postListCmd() *cobra.Command {
	var group, tags string
	c := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List posts",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			if group != "" && st.Groups[group] == nil {
				return groupNotFound(group)
			}
			r := postListResult{Posts: []postRow{}}
			for _, p := range st.SortedPosts() {
				groups := st.GroupsOf(store.KindPost, p.Name)
				if (group != "" && !slices.Contains(groups, group)) || !hasTags(p.Tags, splitCSV(tags)) {
					continue
				}
				r.Posts = append(r.Posts, postRow{
					Name: p.Name, Title: p.Title, Groups: groups, Media: p.Media, Tags: p.Tags, Bytes: len(p.Body),
				})
			}
			out.P.Print("post list", r, nil)
			return nil
		},
	}
	c.Flags().StringVar(&group, "group", "", "only the posts of this group")
	c.Flags().StringVar(&tags, "tags", "", "only the posts with every one of these comma-separated tags")
	return c
}

// postView is a post as `post show` prints it: the JSON is the post as
// stored with its groups, where it has gone and what is still scheduled;
// the text writes the body as the person's content, every row marked, so
// a body cannot draw a line that looks like kongkow's own. A long field is
// written whole on marked rows too (out.Lines.Record).
type postView struct {
	*store.Post
	Groups    []string    `json:"groups,omitempty"`
	Published []published `json:"published"`
	Scheduled []string    `json:"scheduled"`
	// Chains are the items sent as a thread chain, with their parts.
	Chains []chainView `json:"chains,omitempty"`
	// Lost are the single sends whose answer was lost, or that Kongkow
	// checked after one, with what the check found.
	Lost []chainView `json:"lost_sends,omitempty"`
	// Waiting are the single sends a network asked to slow down: each
	// part holds wait_until and the reason in error.
	Waiting []chainView `json:"waiting_sends,omitempty"`
}

type published struct {
	Channel string    `json:"channel"`
	At      time.Time `json:"at"`
	URL     string    `json:"url,omitempty"`
}

func (v postView) Text(w *out.Lines) {
	p := *v.Post
	p.Body, p.Variants, p.MediaVariants = "", nil, nil
	w.Record(&p)
	if len(v.Groups) > 0 {
		w.Linef("groups: %s", out.List(v.Groups))
	}
	for _, pb := range v.Published {
		if pb.URL == "" {
			w.Linef("published to %s at %s", store.ShowName(pb.Channel), out.Time(pb.At, "2006-01-02 15:04"))
			continue
		}
		w.Linef("published to %s at %s: %s", store.ShowName(pb.Channel), out.Time(pb.At, "2006-01-02 15:04"), pb.URL)
	}
	if len(v.Scheduled) > 0 {
		w.Linef("scheduled: %s", out.List(v.Scheduled))
	}
	for _, ch := range v.Chains {
		chainLines(w, v.Name, ch)
	}
	for _, ch := range v.Lost {
		chainLines(w, v.Name, ch)
	}
	for _, ch := range v.Waiting {
		chainLines(w, v.Name, ch)
	}
	if v.Body != "" {
		w.Fixed("body:\n")
		w.Content(v.Body)
	}
	for _, ch := range slices.Sorted(maps.Keys(v.Variants)) {
		w.Linef("text for %s:", store.ShowName(ch))
		w.Content(v.Variants[ch])
	}
	for _, ch := range slices.Sorted(maps.Keys(v.MediaVariants)) {
		set := v.MediaVariants[ch]
		if len(set.Media) == 0 {
			w.Linef("images for %s: none", store.ShowName(ch))
			continue
		}
		w.Linef("images for %s:", store.ShowName(ch))
		w.Record(set)
	}
}

func postShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show NAME",
		Short: "Show a post, where it has gone and what is still scheduled",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			p := st.Posts[args[0]]
			if p == nil {
				return postNotFound(args[0])
			}
			v := postView{Post: p, Groups: st.GroupsOf(store.KindPost, p.Name), Published: []published{}, Scheduled: []string{}}
			for _, it := range st.SortedItems() {
				if it.Post != p.Name {
					continue
				}
				provider := ""
				if c := st.Channels[it.Channel]; c != nil {
					provider = c.Provider
				}
				view := chainView{ID: it.ID, Channel: it.Channel, Provider: provider, Status: it.Status, At: it.UpdatedAt, Parts: it.Parts}
				switch {
				case it.Thread && len(it.Parts) > 1:
					v.Chains = append(v.Chains, view)
				case len(it.Parts) == 1 && (it.Parts[0].Status == store.PartUnknown || it.Parts[0].Check != ""):
					v.Lost = append(v.Lost, view)
				case len(it.Parts) == 1 && it.Parts[0].Status == store.PartWaiting:
					v.Waiting = append(v.Waiting, view)
				}
				switch it.Status {
				case store.Done:
					v.Published = append(v.Published, published{Channel: it.Channel, At: it.UpdatedAt, URL: it.URL})
				case store.Pending:
					v.Scheduled = append(v.Scheduled, it.ID)
				}
			}
			out.P.Print("post show", v, nil)
			return nil
		},
	}
}

func postRenameCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "rename NAME NEW",
		Aliases: []string{"mv"},
		Short:   "Rename a post in every scheduled item and group",
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			name, to := args[0], args[1]
			if err := store.CheckName("post", to); err != nil {
				return err
			}
			err := store.Update(func(s *store.State) error {
				p := s.Posts[name]
				if p == nil {
					return postNotFound(name)
				}
				if s.Posts[to] != nil {
					return exists("post", to, "pick another name")
				}
				delete(s.Posts, name)
				p.Name, p.UpdatedAt = to, time.Now().UTC()
				s.Posts[to] = p
				for _, it := range s.Items {
					if it.Post == name {
						it.Post = to
					}
				}
				for _, gr := range s.Groups {
					gr.Posts = renamed(gr.Posts, name, to)
				}
				return nil
			})
			if err != nil {
				return err
			}
			audit("post rename", true, map[string]any{"name": name, "new": to})
			out.P.Print("post rename", map[string]any{"name": name, "new": to, "action": "renamed"}, nil)
			return nil
		},
	}
}

func postRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove NAME",
		Aliases: []string{"rm"},
		Short:   "Forget a post; what is live on a network stays",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			err := store.Update(func(s *store.State) error {
				if s.Posts[name] == nil {
					return postNotFound(name)
				}
				for _, it := range s.SortedItems() {
					if it.Post == name && it.Status == store.Pending {
						return out.Errf(out.ExitConflict, "POST_SCHEDULED",
							"remove its scheduled items first with `kongkow schedule remove ID`; `kongkow post show NAME` lists them",
							"post %s has a pending scheduled item (%s)", store.ShowName(name), it.ID)
					}
				}
				delete(s.Posts, name)
				for _, gr := range s.Groups {
					gr.Posts = dropName(gr.Posts, name)
				}
				return nil
			})
			if err != nil {
				return err
			}
			audit("post remove", true, map[string]any{"name": name})
			out.P.Print("post remove", map[string]any{"name": name, "action": "removed"}, nil)
			return nil
		},
	}
}

// publishRow is what `post publish` says about one channel.
type publishRow struct {
	Channel  string    `json:"channel"`
	Provider string    `json:"provider"`
	Status   string    `json:"status"` // done | failed | waiting | scheduled | would_publish | would_schedule
	ID       string    `json:"id,omitempty"`
	At       time.Time `json:"at,omitzero"`
	URL      string    `json:"url,omitempty"`
	Path     string    `json:"path,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	Error    string    `json:"error,omitempty"`
	// Code is the error code of a failed row of a dry run: the code its
	// channel's test gave.
	Code string `json:"code,omitempty"`
	// Warning says what a sent post left out, such as a link card that
	// could not be built.
	Warning string `json:"warning,omitempty"`
	// Text is what a dry run would send to the channel, its signature
	// included.
	Text string `json:"text,omitempty"`
	// Parts are what a dry run of --thread would send, part by part.
	Parts []string `json:"parts,omitempty"`
	// Media are the images a dry run would send, and MediaFrom whose set
	// they are: channel (the channel's own) or post.
	Media     []string `json:"media,omitempty"`
	MediaFrom string   `json:"media_from,omitempty"`
	// Check is what Kongkow found of a send before whose answer was lost:
	// found, absent_by_handle, absent_by_lookup or unclear.
	Check string `json:"check,omitempty"`
}

type publishResult struct {
	Post    string       `json:"post"`
	Results []publishRow `json:"results"`
}

func (r publishResult) Text(w *out.Lines) {
	for _, row := range r.Results {
		line := out.Sayf("%s → %s  %s", store.ShowName(r.Post), store.ShowName(row.Channel), row.Status)
		switch {
		case row.URL != "":
			w.Linef("%s  %s", line, row.URL)
		case row.Path != "":
			w.Linef("%s  %s", line, row.Path)
		case row.Error != "":
			// whole: a long failure is not cut in the middle
			w.Whole(line, row.Error)
		case !row.At.IsZero():
			w.Linef("%s  %s  %s", line, row.ID, out.Time(row.At, "2006-01-02 15:04"))
		case row.Detail != "":
			// a private Telegram chat: the message number is the proof
			w.Fullf("%s  %s", line, row.Detail)
		default:
			w.Linef("%s", line)
		}
		if row.Warning != "" {
			w.Fullf("  warning: %s", row.Warning)
		}
		if len(row.Media) > 0 {
			from := out.Sayf("own set for %s", store.ShowName(row.Channel))
			if row.MediaFrom != "channel" {
				from = "the post's images"
			}
			w.Linef("  images: %s (%s)", out.List(row.Media), from)
		}
		if row.Text != "" {
			w.Content(row.Text)
		}
		for i, part := range row.Parts {
			w.Linef("part %d of %d", i+1, len(row.Parts))
			w.Content(part)
		}
	}
}

func postPublishCmd() *cobra.Command {
	var to, at string
	var nextSlot, noSignature, noCard, resume bool
	var k chainChoice
	c := &cobra.Command{
		Use:   "publish NAME",
		Short: "Send a post to channels now, at a time, or at each channel's next free slot",
		Long: `Sends the post to every channel in --to: now, at --at TIME, or at each
channel's next free slot (--next-slot). Every channel is checked first (text
length, images, alt text, its credential); one that fails stops the command
and nothing is sent. --dry-run also runs each channel's own test (the check
` + "`channel PROVIDER test`" + ` runs: its credential and its connection) and
sends nothing: a channel that fails its test is a failed row with its code,
never would_publish, and the dry run exits as a publish would. A Bluesky
test logs in, one call of Bluesky's login limit; a Threads or Instagram
token that is due is not refreshed in a dry run. A person's dry run to a
protected channel needs no --yes: the output says the send does. Sending now goes to one channel after another and exits
0 only when every one succeeded; a partial result exits 5 and says which
channels are done. A protected channel needs a person's --yes, and an AI
agent cannot publish to one (experimental: Kongkow knows an agent only by
the variables its tool sets; see SECURITY.md). A channel's --signature is
added to the end of the post and counted in its length check;
--no-signature sends the post without it. A channel with its own text
(post edit NAME --for CHANNEL --body TEXT) gets that text instead of the
body, checked against that channel's limit; one with its own images
(post edit NAME --for CHANNEL --media a.jpg) gets those and their alt
texts instead of the post's, checked against that channel's network, and
--dry-run says which images each channel gets. A Bluesky post with an https
link gets a link card with the page's title, description and image;
--no-card sends it without one. A card that cannot be built never stops
the post: it is sent without the card, and the result has a warning.
LinkedIn makes no card from a link, and Kongkow counts its calls per
token: a post that would pass LinkedIn's 150 calls of the UTC day, with the
posts scheduled that day on channels of the same token, is refused with
QUOTA_REACHED. Images uploaded before LinkedIn refused a post are uploaded
again when the post is sent again, 2 calls each. A LinkedIn post that got
no answer in time is never sent again by Kongkow: it may be on LinkedIn. A
Facebook text post sends its first link to Meta for a preview (--no-card
keeps it in the text only); a post with images gets no preview. Kongkow
sends no Facebook write while Meta reports 95% or more of the Page's call
budget used, and never sends a Facebook post again after a timeout: it may
be on the Page.

--thread sends a post longer than one part to Bluesky, Mastodon or Threads
as a chain: part 1 as a post, each later part as a reply to the one
before, with " 1/4" at the end of each part (--no-counter leaves it out).
Kongkow cuts at paragraph ends, then sentence ends, then spaces, and never
inside a link, a mention or a hashtag; --break TEXT cuts only at the lines
that equal TEXT instead. A chain holds at most 25 parts. Images and the
link card go on part 1, the signature at the end of the last part. A
post that fits in one part goes as one post. Every part is checked
before anything is sent; a part that fails stops the chain, and
` + "`post show`" + ` names the parts that went out. --resume, a person only, goes on
with a stopped chain from its first part not sent. It does not take a chain
whose Kongkow was stopped in the middle of a send (the item stays running,
and ` + "`doctor`" + ` names it): look at the account and at the parts in
` + "`post show`" + `, cancel the item with ` + "`schedule remove ID`" + `, and publish what
is missing as a new post. Threads needs the permission
threads_manage_replies for a chain.

Every send keeps its handle first (a file path, a Bluesky record key, a
Mastodon Idempotency-Key, a Threads or Instagram container), so that one whose
answer was lost can be checked. A later publish of the same single post to the
same channel, within 24 hours of that send, first checks whether the post is
live: by its handle, or by reading the account's own recent posts (Mastodon,
Threads, Instagram, Facebook). A post found live is not sent again; a handle
that proves it absent sends it again. Anything else stops with
CONFIRM_REQUIRED: a person looks, then runs --resume, which checks again and
sends after a lookup that found nothing, or --resume --yes to send although
Kongkow cannot tell (LinkedIn and Telegram give no read). In those 24 hours a
single post changed since that send goes out only with a person's --yes, and
the result then warns that the text sent before may be live too. After those
24 hours, and before a new chain, no earlier send is checked: look at the
account first.

A post goes to a channel from one run at a time: while another run or the
scheduler sends it there, or did so since this one started, the command stops
with SCHEDULE_NOT_PENDING and sends nothing. A run that was stopped in the
middle of a send holds the post back for 15 minutes.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if at != "" && nextSlot {
				return out.Usage("--at and --next-slot exclude each other")
			}
			if err := k.check(); err != nil {
				return err
			}
			if resume {
				if k.Thread || k.NoCounter || k.Break != "" || at != "" || nextSlot {
					return out.Usage("--resume goes on with the chain as it started; leave out --thread, --no-counter, --break, --at and --next-slot")
				}
				names, err := targetNames(to)
				if err != nil {
					return err
				}
				return resumeChain(cmd, args[0], names)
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
			names, err := targetNames(to)
			if err != nil {
				return err
			}
			if at == "" && !nextSlot {
				return publishNow(cmd, args[0], names, noSignature, noCard, k)
			}
			quotas, err := scheduleQuotas(cmd.Context(), names)
			if err != nil {
				return err
			}
			replyQuotas := map[string]*dest.Quota{}
			if k.Thread {
				if replyQuotas, err = scheduleReplyQuotas(cmd.Context(), names); err != nil {
					return err
				}
			}
			var rows []publishRow
			err = store.Update(func(s *store.State) error {
				p := s.Posts[args[0]]
				if p == nil {
					return postNotFound(args[0])
				}
				chs, err := checkTargets(cmd, s, names, p, noSignature, k, "scheduling a post to it")
				if err != nil {
					return err
				}
				rows, err = addItems(s, p, chs, noSignature, noCard, k, func(c *store.Channel) (time.Time, error) {
					t := when
					if nextSlot {
						var err error
						if t, err = nextFreeSlot(s, c, time.Now()); err != nil {
							return t, err
						}
					}
					if err := checkCallBudget(s, p, c, t, time.Now(), 0); err != nil {
						return t, err
					}
					if err := checkQuota(s, c, t, quotas[c.Name], time.Now()); err != nil {
						return t, err
					}
					if k.Thread && c.Provider == store.Threads {
						return t, checkReplies(s, c, t, replyQuotas[c.Name], time.Now(), chainSize(p, c, noSignature, k)-1)
					}
					return t, nil
				})
				return err
			})
			if err != nil {
				return err
			}
			for _, r := range rows {
				audit("post publish", true, map[string]any{"name": args[0], "channel": r.Channel, "id": r.ID, "at": r.At})
			}
			out.P.Print("post publish", publishResult{Post: args[0], Results: rows}, nil)
			return nil
		},
	}
	c.Flags().StringVar(&to, "to", "", "channel names separated by commas, or @GROUP for the channels of a group")
	c.Flags().StringVar(&at, "at", "", "send at this time (RFC 3339 or 2006-01-02 15:04, local)")
	c.Flags().BoolVar(&nextSlot, "next-slot", false, "send at the next free slot of each channel")
	c.Flags().BoolVar(&noSignature, "no-signature", false, "send without the channels' signatures")
	c.Flags().BoolVar(&noCard, "no-card", false, "send a Bluesky post without a link card, and a Facebook post without its link preview")
	c.Flags().BoolVar(&k.Thread, "thread", false, "send a post longer than one part as a reply chain (Bluesky, Mastodon, Threads)")
	c.Flags().BoolVar(&k.NoCounter, "no-counter", false, "leave the counter (1/4) out of the parts of a chain")
	c.Flags().StringVar(&k.Break, "break", "", "cut the chain only at the lines that equal TEXT (1 to 32 characters)")
	c.Flags().BoolVar(&resume, "resume", false, "go on with a stopped chain, or a send whose answer was lost, after a check (a person only)")
	return depends(c)
}

// publishNow sends post to the channels names gives, one after another.
func publishNow(cmd *cobra.Command, post string, names []string, noSignature, noCard bool, k chainChoice) error {
	st, err := store.Load()
	if err != nil {
		return err
	}
	p := st.Posts[post]
	if p == nil {
		return postNotFound(post)
	}
	chs, err := checkTargets(cmd, st, names, p, noSignature, k, "publishing to it")
	if err != nil {
		return err
	}
	if err := checkCallsNow(st, p, chs, time.Now()); err != nil {
		return err
	}
	if err := checkWaits(st, chs); err != nil {
		return err
	}
	res := publishResult{Post: p.Name, Results: []publishRow{}}
	if g.dryRun {
		failed := 0
		var lastErr error
		for _, c := range chs {
			// the same check `channel PROVIDER test` runs: the credential
			// and the connection, sending nothing
			if _, err := dryTest(cmd.Context(), c); err != nil {
				failed++
				lastErr = err
				res.Results = append(res.Results, publishRow{Channel: c.Name, Provider: c.Provider, Status: "failed",
					Error: errText(err), Code: toErr(err).Code})
				continue
			}
			if k.Thread {
				row, err := chainPlan(p, c, noSignature, k)
				if err != nil {
					return err
				}
				res.Results = append(res.Results, row)
				continue
			}
			content := sendContent(p, c, noSignature, noCard)
			detail := cardPlan(c, content)
			switch c.Provider {
			case store.Threads:
				if detail, err = threadsPlan(cmd.Context(), c, content); err != nil {
					return err
				}
			case store.LinkedIn:
				if detail, err = dest.LinkedInPlan(c, content); err != nil {
					return err
				}
			case store.Facebook:
				if detail, err = dest.FacebookPlan(c, content); err != nil {
					return err
				}
			case store.Instagram:
				if detail, err = instagramPlan(cmd.Context(), c, content); err != nil {
					return err
				}
			}
			row := publishRow{Channel: c.Name, Provider: c.Provider, Status: "would_publish",
				Detail: detail, Text: dest.PostText(c, content), Media: content.Media, MediaFrom: "post"}
			if _, _, own := mediaFor(p, c); own {
				row.MediaFrom = "channel"
			}
			if len(row.Media) == 0 {
				row.MediaFrom = ""
			}
			res.Results = append(res.Results, row)
		}
		if len(chs) == 1 && lastErr != nil {
			return lastErr
		}
		out.P.Print("post publish", res, nil)
		if failed > 0 {
			return exitCode(out.ExitRemote) // the rows above say which channels fail their test
		}
		return nil
	}
	failed := 0
	var lastErr error
	for _, c := range chs {
		var row publishRow
		var err error
		if k.Thread {
			row, err = sendChainNow(cmd.Context(), st, p, c, noSignature, noCard, k)
		} else {
			row, err = sendNow(cmd.Context(), st, p, c, noSignature, noCard)
		}
		if err != nil {
			failed++
			lastErr = err
		}
		res.Results = append(res.Results, row)
	}
	if len(chs) == 1 && lastErr != nil {
		return lastErr
	}
	out.P.Print("post publish", res, nil)
	switch {
	case failed == 0:
		return nil
	case failed < len(chs):
		return exitCode(out.ExitRemote) // the rows above say which channels are done
	}
	return exitCode(out.ExitError)
}

// sendNow publishes p to c and keeps the result as a scheduled item, so
// `post show` and `schedule list` show where it went. The item is claimed
// (running) before anything is sent: a run cut off mid-send shows as stuck.
// A send of the same post to c whose answer was lost is checked first
// (checkEarlier); a found post is not sent again, and the new item takes
// over the handle of a send it repeats, or a container it may publish. The
// claim looks again at what was read (claimEarlier): of two runs at the
// same moment, the second stops before it sends. first is the store as the
// command read it when it started, before it sent to any channel.
func sendNow(ctx context.Context, first *store.State, p *store.Post, c *store.Channel, noSignature, noCard bool) (publishRow, error) {
	row := publishRow{Channel: c.Name, Provider: c.Provider}
	id, err := newItemID()
	if err != nil {
		return row, err
	}
	now := time.Now().UTC()
	digest := approval(p, c, noSignature, noCard)
	content := sendContent(p, c, noSignature, noCard)
	st, err := store.Load()
	if err != nil {
		return row, err
	}
	if err := underWay(st, p.Name, c.Name); err != nil {
		row.Status, row.Error = store.Failed, errText(err)
		return row, err
	}
	again := false    // the post went to c before
	replaces := false // a person said the changed post goes as a new one
	var open out.Said // what a replaced send left open
	var chk *dest.Checked
	old := earlier(st, p.Name, c.Name, now)
	if sentSince(st, first, p.Name, c.Name, itemID(old)) {
		err := changedMeanwhile(p.Name, c.Name)
		row.Status, row.Error = store.Failed, errText(err)
		return row, err
	}
	if old != nil && old.Parts[0].Status == store.PartUnknown {
		if g.yes && !isAgent() && old.Parts[0].SentDigest != digest {
			replaces = true
			open = out.Sayf("the text sent at %s had no answer and may be live too; look at the account", out.Time(old.Parts[0].TriedAt, "2006-01-02 15:04"))
			row.Warning = string(open)
		} else if chk, err = checkEarlier(ctx, p, c, old, digest, content); err != nil {
			row.Status, row.Error, row.ID = store.Failed, errText(err), old.ID
			return row, err
		}
	}
	if chk != nil && chk.Outcome == dest.Found {
		audit("post publish", true, map[string]any{"name": p.Name, "channel": c.Name, "check": string(chk.Outcome)})
		return foundRow(row, old.ID, chk), nil
	}
	if err := store.Update(func(s *store.State) error {
		cur, err := claimEarlier(s, first, p.Name, c.Name, old, now)
		if err != nil {
			return err
		}
		again = sentBefore(s, p.Name, c.Name)
		it := &store.Item{ID: id, Post: p.Name, Channel: c.Name, At: now, Status: store.Running,
			HeldBy: store.HeldLocal, NoSignature: noSignature, NoCard: noCard, Parts: freshParts(1), CreatedAt: now, UpdatedAt: now}
		switch {
		case replaces:
			cur.Parts[0].Check, cur.Parts[0].CheckedAt = superseded, now
		case cur != nil && (cur.Parts[0].Status == store.PartUnknown || cur.Parts[0].SentDigest == digest):
			takeOver(cur, it)
		}
		it.Parts[0].SentDigest = digest
		if c.Protected {
			it.Approved = itemApproval(p, c, it) // checkTargets let it through: a person's yes
		}
		s.Items[id] = it
		return nil
	}); err != nil {
		row.Status, row.Error = store.Failed, errText(err)
		return row, withWarning(err, open)
	}
	row.ID = id
	if chk != nil {
		row.Check = string(chk.Outcome)
	}
	res, pubErr := sendItem(ctx, id, c, content)
	keepMember(c.Name, c.Credential, res)
	_ = store.Update(func(s *store.State) error {
		if it := s.Items[id]; it != nil {
			applyResult(it, res, pubErr, time.Now().UTC())
		}
		return nil
	})
	if pubErr != nil {
		row, err = failedRow(row, p, c, pubErr)
		return row, withWarning(err, open)
	}
	row.Status, row.URL, row.Path, row.Detail, row.Warning = store.Done, res.URL, res.Path, res.Detail, joinWarnings(row.Warning, res.Warning)
	if again {
		row.Warning = joinWarnings(row.Warning, sentTwice)
	}
	audit("post publish", true, map[string]any{"name": p.Name, "channel": c.Name, "provider": c.Provider})
	return row, nil
}

// sentTwice is the warning of a send of a post to a channel it went to
// before: Kongkow sends it again when asked, and says so.
const sentTwice = "this post went to this channel before; it is there twice now"

// sentBefore reports whether post went to channel before: an item of the
// two is done.
func sentBefore(s *store.State, post, channel string) bool {
	for _, it := range s.Items {
		if it.Post == post && it.Channel == channel && it.Status == store.Done {
			return true
		}
	}
	return false
}

// joinWarnings is the warnings that are not empty, joined by "; ".
func joinWarnings(ws ...string) string {
	var kept []string
	for _, w := range ws {
		if w != "" {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, "; ")
}

// failedRow is row of a send of p to c that ended in err: waiting after a
// slow-down, with when and why, or failed.
func failedRow(row publishRow, p *store.Post, c *store.Channel, err error) (publishRow, error) {
	w, waits := dest.WaitOf(err)
	err = waitError(row.ID, err)
	row.Status, row.Error = store.Failed, errText(err)
	if waits && !w.Capped {
		row.Status, row.At = store.Waiting, w.Until
	}
	audit("post publish", false, map[string]any{"name": p.Name, "channel": c.Name, "error": row.Error})
	return row, err
}

// scheduleQuotas reads the publishing quota of every Threads and
// Instagram channel in names, before a post is scheduled to it. Nothing
// else has one.
func scheduleQuotas(ctx context.Context, names []string) (map[string]*dest.Quota, error) {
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
		if !keepsContainer(c.Provider) {
			continue
		}
		if err := checkChannel(c); err != nil {
			return nil, err
		}
		if qs[c.Name], err = readQuota(ctx, c); err != nil {
			return nil, err
		}
	}
	return qs, nil
}

// checkQuota refuses an item of c at time at that would pass its quota:
// the posts used now (when at falls within the window from now) and the
// pending items of c within 24 hours of at, plus this one.
func checkQuota(s *store.State, c *store.Channel, at time.Time, q *dest.Quota, now time.Time) error {
	if q == nil {
		return nil
	}
	const window = 24 * time.Hour
	used := 0
	if at.Sub(now) < window {
		used = q.Used
	}
	pending := 0
	for _, it := range s.Items {
		if it.Channel != c.Name || it.Status != store.Pending {
			continue
		}
		if d := it.At.Sub(at); d < window && d > -window {
			pending++
		}
	}
	if used+pending+1 > q.Total {
		return dest.QuotaReached(c, &dest.Quota{Used: used, Total: q.Total, Window: q.Window}, pending)
	}
	return nil
}

// readQuota reads a Threads or Instagram channel's publishing quota.
// Tests replace it.
var readQuota = func(ctx context.Context, c *store.Channel) (*dest.Quota, error) {
	return dest.ReadQuota(ctx, c, vault.ResolveFor)
}

// instagramPlan is what a dry run says of an Instagram post: it reads the
// quota and checks the image URLs. Tests replace it.
var instagramPlan = func(ctx context.Context, c *store.Channel, content dest.Content) (string, error) {
	return dest.InstagramPlan(ctx, c, content, vault.ResolveFor)
}

// keepsContainer says whether provider p makes a container before it
// publishes, which a resend may reuse: Threads and Instagram.
func keepsContainer(p string) bool { return p == store.Threads || p == store.Instagram }

// threadsPlan is what a dry run says of a Threads post: it reads the quota
// and checks the image URLs. Tests replace it.
var threadsPlan = func(ctx context.Context, c *store.Channel, content dest.Content) (string, error) {
	return dest.ThreadsPlan(ctx, c, content, vault.ResolveFor)
}

// publish sends content to c. Tests replace it.
var publish = func(ctx context.Context, c *store.Channel, content dest.Content) (*dest.Result, error) {
	return dest.Publish(ctx, c, content, vault.ResolveFor)
}

// targetNames splits --to A,B,@GROUP into names, without blanks or repeats.
func targetNames(to string) ([]string, error) {
	var names []string
	for _, n := range splitCSV(to) {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, out.Usage("need --to CHANNEL (or --to A,B, or --to @GROUP)")
	}
	return names, nil
}

// channelsOf is the channels names gives: a name, or @GROUP for the
// channels of a group, each once, in the order given.
func channelsOf(s *store.State, names []string) ([]*store.Channel, error) {
	var chs []*store.Channel
	add := func(n string) error {
		c := s.Channels[n]
		if c == nil {
			return channelNotFound(n)
		}
		if !slices.Contains(chs, c) {
			chs = append(chs, c)
		}
		return nil
	}
	for _, n := range names {
		group, ok := strings.CutPrefix(n, "@")
		if !ok {
			if err := add(n); err != nil {
				return nil, err
			}
			continue
		}
		gr := s.Groups[group]
		if gr == nil {
			return nil, groupNotFound(group)
		}
		if len(gr.Channels) == 0 {
			return nil, out.Usage("group %s holds no channel; add one with `kongkow group edit NAME --add CHANNEL`", store.ShowName(group))
		}
		for _, c := range gr.Channels {
			if err := add(c); err != nil {
				return nil, err
			}
		}
	}
	return chs, nil
}

// checkTargets finds every channel and checks it, its protection and the
// post's text, with the channel's signature unless noSignature, and images
// for it, before anything is sent or scheduled. With --thread every part
// of the chain is checked instead of the whole text.
func checkTargets(cmd *cobra.Command, s *store.State, names []string, p *store.Post, noSignature bool, k chainChoice, doing out.Said) ([]*store.Channel, error) {
	chs, err := channelsOf(s, names)
	if err != nil {
		return nil, err
	}
	for _, ch := range chs {
		if err := checkChannel(ch); err != nil {
			return nil, err
		}
		if err := protectChannel(cmd, ch, doing); err != nil {
			// a person's dry run sends nothing: it goes on, and the
			// output says the send needs --yes (would_be_blocked,
			// would_need); an agent is refused as it always is
			var e *out.Error
			if !g.dryRun || isAgent() || !errors.As(err, &e) {
				return nil, err
			}
			out.P.WouldBlock(e)
		}
		if k.Thread && !dest.CanChain(ch.Provider) {
			return nil, dest.NoChain(ch)
		}
	}
	for _, ch := range chs {
		c := contentFor(p, ch, noSignature)
		if err := checkSendText(ch, p, c, noSignature, k); err != nil {
			return nil, err
		}
		if err := checkMedia(ch, p, c); err != nil {
			return nil, err
		}
	}
	return chs, nil
}

// checkSendText checks the text p sends to ch: as one post, or with
// --thread as the parts of a chain.
func checkSendText(ch *store.Channel, p *store.Post, c dest.Content, noSignature bool, k chainChoice) error {
	if k.Thread {
		_, err := splitFor(p, ch, noSignature, k)
		return err
	}
	if err := checkLength(ch, c, noSignature); err != nil {
		return err
	}
	return dest.CheckLinks(ch, c)
}

// checkLength refuses a post that is too long for c's network, before
// anything is sent or scheduled. content holds c's signature unless
// noSignature; when the signature is what pushes the post over, the error
// says so.
func checkLength(c *store.Channel, content dest.Content, noSignature bool) error {
	err := dest.CheckLength(c, content)
	if err == nil {
		return nil
	}
	if !noSignature && c.Signature != "" {
		bare := content
		bare.Body = strings.TrimSuffix(content.Body, c.Signature)
		bare.Body = strings.TrimSuffix(bare.Body, "\n\n")
		if dest.CheckLength(c, bare) == nil {
			return out.Errf(out.ExitUsage, "POST_TOO_LONG",
				"publish with --no-signature, or shorten the signature with `kongkow channel PROVIDER edit NAME --signature TEXT`",
				"%v, with the signature of channel %s (%d characters); without it the post fits",
				err, store.ShowName(c.Name), utf8.RuneCountInString(c.Signature))
		}
	}
	hint := out.Said("shorten the post with `kongkow post edit NAME`, or give the channel its own text with `kongkow post edit NAME --for CHANNEL --body TEXT`")
	if dest.CanChain(c.Provider) {
		hint = "send it as a reply chain with --thread, shorten the post with `kongkow post edit NAME`, or give the channel its own text with `kongkow post edit NAME --for CHANNEL --body TEXT`"
	}
	return out.Errf(out.ExitUsage, "POST_TOO_LONG", hint, "%v (channel %s)", err, store.ShowName(c.Name))
}

// checkMedia refuses images c's network cannot take, before anything is
// sent: content is what post p sends to c. The hint names the set to
// change, the channel's own or the post's.
func checkMedia(c *store.Channel, p *store.Post, content dest.Content) error {
	err := dest.CheckMedia(c, content)
	if err == nil {
		return nil
	}
	hint := out.Said("change the images with `kongkow post edit NAME --media a.jpg,b.png`, or give the channel its own with `kongkow post edit NAME --for CHANNEL --media a.jpg,b.jpg`")
	if _, _, own := mediaFor(p, c); own {
		hint = "change the images for this channel with `kongkow post edit NAME --for CHANNEL --media a.jpg,b.jpg`"
	}
	return out.Errf(out.ExitUsage, "MEDIA_NOT_ALLOWED", hint, "channel %s (%s): %v", store.ShowName(c.Name), c.Provider, err)
}

// contentOf is what a post sends to a channel.
func contentOf(p *store.Post) dest.Content {
	return dest.Content{Name: p.Name, Title: p.Title, Body: p.Body, Media: p.Media, Alt: p.Alt}
}

// textFor is the text post p sends to channel c: its variant for c, else
// its body.
func textFor(p *store.Post, c *store.Channel) string {
	if v, ok := p.Variants[c.Name]; ok {
		return v
	}
	return p.Body
}

// mediaFor is the images and alt texts post p sends to channel c: its own
// set for c (own), else the post's.
func mediaFor(p *store.Post, c *store.Channel) (media, alt []string, own bool) {
	if set, ok := p.MediaVariants[c.Name]; ok {
		return set.Media, set.Alt, true
	}
	return p.Media, p.Alt, false
}

// contentFor is what post p sends to channel c: its variant for c or its
// body, then c's signature at the end, after an empty line, unless
// noSignature; and its image set for c or the post's images.
func contentFor(p *store.Post, c *store.Channel, noSignature bool) dest.Content {
	content := contentOf(p)
	content.Body = textFor(p, c)
	content.Media, content.Alt, _ = mediaFor(p, c)
	if noSignature || c.Signature == "" {
		return content
	}
	if strings.TrimSpace(content.Body) == "" {
		content.Body = c.Signature
	} else {
		content.Body = strings.TrimRight(content.Body, "\n") + "\n\n" + c.Signature
	}
	return content
}

// sendContent is contentFor with the --no-card choice: what publish sends.
func sendContent(p *store.Post, c *store.Channel, noSignature, noCard bool) dest.Content {
	content := contentFor(p, c, noSignature)
	content.NoCard = noCard
	return content
}

// cardPlan is what a dry run says about the link card of content on c;
// nothing is fetched.
func cardPlan(c *store.Channel, content dest.Content) string {
	link, note := dest.CardLink(c, content)
	if link != "" {
		return "a link card would be attached for " + link
	}
	return note
}

// checkAlt refuses more alt texts than images.
func checkAlt(p *store.Post) error {
	if len(p.Alt) > len(p.Media) {
		return out.Usage("%d --alt texts for %d images; give one --alt per --media file, in order", len(p.Alt), len(p.Media))
	}
	return nil
}
