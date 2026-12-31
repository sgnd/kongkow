package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/skills"
)

// skillDirs are the folders each AI agent reads skills from: Claude Code
// reads .claude/skills; Codex, Cursor, Gemini CLI and Factory read
// .agents/skills (Factory beside its own .factory/skills); Cline reads
// .cline/skills and Kiro .kiro/skills.
var skillDirs = map[string]string{
	"claude-code": ".claude/skills",
	"codex":       ".agents/skills",
	"cursor":      ".agents/skills",
	"gemini-cli":  ".agents/skills",
	"factory":     ".agents/skills",
	"cline":       ".cline/skills",
	"kiro":        ".kiro/skills",
}

// agentNames are the agents --agent takes, "all" aside; those that share a
// folder stand together (skillPaths names each folder once).
var agentNames = []string{"claude-code", "codex", "cursor", "gemini-cli", "factory", "cline", "kiro"}

// onlyWhenThere are the agents --agent all leaves out where their own
// folder, such as .cline, is not there: Kongkow makes no folder for a tool
// the person does not use. Naming one with --agent makes it.
var onlyWhenThere = map[string]bool{"cline": true, "kiro": true}

type skillFile struct {
	Path   string   `json:"path"`
	Agents []string `json:"agents"` // the agents that read this file
	Action string   `json:"action"` // created | updated | unchanged | removed | absent
	Backup string   `json:"backup,omitempty"`
}

// skillResult is what install or uninstall did, and the agents it left out.
type skillResult struct {
	Files   []skillFile    `json:"files"`
	Skipped []skippedAgent `json:"skipped"`
}

func (r skillResult) Text(w *out.Lines) {
	changed := false
	for _, f := range r.Files {
		w.Linef("%s  %s  (read by %s)", f.Action, f.Path, out.List(f.Agents))
		if f.Backup != "" {
			w.Linef("  old version kept as %s", f.Backup)
		}
		changed = changed || (f.Action != "unchanged" && f.Action != "absent")
	}
	if changed && !g.dryRun {
		w.Fixed("Restart your AI agent so it sees the change.\n")
	}
	for _, s := range r.Skipped {
		if s.Add == "" {
			w.Linef("skipped  %s: %s; put that right and run it again", s.Agent, s.Reason)
			continue
		}
		w.Linef("skipped  %s: %s; add it with `%s`", s.Agent, s.Reason, s.Add)
	}
}

// skippedAgent is an agent the skill commands left out, why, and the
// command that adds it; no command where a link in a project is in the way.
type skippedAgent struct {
	Agent  string   `json:"agent"`
	Reason out.Said `json:"reason"`
	Add    out.Said `json:"add,omitempty"`
}

func agentCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "agent",
		Short: "Teach AI agents to use Kongkow",
	}
	skill := &cobra.Command{
		Use:   "skill",
		Short: "The Kongkow skill: the text that tells an AI agent how to use Kongkow",
	}
	skill.AddCommand(skillInstallCmd(), skillUninstallCmd())
	c.AddCommand(skill)
	return c
}

// skillFlags are the flags of install and uninstall.
type skillFlags struct {
	agent   string
	project bool
}

func (f *skillFlags) bind(c *cobra.Command) {
	c.Flags().StringVar(&f.agent, "agent", "all", "claude-code, codex, cursor, gemini-cli, factory, cline, kiro or all")
	c.Flags().BoolVar(&f.project, "project", false, "the current folder instead of your home folder")
}

// readersOf are the agents that read the skill at path, in the order of
// agentNames: path is SKILL.md in a kongkow folder of one of skillDirs.
func readersOf(path string) []string {
	dir := filepath.Dir(filepath.Dir(path))
	readers := []string{}
	for _, a := range agentNames {
		if strings.HasSuffix(dir, string(filepath.Separator)+filepath.FromSlash(skillDirs[a])) {
			readers = append(readers, a)
		}
	}
	return readers
}

