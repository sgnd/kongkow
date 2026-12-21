package cli

import (
	"strconv"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

type listItem struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Info string `json:"info,omitempty"`

	say out.Said // Info as text shows it, when kongkow wrote part of it
}

type listResult struct {
	Items []listItem `json:"items"`
}

func (r listResult) Text(w *out.Lines) {
	if len(r.Items) == 0 {
		w.Fixed("Nothing added yet: kongkow post draft NAME  or  kongkow dest add NAME\n")
		return
	}
	for _, it := range r.Items {
		if it.Info == "" {
			w.Linef("%s  %s", it.Kind, store.ShowName(it.Name))
			continue
		}
		info := out.Sayf("%s", it.Info)
		if it.say != "" {
			info = it.say
		}
		w.Linef("%s  %s  %s", it.Kind, store.ShowName(it.Name), info)
	}
}

func listCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List posts, destinations, collections and bookmarks",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := listResult{Items: []listItem{}}
			for _, p := range st.SortedPosts() {
				it := listItem{Kind: "post", Name: p.Name, Info: p.Title}
				if p.Title == "" {
					it.Info = strconv.Itoa(len(p.Body)) + " bytes"
					it.say = out.Sayf("%d bytes", len(p.Body))
				}
				r.Items = append(r.Items, it)
			}
			for _, d := range st.SortedDests() {
				it := listItem{Kind: "dest", Name: d.Name, Info: d.Kind}
				if d.Protected {
					it.Info += " protected"
					it.say = out.Sayf("%s protected", d.Kind)
				}
				r.Items = append(r.Items, it)
			}
			for _, c := range st.SortedCollections() {
				r.Items = append(r.Items, listItem{Kind: "collection", Name: c.Name, Info: c.Title})
			}
			for _, b := range st.SortedBookmarks() {
				r.Items = append(r.Items, listItem{Kind: "bookmark", Name: b.Name, Info: b.URL})
			}
			out.P.Print("list", r, nil)
			return nil
		},
	}
}
