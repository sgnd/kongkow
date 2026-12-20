package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// A fake token, shaped like a Telegram bot token.
const fakeBotToken = "123456789:AAFAKEFAKEFAKEFAKEFAKEFAKEFAKEFAKE_-x"

var leaky = `Post "https://api.telegram.org/bot` + fakeBotToken + `/sendMessage": dial tcp 127.0.0.1:1: connect: connection refused`

func noToken(t *testing.T, where, text string) {
	t.Helper()
	if strings.Contains(text, "AAFAKE") || strings.Contains(text, fakeBotToken) {
		t.Errorf("%s holds the token: %q", where, text)
	}
}

func TestApplyResultKeepsTokensOutOfTheJob(t *testing.T) {
	j := &store.Job{ID: "j1", Status: store.JobRunning}
	applyResult(j, nil, errors.New(leaky), time.Now())
	noToken(t, "job Result", j.Result)
	if !strings.Contains(j.Result, "sendMessage") {
		t.Errorf("the failure should still say what failed: %q", j.Result)
	}
}

// Results saved by an earlier version may hold a token already: every place
// that shows one must hide it.
func TestSavedResultsAreHiddenWhereTheyAreShown(t *testing.T) {
	noToken(t, "post status line", string(jobLine(jobRow{ID: "j", Post: "p", Dest: "t", Status: store.JobFailed, Result: leaky}, true)))

	notice := stderrOf(t, func() {
		printNotices([]jobRow{{ID: "j", Post: "p", Dest: "t", Status: store.JobFailed, Result: leaky}})
	})
	noToken(t, "NOTICE", notice)

	st := stateWithJobs(&store.Job{ID: "old", Dest: "t", Status: store.JobFailed, Result: leaky, UpdatedAt: time.Now()})
	noToken(t, "doctor failed-jobs check", string(failedJobsCheck(st, time.Now()).Detail))

	st = stateWithJobs(&store.Job{ID: "1", Dest: "t", Status: store.JobPending})
	checks := tokenChecks(context.Background(), st, func(context.Context, *store.Dest) (*dest.Result, error) {
		return nil, errors.New(leaky)
	})
	noToken(t, "doctor token check", string(checks[0].Detail))

	noToken(t, "job row", rowOf(&store.Job{ID: "j", Status: store.JobFailed, Result: leaky}).Result)
}

