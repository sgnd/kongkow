package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// An edit that would leave a post empty is refused whichever field empties
// it: the title, the text from a file, or the images. The post stays as it
// was. An edit that empties one field while another holds something is a
// change like any other.
func TestAnEditThatEmptiesThePostIsRefused(t *testing.T) {
	setupJobs(t)
	empty := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	img := writeImage(t, "a.png", pngFile(t))
	run(t, 0, "post", "create", "t1", "--title", "Only a title")
	run(t, 0, "post", "create", "m1", "--media", img)
	for _, args := range [][]string{
		{"post", "edit", "n1", "--body-file", empty},
		{"post", "edit", "t1", "--title", ""},
		{"post", "edit", "m1", "--media", ""},
	} {
		if m := errMessage(runJSON(t, out.ExitUsage, args...)); !strings.Contains(m, "leave the post empty") {
			t.Errorf("%v: %s", args, m)
		}
	}
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if p := st.Posts["n1"]; p == nil || p.Body != "hi" {
		t.Errorf("n1 changed: %+v", p)
	}
	if p := st.Posts["t1"]; p == nil || p.Title != "Only a title" {
		t.Errorf("t1 changed: %+v", p)
	}
	if p := st.Posts["m1"]; p == nil || len(p.Media) != 1 {
		t.Errorf("m1 changed: %+v", p)
	}

	run(t, 0, "post", "edit", "n1", "--title", "Kept")
	run(t, 0, "post", "edit", "n1", "--body-file", empty)
	st, err = store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if p := st.Posts["n1"]; p == nil || p.Title != "Kept" || p.Body != "" {
		t.Errorf("n1 after emptying its text beside a title: %+v", p)
	}
}
