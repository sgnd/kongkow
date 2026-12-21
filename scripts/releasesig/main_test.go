package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// installScript is the install.sh of this repository.
const installScript = "../../install.sh"

// installWith writes an install.sh into dir whose KEYS line is keys.
func installWith(t *testing.T, dir, keys string) string {
	t.Helper()
	p := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nKEYS=\""+keys+"\"\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewSignAndCheck(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "release.key")
	if err := run([]string{"new", keyFile}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode %v, want 0600", fi.Mode().Perm())
	}
	if err := run([]string{"new", keyFile}); err == nil {
		t.Error("new wrote over an existing key")
	}
	priv, _ := os.ReadFile(keyFile)
	pub, err := publicOf(string(priv))
	if err != nil {
		t.Fatal(err)
	}

	sums := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(sums, []byte(versionLine("v0.4.0", "2026-12-22")+"abc  kongkow_linux_amd64.tar.gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("RELEASE_SIGNING_KEY", "")
	if err := run([]string{"sign", sums, "v0.4.0", installWith(t, dir, pub)}); err == nil || !strings.Contains(err.Error(), "secret RELEASE_SIGNING_KEY of the environment release") {
		t.Errorf("no key: %v", err)
	}
	t.Setenv("RELEASE_SIGNING_KEY", string(priv))
	for name, c := range map[string]struct{ keys, say string }{
		"an empty KEYS line": {"", "the release key is not set yet"},
		"not a key":          {"RELEASE-PUBLIC-KEY", "the release key is not set yet"},
		"another key":        {otherKey(t), "install.sh would refuse this release"},
	} {
		if err := run([]string{"sign", sums, "v0.4.0", installWith(t, dir, c.keys)}); err == nil || !strings.Contains(err.Error(), c.say) {
			t.Errorf("install.sh with %s: %v, want %q", name, err, c.say)
		}
		if _, err := os.Stat(sums + ".sig"); err == nil {
			t.Fatalf("install.sh with %s: wrote a signature install.sh refuses", name)
		}
	}
	install := installWith(t, dir, pub)
	if err := run([]string{"sign", sums, "v0.4.0", install}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(sums)
	sig, _ := os.ReadFile(sums + ".sig")
	if err := verify(b, sig, []string{pub}); err != nil {
		t.Errorf("the written signature: %v", err)
	}
	if err := run([]string{"sign", sums, "v0.5.0", install}); err == nil || !strings.Contains(err.Error(), "must name v0.5.0") {
		t.Errorf("signed under another tag: %v", err)
	}
	if err := run([]string{"sign", sums}); err == nil {
		t.Error("sign without a tag worked")
	}
	if err := run([]string{"public", keyFile}); err != nil {
		t.Error(err)
	}
	if err := run([]string{"what", keyFile}); err == nil {
		t.Error("an unknown command worked")
	}
}

// The private key never reaches standard output or an error: new prints
// the public key and the file name only, and a bad key is named without
// its text.
func TestPrivateKeyNeverPrinted(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "release.key")
	out := captureStdout(t, func() {
		if err := run([]string{"new", keyFile}); err != nil {
			t.Fatal(err)
		}
	})
	priv, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(priv))
	pub, err := publicOf(key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, key) {
		t.Fatal("new printed the private key")
	}
	if !strings.Contains(out, pub) {
		t.Errorf("new did not print the public key:\n%s", out)
	}
	_, err = privateKey(key[:40] + "!!!!")
	if err == nil || strings.Contains(err.Error(), key[:40]) {
		t.Errorf("a bad key: %v", err)
	}
}

// captureStdout is what f writes to standard output.
func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	f()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func otherKey(t *testing.T) string {
	t.Helper()
	pub, _, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

// Two keys while the key is changed: both sign, and install.sh needs one.
func TestSignWithTwoKeys(t *testing.T) {
	dir := t.TempDir()
	pub1, priv1, _ := newKey()
	_, priv2, _ := newKey()
	sums := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(sums, []byte(versionLine("v0.4.0", "2026-12-22")), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELEASE_SIGNING_KEY", priv2+"\n"+priv1+"\n")
	if err := run([]string{"sign", sums, "v0.4.0", installWith(t, dir, pub1)}); err != nil {
		t.Fatal(err)
	}
	sig, _ := os.ReadFile(sums + ".sig")
	if n := strings.Count(string(sig), "\n"); n != 2 {
		t.Errorf("%d signature lines, want 2", n)
	}
}

func TestVerifyRefuses(t *testing.T) {
	pub, priv, _ := newKey()
	sums := []byte(versionLine("v0.4.0", "2026-12-22") + "abc  kongkow_linux_amd64.tar.gz\n")
	line, err := signLine(priv, sums)
	if err != nil {
		t.Fatal(err)
	}
	if err := verify(sums, []byte(line), []string{pub}); err != nil {
		t.Errorf("a good signature: %v", err)
	}
	if err := verify(append(append([]byte{}, sums...), 'x'), []byte(line), []string{pub}); err == nil {
		t.Error("a changed checksums.txt passed")
	}
	other := []byte(strings.Replace(string(sums), "v0.4.0", "v0.5.0", 1))
	if err := verify(other, []byte(line), []string{pub}); err == nil {
		t.Error("a checksums.txt that names another version passed")
	}
	if err := verify(sums, []byte(line), []string{otherKey(t)}); err == nil {
		t.Error("a signature by another key passed")
	}
	if err := verify(sums, []byte("hello\n"), []string{pub}); err == nil {
		t.Error("a file without a signature passed")
	}
	if err := verify(sums, []byte(line), nil); err == nil {
		t.Error("no key passed")
	}
}

// The install.sh of this repository holds a KEYS line that the script reads,
// and the version line has the form the installer reads.
func TestInstallScriptKeysLine(t *testing.T) {
	b, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := keysOf(string(b)); !ok {
		t.Fatal(`install.sh has no KEYS="..." line`)
	}
	if got := versionLine("v0.4.0", "2026-12-22"); got != "kongkow-release v0.4.0 2026-12-22\n" {
		t.Errorf("version line %q", got)
	}
}

// The release workflow signs with the install.sh of this repository. While
// its KEYS line holds no key, signing stops, so nothing is published; once
// a key is there, a signature by any other key still stops it.
func TestReleaseStopsWithoutTheKeyOfInstallScript(t *testing.T) {
	b, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := keysOf(string(b))
	dir := t.TempDir()
	sums := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(sums, []byte(versionLine("v0.4.0", "2026-12-22")), 0o644); err != nil {
		t.Fatal(err)
	}
	_, priv, _ := newKey()
	t.Setenv("RELEASE_SIGNING_KEY", priv)
	want := "install.sh would refuse this release"
	if len(publicKeys(keys)) == 0 {
		want = "the release key is not set yet"
	}
	if err := run([]string{"sign", sums, "v0.4.0", installScript}); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("signing with a key that is not on the KEYS line of install.sh: %v, want %q", err, want)
	}
	if _, err := os.Stat(sums + ".sig"); err == nil {
		t.Error("wrote a signature that install.sh refuses")
	}
}

// A release is not signed while install.sh still holds the placeholder in
// place of the pinned checksums.txt of an unsigned release: such an
// install.sh could not install that release.
func TestSignRefusesAnUnpinnedRelease(t *testing.T) {
	dir := t.TempDir()
	pub, priv, _ := newKey()
	sums := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(sums, []byte(versionLine("v0.4.0", "2026-12-22")), 0o644); err != nil {
		t.Fatal(err)
	}
	install := filepath.Join(dir, "install.sh")
	body := "#!/bin/sh\nKEYS=\"" + pub + "\"\nUNSIGNED=\"\nv0.2.0 " + strings.Repeat("ab", 32) + "\nv0.3.0 " + placeholderPin + "\n\"\n"
	if err := os.WriteFile(install, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELEASE_SIGNING_KEY", priv)
	if err := run([]string{"sign", sums, "v0.4.0", install}); err == nil || !strings.Contains(err.Error(), "v0.3.0") {
		t.Errorf("signed with an unpinned v0.3.0 in install.sh: %v", err)
	}
	if _, err := os.Stat(sums + ".sig"); err == nil {
		t.Error("wrote a signature")
	}
}

// releaseJob is the lines of the job release of the release workflow.
func releaseJob(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	var job []string
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		if len(line) > 2 && line[:2] == "  " && line[2] != ' ' {
			in = line == "  release:"
		}
		if in {
			job = append(job, line)
		}
	}
	if len(job) == 0 {
		t.Fatal("release.yml has no job release")
	}
	return job
}

// lineOf is the index of the first line of job that holds s, or -1.
func lineOf(job []string, s string) int {
	for i, line := range job {
		if strings.Contains(line, s) {
			return i
		}
	}
	return -1
}

// The release workflow cannot run on a branch here, so its shape is held
// by a test: the signing key is a secret of the environment release (which
// only v* tags may use), install.sh joins checksums.txt before it is
// signed, and the job signs before it attests or publishes, so a signing
// step that stops publishes nothing.
func TestReleaseWorkflowSignsBeforePublishing(t *testing.T) {
	job := releaseJob(t)
	if lineOf(job, "    environment: release") < 0 {
		t.Error("the job release does not run in the environment release")
	}
	tag := lineOf(job, "GITHUB_REF_NAME\" =~ ^v[0-9]+")
	dist := lineOf(job, "make dist")
	join := lineOf(job, "sha256sum install.sh >> dist/checksums.txt")
	sign := lineOf(job, "go run ./scripts/releasesig sign dist/checksums.txt")
	attest := lineOf(job, "actions/attest-build-provenance@")
	publish := lineOf(job, "gh release create")
	if tag < 0 || dist < 0 || join < 0 || sign < 0 || attest < 0 || publish < 0 {
		t.Fatalf("a step is missing: tag %d, dist %d, install.sh %d, sign %d, attest %d, publish %d", tag, dist, join, sign, attest, publish)
	}
	if tag > dist || dist > join || join > sign {
		t.Errorf("want the tag check, make dist, install.sh into checksums.txt, then signing: lines %d, %d, %d, %d", tag, dist, join, sign)
	}
	if sign > attest || sign > publish {
		t.Errorf("the job attests (line %d) or publishes (line %d) before it signs (line %d)", attest, publish, sign)
	}
	if key := lineOf(job, "secrets.RELEASE_SIGNING_KEY"); key < 0 || key > sign || key < join {
		t.Errorf("the key is read at line %d, not in the signing step (line %d)", key, sign)
	}
}
