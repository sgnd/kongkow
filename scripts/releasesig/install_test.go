//go:build !windows

package main

// These tests run install.sh itself, with a stand-in curl that serves a
// release from a folder, and with only the checking program under test on
// PATH. Nothing reaches the network.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func readScript(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(installScript)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// withKey is install.sh trusting pub.
func withKey(t *testing.T, pub string) string {
	t.Helper()
	s := readScript(t)
	if !keysLine.MatchString(s) {
		t.Fatal(`install.sh has no KEYS="..." line`)
	}
	return keysLine.ReplaceAllLiteralString(s, `KEYS="`+pub+`"`)
}

// the programs install.sh may use, besides the one that checks a signature
var installTools = []string{"sh", "tar", "gzip", "uname", "tr", "grep", "cut", "awk", "sed", "head", "wc", "cat",
	"mktemp", "rm", "cp", "mv", "chmod", "mkdir", "sha256sum", "shasum", "env", "basename", "dirname"}

// checkers are the programs install.sh can check a signature with.
var checkers = []string{"openssl", "perl"}

// canCheck: this computer's copy of the program can check an Ed25519
// signature (macOS's own openssl, LibreSSL, cannot).
func canCheck(checker string) bool {
	p, err := exec.LookPath(checker)
	if err != nil {
		return false
	}
	if checker == "openssl" {
		out, _ := exec.Command(p, "pkeyutl", "-help").CombinedOutput()
		return bytes.Contains(out, []byte("-rawin"))
	}
	return exec.Command(p, "-MMath::BigInt", "-MDigest::SHA", "-MMIME::Base64", "-e", "1").Run() == nil
}

// noChecker skips a test on a computer that cannot check a signature; in
// CI, where one always can, a green run must mean the check ran.
func noChecker(t *testing.T) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Fatal("neither OpenSSL 3 nor perl with Math::BigInt is here: the signature check was not tested")
	}
	t.Skip("neither OpenSSL 3 nor perl with Math::BigInt is on this computer")
}

type release struct {
	archive []byte
	sums    string
	sig     string // "" = the release has no checksums.txt.sig
}

func archiveFile() string { return "kongkow_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz" }

// newRelease is release tag for this computer whose kongkow is a script
// that prints mark.
func newRelease(t *testing.T, tag, mark string) release {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("#!/bin/sh\necho " + mark + "\n")
	if err := tw.WriteHeader(&tar.Header{Name: "kongkow", Mode: 0o755, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return release{archive: buf.Bytes(), sums: versionLine(tag, "2026-12-22") + hex.EncodeToString(sum[:]) + "  " + archiveFile() + "\n"}
}

func signed(t *testing.T, priv string, rel release) release {
	t.Helper()
	line, err := signLine(priv, []byte(rel.sums))
	if err != nil {
		t.Fatal(err)
	}
	rel.sig = line
	return rel
}

// runInstall runs script against rel with only checker (and the plain
// tools) on PATH. It returns what the script printed, whether it ended
// well, and what it installed ("" = nothing).
func runInstall(t *testing.T, script string, rel release, checker string, env ...string) (output string, ok bool, installed string) {
	t.Helper()
	cmd, dest := installCmd(t, script, rel, checker, env...)
	b, err := cmd.CombinedOutput()
	got, _ := os.ReadFile(filepath.Join(dest, "kongkow"))
	return string(b), err == nil, string(got)
}

// installCmd is the command runInstall runs, not started, and the folder it
// installs to. The stand-in curl writes each call's words, one call a line,
// to curl.log in the command's folder, and draws a bar when asked for one.
func installCmd(t *testing.T, script string, rel release, checker string, env ...string) (*exec.Cmd, string) {
	t.Helper()
	dir := t.TempDir()
	served, bin, dest := filepath.Join(dir, "release"), filepath.Join(dir, "bin"), filepath.Join(dir, "dest")
	for _, d := range []string{served, bin, dest} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(served, archiveFile()), string(rel.archive), 0o644)
	write(filepath.Join(served, "checksums.txt"), rel.sums, 0o644)
	if rel.sig != "" {
		write(filepath.Join(served, "checksums.txt.sig"), rel.sig, 0o644)
	}
	// curl: the last word is the URL, -o names the file; a file the
	// release does not have fails as curl -f does on a 404
	write(filepath.Join(bin, "curl"), `#!/bin/sh
printf '%s\n' "$*" >>"$SERVED/../curl.log"
out=
proto=
redir=
bar=
while [ $# -gt 1 ]; do
  [ "$1" = -o ] && out=$2
  [ "$1" = --proto ] && proto=$2
  [ "$1" = --proto-redir ] && redir=$2
  [ "$1" = --progress-bar ] && bar=yes
  shift
done
[ -n "$bar" ] && printf '%s\n' '######################################## 100.0%' >&2
# install.sh must ask for HTTPS only, also after a redirect
[ "$proto" = =https ] && [ "$redir" = =https ] || exit 1
case $1 in https://*) ;; *) exit 1 ;; esac
[ -n "$out" ] && [ -f "$SERVED/${1##*/}" ] || exit 22
cp "$SERVED/${1##*/}" "$out"
`, 0o755)
	for _, tool := range append(append([]string{}, installTools...), checker) {
		if p, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
				t.Fatal(err)
			}
		}
	}
	path := filepath.Join(dir, "install.sh")
	write(path, script, 0o644)
	cmd := exec.Command("/bin/sh", path)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + bin, "HOME=" + dir, "SHELL=/bin/sh", "KONGKOW_INSTALL_DIR=" + dest,
		"SERVED=" + served, "TMPDIR=" + dir}, env...)
	return cmd, dest
}

