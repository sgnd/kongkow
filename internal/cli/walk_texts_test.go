package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// The texts and checks a newcomer's walk through the CLI found wrong.

// flat is text with every run of spaces and line breaks made one space, so
// a check does not depend on where a line wraps.
func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

// usage is the help of flag on the command at path.
func usage(t *testing.T, flag string, path ...string) string {
	t.Helper()
	c, _, err := newRoot().Find(path)
	if err != nil {
		t.Fatal(err)
	}
	f := c.Flags().Lookup(flag)
	if f == nil {
		t.Fatalf("%v has no --%s", path, flag)
	}
	return f.Usage
}

// longHelp is the long help of the command at path.
func longHelp(t *testing.T, path ...string) string {
	t.Helper()
	c, _, err := newRoot().Find(path)
	if err != nil {
		t.Fatal(err)
	}
	return flat(c.Long)
}

// errMessage is the message of the error in a JSON envelope.
func errMessage(env map[string]any) string {
	e, _ := env["error"].(map[string]any)
	m, _ := e["message"].(string)
	return m
}

// firstRow is the first result row of post publish.
func firstRow(t *testing.T, env map[string]any) map[string]any {
	t.Helper()
	data, _ := env["data"].(map[string]any)
	rows, _ := data["results"].([]any)
	if len(rows) == 0 {
		t.Fatalf("no result row: %v", env)
	}
	row, _ := rows[0].(map[string]any)
	return row
}

// config show writes every setting's meaning whole: it is Kongkow's own
// text, not a value to quote and cut.
func TestConfigShowKeepsMeaningsWhole(t *testing.T) {
	setupJobs(t)
	code, text := runAll(t, "config", "show", "-o", "text")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, text)
	}
	for _, s := range settings {
		if !strings.Contains(flat(text), flat(string(s.meaning))) {
			t.Errorf("config show cuts the meaning of %s: %s", s.key, text)
		}
	}
}

// --media says which files it takes, that a network may take fewer, and
// what a folder channel does with them.
func TestMediaHelpSaysWhatItTakes(t *testing.T) {
	for _, path := range [][]string{{"post", "create"}, {"post", "edit"}} {
		u := usage(t, "media", path...)
		if !strings.Contains(u, "be a JPEG, PNG, GIF or WebP image") || !strings.Contains(u, "A network may take fewer types") || !strings.Contains(u, "a folder channel lists the paths") {
			t.Errorf("%v --media help: %s", path, u)
		}
	}
}

// A post with no title, no text but spaces and no image is refused, at
// create and when an edit would leave it so.
func TestAnEmptyPostIsRefused(t *testing.T) {
	setupJobs(t)
	for _, args := range [][]string{
		{"post", "create", "e1"},
		{"post", "create", "e2", "--body", ""},
		{"post", "create", "e3", "--body", " \n\t", "--title", " "},
		{"post", "create", "e4", "--tags", "a,b"},
	} {
		if m := errMessage(runJSON(t, out.ExitUsage, args...)); !strings.Contains(m, "needs a --title") {
			t.Errorf("%v: %s", args, m)
		}
	}
	if m := errMessage(runJSON(t, out.ExitUsage, "post", "edit", "n1", "--body", "")); !strings.Contains(m, "empty") {
		t.Errorf("edit to empty: %s", m)
	}
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Posts) != 1 || st.Posts["n1"].Body != "hi" {
		t.Fatalf("posts %v", st.Posts)
	}
	run(t, 0, "post", "create", "t1", "--title", "Only a title")
	run(t, 0, "post", "edit", "t1", "--tags", "x")
}

