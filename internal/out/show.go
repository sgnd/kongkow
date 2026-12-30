package out

import (
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Said is text kongkow wrote itself, with every value from outside put
// through Show. A constant is Said text; Sayf and Errorf make more of it.
// Nothing else turns a string into Said text: a value kongkow did not write
// (a stored field, a flag, a server's answer, an error from the system)
// reaches a person only through Show.
type Said string

// Show is a value from outside the program as one line of text output
// shows it. A value made only of plain characters (see bare) is shown as it
// is: one word, which can neither start a sentence nor be broken over lines.
// Every other value, a value with a space included, is shown in double
// quotes, with every line break, tab, control character, escape sequence,
// invisible or reordering character and invalid byte written as an escape,
// and with backtick, "$" and "!" escaped. So a value can neither start a
// line, nor read as kongkow's own words, nor act on the terminal, nor hide or
// reorder text, nor show as a command to copy.
func Show(s string) string {
	if bare(s) {
		return s
	}
	return string(Quote(s))
}

// bare reports whether s holds only ASCII letters and digits and the marks a
// name, a host, a path, a time or a link needs: . _ - / : @ % + = , ~
// No space, no quote, no shell character, nothing outside ASCII.
func bare(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case strings.IndexByte("._-/:@%+=,~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

func plain(s string) bool {
	for i, r := range s {
		if r == '`' || !strconv.IsPrint(r) {
			return false
		}
		if r == utf8.RuneError {
			if _, n := utf8.DecodeRuneInString(s[i:]); n == 1 {
				return false
			}
		}
	}
	return true
}

// inert escapes, after strconv.Quote, what would still make quoted text a
// command: a backtick starts a command to copy in kongkow's text and in
// Markdown, and inside double quotes a shell runs "$(...)" and "`...`" and
// expands "!" from its history.
var inert = strings.NewReplacer("`", `\x60`, "$", `\x24`, "!", `\x21`)

// Quote is s in double quotes, escaped so that nothing in it is a line
// break, terminal control or a command. The result is shown text: Sayf puts
// it in as it is.
func Quote(s string) Said {
	return Said(inert.Replace(strconv.Quote(s)))
}

// Sayf formats like fmt.Sprintf, with every argument put through Show
// first: a string, an error, a fmt.Stringer, each item of a []string, and
// any other value but a number or a bool as fmt.Sprint writes it. Said text
// and errors made by Errorf or Errf are kongkow's own and go in as they are.
// The format must be a constant (a test in this package checks).
func Sayf(format string, a ...any) Said {
	return Said(fmt.Sprintf(format, showArgs(a, false)...))
}

// Time is t in local time, written by layout, a constant: kongkow's own text,
// as it holds only digits and the layout's marks.
func Time(t time.Time, layout string) Said { return Said(t.Local().Format(layout)) }

// List is the values joined by ", ", each shown by Show.
func List(values []string) Said {
	shown := make([]Said, len(values))
	for i, v := range values {
		shown[i] = Said(Show(v))
	}
	return Join(shown, ", ")
}

// Join is list with sep between its items.
func Join(list []Said, sep Said) Said {
	var b strings.Builder
	for i, s := range list {
		if i > 0 {
			b.WriteString(string(sep))
		}
		b.WriteString(string(s))
	}
	return Said(b.String())
}

// Errorf is fmt.Errorf with the arguments of Sayf. An error argument keeps
// its place in the chain, so errors.Is and errors.As still reach it, and
// its text is shown by Show unless kongkow wrote it.
func Errorf(format string, a ...any) error {
	return &saidErr{fmt.Errorf(format, showArgs(a, true)...), fmt.Errorf(format, plainArgs(a)...).Error()}
}

// saidErr is an error whose text kongkow wrote, outside values shown, and
// the same text with every value as it is (see Plain).
type saidErr struct {
	err   error
	plain string
}

func (e *saidErr) Error() string { return e.err.Error() }
func (e *saidErr) Unwrap() error { return e.err }

// Plain is the text of err with no value quoted or escaped: for an error
// made by Errorf or Errf, its format with each value as it is (an Errf
// error after its code, as Error writes it), and for any other error, its
// text. It is data to keep, such as a scheduled item's result or an
// audit entry, which text output shows later by Show, so a value is quoted
// once. A secret is taken out of a value before it goes into an error, so
// Plain holds none that Error would not.
func Plain(err error) string {
	switch e := err.(type) {
	case *saidErr:
		return e.plain
	case *shownErr:
		return Plain(e.err)
	case *Error:
		if e.plain != "" {
			return e.Code + ": " + e.plain
		}
		return e.Error()
	}
	if inner := markOf(err); inner != nil {
		return Plain(inner)
	}
	return err.Error()
}

// plainText is the text of an error as Plain writes it. It unwraps to
// nothing: it lives only while Errorf formats.
type plainText string

func (e plainText) Error() string { return string(e) }

// plainArgs are the arguments as Plain writes them: Said text and every
// error by its plain text, every other value as it is.
func plainArgs(a []any) []any {
	plain := make([]any, len(a))
	for i, v := range a {
		switch v := v.(type) {
		case Said:
			plain[i] = string(v)
		case error:
			plain[i] = plainText(Plain(v))
		default:
			plain[i] = v
		}
	}
	return plain
}

// shownErr is an error from outside in the chain of a saidErr: its text is
// shown by Show, and it unwraps to the error itself.
type shownErr struct{ err error }

func (e *shownErr) Error() string { return Show(e.err.Error()) }
func (e *shownErr) Unwrap() error { return e.err }

func showArgs(a []any, keepErrors bool) []any {
	shown := make([]any, len(a))
	for i, v := range a {
		switch v := v.(type) {
		case Said:
			shown[i] = string(v)
		case string:
			shown[i] = Show(v)
		case []string:
			l := make([]string, len(v))
			for j, s := range v {
				l[j] = Show(s)
			}
			shown[i] = l
		case error:
			switch {
			case own(v):
				shown[i] = v
			case keepErrors:
				shown[i] = &shownErr{v}
			default:
				shown[i] = Show(v.Error())
			}
		case fmt.Stringer:
			shown[i] = Show(v.String())
		default:
			if number(v) {
				shown[i] = v
			} else {
				shown[i] = Show(fmt.Sprint(v))
			}
		}
	}
	return shown
}

// number reports whether v is a number or a bool, the only values that go
// into kongkow's text as they are.
func number(v any) bool {
	switch reflect.ValueOf(v).Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		return true
	}
	return false
}

// own reports whether err's text is kongkow's own: made by Errorf or Errf.
func own(err error) bool {
	switch err.(type) {
	case *saidErr, *shownErr, *Error:
		return true
	}
	if inner := markOf(err); inner != nil {
		return own(inner)
	}
	return false
}

// markOf is the error err wraps when err adds no text of its own, such as a
// mark errors.Is reads; nil otherwise. Such an error is shown and kept as the
// one it wraps.
func markOf(err error) error {
	if inner := errors.Unwrap(err); inner != nil && inner.Error() == err.Error() {
		return inner
	}
	return nil
}

// oneLine writes every character of s that is not printable as an escape,
// line breaks and tabs included, and keeps the rest, backticks too. The
// printer puts every error, hint, warning and notice through it, so each
// prints as one line whatever text reached it.
func oneLine(s string) string {
	return escape(s, false)
}

// escape writes every character of s that is not printable as an escape;
// a tab stays when keepTab is set.
func escape(s string, keepTab bool) string {
	if plain(strings.ReplaceAll(s, "`", "")) {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '\t' && keepTab:
			b.WriteRune(r)
		case r == utf8.RuneError:
			if _, n := utf8.DecodeRuneInString(s[i:]); n == 1 {
				fmt.Fprintf(&b, `\x%02x`, s[i])
				continue
			}
			b.WriteRune(r)
		case r == '`' || strconv.IsPrint(r):
			b.WriteRune(r)
		default:
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		}
	}
	return b.String()
}

// Notef writes one line to w, stderr: Sayf's text with every character
// that is not printable escaped, wrapped at the width of stderr. A long
// value is shown whole, on marked rows at a terminal, as in an error
// (errLine). The scheduler's NOTICE lines go through it.
func Notef(w io.Writer, format string, a ...any) {
	_, _ = io.WriteString(w, errLine("", oneLine(string(Sayf(format, a...))), StderrWidth())+"\n")
}

// Prompt writes text, a constant, to stderr as it is: the start of a line
// that a person types an answer on.
func Prompt(text string) {
	_, _ = io.WriteString(os.Stderr, text)
}