func TestInstallScriptChecksTheSignature(t *testing.T) {
	pub, priv, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	_, other, _ := newKey()
	script := withKey(t, pub)
	ran := 0
	for _, checker := range checkers {
		if !canCheck(checker) {
			continue
		}
		ran++
		good := signed(t, priv, newRelease(t, "v0.4.0", "good"))

		// someone who can write the release's files replaces the archive
		// and checksums.txt together; they cannot sign the new one
		replaced := newRelease(t, "v0.4.0", "replaced")
		replaced.sig = good.sig

		// the archive alone is replaced: the signature holds, the
		// checksum does not
		tampered := good
		tampered.archive = newRelease(t, "v0.4.0", "tampered").archive

		foreign := signed(t, other, newRelease(t, "v0.4.0", "foreign"))
		unsigned := newRelease(t, "v0.4.0", "unsigned")
		junk := newRelease(t, "v0.4.0", "junk")
		junk.sig = "hello\n"

		two := newRelease(t, "v0.4.0", "two")
		two.sig = signed(t, other, two).sig + signed(t, priv, two).sig

		crlf := signed(t, priv, newRelease(t, "v0.4.0", "crlf"))
		crlf.sig = strings.TrimSuffix(crlf.sig, "\n") + "\r\n"

		noVersion := newRelease(t, "v0.4.0", "no version")
		noVersion.sums = noVersion.sums[strings.IndexByte(noVersion.sums, '\n')+1:]
		noVersion = signed(t, priv, noVersion)

		for _, c := range []struct {
			name    string
			rel     release
			env     []string
			install bool
			say     string // what a refusal must say
		}{
			{"a signed release installs", good, nil, true, ""},
			{"a signed release asked for by version", good, []string{"KONGKOW_VERSION=v0.4.0"}, true, ""},
			{"a version without its v", good, []string{"KONGKOW_VERSION=0.4.0"}, true, ""},
			{"one signature of two is ours", two, nil, true, ""},
			{"Windows line ends", crlf, nil, true, ""},
			{"archive and checksums.txt replaced together", replaced, nil, false, "not signed with the kongkow project's key"},
			{"the archive replaced", tampered, nil, false, "does not match checksums.txt"},
			{"signed by another key", foreign, nil, false, "not signed with the kongkow project's key"},
			{"no signature file", unsigned, nil, false, "has no signature"},
			{"an unsigned release asked for by version", unsigned, []string{"KONGKOW_VERSION=v0.4.0"}, false, "has no signature"},
			{"a signature file without a signature", junk, nil, false, "has no signature"},
			{"a signed release under another version", good, []string{"KONGKOW_VERSION=v0.5.0"}, false, "holds kongkow v0.4.0"},
			{"a signed release that names no version", noVersion, nil, false, "does not name its version"},
		} {
			t.Run(checker+"/"+c.name, func(t *testing.T) {
				out, ok, installed := runInstall(t, script, c.rel, checker, c.env...)
				if c.install {
					if !ok || !strings.Contains(installed, "echo") {
						t.Fatalf("not installed (ok=%v):\n%s", ok, out)
					}
					return
				}
				if ok || installed != "" {
					t.Fatalf("installed %q (ok=%v), want a refusal:\n%s", installed, ok, out)
				}
				if !strings.Contains(out, c.say) || !strings.Contains(out, "nothing was installed") {
					t.Errorf("the refusal does not say %q and \"nothing was installed\":\n%s", c.say, out)
				}
			})
		}
	}
	if ran == 0 {
		noChecker(t)
	}
}

