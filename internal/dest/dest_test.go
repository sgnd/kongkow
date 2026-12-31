package dest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/store"
)

func TestPublishFile(t *testing.T) {
	dir := t.TempDir()
	d := &store.Channel{Name: "out", Provider: store.File, Dir: dir}
	r, err := Publish(t.Context(), d, Content{Name: "hello", Title: "Hi", Body: "world"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Path == "" {
		t.Fatal("empty path")
	}
	b, err := os.ReadFile(r.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(r.Path) {
		t.Fatalf("path %q", r.Path)
	}
	if string(b) == "" || !contains(string(b), "world") {
		t.Fatalf("body %q", b)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		(len(s) > 0 && (func() bool {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
			return false
		})()))
}

func TestPublishFileNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	d := &store.Channel{Name: "out", Provider: store.File, Dir: dir}
	// Three publishes in the same second used to land on one file name.
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		r, err := Publish(t.Context(), d, Content{Name: "hello", Body: "world"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		seen[r.Path] = true
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 3 || len(seen) != 3 {
		t.Fatalf("want 3 files, got %d on disk, %d paths", len(ents), len(seen))
	}
}

// FilePath numbers a taken name, and writeAt never writes over a file.
func TestFilePathNumbersTakenNames(t *testing.T) {
	dir := t.TempDir()
	d := &store.Channel{Name: "f", Provider: store.File, Dir: dir}
	now := time.Date(2026, 11, 18, 11, 26, 16, 0, time.UTC)
	p1, err := FilePath(d, "hello", now)
	if err != nil || writeAt(p1, []byte("one")) != nil {
		t.Fatal(err)
	}
	p2, err := FilePath(d, "hello", now)
	if err != nil {
		t.Fatal(err)
	}
	if p1 != filepath.Join(dir, "20261118T112616Z_hello.md") || p2 != filepath.Join(dir, "20261118T112616Z_hello_2.md") {
		t.Fatalf("paths %q %q", p1, p2)
	}
	if err := writeAt(p1, []byte("two")); err == nil {
		t.Fatal("wrote over a file")
	}
	if b, _ := os.ReadFile(p1); string(b) != "one" {
		t.Fatalf("first file was overwritten: %q", b)
	}
}

// Issue #70: testing a file channel writes nothing. A missing folder is
// named, not made; a publish makes it.
func TestTestAFileChannelWritesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	d := &store.Channel{Name: "out", Provider: store.File, Dir: dir}
	r, err := Test(t.Context(), d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Missing || !contains(r.Detail, dir) {
		t.Errorf("missing folder: %+v", r)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the test made %s: %v", dir, err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if r, err := Test(t.Context(), d, nil); err != nil || r.Missing {
		t.Errorf("present folder: %+v %v", r, err)
	}
}

// A folder that can never be made fails the test on every system, and
// the test still makes nothing: its nearest existing ancestor is a file
// (Windows says "not exist" there, Unix "not a directory").
func TestTestAFolderUnderAFileFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(file, "out"), filepath.Join(file, "a", "b")} {
		_, err := Test(t.Context(), &store.Channel{Name: "out", Provider: store.File, Dir: dir}, nil)
		if err == nil || !contains(err.Error(), "not a folder") {
			t.Errorf("%s: %v", dir, err)
		}
	}
}

// A missing folder whose nearest existing ancestor cannot be written to
// fails the test: the publish could not make it.
func TestTestAFolderUnderAReadOnlyFolderFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows folder rights are not mode bits")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	ro := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	dir := filepath.Join(ro, "a", "out")
	_, err := Test(t.Context(), &store.Channel{Name: "out", Provider: store.File, Dir: dir}, nil)
	if err == nil || !contains(err.Error(), "cannot write") {
		t.Errorf("read-only ancestor: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ro, "a")); !os.IsNotExist(err) {
		t.Errorf("the test made a folder: %v", err)
	}
}

// Windows does not honour the read-only attribute on a folder (Documents
// and Pictures often carry it), so a missing folder under one passes the
// test: the publish makes it there.
func TestTestAFolderUnderAReadOnlyAttributeFolderPassesOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the read-only attribute of a Windows folder")
	}
	parent := filepath.Join(t.TempDir(), "docs")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o500); err != nil { // sets the read-only attribute
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	if fi, err := os.Stat(parent); err != nil || fi.Mode().Perm()&0o200 != 0 {
		t.Fatalf("the attribute is not set: %v %v", fi, err)
	}
	dir := filepath.Join(parent, "kongkow-out")
	r, err := Test(t.Context(), &store.Channel{Name: "out", Provider: store.File, Dir: dir}, nil)
	if err != nil || !r.Missing {
		t.Fatalf("read-only attribute folder: %+v %v", r, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the test made %s: %v", dir, err)
	}
}

// A broken symlink at the folder path is something there, so the publish
// could not make the folder: the test fails.
func TestTestABrokenSymlinkFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs rights on Windows")
	}
	base := t.TempDir()
	dir := filepath.Join(base, "out")
	if err := os.Symlink(filepath.Join(base, "gone"), dir); err != nil {
		t.Fatal(err)
	}
	_, err := Test(t.Context(), &store.Channel{Name: "out", Provider: store.File, Dir: dir}, nil)
	if err == nil || !contains(err.Error(), "cannot be made") {
		t.Errorf("broken symlink: %v", err)
	}
}

// A link whose target cannot be reached, here one to itself, is not said
// to point at a path that does not exist.
func TestTestALinkThatCannotBeReached(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs rights on Windows")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(link, link); err != nil {
		t.Fatal(err)
	}
	_, err := Test(t.Context(), &store.Channel{Name: "out", Provider: store.File, Dir: filepath.Join(link, "out")}, nil)
	if err == nil || !contains(err.Error(), link+" is a link to a path kongkow cannot reach") {
		t.Errorf("a link to itself: %v", err)
	}
}

// A broken symlink higher up in the path stops the publish as one at its
// end does: the test fails and names the link, and makes nothing.
func TestTestABrokenSymlinkHigherUpFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs rights on Windows")
	}
	base := t.TempDir()
	gone := filepath.Join(base, "gone")
	link := filepath.Join(base, "link")
	if err := os.Symlink(gone, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(link, "out"), filepath.Join(link, "a", "b")} {
		r, err := Test(t.Context(), &store.Channel{Name: "out", Provider: store.File, Dir: dir}, nil)
		if err == nil || !contains(err.Error(), link+" is a link to a path that does not exist") {
			t.Errorf("%s: %+v %v", dir, r, err)
		}
	}
	if _, err := os.Lstat(gone); !os.IsNotExist(err) {
		t.Errorf("the test made %s: %v", gone, err)
	}

	// a link to a folder that is there is no obstacle
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	if r, err := Test(t.Context(), &store.Channel{Name: "out", Provider: store.File, Dir: filepath.Join(link, "out")}, nil); err != nil || !r.Missing {
		t.Errorf("a link that works: %+v %v", r, err)
	}
}
