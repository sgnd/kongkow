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
			skillFiles(home)[1]: "codex,cursor,gemini-cli",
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
	for _, w := range []string{"(read by claude-code)", "(read by codex, cursor, gemini-cli)"} {
		if !strings.Contains(buf.String(), w) {
			t.Errorf("text lacks %q: %s", w, buf.String())
		}
	}
}
