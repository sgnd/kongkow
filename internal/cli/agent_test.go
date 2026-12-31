package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/skills"
)

func skillFiles(base string) []string {
	return []string{
		filepath.Join(base, ".claude", "skills", "kongkow", "SKILL.md"),
		filepath.Join(base, ".agents", "skills", "kongkow", "SKILL.md"),
	}
}

func installActions(t *testing.T, env map[string]any) string {
	t.Helper()
	data, _ := env["data"].(map[string]any)
	files, _ := data["files"].([]any)
	var got []string
	for _, f := range files {
		got = append(got, f.(map[string]any)["action"].(string))
	}
	return strings.Join(got, ",")
}

func fakeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestSkillInstallHome(t *testing.T) {
	freshCLI(t)
	home := fakeHome(t)
	env := runJSON(t, 0, "agent", "skill", "install")
	if got := installActions(t, env); got != "created,created" {
		t.Fatalf("actions = %s", got)
	}
	for _, p := range skillFiles(home) {
		if b, err := os.ReadFile(p); err != nil || string(b) != skills.Kongkow {
			t.Errorf("%s: err %v, content differs from the embedded skill", p, err)
		}
	}
	if got := installActions(t, runJSON(t, 0, "agent", "skill", "install")); got != "unchanged,unchanged" {
		t.Errorf("second run actions = %s", got)
	}
}

func TestSkillInstallKeepsOldCopy(t *testing.T) {
	freshCLI(t)
	home := fakeHome(t)
	p := skillFiles(home)[0]
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("my own notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := installActions(t, runJSON(t, 0, "agent", "skill", "install")); got != "updated,created" {
		t.Fatalf("actions = %s", got)
	}
	if b, err := os.ReadFile(p + ".bak"); err != nil || string(b) != "my own notes" {
		t.Errorf("backup: %v %q", err, b)
	}
}

func TestSkillInstallDryRunWritesNothing(t *testing.T) {
	freshCLI(t)
	home := fakeHome(t)
	env := runJSON(t, 0, "agent", "skill", "install", "--dry-run")
	if got := installActions(t, env); got != "created,created" {
		t.Errorf("plan = %s", got)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("dry run wrote %d entries", len(entries))
	}
}

func TestSkillInstallProject(t *testing.T) {
	freshCLI(t)
	home, proj := fakeHome(t), t.TempDir()
	t.Chdir(proj)
	runJSON(t, 0, "agent", "skill", "install", "--project")
	for _, p := range skillFiles(proj) {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("project install missing %s", p)
		}
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Error("--project wrote into the home folder")
	}
}

func TestSkillInstallProjectRefusesLink(t *testing.T) {
	freshCLI(t)
	fakeHome(t)
	proj, elsewhere := t.TempDir(), t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(proj, ".claude")); err != nil {
		t.Skip("no symlinks here")
	}
	t.Chdir(proj)
	env := runJSON(t, 1, "agent", "skill", "install", "--project")
	if e, _ := env["error"].(map[string]any); e["code"] != "WRITE_FAILED" {
		t.Fatalf("error %v", e)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Error("wrote through the link")
	}
}