// A person's dry run to a protected channel passes without --yes, sends
// nothing and says that the send needs it; an AI agent is refused as
// before, with --yes or not.
func TestAPersonsDryRunToAProtectedChannel(t *testing.T) {
	setupJobs(t)
	dir := t.TempDir()
	run(t, 0, "channel", "file", "add", "safe", "--dir", dir, "--protected")
	later := time.Now().Add(time.Hour).Format(time.RFC3339)
	for _, args := range [][]string{
		{"post", "publish", "n1", "--to", "safe", "--dry-run"},
		{"post", "publish", "n1", "--to", "safe", "--at", later, "--dry-run"},
	} {
		env := runJSON(t, 0, args...)
		meta, _ := env["meta"].(map[string]any)
		blocked, _ := meta["would_be_blocked"].(map[string]any)
		need, _ := meta["would_need"].([]any)
		if blocked["code"] != "PROTECTED_CHANNEL" || len(need) != 1 || need[0] != "--yes" {
			t.Errorf("%v: meta %v", args, meta)
		}
		if row := firstRow(t, env); row["status"] != "would_publish" && row["status"] != "would_schedule" {
			t.Errorf("%v: row %v", args, row)
		}
	}
	env := runJSON(t, 0, "post", "publish", "n1", "--to", "safe", "--dry-run", "--yes")
	if meta, _ := env["meta"].(map[string]any); meta["would_need"] != nil || meta["would_be_blocked"] != nil {
		t.Errorf("a dry run with --yes: %v", meta)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("a dry run wrote %d files", len(ents))
	}
	if st, _ := store.Load(); len(st.Items) != 0 {
		t.Fatalf("a dry run kept items: %v", st.Items)
	}
	// without --dry-run a person still needs --yes
	if e, _ := runJSON(t, out.ExitPolicy, "post", "publish", "n1", "--to", "safe")["error"].(map[string]any); e["code"] != "PROTECTED_CHANNEL" {
		t.Errorf("a send without --yes: %v", e)
	}
	asAgent(t, os.Getenv("KONGKOW_HOME"))
	needsPersonRun(t, "post", "publish", "n1", "--to", "safe", "--dry-run")
	needsPersonRun(t, "post", "publish", "n1", "--to", "safe", "--dry-run", "--yes")
	needsPersonRun(t, "post", "publish", "n1", "--to", "safe", "--at", later, "--dry-run")
}

// Changing a folder channel's --dir needs a person's yes, by design; the
// help and the refusal say why.
func TestChangingWherePostsGoSaysWhyItNeedsYes(t *testing.T) {
	setupJobs(t)
	const why = "where every later post goes"
	if h := longHelp(t, "channel", "file", "edit"); !strings.Contains(h, why) || !strings.Contains(h, "--dir") {
		t.Errorf("help: %s", h)
	}
	if m := errMessage(runJSON(t, out.ExitPolicy, "channel", "file", "edit", "f1", "--dir", t.TempDir())); !strings.Contains(m, why) {
		t.Errorf("refusal: %s", m)
	}
}

// A quoted ~ in --dir is the home folder, as a shell makes it, not a
// folder named ~ in the working folder.
func TestATildeDirIsTheHomeFolder(t *testing.T) {
	setupJobs(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(t.TempDir())
	run(t, 0, "channel", "file", "add", "t1", "--dir", "~/kongkow-out")
	run(t, 0, "channel", "file", "add", "t2", "--dir", "~")
	run(t, 0, "channel", "file", "edit", "f1", "--dir", "~/moved", "--yes")
	st, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"t1": filepath.Join(home, "kongkow-out"), "t2": home, "f1": filepath.Join(home, "moved")} {
		if got := st.Channels[name].Dir; got != want {
			t.Errorf("%s: dir %s, want %s", name, got, want)
		}
	}
	if _, err := os.Stat("~"); err == nil {
		t.Error("a folder named ~ was made")
	}
}

// Publishing a post again to a channel it went to says so.
func TestPublishingTwiceWarns(t *testing.T) {
	setupJobs(t)
	if row := firstRow(t, runJSON(t, 0, "post", "publish", "n1", "--to", "f1")); row["warning"] != nil {
		t.Errorf("the first send warns: %v", row)
	}
	row := firstRow(t, runJSON(t, 0, "post", "publish", "n1", "--to", "f1"))
	if w, _ := row["warning"].(string); row["status"] != "done" || w != sentTwice {
		t.Errorf("the second send: %v", row)
	}
}

