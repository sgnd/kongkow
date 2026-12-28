package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
	"github.com/sgnd/kongkow/internal/vault"
)

// specTree is the tree of docs/design/command-structure-v1.md, sections 2
// and 5, every command written out.
func specTree() []string {
	tree := []string{
		"list", "test", "config get", "config set", "config show", "config vault keychain", "config vault passphrase",
		"update", "version", "schema", "status", "export", "import", "doctor",
		"comments", // docs/design/comments.md
		"credential list",
		"agent skill install", "agent skill uninstall", "agent mcp start", "agent mcp stop",
		"audit list", "audit check", "audit export",
	}
	for _, p := range []string{"telegram", "mastodon", "bluesky", "threads", "linkedin", "facebook", "instagram", "file"} {
		for _, v := range []string{"add", "list", "show", "test", "edit", "rename", "remove", "info"} {
			if p == "file" && v == "info" {
				continue // a folder has no account to describe
			}
			tree = append(tree, "channel "+p+" "+v)
		}
	}
	// docs/design/read-feed.md: a provider with a home timeline
	// and docs/design/facebook-page-channel.md: a Page's feed
	// and docs/design/instagram-channel.md: an account's own media
	tree = append(tree, "channel mastodon feed", "channel bluesky feed", "channel facebook feed", "channel instagram feed")
	// docs/design/direct-messages.md: a provider with direct messages
	tree = append(tree, "channel mastodon messages", "channel bluesky messages", "channel mastodon reply", "channel bluesky reply",
		"channel facebook messages", "channel facebook reply", "channel instagram messages", "channel instagram reply")
	for noun, verbs := range map[string][]string{
		"post":                {"create", "edit", "list", "show", "rename", "remove", "publish"},
		"schedule":            {"list", "show", "edit", "remove", "retry", "start", "stop"},
		"credential token":    {"add", "edit", "list", "show", "rename", "remove"},
		"credential password": {"add", "edit", "list", "show", "rename", "remove"},
		"group":               {"create", "edit", "list", "show", "rename", "remove"},
		"bookmark":            {"add", "edit", "list", "show", "rename", "remove"},
		// docs/design/posts-from-feed.md
		"source": {"add", "list", "show", "pull", "remove"},
	} {
		for _, v := range verbs {
			tree = append(tree, noun+" "+v)
		}
	}
	slices.Sort(tree)
	return tree
}

// notBuilt are the commands of the spec that v0.4.0 does not ship, each
// with the step it waits for. The spec leaves out the two of agent mcp
// itself; the others are written down in docs/plan.md.
var notBuilt = map[string]string{
	"agent mcp start":         "the roadmap step Agents over MCP",
	"agent mcp stop":          "the roadmap step Agents over MCP",
	"update":                  "the release signing key that install.sh checks",
	"config vault keychain":   "an OS keychain kongkow can reach without cgo",
	"config vault passphrase": "the roadmap step Vault: a key kongkow generates",
	"export":                  "the roadmap step Vault: a key kongkow generates",
	"import":                  "the roadmap step Vault: a key kongkow generates",
}

// The tree is the spec's: no command the spec does not list, and every
// command it lists but those not built in this release.
func TestTheTreeIsTheSpec(t *testing.T) {
	var want []string
	for _, c := range specTree() {
		if notBuilt[c] == "" {
			want = append(want, c)
		}
	}
	sameSet(t, "the spec", commandSet(), want)
	for c := range notBuilt {
		if !slices.Contains(specTree(), c) {
			t.Errorf("%s is not in the spec", c)
		}
	}
}

