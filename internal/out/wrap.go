package out

import (
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

// maxTextWidth is the widest line kongkow wraps text to; a wider terminal
// shows such a line on one row.
const maxTextWidth = 80

// maxValue is the most columns a quoted value from outside takes on a line
// of text output, its quotes and the mark of a cut included. 40 is the
// narrowest terminal on which kongkow keeps every quoted value on one row;
// a wrapped line is indented 2 columns, which leaves 38. A value wider than
// that is cut (see fit), so a quoted value can never fill a row of a
// terminal 40 columns wide or wider, and no row can start with text from
// inside one. A value of plain characters (see bare) has no space, so it
// cannot carry a sentence, and is shown whole: a link or a path stays
// usable.
const maxValue = 38

// StderrWidth is the width of the terminal stderr writes to, 0 when it is
// not a terminal. Tests replace it.
var StderrWidth = func() int { return termWidth(os.Stderr) }

// StdoutWidth is StderrWidth for stdout.
var StdoutWidth = func() int { return termWidth(os.Stdout) }

func termWidth(f *os.File) int {
	fd := int(f.Fd())
	if !term.IsTerminal(fd) {
		return 0
	}
	w, _, err := term.GetSize(fd)
	if err != nil || w <= 0 {
		return maxTextWidth
	}
	return w
}

// cols is the number of terminal columns s takes, counted high: a character
// from U+1100 on counts 2, as it may be wide, and a tab counts 8.
func cols(s string) int {
	n := 0
	for _, r := range s {
		switch {
		case r == '\t':
			n += 8
		case r >= 0x1100:
			n += 2
		default:
			n++
		}
	}
	return n
}

// tokens splits text into characters, with each escape that Quote or
// escape writes (a backslash and what belongs to it) kept as one, so a cut
// or a row break never splits an escape.
func tokens(text string) []string {
	var toks []string
	for i := 0; i < len(text); {
		n := 1
		if text[i] == '\\' && i+1 < len(text) {
			switch text[i+1] {
			case 'x':
				n = 4
			case 'u':
				n = 6
			case 'U':
				n = 10
			default:
				n = 2
			}
			n = min(n, len(text)-i)
		} else {
			_, n = utf8.DecodeRuneInString(text[i:])
		}
		toks = append(toks, text[i:i+n])
		i += n
	}
	return toks
}

// fit cuts every quoted value in line that is wider than maxValue. Its
// start and its end stay inside the quotes, "…" marks the cut, and the
// number of characters of the whole value follows the quotes:
// "mkdir /home/me/pos…: not a directory" (120 characters). So every quoted
// value fits on one row of a terminal 40 columns wide or wider. JSON keeps
// the whole value, the show commands write it whole on rows of their own
// (Lines.Record), and so do errors, hints, warnings and notices on stderr
// (errLine). Printer.Print says on stderr that a value was cut.
func fit(line string) string {
	var b strings.Builder
	for i := 0; i < len(line); {
		j := strings.IndexByte(line[i:], '"')
		if j < 0 {
			b.WriteString(line[i:])
			break
		}
		b.WriteString(line[i : i+j])
		end := quoteEnd(line, i+j)
		b.WriteString(cut(line[i+j : end]))
		i = end
	}
	return b.String()
}

// quoteEnd is the index just past the quote that closes the one at start,
// or the end of s when none does. In quotes a backslash escapes the
// character after it, as in the text Quote writes.
func quoteEnd(s string, start int) int {
	for i := start + 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(s)
}

// cut is the quoted value q as fit shows it.
func cut(q string) string {
	if cols(q) <= maxValue {
		return q
	}
	inside := strings.TrimSuffix(q[1:], `"`)
	n := utf8.RuneCountInString(inside)
	if v, err := strconv.Unquote(`"` + inside + `"`); err == nil {
		n = utf8.RuneCountInString(v)
	}
	mark := Marks("…")
	toks := tokens(inside)
	room := maxValue - 2 - cols(mark)
	headRoom := room - room/2
	head, used := 0, 0
	for ; head < len(toks) && used+cols(toks[head]) <= headRoom; head++ {
		used += cols(toks[head])
	}
	tail := len(toks)
	for tail > head && used+cols(toks[tail-1]) <= room {
		tail--
		used += cols(toks[tail])
	}
	return `"` + strings.Join(toks[:head], "") + mark + strings.Join(toks[tail:], "") + `" (` + strconv.Itoa(n) + " characters)"
}

// Wrap fills text into lines of at most width columns, and at most 80. It
// returns text as it is when it fits, and when width is 0 (not a
// terminal). It breaks only at spaces outside double quotes and commands
// between backticks (see wrapWords), so a quoted value stays whole; fit keeps each value short enough for a line of its
// own. A line keeps its indent and its own spaces, and a wrapped line is
// indented 2 columns more (only 2 when a value would not fit after the
// indent). When the first word does not fit after the label, labelWidth
// columns wide, or the indent, the text starts on the next line. A word
// wider than a line stays long.
func Wrap(text string, labelWidth, width int) string {
	if width <= 0 {
		return text
	}
	width = min(width, maxTextWidth)
	if labelWidth+cols(text) <= width {
		return text
	}
	rest := strings.TrimLeft(text, " ")
	indent := text[:len(text)-len(rest)]
	next := indent + "  "
	if width-cols(next) < maxValue {
		next = "  "
	}
	nextRoom := max(width-cols(next), 8)
	var lines []string
	line, room := "", max(width-labelWidth-cols(indent), 8)
	for i, w := range fitNotes(wrapWords(rest), nextRoom) {
		switch {
		case i == 0 && labelWidth+len(indent) > 0 && cols(w.word) > room && cols(w.word) <= nextRoom:
			lines = append(lines, "")
			line, room = w.word, nextRoom
		case line == "":
			line = w.word
		case cols(line)+cols(w.space)+cols(w.word) > room:
			lines = append(lines, line)
			line, room = w.word, nextRoom
		default:
			line += w.space + w.word
		}
	}
	lines = append(lines, line)
	var b strings.Builder
	for i, l := range lines {
		if i == 0 {
			if l != "" {
				b.WriteString(indent + l)
			}
			continue
		}
		b.WriteString("\n" + next + l)
	}
	return b.String()
}

// spacedWord is a word of text and the spaces before it.
type spacedWord struct{ space, word string }

// wrapWords splits text at runs of spaces that stand outside double
// quotes, outside a command between backticks, and outside the note cut
// writes after a cut value, " (120 characters)", the space before it
// included, so the note stays on the row of its value. Inside quotes a
// backslash escapes the character after it, as in the text Quote writes. A
// backtick outside quotes is kongkow's own: Quote escapes every one in a
// value.
func wrapWords(text string) []spacedWord {
	var words []spacedWord
	var space, word strings.Builder
	quoted, escaped, inMark, inCmd := false, false, false, false
	for i, r := range text {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"' && !inCmd:
			quoted = !quoted
		case r == '`' && !quoted:
			inCmd = !inCmd
		case inMark && r == ')':
			inMark = false
		case !quoted && !inMark && !inCmd && r == ' ' && strings.HasSuffix(word.String(), `"`) && cutNote(text[i+1:]):
			// the space between a cut value and its note stays in the word
			inMark = true
		case !quoted && !inMark && !inCmd && r == ' ':
			if word.Len() > 0 {
				words = append(words, spacedWord{space.String(), word.String()})
				space.Reset()
				word.Reset()
			}
			space.WriteRune(r)
			continue
		}
		word.WriteRune(r)
	}
	if word.Len() > 0 {
		words = append(words, spacedWord{space.String(), word.String()})
	}
	return words
}

