package install_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const binName = "basalith_linux_amd64"

func requireTools(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("tool missing: %s", tool)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// realKey returns the public key as written in internal/release/cosign.pub.
func realKey(t *testing.T) string {
	return readFile(t, "../../internal/release/cosign.pub")
}

type fixture struct {
	script   string // script path, test key
	witness  string
	pathDir  string // reduced PATH
	srv      *httptest.Server
	files    map[string][]byte // name -> served content
	priv     *ecdsa.PrivateKey
	hits     []string
	scriptIn string
	// mu protects files and hits: the httptest handler reads and writes
	// them while the test changes files or reads hits.
	mu sync.Mutex
}

// set replaces the content served under name.
func (f *fixture) set(name string, b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[name] = b
}

// get returns the content served under name.
func (f *fixture) get(name string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[name]
}

// hitList returns a copy of the paths requested from the server.
func (f *fixture) hitList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hits...)
}

func sha(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// newFixture sets up a version signed by a test key, an http server and a
// script whose public key is replaced by the test one.
func newFixture(t *testing.T, version string) *fixture {
	t.Helper()
	requireTools(t, "sh", "openssl", "curl")
	dir := t.TempDir()
	witness := filepath.Join(dir, "temoin")

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	testPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))

	script := readFile(t, "install.sh")
	real := realKey(t)
	if !strings.Contains(script, real) {
		t.Fatal("the cosign.pub key is missing from the script")
	}
	scriptPath := filepath.Join(dir, "install.sh")
	patched := strings.Replace(script, real, testPEM, 1)
	patched = strings.ReplaceAll(patched, "@MIN_VERSION@", "0.0.1")
	if err := os.WriteFile(scriptPath, []byte(patched), 0o644); err != nil {
		t.Fatal(err)
	}

	bin := []byte("#!/bin/sh\n[ \"$1\" = version ] && exit \"${BASALITH_TEST_VERSION_RC:-0}\"\necho \"$*\" > \"$BASALITH_TEST_WITNESS\"\ncat > \"$BASALITH_TEST_WITNESS.stdin\"\n")
	vtxt := []byte(version + "\n")
	sums := []byte(fmt.Sprintf("%s  %s\n%s  version.txt\n", sha(bin), binName, sha(vtxt)))
	h := sha256.Sum256(sums)
	sig, err := ecdsa.SignASN1(rand.Reader, priv, h[:])
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		script: scriptPath, witness: witness, priv: priv,
		files: map[string][]byte{
			binName:             bin,
			"version.txt":       vtxt,
			"checksums.txt":     sums,
			"checksums.txt.sig": []byte(base64.StdEncoding.EncodeToString(sig) + "\n"),
		},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits = append(f.hits, r.URL.Path)
		name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		body, ok := f.files[name]
		f.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(f.srv.Close)
	f.pathDir = makePath(t, "Linux", "x86_64", true, true)
	return f
}

