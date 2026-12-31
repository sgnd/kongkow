package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/store"
)

// helpOf is what `kongkow ARGS --help` prints.
func helpOf(t *testing.T, args ...string) string {
	t.Helper()
	t.Cleanup(resetOut)
	var b bytes.Buffer
	root := newRoot()
	root.SetOut(&b)
	root.SetArgs(append(slices.Clone(args), "--help"))
	if err := root.Execute(); err != nil {
		t.Fatalf("%v --help: %v", args, err)
	}
	return b.String()
}

// shellWords splits an example line as a shell does: at spaces outside
// single quotes, up to a comment.
func shellWords(line string) []string {
	var words []string
	var word strings.Builder
	open, quoted := false, false
	for _, r := range line {
		switch {
		case r == '\'':
			quoted, open = !quoted, true
		case r == '#' && !open:
			return words
		case r == ' ' && !quoted:
			if open {
				words = append(words, word.String())
				word.Reset()
				open = false
			}
		default:
			word.WriteRune(r)
			open = true
		}
	}
	if open {
		words = append(words, word.String())
	}
	return words
}

// checkExample reads line as kongkow would, up to running it: the command
// is there, takes these flags and this number of arguments. It gives the
// path of the command.
func checkExample(t *testing.T, line string) string {
	t.Helper()
	t.Cleanup(resetOut)
	words := shellWords(line)
	if len(words) < 2 || words[0] != "kongkow" {
		t.Errorf("%q is no kongkow command", line)
		return ""
	}
	c, rest, err := newRoot().Find(words[1:])
	if err != nil {
		t.Errorf("%q: %v", line, err)
		return ""
	}
	if c.HasSubCommands() {
		t.Errorf("%q names a group, not a command", line)
	}
	if err := c.ParseFlags(rest); err != nil {
		t.Errorf("%q: %v", line, err)
	} else if err := c.ValidateArgs(c.Flags().Args()); err != nil {
		t.Errorf("%q: %v", line, err)
	}
	return strings.TrimPrefix(c.CommandPath(), "kongkow ")
}

// The root help starts with the first commands, before the list of every
// command, and each of them can be run as written.
func TestRootHelpHasAStartBlock(t *testing.T) {
	help := helpOf(t)
	start, usage := strings.Index(help, "Start here"), strings.Index(help, "Usage:")
	if start < 0 || usage < start {
		t.Fatalf("no Start block before the usage: %s", help)
	}
	lines := 0
	for _, line := range strings.Split(startBlock, "\n") {
		if strings.HasPrefix(line, "  kongkow ") {
			checkExample(t, line)
			lines++
		}
	}
	if lines < 3 {
		t.Errorf("%d commands in the Start block", lines)
	}
}

// Every example is in the help of its command, and each line of it can be
// run as written; the last one is for that command. Every channel add,
// credential add and the main commands have one.
func TestExamplesCanBeRunAsWritten(t *testing.T) {
	paths := commandSet()
	for path, example := range examples {
		if !slices.Contains(paths, path) {
			t.Errorf("an example for %q, which is no command", path)
			continue
		}
		if !strings.Contains(helpOf(t, strings.Fields(path)...), "Examples:\n"+example) {
			t.Errorf("the help of %s lacks its examples", path)
		}
		last := ""
		for _, line := range strings.Split(example, "\n") {
			last = checkExample(t, line)
		}
		if last != path {
			t.Errorf("the last example of %s runs %s", path, last)
		}
	}
	want := []string{"post create", "post edit", "post publish", "schedule start", "credential token add", "credential password add"}
	for _, p := range providers {
		want = append(want, "channel "+p.name+" add")
	}
	for _, path := range want {
		if examples[path] == "" {
			t.Errorf("%s has no example", path)
		}
	}
}

// --yes is in the help and the schema flags of the commands that can stop
// for it, and of no other; the global flags of schema still name it.
func TestYesIsShownWhereItCanBeNeeded(t *testing.T) {
	want := []string{"post publish", "schedule edit", "schedule remove", "schedule retry", "source add", "config set"}
	for _, p := range providers {
		for _, v := range []string{"edit", "rename", "remove"} {
			want = append(want, "channel "+p.name+" "+v)
		}
	}
	for _, p := range []string{store.Mastodon, store.Bluesky, store.Facebook, store.Instagram} {
		want = append(want, "channel "+p+" reply")
	}
	sc := schemaOf(newRoot())
	named := func(fs []schemaFlag) bool {
		return slices.ContainsFunc(fs, func(f schemaFlag) bool { return f.Name == "yes" })
	}
	for _, c := range sc.Commands {
		need := slices.Contains(want, c.Path)
		if got := named(c.Flags); got != need {
			t.Errorf("schema: %s lists --yes: %v, want %v", c.Path, got, need)
		}
		if got := strings.Contains(helpOf(t, strings.Fields(c.Path)...), "      --yes "); got != need {
			t.Errorf("help: %s shows --yes: %v, want %v", c.Path, got, need)
		}
	}
	if !named(sc.GlobalFlags) {
		t.Error("schema: global_flags lost --yes, which every command takes")
	}
	if strings.Contains(helpOf(t), "--yes") {
		t.Error("the root help shows --yes")
	}
}

// Every command still takes --yes, before or after its name, also where the
// help does not show it.
func TestYesIsTakenEverywhere(t *testing.T) {
	setupJobs(t)
	for _, args := range [][]string{
		{"list", "--yes"}, {"--yes", "list"}, {"post", "list", "--yes"}, {"schedule", "start", "--once", "--yes"},
		{"doctor", "--offline", "--yes"}, {"version", "--yes"},
	} {
		run(t, 0, args...)
	}
	run(t, 0, "channel", "file", "add", "safe", "--dir", t.TempDir(), "--protected")
	run(t, 0, "--yes", "post", "publish", "n1", "--to", "safe")
	for _, c := range allCommands(newRoot()) {
		if err := c.ParseFlags([]string{"--yes"}); err != nil || !g.yes {
			t.Errorf("%s does not take --yes: %v", c.CommandPath(), err)
		}
		g.yes = false
	}
}