// The install.sh of the repository, before the maintainer puts the release
// key in, refuses every release that needs a signature, and says why.
func TestInstallScriptWithoutAReleaseKey(t *testing.T) {
	_, priv, _ := newKey()
	rel := signed(t, priv, newRelease(t, "v0.4.0", "good"))
	for _, script := range []string{withKey(t, ""), withKey(t, "RELEASE-PUBLIC-KEY")} {
		out, ok, installed := runInstall(t, script, rel, "perl")
		if ok || installed != "" {
			t.Fatalf("installed without a release key:\n%s", out)
		}
		if !strings.Contains(out, "release key is not set yet") || !strings.Contains(out, "nothing was installed") {
			t.Errorf("the refusal does not say that the release key is not set yet:\n%s", out)
		}
	}
}

// A computer with no program to check a signature installs nothing.
func TestInstallScriptWithoutAChecker(t *testing.T) {
	pub, priv, _ := newKey()
	rel := signed(t, priv, newRelease(t, "v0.4.0", "good"))
	out, ok, installed := runInstall(t, withKey(t, pub), rel, "no-such-program")
	if ok || installed != "" {
		t.Fatalf("installed without checking the signature:\n%s", out)
	}
	if !strings.Contains(out, "OpenSSL") || !strings.Contains(out, "perl") || !strings.Contains(out, "nothing was installed") {
		t.Errorf("the refusal does not name OpenSSL and perl:\n%s", out)
	}
}

// unsignedLine is a line of the UNSIGNED list of install.sh: a release made
// before releases were signed, and the sha256 of its checksums.txt (or the
// placeholder until it is filled in).
var unsignedLine = regexp.MustCompile(`(?m)^(v\d+\.\d+\.\d+) (` + placeholderPin + `|[0-9a-f]{64})$`)

// Releases up to v0.3.0 were never signed. install.sh knows the
// checksums.txt each of them was released with, and installs one, asked
// for by version, only with exactly that file. While a pin is still the
// placeholder, that release is refused.
func TestInstallScriptOldReleases(t *testing.T) {
	pub, _, _ := newKey()
	script := withKey(t, pub)
	lines := unsignedLine.FindAllStringSubmatch(script, -1)
	var versions []string
	for _, l := range lines {
		versions = append(versions, l[1])
	}
	if want := []string{"v0.0.1", "v0.1.0", "v0.1.1", "v0.2.0", "v0.3.0"}; strings.Join(versions, " ") != strings.Join(want, " ") {
		t.Fatalf("install.sh lists the unsigned releases %v, want %v", versions, want)
	}
	for _, l := range lines {
		v, pin := l[1], l[2]
		if pin == placeholderPin {
			rel := newRelease(t, v, "stand-in")
			out, ok, installed := runInstall(t, script, rel, "no-such-program", "KONGKOW_VERSION="+v)
			if ok || installed != "" || !strings.Contains(out, "does not know the checksums.txt kongkow "+v) {
				t.Errorf("%s without its pin: want a refusal (ok=%v):\n%s", v, ok, out)
			}
			continue
		}
		sums, err := os.ReadFile(filepath.Join("testdata", v, "checksums.txt"))
		if err != nil {
			t.Fatalf("%s is pinned in install.sh, but its published checksums.txt is not in testdata: %v", v, err)
		}
		if got := sha256.Sum256(sums); hex.EncodeToString(got[:]) != pin {
			t.Fatalf("%s: install.sh pins %s, testdata/%s/checksums.txt has %x", v, pin, v, got)
		}
		rel := newRelease(t, v, "stand-in")
		// the published checksums.txt: the pin holds, and the stand-in
		// archive then fails the checksum, one step later
		rel.sums = string(sums)
		out, ok, installed := runInstall(t, script, rel, "no-such-program", "KONGKOW_VERSION="+v)
		if ok || installed != "" || !strings.Contains(out, "does not match checksums.txt") {
			t.Errorf("%s with its own checksums.txt: want the pin accepted and the archive refused (ok=%v):\n%s", v, ok, out)
		}
		// the same files served as the newest release: v0.3.0 passes the
		// pin, an older one is refused before the archive is read
		out, ok, installed = runInstall(t, script, rel, "no-such-program")
		want := "older than v0.3.0"
		if v == "v0.3.0" {
			want = "does not match checksums.txt"
		}
		if ok || installed != "" || !strings.Contains(out, want) {
			t.Errorf("%s as the newest release: want %q (ok=%v):\n%s", v, want, ok, out)
		}
		// the release's files replaced together: the pin refuses them
		own := newRelease(t, v, "replaced")
		out, ok, installed = runInstall(t, script, own, "no-such-program", "KONGKOW_VERSION="+v)
		if ok || installed != "" || !strings.Contains(out, "is not the checksums.txt kongkow "+v) {
			t.Errorf("%s with another checksums.txt: want a refusal (ok=%v):\n%s", v, ok, out)
		}
	}
}

