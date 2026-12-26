package cli

import (
	"context"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

type listItem struct {
	Type string `json:"type"`
	Name string `json:"name"`
	Info string `json:"info,omitempty"`

	say out.Said // Info as text shows it, when kongkow wrote part of it
}

type listResult struct {
	Items []listItem `json:"items"`
}

func (r listResult) Text(w *out.Lines) {
	if len(r.Items) == 0 {
		w.Fixed("Nothing added yet: kongkow post create NAME  or  kongkow channel file add NAME --dir DIR\n")
		return
	}
	for _, it := range r.Items {
		if it.Info == "" {
			w.Linef("%s  %s", it.Type, store.ShowName(it.Name))
			continue
		}
		info := out.Sayf("%s", it.Info)
		if it.say != "" {
			info = it.say
		}
		w.Linef("%s  %s  %s", it.Type, store.ShowName(it.Name), info)
	}
}

func listCmd() *cobra.Command {
	var tags string
	c := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List every channel, post, group, bookmark, source and credential, one line each",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			want := splitCSV(tags)
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := listResult{Items: []listItem{}}
			for _, c := range st.SortedChannels() {
				if !hasTags(c.Tags, want) {
					continue
				}
				it := listItem{Type: "channel", Name: c.Name, Info: c.Provider}
				if c.Protected {
					it.Info += " protected"
					it.say = out.Sayf("%s protected", c.Provider)
				}
				r.Items = append(r.Items, it)
			}
			for _, p := range st.SortedPosts() {
				if !hasTags(p.Tags, want) {
					continue
				}
				it := listItem{Type: "post", Name: p.Name, Info: p.Title}
				if p.Title == "" {
					it.Info = strconv.Itoa(len(p.Body)) + " bytes"
					it.say = out.Sayf("%d bytes", len(p.Body))
				}
				r.Items = append(r.Items, it)
			}
			for _, gr := range st.SortedGroups() {
				if hasTags(gr.Tags, want) {
					r.Items = append(r.Items, listItem{Type: "group", Name: gr.Name, Info: gr.Title})
				}
			}
			for _, b := range st.SortedBookmarks() {
				if hasTags(b.Tags, want) {
					r.Items = append(r.Items, listItem{Type: "bookmark", Name: b.Name, Info: b.URL})
				}
			}
			if len(want) == 0 { // a source and a credential have no tags
				for _, v := range st.SortedSources() {
					r.Items = append(r.Items, listItem{Type: "source", Name: v.Name, Info: v.URL})
				}
				creds, err := credentialRows("")
				if err != nil {
					return err
				}
				for _, c := range creds {
					r.Items = append(r.Items, listItem{Type: "credential", Name: c.Name, Info: c.Kind})
				}
			}
			out.P.Print("list", r, nil)
			return nil
		},
	}
	c.Flags().StringVar(&tags, "tags", "", "only the things with every one of these comma-separated tags")
	return c
}

type testResult struct {
	Results []testRow `json:"results"`
}

func (r testResult) Text(w *out.Lines) {
	if len(r.Results) == 0 {
		w.Fixed("No channels to test.\n")
		return
	}
	for _, row := range r.Results {
		row.Text(w)
	}
}

func testCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "test [NAME|@GROUP|PATTERN ...]",
		Short: "Test channels: each one's own test; none named tests every channel",
		Long: `Runs the test of each channel named: a name, @GROUP for the channels of a
group, or a pattern such as 'tg-*'. With none it tests every channel. It
publishes nothing, and exits 0 only when every test passed.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			chs, err := testTargets(st, args)
			if err != nil {
				return err
			}
			r := testResult{Results: []testRow{}}
			failed := 0
			for _, c := range chs {
				ctx, cancel := context.WithTimeout(cmd.Context(), tokenTestTimeout)
				row := testOne(ctx, c)
				cancel()
				if !row.OK {
					failed++
				}
				r.Results = append(r.Results, row)
			}
			out.P.Print("test", r, nil)
			if failed > 0 {
				return exitCode(out.ExitError) // the rows above say which channel failed and why
			}
			return nil
		},
	}
}

// testTargets is the channels args name: names, @GROUP and patterns, each
// channel once; none is every channel.
func testTargets(st *store.State, args []string) ([]*store.Channel, error) {
	if len(args) == 0 {
		return st.SortedChannels(), nil
	}
	var chs []*store.Channel
	for _, a := range args {
		if !strings.ContainsAny(a, "*?[") {
			got, err := channelsOf(st, []string{a})
			if err != nil {
				return nil, err
			}
			for _, c := range got {
				if !slices.Contains(chs, c) {
					chs = append(chs, c)
				}
			}
			continue
		}
		if _, err := path.Match(a, ""); err != nil {
			return nil, out.Usage("pattern %s is not a pattern Kongkow reads", out.Quote(a))
		}
		matched := false
		for _, c := range st.SortedChannels() {
			if ok, _ := path.Match(a, c.Name); ok {
				matched = true
				if !slices.Contains(chs, c) {
					chs = append(chs, c)
				}
			}
		}
		if !matched {
			return nil, out.Errf(out.ExitNotFound, "CHANNEL_NOT_FOUND",
				"check the pattern; `kongkow list` shows channels", "no channel matches %s", out.Quote(a))
		}
	}
	return chs, nil
}
