package cli

import (
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

func groupCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "group",
		Short: "Group posts and channels; --to @GROUP publishes to the channels of one",
	}
	c.AddCommand(groupCreateCmd(), groupEditCmd(), groupListCmd(), groupShowCmd(), groupRenameCmd(), groupRemoveCmd())
	return c
}

// textFlags are the title, notes and tags of a group or a bookmark.
type textFlags struct{ title, notes, tags string }

func (f *textFlags) bind(c *cobra.Command) {
	c.Flags().StringVar(&f.title, "title", "", "title")
	c.Flags().StringVar(&f.notes, "notes", "", "free text")
	c.Flags().StringVar(&f.tags, "tags", "", "comma-separated tags")
}

// check refuses new text that holds a control character; text equal to
// what is stored can be set again.
func (f *textFlags) check(title, notes string, tags []string) error {
	if err := checkText("title", f.title, title); err != nil {
		return err
	}
	if err := checkText("notes", f.notes, notes); err != nil {
		return err
	}
	return checkTexts("tags", splitCSV(f.tags), tags)
}

func groupCreateCmd() *cobra.Command {
	var f textFlags
	c := &cobra.Command{
		Use:   "create NAME",
		Short: "Make an empty group",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if err := store.CheckName("group", name); err != nil {
				return err
			}
			if err := f.check("", "", nil); err != nil {
				return err
			}
			now := time.Now().UTC()
			err := store.Update(func(s *store.State) error {
				if s.Groups[name] != nil {
					return exists("group", name, "pick another name")
				}
				s.Groups[name] = &store.Group{Name: name, Title: f.title, Notes: f.notes, Tags: splitCSV(f.tags), CreatedAt: now, UpdatedAt: now}
				return nil
			})
			if err != nil {
				return err
			}
			audit("group create", true, map[string]any{"name": name})
			out.P.Print("group create", map[string]any{"name": name, "action": "created"}, nil)
			return nil
		},
	}
	f.bind(c)
	return c
}

// member finds the post or channel a member name of `group edit` names:
// post:NAME, channel:NAME, or a plain NAME when only one of them has it.
func member(s *store.State, ref string) (kind, name string, err error) {
	if n, ok := strings.CutPrefix(ref, "post:"); ok {
		if s.Posts[n] == nil {
			return "", "", postNotFound(n)
		}
		return store.KindPost, n, nil
	}
	if n, ok := strings.CutPrefix(ref, "channel:"); ok {
		if s.Channels[n] == nil {
			return "", "", channelNotFound(n)
		}
		return store.KindChannel, n, nil
	}
	post, channel := s.Posts[ref] != nil, s.Channels[ref] != nil
	switch {
	case post && channel:
		return "", "", out.Usage("%s is a post and a channel; write post:NAME or channel:NAME", store.ShowName(ref))
	case post:
		return store.KindPost, ref, nil
	case channel:
		return store.KindChannel, ref, nil
	}
	return "", "", out.Errf(out.ExitNotFound, "POST_NOT_FOUND",
		"check the name; `kongkow list` shows posts and channels",
		"no post or channel is named %s", store.ShowName(ref))
}

