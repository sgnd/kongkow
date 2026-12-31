// Package out renders every command result as a stable, machine-readable
// envelope. AI agents parse stdout; humans can ask for -o text.
package out

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	ExitOK       = 0
	ExitError    = 1
	ExitUsage    = 2
	ExitNotFound = 3
	ExitConnect  = 4
	ExitRemote   = 5
	ExitPolicy   = 6
	ExitTimeout  = 7
	ExitConflict = 8
)

// Error is a typed error with a stable code, exit code and hint.
type Error struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Hint       string `json:"hint,omitempty"`
	Thing      string `json:"thing,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
	// WaitUntil is when a send the network asked to slow down may go
	// again: set only on such a QUOTA_REACHED.
	WaitUntil time.Time `json:"wait_until,omitzero"`
	Exit      int       `json:"-"`
	Final     bool      `json:"-"`

	say, sayHint string
	plain        string // the message as Plain writes it
	cancelled    bool
	need         []string
}

func (e *Error) Say(msg, hint Said) *Error {
	e.say, e.sayHint = string(msg), string(hint)
	return e
}
func (e *Error) PlainHint() *Error      { e.sayHint = ""; return e }
func (e *Error) Cancel(msg Said) *Error { e.say, e.cancelled = string(msg), true; return e }

// Map returns a copy of e with every text a person or agent sees passed
// through fn. The code and exit code stay.
func (e *Error) Map(fn func(string) string) *Error {
	c := *e
	for _, s := range []*string{&c.Message, &c.Hint, &c.Thing, &c.Suggestion, &c.say, &c.sayHint, &c.plain} {
		*s = fn(*s)
	}
	return &c
}

func (e *Error) TextMessage() string {
	if e.say != "" {
		return e.say
	}
	return e.Message
}
func (e *Error) TextHint() string {
	if e.sayHint != "" {
		return e.sayHint
	}
	return e.hintOrDefault()
}
func (e *Error) Error() string               { return e.Code + ": " + e.Message }
func (e *Error) NoFlag() *Error              { e.Final = true; return e }
func (e *Error) WithHint(h Said) *Error      { e.Hint = string(h); return e }
func (e *Error) About(thing string) *Error   { e.Thing = thing; return e }
func (e *Error) Need(flags ...string) *Error { e.need = append(e.need, flags...); return e }

// Warn returns a copy of e with w before its hint, for a failure that also
// leaves something to look at.
func (e *Error) Warn(w Said) *Error {
	c := *e
	c.Hint, c.sayHint = string(w)+"; "+e.hintOrDefault(), ""
	return &c
}

// Until sets when a send the network asked to slow down may go again.
func (e *Error) Until(t time.Time) *Error { e.WaitUntil = t; return e }

func (e Error) MarshalJSON() ([]byte, error) {
	type plain Error
	p := plain(e)
	p.Hint = e.hintOrDefault()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

func (e Error) hintOrDefault() string {
	if e.Hint != "" {
		return e.Hint
	}
	return DefaultHint(e.Exit)
}

func DefaultHint(exit int) string {
	switch exit {
	case ExitUsage:
		return UsageHint
	case ExitNotFound:
		return "check the name; `kongkow list` shows channels, posts, groups, bookmarks and credentials"
	case ExitPolicy:
		return "stop and tell the person what you want to do and why"
	case ExitConnect:
		return "check the network, then try again"
	case ExitTimeout:
		return "the service did not answer in time; try again later"
	case ExitConflict:
		return "the state is not what the command expected: look at it again, then run it again"
	}
	return "read the message; `kongkow doctor` checks this computer's setup"
}

const UsageHint = "run with --help for the command reference"

// Errf is a typed error. Its message is Sayf's text, so every value in it
// is shown by Show; its hint is kongkow's own text.
func Errf(exit int, code string, hint Said, format string, a ...any) *Error {
	return &Error{Code: code, Message: string(Sayf(format, a...)), Hint: string(hint), Exit: exit, plain: fmt.Sprintf(format, plainArgs(a)...)}
}

func Usage(format string, a ...any) *Error {
	return Errf(ExitUsage, "USAGE", UsageHint, format, a...)
}

type Envelope struct {
	OK      bool   `json:"ok"`
	Command string `json:"command"`
	Data    any    `json:"data,omitempty"`
	Error   *Error `json:"error,omitempty"`
	Meta    Meta   `json:"meta"`
}

// Contract is the number of the output contract. Inside one contract
// fields may be added, and none is renamed or removed.
const Contract = 2

type Meta struct {
	Contract       int      `json:"contract"`
	Version        string   `json:"version"`
	DurationMS     int64    `json:"duration_ms"`
	DryRun         bool     `json:"dry_run,omitempty"`
	WouldBeBlocked *Error   `json:"would_be_blocked,omitempty"`
	WouldNeed      []string `json:"would_need,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
	Truncated      bool     `json:"truncated,omitempty"`
}

