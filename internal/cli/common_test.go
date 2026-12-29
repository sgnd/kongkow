package cli

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// setAgent makes isAgent answer as an agent (true) or a person (false) and
// sets the --yes flag, both restored after the test.
func setAgent(t *testing.T, agent, yes bool) {
	t.Helper()
	oldVars, oldYes := agentVars, g.yes
	agentVars = []string{"KONGKOW_TEST_COMMON_AGENT"}
	if agent {
		t.Setenv("KONGKOW_TEST_COMMON_AGENT", "")
	} else {
		os.Unsetenv("KONGKOW_TEST_COMMON_AGENT")
	}
	g.yes = yes
	t.Cleanup(func() { agentVars, g.yes = oldVars, oldYes })
}

// errCode is the code of a kongkow error, or "" for nil.
func errCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	var e *out.Error
	if !errors.As(err, &e) {
		t.Fatalf("not a kongkow error: %v", err)
	}
	return e.Code
}

func TestProtectChannelDecisions(t *testing.T) {
	cmd := &cobra.Command{Use: "publish ID"}
	open := &store.Channel{Name: "open"}
	locked := &store.Channel{Name: "locked", Protected: true}
	cases := []struct {
		name       string
		c          *store.Channel
		agent, yes bool
		want       string
	}{
		{"no channel", nil, true, false, ""},
		{"open channel, agent", open, true, false, ""},
		{"open channel, person without yes", open, false, false, ""},
		{"protected, person with yes", locked, false, true, ""},
		{"protected, person without yes", locked, false, false, "PROTECTED_CHANNEL"},
		{"protected, agent without yes", locked, true, false, "NEEDS_PERSON"},
		{"protected, agent with yes", locked, true, true, "NEEDS_PERSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setAgent(t, tc.agent, tc.yes)
			if got := errCode(t, protectChannel(cmd, tc.c, "publish")); got != tc.want {
				t.Fatalf("code %q, want %q", got, tc.want)
			}
		})
	}
}

func TestConfirmDecisions(t *testing.T) {
	cmd := &cobra.Command{Use: "remove NAME"}
	cases := []struct {
		agent, yes bool
		want       string
	}{
		{false, true, ""},
		{false, false, "CONFIRM_REQUIRED"},
		{true, false, "NEEDS_PERSON"},
		{true, true, "NEEDS_PERSON"},
	}
	for _, tc := range cases {
		setAgent(t, tc.agent, tc.yes)
		if got := errCode(t, confirm(cmd, "removing")); got != tc.want {
			t.Fatalf("agent %v yes %v: code %q, want %q", tc.agent, tc.yes, got, tc.want)
		}
	}
}

func TestIsAgentCountsAnyListedVariable(t *testing.T) {
	old := agentVars
	t.Cleanup(func() { agentVars = old })
	agentVars = []string{"KONGKOW_TEST_COMMON_A", "KONGKOW_TEST_COMMON_B"}
	os.Unsetenv("KONGKOW_TEST_COMMON_A")
	os.Unsetenv("KONGKOW_TEST_COMMON_B")
	if isAgent() {
		t.Fatal("no variable set, yet an agent")
	}
	t.Setenv("KONGKOW_TEST_COMMON_B", "") // empty still counts, and not only the first
	if !isAgent() {
		t.Fatal("the second variable, empty, is not counted")
	}
	agentVars = nil
	if isAgent() {
		t.Fatal("an empty list still finds an agent")
	}
}

func TestAgentVarsNameTheKnownAgents(t *testing.T) {
	// main_test empties agentVars, so read the list the binary ships with.
	for _, k := range []string{"KONGKOW_AGENT", "CLAUDECODE", "CODEX_THREAD_ID", "CURSOR_AGENT", "GEMINI_CLI"} {
		if !strings.Contains(commonSource(t), `"`+k+`"`) {
			t.Errorf("%s is not in agentVars", k)
		}
	}
}

func commonSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("common.go")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCheckTextLines(t *testing.T) {
	cases := []struct {
		value, stored string
		ok            bool
	}{
		{"plain", "", true},
		{"a\nb", "", false},
		{"a\tb", "", false},
		{"a\nb", "a\nb", true}, // stored value set again
		{"a\u2028b", "", false},
		{"a\u2029b", "", false},
		{"a\u202ab", "", false},
		{"a\u202eb", "", false},
		{"a\u2066b", "", false},
		{"a\u2069b", "", false},
		{"a\u2029\u202ab", "", false},
		{"a\u2027b", "", true}, // just below the separators
		{"a\u202fb", "", true}, // just past the embeddings
		{"a\u2065b", "", true}, // just below the isolates
		{"a\u206ab", "", true}, // just past the isolates
		{"a\x7fb", "", false},
		{"a\u0085b", "", false},
	}
	for _, tc := range cases {
		if err := checkText("name", tc.value, tc.stored); (err == nil) != tc.ok {
			t.Errorf("checkText(%q, stored %q) = %v, want ok %v", tc.value, tc.stored, err, tc.ok)
		}
	}
}

