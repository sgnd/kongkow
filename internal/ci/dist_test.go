package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// fakeGo is a `go` that writes a small file where `go build -o` points,
// so `make dist` runs in a moment and builds nothing.
const fakeGo = `#!/bin/sh
while [ $# -gt 0 ]; do
  case $1 in -o) shift; out=$1 ;; esac
  shift
done
printf 'not a binary\n' >"$out"
`

// Issue #71: `make dist` works for any PLATFORMS, one, two or all, and
// checksums.txt holds the version line and one line per archive it made.
func TestMakeDistForAnySubsetOfPlatforms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("make and the shell recipe")
	}
	for _, tool := range []string{"make", "tar", "zip"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s here", tool)
		}
	}
	mk, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fakeGo), 0o700); err != nil {
		t.Fatal(err)
	}
	all := "linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "Makefile"), mk, 0o600); err != nil {
		t.Fatal(err)
	}
	// one target in a fresh folder (no zip: the case of the issue), then
	// all, then two, which find the archives and binaries of the others
	// left over and must not list them
	for _, platforms := range []string{"linux/amd64", all, "linux/amd64 windows/amd64", "darwin/arm64 windows/arm64"} {
		cmd := exec.Command("make", "dist", "PLATFORMS="+platforms, "VERSION=v9.9.9")
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("make dist PLATFORMS=%q: %v\n%s", platforms, err, b)
		}
		sums, err := os.ReadFile(filepath.Join(work, "dist", "checksums.txt"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimRight(string(sums), "\n"), "\n")
		if !strings.HasPrefix(lines[0], "kongkow-release v9.9.9 ") {
			t.Errorf("%q: first line %q", platforms, lines[0])
		}
		var want, got []string
		for _, p := range strings.Fields(platforms) {
			os, arch, _ := strings.Cut(p, "/")
			ext := ".tar.gz"
			if os == "windows" {
				ext = ".zip"
			}
			want = append(want, "kongkow_"+os+"_"+arch+ext)
		}
		for _, l := range lines[1:] {
			f := strings.Fields(l)
			if len(f) != 2 || len(f[0]) != 64 {
				t.Errorf("%q: not a checksum line: %q", platforms, l)
				continue
			}
			got = append(got, strings.TrimPrefix(f[1], "*"))
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("PLATFORMS=%q: checksums.txt lists %v, want %v", platforms, got, want)
		}
	}
}

// An empty PLATFORMS stops with a clear error, and does not leave the
// checksum tool waiting on stdin.
func TestMakeDistRefusesNoPlatforms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("make and the shell recipe")
	}
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("no make here")
	}
	mk, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "Makefile"), mk, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("make", "dist", "PLATFORMS=", "VERSION=v9.9.9")
	cmd.Dir = work
	cmd.Stdin = strings.NewReader("not a checksum input\n")
	b, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(b), "PLATFORMS is empty") {
		t.Fatalf("make dist PLATFORMS=: %v\n%s", err, b)
	}
}
