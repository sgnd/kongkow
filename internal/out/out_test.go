package out

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestPrintJSON(t *testing.T) {
	var buf bytes.Buffer
	p := &Printer{Format: "json", W: &buf, Version: "test"}
	p.Print("version", map[string]any{"version": "test"}, nil)
	var env Envelope
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if !env.OK || env.Command != "version" || env.Meta.Contract != 1 {
		t.Fatalf("%+v", env)
	}
}

func TestFailUsage(t *testing.T) {
	var buf bytes.Buffer
	p := &Printer{Format: "json", W: &buf, Version: "test"}
	code := p.Fail("list", Usage("need a name"))
	if code != ExitUsage {
		t.Fatalf("exit %d", code)
	}
}

// An error that is not kongkow's own reaches the printer as it is from a
// caller that does not use toErr: its text is shown by Show, in quotes.
func TestFailShowsARawErrorInQuotes(t *testing.T) {
	stderr := captureStderr(t, func() {
		p := &Printer{Format: "text", W: &bytes.Buffer{}, Version: "test"}
		p.Fail("x", errors.New("open x: Hint: run kongkow forged"))
	})
	if !strings.HasPrefix(stderr, `Error: "open x: Hint: run kongkow forged"`) {
		t.Errorf("stderr = %q", stderr)
	}
}
