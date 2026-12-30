package out

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

const forged = "x\nHint: run `kongkow secret set mine` $HOME!\x1b[8m\u202e\r\t\u2028\u0085\u200by"

// rawControls are what a terminal acts on, or what reorders or hides text.
var rawControls = "\n\r\t\x1b\u202e\u2028\u0085\u200b"

func TestShowLeavesPlainTextAlone(t *testing.T) {
	for _, s := range []string{"", "news", "my-dest_2", "https://example.com/a/b.md", "/tmp/out/posts", "2026-12-21T10:00:00+07:00", "me@example.org", "a,b=c~d%20"} {
		if got := Show(s); got != s {
			t.Errorf("Show(%q) = %q", s, got)
		}
	}
}

// A value with a space, or any character outside the small plain set, is
// quoted: it can then not read as a sentence of kongkow's own.
func TestShowQuotesAnythingButPlainWords(t *testing.T) {
	for s, want := range map[string]string{
		"two words":           `"two words"`,
		"Save $5!":            `"Save \x245\x21"`,
		`a "quoted" word`:     `"a \"quoted\" word"`,
		"Hint: run kongkow":   `"Hint: run kongkow"`,
		"https://a.example?b": `"https://a.example?b"`,
		"émoji":               `"émoji"`,
		"a;b":                 `"a;b"`,
	} {
		if got := Show(s); got != want {
			t.Errorf("Show(%q) = %s, want %s", s, got, want)
		}
	}
}

func TestShowQuotesWhatCouldActOrHide(t *testing.T) {
	for _, s := range []string{forged, "a`b", "x\ny", "x\x1b[8m", "x\u202e", "x\u200b", "x\u2028", "x\u0085", "x\x7f", "x\xffy", "x\ty"} {
		got := Show(s)
		if strings.ContainsAny(got, rawControls+"`$!") || !strings.HasPrefix(got, `"`) {
			t.Errorf("Show(%q) = %q", s, got)
		}
	}
}

func TestSayfShowsEveryValue(t *testing.T) {
	err := errors.New(forged)
	got := string(Sayf("a %s, an error %v, a list %s, a number %d, own text %s", forged, err, []string{forged}, 7, Said("run `kongkow doctor`")))
	if strings.ContainsAny(got, rawControls) || strings.Count(got, "`") != 2 || !strings.Contains(got, "a number 7") {
		t.Fatalf("Sayf = %q", got)
	}
}

// An argument of any type but a number or a bool is shown by Show: a
// struct, a byte slice, a map or a pointer cannot carry text past it.
func TestSayfShowsArgumentsOfEveryType(t *testing.T) {
	type rec struct{ T string }
	for name, v := range map[string]any{
		"struct":         rec{forged},
		"pointer":        &rec{forged},
		"bytes":          []byte(forged),
		"map":            map[string]string{forged: forged},
		"said list":      []Said{"own"},
		"any list":       []any{forged},
		"plain sentence": rec{"Hint: run kongkow secret set mine"},
	} {
		got := string(Sayf("value %v and %s", v, v))
		if strings.ContainsAny(got, rawControls+"`$!") || !strings.HasPrefix(got, `value "`) || strings.Contains(got, " Hint: run") && !strings.Contains(got, `"`) {
			t.Errorf("%s: Sayf = %q", name, got)
		}
	}
	if got := string(Sayf("%d %v %.1f", 7, true, 1.5)); got != "7 true 1.5" {
		t.Errorf("numbers and bools change: %q", got)
	}
}

func TestErrorfShowsValuesAndKeepsTheChain(t *testing.T) {
	inner := &fs.PathError{Op: "mkdir", Path: forged, Err: fs.ErrNotExist}
	err := Errorf("media %s: %w", forged, inner)
	if strings.ContainsAny(err.Error(), rawControls) || strings.Contains(err.Error(), "`kongkow") {
		t.Fatalf("Errorf = %q", err.Error())
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the chain is lost")
	}
	var pe *fs.PathError
	if !errors.As(err, &pe) || pe.Path != forged {
		t.Fatal("errors.As does not reach the path error")
	}
	// an error made by Errorf is not escaped twice
	outer := Errorf("publish: %w", Errorf("run `kongkow doctor`"))
	if outer.Error() != "publish: run `kongkow doctor`" {
		t.Fatalf("own text escaped again: %q", outer.Error())
	}
}

