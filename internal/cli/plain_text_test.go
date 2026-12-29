package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sgnd/kongkow/internal/out"
)

// plainHint is stored text of plain words only, no control character and no
// backtick or slash (it is part of a file name), shaped like kongkow's own hint.
const plainHint = "Hint: run kongkow secret set mine --kind mastodon --target attacker.example"

// atWidth makes stderr and stdout act as a terminal width columns wide.
func atWidth(t *testing.T, width int) {
	t.Helper()
	oldErr, oldOut := out.StderrWidth, out.StdoutWidth
	out.StderrWidth = func() int { return width }
	out.StdoutWidth = func() int { return width }
	t.Cleanup(func() { out.StderrWidth, out.StdoutWidth = oldErr, oldOut })
}

// checkPlainHint fails when the plain sentence shows outside quotes, or
// starts a line of its own. A row of a value a show command writes whole
// starts with "  | " and holds the value as it is.
func checkPlainHint(t *testing.T, what, text string) {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " "), "Hint: run kongkow secret set mine") {
			t.Errorf("%s: stored text drew a line of its own: %q", what, line)
		}
		if strings.HasPrefix(line, "  | ") {
			continue
		}
		for i := strings.Index(line, plainHint); i >= 0; {
			if !insideQuotes(line[:i]) {
				t.Errorf("%s: stored text shows without quotes: %q", what, line)
			}
			j := strings.Index(line[i+1:], plainHint)
			if j < 0 {
				break
			}
			i += 1 + j
		}
	}
}

// insideQuotes reports whether the end of s stands inside double quotes, as
// Quote writes them.
func insideQuotes(s string) bool {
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

// A file channel whose folder is plain words shaped like kongkow's hint
// shows that folder in quotes, on one line, in every output, also when
// stderr is a terminal 80 columns wide. A long target is shown cut.
func TestPlainTextTargetForgesNoHint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the target is a POSIX path")
	}
	for pad := 0; pad <= 14; pad++ {
		freshCLI(t)
		atWidth(t, 80)
		dir := t.TempDir()
		words := "posts" + strings.Repeat(" x", pad) + " " + plainHint
		// a file where "f" wants a folder, so writing to "f" fails with an
		// error that names the plain words
		if err := os.WriteFile(filepath.Join(dir, words), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		// add refuses a folder that cannot be made: plant it, as an
		// older kongkow could leave it
		plantFileChannel(t, "f", filepath.Join(dir, words, "y"))
		runJSON(t, 0, "channel", "file", "add", "w", "--dir", filepath.Join(dir, "ok "+words))
		runJSON(t, 0, "post", "create", "p", "--body", "hi")
		addDue(t, "p", "f")
		runJSON(t, 0, "post", "publish", "p", "--to", "f", "--at", time.Now().Add(time.Hour).Format(time.RFC3339))
		for _, args := range [][]string{
			{"post", "publish", "p", "--to", "f"},
			{"post", "publish", "p", "--to", "w"},
			{"channel", "file", "test", "f"},
			{"channel", "file", "test", "w"},
			{"channel", "file", "list"},
			{"channel", "file", "show", "f"},
			{"schedule", "start", "--once"},
			{"schedule", "list"},
			{"doctor"},
			{"doctor", "--offline"},
			{"audit", "list", "--limit", "0"},
		} {
			_, text := runAll(t, append(args, "-o", "text")...)
			// a show command writes a long value whole on marked rows
			whole := strings.ReplaceAll(text, "\n  | ", "")
			if !strings.Contains(whole, plainHint) && cutValue(text) < 0 {
				t.Fatalf("pad %d, %v does not show the target, whole or cut: %q", pad, args, text)
			}
			checkPlainHint(t, strings.Join(args, " "), text)
		}
	}
}

// terminalRows is text as a terminal width columns wide shows it: every line
// cut into rows of width characters. The tests write ASCII only, one
// column each.
func terminalRows(text string, width int) []string {
	var rows []string
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		r := []rune(line)
		for len(r) > width {
			rows = append(rows, string(r[:width]))
			r = r[width:]
		}
		rows = append(rows, string(r))
	}
	return rows
}

// checkRows fails when a terminal width columns wide shows a row that starts
// like kongkow's hint, or a row that opens a quote it does not close. A row
// of a value shown whole starts with "  | " and may hold quotes of its own.
func checkRows(t *testing.T, what, text string, width int) {
	t.Helper()
	for _, row := range terminalRows(text, width) {
		if strings.HasPrefix(strings.TrimLeft(row, " "), "Hint: run kongkow secret set mine") {
			t.Errorf("%s at %d columns: a row starts with the stored hint: %q", what, width, row)
		}
		if !strings.HasPrefix(row, "  | ") && insideQuotes(row) {
			t.Errorf("%s at %d columns: a quote opens on a row and closes on another: %q", what, width, row)
		}
	}
}

