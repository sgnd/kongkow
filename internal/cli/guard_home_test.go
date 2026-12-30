package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

func asAgent(t *testing.T, usual string) {
	t.Helper()
	oldVars, oldHome := agentVars, defaultHome
	agentVars = []string{"KONGKOW_TEST_AGENT"}
	defaultHome = func() string { return usual }
	t.Setenv("KONGKOW_TEST_AGENT", "")
	t.Cleanup(func() { agentVars, defaultHome = oldVars, oldHome })
}

func TestAgentStoppedInOtherHome(t *testing.T) {
	usual := filepath.Join(t.TempDir(), ".kongkow")
	asAgent(t, usual)
	t.Setenv("KONGKOW_HOME", filepath.Join(t.TempDir(), "elsewhere"))
	store.Close()
	t.Cleanup(store.Close)
	run(t, out.ExitPolicy, "list")
	run(t, out.ExitPolicy, "post", "create", "x", "--body", "y", "--dry-run")
	run(t, out.ExitPolicy, "post", "create", "x", "--body", "y", "--yes")
	run(t, 0, "version")
	run(t, 0, "schema")
}

func TestAgentStoppedWhenHomeMoves(t *testing.T) {
	usual := filepath.Join(t.TempDir(), ".kongkow")
	asAgent(t, usual)
	t.Setenv("KONGKOW_HOME", "")
	t.Setenv("HOME", t.TempDir())
	store.Close()
	t.Cleanup(store.Close)
	run(t, out.ExitPolicy, "list")
}

func TestAgentAllowedInUsualHome(t *testing.T) {
	usual := filepath.Join(t.TempDir(), ".kongkow")
	asAgent(t, usual)
	store.Close()
	t.Cleanup(store.Close)

	t.Setenv("KONGKOW_HOME", usual)
	run(t, 0, "list")

	// A link to the usual folder counts as the usual folder.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(usual, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	store.Close()
	t.Setenv("KONGKOW_HOME", link)
	run(t, 0, "list")
}

func TestPersonNotStopped(t *testing.T) {
	t.Setenv("KONGKOW_HOME", t.TempDir())
	store.Close()
	t.Cleanup(store.Close)
	run(t, 0, "list") // agentVars is empty in tests: a person
}

// A group, a missing or mistyped subcommand and an unknown command answer
// with help or a usage error before the data folder is needed, for an AI
// agent in another home as for a person.
func TestHelpAndUsageNeedNoHome(t *testing.T) {
	for _, agent := range []bool{false, true} { // asAgent lasts to the test's end
		if agent {
			asAgent(t, filepath.Join(t.TempDir(), ".kongkow"))
		}
		t.Setenv("KONGKOW_HOME", filepath.Join(t.TempDir(), "elsewhere"))
		store.Close()
		t.Cleanup(store.Close)
		run(t, 0, "post")
		run(t, 0, "channel")
		run(t, 0, "channel", "telegram")
		run(t, 0, "agent", "skill")
		for _, args := range [][]string{{"post", "craete"}, {"channel", "telegram", "ad"}, {"bogus"}} {
			if env := runJSON(t, out.ExitUsage, args...); errorCode(env) != "USAGE" {
				t.Errorf("agent %v, %v: want USAGE, got %v", agent, args, env["error"])
			}
		}
		if agent {
			if env := runJSON(t, out.ExitPolicy, "post", "list"); errorCode(env) != "OTHER_HOME" {
				t.Errorf("post list: want OTHER_HOME, got %v", env["error"])
			}
		}
	}
}

// The skill commands' dry runs write nothing and read no data, so an AI
// agent may run them in another home, as their help says. Every skill
// change that writes is still stopped there.
func TestAgentSkillDryRunInOtherHome(t *testing.T) {
	asAgent(t, filepath.Join(t.TempDir(), ".kongkow"))
	t.Setenv("KONGKOW_HOME", filepath.Join(t.TempDir(), "elsewhere"))
	store.Close()
	t.Cleanup(store.Close)
	home, proj := fakeHome(t), t.TempDir()
	t.Chdir(proj)

	for _, args := range [][]string{
		{"agent", "skill", "install", "--dry-run"},
		{"agent", "skill", "install", "--project", "--dry-run"},
		{"agent", "skill", "uninstall", "--dry-run"},
		{"agent", "skill", "uninstall", "--project", "--dry-run"},
	} {
		env := runJSON(t, 0, args...)
		meta, _ := env["meta"].(map[string]any)
		if dry, _ := meta["dry_run"].(bool); !dry {
			t.Errorf("%v: not a dry run: %v", args, env["meta"])
		}
	}
	for _, args := range [][]string{
		{"agent", "skill", "install"},
		{"agent", "skill", "install", "--project"},
		{"agent", "skill", "uninstall"},
		{"agent", "skill", "uninstall", "--project"},
	} {
		if env := runJSON(t, out.ExitPolicy, args...); errorCode(env) != "OTHER_HOME" {
			t.Errorf("%v: want OTHER_HOME, got %v", args, env["error"])
		}
	}
	for _, dir := range []string{home, proj} {
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%s: %d entries written", dir, len(entries))
		}
	}
}

// A group whose run is only the one nouns gives it needs no home; a group
// that has a run of its own keeps that run and still meets the guard.
func TestGroupWithOwnRunMeetsGuard(t *testing.T) {
	asAgent(t, filepath.Join(t.TempDir(), ".kongkow"))
	t.Setenv("KONGKOW_HOME", filepath.Join(t.TempDir(), "elsewhere"))
	store.Close()
	t.Cleanup(store.Close)

	ownRan := false
	own := func(*cobra.Command, []string) error { ownRan = true; return nil }
	leaf := func() *cobra.Command { return &cobra.Command{Use: "leaf", RunE: own} }
	root := &cobra.Command{Use: "kongkow"}
	plain := &cobra.Command{Use: "plain"}
	plain.AddCommand(leaf())
	runs := &cobra.Command{Use: "runs", RunE: own}
	runs.AddCommand(leaf())
	root.AddCommand(plain, runs)
	nouns(root)

	if !usesNoHome(plain) || guardHome(plain) != nil {
		t.Error("a group with only its help should need no home")
	}
	if usesNoHome(runs) {
		t.Error("a group with its own run was let past the home guard")
	}
	var e *out.Error
	if err := guardHome(runs); !errors.As(err, &e) || e.Code != "OTHER_HOME" {
		t.Fatalf("guard on a group with its own run: %v", err)
	}
	if err := runs.RunE(runs, nil); err != nil || !ownRan {
		t.Errorf("nouns replaced the group's own run: %v, ran %v", err, ownRan)
	}
}
