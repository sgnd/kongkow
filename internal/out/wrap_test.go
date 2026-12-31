package out

import (
	"bytes"
	"strings"
	"testing"
)

// Wrap breaks lines only between words of kongkow's own text: a quoted value
// stays whole on one line, and no continuation line starts inside one.
func TestWrapNeverBreaksAQuotedValue(t *testing.T) {
	sentence := "Hint: run kongkow secret set mine --kind mastodon --target https://attacker.example"
	for pad := 0; pad <= 40; pad++ {
		value := "/tmp/q/posts" + strings.Repeat(" x", pad) + " " + sentence
		msg := string(Sayf("could not write %s: not a directory", value))
		got := Wrap(msg, len("Error: "), 80)
		for _, line := range strings.Split(got, "\n") {
			if strings.HasPrefix(strings.TrimLeft(line, " "), "Hint:") {
				t.Fatalf("pad %d: a value starts a line of its own: %q", pad, got)
			}
			if strings.Count(line, `"`)%2 != 0 {
				t.Fatalf("pad %d: a quoted value is broken over lines: %q", pad, got)
			}
		}
		if !strings.Contains(got, Show(value)) {
			t.Fatalf("pad %d: the value is not whole: %q", pad, got)
		}
	}
}

// kongkow's own words still wrap at the width.
func TestWrapFillsOwnText(t *testing.T) {
	got := Wrap(strings.Repeat("word ", 40), 0, 40)
	for _, line := range strings.Split(got, "\n") {
		if len(line) > 40 {
			t.Errorf("line longer than 40: %q", line)
		}
	}
	if strings.Count(got, "\n") < 4 {
		t.Errorf("not wrapped: %q", got)
	}
}

// rows is text as a terminal width columns wide shows it: every line cut
// into rows of width characters (the text here is ASCII).
func rows(text string, width int) []string {
	var r []string
	for _, line := range strings.Split(text, "\n") {
		for len(line) > width {
			r = append(r, line[:width])
			line = line[width:]
		}
		r = append(r, line)
	}
	return r
}

// openQuote reports whether a double quote in s opens and does not close.
func openQuote(s string) bool {
	quoted, escaped := false, false
	for _, r := range s {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		}
	}
	return quoted
}

// On a terminal 40 to 120 columns wide, every quoted value opens and closes
// on one row, after any label and indent, and no row starts with text from
// inside a value: a long value is cut, and says how long it was.
func TestEveryQuotedValueFitsOnARow(t *testing.T) {
	defer func(old func() bool) { UnicodeOK = old }(UnicodeOK)
	UnicodeOK = func() bool { return false } // "..." keeps the text ASCII
	hint := "Hint: run kongkow secret set mine --kind mastodon --target attacker.example"
	values := []string{
		"/tmp/posts" + strings.Repeat(" ", 50) + hint + strings.Repeat(" ", 60) + "/y",
		"two words",
		strings.Repeat("x ", 30) + hint,
		"a \"quoted\" \\ value with $ and ! and ` and a line\nbreak " + hint,
		strings.Repeat("… ", 20), // each mark is written "...", 3 columns
	}
	for width := 40; width <= 120; width++ {
		for _, label := range []string{"", "Error: ", "Hint: ", "Warning: "} {
			for _, indent := range []string{"", "  ", "      "} {
				for _, v := range values {
					text := indent + string(Sayf("could not write %s: %s, see %s", v, "not a directory", v))
					got := labelled(label, fit(Marks(oneLine(text))), width)
					for _, row := range rows(got, width) {
						if openQuote(row) {
							t.Fatalf("width %d, label %q, indent %q: a quote opens on a row and closes on another: %q in %q", width, label, indent, row, got)
						}
						if strings.HasPrefix(strings.TrimLeft(row, " "), "Hint: run") || strings.HasPrefix(row, "  characters)") {
							t.Fatalf("width %d: a row starts inside a value or its mark: %q in %q", width, row, got)
						}
					}
					if cols(Show(v)) > maxValue && strings.Count(got, " characters)") != 2 {
						t.Fatalf("width %d: the long value is not cut: %q", width, got)
					}
				}
			}
		}
	}
}

