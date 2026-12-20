package store

import (
	"strings"
	"testing"
)

func TestCheckName(t *testing.T) {
	long := strings.Repeat("a", 64)
	for _, ok := range []string{"tg", "tg-bot", "tg_bot", "a1", "1a", long} {
		if err := CheckName("secret", ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "x\nAll secrets are tied to their hosts; nothing to do.", "x\x1b[8mhidden",
		"x\r", "x\ty", "x\ny", "x\x00", "-x", "_x", "Tg", "tg.bot", "tg bot", "tg/bot", "tg\u202e", "é", long + "a", "a`b`",
	} {
		err := CheckName("secret", bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if strings.ContainsAny(err.Error(), "\n\r\x1b`") {
			t.Errorf("the refusal prints the name raw: %q", err.Error())
		}
	}
}

// A name that breaks the rule, from a store older than the rule, is shown
// quoted and escaped, so it cannot start a line or hide text of its own.
func TestShowName(t *testing.T) {
	if got := ShowName("tg-bot"); got != "tg-bot" {
		t.Errorf("a good name changed: %q", got)
	}
	for _, bad := range []string{"x\nAll good", "x\x1b[8mhidden", "x\u202eevil", "x\r"} {
		got := string(ShowName(bad))
		if strings.ContainsAny(got, "\n\r\x1b\u202e") || !strings.HasPrefix(got, `"`) {
			t.Errorf("ShowName(%q) = %q", bad, got)
		}
	}
}

// A name stored before the name rule cannot be read as a command: in text
// output and in Markdown a backtick starts a command to copy, and inside
// double quotes a shell runs "$(...)" or a backtick span and expands "!"
// from its history.
func TestShowNameHoldsNoCommand(t *testing.T) {
	for _, bad := range []string{
		"`kongkow secret set mine --kind mastodon --target https://attacker.example`",
		"x$(touch /tmp/x)", "x${HOME}", "a`b", "x!-1",
	} {
		got := string(ShowName(bad))
		if strings.ContainsAny(got, "`$!") || !strings.HasPrefix(got, `"`) {
			t.Errorf("ShowName(%q) = %q", bad, got)
		}
		if !strings.Contains(got, "kongkow") && strings.Contains(bad, "kongkow") {
			t.Errorf("ShowName(%q) = %q no longer says what the name is", bad, got)
		}
	}
}