// skillPaths is where the skill goes for f: SKILL.md in a kongkow folder of
// each agent's skills folder, under the home folder or, with --project,
// the current folder; and the agents it leaves out (see onlyWhenThere). A
// home-wide change is a person's.
func skillPaths(cmd *cobra.Command, f *skillFlags) (string, []string, []skippedAgent, error) {
	if !f.project && !g.dryRun && isAgent() {
		return "", nil, nil, needsPerson(cmd, "changing the skills in the home folder")
	}
	if f.agent != "all" && skillDirs[f.agent] == "" {
		return "", nil, nil, out.Usage("--agent is one of %s or all, not %s", out.List(agentNames), out.Quote(f.agent))
	}
	base, err := os.UserHomeDir()
	if f.project {
		base, err = os.Getwd()
	}
	if err != nil {
		return "", nil, nil, out.Errf(out.ExitError, "NO_FOLDER", "set HOME, or run it from the project folder", "cannot find the folder to use: %v", err)
	}
	var dirs []string
	skipped := []skippedAgent{}
	if f.agent == "all" {
		for _, a := range agentNames {
			if onlyWhenThere[a] {
				if s := leftOut(cmd, base, a, f.project); s != nil {
					skipped = append(skipped, *s)
					continue
				}
			}
			dirs = append(dirs, skillDirs[a])
		}
		dirs = slices.Compact(dirs) // codex, cursor, gemini-cli and factory share one folder
	} else {
		dirs = []string{skillDirs[f.agent]}
	}
	var paths []string
	for _, d := range dirs {
		paths = append(paths, filepath.Join(base, d, "kongkow", "SKILL.md"))
	}
	if f.project {
		if err := noLinksUnder(base, paths); err != nil {
			return "", nil, nil, out.Errf(out.ExitError, "WRITE_FAILED", "remove the link, or use your home folder without --project", "%v; nothing was changed", err)
		}
	}
	return base, paths, skipped, nil
}

// leftOut says why the skill of agent, one of onlyWhenThere, is left out
// under base, or is nil when it is not: its own folder is not there, or, in
// a project, a link is on the way to its skill.
func leftOut(cmd *cobra.Command, base, agent string, project bool) *skippedAgent {
	own, _, _ := strings.Cut(skillDirs[agent], "/")
	stat := os.Stat
	if project {
		stat = os.Lstat // a link is told apart from no folder
	}
	fi, err := stat(filepath.Join(base, own))
	if err != nil || !fi.IsDir() && !isLink(fi) {
		return &skippedAgent{Agent: agent, Reason: noFolder(own, project), Add: addCommand(cmd, agent, project)}
	}
	if project {
		if err := noLinksUnder(base, []string{filepath.Join(base, skillDirs[agent], "kongkow", "SKILL.md")}); err != nil {
			return &skippedAgent{Agent: agent, Reason: out.Sayf("%v", err)}
		}
	}
	return nil
}

// isLink reports whether fi, from os.Lstat, is a link or a Windows junction.
func isLink(fi fs.FileInfo) bool { return fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 }

// noFolder says that an agent's own folder is not where install looked.
func noFolder(own string, project bool) out.Said {
	if project {
		return out.Sayf("the current folder has no %s folder", own)
	}
	return out.Sayf("your home folder has no %s folder", own)
}

// addCommand is the command cmd for one agent by name.
func addCommand(cmd *cobra.Command, agent string, project bool) out.Said {
	if project {
		return out.Sayf("%s --agent %s --project", commandPath(cmd), agent)
	}
	return out.Sayf("%s --agent %s", commandPath(cmd), agent)
}

func skillInstallCmd() *cobra.Command {
	var f skillFlags
	c := &cobra.Command{
		Use:   "install",
		Short: "Write the Kongkow skill for Claude Code, Codex, Cursor, Gemini CLI, Factory, Cline and Kiro",
		Long: `Writes the Kongkow skill (kongkow/SKILL.md) into the folders AI agents read
skills from: .claude/skills (Claude Code), .agents/skills (Codex, Cursor,
Gemini CLI, Factory), .cline/skills (Cline) and .kiro/skills (Kiro), in your
home folder or, with --project, the current folder. Cline and Kiro get it
only where their own folder (.cline, .kiro) is there already, or when
--agent names them; the output lists the ones it left out under skipped,
as it does one whose folder in a project is, or holds, a link.
Each file it lists names the agents that read it. Then restart the agent.
It writes only those files and sends nothing anywhere; a changed file is
kept as .bak. An AI agent may run it with --project or --dry-run; the
home-wide install is a person's. In a data folder other than ~/.kongkow an
AI agent may run only --dry-run (OTHER_HOME).`,
		Example: `  kongkow agent skill install                      # the agents you use, for every project
  kongkow agent skill install --project            # only for the folder you are in
  kongkow agent skill install --agent claude-code  # one agent
  kongkow agent skill install --agent kiro         # Kiro, also without a .kiro folder
  kongkow agent skill install --dry-run            # show where it would go`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, paths, skipped, err := skillPaths(cmd, &f)
			if err != nil {
				return err
			}
			res := skillResult{Files: []skillFile{}, Skipped: skipped}
			for _, p := range paths {
				sf, err := installSkill(p, g.dryRun)
				if err != nil {
					return out.Errf(out.ExitError, "WRITE_FAILED", "check that you may write to this folder", "%v", err)
				}
				sf.Agents = readersOf(p)
				res.Files = append(res.Files, sf)
			}
			out.P.Print("agent skill install", res, nil)
			return nil
		},
	}
	f.bind(c)
	return depends(c)
}

