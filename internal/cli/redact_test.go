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
	"unicode/utf8"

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

func TestApplyResultKeepsTokensOutOfTheItem(t *testing.T) {
	j := &store.Item{ID: "j1", Status: store.Running}
	applyResult(j, nil, errors.New(leaky), time.Now())
	noToken(t, "item Result", j.Result)
	if !strings.Contains(j.Result, "sendMessage") {
		t.Errorf("the failure should still say what failed: %q", j.Result)
	}
}

// Results saved by an earlier version may hold a token already: every place
// that shows one must hide it.
func TestSavedResultsAreHiddenWhereTheyAreShown(t *testing.T) {
	noToken(t, "schedule list line", string(itemLine(&store.Item{ID: "j", Post: "p", Channel: "t", Status: store.Failed, Result: leaky})))

	notice := stderrOf(t, func() {
		printNotices([]*store.Item{{ID: "j", Post: "p", Channel: "t", Status: store.Failed, Result: leaky}})
	})
	noToken(t, "NOTICE", notice)

	st := stateWithItems(&store.Item{ID: "old", Channel: "t", Status: store.Failed, Result: leaky, UpdatedAt: time.Now()})
	noToken(t, "doctor failed-items check", string(failedItemsCheck(st, time.Now()).Detail))

	st = stateWithItems(&store.Item{ID: "1", Channel: "t", Status: store.Pending})
	stubTest(t, func(context.Context, *store.Channel) (*dest.Result, error) {
		return nil, errors.New(leaky)
	})
	checks := credentialChecks(context.Background(), st)
	noToken(t, "doctor credential check", string(checks[0].Detail))

	noToken(t, "item as shown", shown(&store.Item{ID: "j", Status: store.Failed, Result: leaky}).Result)
}

