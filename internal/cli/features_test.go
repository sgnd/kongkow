package cli

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// dataOf is the data of a command's JSON envelope as JSON text.
func dataOf(t *testing.T, want int, args ...string) string {
	t.Helper()
	b, _ := json.Marshal(runJSON(t, want, args...)["data"])
	return string(b)
}

// A group holds posts and channels; --to @GROUP publishes to its channels
// only; a name that is both needs post: or channel:; a group with no
// channel is refused there.
func TestGroups(t *testing.T) {
	outDir := setupJobs(t)
	other := t.TempDir()
	run(t, 0, "channel", "file", "add", "f2", "--dir", other)
	run(t, 0, "post", "create", "f2", "--body", "a post with a channel's name")
	run(t, 0, "group", "create", "launch", "--title", "Launch")
	run(t, out.ExitUsage, "group", "edit", "launch", "--add", "f2")
	run(t, 0, "group", "edit", "launch", "--add", "n1,f1,channel:f2")
	got := dataOf(t, 0, "group", "show", "launch")
	if !strings.Contains(got, `"channels":["f1","f2"]`) || !strings.Contains(got, `"posts":["n1"]`) {
		t.Fatalf("group show: %s", got)
	}
	run(t, out.ExitNotFound, "group", "edit", "launch", "--add", "nope")
	run(t, 0, "group", "create", "empty")
	run(t, out.ExitUsage, "post", "publish", "n1", "--to", "@empty")
	run(t, out.ExitNotFound, "post", "publish", "n1", "--to", "@nope")
	run(t, 0, "post", "publish", "n1", "--to", "@launch,f1")
	for _, dir := range []string{outDir, other} {
		if ents, _ := os.ReadDir(dir); len(ents) != 1 {
			t.Fatalf("%s: want one file, got %d", dir, len(ents))
		}
	}
	if got := dataOf(t, 0, "post", "list", "--group", "launch"); !strings.Contains(got, `"n1"`) || strings.Contains(got, `"f2"`) {
		t.Fatalf("post list --group: %s", got)
	}
	run(t, 0, "group", "edit", "launch", "--remove", "channel:f2")
	run(t, 0, "group", "rename", "launch", "go")
	if got := dataOf(t, 0, "channel", "file", "show", "f1"); !strings.Contains(got, `"groups":["go"]`) {
		t.Fatalf("channel show: %s", got)
	}
	run(t, 0, "group", "remove", "go")
	if st, _ := store.Load(); st.Posts["n1"] == nil || st.Channels["f1"] == nil {
		t.Fatal("removing a group removed its members")
	}
}

// Renaming a post, a channel or a credential renames it everywhere it is
// named: scheduled items, groups and channels.
func TestRenameReachesEveryReference(t *testing.T) {
	setupJobs(t)
	setCred(t, "tg", "MADE-UP", "telegram")
	run(t, 0, "channel", "telegram", "add", "tg", "--chat", "1", "--credential", "tg")
	run(t, 0, "group", "create", "g")
	run(t, 0, "group", "edit", "g", "--add", "n1,f1")
	id := addDue(t, "n1", "f1")
	run(t, 0, "post", "rename", "n1", "n2")
	run(t, 0, "channel", "file", "rename", "f1", "f9")
	run(t, out.ExitConflict, "channel", "file", "rename", "f9", "tg")
	run(t, out.ExitNotFound, "channel", "telegram", "rename", "f9", "x") // f9 is a file channel
	run(t, 0, "credential", "token", "rename", "tg", "tg2")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if it := st.Items[id]; it.Post != "n2" || it.Channel != "f9" {
		t.Fatalf("item %+v", it)
	}
	if g := st.Groups["g"]; !slices.Equal(g.Posts, []string{"n2"}) || !slices.Equal(g.Channels, []string{"f9"}) {
		t.Fatalf("group %+v", g)
	}
	if st.Channels["tg"].Credential != "credential:tg2" {
		t.Fatalf("channel %+v", st.Channels["tg"])
	}
	if _, err := vault.Get("tg"); err == nil {
		t.Fatal("the old credential name is still there")
	}
	// a credential a channel uses is not removed
	run(t, out.ExitConflict, "credential", "token", "remove", "tg2")
	run(t, 0, "channel", "telegram", "remove", "tg")
	run(t, 0, "credential", "token", "remove", "tg2")
	run(t, out.ExitNotFound, "credential", "token", "show", "tg2")
}

