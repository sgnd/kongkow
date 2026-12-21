package cli

import (
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

func protectDest(d *store.Dest, action string) error {
	if d == nil || !d.Protected || g.yes {
		return nil
	}
	return out.Errf(out.ExitPolicy, "PROTECTED_TARGET", "add --yes after the person agrees, or run the command at their terminal",
		"destination %s is protected; %s needs a person's yes", store.ShowName(d.Name), action)
}

// checkText refuses a new value of the flag that holds a line break, a tab,
// another control character, or a character that reorders text: such a
// value would reach notices, lists, doctor and logs. A value equal to the
// one stored (old, as an older kongkow accepted any text) can be set again.
func checkText(flag, value, stored string) error {
	if value == stored || !strings.ContainsFunc(value, notInLine) {
		return nil
	}
	return out.Usage("--%s holds a line break, a tab or another control character; give it as one line of plain text", flag)
}

// checkTexts is checkText for each value of a list flag; a value that is in
// the stored list can be set again.
func checkTexts(flag string, values, stored []string) error {
	for _, v := range values {
		if slices.Contains(stored, v) {
			continue
		}
		if err := checkText(flag, v, ""); err != nil {
			return err
		}
	}
	return nil
}

// checkBody refuses a post body that holds a control character other than
// a line break, a carriage return or a tab: a body is text and keeps those.
func checkBody(body, stored string) error {
	if body == stored || !strings.ContainsFunc(body, func(r rune) bool { return r != '\n' && r != '\r' && r != '\t' && notInLine(r) }) {
		return nil
	}
	return out.Usage("the body holds a control character or one that reorders text; only line breaks and tabs are kept")
}

// notInLine reports whether r has no place in one line of plain text: a C0
// or C1 control character (line breaks and tabs included), DEL, a line or
// paragraph separator, or a bidi embedding, override or isolate.
func notInLine(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' ||
		r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069'
}

func parseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
	}
	var last error
	for _, layout := range layouts {
		t, err := time.ParseInLocation(layout, s, time.Local)
		if err == nil {
			return t, nil
		}
		last = err
	}
	return time.Time{}, out.Usage("time %s is not understood (use RFC3339 or 2006-01-02 15:04): %v", out.Quote(s), last)
}

func actor() string {
	if a := os.Getenv("KONGKOW_ACTOR"); a != "" {
		return a
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "unknown"
}

// agentVars are the variables an AI agent's shell carries. One that is
// there counts whatever its value, so `CLAUDECODE= kongkow ...` cannot
// turn the agent's safety stops off. Tests empty the list.
var agentVars = []string{"KONGKOW_AGENT", "CLAUDECODE", "CODEX_THREAD_ID", "CURSOR_AGENT", "GEMINI_CLI"}

func isAgent() bool {
	for _, k := range agentVars {
		if _, ok := os.LookupEnv(k); ok {
			return true
		}
	}
	return false
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func readBodyFlag(body, bodyFile string) (string, error) {
	if bodyFile != "" {
		b, err := os.ReadFile(bodyFile)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	return body, nil
}