// schedule show writes times in local time, as schedule list does, and
// leaves out held_by when this computer holds the item; JSON keeps both.
func TestScheduleShowTextIsLocal(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("east", 7*3600)
	t.Cleanup(func() { time.Local = old })
	setupJobs(t)
	id := addDue(t, "n1", "f1")
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := store.Update(func(s *store.State) error { s.Items[id].At = at; return nil }); err != nil {
		t.Fatal(err)
	}
	code, text := runAll(t, "schedule", "show", id, "-o", "text")
	if code != 0 || !strings.Contains(text, "at: 2030-01-02T10:04:05+07:00") || strings.Contains(text, "held_by") {
		t.Errorf("exit %d: %s", code, text)
	}
	if list := textOf(itemListResult{Items: []*store.Item{{ID: id, Post: "n1", Channel: "f1", At: at, Status: store.Pending}}}); !strings.Contains(list, "2030-01-02 10:04") {
		t.Errorf("list: %s", list)
	}
	if got := dataOf(t, 0, "schedule", "show", id); !strings.Contains(got, `"held_by":"local"`) || !strings.Contains(got, `"at":"2030-01-02T03:04:05Z"`) {
		t.Errorf("json: %s", got)
	}
}

// audit check counts entries, not "entrys".
func TestAuditCheckCountsEntries(t *testing.T) {
	for n, want := range map[int]string{0: "0 entries", 1: "1 entry", 45: "45 entries"} {
		if got := textOf(auditCheckResult{Entries: n, OK: true}); !strings.Contains(got, "of "+want+" is whole") {
			t.Errorf("%d: %s", n, got)
		}
	}
}

// --every says the shortest wait the scheduler takes.
func TestEveryHelpSaysItsFloor(t *testing.T) {
	if u := usage(t, "every", "schedule", "start"); !strings.Contains(u, "at least "+minEvery.String()) {
		t.Errorf("--every help: %s", u)
	}
}

// post edit with no field to change is a usage error, not "changed".
func TestPostEditWithNothingToChange(t *testing.T) {
	setupJobs(t)
	if m := errMessage(runJSON(t, out.ExitUsage, "post", "edit", "n1")); !strings.Contains(m, "nothing to change") {
		t.Errorf("edit: %s", m)
	}
	run(t, 0, "post", "edit", "n1", "--tags", "a")
}

// A bookmark's --url is a link: it has a scheme and a host.
func TestABookmarkNeedsALink(t *testing.T) {
	setupJobs(t)
	for _, bad := range []string{"not a url", "example.com", "https://", "/a/path", "javascript://x", "file://host/etc", "ftp://example.com"} {
		if m := errMessage(runJSON(t, out.ExitUsage, "bookmark", "add", "b", "--url", bad)); !strings.Contains(m, "is not a web link") {
			t.Errorf("%q: %s", bad, m)
		}
	}
	run(t, 0, "bookmark", "add", "b", "--url", "https://example.com/a")
	run(t, out.ExitUsage, "bookmark", "edit", "b", "--url", "nope")
	run(t, 0, "bookmark", "edit", "b", "--url", "http://example.org")
}

// An empty list names the command that adds one of what it lists.
func TestEmptyListsNameTheirOwnAdd(t *testing.T) {
	setupJobs(t)
	code, text := runAll(t, "channel", "bluesky", "list", "-o", "text")
	if code != 0 || !strings.Contains(text, "No bluesky channels yet") || !strings.Contains(text, "`kongkow channel bluesky add NAME`") {
		t.Errorf("exit %d: %s", code, text)
	}
	if got := textOf(channelListResult{}); !strings.Contains(got, "kongkow channel PROVIDER add NAME") {
		t.Errorf("every channel: %s", got)
	}
	for kind, want := range map[string]string{
		"password": "`kongkow credential password add NAME --user HANDLE`",
		"token":    "`kongkow credential token add NAME --provider telegram`",
		"":         "No credentials yet",
	} {
		if got := textOf(credentialListResult{kind: kind}); !strings.Contains(got, want) {
			t.Errorf("%q: %s", kind, got)
		}
	}
}