// schema lists every command of the tree, each with its flags, and every
// error code with its exit code. A word that is no command, a removed one
// included, is a usage error at every level.
func TestSchemaListsTheTree(t *testing.T) {
	var walked []string
	for _, c := range allCommands(newRoot()) {
		if !c.HasSubCommands() {
			walked = append(walked, strings.Join(strings.Fields(c.CommandPath())[1:], " "))
		}
	}
	sameSet(t, "schema", commandSet(), walked)

	freshCLI(t)
	for _, args := range [][]string{{"dest", "list"}, {"post", "draft", "x"}, {"secret", "set", "x"}, {"guide"}, {"channel", "telegram", "bogus"}, {"credential", "key", "add", "x"}} {
		env := runJSON(t, out.ExitUsage, args...)
		if e, _ := env["error"].(map[string]any); e["code"] != "USAGE" || strings.Contains(fmt.Sprint(e["hint"]), args[0]+" ") {
			t.Errorf("%v: want a plain USAGE error, got %v", args, e)
		}
	}
	env := runJSON(t, 0, "schema")
	b, _ := json.Marshal(env["data"])
	for _, want := range []string{`"path":"channel telegram add"`, `"name":"chat"`, `"code":"NEEDS_PERSON","exit":6`, `"contract":2`, `"agent":"refused"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("schema lacks %s", want)
		}
	}
}

// errCall finds the error codes the source gives: out.Errf(out.ExitX, "CODE".
var errCall = regexp.MustCompile(`Errf\(\s*out\.(Exit\w+),\s*"([A-Z_]+)"|Errf\((Exit\w+),\s*"([A-Z_]+)"`)

var exitOf = map[string]int{
	"ExitError": out.ExitError, "ExitUsage": out.ExitUsage, "ExitNotFound": out.ExitNotFound, "ExitConnect": out.ExitConnect,
	"ExitRemote": out.ExitRemote, "ExitPolicy": out.ExitPolicy, "ExitTimeout": out.ExitTimeout, "ExitConflict": out.ExitConflict,
}

// Every error code in the source is in schema, with the exit code it gives.
func TestSchemaHasEveryErrorCode(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "*", "*.go"))
	found := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || strings.Contains(f, "testdata") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range errCall.FindAllStringSubmatch(string(b), -1) {
			exit, code := m[1]+m[3], m[2]+m[4]
			found++
			if got, ok := errorCodes[code]; !ok || got != exitOf[exit] {
				t.Errorf("%s: %s exits %s, schema says %d (listed %v)", f, code, exit, got, ok)
			}
		}
	}
	if found < 30 {
		t.Fatalf("found %d error codes in the source; the pattern does not read it", found)
	}
}

// oldNames are the names of contract 1 and v0.3.0 that v0.4.0 removed: no
// command, flag, output field or error code holds one.
var oldNames = []string{"dest", "dests", "secret", "secrets", "collection", "collections", "guide", "job", "jobs", "target", "secret_ref", "kind_of", "reveal", "secret-ref", "draft", "compose", "queue", "cancel"}

// No command, flag or error code of the tree has an old name, and no output
// of the main commands holds an old field name.
func TestNoOldNames(t *testing.T) {
	sc := schemaOf(newRoot())
	for _, c := range sc.Commands {
		for _, w := range strings.Fields(c.Path) {
			if slices.Contains(oldNames, w) {
				t.Errorf("command %q has an old name", c.Path)
			}
		}
		for _, f := range c.Flags {
			if slices.Contains(oldNames, f.Name) || f.Name == "kind" {
				t.Errorf("%s has the old flag --%s", c.Path, f.Name)
			}
			if f.Name == "value" || f.Name == "token" || f.Name == "password" {
				t.Errorf("%s --%s would put a credential in a process argument", c.Path, f.Name)
			}
			if strings.Contains(f.Usage, "secret:") || strings.Contains(f.Usage, "destination") {
				t.Errorf("%s --%s help says %q", c.Path, f.Name, f.Usage)
			}
		}
	}
	for _, f := range sc.GlobalFlags {
		if slices.Contains(oldNames, f.Name) {
			t.Errorf("the old global flag --%s", f.Name)
		}
	}
	for _, e := range sc.Errors {
		for _, w := range strings.Split(e.Code, "_") {
			if slices.Contains([]string{"DEST", "SECRET", "COLLECTION", "JOB", "GUIDE", "TARGET", "REVEAL"}, w) {
				t.Errorf("error code %s has an old name", e.Code)
			}
		}
	}
	// every field of the output of the main commands
	setupJobs(t)
	setCred(t, "tg", "MADE-UP", "telegram")
	run(t, 0, "channel", "telegram", "add", "tg", "--chat", "1", "--credential", "tg")
	run(t, 0, "group", "create", "g", "--title", "G")
	run(t, 0, "group", "edit", "g", "--add", "n1,f1")
	run(t, 0, "bookmark", "add", "b", "--url", "https://example.com")
	run(t, 0, "post", "publish", "n1", "--to", "@g")
	run(t, 0, "post", "publish", "n1", "--to", "f1", "--at", "2031-01-01 09:00")
	keys := map[string]bool{}
	for _, args := range [][]string{
		{"list"}, {"channel", "file", "list"}, {"channel", "file", "show", "f1"}, {"channel", "telegram", "show", "tg"},
		{"post", "list"}, {"post", "show", "n1"}, {"schedule", "list"}, {"status"}, {"credential", "list"},
		{"credential", "token", "show", "tg"}, {"group", "show", "g"}, {"group", "list"}, {"bookmark", "list"},
		{"config", "show"}, {"version"}, {"doctor", "--offline"}, {"audit", "list"}, {"post", "publish", "n1", "--to", "f1", "--dry-run"},
	} {
		collectKeys(runJSON(t, 0, args...)["data"], keys)
	}
	for k := range keys {
		if slices.Contains(oldNames, k) {
			t.Errorf("an output field is named %q", k)
		}
	}
	if keys["kind"] && !keys["provider"] {
		t.Error("kind is a field without provider: the old meaning")
	}
}

func collectKeys(v any, keys map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if k == "record" {
				continue // an audit entry is history, written by any version
			}
			keys[k] = true
			collectKeys(x, keys)
		}
	case []any:
		for _, x := range v {
			collectKeys(x, keys)
		}
	}
}

// personTable is section 6 of the spec: who may run each command path.
// P is any provider, KIND any kind of credential.
var personTable = []struct{ pattern, rule string }{
	{`^(list|test|status|comments|doctor|version|schema|config get|config show|audit list|audit check|credential list)$`, agentAllowed},
	{`^channel \w+ (list|show|info|feed|messages|test)$`, agentAllowed},
	{`^channel \w+ reply$`, agentDepends}, // a protected channel, or --comment --resume: refused
	{`^credential \w+ (list|show)$`, agentAllowed},
	{`^post (create|edit|list|show|rename|remove)$`, agentAllowed},
	{`^(group|bookmark) \w+$`, agentAllowed},
	{`^post publish$`, agentDepends},           // a protected channel: refused
	{`^schedule (edit|remove)$`, agentDepends}, // a protected channel: refused
	{`^schedule retry$`, agentDepends},         // a protected channel, or an item failed at the cap: refused
	{`^schedule (list|show|start|stop)$`, agentAllowed},
	{`^channel (telegram|mastodon|bluesky|threads|linkedin|facebook|instagram) add$`, agentRefused},
	{`^channel file add$`, agentAllowed},
	{`^channel \w+ edit$`, agentDepends}, // where it sends, the credential, --protected: refused
	{`^channel \w+ (rename|remove)$`, agentRefused},
	{`^credential \w+ (add|edit|rename|remove)$`, agentRefused},
	{`^config set$`, agentDepends}, // a safety setting: refused
	{`^(export|import|audit export|update)$`, agentRefused},
	{`^agent skill (install|uninstall)$`, agentDepends}, // home-wide: refused
	{`^agent mcp (start|stop)$`, agentAllowed},
	{`^source add$`, agentDepends}, // a protected channel in --to: refused
	{`^source (list|show|pull|remove)$`, agentAllowed},
}

// Every command path has a row of the table, and has the rule of its row.
func TestEveryCommandHasItsPersonRule(t *testing.T) {
	root := newRoot()
	for _, c := range allCommands(root) {
		if c.HasSubCommands() {
			continue
		}
		path := strings.Join(strings.Fields(c.CommandPath())[1:], " ")
		rule := ""
		for _, row := range personTable {
			if regexp.MustCompile(row.pattern).MatchString(path) {
				rule = row.rule
				break
			}
		}
		if rule == "" {
			t.Errorf("%s has no row in the person-only table", path)
			continue
		}
		if got := ruleOf(c); got != rule {
			t.Errorf("%s: rule %s, the table says %s", path, got, rule)
		}
	}
}

// needsPerson checks that an AI agent's run of args stopped with
// NEEDS_PERSON, exit 6, and a hint that names a command and no flag.
func needsPersonRun(t *testing.T, args ...string) {
	t.Helper()
	env := runJSON(t, out.ExitPolicy, args...)
	e, _ := env["error"].(map[string]any)
	if e["code"] != "NEEDS_PERSON" || !strings.Contains(e["hint"].(string), "`kongkow ") {
		t.Fatalf("%v: want NEEDS_PERSON with a command, got %v", args, env["error"])
	}
	if meta, _ := env["meta"].(map[string]any); meta["would_need"] != nil {
		t.Fatalf("%v: a flag must not let it through: %v", args, meta)
	}
}

// An AI agent's run of a refused command stops with NEEDS_PERSON before it
// does anything, --yes or not; and the cases that depend refuse it where
// the table says.
func TestAnAgentIsRefusedWhereTheTableSays(t *testing.T) {
	usual := filepath.Join(t.TempDir(), ".kongkow")
	t.Setenv("KONGKOW_HOME", usual)
	store.Close()
	t.Cleanup(store.Close)
	dir := t.TempDir()
	setCred(t, "tg", "MADE-UP", "telegram")
	run(t, 0, "channel", "telegram", "add", "tg", "--chat", "1", "--credential", "tg")
	run(t, 0, "channel", "file", "add", "f", "--dir", dir)
	run(t, 0, "channel", "file", "add", "safe", "--dir", dir, "--protected")
	run(t, 0, "post", "create", "p", "--body", "hi")
	safeItem := runJSON(t, 0, "post", "publish", "p", "--to", "safe", "--at", "2031-01-01 09:00", "--yes")["data"].(map[string]any)["results"].([]any)[0].(map[string]any)["id"].(string)
	before, err := os.ReadFile(store.DBPath())
	if err != nil {
		t.Fatal(err)
	}

	asAgent(t, usual)
	old := readValue
	readValue = func() (string, error) { return "MADE-UP-BY-AGENT", nil }
	t.Cleanup(func() { readValue = old })
	for _, args := range [][]string{
		{"channel", "telegram", "add", "x", "--chat", "2", "--credential", "tg"},
		{"channel", "mastodon", "add", "x", "--server", "https://a.example", "--credential", "tg"},
		{"channel", "bluesky", "add", "x", "--credential", "tg"},
		{"channel", "file", "rename", "f", "g"},
		{"channel", "file", "remove", "f"},
		{"channel", "telegram", "remove", "tg", "--yes"},
		{"credential", "token", "add", "x", "--provider", "telegram"},
		{"credential", "token", "edit", "tg"},
		{"credential", "token", "rename", "tg", "t2"},
		{"credential", "token", "remove", "tg", "--yes"},
		{"credential", "password", "add", "x", "--user", "me"},
		{"audit", "export", "--file", filepath.Join(dir, "audit.jsonl")},
		// the cases that depend
		{"channel", "telegram", "edit", "tg", "--chat", "3", "--yes"},
		{"channel", "telegram", "edit", "tg", "--credential", "tg"},
		{"channel", "file", "edit", "f", "--dir", dir},
		{"channel", "file", "edit", "f", "--protected"},
		{"channel", "file", "edit", "safe", "--notes", "x", "--yes"},
		{"post", "publish", "p", "--to", "safe", "--yes"},
		{"post", "publish", "p", "--to", "f,safe", "--at", "2031-01-01 09:00"},
		{"schedule", "edit", safeItem, "--at", "2031-02-01 09:00", "--yes"},
		{"schedule", "remove", safeItem, "--yes"},
		{"config", "set", "audit", "false", "--yes"},
		{"agent", "skill", "install"},
		{"agent", "skill", "uninstall", "--agent", "codex"},
	} {
		needsPersonRun(t, args...)
	}
	if after, _ := os.ReadFile(store.DBPath()); string(after) != string(before) {
		t.Fatal("a refused command changed the store")
	}
	if list, _ := vault.List(); len(list) != 1 {
		t.Fatalf("credentials %+v", list)
	}

	// what an agent may do
	run(t, 0, "channel", "file", "edit", "f", "--notes", "by an agent", "--slots", "09:00")
	run(t, 0, "channel", "file", "add", "g", "--dir", dir)
	run(t, 0, "post", "publish", "p", "--to", "f", "--dry-run")
	run(t, 0, "config", "set", "output", "json")
	run(t, 0, "agent", "skill", "install", "--dry-run")
}

// A person changes where a channel sends, its credential or its protection
// only with --yes; a protected channel needs --yes for anything.
func TestAPersonConfirmsWhatTheTableSays(t *testing.T) {
	setupJobs(t)
	dir := t.TempDir()
	run(t, 0, "channel", "file", "add", "safe", "--dir", dir, "--protected")
	for _, c := range []struct {
		code string
		args []string
	}{
		{"PROTECTED_CHANNEL", []string{"channel", "file", "edit", "safe", "--notes", "x"}},
		{"PROTECTED_CHANNEL", []string{"post", "publish", "n1", "--to", "safe"}},
		{"SAFETY_SETTING", []string{"config", "set", "audit", "false"}},
		{"CONFIRM_REQUIRED", []string{"channel", "file", "edit", "f1", "--dir", dir}},
		{"PROTECTED_CHANNEL", []string{"channel", "file", "rename", "safe", "s2"}},
		{"PROTECTED_CHANNEL", []string{"channel", "file", "remove", "s2"}},
		{"CONFIRM_REQUIRED", []string{"channel", "file", "edit", "f1", "--protected"}},
	} {
		env := runJSON(t, out.ExitPolicy, c.args...)
		if e, _ := env["error"].(map[string]any); e["code"] != c.code {
			t.Errorf("%v: want %s, got %v", c.args, c.code, env["error"])
		}
		run(t, 0, append(c.args, "--yes")...)
	}
}