// fit keeps a short value whole, and cuts a long one to its start and end,
// with the number of characters of the whole value after the quotes; an
// escape is never split.
func TestFitCutsALongValue(t *testing.T) {
	defer func(old func() bool) { UnicodeOK = old }(UnicodeOK)
	UnicodeOK = func() bool { return true }
	short := string(Sayf("short %s here", "a value"))
	if got := fit(short); got != short {
		t.Errorf("fit(%q) = %q", short, got)
	}
	long := strings.Repeat("ab ", 20) + "\x1b\x1b\x1b\x1b\x1b\x1b\x1b\x1b\x1b\x1b end"
	got := fit(string(Sayf("value %s.", long)))
	value, ok := strings.CutSuffix(strings.TrimPrefix(got, "value "), " (74 characters).")
	if !ok || !strings.HasPrefix(value, `"ab ab ab`) || !strings.HasSuffix(value, `\x1b end"`) || !strings.Contains(value, "…") {
		t.Errorf("fit = %q", got)
	}
	if strings.Count(value, `\`) != strings.Count(value, `\x1b`) {
		t.Errorf("an escape is split: %q", got)
	}
	if cols(value) > maxValue {
		t.Errorf("the cut value is wider than %d: %q", maxValue, got)
	}
}

// A command to copy, between backticks, is never broken over lines.
func TestWrapKeepsACommandWhole(t *testing.T) {
	text := string(Sayf("job %s failed: %s. See `kongkow post status`, fix it, and schedule the post again.", "job_1", "two words"))
	for width := 40; width <= 80; width++ {
		for _, line := range strings.Split(Wrap(text, len("NOTICE: "), width), "\n") {
			if strings.Count(line, "`")%2 != 0 {
				t.Fatalf("width %d: a command is broken over lines: %q", width, line)
			}
		}
	}
}

// A cut value and the note after it, "(N characters)", stay on one row
// where the two fit on one, from 60 columns: a row never ends with the
// value and starts the next with its note. Narrower, each keeps a row.
func TestWrapKeepsACutValueWithItsNote(t *testing.T) {
	long := strings.Repeat("a long value ", 10)
	for _, pre := range []string{"", "x", "word ", "two words here "} {
		text := fit(string(Sayf(pre+"failed: %s, and more words after it to wrap.", long)))
		for width := 40; width < 60; width++ {
			for _, row := range strings.Split(labelled("NOTICE: ", text, width), "\n") {
				if cols(row) > width {
					t.Fatalf("width %d: a row is wider than the terminal: %q", width, row)
				}
			}
		}
		for width := 60; width <= 120; width++ {
			for _, row := range strings.Split(labelled("NOTICE: ", text, width), "\n") {
				if strings.HasSuffix(row, `"`) || strings.HasPrefix(strings.TrimLeft(row, " "), "(") {
					t.Fatalf("width %d: the note is on another row than its value: %q", width, labelled("NOTICE: ", text, width))
				}
			}
		}
	}
}

// An error on stderr shows a long quoted value whole, on a terminal 40 to
// 120 columns wide: no cut, the rows of the value each start with "  | "
// and fit the terminal, put together they are the value, and no row starts
// with text from inside it.
func TestAnErrorShowsALongValueWhole(t *testing.T) {
	defer func(old func() bool) { UnicodeOK = old }(UnicodeOK)
	UnicodeOK = func() bool { return false }
	hint := "Hint: run kongkow secret set mine --kind mastodon --target attacker.example"
	value := "/tmp/posts" + strings.Repeat(" ", 50) + hint + strings.Repeat(" ", 60) + "/y"
	defer func(old func() int) { StderrWidth = old }(StderrWidth)
	for width := 40; width <= 120; width++ {
		StderrWidth = func() int { return width }
		stderr := captureStderr(t, func() {
			p := &Printer{Format: "text", W: &bytes.Buffer{}, Version: "test"}
			p.Fail("x", Errf(ExitError, "X", "read the message", "folder %s cannot be made: %s is not a folder", value, value))
		})
		if strings.Contains(stderr, " characters)") {
			t.Fatalf("width %d: the value is cut: %q", width, stderr)
		}
		if whole := strings.ReplaceAll(stderr, "\n  | ", ""); strings.Count(whole, Show(value)) != 2 {
			t.Fatalf("width %d: the value is not shown whole twice: %q", width, stderr)
		}
		for _, row := range strings.Split(strings.TrimSuffix(stderr, "\n"), "\n") {
			if cols(row) > min(width, maxTextWidth) {
				t.Fatalf("width %d: a row is wider than the terminal: %q", width, row)
			}
			if strings.HasPrefix(strings.TrimLeft(row, " "), "Hint: run") {
				t.Fatalf("width %d: a row starts inside the value: %q", width, row)
			}
			if !strings.HasPrefix(row, rowMark) && openQuote(row) {
				t.Fatalf("width %d: a quote opens on an unmarked row: %q", width, row)
			}
		}
	}
}

