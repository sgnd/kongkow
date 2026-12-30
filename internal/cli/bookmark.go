package cli

import (
	neturl "net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

func bookmarkCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "bookmark",
		Short: "Keep links",
	}
	c.AddCommand(bookmarkAddCmd(), bookmarkEditCmd(), bookmarkListCmd(), bookmarkShowCmd(), bookmarkRenameCmd(), bookmarkRemoveCmd())
	return c
}

func bookmarkAddCmd() *cobra.Command {
	var f textFlags
	var url string
	c := &cobra.Command{
		Use:   "add NAME",
		Short: "Save a link",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if strings.TrimSpace(url) == "" {
				return out.Usage("need --url")
			}
			name := args[0]
			if err := store.CheckName("bookmark", name); err != nil {
				return err
			}
			if err := checkText("url", url, ""); err != nil {
				return err
			}
			if err := checkLink(url, ""); err != nil {
				return err
			}
			if err := f.check("", "", nil); err != nil {
				return err
			}
			now := time.Now().UTC()
			err := store.Update(func(s *store.State) error {
				if s.Bookmarks[name] != nil {
					return exists("bookmark", name, "change it with `kongkow bookmark edit NAME`, or pick another name")
				}
				s.Bookmarks[name] = &store.Bookmark{
					Name: name, URL: url, Title: f.title, Notes: f.notes, Tags: splitCSV(f.tags),
					CreatedAt: now, UpdatedAt: now,
				}
				return nil
			})
			if err != nil {
				return err
			}
			audit("bookmark add", true, map[string]any{"name": name})
			out.P.Print("bookmark add", map[string]any{"name": name, "action": "added"}, nil)
			return nil
		},
	}
	c.Flags().StringVar(&url, "url", "", "the link, with its scheme and host (https://example.com)")
	f.bind(c)
	return c
}

// checkLink refuses a --url that is not a web link: it needs http or https
// and a host, such as https://example.com. A value equal to the one stored (an
// older Kongkow took any text) can be set again.
func checkLink(link, stored string) error {
	if link == stored {
		return nil
	}
	u, err := neturl.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return out.Usage("--url %s is not a web link; give one with https:// or http:// and a host, such as https://example.com", link)
	}
	return nil
}

func bookmarkEditCmd() *cobra.Command {
	var f textFlags
	var url string
	c := &cobra.Command{
		Use:   "edit NAME",
		Short: "Change a bookmark",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			changed := cmd.Flags().Changed
			err := store.Update(func(s *store.State) error {
				b := s.Bookmarks[name]
				if b == nil {
					return bookmarkNotFound(name)
				}
				if err := f.check(b.Title, b.Notes, b.Tags); err != nil {
					return err
				}
				if changed("url") {
					if strings.TrimSpace(url) == "" {
						return out.Usage("a bookmark needs its --url")
					}
					if err := checkText("url", url, b.URL); err != nil {
						return err
					}
					if err := checkLink(url, b.URL); err != nil {
						return err
					}
					b.URL = url
				}
				if changed("title") {
					b.Title = f.title
				}
				if changed("notes") {
					b.Notes = f.notes
				}
				if changed("tags") {
					b.Tags = splitCSV(f.tags)
				}
				b.UpdatedAt = time.Now().UTC()
				return nil
			})
			if err != nil {
				return err
			}
			audit("bookmark edit", true, map[string]any{"name": name})
			out.P.Print("bookmark edit", map[string]any{"name": name, "action": "changed"}, nil)
			return nil
		},
	}
	c.Flags().StringVar(&url, "url", "", "the link, with its scheme and host (https://example.com)")
	f.bind(c)
	return c
}

type bookmarkListResult struct {
	Bookmarks []bookmarkRow `json:"bookmarks"`
}

type bookmarkRow struct {
	Name  string   `json:"name"`
	URL   string   `json:"url"`
	Title string   `json:"title,omitempty"`
	Tags  []string `json:"tags,omitempty"`
}

func (r bookmarkListResult) Text(w *out.Lines) {
	if len(r.Bookmarks) == 0 {
		w.Fixed("No bookmarks yet: kongkow bookmark add NAME --url URL\n")
		return
	}
	for _, bm := range r.Bookmarks {
		if bm.Title == "" {
			w.Linef("%s  %s", store.ShowName(bm.Name), bm.URL)
			continue
		}
		w.Linef("%s  %s  %s", store.ShowName(bm.Name), bm.URL, bm.Title)
	}
}

// bookmarkView is a bookmark as `bookmark show` prints it (see channelView).
type bookmarkView struct{ *store.Bookmark }

func (v bookmarkView) Text(w *out.Lines) { w.Record(v.Bookmark) }

func bookmarkListCmd() *cobra.Command {
	var tags string
	c := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List bookmarks",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := bookmarkListResult{Bookmarks: []bookmarkRow{}}
			for _, b := range st.SortedBookmarks() {
				if hasTags(b.Tags, splitCSV(tags)) {
					r.Bookmarks = append(r.Bookmarks, bookmarkRow{Name: b.Name, URL: b.URL, Title: b.Title, Tags: b.Tags})
				}
			}
			out.P.Print("bookmark list", r, nil)
			return nil
		},
	}
	c.Flags().StringVar(&tags, "tags", "", "only the bookmarks with every one of these comma-separated tags")
	return c
}

func bookmarkShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show NAME",
		Short: "Show one bookmark",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			b := st.Bookmarks[args[0]]
			if b == nil {
				return bookmarkNotFound(args[0])
			}
			out.P.Print("bookmark show", bookmarkView{b}, nil)
			return nil
		},
	}
}

func bookmarkRenameCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "rename NAME NEW",
		Aliases: []string{"mv"},
		Short:   "Rename a bookmark",
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			name, to := args[0], args[1]
			if err := store.CheckName("bookmark", to); err != nil {
				return err
			}
			err := store.Update(func(s *store.State) error {
				b := s.Bookmarks[name]
				if b == nil {
					return bookmarkNotFound(name)
				}
				if s.Bookmarks[to] != nil {
					return exists("bookmark", to, "pick another name")
				}
				delete(s.Bookmarks, name)
				b.Name, b.UpdatedAt = to, time.Now().UTC()
				s.Bookmarks[to] = b
				return nil
			})
			if err != nil {
				return err
			}
			audit("bookmark rename", true, map[string]any{"name": name, "new": to})
			out.P.Print("bookmark rename", map[string]any{"name": name, "new": to, "action": "renamed"}, nil)
			return nil
		},
	}
}

func bookmarkRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove NAME",
		Aliases: []string{"rm"},
		Short:   "Forget a bookmark",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			err := store.Update(func(s *store.State) error {
				if s.Bookmarks[name] == nil {
					return bookmarkNotFound(name)
				}
				delete(s.Bookmarks, name)
				return nil
			})
			if err != nil {
				return err
			}
			audit("bookmark remove", true, map[string]any{"name": name})
			out.P.Print("bookmark remove", map[string]any{"name": name, "action": "removed"}, nil)
			return nil
		},
	}
}
