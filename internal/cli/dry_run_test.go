package cli

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// stubDryTest replaces the channel test of a dry run for the length of t.
func stubDryTest(t *testing.T, test func(context.Context, *store.Channel) (*dest.Result, error)) {
	t.Helper()
	old := dryTest
	dryTest = test
	t.Cleanup(func() { dryTest = old })
}

// A dry run of post publish runs each channel's own test: a channel whose
// credential or connection fails is a failed row with its code, never
// would_publish, and the dry run exits as the publish would. It sends
// nothing.
func TestDryRunReportsAChannelThatFailsItsTest(t *testing.T) {
	outDir := setupJobs(t)
	run(t, 0, "channel", "file", "add", "f2", "--dir", t.TempDir())
	stubDryTest(t, func(_ context.Context, c *store.Channel) (*dest.Result, error) {
		if c.Name == "f2" {
			return nil, out.Errf(out.ExitRemote, "REMOTE_REFUSED", "", "the network refused the token")
		}
		return &dest.Result{}, nil
	})
	env := runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "f1,f2", "--dry-run")
	rows, _ := env["data"].(map[string]any)["results"].([]any)
	got := map[string]map[string]any{}
	for _, r := range rows {
		row := r.(map[string]any)
		got[row["channel"].(string)] = row
	}
	if len(rows) != 2 || got["f1"]["status"] != "would_publish" || got["f2"]["status"] != "failed" ||
		got["f2"]["code"] != "REMOTE_REFUSED" || !strings.Contains(got["f2"]["error"].(string), "refused the token") {
		t.Fatalf("rows: %v", rows)
	}
	if e := errOf(runJSON(t, out.ExitRemote, "post", "publish", "n1", "--to", "f2", "--dry-run")); e["code"] != "REMOTE_REFUSED" {
		t.Fatalf("one failing channel: %v", e)
	}
	if files, _ := os.ReadDir(outDir); len(files) != 0 {
		t.Fatalf("a dry run wrote %d files", len(files))
	}
}

// The dry run's test is the one `channel PROVIDER test` runs: a file
// channel whose folder cannot be made fails the dry run with
// FOLDER_UNUSABLE.
func TestDryRunRunsTheChannelTest(t *testing.T) {
	setupJobs(t)
	stubDryTest(t, func(ctx context.Context, c *store.Channel) (*dest.Result, error) { return testChannel(ctx, c) })
	plantFileChannel(t, "bad", unwritableDir(t))
	if e := errOf(runJSON(t, out.ExitError, "post", "publish", "n1", "--to", "bad", "--dry-run")); e["code"] != "FOLDER_UNUSABLE" {
		t.Fatalf("dry run of a folder that cannot be made: %v", e)
	}
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--dry-run")
}

// add and edit refuse a folder that cannot be made, with FOLDER_UNUSABLE
// and a hint, and change nothing; a publish to one stored before says the
// same, not ERROR.
func TestFileChannelRefusesAFolderThatCannotBeMade(t *testing.T) {
	outDir := setupJobs(t)
	bad := unwritableDir(t)
	e := errOf(runJSON(t, out.ExitError, "channel", "file", "add", "bad", "--dir", bad))
	if e["code"] != "FOLDER_UNUSABLE" || e["hint"] == "" || !strings.Contains(e["message"].(string), "cannot be made") {
		t.Fatalf("add: %v", e)
	}
	run(t, out.ExitNotFound, "channel", "file", "show", "bad")
	if e := errOf(runJSON(t, out.ExitError, "channel", "file", "edit", "f1", "--dir", bad, "--yes")); e["code"] != "FOLDER_UNUSABLE" {
		t.Fatalf("edit: %v", e)
	}
	if got := dataOf(t, 0, "channel", "file", "show", "f1"); !strings.Contains(got, strings.ReplaceAll(outDir, `\`, `\\`)) {
		t.Fatalf("edit changed the folder: %s", got)
	}
	plantFileChannel(t, "old", bad)
	if e := errOf(runJSON(t, out.ExitError, "post", "publish", "n1", "--to", "old")); e["code"] != "FOLDER_UNUSABLE" {
		t.Fatalf("publish: %v", e)
	}
}

// Each text row of audit list names what its command acted on.
func TestAuditListTextNamesTheTarget(t *testing.T) {
	got := textOf(auditResult{Entries: []auditEntry{
		{Seq: 1, Rec: map[string]any{"command": "post create", "ok": true, "name": "launch"}},
		{Seq: 2, Rec: map[string]any{"command": "post publish", "ok": true, "name": "launch", "channel": "masto"}},
		{Seq: 3, Rec: map[string]any{"command": "schedule remove", "ok": true, "id": "job_7"}},
	}})
	for _, want := range []string{`"post create"  launch`, `"post publish"  launch  to masto`, `"schedule remove"  job_7`} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in %q", want, got)
		}
	}
}

// --body and --body-file exclude each other: neither wins silently.
func TestBodyAndBodyFileExcludeEachOther(t *testing.T) {
	setupJobs(t)
	f := writeImage(t, "body.txt", []byte("from the file"))
	run(t, out.ExitUsage, "post", "create", "both", "--body", "typed", "--body-file", f)
	run(t, out.ExitUsage, "post", "edit", "n1", "--body", "typed", "--body-file", f)
	if got := dataOf(t, 0, "post", "show", "n1"); !strings.Contains(got, `"body":"hi"`) {
		t.Fatalf("the post changed: %s", got)
	}
}
