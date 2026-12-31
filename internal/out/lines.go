package out

import (
	"encoding/json"
	"sort"
	"strings"
)

// Texter is a result with a text form of its own. It writes that form into
// w, whose methods are the only way to put text there.
type Texter interface{ Text(w *Lines) }

// Lines is the text form of a result. Linef, Fullf and Fixed take kongkow's
// own text (a constant, which a test in this package checks); every value
// goes in as an argument of Linef or Fullf, which show it by Show, or
// through Content, Fields or Record. The printer writes it out: a line with a long value has
// that value cut (see fit), and is wrapped at the width of the terminal; a
// value shown whole goes on rows of its own, each starting with "  | ".
type Lines struct {
	entries []entry
	cut     bool // render cut a long value (see fit)
}

// entry is one part of a text form, written out by its kind.
type entry struct {
	kind entryKind
	text string
}

type entryKind int

const (
	ownText   entryKind = iota // kongkow's own text, as it is
	textLine                   // one line of Sayf's text
	fullLine                   // the same, with no value cut
	bodyLine                   // one line of a person's own text
	wholeText                  // a value shown whole, as it is stored
)

// Linef writes one line: Sayf's text.
func (w *Lines) Linef(format string, a ...any) {
	w.entries = append(w.entries, entry{textLine, string(Sayf(format, a...))})
}

// Fullf is Linef for a line a person must read to the end: a warning, an
// error, a hint, a reason, how an item ended. No value in it is cut; at a
// terminal one too wide for a row goes on marked rows, as in an error on
// stderr (errLine).
func (w *Lines) Fullf(format string, a ...any) {
	w.entries = append(w.entries, entry{fullLine, string(Sayf(format, a...))})
}

// Fixed writes text, a constant, as it is.
func (w *Lines) Fixed(text string) { w.entries = append(w.entries, entry{ownText, text}) }

// Content writes a person's own text, a post's body, with its line breaks
// and tabs: every row starts with "  | ", a line longer than a row goes on
// on the next one, and every other character that is not printable is
// written as an escape. So the text cannot draw a line that looks like
// kongkow's own output.
func (w *Lines) Content(text string) {
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		w.entries = append(w.entries, entry{bodyLine, line})
	}
}

// Fields writes data as "key: value" lines, nested by indent, every key and
// value shown by Show, so a long value is cut, except under a key a person
// must read (fullKeys).
func (w *Lines) Fields(data any) { w.fields(data, false) }

// Record is Fields for a command that shows one whole record: a value too
// wide to show on a line goes whole on rows of its own after its key, each
// row starting with "  | ", escaped as Show escapes it but not cut.
func (w *Lines) Record(data any) { w.fields(data, true) }

func (w *Lines) fields(data any, whole bool) {
	b, err := json.Marshal(data)
	if err != nil {
		w.Linef("%s", err)
		return
	}
	var v any
	_ = json.Unmarshal(b, &v)
	w.writeAny(v, "", whole)
}

func (w *Lines) String() string { return w.render(func(s string) string { return s }, 0) }

// render is the text of w for a terminal width columns wide (0: not a
// terminal), with hide applied to every value first.
func (w *Lines) render(hide func(string) string, width int) string {
	var b strings.Builder
	for _, e := range w.entries {
		switch e.kind {
		case ownText:
			b.WriteString(safeLines(e.text))
		case textLine:
			// a line break here is kongkow's own: Show escapes every one
			// in a value
			for _, l := range strings.Split(hide(e.text), "\n") {
				line := escape(l, true)
				short := fit(line)
				w.cut = w.cut || short != line
				b.WriteString(Wrap(short, 0, width))
				b.WriteByte('\n')
			}
		case fullLine:
			for _, l := range strings.Split(hide(e.text), "\n") {
				b.WriteString(errLine("", escape(l, true), width))
				b.WriteByte('\n')
			}
		case bodyLine:
			markRows(&b, escape(hide(e.text), true), width)
		case wholeText:
			q := string(Quote(hide(e.text)))
			markRows(&b, q[1:len(q)-1], width)
		}
	}
	return b.String()
}

// valueMark starts every row of a value shown whole.
const valueMark = "  | "

// markRows writes text in rows that each start with valueMark and fit a
// terminal width columns wide, at most 80; an escape stays whole on its row.
func markRows(b *strings.Builder, text string, width int) {
	if width <= 0 || width > maxTextWidth {
		width = maxTextWidth
	}
	room := max(width-len(valueMark), 8)
	used := 0
	b.WriteString(valueMark)
	for _, tok := range tokens(text) {
		c := cols(tok)
		if used > 0 && used+c > room {
			b.WriteString("\n" + valueMark)
			used = 0
		}
		b.WriteString(tok)
		used += c
	}
	b.WriteByte('\n')
}

// Whole writes head and then v, a value from outside: on the same line
// after two spaces when it is short, or whole on rows of its own after
// head, each starting with "  | ", escaped as Show escapes it but not cut.
func (w *Lines) Whole(head Said, v string) {
	if cols(Show(v)) > maxValue {
		w.line(head)
		w.entries = append(w.entries, entry{wholeText, v})
		return
	}
	w.line(Sayf("%s  %s", head, v))
}

func (w *Lines) line(text Said) { w.entries = append(w.entries, entry{textLine, string(text)}) }

// fullKeys are the fields of a result that Fields shows whole.
var fullKeys = map[string]bool{
	"warning": true, "warnings": true, "error": true, "last_error": true, "hint": true, "detail": true, "reason": true, "result": true,
}

func (w *Lines) writeAny(v any, indent string, whole bool) {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if t[k] == nil {
				continue
			}
			whole := whole || fullKeys[k]
			switch c := t[k].(type) {
			case map[string]any, []any:
				w.line(Sayf("%s%s:", Said(indent), k))
				w.writeAny(c, indent+"  ", whole)
			default:
				w.value(Sayf("%s%s:", Said(indent), k), c, whole)
			}
		}
	case []any:
		for _, item := range t {
			switch item.(type) {
			case map[string]any:
				var sub Lines
				sub.writeAny(item, indent+"  ", whole)
				if len(sub.entries) > 0 && sub.entries[0].kind == textLine {
					sub.entries[0].text = strings.Replace(sub.entries[0].text, indent+"  ", indent+"- ", 1)
				}
				w.entries = append(w.entries, sub.entries...)
			default:
				w.value(Sayf("%s-", Said(indent)), item, whole)
			}
		}
	default:
		w.value(Said(indent), t, whole)
	}
}

// value writes one value after head: on the same line, or, when whole is
// set and the value is too wide for a line, on rows of its own.
func (w *Lines) value(head Said, v any, whole bool) {
	s, isText := v.(string)
	switch {
	case !isText && head == "":
		w.line(Sayf("%v", v))
		return
	case !isText:
		w.line(Sayf("%s %v", head, v))
		return
	}
	if whole && cols(Show(s)) > maxValue {
		w.line(head)
		w.entries = append(w.entries, entry{wholeText, s})
		return
	}
	if head == "" {
		w.line(Sayf("%s", s))
		return
	}
	w.line(Sayf("%s %s", head, s))
}