type Printer struct {
	Format  string
	Pretty  bool
	Version string
	Start   time.Time
	DryRun  bool
	W       io.Writer
	blocked *Error
	need    []string
	warns   []string
	mu      sync.Mutex
	cut     bool
	cutAt   int
	cutNote bool

	Secrets func() map[string]string
	Mask    bool
	once    sync.Once
	hmu     sync.RWMutex
	hide    []hidden
}

type hidden struct {
	raw, json, label string
	added            bool
}

const minSecret = 6

func (p *Printer) load() {
	p.once.Do(func() {
		if p.Secrets == nil {
			return
		}
		p.hmu.Lock()
		defer p.hmu.Unlock()
		for name, v := range p.Secrets() {
			p.addLocked(v, "[credential:"+name+"]", false)
		}
	})
}

func (p *Printer) addLocked(v, label string, added bool) {
	if len(v) < minSecret {
		return
	}
	p.hide = append(p.hide, hidden{raw: v, json: string(mustJSON(v)), label: label, added: added})
}

func mustJSON(s string) []byte {
	b, _ := json.Marshal(s)
	return b
}

func (p *Printer) hideList() []hidden {
	p.load()
	p.hmu.RLock()
	defer p.hmu.RUnlock()
	return slices.Clone(p.hide)
}

func (p *Printer) forgetAdded() {
	p.hmu.Lock()
	defer p.hmu.Unlock()
	kept := p.hide[:0]
	for _, h := range p.hide {
		if !h.added {
			kept = append(kept, h)
		}
	}
	p.hide = kept
}

func (p *Printer) Redact(s string) string {
	for _, h := range p.hideList() {
		s = strings.ReplaceAll(s, h.raw, h.label)
	}
	return s
}

func (p *Printer) redactJSON(b []byte) []byte {
	for _, h := range p.hideList() {
		b = bytes.ReplaceAll(b, []byte(h.json), []byte(h.label))
	}
	return b
}

var P = &Printer{Format: "json", W: os.Stdout, Start: time.Now()}

func (p *Printer) meta() Meta {
	p.mu.Lock()
	warns, cut := slices.Clone(p.warns), p.cut
	p.mu.Unlock()
	return Meta{
		Contract: Contract, Version: p.Version, DurationMS: time.Since(p.Start).Milliseconds(),
		DryRun: p.DryRun, WouldBeBlocked: p.blocked, WouldNeed: slices.Clone(p.need),
		Warnings: warns, Truncated: cut,
	}
}

func (p *Printer) WouldBlock(e *Error) {
	if p.blocked == nil {
		p.blocked = e
	}
	for _, f := range e.Flags() {
		if !slices.Contains(p.need, f) {
			p.need = append(p.need, f)
		}
	}
	slices.Sort(p.need)
}

func ApprovalFlag(e *Error) string {
	if e == nil || e.Final || e.Exit != ExitPolicy {
		return ""
	}
	switch e.Code {
	case "PROTECTED_CHANNEL", "SAFETY_SETTING", "CONFIRM_REQUIRED":
		return "--yes"
	}
	return ""
}

func (e *Error) Flags() []string {
	f := ApprovalFlag(e)
	if f == "" {
		return nil
	}
	res := []string{f}
	for _, n := range e.need {
		if !slices.Contains(res, n) {
			res = append(res, n)
		}
	}
	slices.Sort(res)
	return res
}

func (p *Printer) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.blocked, p.need, p.warns = nil, nil, nil
	p.cut, p.cutNote, p.cutAt = false, false, 0
	p.forgetAdded()
}

// Warnf adds a warning to the envelope and prints it on stderr as one line.
func (p *Printer) Warnf(format string, a ...any) {
	msg := string(Sayf(format, a...))
	p.mu.Lock()
	p.warns = append(p.warns, msg)
	p.mu.Unlock()
	fmt.Fprintln(os.Stderr, errLine("Warning: ", p.line(msg), StderrWidth()))
}

func (p *Printer) Cut(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cut = true
	if n > p.cutAt {
		p.cutAt = n
	}
}

func (p *Printer) printCut() {
	p.mu.Lock()
	cut, noted, n := p.cut, p.cutNote, p.cutAt
	p.mu.Unlock()
	if cut && !noted {
		fmt.Fprintf(os.Stderr, "Stopped at --limit %d; more items are there (--limit 0 shows them all).\n", n)
	}
}