// A publish to several channels checks every one first: one that cannot
// take the post stops the command, and nothing is sent to the others.
func TestPublishChecksEveryChannelBeforeSending(t *testing.T) {
	outDir := setupJobs(t)
	setCred(t, "bs", "MADE-UP", "bluesky")
	run(t, 0, "channel", "bluesky", "add", "bs", "--credential", "bs")
	run(t, 0, "post", "create", "long", "--body", strings.Repeat("a", 301))
	env := runJSON(t, out.ExitUsage, "post", "publish", "long", "--to", "f1,bs")
	if e, _ := env["error"].(map[string]any); e["code"] != "POST_TOO_LONG" {
		t.Fatalf("error %v", e)
	}
	if ents, _ := os.ReadDir(outDir); len(ents) != 0 {
		t.Fatalf("sent to f1 before checking bs: %d files", len(ents))
	}
	if st, _ := store.Load(); len(st.Items) != 0 {
		t.Fatalf("items %v", st.Items)
	}
}

// config reads and changes kongkow's own settings: a value out of range is
// refused, and the setting output is the format when -o is not given.
func TestConfig(t *testing.T) {
	setupJobs(t)
	if got := dataOf(t, 0, "config", "get", "schedule.horizon-days"); !strings.Contains(got, `"value":"30"`) {
		t.Fatalf("get: %s", got)
	}
	run(t, out.ExitUsage, "config", "get", "nope")
	for _, v := range []string{"0", "367", "x"} {
		run(t, out.ExitUsage, "config", "set", "schedule.horizon-days", v)
	}
	run(t, 0, "config", "set", "schedule.horizon-days", "1")
	run(t, out.ExitUsage, "config", "set", "output", "yaml")
	run(t, 0, "config", "set", "output", "text")
	got := dataOf(t, 0, "config", "show")
	for _, want := range []string{`"key":"output","meaning"`, `"value":"text"`, `"value":"1"`, `"home":`} {
		if !strings.Contains(got, want) {
			t.Errorf("config show lacks %s: %s", want, got)
		}
	}
	// without -o and without KONGKOW_OUTPUT the setting decides
	resetOut()
	var buf strings.Builder
	out.P.W = &buf
	t.Setenv("KONGKOW_OUTPUT", "")
	if code := executeArgs([]string{"post", "list"}); code != 0 || strings.HasPrefix(buf.String(), "{") {
		t.Fatalf("exit %d: %q", code, buf.String())
	}
	// the safety setting needs --yes; turning it off is itself the last
	// entry, and after it nothing is audited
	run(t, out.ExitPolicy, "config", "set", "audit", "false")
	run(t, 0, "config", "set", "audit", "false", "--yes")
	before := dataOf(t, 0, "audit", "list", "--limit", "0")
	if !strings.Contains(before, `"command":"config set"`) || !strings.Contains(before, `"key":"audit"`) || !strings.Contains(before, `"value":"false"`) {
		t.Fatalf("turning the audit log off left no entry: %s", before)
	}
	run(t, 0, "post", "create", "quiet", "--body", "x")
	if after := dataOf(t, 0, "audit", "list", "--limit", "0"); after != before {
		t.Fatal("an entry was written with audit off")
	}
}