func groupEditCmd() *cobra.Command {
	var f textFlags
	var add, remove string
	c := &cobra.Command{
		Use:   "edit NAME",
		Short: "Change the members and fields of a group",
		Long: `--add and --remove take posts and channels by name; when one name is a
post and a channel, write post:NAME or channel:NAME.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			changed := cmd.Flags().Changed
			err := store.Update(func(s *store.State) error {
				gr := s.Groups[name]
				if gr == nil {
					return groupNotFound(name)
				}
				if err := f.check(gr.Title, gr.Notes, gr.Tags); err != nil {
					return err
				}
				for _, ref := range splitCSV(add) {
					kind, n, err := member(s, ref)
					if err != nil {
						return err
					}
					if kind == store.KindPost {
						gr.Posts = addName(gr.Posts, n)
					} else {
						gr.Channels = addName(gr.Channels, n)
					}
				}
				for _, ref := range splitCSV(remove) {
					kind, n, err := member(s, ref)
					if err != nil {
						return err
					}
					if kind == store.KindPost {
						gr.Posts = dropName(gr.Posts, n)
					} else {
						gr.Channels = dropName(gr.Channels, n)
					}
				}
				if changed("title") {
					gr.Title = f.title
				}
				if changed("notes") {
					gr.Notes = f.notes
				}
				if changed("tags") {
					gr.Tags = splitCSV(f.tags)
				}
				gr.UpdatedAt = time.Now().UTC()
				return nil
			})
			if err != nil {
				return err
			}
			audit("group edit", true, map[string]any{"name": name})
			out.P.Print("group edit", map[string]any{"name": name, "action": "changed"}, nil)
			return nil
		},
	}
	f.bind(c)
	c.Flags().StringVar(&add, "add", "", "posts and channels to put in the group, separated by commas")
	c.Flags().StringVar(&remove, "remove", "", "posts and channels to take out of the group, separated by commas")
	return c
}

type groupListResult struct {
	Groups []groupRow `json:"groups"`
}

type groupRow struct {
	Name     string `json:"name"`
	Title    string `json:"title,omitempty"`
	Posts    int    `json:"posts"`
	Channels int    `json:"channels"`
}

func (r groupListResult) Text(w *out.Lines) {
	if len(r.Groups) == 0 {
		w.Fixed("No groups yet: kongkow group create NAME\n")
		return
	}
	for _, gr := range r.Groups {
		counts := out.Sayf("%s, %s", countOf(gr.Posts, "post"), countOf(gr.Channels, "channel"))
		if gr.Title == "" {
			w.Linef("%s  %s", store.ShowName(gr.Name), counts)
			continue
		}
		w.Linef("%s  %s  %s", store.ShowName(gr.Name), gr.Title, counts)
	}
}

func groupListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List groups with their member counts",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := groupListResult{Groups: []groupRow{}}
			for _, gr := range st.SortedGroups() {
				r.Groups = append(r.Groups, groupRow{Name: gr.Name, Title: gr.Title, Posts: len(gr.Posts), Channels: len(gr.Channels)})
			}
			out.P.Print("group list", r, nil)
			return nil
		},
	}
}

// groupView is a group as `group show` prints it (see channelView).
type groupView struct{ *store.Group }

func (v groupView) Text(w *out.Lines) { w.Record(v.Group) }

func groupShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show NAME",
		Short: "Show a group and its members, by kind",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			gr := st.Groups[args[0]]
			if gr == nil {
				return groupNotFound(args[0])
			}
			out.P.Print("group show", groupView{gr}, nil)
			return nil
		},
	}
}

func groupRenameCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "rename NAME NEW",
		Aliases: []string{"mv"},
		Short:   "Rename a group",
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			name, to := args[0], args[1]
			if err := store.CheckName("group", to); err != nil {
				return err
			}
			err := store.Update(func(s *store.State) error {
				gr := s.Groups[name]
				if gr == nil {
					return groupNotFound(name)
				}
				if s.Groups[to] != nil {
					return exists("group", to, "pick another name")
				}
				delete(s.Groups, name)
				gr.Name, gr.UpdatedAt = to, time.Now().UTC()
				s.Groups[to] = gr
				return nil
			})
			if err != nil {
				return err
			}
			audit("group rename", true, map[string]any{"name": name, "new": to})
			out.P.Print("group rename", map[string]any{"name": name, "new": to, "action": "renamed"}, nil)
			return nil
		},
	}
}

func groupRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove NAME",
		Aliases: []string{"rm"},
		Short:   "Forget a group; its posts and channels stay",
		Args:    cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			err := store.Update(func(s *store.State) error {
				if s.Groups[name] == nil {
					return groupNotFound(name)
				}
				delete(s.Groups, name)
				return nil
			})
			if err != nil {
				return err
			}
			audit("group remove", true, map[string]any{"name": name})
			out.P.Print("group remove", map[string]any{"name": name, "action": "removed"}, nil)
			return nil
		},
	}
}