func skillUninstallCmd() *cobra.Command {
	var f skillFlags
	c := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove what install wrote, and nothing else",
		Long: `Removes kongkow/SKILL.md from the folders install writes to, then the
kongkow, skills and agent folders (such as .claude) while each is empty; a
folder that holds anything else stays. With --project, Cline or Kiro is left
out, and listed under skipped, when its folder is, or holds, a link. A .bak that install kept stays. An AI agent
may run it with --project or --dry-run; the home-wide uninstall is a
person's. In a data folder other than ~/.kongkow an AI agent may run only
--dry-run (OTHER_HOME).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			base, paths, skipped, err := skillPaths(cmd, &f)
			if err != nil {
				return err
			}
			// an agent without its folder has nothing to remove: only a link
			// in the way is worth a word
			res := skillResult{Files: []skillFile{}, Skipped: []skippedAgent{}}
			for _, s := range skipped {
				if s.Add == "" {
					res.Skipped = append(res.Skipped, s)
				}
			}
			for _, p := range paths {
				sf, err := uninstallSkill(base, p, g.dryRun)
				if err != nil {
					return out.Errf(out.ExitError, "WRITE_FAILED", "check that you may write to this folder", "%v", err)
				}
				sf.Agents = readersOf(p)
				res.Files = append(res.Files, sf)
			}
			out.P.Print("agent skill uninstall", res, nil)
			return nil
		},
	}
	f.bind(c)
	return depends(c)
}

// uninstallSkill removes the skill file at path, then each folder install
// could have made for it (kongkow, skills and the agent's folder, such as
// .claude) while it is empty. It stops at the first folder that holds
// anything. A link or a folder in the file's place is left alone.
func uninstallSkill(base, path string, dryRun bool) (skillFile, error) {
	f := skillFile{Path: path, Action: "removed"}
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		f.Action = "absent"
		return f, nil
	case err != nil:
		return f, err
	case !fi.Mode().IsRegular():
		return f, out.Errorf("%s is not a file Kongkow wrote; nothing was changed", path)
	}
	if dryRun {
		return f, nil
	}
	if err := os.Remove(path); err != nil {
		return f, err
	}
	removeEmptyParents(base, path)
	return f, nil
}

// removeEmptyParents removes the folders between path and base, nearest
// first, each only while it is an empty plain folder: a link (such as a
// skills folder a dotfile manager links in) or a folder that holds anything
// stops it. base itself, and anything outside it, is never removed.
func removeEmptyParents(base, path string) {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		rel, err := filepath.Rel(base, dir)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return
		}
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() || os.Remove(dir) != nil {
			return
		}
	}
}

// installSkill writes the skill to path. A different old copy is kept as a
// backup first. Every write goes through a temporary file of a random name
// in the same folder, so no name kongkow writes to is one a link could hold.
func installSkill(path string, dryRun bool) (skillFile, error) {
	f := skillFile{Path: path, Action: "created"}
	old, err := os.ReadFile(path)
	switch {
	case err == nil && string(old) == skills.Kongkow:
		f.Action = "unchanged"
		return f, nil
	case err == nil:
		f.Action, f.Backup = "updated", backupName(path, time.Now())
	case !errors.Is(err, fs.ErrNotExist):
		return f, err
	}
	if dryRun {
		return f, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return f, err
	}
	if f.Backup != "" {
		if err := writeAtomic(f.Backup, old, 0o600, false); err != nil {
			return f, err
		}
	}
	return f, writeAtomic(path, []byte(skills.Kongkow), 0o644, true)
}

// backupName is PATH.bak, or PATH.bak.<UTC time> when that is taken. A file
// already there (the person's own .bak, or a link) is never written over.
func backupName(path string, now time.Time) string {
	name := path + ".bak"
	if _, err := os.Lstat(name); err == nil {
		name = path + ".bak." + now.UTC().Format("20060102T150405Z")
	}
	return name
}

// writeAtomic writes b next to path and renames it into place. With
// replace false it refuses a name that exists by then.
func writeAtomic(path string, b []byte, mode os.FileMode, replace bool) error {
	if !replace {
		if _, err := os.Lstat(path); err == nil {
			return out.Errorf("%s appeared while Kongkow wrote it; nothing was changed, run it again", path)
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// noLinksUnder refuses a link on the way from base to any of paths. A
// project folder is often a repository someone else wrote, and a link
// committed there could point the write at a file elsewhere.
func noLinksUnder(base string, paths []string) error {
	for _, p := range paths {
		rel, err := filepath.Rel(base, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return out.Errorf("%s is not in %s", p, base)
		}
		cur := base
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			cur = filepath.Join(cur, part)
			fi, err := os.Lstat(cur)
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			if err != nil {
				return err
			}
			if isLink(fi) {
				return out.Errorf("%s is a link, and Kongkow does not follow links in a project folder", cur)
			}
		}
	}
	return nil
}
