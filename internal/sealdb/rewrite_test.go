package sealdb

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// tok is a made-up Telegram bot token, not a real one.
const tok = "/bot123456:FAKEtokenABCdef_ghi-jkl"

func TestRewriteAuditKeepsTheChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	d := openTest(t, path)
	appendN(t, d, "one", "two "+tok+" here", "three", "four "+tok)

	var n int
	var from int64
	if err := d.Update(context.Background(), func(tx *Tx) error {
		var err error
		n, from, err = tx.RedactAudit()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n != 2 || from != 2 {
		t.Errorf("rewrote %d entries from %d, want 2 from 2", n, from)
	}
	appendN(t, d, "five") // the head must still fit
	d.Close()

	d = openTest(t, path) // a fresh open checks the chain and the head again
	defer d.Close()
	rows, err := readAudit(d)
	if err != nil {
		t.Fatalf("chain broken after the rewrite: %v", err)
	}
	want := []string{"one", "two /bot<redacted> here", "three", "four /bot<redacted>", "five"}
	if len(rows) != len(want) {
		t.Fatalf("rows %d, want %d", len(rows), len(want))
	}
	for i, r := range rows {
		if string(r.Data) != want[i] || r.Seq != int64(i+1) {
			t.Errorf("row %d: seq %d data %q, want %q", i, r.Seq, r.Data, want[i])
		}
	}
}

func TestRewriteAuditWithNothingToChangeWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	d := openTest(t, path)
	defer d.Close()
	appendN(t, d, "one", "two")
	before, err := d.Generation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.Update(context.Background(), func(tx *Tx) error {
		var err error
		n, _, err = tx.RedactAudit()
		return err
	}); err != nil || n != 0 {
		t.Fatalf("n %d err %v", n, err)
	}
	after, err := d.Generation(context.Background())
	if err != nil || before != after {
		t.Errorf("generation moved from %d to %d with nothing rewritten", before, after)
	}
}

func TestRewriteAuditNeedsAWriteStep(t *testing.T) {
	d := openTest(t, filepath.Join(t.TempDir(), "store.db"))
	defer d.Close()
	appendN(t, d, "one")
	err := d.View(context.Background(), func(tx *Tx) error { _, _, err := tx.RedactAudit(); return err })
	if err != ErrReadOnly {
		t.Errorf("err %v, want ErrReadOnly", err)
	}
}

// Entries are JSON. Whatever shape the token was saved in, the cleaned entry
// is still JSON, holds none of it, and the chain verifies after a fresh open.
func TestRedactAuditKeepsEntriesJSON(t *testing.T) {
	const invented = "987654:INVENTEDtoken_for-tests"
	path := filepath.Join(t.TempDir(), "store.db")
	d := openTest(t, path)
	shapes := []string{"/bot" + invented, "/bot%20" + invented, `/bot\n` + invented, "/botbot" + invented}
	for _, s := range shapes {
		b, err := json.Marshal(map[string]any{"command": "post publish", "error": `Post "https://x.invalid` + s + `/sendMessage": failed "` + s + `"`})
		if err != nil {
			t.Fatal(err)
		}
		appendN(t, d, string(b))
	}
	if err := d.Update(context.Background(), func(tx *Tx) error { _, _, err := tx.RedactAudit(); return err }); err != nil {
		t.Fatal(err)
	}
	appendN(t, d, "{}")
	d.Close()

	d = openTest(t, path)
	defer d.Close()
	rows, err := readAudit(d)
	if err != nil || len(rows) != len(shapes)+1 {
		t.Fatalf("%d rows, chain: %v", len(rows), err)
	}
	for i, s := range shapes {
		var m map[string]string
		if err := json.Unmarshal(rows[i].Data, &m); err != nil {
			t.Errorf("%s: not JSON any more: %s", s, rows[i].Data)
			continue
		}
		if want := `Post "https://x.invalid/bot<redacted>/sendMessage": failed "/bot<redacted>"`; m["error"] != want || strings.Contains(string(rows[i].Data), "INVENTED") {
			t.Errorf("%s: error %q, want %q", s, m["error"], want)
		}
	}
}