// --agent picks one agent's folder; uninstall removes what install wrote,
// the folder when it is then empty, and nothing else.
func TestSkillInstallForOneAgentAndUninstall(t *testing.T) {
	freshCLI(t)
	home := fakeHome(t)
	claude, agents := skillFiles(home)[0], skillFiles(home)[1]
	runJSON(t, 0, "agent", "skill", "install", "--agent", "claude-code")
	if _, err := os.Stat(agents); err == nil {
		t.Fatal("--agent claude-code wrote the folder of the others")
	}
	runJSON(t, out.ExitUsage, "agent", "skill", "install", "--agent", "nobody")
	runJSON(t, 0, "agent", "skill", "install")
	if err := os.WriteFile(claude+".bak", []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := installActions(t, runJSON(t, 0, "agent", "skill", "uninstall", "--dry-run")); got != "removed,removed" {
		t.Fatalf("dry run = %s", got)
	}
	if _, err := os.Stat(claude); err != nil {
		t.Fatal("a dry run removed the skill")
	}
	if got := installActions(t, runJSON(t, 0, "agent", "skill", "uninstall")); got != "removed,removed" {
		t.Fatalf("uninstall = %s", got)
	}
	if _, err := os.Stat(claude + ".bak"); err != nil {
		t.Error("uninstall removed the .bak it did not write")
	}
	if _, err := os.Stat(filepath.Dir(agents)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the empty kongkow folder is still there: %v", err)
	}
	if got := installActions(t, runJSON(t, 0, "agent", "skill", "uninstall")); got != "absent,absent" {
		t.Errorf("second uninstall = %s", got)
	}
}

// An uninstall that skips no agent says so with an empty list, not null.
func TestUninstallGivesAnEmptySkippedList(t *testing.T) {
	freshCLI(t)
	fakeHome(t)
	for _, flags := range [][]string{nil, {"--dry-run"}} {
		data, _ := runJSON(t, 0, append([]string{"agent", "skill", "uninstall"}, flags...)...)["data"].(map[string]any)
		if sk, ok := data["skipped"].([]any); !ok || len(sk) != 0 {
			t.Errorf("%v: skipped %#v, want []", flags, data["skipped"])
		}
	}
}

// uninstall also removes the skills and agent folders install made, while
// they are empty, and leaves a folder that holds another file.
func TestSkillUninstallRemovesEmptyFolders(t *testing.T) {
	freshCLI(t)
	home := fakeHome(t)
	claude := skillFiles(home)[0]
	runJSON(t, 0, "agent", "skill", "install")
	other := filepath.Join(filepath.Dir(filepath.Dir(claude)), "other", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("not ours"), 0o644); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "agent", "skill", "uninstall")
	if _, err := os.Stat(filepath.Join(home, ".agents")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the empty .agents folder is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(claude)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the empty kongkow folder is still there: %v", err)
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "not ours" {
		t.Errorf("another skill was touched: %q, %v", b, err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Errorf("the home folder went: %v", err)
	}
}

// A skills folder that is a link, as a dotfile manager makes, is left
// alone by uninstall: the link stays, and so does the other skill behind it.
func TestSkillUninstallKeepsLinkedSkillsFolder(t *testing.T) {
	freshCLI(t)
	home := fakeHome(t)
	target := t.TempDir()
	other := filepath.Join(target, "other", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("not ours"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".claude", "skills")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	runJSON(t, 0, "agent", "skill", "install", "--agent", "claude-code")
	runJSON(t, 0, "agent", "skill", "uninstall", "--agent", "claude-code")
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the skills link is gone or changed: %v", err)
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "not ours" {
		t.Errorf("the other skill behind the link was touched: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(target, "kongkow")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the kongkow folder behind the link is still there: %v", err)
	}
}

// The climb stops below base: base and the folders above it stay, also when
// they are empty, and a link on the way stops it.
func TestRemoveEmptyParentsStaysBelowBase(t *testing.T) {
	top := t.TempDir()
	base := filepath.Join(top, "base")
	deep := filepath.Join(base, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	removeEmptyParents(base, filepath.Join(deep, "SKILL.md"))
	if _, err := os.Stat(filepath.Join(base, "a")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("empty folders under base stay: %v", err)
	}
	if _, err := os.Stat(base); err != nil {
		t.Errorf("base was removed: %v", err)
	}
	// a path outside base removes nothing
	outside := filepath.Join(top, "outside", "x")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	removeEmptyParents(base, filepath.Join(outside, "SKILL.md"))
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("a folder outside base was removed: %v", err)
	}
	// a link to an empty folder stays
	empty := t.TempDir()
	link := filepath.Join(base, "l")
	if err := os.Symlink(empty, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	removeEmptyParents(base, filepath.Join(link, "SKILL.md"))
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("a link was removed: %v", err)
	}
}

// Each file the skill commands name says which agents read it.
func TestSkillFilesNameTheirAgents(t *testing.T) {
	freshCLI(t)
	home := fakeHome(t)
	for _, args := range [][]string{
		{"agent", "skill", "install", "--dry-run"},
		{"agent", "skill", "uninstall", "--dry-run"},
	} {
		data, _ := runJSON(t, 0, args...)["data"].(map[string]any)
		files, _ := data["files"].([]any)
		got := map[string]string{}
		for _, f := range files {
			m, _ := f.(map[string]any)
			p, _ := m["path"].(string)
			var agents []string
			list, _ := m["agents"].([]any)
			for _, a := range list {
				s, _ := a.(string)
				agents = append(agents, s)
			}
			got[p] = strings.Join(agents, ",")
		}
		want := map[string]string{
			skillFiles(home)[0]: "claude-code",
			skillFiles(home)[1]: "codex,cursor,gemini-cli,factory",
		}
		if len(got) != len(want) {
			t.Errorf("%v: files %v", args, got)
		}
		for p, w := range want {
			if got[p] != w {
				t.Errorf("%v: %s read by %q, want %q", args, p, got[p], w)
			}
		}
	}
	var buf strings.Builder
	resetOut()
	out.P.W = &buf
	if code := executeArgs([]string{"agent", "skill", "install", "--dry-run", "-o", "text"}); code != 0 {
		t.Fatalf("exit %d: %s", code, buf.String())
	}
	for _, w := range []string{"(read by claude-code)", "(read by codex, cursor, gemini-cli, factory)"} {
		if !strings.Contains(buf.String(), w) {
			t.Errorf("text lacks %q: %s", w, buf.String())
		}
	}
}

// --agent NAME writes the skill in the one folder that agent's own
// documentation names, and nowhere else.
func TestSkillInstallForEachAgent(t *testing.T) {
	folders := map[string]string{
		"claude-code": ".claude", "codex": ".agents", "cursor": ".agents", "gemini-cli": ".agents",
		"factory": ".agents", "cline": ".cline", "kiro": ".kiro",
	}
	if len(folders) != len(agentNames) {
		t.Errorf("agentNames holds %v; give each a folder here", agentNames)
	}
	for agent, folder := range folders {
		t.Run(agent, func(t *testing.T) {
			freshCLI(t)
			home := fakeHome(t)
			runJSON(t, 0, "agent", "skill", "install", "--agent", agent)
			b, err := os.ReadFile(filepath.Join(home, folder, "skills", "kongkow", "SKILL.md"))
			if err != nil || string(b) != skills.Kongkow {
				t.Errorf("no skill in %s: %v", folder, err)
			}
			if entries, _ := os.ReadDir(home); len(entries) != 1 {
				t.Errorf("--agent %s wrote %d folders", agent, len(entries))
			}
		})
	}
}

// skippedOf are the agents install left out, each with its add command.
func skippedOf(t *testing.T, env map[string]any) map[string]string {
	t.Helper()
	data, _ := env["data"].(map[string]any)
	list, ok := data["skipped"].([]any)
	if !ok {
		t.Fatalf("no skipped list: %v", data)
	}
	got := map[string]string{}
	for _, s := range list {
		m, _ := s.(map[string]any)
		agent, _ := m["agent"].(string)
		got[agent], _ = m["add"].(string)
	}
	return got
}

// The default install makes no .cline or .kiro folder, at home and in a
// project, and says, dry run or not, who was left out and how to add it.
func TestSkillInstallSkipsAnAgentWithoutItsFolder(t *testing.T) {
	for _, c := range []struct {
		name  string
		flags []string
		add   string
	}{
		{"home", nil, ""},
		{"project", []string{"--project"}, " --project"},
	} {
		t.Run(c.name, func(t *testing.T) {
			freshCLI(t)
			base := fakeHome(t)
			if c.flags != nil {
				base = t.TempDir()
				t.Chdir(base)
			}
			install := append([]string{"agent", "skill", "install"}, c.flags...)
			for _, args := range [][]string{append(install[:len(install):len(install)], "--dry-run"), install} {
				got := skippedOf(t, runJSON(t, 0, args...))
				for _, a := range []string{"cline", "kiro"} {
					if want := "kongkow agent skill install --agent " + a + c.add; got[a] != want {
						t.Errorf("%v: %s: add %q, want %q", args, a, got[a], want)
					}
				}
				if len(got) != 2 {
					t.Errorf("%v: skipped %v", args, got)
				}
			}
			for _, folder := range []string{".cline", ".kiro"} {
				if _, err := os.Stat(filepath.Join(base, folder)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("install made %s: %v", folder, err)
				}
			}
			_, text := runAll(t, append(install[:len(install):len(install)], "--dry-run", "-o", "text")...)
			if want := "add it with `kongkow agent skill install --agent kiro" + c.add + "`"; !strings.Contains(text, want) {
				t.Errorf("text lacks %q: %s", want, text)
			}
		})
	}
}

// An agent whose own folder is there gets the skill by default; the other
// is still left out. uninstall takes it out and keeps the folder in use.
func TestSkillInstallWritesWhereTheAgentsFolderIs(t *testing.T) {
	for _, project := range []bool{false, true} {
		freshCLI(t)
		base := fakeHome(t)
		var flags []string
		if project {
			base, flags = t.TempDir(), []string{"--project"}
			t.Chdir(base)
		}
		settings := filepath.Join(base, ".kiro", "settings.json")
		if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(settings, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		env := runJSON(t, 0, append([]string{"agent", "skill", "install"}, flags...)...)
		if got := installActions(t, env); got != "created,created,created" {
			t.Errorf("project %v: actions = %s", project, got)
		}
		if got := skippedOf(t, env); len(got) != 1 || got["cline"] == "" {
			t.Errorf("project %v: skipped %v", project, got)
		}
		skill := filepath.Join(base, ".kiro", "skills", "kongkow", "SKILL.md")
		if b, err := os.ReadFile(skill); err != nil || string(b) != skills.Kongkow {
			t.Errorf("project %v: no skill for kiro: %v", project, err)
		}
		runJSON(t, 0, append([]string{"agent", "skill", "uninstall"}, flags...)...)
		if _, err := os.Stat(filepath.Join(base, ".kiro", "skills")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("project %v: uninstall left the skill of kiro: %v", project, err)
		}
		if _, err := os.Stat(settings); err != nil {
			t.Errorf("project %v: uninstall touched the agent's own file: %v", project, err)
		}
	}
}

// --agent cline makes the folder, and a plain uninstall removes it again.
func TestSkillInstallForANamedAgentMakesItsFolder(t *testing.T) {
	freshCLI(t)
	home := fakeHome(t)
	env := runJSON(t, 0, "agent", "skill", "install", "--agent", "cline")
	if got := skippedOf(t, env); len(got) != 0 {
		t.Errorf("skipped %v", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".cline", "skills", "kongkow", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	runJSON(t, 0, "agent", "skill", "uninstall")
	if _, err := os.Stat(filepath.Join(home, ".cline")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("uninstall left .cline: %v", err)
	}
}

// A linked .cline or .kiro in a project, or a link inside one, does not
// stop the default install or uninstall: that agent is skipped with the
// reason, nothing is written through the link, and the usual two files are
// written and removed. Naming the agent is still refused.
func TestSkillSkipsAnAgentBehindALink(t *testing.T) {
	for _, c := range []struct{ agent, link string }{
		{"cline", ".cline"},
		{"kiro", ".kiro"},
		{"kiro", filepath.Join(".kiro", "skills")},
	} {
		t.Run(c.link, func(t *testing.T) {
			freshCLI(t)
			fakeHome(t)
			proj, elsewhere := t.TempDir(), t.TempDir()
			link := filepath.Join(proj, c.link)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, link); err != nil {
				t.Skip("no symlinks here:", err)
			}
			t.Chdir(proj)
			for _, step := range []struct{ verb, actions string }{{"install", "created,created"}, {"uninstall", "removed,removed"}} {
				env := runJSON(t, 0, "agent", "skill", step.verb, "--project")
				if got := installActions(t, env); got != step.actions {
					t.Errorf("%s: actions = %s", step.verb, got)
				}
				data, _ := env["data"].(map[string]any)
				list, _ := data["skipped"].([]any)
				reason := ""
				for _, s := range list {
					m, _ := s.(map[string]any)
					if m["agent"] == c.agent {
						reason, _ = m["reason"].(string)
						if m["add"] != nil {
							t.Errorf("%s: a command that would be refused: %v", step.verb, m["add"])
						}
					}
				}
				if !strings.Contains(reason, "is a link") {
					t.Errorf("%s: skipped %v", step.verb, list)
				}
				if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
					t.Errorf("%s wrote through the link", step.verb)
				}
			}
			if _, err := os.Lstat(link); err != nil {
				t.Errorf("the link is gone: %v", err)
			}
			_, text := runAll(t, "agent", "skill", "install", "--project", "--dry-run", "-o", "text")
			if !strings.Contains(text, "skipped  "+c.agent+": ") || !strings.Contains(text, "is a link") {
				t.Errorf("text does not say it: %s", text)
			}
			if e := errOf(runJSON(t, out.ExitError, "agent", "skill", "install", "--project", "--agent", c.agent)); e["code"] != "WRITE_FAILED" {
				t.Errorf("--agent %s: %v", c.agent, e)
			}
		})
	}
}