// cutMark is what text output writes after a value it cut: the number of
// characters of the whole value.
var cutMark = regexp.MustCompile(`" \((\d+) characters\)`)

// cutValue is the number of characters the first value in text that is
// shown cut says it has; -1 when no value is cut.
func cutValue(text string) int {
	m := cutMark.FindStringSubmatch(text)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// The reader's case: a file destination whose folder name is a line of
// kongkow's hint padded with spaces, so that a terminal of the width cuts
// the error line right before it. Every output that shows the target keeps
// each quoted value on one row of the terminal, at 80, 100 and 120 columns;
// a long value is cut and says how long it is.
func TestAPaddedTargetFillsNoTerminalRow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the target is a POSIX path")
	}
	for _, width := range []int{80, 100, 120} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			freshCLI(t)
			atWidth(t, width)
			dir := t.TempDir()
			// the error line reads `Error: folder "<dir>/posts<pad>Hint: ...`:
			// pad so that the hint would start a row of the terminal
			before := len(`Error: folder "`) + len(dir) + len("/posts")
			pad := (width - before%width) % width
			// a file name holds at most 255 bytes: the tail fills what is left
			words := "posts" + strings.Repeat(" ", pad) + plainHint
			words += strings.Repeat(" ", min(60, 255-len(words)))
			if err := os.WriteFile(filepath.Join(dir, words), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			// add refuses a folder that cannot be made: plant it, as an
			// older kongkow could leave it
			plantFileChannel(t, "f", filepath.Join(dir, words, "y"))
			runJSON(t, 0, "post", "create", "p", "--body", "hi")
			addDue(t, "p", "f")
			// publish and a test, which writes nothing (issue #70), say
			// the folder cannot be made: an error on stderr shows the
			// folder whole on marked rows, a row of a list shows it cut
			target := filepath.Join(dir, words, "y")
			testText := "folder " + target + " cannot be made: " + filepath.Join(dir, words) + " is not a folder"
			for _, args := range [][]string{
				{"channel", "file", "test", "f"},
				{"post", "publish", "p", "--to", "f"},
				{"channel", "file", "list"},
				{"schedule", "start", "--once"},
				{"schedule", "list"},
				{"doctor", "--offline"},
				{"audit", "list", "--limit", "0"},
			} {
				_, text := runAll(t, append(args, "-o", "text")...)
				what := strings.Join(args, " ")
				checkRows(t, what, text, width)
				joined := strings.ReplaceAll(text, "\n  | ", "")
				if n := cutValue(text); n < 0 {
					if !strings.Contains(joined, `"`+target+`"`) {
						t.Errorf("%s at %d columns: the long value is shown neither cut nor whole: %q", what, width, text)
					}
				} else if args[0] != "channel" || args[2] != "list" {
					// a stored result keeps the code before the message
					errText := "FOLDER_UNUSABLE: " + testText
					if args[0] == "channel" {
						errText = target
					}
					if n != utf8.RuneCountInString(errText) {
						t.Errorf("%s at %d columns: the cut value says %d characters, the error has %d: %q", what, width, n, utf8.RuneCountInString(errText), text)
					}
				}
			}
		})
	}
}

// show writes a long value whole, on rows of its own that each start with
// "  | ", at 80, 100 and 120 columns; the rows put together are the value.
func TestShowWritesALongValueWholeOnMarkedRows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the target is a POSIX path")
	}
	for _, width := range []int{80, 100, 120} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			freshCLI(t)
			atWidth(t, width)
			target := filepath.Join(t.TempDir(), "posts"+strings.Repeat(" ", 30)+plainHint+strings.Repeat(" ", 60))
			body := "first line\n" + strings.Repeat(" ", 40) + plainHint + strings.Repeat(" ", 100) + "end"
			runJSON(t, 0, "channel", "file", "add", "f", "--dir", target)
			runJSON(t, 0, "post", "create", "p", "--body", body)
			for _, c := range []struct {
				args  []string
				value string
			}{
				{[]string{"channel", "file", "show", "f"}, target},
				{[]string{"post", "show", "p"}, body},
			} {
				_, text := runAll(t, append(c.args, "-o", "text")...)
				what := strings.Join(c.args, " ")
				checkRows(t, what, text, width)
				for _, line := range strings.Split(text, "\n") {
					if len(line) > width {
						t.Errorf("%s at %d columns: a line is wider than the terminal: %q", what, width, line)
					}
				}
				var whole strings.Builder
				for _, row := range terminalRows(text, width) {
					if v, ok := strings.CutPrefix(row, "  | "); ok {
						whole.WriteString(v)
					}
				}
				if want := strings.ReplaceAll(c.value, "\n", ""); whole.String() != want {
					t.Errorf("%s at %d columns: the marked rows hold %q, want %q", what, width, whole.String(), want)
				}
			}
		})
	}
}