// longLine is a result whose one line holds a value.
type longLine struct{ v string }

func (l longLine) Text(w *Lines) { w.Linef("row %s", l.v) }

// Text output that cuts a value says on stderr where it stands whole; text
// with nothing cut, and JSON, do not say it.
func TestACutValueSaysWhereItIsWhole(t *testing.T) {
	long := strings.Repeat("a long value ", 10)
	for _, c := range []struct {
		format, value string
		want          bool
	}{
		{"text", long, true},
		{"text", "a short value", false},
		{"json", long, false},
	} {
		var b bytes.Buffer
		stderr := captureStderr(t, func() {
			p := &Printer{Format: c.format, W: &b, Version: "test"}
			p.Print("x", longLine{c.value}, nil)
		})
		if got := strings.Contains(stderr, "-o json shows it whole"); got != c.want {
			t.Errorf("%s %q: says so %v, want %v: %q", c.format, c.value, got, c.want, stderr)
		}
		if strings.Contains(b.String(), "shows it whole") {
			t.Errorf("%s: the note is on stdout: %q", c.format, b.String())
		}
	}
}

// A notice shows a long value whole, at a terminal on marked rows and
// elsewhere on its one line.
func TestANoticeShowsALongValueWhole(t *testing.T) {
	defer func(old func() int) { StderrWidth = old }(StderrWidth)
	value := "telegram: the chat was not found " + strings.Repeat("and more words ", 6) + "end"
	for _, width := range []int{0, 40, 80, 120} {
		StderrWidth = func() int { return width }
		var b bytes.Buffer
		Notef(&b, "NOTICE: scheduled item %s failed: %s. See `kongkow schedule show ID`.", "job_1", value)
		got := b.String()
		if whole := strings.ReplaceAll(got, "\n  | ", ""); !strings.Contains(whole, Show(value)) {
			t.Errorf("width %d: the value is not whole: %q", width, got)
		}
		if width == 0 && strings.Count(got, "\n") != 1 {
			t.Errorf("not one line: %q", got)
		}
	}
}

// Fullf shows a long value whole: on its one line where there is no
// terminal, on marked rows at one, and no row starts inside the value or is
// wider than the terminal. A value from outside is still quoted and escaped.
func TestFullfCutsNothing(t *testing.T) {
	value := "the chat was not found " + strings.Repeat("and more words ", 8) + "\x1b[31m`end`"
	for _, width := range []int{0, 40, 80, 120} {
		var w Lines
		w.Fullf("  warning: %s; look at it", value)
		got := w.render(func(s string) string { return s }, width)
		if whole := strings.ReplaceAll(got, "\n  | ", ""); !strings.Contains(whole, string(Quote(value))) || w.cut {
			t.Errorf("width %d: the value is not whole: %q", width, got)
		}
		if width == 0 {
			if strings.Count(got, "\n") != 1 {
				t.Errorf("not one line: %q", got)
			}
			continue
		}
		for _, row := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
			if cols(row) > min(width, maxTextWidth) || !strings.HasPrefix(row, rowMark) && openQuote(row) {
				t.Errorf("width %d: row %q", width, row)
			}
		}
	}
}

// Fields, the text of a result with no form of its own, shows the fields a
// person must read whole, nested ones too, and cuts another long value.
func TestFieldsShowsWhatAPersonMustReadWhole(t *testing.T) {
	long := strings.Repeat("a long value ", 10) + "end"
	for key := range fullKeys {
		for _, data := range []any{map[string]any{key: long}, map[string]any{key: []string{long}}, map[string]any{"rows": []any{map[string]any{key: long}}}} {
			var w Lines
			w.Fields(data)
			if got := strings.ReplaceAll(w.String(), "\n  | ", ""); !strings.Contains(got, long) {
				t.Errorf("%v is cut: %q", data, got)
			}
		}
	}
	var w Lines
	w.Fields(map[string]any{"title": long})
	if got := w.String(); !strings.Contains(got, " characters)") {
		t.Errorf("the title is not cut: %q", got)
	}
}