func (p *Printer) Print(command string, data any, softErr *Error) {
	env := Envelope{OK: softErr == nil, Command: command, Data: data, Error: softErr, Meta: p.meta()}
	if p.Format == "text" {
		if p.DryRun {
			fmt.Fprintln(os.Stderr, "Dry run: nothing was changed")
			if p.blocked != nil {
				fmt.Fprintln(os.Stderr, errLine("Without --dry-run this stops here: ["+p.blocked.Code+"] ", p.line(p.blocked.Message), StderrWidth()))
				p.hint(p.blocked.hintOrDefault())
			}
		}
		var w Lines
		if t, ok := data.(Texter); ok {
			t.Text(&w)
		} else if data != nil {
			w.Fields(data)
			if w.String() == "" {
				fmt.Fprintln(os.Stderr, "Nothing to show")
			}
		}
		s := w.render(p.Redact, StdoutWidth())
		fmt.Fprint(p.W, s)
		if s != "" && !strings.HasSuffix(s, "\n") {
			fmt.Fprintln(p.W)
		}
		p.printCut()
		if w.cut {
			fmt.Fprintln(os.Stderr, "A long value is cut in the text above; -o json shows it whole.")
		}
		if softErr != nil {
			p.printErr(softErr, false)
		}
		return
	}
	p.writeJSON(env)
}

func (p *Printer) Fail(command string, err error) int {
	var e *Error
	if !errors.As(err, &e) {
		e = Errf(ExitError, "ERROR", "", "%v", err)
	}
	if p.Format == "text" {
		p.printErr(e, true)
		return e.Exit
	}
	p.writeJSON(Envelope{OK: false, Command: command, Error: e, Meta: p.meta()})
	return e.Exit
}

func (p *Printer) printErr(e *Error, stopped bool) {
	msg := p.line(e.TextMessage())
	if e.cancelled {
		fmt.Fprintln(os.Stderr, msg)
		return
	}
	label := "Error: "
	if strings.HasPrefix(msg, "Stopped") {
		label = ""
	} else if stopped && e.Exit == ExitPolicy {
		label = "Stopped: "
		msg = strings.TrimRight(msg, " .")
		if !strings.Contains(strings.ToLower(msg), "nothing was changed") {
			msg += "; nothing was changed"
		}
	}
	fmt.Fprintln(os.Stderr, errLine(label, msg, StderrWidth()))
	p.hint(e.TextHint())
	fmt.Fprintf(os.Stderr, "(code %s, exit %d)\n", e.Code, e.Exit)
}

func (p *Printer) hint(h string) {
	if h != "" {
		fmt.Fprintln(os.Stderr, errLine("Hint: ", p.line(h), StderrWidth()))
	}
}

// line is text for one line of stderr: secrets hidden, every character
// that is not printable escaped, and kongkow's marks written as the
// terminal can show them. A long value is shown whole: errLine puts it on
// marked rows.
func (p *Printer) line(text string) string {
	return Marks(oneLine(p.Redact(text)))
}

func (p *Printer) writeJSON(v any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if p.Pretty {
		enc.SetIndent("", "  ")
	}
	_ = enc.Encode(v)
	_, _ = p.W.Write(jsonInert(p.redactJSON(b.Bytes())))
}

// jsonInert writes, as \u escapes, the characters that encoding/json leaves
// raw and a terminal acts on or that reorder or hide text: DEL, the C1
// controls, and every other character that is not printable. A JSON parser
// reads them back to the same value. Outside strings JSON holds only ASCII,
// so every such character is inside a string.
func jsonInert(b []byte) []byte {
	var out []byte
	for i := 0; i < len(b); {
		r, n := utf8.DecodeRune(b[i:])
		if r < 0x7f || strconv.IsPrint(r) || r == utf8.RuneError && n == 1 {
			out = append(out, b[i:i+n]...)
			i += n
			continue
		}
		if r > 0xffff {
			r1, r2 := utf16.EncodeRune(r)
			out = fmt.Appendf(out, `\u%04x\u%04x`, r1, r2)
		} else {
			out = fmt.Appendf(out, `\u%04x`, r)
		}
		i += n
	}
	return out
}

// safeLines is the last step of kongkow's own text in a result: a
// character that is not printable, other than a line break or a tab, is
// written as an escape. Such text is a constant, so nothing is left for it
// to do unless one holds such a character by mistake.
func safeLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = escape(l, true)
	}
	return strings.Join(lines, "\n")
}