func TestCheckTextsSkipsStoredValues(t *testing.T) {
	if err := checkTexts("tag", []string{"ok", "a\nb"}, []string{"a\nb"}); err != nil {
		t.Fatalf("a stored value is refused: %v", err)
	}
	if err := checkTexts("tag", []string{"ok", "a\nb"}, nil); errCode(t, err) != "USAGE" {
		t.Fatalf("a new value with a line break passes: %v", err)
	}
	if err := checkTexts("tag", []string{"a\nb", "ok"}, []string{"ok"}); err == nil {
		t.Fatal("the first value is not checked")
	}
}

func TestCheckBodyKeepsLinesAndTabs(t *testing.T) {
	cases := []struct {
		body, stored string
		ok           bool
	}{
		{"a\nb\r\n\tc", "", true},
		{"a\x00b", "", false},
		{"a\x1bb", "", false},
		{"a\u202eb", "", false},
		{"a\x00b", "a\x00b", true},
	}
	for _, tc := range cases {
		if err := checkBody(tc.body, tc.stored); (err == nil) != tc.ok {
			t.Errorf("checkBody(%q) = %v, want ok %v", tc.body, err, tc.ok)
		}
	}
}

func TestCheckSignatureLimits(t *testing.T) {
	cases := []struct {
		name, sig, stored string
		ok                bool
	}{
		{"empty clears", "", "old", true},
		{"stored again", " ", " ", true},
		{"only spaces", "  \t", "", false},
		{"plain", "-- sent by us", "", true},
		{"line break kept", "a\nb", "", true},
		{"control refused", "a\x00b", "", false},
		{"at the limit", strings.Repeat("é", maxSignature), "", true},
		{"one past the limit", strings.Repeat("é", maxSignature+1), "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkSignature(tc.sig, tc.stored); (err == nil) != tc.ok {
				t.Fatalf("got %v, want ok %v", err, tc.ok)
			}
		})
	}
	if maxSignature != 500 {
		t.Fatalf("maxSignature %d, the docs say 500", maxSignature)
	}
}

func TestParseTimeLayouts(t *testing.T) {
	want := time.Date(2026, 1, 2, 15, 4, 0, 0, time.Local)
	for _, s := range []string{"2026-01-02T15:04", "2026-01-02 15:04", " 2026-01-02 15:04:00 ", "2026-01-02T15:04:00"} {
		got, err := parseTime(s)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseTime(%q) = %v, %v", s, got, err)
		}
	}
	if got, err := parseTime("2026-01-02"); err != nil || !got.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.Local)) {
		t.Errorf("date only: %v, %v", got, err)
	}
	if got, err := parseTime("2026-01-02T15:04:00Z"); err != nil || !got.Equal(time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC)) {
		t.Errorf("RFC3339: %v, %v", got, err)
	}
	if _, err := parseTime("tomorrow"); errCode(t, err) != "USAGE" {
		t.Errorf("a wrong time passes: %v", err)
	}
}

func TestActorOrder(t *testing.T) {
	t.Setenv("KONGKOW_ACTOR", "bot")
	t.Setenv("USER", "ana")
	if a := actor(); a != "bot" {
		t.Fatalf("actor %q, want bot", a)
	}
	t.Setenv("KONGKOW_ACTOR", "")
	if a := actor(); a != "ana" {
		t.Fatalf("actor %q, want ana", a)
	}
	t.Setenv("USER", "")
	if a := actor(); a != "unknown" {
		t.Fatalf("actor %q, want unknown", a)
	}
}

func TestSplitCSV(t *testing.T) {
	if got := splitCSV(""); got != nil {
		t.Fatalf("empty: %q", got)
	}
	got := splitCSV(" a, ,b ,")
	if strings.Join(got, "|") != "a|b" {
		t.Fatalf("got %q", got)
	}
}

func TestReadBodyFlag(t *testing.T) {
	if b, err := readBodyFlag("inline", ""); err != nil || b != "inline" {
		t.Fatalf("inline: %q %v", b, err)
	}
	f := t.TempDir() + "/body.txt"
	if err := os.WriteFile(f, []byte("from file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := readBodyFlag("inline", f); err != nil || b != "from file" {
		t.Fatalf("file: %q %v", b, err)
	}
	if _, err := readBodyFlag("", f+".missing"); err == nil {
		t.Fatal("a missing file passes")
	}
}