// makePath builds a reduced PATH: fake uname (Linux), fake id (root, to
// avoid going through sudo) and links to the real tools. Tools on the
// blacklist are omitted.
func makePath(t *testing.T, osName, arch string, sha256sum, openssl bool) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("uname", fmt.Sprintf("#!/bin/sh\ncase \"$1\" in -s) echo %s;; -m) echo %s;; *) echo %s;; esac\n", osName, arch, osName))
	write("id", "#!/bin/sh\necho \"${FAKE_UID:-0}\"\n")
	write("sudo", "#!/bin/sh\necho \"$*\" > \"$BASALITH_TEST_SUDOLOG\"\n")
	tools := []string{"curl", "mktemp", "rm", "cat", "chmod", "tr", "sed", "grep", "awk", "cut", "head", "perl", "shasum"}
	if sha256sum {
		tools = append(tools, "sha256sum")
	}
	if openssl {
		tools = append(tools, "openssl")
	}
	for _, tool := range tools {
		p, err := exec.LookPath(tool)
		if err != nil {
			continue
		}
		if err := os.Symlink(p, filepath.Join(dir, tool)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func (f *fixture) run(t *testing.T, pathDir string, env ...string) (string, error) {
	t.Helper()
	return f.runArgs(t, pathDir, nil, env...)
}

func (f *fixture) runArgs(t *testing.T, pathDir string, args []string, env ...string) (string, error) {
	t.Helper()
	sh, _ := exec.LookPath("sh")
	cmd := exec.Command(sh, append([]string{f.script}, args...)...)
	cmd.Env = append([]string{
		"PATH=" + pathDir,
		"BASALITH_BASE_URL=" + f.srv.URL,
		"BASALITH_TEST_WITNESS=" + f.witness,
		"HOME=" + t.TempDir(),
		"BASALITH_TTY=/dev/null", // /dev/tty does not always exist in CI
		"BASALITH_TEST_SUDOLOG=" + filepath.Join(filepath.Dir(f.witness), "sudolog"),
	}, env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (f *fixture) witnessExists() bool {
	_, err := os.Stat(f.witness)
	return err == nil
}

func TestInstallScript_VerifiesThenExecs(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("tool missing: sha256sum (see TestInstallScript_ShasumFallback)")
	}
	out, err := f.run(t, f.pathDir)
	if err != nil {
		t.Fatalf("failure: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(readFile(t, f.witness)); got != "install" {
		t.Fatalf("the binary must be run with \"install\", got %q", got)
	}
	if !strings.Contains(strings.Join(f.hitList(), " "), "/latest/download/checksums.txt") {
		t.Fatalf("expected the latest version URL, saw %v", f.hitList())
	}
}

func TestInstallScript_ShasumFallback(t *testing.T) {
	requireTools(t, "shasum", "perl")
	f := newFixture(t, "v1.2.3")
	p := makePath(t, "Linux", "x86_64", false, true)
	out, err := f.run(t, p)
	if err != nil {
		t.Fatalf("failure: %v\n%s", err, out)
	}
	if !f.witnessExists() {
		t.Fatal("the binary was not run")
	}
}

func TestInstallScript_SpecificVersion(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	out, err := f.run(t, f.pathDir, "BASALITH_VERSION=1.2.3")
	if err != nil {
		t.Fatalf("failure: %v\n%s", err, out)
	}
	if !strings.Contains(strings.Join(f.hitList(), " "), "/download/v1.2.3/checksums.txt") {
		t.Fatalf("expected a specific version URL, saw %v", f.hitList())
	}
	if !f.witnessExists() {
		t.Fatal("the binary was not run")
	}
}

func TestInstallScript_VersionMismatch(t *testing.T) {
	f := newFixture(t, "v1.2.3") // the server serves v1.2.3 for every request
	out, err := f.run(t, f.pathDir, "BASALITH_VERSION=v1.2.4")
	if err == nil || f.witnessExists() {
		t.Fatalf("different served version: expected a stop\n%s", out)
	}
	if !strings.Contains(out, "does not match") {
		t.Fatalf("expected message, got: %s", out)
	}
}

func TestInstallScript_BadVersionFormat(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	for _, v := range []string{"1.2", "../x", "1.2.3-rc1", "1.2.3\nx", "$(id)", "01.2.3", "1234567890.0.0"} {
		out, err := f.run(t, f.pathDir, "BASALITH_VERSION="+v)
		if err == nil || f.witnessExists() {
			t.Fatalf("%q must be refused\n%s", v, out)
		}
		if len(f.hitList()) != 0 {
			t.Fatalf("%q: nothing may be downloaded, saw %v", v, f.hitList())
		}
	}
}

func TestInstallScript_BadSignature(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	// Signature from another key.
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	h := sha256.Sum256(f.get("checksums.txt"))
	sig, _ := ecdsa.SignASN1(rand.Reader, other, h[:])
	f.set("checksums.txt.sig", []byte(base64.StdEncoding.EncodeToString(sig)))
	out, err := f.run(t, f.pathDir)
	if err == nil || f.witnessExists() {
		t.Fatalf("wrong signature: expected a stop\n%s", out)
	}
	if !strings.Contains(out, "invalid signature") {
		t.Fatalf("expected the \"invalid signature\" message, got: %s", out)
	}
	for _, h := range f.hitList() {
		if strings.HasSuffix(h, binName) {
			t.Fatal("the binary must not be downloaded before the check")
		}
	}
}

func TestInstallScript_BadChecksum(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	f.set(binName, []byte("#!/bin/sh\necho piege > \"$BASALITH_TEST_WITNESS\"\n"))
	out, err := f.run(t, f.pathDir)
	if err == nil || f.witnessExists() {
		t.Fatalf("wrong checksum: expected a stop\n%s", out)
	}
	if !strings.Contains(out, "wrong checksum") {
		t.Fatalf("expected message, got: %s", out)
	}
}

func TestInstallScript_BinaryNotListed(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	vtxt := f.get("version.txt")
	sums := []byte(fmt.Sprintf("%s  version.txt\n", sha(vtxt)))
	h := sha256.Sum256(sums)
	sig, _ := ecdsa.SignASN1(rand.Reader, f.priv, h[:])
	f.set("checksums.txt", sums)
	f.set("checksums.txt.sig", []byte(base64.StdEncoding.EncodeToString(sig)))
	out, err := f.run(t, f.pathDir)
	if err == nil || f.witnessExists() {
		t.Fatalf("binary missing from checksums.txt: expected a stop\n%s", out)
	}
}

func TestInstallScript_BadVersionTxtChecksum(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	f.set("version.txt", []byte("v9.9.9\n"))
	out, err := f.run(t, f.pathDir)
	if err == nil || f.witnessExists() {
		t.Fatalf("modified version.txt: expected a stop\n%s", out)
	}
}

func TestInstallScript_MissingTools(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	p := makePath(t, "Linux", "x86_64", true, false)
	out, err := f.run(t, p)
	if err == nil || f.witnessExists() {
		t.Fatalf("missing openssl: expected a stop\n%s", out)
	}
	if !strings.Contains(out, "sudo apt install openssl") {
		t.Fatalf("the message must name the package, got: %s", out)
	}
}

func TestInstallScript_KeyFileMatches(t *testing.T) {
	script := readFile(t, "install.sh")
	if !strings.Contains(script, realKey(t)) {
		t.Fatal("the install.sh key differs from internal/release/cosign.pub")
	}
}

func TestInstallScript_UnsupportedArch(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	for _, c := range []struct{ os, arch string }{{"Linux", "armv7l"}, {"Darwin", "arm64"}} {
		p := makePath(t, c.os, c.arch, true, true)
		out, err := f.run(t, p)
		if err == nil || f.witnessExists() {
			t.Fatalf("%s/%s: refusal expected\n%s", c.os, c.arch, out)
		}
		if len(f.hitList()) != 0 {
			t.Fatalf("%s/%s: nothing may be downloaded", c.os, c.arch)
		}
	}
}

func (f *fixture) patchScript(t *testing.T, old, new string) {
	t.Helper()
	p := readFile(t, f.script)
	if !strings.Contains(p, old) {
		t.Fatalf("%q missing from the script", old)
	}
	if err := os.WriteFile(f.script, []byte(strings.Replace(p, old, new, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstallScript_NoTerminal(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	sh, _ := exec.LookPath("sh")
	cmd := exec.Command(sh, f.script)
	cmd.Env = []string{"PATH=" + f.pathDir, "BASALITH_BASE_URL=" + f.srv.URL, "BASALITH_TEST_WITNESS=" + f.witness}
	cmd.SysProcAttr = noTTYAttr() // no controlling terminal: /dev/tty fails
	out, err := cmd.CombinedOutput()
	if err == nil || f.witnessExists() || !strings.Contains(string(out), "no terminal") {
		t.Fatalf("expected \"no terminal\"\n%s", out)
	}
	if len(f.hitList()) != 0 {
		t.Fatalf("nothing may be downloaded, saw %v", f.hitList())
	}
}

func TestInstallScript_ForwardsArgs(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	out, err := f.runArgs(t, f.pathDir, []string{"--domain", "db.exemple.com"})
	if err != nil {
		t.Fatalf("failure: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(readFile(t, f.witness)); got != "install --domain db.exemple.com" {
		t.Fatalf("arguments non transmis : %q", got)
	}
}

func TestInstallScript_MinVersionPlaceholder(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	f.patchScript(t, "MIN_VERSION='0.0.1'", "MIN_VERSION='@MIN_VERSION@'")
	out, err := f.run(t, f.pathDir)
	if err == nil || f.witnessExists() || len(f.hitList()) != 0 {
		t.Fatalf("placeholder not substituted: expected a failure without request (%v)\n%s", f.hitList(), out)
	}
}

func TestInstallScript_LatestBelowMin(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	f.patchScript(t, "MIN_VERSION='0.0.1'", "MIN_VERSION='1.2.4'")
	out, err := f.run(t, f.pathDir)
	if err == nil || f.witnessExists() {
		t.Fatalf("served version < MIN_VERSION: expected a failure\n%s", out)
	}
	for _, h := range f.hitList() {
		if strings.HasSuffix(h, binName) {
			t.Fatal("the binary must never be downloaded")
		}
	}
}

func TestInstallScript_MinVersionNumericCompare(t *testing.T) {
	f := newFixture(t, "v1.10.0")
	f.patchScript(t, "MIN_VERSION='0.0.1'", "MIN_VERSION='1.9.0'")
	if out, err := f.run(t, f.pathDir); err != nil {
		t.Fatalf("1.10.0 >= 1.9.0: expected success: %v\n%s", err, out)
	}
	g := newFixture(t, "v1.9.0")
	g.patchScript(t, "MIN_VERSION='0.0.1'", "MIN_VERSION='1.10.0'")
	if out, err := g.run(t, g.pathDir); err == nil {
		t.Fatalf("1.9.0 < 1.10.0: expected a failure\n%s", out)
	}
}

func TestInstallScript_ExplicitOlderThanMinWarns(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	f.patchScript(t, "MIN_VERSION='0.0.1'", "MIN_VERSION='1.5.0'")
	out, err := f.run(t, f.pathDir, "BASALITH_VERSION=1.2.3")
	if err != nil || !f.witnessExists() {
		t.Fatalf("version explicite : installation attendue : %v\n%s", err, out)
	}
	if !strings.Contains(out, "older than") {
		t.Fatalf("expected a warning, got: %s", out)
	}
}

func TestInstallScript_LatestDownloadsBinaryFromServedVersion(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	if out, err := f.run(t, f.pathDir); err != nil {
		t.Fatalf("failure: %v\n%s", err, out)
	}
	if !strings.Contains(strings.Join(f.hitList(), " "), "/download/v1.2.3/"+binName) {
		t.Fatalf("expected the binary under /download/v1.2.3/, saw %v", f.hitList())
	}
}

func TestInstallScript_BaseURLScheme(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	out, err := f.run(t, f.pathDir, "BASALITH_BASE_URL=ftp://x")
	if err == nil || len(f.hitList()) != 0 {
		t.Fatalf("expected the scheme to be refused\n%s", out)
	}
}

func TestInstallScript_NoexecTmp(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	out, err := f.run(t, f.pathDir, "BASALITH_TEST_VERSION_RC=126")
	if err == nil || f.witnessExists() || !strings.Contains(out, "noexec") {
		t.Fatalf("noexec message expected\n%s", out)
	}
}

func TestInstallScript_VersionTxtNotListed(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	sums := []byte(fmt.Sprintf("%s  %s\n", sha(f.get(binName)), binName))
	h := sha256.Sum256(sums)
	sig, _ := ecdsa.SignASN1(rand.Reader, f.priv, h[:])
	f.set("checksums.txt", sums)
	f.set("checksums.txt.sig", []byte(base64.StdEncoding.EncodeToString(sig)))
	out, err := f.run(t, f.pathDir)
	if err == nil || f.witnessExists() || !strings.Contains(out, "version.txt is not listed") {
		t.Fatalf("missing version.txt: expected a stop\n%s", out)
	}
}

func TestInstallScript_SudoBranch(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	out, err := f.run(t, f.pathDir, "FAKE_UID=1000")
	if err != nil {
		t.Fatalf("failure: %v\n%s", err, out)
	}
	got := strings.TrimSpace(readFile(t, filepath.Join(filepath.Dir(f.witness), "sudolog")))
	if !strings.HasSuffix(got, "/"+binName+" install") {
		t.Fatalf("sudo must run the binary with install, got %q", got)
	}
}

func TestInstallScript_BigVersionAccepted(t *testing.T) {
	f := newFixture(t, "v999999999.0.0")
	out, err := f.run(t, f.pathDir, "BASALITH_VERSION=999999999.0.0")
	if err != nil || !f.witnessExists() {
		t.Fatalf("999999999.0.0 must be accepted: %v\n%s", err, out)
	}
}

func TestInstallScript_InstallerStdinIsTTY(t *testing.T) {
	f := newFixture(t, "v1.2.3")
	tty := filepath.Join(t.TempDir(), "fake-tty")
	if err := os.WriteFile(tty, []byte("terminal-content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := f.run(t, f.pathDir, "BASALITH_TTY="+tty); err != nil {
		t.Fatalf("failure: %v\n%s", err, out)
	}
	if got := readFile(t, f.witness+".stdin"); got != "terminal-content\n" {
		t.Fatalf("the installer must read BASALITH_TTY on its input, got %q", got)
	}
}