// A version that is not a version word stops before any download.
func TestInstallScriptRefusesAStrangeVersion(t *testing.T) {
	pub, priv, _ := newKey()
	rel := signed(t, priv, newRelease(t, "v0.4.0", "good"))
	for _, v := range []string{"../v0.4.0", "v0.4.0/x", "-v1", "v1 2"} {
		out, ok, installed := runInstall(t, withKey(t, pub), rel, "perl", "KONGKOW_VERSION="+v)
		if ok || installed != "" || !strings.Contains(out, "is not a kongkow version") {
			t.Errorf("KONGKOW_VERSION=%q: want a refusal (ok=%v):\n%s", v, ok, out)
		}
	}
}

// withPin is script with the pin of the unsigned release version replaced
// by the sha256 of sums, so that a stand-in release made in the test
// installs through the pin.
func withPin(t *testing.T, script, version, sums string) string {
	t.Helper()
	pin := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(version) + ` (` + placeholderPin + `|[0-9a-f]{64})$`)
	if !pin.MatchString(script) {
		t.Fatalf("install.sh has no pin line for %s", version)
	}
	sum := sha256.Sum256([]byte(sums))
	return pin.ReplaceAllLiteralString(script, version+" "+hex.EncodeToString(sum[:]))
}

// Until the first signed release, the newest release is v0.3.0, which has no
// signature. It installs through its pinned checksums.txt whether a version
// is asked for or not, with the release key on the KEYS line or without it.
func TestInstallScriptNewestUnsignedRelease(t *testing.T) {
	pub, _, _ := newKey()
	rel := newRelease(t, "v0.3.0", "v0.3.0")
	for name, keys := range map[string]string{"with a release key": pub, "without a release key": ""} {
		script := withPin(t, withKey(t, keys), "v0.3.0", rel.sums)
		for _, env := range [][]string{nil, {"KONGKOW_VERSION=v0.3.0"}} {
			out, ok, installed := runInstall(t, script, rel, "no-such-program", env...)
			if !ok || !strings.Contains(installed, "echo v0.3.0") {
				t.Errorf("%s, %v: not installed (ok=%v):\n%s", name, env, ok, out)
			}
			if !strings.Contains(out, "has no signature") {
				t.Errorf("%s, %v: the install does not say the release has no signature:\n%s", name, env, out)
			}
		}
		// the archive and checksums.txt replaced together: the pin refuses
		// them
		own := newRelease(t, "v0.3.0", "replaced")
		out, ok, installed := runInstall(t, script, own, "no-such-program", "KONGKOW_VERSION=v0.3.0")
		if ok || installed != "" || !strings.Contains(out, "is not the checksums.txt kongkow v0.3.0") {
			t.Errorf("%s: v0.3.0 with another checksums.txt was not refused (ok=%v):\n%s", name, ok, out)
		}
		// the archive replaced: the pinned checksums.txt refuses it
		tampered := rel
		tampered.archive = newRelease(t, "v0.3.0", "tampered").archive
		out, ok, installed = runInstall(t, script, tampered, "no-such-program")
		if ok || installed != "" || !strings.Contains(out, "does not match checksums.txt") {
			t.Errorf("%s: a replaced archive of v0.3.0 was not refused (ok=%v):\n%s", name, ok, out)
		}
	}
}