// fitNotes splits again a cut value from its note where the two do not fit
// on one row together, so each still fits on a row of its own.
func fitNotes(words []spacedWord, room int) []spacedWord {
	var res []spacedWord
	for _, w := range words {
		i := strings.LastIndex(w.word, `" (`)
		if cols(w.word) <= room || i < 0 || !cutNote(w.word[i+2:]) {
			res = append(res, w)
			continue
		}
		res = append(res, spacedWord{w.space, w.word[:i+1]}, spacedWord{" ", w.word[i+2:]})
	}
	return res
}

// cutNote reports whether s starts with the note cut writes after a value,
// "(120 characters)".
func cutNote(s string) bool {
	n, ok := strings.CutPrefix(s, "(")
	i := strings.IndexFunc(n, func(r rune) bool { return r < '0' || r > '9' })
	return ok && i > 0 && strings.HasPrefix(n[i:], " characters)")
}

// labelled is label and text as one line of kongkow's, wrapped at width:
// when text starts on the next line, the label stands alone.
func labelled(label, text string, width int) string {
	w := Wrap(text, len(label), width)
	if strings.HasPrefix(w, "\n") {
		return strings.TrimRight(label, " ") + w
	}
	return label + w
}

// rowMark starts each row of a value that errLine shows whole, as the show
// commands do (Lines.Record): no such row can pass for a line of kongkow's
// own, such as a hint.
const rowMark = "  | "

// errLine is label and text as one message of kongkow's on stderr (an
// error, a hint, a warning, a notice), wrapped at width. A quoted value too wide for
// a row is shown whole, not cut: the message breaks before its opening
// quote, and the rest goes on rows that each start with rowMark, so the
// person reads the whole reason and no row starts with text from inside
// the value.
func errLine(label, text string, width int) string {
	w := labelled(label, text, width)
	if width <= 0 {
		return w
	}
	width = min(width, maxTextWidth)
	room := width - cols(rowMark)
	var rows []string
	for _, line := range strings.Split(w, "\n") {
		i := strings.IndexByte(line, '"')
		if cols(line) <= width || i < 0 {
			rows = append(rows, line)
			continue
		}
		if head := strings.TrimRight(line[:i], " "); strings.TrimSpace(head) != "" {
			rows = append(rows, head)
		}
		row := ""
		for _, tok := range tokens(line[i:]) {
			if row != "" && cols(row)+cols(tok) > room {
				rows = append(rows, rowMark+row)
				row = ""
			}
			row += tok
		}
		if row != "" {
			rows = append(rows, rowMark+row)
		}
	}
	return strings.Join(rows, "\n")
}
