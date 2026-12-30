package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// verifyYML is the workflow that checks a published release.
func verifyYML(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "verify-release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The check runs only by hand with a tag, so nothing waits on it, and it
// holds no secret and no write permission.
func TestVerifyReleaseRunsByHandReadOnly(t *testing.T) {
	yml := verifyYML(t)
	on := yml[strings.Index(yml, "\non:"):strings.Index(yml, "\npermissions:")]
	if !strings.Contains(on, "workflow_dispatch:") || !strings.Contains(on, "tag:") {
		t.Errorf("the trigger is not workflow_dispatch with a tag:\n%s", on)
	}
	for _, other := range []string{"push:", "pull_request", "release:", "schedule:", "workflow_call"} {
		if strings.Contains(on, other) {
			t.Errorf("the trigger holds %s; the check runs only by hand", other)
		}
	}
	if strings.Contains(yml, "secrets.") {
		t.Error("the workflow reads a secret")
	}
	if regexp.MustCompile(`:\s*write`).MatchString(yml) {
		t.Error("the workflow asks for a write permission")
	}
	if strings.Contains(releaseYML(t), "verify-release") {
		t.Error("release.yml names verify-release; the release must not wait on it")
	}
}

// Every channel of the README is installed, the files are checked as
// install.sh and SECURITY.md check them, and the release before is
// installed for the rollback.
func TestVerifyReleaseCoversEveryChannel(t *testing.T) {
	yml := verifyYML(t)
	for _, want := range []string{
		"os: [ubuntu-latest, macos-latest]",
		"channel: [install.sh, homebrew, go install]",
		"GOBIN=\"$bin\" go install \"github.com/sgnd/kongkow/cmd/kongkow@$TAG\"",
		"brew install sgnd/tap/kongkow",
		"runs-on: windows-latest",
		"scoop bucket add sgnd https://github.com/sgnd/scoop-bucket",
		"scoop install sgnd/kongkow",
		"openssl pkeyutl -verify",
		"gh attestation verify",
		"KONGKOW_VERSION=\"$prev\" sh",
		"- name: Roll back to the release before",
	} {
		if !strings.Contains(yml, want) {
			t.Errorf("verify-release.yml lacks %q", want)
		}
	}
	if !strings.Contains(readFile(t, "README.md"), "go install github.com/sgnd/kongkow/cmd/kongkow@") {
		t.Error("the README does not name the go install channel that verify-release.yml checks")
	}
	// " |" ends the publish, so its dry run does not count as the publish
	for _, cmd := range []string{"doctor", "channel file add local", "post create hello", "post publish hello --to local --dry-run", "post publish hello --to local |", "audit list"} {
		if strings.Count(yml, "kongkow "+cmd)+strings.Count(yml, "Run "+cmd) < 2 {
			t.Errorf("the first command %q does not run on both the Unix and the Windows runners", cmd)
		}
	}
}

// Every action is pinned by commit and checks out without credentials.
func TestVerifyReleasePinsActions(t *testing.T) {
	yml := verifyYML(t)
	uses := regexp.MustCompile(`uses: (\S+)`).FindAllStringSubmatch(yml, -1)
	for _, u := range uses {
		if !regexp.MustCompile(`@[0-9a-f]{40}$`).MatchString(u[1]) {
			t.Errorf("%s is not pinned by commit", u[1])
		}
	}
	if strings.Count(yml, "actions/checkout@") != strings.Count(yml, "persist-credentials: false") {
		t.Error("a checkout keeps its credentials")
	}
}