// audit check passes on a whole chain and stops at a changed entry; audit
// export writes the log as JSON lines to a new file, never over one.
func TestAuditCheckAndExport(t *testing.T) {
	setupJobs(t)
	run(t, 0, "post", "create", "a", "--body", "x")
	if got := dataOf(t, 0, "audit", "check"); !strings.Contains(got, `"ok":true`) {
		t.Fatalf("check: %s", got)
	}
	file := filepath.Join(t.TempDir(), "audit.jsonl")
	run(t, 0, "audit", "export", "--file", file)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"seq":1`) || !strings.Contains(lines[1], `"channel file add"`) {
		t.Fatalf("export: %q", b)
	}
	if fi, _ := os.Stat(file); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("export mode %v", fi.Mode())
	}
	run(t, out.ExitConflict, "audit", "export", "--file", file)
	run(t, out.ExitUsage, "audit", "export")

	store.Close()
	db, err := sql.Open("sqlite", store.Path(store.StoreFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM audit WHERE seq=2`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	env := runJSON(t, out.ExitError, "audit", "check")
	if e, _ := env["error"].(map[string]any); e["code"] != "STATE_CORRUPT" || !strings.Contains(e["message"].(string), "audit entry 2") {
		t.Fatalf("check of a changed log: %v", e)
	}
}

// test tests the channels named, those of a group, those a pattern
// matches, or every one; it exits 1 when one failed and lists each.
func TestTestPicksChannels(t *testing.T) {
	setupJobs(t)
	run(t, 0, "channel", "file", "add", "f2", "--dir", t.TempDir())
	run(t, 0, "channel", "file", "add", "bad", "--dir", unwritableDir(t))
	run(t, 0, "group", "create", "g")
	run(t, 0, "group", "edit", "g", "--add", "f2")
	count := func(want int, args ...string) {
		t.Helper()
		env := runJSON(t, want, append([]string{"test"}, args...)...)
		rows, _ := env["data"].(map[string]any)["results"].([]any)
		if len(rows) == 0 {
			t.Fatalf("%v: no rows", args)
		}
	}
	count(0, "f1")
	count(0, "@g")
	count(0, "f*")
	count(1)
	count(1, "bad", "f1")
	run(t, out.ExitNotFound, "test", "nope*")
	run(t, out.ExitNotFound, "test", "nope")
}

// version says the version, the output contract and the home folder;
// status says whether the scheduler runs and what is next.
func TestVersionAndStatus(t *testing.T) {
	home := setupJobs(t)
	if v, _ := runJSON(t, 0, "version")["data"].(map[string]any); v["contract"] != float64(2) || v["home"] != filepath.Dir(home) {
		t.Fatalf("version: %v", v)
	}
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", "2031-01-01 09:00")
	got := dataOf(t, 0, "status")
	if !strings.Contains(got, `"running":false`) || !strings.Contains(got, `"channel":"f1"`) {
		t.Fatalf("status: %s", got)
	}
}

// Issue #49: a credential rename changes the vault and the channels that
// name it in one write step, so a scheduler round never reads a channel
// that names a credential the vault no longer has.
func TestCredentialRenameIsOneWriteStep(t *testing.T) {
	setupJobs(t)
	setCred(t, "tg", "MADE-UP", "telegram")
	run(t, 0, "channel", "telegram", "add", "tg", "--chat", "1", "--credential", "tg")
	run(t, 0, "config", "set", "audit", "false", "--yes") // the audit entry is a step of its own
	before := generation(t)
	run(t, 0, "credential", "token", "rename", "tg", "tg2")
	after := generation(t)
	if after-before != 1 {
		t.Fatalf("the rename took %d write steps, want 1", after-before)
	}
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Channels["tg"].Credential != "credential:tg2" {
		t.Fatalf("channel %+v", st.Channels["tg"])
	}
	if _, err := vault.Get("tg2"); err != nil {
		t.Fatalf("the new name: %v", err)
	}
}

// generation is how many write steps the store has taken.
func generation(t *testing.T) uint64 {
	t.Helper()
	d, err := store.DB(false)
	if err != nil {
		t.Fatal(err)
	}
	n, err := d.Generation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}
