package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A document that people read as the state of the newest release says when
// a feature comes in one of two ways: "since vX.Y.Z" for a released one,
// "comes with vX.Y.Z" for one that is only on main. Both name a version, so
// they can be compared with the newest CHANGELOG heading. "not yet in a
// release" names none and stays behind when the release ships, so it is
// not used.
var (
	unversionedMark = regexp.MustCompile(`(?i)not\s+(?:yet\s+)?in\s+a\s+release`)
	versionMark     = regexp.MustCompile(`(?i)\b(since|comes\s+with)\s+v(\d+)\.(\d+)\.(\d+)`)
	releaseHeading  = regexp.MustCompile(`(?m)^## v(\d+)\.(\d+)\.(\d+) - `)
)

func versionOf(t *testing.T, parts []string) []int {
	t.Helper()
	v := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatal(err)
		}
		v[i] = n
	}
	return v
}

// newestRelease is the version of the first release heading of a CHANGELOG.
func newestRelease(t *testing.T, changelog string) []int {
	t.Helper()
	m := releaseHeading.FindStringSubmatch(changelog)
	if m == nil {
		t.Fatal("no release heading in the CHANGELOG")
	}
	return versionOf(t, m[1:])
}

// releaseMarkFaults is every mark in body that is not true when newest is
// the newest release.
func releaseMarkFaults(t *testing.T, body string, newest []int) []string {
	t.Helper()
	var faults []string
	for _, m := range unversionedMark.FindAllString(body, -1) {
		faults = append(faults, fmt.Sprintf("%q names no version: write \"comes with vX.Y.Z\"", m))
	}
	for _, m := range versionMark.FindAllStringSubmatch(body, -1) {
		released := slices.Compare(versionOf(t, m[2:]), newest) <= 0
		since := strings.EqualFold(m[1], "since")
		if since && !released {
			faults = append(faults, fmt.Sprintf("%q names a version the CHANGELOG does not have yet", m[0]))
		}
		if !since && released {
			faults = append(faults, fmt.Sprintf("%q is out of date: that version is in the CHANGELOG", m[0]))
		}
	}
	return faults
}

func TestDocsNameReleasedFeaturesAsReleased(t *testing.T) {
	newest := newestRelease(t, repoFile(t, "CHANGELOG.md"))
	for _, file := range [][]string{
		{"README.md"},
		{"docs", "plan.md"},
		{"docs", "credentials.md"},
		{"skills", "kongkow", "SKILL.md"},
	} {
		for _, fault := range releaseMarkFaults(t, repoFile(t, file...), newest) {
			t.Errorf("%s: %s", strings.Join(file, "/"), fault)
		}
	}
}

func TestReleaseMarkFaults(t *testing.T) {
	newest := newestRelease(t, "# Changelog\n\n## v1.2.0 - 2026-12-30\n\n## v1.1.0 - 2026-12-24\n")
	for _, c := range []struct {
		body   string
		faults int
	}{
		{"`comments` (on main, not yet in a release)", 1},
		{"on main, not yet\nin a release", 1},
		{"comes with v1.2.0", 1},
		{"comes\nwith v1.1.9", 1},
		{"since v1.2.1", 1},
		{"since v1.10.0", 1},
		{"Threads (since v1.2.0; through your own app)", 0},
		{"since v1.1.0", 0},
		{"comes with v1.2.1", 0},
		{"comes with v1.10.0", 0},
		{"no mark at all", 0},
	} {
		if got := releaseMarkFaults(t, c.body, newest); len(got) != c.faults {
			t.Errorf("%q: %d faults %q, want %d", c.body, len(got), got, c.faults)
		}
	}
}
