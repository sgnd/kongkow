package ci

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// releaseYML is the release workflow.
func releaseYML(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// stepScript returns the run block of the step named name in yml.
func stepScript(t *testing.T, yml, name string) string {
	t.Helper()
	lines := strings.Split(yml, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != "- name: "+name {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			r := lines[j]
			if strings.TrimSpace(r) == "run: |" {
				indent := r[:strings.Index(r, "run")] + "  "
				var out []string
				for _, b := range lines[j+1:] {
					if strings.TrimSpace(b) != "" && !strings.HasPrefix(b, indent) {
						break
					}
					out = append(out, strings.TrimPrefix(b, indent))
				}
				return strings.Join(out, "\n")
			}
			if strings.HasPrefix(strings.TrimSpace(r), "- ") {
				break
			}
		}
	}
	t.Fatalf("no step %q with a run block in release.yml", name)
	return ""
}

// publishArgs runs the publish step for tag in a repository that holds
// tags, with a fake gh and the shell options GitHub uses, and returns the
// arguments gh got.
func publishArgs(t *testing.T, tag string, tags ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	repo, bin := t.TempDir(), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
	}
	git("init", "-q")
	git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "made-up")
	for _, tg := range tags {
		git("tag", tg)
	}
	got := filepath.Join(bin, "args")
	fake := "#!/bin/sh\nprintf '%s\\n' \"$@\" >" + got + "\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-eo", "pipefail", "-c", stepScript(t, releaseYML(t), "Publish the release"))
	cmd.Dir = repo
	output := filepath.Join(bin, "output")
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "GITHUB_REF_NAME="+tag, "GITHUB_OUTPUT="+output)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("publish step: %v: %s", err, b)
	}
	b, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	// the Homebrew and Scoop steps run only when the step says the release is latest
	out, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if want := "latest=" + strings.TrimPrefix(flagValue(string(b), "--latest="), "--latest=") + "\n"; string(out) != want {
		t.Errorf("%s: GITHUB_OUTPUT is %q, want %q", tag, out, want)
	}
	return string(b)
}

// Only the highest version becomes the latest release: a patch for an
// older line does not become what install.sh installs by default.
func TestOnlyTheHighestTagIsLatest(t *testing.T) {
	tags := []string{"v0.9.0", "v1.0.0", "v1.0.1", "v1.10.0", "v1.9.0"}
	for tag, want := range map[string]string{"v1.10.0": "--latest=true", "v1.0.1": "--latest=false", "v1.9.0": "--latest=false"} {
		got := publishArgs(t, tag, tags...)
		if !strings.Contains(got, "\n"+want+"\n") || !strings.HasPrefix(got, "release\ncreate\n"+tag+"\n") {
			t.Errorf("%s: gh got %q, want %s", tag, got, want)
		}
	}
}

// Two release runs never overlap: two tags pushed together are released
// one after the other, and neither is cancelled.
func TestReleasesRunOneAtATime(t *testing.T) {
	yml := releaseYML(t)
	if !strings.Contains(yml, "\nconcurrency:\n  group: release\n  cancel-in-progress: false\n") {
		t.Error("release.yml has no concurrency group that queues runs")
	}
}

// flagValue is the line of args that starts with prefix.
func flagValue(args, prefix string) string {
	for _, l := range strings.Split(args, "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

// handCheck is the block of commands under "Check a download by hand" in
// SECURITY.md, one command a line.
func handCheck(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "SECURITY.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "\n## Check a download by hand\n")
	_, rest, ok2 := strings.Cut(rest, "\n```sh\n")
	block, _, ok3 := strings.Cut(rest, "\n```\n")
	if !ok || !ok2 || !ok3 {
		t.Fatal("SECURITY.md has no sh block under \"Check a download by hand\"")
	}
	return strings.Split(block, "\n")
}

// The commands SECURITY.md gives to check a download by hand work on a
// release laid out as the release workflow lays it out: they pass on the
// right files, without the warning the version line gives `shasum -c` on
// the whole file, and fail on a changed archive or a signature by another
// key. Their key is the one install.sh checks with.
func TestHandCheckOfADownloadWorks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell commands")
	}
	lines := handCheck(t)
	if len(lines) != 4 || !strings.HasPrefix(lines[3], "grep ' kongkow_linux_amd64.tar.gz$' checksums.txt | shasum -a 256 -c") {
		t.Fatalf("SECURITY.md: want the three signature lines and the grep line, got %q", lines)
	}
	// a failed signature stops the check, also when the lines are pasted
	for _, l := range lines[:3] {
		if !strings.HasSuffix(l, " &&") {
			t.Errorf("SECURITY.md: a signature line that does not end with &&: %q", l)
		}
	}
	install, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	_, keys, _ := strings.Cut(string(install), "\nKEYS=\"")
	keys, _, _ = strings.Cut(keys, "\"")
	projectKey := ""
	for _, k := range strings.Fields(keys) {
		if strings.Contains(lines[0], "'MCowBQYDK2VwAyEA"+k+"'") {
			projectKey = k
		}
	}
	if projectKey == "" {
		t.Fatalf("SECURITY.md names a key that is not in install.sh's KEYS %q", keys)
	}
	if _, err := exec.LookPath("shasum"); err != nil {
		t.Skip("no shasum here")
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	archive := []byte("a made-up archive\n")
	sum := sha256.Sum256(archive)
	sums := "kongkow-release v1.0.0 2026-12-22\n" +
		hex.EncodeToString(sum[:]) + "  kongkow_linux_amd64.tar.gz\n" +
		strings.Repeat("0", 64) + "  install.sh\n"

	// run writes the release into a new folder and runs script there
	run := func(script string, archive []byte, signer ed25519.PrivateKey) (string, bool) {
		t.Helper()
		dir := t.TempDir()
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(signer, []byte(sums))) + "\n"
		for name, body := range map[string]string{"kongkow_linux_amd64.tar.gz": string(archive), "checksums.txt": sums, "checksums.txt.sig": sig} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("/bin/sh", "-ec", script)
		cmd.Dir = dir
		b, err := cmd.CombinedOutput()
		return string(b), err == nil
	}

	if out, ok := run(lines[3], archive, priv); !ok || strings.TrimSpace(out) != "kongkow_linux_amd64.tar.gz: OK" {
		t.Errorf("the grep line on the right archive: ok %v, printed %q", ok, out)
	}
	if out, ok := run(lines[3], []byte("changed\n"), priv); ok {
		t.Errorf("the grep line passed a changed archive: %q", out)
	}

	openssl, _ := exec.Command("openssl", "pkeyutl", "-help").CombinedOutput()
	if !strings.Contains(string(openssl), "-rawin") {
		t.Skip("no OpenSSL 3 here: the signature lines are not run")
	}
	all := strings.ReplaceAll(strings.Join(lines, "\n"), projectKey, base64.StdEncoding.EncodeToString(pub))
	if out, ok := run(all, archive, priv); !ok || !strings.Contains(out, "Signature Verified Successfully") || !strings.Contains(out, "kongkow_linux_amd64.tar.gz: OK") {
		t.Errorf("the whole block on a signed release: ok %v, printed %q", ok, out)
	}
	if out, ok := run(all, archive, other); ok || strings.Contains(out, ": OK") {
		t.Errorf("the whole block went on after a signature by another key: %q", out)
	}
}