// channel remove prints action and name, as every other remove does.
func TestChannelRemoveTextHasTheUsualShape(t *testing.T) {
	setupJobs(t)
	code, text := runAll(t, "channel", "file", "remove", "f1", "-o", "text")
	if code != 0 || !strings.Contains(text, "action: removed\n") || !strings.Contains(text, "name: f1\n") {
		t.Errorf("exit %d: %s", code, text)
	}
}

// The help of post publish names what a dry run does besides sending
// nothing.
func TestDryRunHelpNamesItsCalls(t *testing.T) {
	h := longHelp(t, "post", "publish")
	for _, want := range []string{"A Bluesky test logs in", "is not refreshed in a dry run", "needs no --yes"} {
		if !strings.Contains(h, want) {
			t.Errorf("post publish help lacks %q", want)
		}
	}
}

// A failed row of post publish shows a long failure whole, on marked rows,
// not cut in the middle; a short one stays on the row's line.
func TestAFailedRowShowsItsErrorWhole(t *testing.T) {
	long := "mastodon: Get https://mastodon.example/api/v1/accounts/verify_credentials: dial tcp 127.0.0.1:443: connect: connection refused"
	text := textOf(publishResult{Post: "hello", Results: []publishRow{
		{Channel: "masto", Provider: store.Mastodon, Status: "failed", Error: long},
		{Channel: "out", Provider: store.File, Status: "failed", Error: "boom"},
	}})
	if whole := strings.ReplaceAll(text, "\n  | ", ""); !strings.Contains(whole, long) || strings.Contains(text, "characters)") {
		t.Errorf("the long error is cut: %s", text)
	}
	if !strings.Contains(text, "hello → out  failed  boom\n") {
		t.Errorf("the short error: %s", text)
	}
}

// The README shows the escapes as text output writes them, and says that
// they keep a copied line harmless.
func TestReadmeExplainsTheEscapes(t *testing.T) {
	readme := flat(repoFile(t, "README.md"))
	for _, want := range []string{
		"`Hello!` shows as `" + string(out.Quote("Hello!")) + "`",
		"`" + strings.Trim(string(out.Quote("!")), `"`) + "`",
		"`" + strings.Trim(string(out.Quote("$")), `"`) + "`",
		"`" + strings.Trim(string(out.Quote("`")), `"`) + "`",
		"expands nothing from the shell's history",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md does not say %q", want)
		}
	}
}

// README "Uninstall" names every file that stays in the data folder.
func TestReadmeUninstallNamesWhatStays(t *testing.T) {
	_, rest, ok := strings.Cut(repoFile(t, "README.md"), "\n## Uninstall\n")
	if !ok {
		t.Fatal("no \"## Uninstall\" section")
	}
	section, _, _ := strings.Cut(rest, "\n## ")
	for _, f := range []string{"~/.kongkow", store.StoreFile, "store.key", ".store.lock", store.SchedulerLock, ".scheduler.live", lastRoundFile, stopFile} {
		if !strings.Contains(section, "`"+f+"`") {
			t.Errorf("README.md \"Uninstall\" does not name %s", f)
		}
	}
}

// The help of post publish says what --resume does not take, and that a
// LinkedIn post sent again uploads its images again.
func TestPublishHelpNamesTheStoppedChainAndTheUploads(t *testing.T) {
	help := longHelp(t, "post", "publish")
	for _, want := range []string{
		"It does not take a chain whose Kongkow was stopped in the middle of a send",
		"Images uploaded before LinkedIn refused a post are uploaded again",
		"In those 24 hours a single post changed since that send goes out only with a person's --yes",
		"before a new chain, no earlier send is checked",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("post publish --help does not say %q", want)
		}
	}
}