func TestScrubSavedResults(t *testing.T) {
	setupJobs(t)
	err := store.Update(func(s *store.State) error {
		s.Jobs["old"] = &store.Job{ID: "old", Post: "n1", Dest: "f1", Status: store.JobFailed, Result: leaky, UpdatedAt: time.Now()}
		s.Jobs["fine"] = &store.Job{ID: "fine", Post: "n1", Dest: "f1", Status: store.JobDone, Result: "/out/a.md", UpdatedAt: time.Now()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	run(t, 0, "post", "status") // looking at the jobs removes the token from the saved state
	st, _ := store.Load()
	noToken(t, "saved job Result", st.Jobs["old"].Result)
	if st.Jobs["fine"].Result != "/out/a.md" {
		t.Errorf("a clean result was changed: %q", st.Jobs["fine"].Result)
	}
	if !strings.Contains(st.Jobs["old"].Result, "sendMessage") {
		t.Errorf("the scrubbed result lost its meaning: %q", st.Jobs["old"].Result)
	}
}

// Audit entries written by v0.0.1 to v0.1.1 may hold a token in "error".
func TestAuditHidesAndScrubsOldTokens(t *testing.T) {
	setupJobs(t)
	if err := writeAudit(map[string]any{"ts": "2026-11-18T00:00:00Z", "command": "post publish", "ok": false, "error": leaky}); err != nil {
		t.Fatal(err)
	}
	if err := writeAudit(map[string]any{"ts": "2026-11-18T00:00:01Z", "command": "post draft", "ok": true}); err != nil {
		t.Fatal(err)
	}

	env := runJSON(t, 0, "audit", "--limit", "0")
	b, _ := json.Marshal(env)
	noToken(t, "audit JSON", string(b))
	if !strings.Contains(string(b), "sendMessage") {
		t.Errorf("the entry lost its meaning: %s", b)
	}

	resetOut()
	var text bytes.Buffer
	out.P.W = &text
	out.P.Format = "text"
	if code := executeArgs([]string{"audit", "--limit", "0", "-o", "text"}); code != 0 {
		t.Fatalf("audit text exit %d", code)
	}
	noToken(t, "audit text", text.String())

	// the stored entries are clean too, and the log still reads as a whole
	entries, err := readAudit(0)
	if err != nil {
		t.Fatalf("audit log broken after the scrub: %v", err)
	}
	for _, e := range entries {
		raw, _ := json.Marshal(e.Rec)
		noToken(t, "stored audit entry", string(raw))
	}
	if len(entries) < 2 {
		t.Errorf("entries %d", len(entries))
	}
}

func TestAuditTextShowsTheError(t *testing.T) {
	r := auditResult{Entries: []auditEntry{{Seq: 1, Rec: map[string]any{"command": "post publish", "ok": false, "error": leaky}}}}
	got := textOf(r)
	noToken(t, "audit text", got)
	if !strings.Contains(got, `fail  "post publish"  "Post \"https://`) || cutValue(got) < 0 {
		t.Errorf("a failed entry should say why: %q", got)
	}
}

// A rewrite of the audit log leaves one normal entry that says it happened.
func TestAuditRedactLeavesOneTrace(t *testing.T) {
	setupJobs(t)
	if err := writeAudit(map[string]any{"command": "post draft", "ok": true}); err != nil {
		t.Fatal(err)
	}
	if err := writeAudit(map[string]any{"command": "post publish", "ok": false, "error": leaky}); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "audit", "--limit", "0")
	runJSON(t, 0, "audit", "--limit", "0")
	entries, err := readAudit(0)
	if err != nil {
		t.Fatal(err)
	}
	var leakSeq int64
	for _, e := range entries {
		if e.Rec["command"] == "post publish" {
			leakSeq = e.Seq
		}
	}
	traces := 0
	for _, e := range entries {
		if e.Rec["command"] == "audit redact" {
			traces++
			if e.Rec["entries"] != float64(1) || e.Rec["from_seq"] != float64(leakSeq) {
				t.Errorf("trace %v", e.Rec)
			}
		}
	}
	if traces != 1 {
		t.Fatalf("%d redact traces, want 1", traces)
	}
}

// The scrub runs once per store, not on every command.
func TestAuditScrubRunsOnce(t *testing.T) {
	setupJobs(t)
	if err := writeAudit(map[string]any{"command": "post draft", "ok": true}); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "audit", "--limit", "0") // nothing to clean; marks the store done
	if err := writeAudit(map[string]any{"command": "post publish", "ok": false, "error": leaky}); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "audit", "--limit", "0")
	// read the stored rows directly: readAudit hides tokens on display
	d, err := store.DB(false)
	if err != nil {
		t.Fatal(err)
	}
	var last string
	if err := d.View(context.Background(), func(tx *sealdb.Tx) error {
		rows, err := tx.Audit(0, 1<<30)
		if len(rows) > 0 {
			last = string(rows[len(rows)-1].Data)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(last, fakeBotToken) {
		t.Fatal("the scrub ran a second time")
	}
}

// runBoth runs a command and returns its exit code, stdout and stderr.
func runBoth(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	resetOut()
	var stdout bytes.Buffer
	out.P.W = &stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	code := func() int {
		defer func() { os.Stderr = old; w.Close() }()
		return executeArgs(args)
	}()
	b, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	return code, stdout.String(), string(b)
}

// The last line of defence: whatever error reaches the printer, plain, typed
// or wrapped, has no token in it.
func TestErrorPrinterHidesTokens(t *testing.T) {
	for name, err := range map[string]error{
		"plain":   errors.New(leaky),
		"typed":   out.Errf(out.ExitError, "X", out.Sayf("see %s", leaky), "%s", leaky).About(leaky).Say(out.Sayf("%s", leaky), out.Sayf("%s", leaky)),
		"wrapped": fmt.Errorf("outer: %w", out.Errf(out.ExitConflict, "X", "", "%s", leaky)),
	} {
		e := toErr(err)
		b, _ := json.Marshal(e)
		noToken(t, name+" JSON", string(b))
		noToken(t, name+" text", e.TextMessage()+e.TextHint())
		if !strings.Contains(e.Message, "sendMessage") {
			t.Errorf("%s lost its meaning: %q", name, e.Message)
		}
	}
	typed := out.Errf(out.ExitConflict, "X", "", "%s", leaky)
	before := typed.Message
	if e := toErr(typed); e.Exit != out.ExitConflict || e.Code != "X" || e == typed || typed.Message != before {
		t.Errorf("the code and exit stay, and the caller's error is not changed: %+v", e)
	}
}

// A command that fails with an error holding a token prints it without.
func TestFailedCommandPrintsNoToken(t *testing.T) {
	freshCLI(t)
	for _, format := range []string{"json", "text"} {
		// the directory does not exist, so the file name comes back in the error
		code, stdout, stderr := runBoth(t, "post", "draft", "x", "--body-file", "/nowhere/bot"+fakeBotToken+"/sendMessage", "-o", format)
		if code == 0 {
			t.Fatal("want a failure")
		}
		noToken(t, format, stdout+stderr)
		// text output shows the long error cut; JSON holds it whole
		if format == "json" && !strings.Contains(stdout, "/bot<redacted>/sendMessage") || format == "text" && cutValue(stderr) < 0 {
			t.Errorf("%s: the error lost its meaning: %s%s", format, stdout, stderr)
		}
	}
}

// The whole path from the vault to the printed error. Nothing is sent.
func TestDestTestWithUnusableTokenPrintsNoToken(t *testing.T) {
	freshCLI(t)
	if err := vault.Set("tg", fakeBotToken+"\x01TAIL", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "dest", "add", "t", "--kind", "telegram", "--target", "1", "--secret-ref", "secret:tg")
	runJSON(t, 0, "post", "draft", "n1", "--body", "hi")
	for _, args := range [][]string{{"dest", "test", "t"}, {"post", "publish", "n1", "--to", "t"}} {
		for _, format := range []string{"json", "text"} {
			code, stdout, stderr := runBoth(t, append(args, "-o", format)...)
			if code == 0 {
				t.Fatalf("%v: want a failure", args)
			}
			noToken(t, format, stdout+stderr)
			if strings.Contains(stdout+stderr, "TAIL") {
				t.Errorf("%v %s holds the end of the token: %s%s", args, format, stdout, stderr)
			}
		}
	}
}

// When old entries cannot be cleaned the person hears it, once, and the
// command still does its work.
func TestFailedScrubGivesOneLine(t *testing.T) {
	setupJobs(t)
	for range 3 {
		if err := writeAudit(map[string]any{"command": "post draft", "ok": true}); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()
	db, err := sql.Open("sqlite", store.Path(store.StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE audit SET data=x'00' WHERE seq=1`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"audit", "--limit", "1"}, {"post", "status"}} {
		code, _, stderr := runBoth(t, append(args, "-o", "json")...)
		if code != 0 {
			t.Errorf("%v: exit %d: %s", args, code, stderr)
		}
		if n := strings.Count(stderr, "\n"); n != 1 || !strings.Contains(stderr, "could not be cleaned") {
			t.Errorf("%v: want one line that says the cleanup failed, got %d: %q", args, n, stderr)
		}
	}
	if _, _, stderr := runBoth(t, "audit", "--limit", "1", "--dry-run", "-o", "json"); stderr != "" {
		t.Errorf("a dry run cleans nothing and has nothing to say: %q", stderr)
	}
}

// The loop cleans what an earlier version saved before it starts.
func TestWatchLoopScrubsSavedResults(t *testing.T) {
	setupJobs(t)
	if err := store.Update(func(s *store.State) error {
		s.Jobs["old"] = &store.Job{ID: "old", Post: "n1", Dest: "f1", Status: store.JobFailed, Result: leaky, UpdatedAt: time.Now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	was := minEvery
	minEvery = time.Millisecond
	t.Cleanup(func() { minEvery = was })
	resetOut()
	root := newRoot()
	root.SetArgs([]string{"post", "status", "--run", "--every", "50ms", "-o", "json"})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := root.ExecuteContext(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	noToken(t, "saved job Result", st.Jobs["old"].Result)
}
