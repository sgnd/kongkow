package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const sums = `kongkow-release v1.2.3 2026-12-22
1111111111111111111111111111111111111111111111111111111111111111  kongkow_darwin_amd64.tar.gz
2222222222222222222222222222222222222222222222222222222222222222  kongkow_darwin_arm64.tar.gz
3333333333333333333333333333333333333333333333333333333333333333  kongkow_linux_amd64.tar.gz
4444444444444444444444444444444444444444444444444444444444444444  kongkow_linux_arm64.tar.gz
5555555555555555555555555555555555555555555555555555555555555555  kongkow_windows_amd64.zip
`

// formula runs scripts/homebrew-formula.sh with tag and a checksums.txt
// that holds text.
func formula(t *testing.T, tag, text string) (string, error) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "checksums.txt")
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command("sh", filepath.Join("..", "..", "scripts", "homebrew-formula.sh"), tag, f).CombinedOutput()
	return string(b), err
}

// The formula names each archive of the tag with the SHA-256 that
// checksums.txt gives it, and nothing else.
func TestTheFormulaTakesEachSumFromChecksums(t *testing.T) {
	out, err := formula(t, "v1.2.3", sums)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, want := range []string{
		`url "https://github.com/sgnd/kongkow/releases/download/v1.2.3/kongkow_darwin_arm64.tar.gz"` + "\n      sha256 \"" + strings.Repeat("2", 64) + `"`,
		`url "https://github.com/sgnd/kongkow/releases/download/v1.2.3/kongkow_darwin_amd64.tar.gz"` + "\n      sha256 \"" + strings.Repeat("1", 64) + `"`,
		`url "https://github.com/sgnd/kongkow/releases/download/v1.2.3/kongkow_linux_arm64.tar.gz"` + "\n      sha256 \"" + strings.Repeat("4", 64) + `"`,
		`url "https://github.com/sgnd/kongkow/releases/download/v1.2.3/kongkow_linux_amd64.tar.gz"` + "\n      sha256 \"" + strings.Repeat("3", 64) + `"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the formula lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "sha256 \""); n != 4 {
		t.Errorf("%d sha256 lines, want 4", n)
	}
}

// A tag that is not vX.Y.Z, or a checksums.txt without one of the four
// archives, writes no formula.
func TestTheFormulaRefusesABadTagOrAMissingSum(t *testing.T) {
	if out, err := formula(t, "v1.2.3;rm", sums); err == nil {
		t.Errorf("a bad tag gave a formula:\n%s", out)
	}
	missing := strings.Replace(sums, "kongkow_linux_arm64.tar.gz", "other.tar.gz", 1)
	if out, err := formula(t, "v1.2.3", missing); err == nil || strings.Contains(out, "class Kongkow") {
		t.Errorf("a missing sum gave a formula:\n%s", out)
	}
	notHex := strings.Replace(sums, strings.Repeat("4", 64), strings.Repeat("4", 63)+"z", 1)
	if out, err := formula(t, "v1.2.3", notHex); err == nil || strings.Contains(out, "class Kongkow") {
		t.Errorf("a sum that is not hex gave a formula:\n%s", out)
	}
	short := strings.Replace(sums, strings.Repeat("3", 64), "333", 1)
	if out, err := formula(t, "v1.2.3", short); err == nil || strings.Contains(out, "class Kongkow") {
		t.Errorf("a short sum gave a formula:\n%s", out)
	}
}

func script(name string) string {
	p, _ := filepath.Abs(filepath.Join("..", "..", "scripts", name))
	return p
}

func skipWithoutShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
}

// tapCheck writes text to Formula/<name>.rb and runs the tap's check on it.
func tapCheck(t *testing.T, name, text string) (string, error) {
	t.Helper()
	skipWithoutShell(t)
	if _, err := exec.LookPath("ruby"); err != nil {
		t.Skip("no ruby")
	}
	dir := filepath.Join(t.TempDir(), "Formula")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, name+".rb")
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command("sh", script("homebrew-tap-check.sh"), f).CombinedOutput()
	return string(b), err
}

// The formula the script writes passes the tap's check, and the check
// refuses a formula that is not Ruby, names another url, or lacks a sum.
func TestTheTapCheck(t *testing.T) {
	good, err := formula(t, "v1.2.3", sums)
	if err != nil {
		t.Fatalf("%v: %s", err, good)
	}
	if out, err := tapCheck(t, "kongkow", good); err != nil {
		t.Errorf("the written formula fails the tap check: %v: %s", err, out)
	}
	for name, c := range map[string]struct{ file, text string }{
		"another tool's name": {"cuwan", good},
		"not Ruby":            {"kongkow", strings.Replace(good, "  end\nend\n", "  end\n", 1)},
		"another repository":  {"kongkow", strings.Replace(good, "sgnd/kongkow/releases/download/v1.2.3/kongkow_linux_amd64", "sgnd/cuwan/releases/download/v1.2.3/kongkow_linux_amd64", 1)},
		"a url elsewhere":     {"kongkow", strings.Replace(good, "https://github.com/sgnd/kongkow/releases/download/v1.2.3/kongkow_linux_amd64", "https://example.com/kongkow_linux_amd64", 1)},
		"a url to a branch":   {"kongkow", strings.Replace(good, "download/v1.2.3/kongkow_darwin_arm64", "download/main/kongkow_darwin_arm64", 1)},
		"a missing sum":       {"kongkow", strings.Replace(good, "      sha256 \""+strings.Repeat("4", 64)+"\"\n", "", 1)},
		"an upper-case sum":   {"kongkow", strings.Replace(good, strings.Repeat("1", 63)+"1", strings.Repeat("1", 63)+"A", 1)},
	} {
		if c.text == good && c.file == "kongkow" {
			t.Fatalf("%s: the case changed nothing", name)
		}
		if out, err := tapCheck(t, c.file, c.text); err == nil {
			t.Errorf("%s passed the tap check: %s", name, out)
		}
	}
}

// homebrewStep runs the step "Update the Homebrew formula" with the shell
// options GitHub uses, a fake git and ssh, and the given ruby. pushLine is
// the fake git's answer to a push (empty: the push succeeds). It returns
// the git commands the step ran and whether the step failed.
func homebrewStep(t *testing.T, ruby, pushLine string) (gitLog string, failed bool) {
	t.Helper()
	skipWithoutShell(t)
	work, bin, tmp := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Symlink(filepath.Dir(script("x")), filepath.Join(work, "scripts")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(work, "dist"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "dist", "checksums.txt"), []byte(sums), 0o600); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(bin, "git.log")
	// clone makes the folder; diff --cached --quiet says the formula changed
	fakeGit := "#!/bin/sh\necho \"$*\" >>" + log + "\n" +
		"[ \"$1\" = -C ] && shift 2\n" +
		"case \"$1\" in clone) mkdir -p \"$5\" ;; diff) exit 1 ;; push) " + pushLine + " ;; esac\n"
	for name, text := range map[string]string{"git": fakeGit, "ruby": ruby, "ssh": "#!/bin/sh\nexit 1\n", "sleep": "#!/bin/sh\nexit 0\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-eo", "pipefail", "-c", stepScript(t, releaseYML(t), "Update the Homebrew formula"))
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_REF_NAME=v1.2.3", "RUNNER_TEMP="+tmp, "DEPLOY_KEY=made-up")
	b, err := cmd.CombinedOutput()
	g, _ := os.ReadFile(log)
	if _, statErr := os.Stat(filepath.Join(tmp, "tap-key")); statErr == nil {
		t.Errorf("the step left the deploy key on disk: %s", b)
	}
	return string(g), err != nil
}

// The release step pushes the formula only after it passes the tap's
// check: a formula the check refuses is never pushed.
func TestTheFormulaIsCheckedBeforeThePush(t *testing.T) {
	gitLog, failed := homebrewStep(t, "#!/bin/sh\nexit 0\n", "")
	if failed || strings.Count(gitLog, "push origin HEAD:main") != 1 {
		t.Errorf("a formula that passes the check was not pushed once (failed %v):\n%s", failed, gitLog)
	}
	gitLog, failed = homebrewStep(t, "#!/bin/sh\necho 'syntax error' >&2\nexit 1\n", "")
	if !failed {
		t.Error("the step went on after the tap check failed")
	}
	if strings.Contains(gitLog, "push") || strings.Contains(gitLog, "commit") {
		t.Errorf("a formula that fails the check was committed or pushed:\n%s", gitLog)
	}
}

// A push the tap refuses is tried again from a fresh clone, three times,
// and then the step fails.
func TestThePushIsTriedThreeTimes(t *testing.T) {
	gitLog, failed := homebrewStep(t, "#!/bin/sh\nexit 0\n", "exit 1")
	if !failed {
		t.Error("the step passed although every push failed")
	}
	if n := strings.Count(gitLog, "push origin HEAD:main"); n != 3 {
		t.Errorf("pushes = %d, want 3:\n%s", n, gitLog)
	}
	if n := strings.Count(gitLog, "clone "); n != 3 {
		t.Errorf("clones = %d, want 3:\n%s", n, gitLog)
	}
}