// With no version asked for, the newest release must not be older than the
// newest unsigned release install.sh knows: older files served as the newest
// release are refused. Asked for by version, an older release installs.
func TestInstallScriptRefusesAnOlderNewestRelease(t *testing.T) {
	pub, priv, _ := newKey()
	old := newRelease(t, "v0.2.0", "v0.2.0")
	script := withPin(t, withKey(t, pub), "v0.2.0", old.sums)
	out, ok, installed := runInstall(t, script, old, "no-such-program")
	if ok || installed != "" || !strings.Contains(out, "older than v0.3.0") || !strings.Contains(out, "nothing was installed") {
		t.Errorf("v0.2.0 served as the newest release: want a refusal (ok=%v):\n%s", ok, out)
	}
	out, ok, installed = runInstall(t, script, old, "no-such-program", "KONGKOW_VERSION=v0.2.0")
	if !ok || !strings.Contains(installed, "echo v0.2.0") {
		t.Errorf("v0.2.0 asked for by version: not installed (ok=%v):\n%s", ok, out)
	}
	if !canCheck("perl") {
		noChecker(t)
	}
	signedOld := signed(t, priv, newRelease(t, "v0.2.0", "signed v0.2.0"))
	out, ok, installed = runInstall(t, withKey(t, pub), signedOld, "perl")
	if ok || installed != "" || !strings.Contains(out, "older than v0.3.0") {
		t.Errorf("a signed v0.2.0 served as the newest release: want a refusal (ok=%v):\n%s", ok, out)
	}
	for _, tag := range []string{"v0.3.1", "v0.10.0", "v1.0.0"} {
		out, ok, _ = runInstall(t, withKey(t, pub), signed(t, priv, newRelease(t, tag, tag)), "perl")
		if !ok {
			t.Errorf("a signed %s served as the newest release: not installed:\n%s", tag, out)
		}
	}
}

// install.sh draws curl's progress bar for the archive when stderr is a
// terminal, and only then: piped to a file or a log, as here, it prints its
// own lines and no progress noise, and asks curl for none.
func TestInstallScriptProgressOnlyOnATerminal(t *testing.T) {
	pub, priv, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	script := withKey(t, pub)
	checker := ""
	for _, c := range checkers {
		if canCheck(c) {
			checker = c
			break
		}
	}
	if checker == "" {
		noChecker(t)
		return
	}
	rel := signed(t, priv, newRelease(t, "v0.4.0", "good"))
	bar := regexp.MustCompile(`#{4}|\d+(\.\d)?%`)

	cmd, dest := installCmd(t, script, rel, checker)
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("not installed: %v\n%s", err, b)
	}
	if bar.Match(b) {
		t.Errorf("a run without a terminal printed progress:\n%s", b)
	}
	calls := readLog(t, cmd.Dir)
	for _, c := range calls {
		if strings.Contains(c, "--progress-bar") || !strings.Contains(c, "-fsSL") {
			t.Errorf("a run without a terminal asked curl for progress: %s", c)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "kongkow")); len(got) == 0 || len(calls) < 3 {
		t.Fatalf("installed %q after %d downloads", got, len(calls))
	}

	// the same on a terminal, made by script(1): the archive, and only the
	// archive, gets the bar
	var argv []string
	cmd, _ = installCmd(t, script, rel, checker)
	switch runtime.GOOS {
	case "darwin":
		argv = []string{"-q", "/dev/null", "/bin/sh", cmd.Args[1]}
	case "linux":
		argv = []string{"-qec", "/bin/sh " + cmd.Args[1], "/dev/null"}
	}
	path, err := exec.LookPath("script")
	if argv == nil || err != nil {
		t.Skip("no script(1) here to give install.sh a terminal")
	}
	cmd.Path, cmd.Args = path, append([]string{"script"}, argv...)
	if b, err := cmd.CombinedOutput(); err != nil || !bar.Match(b) {
		t.Fatalf("a run on a terminal showed no progress (err %v):\n%s", err, b)
	}
	for _, c := range readLog(t, cmd.Dir) {
		if archive := strings.HasSuffix(c, "/"+archiveFile()); archive != strings.Contains(c, "--progress-bar") {
			t.Errorf("on a terminal, progress for the archive only: %s", c)
		}
	}
}

// readLog is the stand-in curl's calls in dir, one a line.
func readLog(t *testing.T, dir string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "curl.log"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}
