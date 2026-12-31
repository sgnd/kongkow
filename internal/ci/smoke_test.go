package ci

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// readFile is a file of the repository.
func readFile(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// agentVarsOf are the names in the list agentVars of internal/cli/common.go.
func agentVarsOf(t *testing.T) []string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^var agentVars = \[\]string\{(.*)\}$`).FindStringSubmatch(readFile(t, "internal", "cli", "common.go"))
	if m == nil {
		t.Fatal("no agentVars list in internal/cli/common.go")
	}
	var names []string
	for _, n := range strings.Split(m[1], ",") {
		names = append(names, strings.Trim(strings.TrimSpace(n), `"`))
	}
	return names
}

// scripts/smoke.sh stops at once in an AI agent's shell, whichever variable
// marks it and also when that is empty, and says why and who runs it.
func TestSmokeStopsInAnAgentShell(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh here")
	}
	vars := agentVarsOf(t)
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !strings.Contains(" "+strings.Join(vars, " ")+" ", " "+name+" ") {
			env = append(env, kv)
		}
	}
	for _, v := range vars {
		t.Run(v, func(t *testing.T) {
			// a program that is not there: the stop comes before it is run
			cmd := exec.Command(sh, filepath.Join("..", "..", "scripts", "smoke.sh"), filepath.Join(t.TempDir(), "kongkow"))
			cmd.Env = append(env[:len(env):len(env)], v+"=")
			b, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 2 {
				t.Fatalf("want exit 2, got %v: %s", err, b)
			}
			for _, want := range []string{v + " is set", "AI agent's shell", "their own terminal"} {
				if !strings.Contains(string(b), want) {
					t.Errorf("the message lacks %q: %s", want, b)
				}
			}
		})
	}
}
