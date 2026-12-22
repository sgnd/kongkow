package ci

import (
	"os"
	"os/exec"
	"path/filepath"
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