func TestScrubSavedResults(t *testing.T) {
	setupJobs(t)
	err := store.Update(func(s *store.State) error {
		s.Items["old"] = &store.Item{ID: "old", Post: "n1", Channel: "f1", Status: store.Failed, Result: leaky, UpdatedAt: time.Now()}
		s.Items["fine"] = &store.Item{ID: "fine", Post: "n1", Channel: "f1", Status: store.Done, Result: "/out/a.md", UpdatedAt: time.Now()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	run(t, 0, "schedule", "list") // looking at the items removes the token from the saved state
	st, _ := store.Load()
	noToken(t, "saved item Result", st.Items["old"].Result)
	if st.Items["fine"].Result != "/out/a.md" {
		t.Errorf("a clean result was changed: %q", st.Items["fine"].Result)
	}
	if !strings.Contains(st.Items["old"].Result, "sendMessage") {
		t.Errorf("the scrubbed result lost its meaning: %q", st.Items["old"].Result)
	}
}

// Audit entries written by v0.0.1 to v0.1.1 may hold a token in "error".
func TestAuditHidesAndScrubsOldTokens(t *testing.T) {
	setupJobs(t)
	if err := writeAudit(map[string]any{"ts": "2026-11-18T00:00:00Z", "command": "post publish", "ok": false, "error": leaky}); err != nil {
		t.Fatal(err)
	}
	if err := writeAudit(map[string]any{"ts": "2026-11-18T00:00:01Z", "command": "post create", "ok": true}); err != nil {
		t.Fatal(err)
	}

	env := runJSON(t, 0, "audit", "list", "--limit", "0")
	b, _ := json.Marshal(env)
	noToken(t, "audit JSON", string(b))
	if !strings.Contains(string(b), "sendMessage") {
		t.Errorf("the entry lost its meaning: %s", b)
	}

	resetOut()
	var text bytes.Buffer
	out.P.W = &text
	out.P.Format = "text"
	if code := executeArgs([]string{"audit", "list", "--limit", "0", "-o", "text"}); code != 0 {
		t.Fatalf("audit text exit %d", code)
	}
	noToken(t, "audit text", text.String())

	// the stored entries are clean too, and the log still reads as a whole
	entries, err := readAudit(0, time.Time{})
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
	if !strings.Contains(got, `fail  "post publish"  "Post \"https://`) || cutValue(got) >= 0 {
		t.Errorf("a failed entry should say why, whole: %q", got)
	}
}

// A rewrite of the audit log leaves one normal entry that says it happened.
func TestAuditRedactLeavesOneTrace(t *testing.T) {
	setupJobs(t)
	if err := writeAudit(map[string]any{"command": "post create", "ok": true}); err != nil {
		t.Fatal(err)
	}
	if err := writeAudit(map[string]any{"command": "post publish", "ok": false, "error": leaky}); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "audit", "list", "--limit", "0")
	runJSON(t, 0, "audit", "list", "--limit", "0")
	entries, err := readAudit(0, time.Time{})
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
	if err := writeAudit(map[string]any{"command": "post create", "ok": true}); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "audit", "list", "--limit", "0") // nothing to clean; marks the store done
	if err := writeAudit(map[string]any{"command": "post publish", "ok": false, "error": leaky}); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "audit", "list", "--limit", "0")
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

// A huge remote answer is cut: the start stays, whole characters only, and
// the text says it was cut. A short one is printed whole.
func TestErrorPrinterCutsLongText(t *testing.T) {
	body := "Bad Request: " + strings.Repeat("é", 10000) + "THE-END"
	for name, err := range map[string]error{
		"plain":   fmt.Errorf("%w: %s", dest.ErrRefused, body),
		"typed":   out.Errf(out.ExitError, "X", "", "%s", body).Say(out.Sayf("%s", body), out.Sayf("%s", body)),
		"wrapped": fmt.Errorf("outer: %w", errors.New(body)),
	} {
		e := toErr(err)
		for field, text := range map[string]string{"message": e.Message, "text": e.TextMessage()} {
			if len(text) > maxErrText+64 || strings.Contains(text, "THE-END") {
				t.Errorf("%s %s: %d bytes, not cut", name, field, len(text))
			}
			if !strings.Contains(text, "Bad Request: é") || !strings.HasSuffix(text, " more bytes]") || !strings.Contains(text, "[cut: ") {
				t.Errorf("%s %s: start or cut note missing: %q", name, field, text[max(0, len(text)-80):])
			}
			if !utf8.ValidString(text) {
				t.Errorf("%s %s: a character was split", name, field)
			}
		}
	}
	// a short text passes the cut unchanged (toErr quotes outside text
	// before the cut, as it always did)
	if got := capText("short answer"); got != "short answer" {
		t.Errorf("a short text changed: %q", got)
	}
	if e := toErr(errors.New("short answer")); strings.Contains(e.Message, "[cut: ") {
		t.Errorf("a short error was cut: %q", e.Message)
	}
	if got := capText(strings.Repeat("a", maxErrText)); got != strings.Repeat("a", maxErrText) {
		t.Error("a text of exactly the limit was cut")
	}
	// a bad byte before the cut stays, and the count is of the original
	// bytes after the cut: 1 + 2*4096 bytes, cut back from 4096 to 4095
	bad := "\xff" + strings.Repeat("é", maxErrText)
	want := bad[:maxErrText-1] + " [cut: 4098 more bytes]"
	if got := capText(bad); got != want {
		t.Errorf("cut text ends %q, want %q", got[max(0, len(got)-40):], want[len(want)-40:])
	}
}

// A command that fails with an error holding a token prints it without.
func TestFailedCommandPrintsNoToken(t *testing.T) {
	freshCLI(t)
	for _, format := range []string{"json", "text"} {
		// the directory does not exist, so the file name comes back in the error
		code, stdout, stderr := runBoth(t, "post", "create", "x", "--body-file", "/nowhere/bot"+fakeBotToken+"/sendMessage", "-o", format)
		if code == 0 {
			t.Fatal("want a failure")
		}
		noToken(t, format, stdout+stderr)
		// both show the long error whole: text on marked rows when stderr
		// is a terminal
		whole := strings.ReplaceAll(stderr, "\n  | ", "")
		if format == "json" && !strings.Contains(stdout, "/bot<redacted>/sendMessage") || format == "text" && !strings.Contains(whole, "/bot<redacted>/sendMessage") {
			t.Errorf("%s: the error lost its meaning: %s%s", format, stdout, stderr)
		}
	}
}

// The whole path from the vault to the printed error. Nothing is sent.
func TestChannelTestWithUnusableTokenPrintsNoToken(t *testing.T) {
	freshCLI(t)
	if err := vault.Set("tg", fakeBotToken+"\x01TAIL", vault.Token, "", "telegram", "api.telegram.org"); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "channel", "telegram", "add", "t", "--chat", "1", "--credential", "tg")
	runJSON(t, 0, "post", "create", "n1", "--body", "hi")
	for _, args := range [][]string{{"channel", "telegram", "test", "t"}, {"channel", "telegram", "info", "t"}, {"test", "t"}, {"post", "publish", "n1", "--to", "t"}} {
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
		if err := writeAudit(map[string]any{"command": "post create", "ok": true}); err != nil {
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
	for _, args := range [][]string{{"audit", "list", "--limit", "1"}, {"schedule", "list"}} {
		code, _, stderr := runBoth(t, append(args, "-o", "json")...)
		if code != 0 {
			t.Errorf("%v: exit %d: %s", args, code, stderr)
		}
		if n := strings.Count(stderr, "\n"); n != 1 || !strings.Contains(stderr, "could not be cleaned") {
			t.Errorf("%v: want one line that says the cleanup failed, got %d: %q", args, n, stderr)
		}
	}
	if _, _, stderr := runBoth(t, "audit", "list", "--limit", "1", "--dry-run", "-o", "json"); stderr != "" {
		t.Errorf("a dry run cleans nothing and has nothing to say: %q", stderr)
	}
}

// The scheduler cleans what an earlier version saved before it starts.
func TestTheSchedulerScrubsSavedResults(t *testing.T) {
	setupJobs(t)
	if err := store.Update(func(s *store.State) error {
		s.Items["old"] = &store.Item{ID: "old", Post: "n1", Channel: "f1", Status: store.Failed, Result: leaky, UpdatedAt: time.Now()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	was := minEvery
	minEvery = time.Millisecond
	t.Cleanup(func() { minEvery = was })
	resetOut()
	root := newRoot()
	root.SetArgs([]string{"schedule", "start", "--every", "50ms", "-o", "json"})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := root.ExecuteContext(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	noToken(t, "saved item Result", st.Items["old"].Result)
}

// Each error in the results of a publish or a dry run to many channels is
// cut as the error of a failed command is, after its tokens are hidden.
func TestResultRowsCutLongErrors(t *testing.T) {
	lostHome(t)
	long := fmt.Errorf("%w: %s %s THE-END", dest.ErrRefused, leaky, strings.Repeat("é", 10000))
	publish = func(context.Context, *store.Channel, dest.Content) (*dest.Result, error) { return nil, long }
	stubDryTest(t, func(context.Context, *store.Channel) (*dest.Result, error) { return nil, long })
	for name, env := range map[string]map[string]any{
		"publish": runJSON(t, out.ExitError, "post", "publish", "n1", "--to", "toot,tg"),
		"dry run": runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "toot,tg", "--dry-run"),
	} {
		data, _ := env["data"].(map[string]any)
		rows, _ := data["results"].([]any)
		if len(rows) != 2 {
			t.Fatalf("%s: %d rows", name, len(rows))
		}
		for _, r := range rows {
			text, _ := r.(map[string]any)["error"].(string)
			noToken(t, name, text)
			if len(text) > maxErrText+64 || !strings.Contains(text, "sendMessage") || !strings.HasSuffix(text, " more bytes]") {
				t.Errorf("%s: %d bytes, ends %q", name, len(text), text[max(0, len(text)-40):])
			}
		}
	}

	// a channel that comments skips, and one whose test fails in doctor
	n := fakeComments(t)
	n.fail["toot"] = long
	runJSON(t, 0, "channel", "mastodon", "add", "calm", "--server", "https://social.example", "--credential", "m")
	data, _ := runJSON(t, 0, "comments")["data"].(map[string]any)
	reason := ""
	for _, s := range data["skipped"].([]any) {
		if row := s.(map[string]any); row["channel"] == "toot" {
			reason, _ = row["reason"].(string)
		}
	}
	stubTest(t, func(context.Context, *store.Channel) (*dest.Result, error) { return nil, long })
	checks := credentialChecks(t.Context(), stateWithItems(&store.Item{ID: "1", Channel: "t", Status: store.Pending}))
	for name, text := range map[string]string{"comments": reason, "doctor": string(checks[0].Detail)} {
		noToken(t, name, text)
		if len(text) > maxErrText+500 || !strings.Contains(text, "sendMessage") || !strings.Contains(text, " more bytes]") {
			t.Errorf("%s: %d bytes: %.80q", name, len(text), text)
		}
	}
}
