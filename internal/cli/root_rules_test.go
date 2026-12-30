package cli

import (
	"errors"
	"strings"
	"testing"
)

// The printer hides tokens before it cuts: a hidden token does not count
// toward the limit, and a cut never lands inside a token that is still
// whole, where the piece left would not be hidden.
func TestErrorPrinterHidesBeforeItCuts(t *testing.T) {
	// longer than the limit as written, within it once the token is hidden
	short := strings.Repeat("a", maxErrText-40) + " /bot" + fakeBotToken + "/end"
	if len(short) <= maxErrText {
		t.Fatalf("the text must be longer than the limit: %d", len(short))
	}
	e := toErr(errors.New(short))
	// an error text with a space is quoted, so it ends in a quote
	if strings.Contains(e.Message, "[cut: ") || !strings.HasSuffix(e.Message, `/end"`) {
		t.Errorf("a text within the limit once hidden was cut: %q", e.Message[max(0, len(e.Message)-60):])
	}
	noToken(t, "short", e.Message)

	// the limit falls just after the bot's number starts
	long := strings.Repeat("a", maxErrText-6) + " /bot" + fakeBotToken + "/" + strings.Repeat("b", 5000)
	e = toErr(errors.New(long))
	if !strings.Contains(e.Message, "[cut: ") {
		t.Fatalf("a long text was not cut: %d bytes", len(e.Message))
	}
	if strings.Contains(e.Message, "/bot1") {
		t.Errorf("a piece of the token is left: %q", e.Message[max(0, len(e.Message)-60):])
	}
	noToken(t, "long", e.Message)
}

// A text with no character start before the limit is cut to nothing but
// the note, not past its first byte.
func TestCutTextWithNoCharacterStart(t *testing.T) {
	s := strings.Repeat("\x80", maxErrText+10)
	want := " [cut: 4106 more bytes]"
	if got := capText(s); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