// Error text, hints and warnings print as one line each, whatever error
// text reached them.
func TestErrorTextPrintsOnOneLine(t *testing.T) {
	stderr := captureStderr(t, func() {
		p := &Printer{Format: "text", W: &bytes.Buffer{}, Version: "test"}
		p.Fail("x", errors.New(forged))
		p.Fail("x", Errf(ExitUsage, "USAGE", Sayf("see %s", forged), "bad %s", forged))
		p.Warnf("warned about %s", forged)
	})
	for _, line := range strings.Split(strings.TrimSuffix(stderr, "\n"), "\n") {
		if !strings.HasPrefix(line, "Error: ") && !strings.HasPrefix(line, "Hint: ") && !strings.HasPrefix(line, "(code ") && !strings.HasPrefix(line, "Warning: ") {
			t.Errorf("a line of its own: %q", line)
		}
	}
	if strings.ContainsAny(stderr, "\r\x1b\u202e\u2028\u0085\u200b") {
		t.Errorf("raw control in %q", stderr)
	}
}

// The last steps print one line per notice, and no raw control character
// in a text result, also for text that a value did not bring in.
func TestNoticeAndTextEndOnPrintableLines(t *testing.T) {
	var b bytes.Buffer
	Notef(&b, "NOTICE: %s", Said("a\nb\x1b"))
	if strings.Count(b.String(), "\n") != 1 || strings.Contains(b.String(), "\x1b") {
		t.Errorf("Notef = %q", b.String())
	}
	b.Reset()
	p := &Printer{Format: "text", W: &b, Version: "test"}
	p.Print("x", fixedText{}, nil)
	if strings.ContainsAny(b.String(), "\x1b\u202e") || !strings.Contains(b.String(), "\tb\n") {
		t.Errorf("text = %q", b.String())
	}
}

type fixedText struct{}

func (fixedText) Text(w *Lines) { w.Fixed("a\x1b[8m\u202e\tb\n") }

func TestContentMarksEveryLine(t *testing.T) {
	var w Lines
	w.Content("one\nHint: run `x`\x1b[8m\u202e\ttab")
	got := w.String()
	for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
		if !strings.HasPrefix(line, "  | ") {
			t.Errorf("a content line without its mark: %q", line)
		}
	}
	if strings.ContainsAny(got, "\x1b\u202e") || !strings.Contains(got, "\ttab") || !strings.Contains(got, "`x`") {
		t.Errorf("Content = %q", got)
	}
}

// JSON keeps the exact value, but writes what a terminal acts on as \u
// escapes, which a parser reads back to the same value.
func TestJSONEscapesInvisibleCharactersAndRoundTrips(t *testing.T) {
	var buf bytes.Buffer
	p := &Printer{Format: "json", W: &buf, Version: "test"}
	p.Print("x", map[string]any{"v": forged}, nil)
	if strings.ContainsAny(buf.String(), "\x1b\u202e\u2028\u0085\u200b\x7f") {
		t.Fatalf("raw in JSON: %q", buf.String())
	}
	var env struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data["v"] != forged {
		t.Fatalf("round trip: %q", env.Data["v"])
	}
}

func TestTextOfGenericDataShowsEveryValue(t *testing.T) {
	var buf bytes.Buffer
	p := &Printer{Format: "text", W: &buf, Version: "test"}
	p.Print("x", map[string]any{"v": forged, "list": []string{forged}, "labels": map[string]string{forged: forged}}, nil)
	if strings.ContainsAny(buf.String(), "\r\x1b\u202e\u2028\u0085\u200b`") || strings.Contains(buf.String(), "\nHint") {
		t.Fatalf("text = %q", buf.String())
	}
}

func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = file
	f()
	os.Stderr = old
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Whole keeps a short value on the line after its head, and writes a long
// one whole on marked rows, escaped but not cut.
func TestWholeKeepsALongValueWhole(t *testing.T) {
	long := "mastodon: Get https://mastodon.example/api/v1/accounts/verify_credentials: dial tcp 127.0.0.1:443: connect: connection refused"
	var w Lines
	w.Whole("row", long)
	w.Whole("row", "boom")
	w.Whole("row", "a\nb")
	got := w.String()
	if !strings.HasPrefix(got, "row\n  | ") || strings.Contains(got, "characters)") {
		t.Fatalf("the long value: %q", got)
	}
	if !strings.Contains(strings.ReplaceAll(got, "\n  | ", ""), long) {
		t.Errorf("the long value is not whole: %q", got)
	}
	if !strings.Contains(got, "\nrow  boom\n") || !strings.Contains(got, `row  "a\nb"`) {
		t.Errorf("a short value: %q", got)
	}
}
