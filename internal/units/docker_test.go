package units_test

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

const (
	dockerVersion = "docker version --format {{.Server.Version}}"
	aptLock       = "apt-get -o DPkg::Lock::Timeout=120 "
)

// dockerSim simulates a machine: answer replies to the commands, ver gives the
// successive replies of "docker version".
type dockerSim struct {
	mu     sync.Mutex
	lines  []string
	envs   map[string][]string
	vers   []verResp
	answer func(line string) (system.Result, error)
	// root: when set, curl writes the key under it, as the real one would.
	root string
}

type verResp struct {
	out string
	err error
}

func (d *dockerSim) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	line := c.Name + " " + strings.Join(c.Args, " ")
	d.lines = append(d.lines, line)
	if d.envs == nil {
		d.envs = map[string][]string{}
	}
	d.envs[line] = c.Env
	if d.root != "" && strings.HasPrefix(line, "curl ") {
		_ = os.MkdirAll(d.root+"/etc/apt/keyrings", 0o755)
		_ = os.WriteFile(d.root+"/etc/apt/keyrings/docker.asc", []byte("fetched key"), 0o644)
	}
	if line == dockerVersion {
		v := d.vers[0]
		if len(d.vers) > 1 {
			d.vers = d.vers[1:]
		}
		return ok(v.out), v.err
	}
	if d.answer != nil {
		return d.answer(line)
	}
	return system.Result{}, nil
}

func (d *dockerSim) arch(line string) (system.Result, bool) {
	if line == "dpkg --print-architecture" {
		return ok("amd64\n"), true
	}
	return system.Result{}, false
}

const dockerFPR = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"

const gpgShow = "gpg --batch --no-tty --show-keys --with-colons /etc/apt/keyrings/docker.asc"

// distroQuery asks dpkg whether the distribution's Docker packages are there.
const distroQuery = "dpkg-query -W -f=${Package} ${db:Status-Abbrev}\n docker.io containerd runc"

// pkgQuery asks dpkg which of Docker's packages are there before installing.
const pkgQuery = "dpkg-query -W -f=${Package} ${db:Status-Abbrev}\n docker-ce docker-ce-cli containerd.io docker-buildx-plugin"

var dockerCE = []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin"}

// gpgOK answers gpg with the right fingerprint; arch answers dpkg.
func (d *dockerSim) base(l string) (system.Result, bool) {
	if l == gpgShow {
		return ok("pub:-:4096:1:8D81803C0EBFCD88:1:::-:::scESCA::::::23::0:\nfpr:::::::::" + strings.ToLower(dockerFPR) + ":\nuid:::::::::Docker Release:\n"), true
	}
	return d.arch(l)
}

var absent = verResp{err: &exec.Error{Name: "docker", Err: exec.ErrNotFound}}

func TestEnsureDocker_AlreadyPresent(t *testing.T) {
	d := &dockerSim{vers: []verResp{{out: "27.3.1\n"}}}
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Equal(t, "Docker 27.3.1 already installed", rep.Status)
	assert.Equal(t, []string{dockerVersion}, d.lines)
}

func TestEnsureDocker_OfficialRepo(t *testing.T) {
	root := t.TempDir()
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}}
	d.answer = func(l string) (system.Result, error) {
		r, _ := d.base(l)
		return r, nil
	}
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Equal(t, "Docker 27.3.1 installed", rep.Status)
	assert.Equal(t, dockerCE, rep.Packages)
	assert.True(t, rep.WroteSource)
	assert.True(t, rep.WroteKey)
	assert.Equal(t, []string{
		dockerVersion,
		distroQuery,
		aptLock + "install -y --no-install-recommends ca-certificates curl gnupg",
		"install -m 0755 -d /etc/apt/keyrings",
		"curl -fsSL --max-time 30 -o /etc/apt/keyrings/docker.asc https://download.docker.com/linux/ubuntu/gpg",
		"chmod a+r /etc/apt/keyrings/docker.asc",
		gpgShow,
		"dpkg --print-architecture",
		aptLock + "update",
		aptLock + "update",
		pkgQuery,
		aptLock + "install -y --no-install-recommends docker-ce docker-ce-cli containerd.io docker-buildx-plugin",
		"systemctl enable --now docker",
		dockerVersion,
	}, d.lines)
	for _, l := range d.lines {
		if strings.HasPrefix(l, "apt-get") {
			assert.Contains(t, d.envs[l], "DEBIAN_FRONTEND=noninteractive", l)
		}
	}
	src, err := os.ReadFile(root + "/etc/apt/sources.list.d/docker.sources")
	require.NoError(t, err)
	assert.Equal(t, "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nArchitectures: amd64\nSigned-By: /etc/apt/keyrings/docker.asc\n", string(src))
	st, _ := os.Stat(root + "/etc/apt/sources.list.d/docker.sources")
	assert.Equal(t, os.FileMode(0o644), st.Mode().Perm())
}

const noRelease = "E: The repository 'https://download.docker.com/linux/ubuntu resolute Release' does not have a Release file.\n"

func fallbackSim(candidate string, updateStdout bool) *dockerSim {
	d := &dockerSim{vers: []verResp{absent, {out: "26.1.3\n"}}}
	updates := 0
	d.answer = func(l string) (system.Result, error) {
		if r, ok := d.base(l); ok {
			return r, nil
		}
		switch l {
		case aptLock + "update":
			updates++
			// The first one runs before the source is written.
			if updates == 2 {
				res := system.Result{Stderr: []byte(strings.ToUpper(noRelease[:1]) + noRelease[1:])}
				if updateStdout {
					res = system.Result{Stdout: []byte(noRelease)}
				}
				return res, &system.ExitError{Code: 100}
			}
		case "apt-cache policy docker.io":
			return ok("docker.io:\n  Installed: (none)\n  Candidate: " + candidate + "\n"), nil
		}
		return system.Result{}, nil
	}
	return d
}

func TestEnsureDocker_FallbackDistroPackage(t *testing.T) {
	for _, onStdout := range []bool{false, true} {
		root := t.TempDir()
		d := fallbackSim("1:26.1.3-0ubuntu1", onStdout)
		d.root = root
		rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "resolute")
		require.NoError(t, err)
		assert.Equal(t, "Docker 26.1.3 installed", rep.Status)
		// The docker.io fallback is recorded like docker-ce; the abandoned
		// source and the key Basalith fetched for it are gone.
		assert.Equal(t, []string{"docker.io"}, rep.Packages)
		assert.False(t, rep.WroteSource)
		assert.False(t, rep.WroteKey)
		assert.Equal(t, []string{
			dockerVersion,
			distroQuery,
			aptLock + "install -y --no-install-recommends ca-certificates curl gnupg",
			"install -m 0755 -d /etc/apt/keyrings",
			"curl -fsSL --max-time 30 -o /etc/apt/keyrings/docker.asc https://download.docker.com/linux/ubuntu/gpg",
			"chmod a+r /etc/apt/keyrings/docker.asc",
			gpgShow,
			"dpkg --print-architecture",
			aptLock + "update",
			aptLock + "update",
			"dpkg-query -W -f=${Package} ${db:Status-Abbrev}\n docker.io",
			aptLock + "update",
			"apt-cache policy docker.io",
			aptLock + "install -y --no-install-recommends docker.io",
			"systemctl enable --now docker",
			dockerVersion,
		}, d.lines)
		_, err = os.Stat(root + "/etc/apt/sources.list.d/docker.sources")
		assert.True(t, os.IsNotExist(err), "the Docker source is removed")
		_, err = os.Stat(root + "/etc/apt/keyrings/docker.asc")
		assert.True(t, os.IsNotExist(err), "the key fetched for it is removed")
	}
}

func TestEnsureDocker_TooOldFails(t *testing.T) {
	for _, cand := range []string{"20.10.24+dfsg1-1", "(none)"} {
		d := fallbackSim(cand, false)
		_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "resolute")
		var ue *units.Error
		require.ErrorAs(t, err, &ue, cand)
		assert.Equal(t, "Docker 24 or later is not available for ubuntu resolute", ue.Cause)
		assert.Equal(t, "Install Docker by hand (https://docs.docker.com/engine/install/), then run sudo basalith install again.", ue.Fix)
		for _, l := range d.lines {
			assert.NotContains(t, l, "install -y --no-install-recommends docker", cand)
		}
	}
}

func TestEnsureDocker_StoppedDaemonIsStartedNotReinstalled(t *testing.T) {
	d := &dockerSim{vers: []verResp{
		{err: &system.ExitError{Code: 1, Stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock"}},
		{out: "27.0.1\n"},
	}}
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "debian", "bookworm")
	require.NoError(t, err)
	assert.Equal(t, "Docker 27.0.1 already installed", rep.Status)
	assert.Equal(t, []string{dockerVersion, "systemctl enable --now docker", dockerVersion}, d.lines)
}

func TestEnsureDocker_TooOldPresentIsNotReinstalled(t *testing.T) {
	d := &dockerSim{vers: []verResp{{out: "20.10.24\n"}}}
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "debian", "bookworm")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	// An explanation, never a command that removes the user's Docker.
	assert.Equal(t, "Docker 20.10.24 is installed; Basalith needs version 24 or later.", ue.Cause)
	assert.Equal(t, "Install Docker 24 or later from Docker's repository (https://docs.docker.com/engine/install/), then run sudo basalith install again.", ue.Fix)
	assert.Equal(t, []string{dockerVersion}, d.lines)
}

func TestEnsureDocker_RejectsBadInput(t *testing.T) {
	for _, c := range [][2]string{{"fedora", "x"}, {"ubuntu", "no ble"}, {"ubuntu", "../x"}, {"debian", ""}, {"ubuntu", "Noble"}} {
		d := &dockerSim{vers: []verResp{absent}}
		_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, c[0], c[1])
		var ue *units.Error
		require.ErrorAs(t, err, &ue, "%v", c)
		assert.Empty(t, d.lines, "nothing is run: %v", c)
	}
}

func TestEnsureDocker_AptFailure(t *testing.T) {
	d := &dockerSim{vers: []verResp{absent}}
	d.answer = func(l string) (system.Result, error) {
		if r, ok := d.base(l); ok {
			return r, nil
		}
		if strings.Contains(l, "install -y") {
			return system.Result{}, &system.ExitError{Code: 100, Stderr: "Could not get lock"}
		}
		return system.Result{}, nil
	}
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Contains(t, ue.Fix, "unattended-upgrades")
}

func TestEnsureDocker_StillTooOldAfterInstall(t *testing.T) {
	d := &dockerSim{vers: []verResp{absent, {out: "23.0.6\n"}}}
	d.answer = func(l string) (system.Result, error) { r, _ := d.base(l); return r, nil }
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Contains(t, ue.Cause, "23.0.6")
}

func TestEnsureDocker_Exit127IsAbsent(t *testing.T) {
	d := &dockerSim{vers: []verResp{{err: &system.ExitError{Code: 127}}, {out: "27.3.1\n"}}}
	d.answer = func(l string) (system.Result, error) { r, _ := d.base(l); return r, nil }
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Contains(t, d.lines, aptLock+"install -y --no-install-recommends ca-certificates curl gnupg")
}

func TestEnsureDocker_UnknownErrorNeverInstalls(t *testing.T) {
	for _, e := range []error{
		&system.ExitError{Code: 1, Stderr: "something nobody has ever seen"},
		&system.ExitError{Code: 1, Stderr: "failed to connect to the docker API at unix:///var/run/docker.sock"},
	} {
		// First failure, start, then the version answers or fails again.
		for _, second := range []verResp{{out: "27.0.1\n"}, {err: e}} {
			d := &dockerSim{vers: []verResp{{err: e}, second}}
			rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
			if second.err == nil {
				assert.Equal(t, []string{dockerVersion, "systemctl enable --now docker", dockerVersion}, d.lines)
			} else {
				// Still not answering: dpkg says whether it is the distribution's.
				assert.Equal(t, []string{dockerVersion, "systemctl enable --now docker", dockerVersion, distroQuery}, d.lines)
			}
			if second.err == nil {
				require.NoError(t, err)
				assert.Equal(t, "Docker 27.0.1 already installed", rep.Status)
			} else {
				var ue *units.Error
				require.ErrorAs(t, err, &ue)
				assert.Contains(t, ue.Cause, "does not answer")
			}
		}
	}
}

func TestEnsureDocker_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d := &dockerSim{vers: []verResp{{err: ctx.Err()}}}
	_, err := units.EnsureDocker(ctx, d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []string{dockerVersion}, d.lines)
}

func TestEnsureDocker_KeyFingerprintMismatch(t *testing.T) {
	for name, out := range map[string]system.Result{
		"other fingerprint": ok("pub:-:4096:1:0000000000000000:1:::-:::scESCA::::::23::0:\nfpr:::::::::0000000000000000000000000000000000000000:\n"),
		"empty":             ok(""),
		"fpr without pub":   ok("fpr:::::::::" + dockerFPR + ":\n"),
		"added key": ok("pub:-:4096:1:8D81803C0EBFCD88:1:::-:::scESCA::::::23::0:\nfpr:::::::::" + dockerFPR + ":\n" +
			"pub:-:4096:1:1111111111111111:1:::-:::scESCA::::::23::0:\nfpr:::::::::1111111111111111111111111111111111111111:\n"),
	} {
		root := t.TempDir()
		d := &dockerSim{vers: []verResp{absent}, root: root}
		d.answer = func(l string) (system.Result, error) {
			if l == gpgShow {
				return out, nil
			}
			return system.Result{}, nil
		}
		_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
		var ue *units.Error
		require.ErrorAs(t, err, &ue, name)
		assert.Equal(t, "The Docker repository key does not match the published fingerprint", ue.Cause)
		assert.Equal(t, "Check the fingerprint at https://docs.docker.com/engine/install/; if Docker changed its key, update Basalith.", ue.Fix)
		assert.Equal(t, gpgShow, d.lines[len(d.lines)-1], "nothing runs after the check")
		_, serr := os.Stat(root + "/etc/apt/keyrings/docker.asc")
		assert.True(t, os.IsNotExist(serr), "the key Basalith fetched is deleted")
	}
}

func TestEnsureDocker_KeyGPGError(t *testing.T) {
	d := &dockerSim{vers: []verResp{absent}}
	d.answer = func(l string) (system.Result, error) {
		if l == gpgShow {
			return system.Result{}, &system.ExitError{Code: 2}
		}
		return system.Result{}, nil
	}
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, gpgShow, d.lines[len(d.lines)-1])
}

// writeFile writes content at path under root, creating the folders.
func writeFile(t *testing.T, root, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(root+path[:strings.LastIndex(path, "/")], 0o755))
	require.NoError(t, os.WriteFile(root+path, []byte(content), 0o644))
}

func readFile(t *testing.T, root, path string) string {
	t.Helper()
	b, err := os.ReadFile(root + path)
	require.NoError(t, err)
	return string(b)
}

func absentFile(t *testing.T, root, path string) bool {
	t.Helper()
	_, err := os.Stat(root + path)
	return os.IsNotExist(err)
}

const userDockerList = "deb [arch=amd64 signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/ubuntu noble stable\n"

// Review Focus 3: the user added Docker's repository the way Docker's
// documentation once said (docker.list, another key), and docker does not
// work. A second source would make apt fail ("Conflicting values set for
// option Signed-By"): Basalith writes nothing and uses the user's source.
func TestEnsureDocker_ExistingSourceIsUsedNotDuplicated(t *testing.T) {
	for name, c := range map[string]struct{ path, content string }{
		"docker.list":  {"/etc/apt/sources.list.d/docker.list", userDockerList},
		"sources.list": {"/etc/apt/sources.list", "deb http://archive.ubuntu.com/ubuntu noble main\n" + userDockerList},
		"deb822": {"/etc/apt/sources.list.d/download_docker_com.sources",
			"Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nSigned-By: /usr/share/keyrings/docker.gpg\n"},
	} {
		root := t.TempDir()
		writeFile(t, root, c.path, c.content)
		d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: root}
		d.answer = func(l string) (system.Result, error) { r, _ := d.base(l); return r, nil }
		rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
		require.NoError(t, err, name)
		assert.Equal(t, "Docker 27.3.1 installed", rep.Status, name)
		assert.Equal(t, dockerCE, rep.Packages, name)
		assert.False(t, rep.WroteSource, name)
		assert.False(t, rep.WroteKey, name)
		assert.Equal(t, []string{
			dockerVersion,
			distroQuery,
			aptLock + "update",
			pkgQuery,
			aptLock + "install -y --no-install-recommends docker-ce docker-ce-cli containerd.io docker-buildx-plugin",
			"systemctl enable --now docker",
			dockerVersion,
		}, d.lines, name)
		assert.True(t, absentFile(t, root, "/etc/apt/sources.list.d/docker.sources"), "no second source: %s", name)
		assert.True(t, absentFile(t, root, "/etc/apt/keyrings/docker.asc"), "no key: %s", name)
		assert.Equal(t, c.content, readFile(t, root, c.path), "the user's source is untouched: %s", name)
	}
}

// A commented-out line, a disabled copy (.save, .distUpgrade) or another
// repository is not a Docker source.
func TestEnsureDocker_InactiveSourceIsNotUsed(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "/etc/apt/sources.list", "# "+userDockerList)
	writeFile(t, root, "/etc/apt/sources.list.d/docker.list.save", userDockerList)
	writeFile(t, root, "/etc/apt/sources.list.d/other.list", "deb https://example.com/apt stable main\n")
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: root}
	d.answer = func(l string) (system.Result, error) { r, _ := d.base(l); return r, nil }
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.True(t, rep.WroteSource)
	assert.False(t, absentFile(t, root, "/etc/apt/sources.list.d/docker.sources"))
}

// The existing source fails apt-get update: Basalith stops, writes nothing and
// removes nothing.
func TestEnsureDocker_ExistingSourceUpdateFails(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "/etc/apt/sources.list.d/docker.list", userDockerList)
	d := &dockerSim{vers: []verResp{absent}, root: root}
	d.answer = func(l string) (system.Result, error) {
		if l == aptLock+"update" {
			return system.Result{}, &system.ExitError{Code: 100, Stderr: "E: The repository 'https://download.docker.com/linux/ubuntu noble InRelease' is not signed."}
		}
		r, _ := d.base(l)
		return r, nil
	}
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, "apt-get update fails, with the Docker source already in /etc/apt/sources.list.d/docker.list.", ue.Cause)
	assert.Equal(t, "Run sudo apt-get update to see the error and fix it, then run sudo basalith install again.", ue.Fix)
	assert.Equal(t, []string{dockerVersion, distroQuery, aptLock + "update"}, d.lines)
	assert.Equal(t, userDockerList, readFile(t, root, "/etc/apt/sources.list.d/docker.list"))
}

// A key already at /etc/apt/keyrings/docker.asc with Docker's fingerprint is
// used as it is: never fetched again, never rewritten, not Basalith's.
func TestEnsureDocker_ExistingRightKeyIsReused(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "/etc/apt/keyrings/docker.asc", "user key")
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: root}
	d.answer = func(l string) (system.Result, error) { r, _ := d.base(l); return r, nil }
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.True(t, rep.WroteSource)
	assert.False(t, rep.WroteKey, "the key is not Basalith's")
	assert.Equal(t, []string{
		dockerVersion,
		distroQuery,
		aptLock + "install -y --no-install-recommends ca-certificates curl gnupg",
		gpgShow,
		"dpkg --print-architecture",
		aptLock + "update",
		aptLock + "update",
		pkgQuery,
		aptLock + "install -y --no-install-recommends docker-ce docker-ce-cli containerd.io docker-buildx-plugin",
		"systemctl enable --now docker",
		dockerVersion,
	}, d.lines)
	assert.Equal(t, "user key", readFile(t, root, "/etc/apt/keyrings/docker.asc"))
}

// A key already there that is not Docker's: Basalith stops and touches nothing.
func TestEnsureDocker_ExistingWrongKeyStops(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "/etc/apt/keyrings/docker.asc", "user key")
	d := &dockerSim{vers: []verResp{absent}, root: root}
	d.answer = func(l string) (system.Result, error) {
		if l == gpgShow {
			return ok("pub:-:4096:1:0000000000000000:1:::-:::scESCA::::::23::0:\nfpr:::::::::0000000000000000000000000000000000000000:\n"), nil
		}
		return system.Result{}, nil
	}
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, "/etc/apt/keyrings/docker.asc exists and is not Docker's signing key.", ue.Cause)
	assert.Equal(t, "Check that file, then run sudo basalith install again.", ue.Fix)
	assert.Equal(t, gpgShow, d.lines[len(d.lines)-1], "nothing runs after the check")
	assert.Equal(t, "user key", readFile(t, root, "/etc/apt/keyrings/docker.asc"), "never rewritten nor removed")
	assert.True(t, absentFile(t, root, "/etc/apt/sources.list.d/docker.sources"))
}

// apt-get update fails after Basalith wrote its source: what Basalith wrote is
// removed, so apt works as before, and the step stops.
func TestEnsureDocker_UpdateFailureRemovesWhatBasalithWrote(t *testing.T) {
	for _, keyBefore := range []bool{false, true} {
		root := t.TempDir()
		if keyBefore {
			writeFile(t, root, "/etc/apt/keyrings/docker.asc", "user key")
		}
		d := &dockerSim{vers: []verResp{absent}, root: root}
		updates := 0
		d.answer = func(l string) (system.Result, error) {
			if l == aptLock+"update" {
				// Clean before Basalith's source, failing after.
				if updates++; updates == 2 {
					return system.Result{}, &system.ExitError{Code: 100, Stderr: "E: Conflicting values set for option Signed-By"}
				}
			}
			r, _ := d.base(l)
			return r, nil
		}
		_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
		var ue *units.Error
		require.ErrorAs(t, err, &ue, "key before: %v", keyBefore)
		assert.Equal(t, "apt-get update failed with the Docker source Basalith added: Basalith removed it, apt is as before.", ue.Cause)
		assert.Equal(t, "Look at the log (/var/log/basalith/install.log) to see the error, then run sudo basalith install again.", ue.Fix)
		assert.Equal(t, aptLock+"update", d.lines[len(d.lines)-1], "nothing is installed")
		assert.True(t, absentFile(t, root, "/etc/apt/sources.list.d/docker.sources"))
		if keyBefore {
			assert.Equal(t, "user key", readFile(t, root, "/etc/apt/keyrings/docker.asc"), "the user's key stays")
		} else {
			assert.True(t, absentFile(t, root, "/etc/apt/keyrings/docker.asc"), "the key Basalith fetched is removed")
		}
	}
}

// The installation fails after Basalith wrote its source: the source and the
// key Basalith fetched are removed too.
func TestEnsureDocker_InstallFailureRemovesWhatBasalithWrote(t *testing.T) {
	root := t.TempDir()
	d := &dockerSim{vers: []verResp{absent}, root: root}
	d.answer = func(l string) (system.Result, error) {
		if strings.Contains(l, "install -y --no-install-recommends docker-ce") {
			return system.Result{}, &system.ExitError{Code: 100, Stderr: "E: Unable to correct problems"}
		}
		r, _ := d.base(l)
		return r, nil
	}
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, "The Docker installation failed.", ue.Cause)
	assert.True(t, absentFile(t, root, "/etc/apt/sources.list.d/docker.sources"))
	assert.True(t, absentFile(t, root, "/etc/apt/keyrings/docker.asc"))
}

// docker.io, containerd or runc from the distribution, and docker does not
// work: Basalith installs nothing over them and removes nothing.
func TestEnsureDocker_DistroDockerNotRunningStops(t *testing.T) {
	const notRunningCause = "Docker from your distribution is installed but not running."
	const notRunningFix = "Start it (sudo systemctl start docker) or fix it, then run sudo basalith install again."
	// Without a docker binary, nothing to start: say what was found.
	const withoutFix = "Install Docker 24 or later yourself, then run sudo basalith install again."
	cases := map[string]struct {
		vers       []verResp
		dpkg       string
		lines      []string
		cause, fix string
	}{
		"docker.io stopped": {
			vers:  []verResp{{err: &system.ExitError{Code: 1, Stderr: "Cannot connect to the Docker daemon"}}},
			dpkg:  "docker.io ii \ncontainerd ii \nrunc ii \n",
			lines: []string{dockerVersion, "systemctl enable --now docker", dockerVersion, distroQuery},
			cause: notRunningCause, fix: notRunningFix,
		},
		"docker.io half-installed, no binary": {
			vers:  []verResp{absent},
			dpkg:  "docker.io iF \n",
			lines: []string{dockerVersion, distroQuery},
			cause: notRunningCause, fix: notRunningFix,
		},
		"containerd without docker": {
			vers:  []verResp{absent},
			dpkg:  "containerd ii \nrunc ii \n",
			lines: []string{dockerVersion, distroQuery},
			cause: "The packages containerd and runc from your distribution are installed, without Docker: Basalith does not install Docker over them, Docker's packages would replace them.",
			fix:   withoutFix,
		},
		"runc half-installed": {
			vers:  []verResp{absent},
			dpkg:  "runc iF \n",
			lines: []string{dockerVersion, distroQuery},
			cause: "The package runc from your distribution is installed, without Docker: Basalith does not install Docker over it, Docker's packages would replace it.",
			fix:   withoutFix,
		},
	}
	for name, c := range cases {
		root := t.TempDir()
		d := &dockerSim{vers: c.vers, root: root}
		d.answer = func(l string) (system.Result, error) {
			if l == distroQuery {
				return ok(c.dpkg), &system.ExitError{Code: 1, Stderr: "dpkg-query: no packages found matching docker.io"}
			}
			return system.Result{}, nil
		}
		_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
		var ue *units.Error
		require.ErrorAs(t, err, &ue, name)
		assert.Equal(t, c.cause, ue.Cause, name)
		assert.Equal(t, c.fix, ue.Fix, name)
		assert.Equal(t, c.lines, d.lines, name)
		for _, l := range append(d.lines, ue.Cause, ue.Fix) {
			assert.NotContains(t, l, "remove", name)
			assert.NotContains(t, l, "purge", name)
		}
		assert.True(t, absentFile(t, root, "/etc/apt/sources.list.d/docker.sources"), name)
	}
}

// Packages removed with their configuration kept ("rc") or unknown are not
// installed: Docker is installed as usual.
func TestEnsureDocker_RemovedDistroPackagesDoNotStop(t *testing.T) {
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}}
	d.answer = func(l string) (system.Result, error) {
		if l == distroQuery {
			return ok("docker.io rc \ncontainerd un \n"), &system.ExitError{Code: 1}
		}
		r, _ := d.base(l)
		return r, nil
	}
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Equal(t, dockerCE, rep.Packages)
}

// Docker already there: Basalith installed nothing.
func TestEnsureDocker_AlreadyPresentReportsNothingInstalled(t *testing.T) {
	d := &dockerSim{vers: []verResp{{out: "27.3.1\n"}}}
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Equal(t, units.DockerReport{Status: "Docker 27.3.1 already installed"}, rep)
}

// A dead PPA makes apt-get update fail before Basalith adds anything and
// after: apt is no more broken than before, so the installation goes on, and
// the log says why.
func TestEnsureDocker_UpdateAlreadyFailingGoesOn(t *testing.T) {
	root := t.TempDir()
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: root}
	d.answer = func(l string) (system.Result, error) {
		if l == aptLock+"update" {
			return system.Result{}, &system.ExitError{Code: 100, Stderr: "E: The repository 'https://ppa.launchpadcontent.net/dead/ppa/ubuntu noble Release' does not have a Release file."}
		}
		r, _ := d.base(l)
		return r, nil
	}
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Equal(t, dockerCE, rep.Packages)
	assert.True(t, rep.WroteSource)
	assert.False(t, absentFile(t, root, "/etc/apt/sources.list.d/docker.sources"))
	assert.Equal(t, []string{"apt-get update already failed before Basalith added the Docker source: Basalith goes on, apt is no more broken than before."}, rep.Notes)
}

// apt-get update already failed, and now fails on Docker's repository too:
// Basalith's source is part of the problem, it is removed.
func TestEnsureDocker_UpdateFailingOnDockerAfterFailingBeforeRollsBack(t *testing.T) {
	root := t.TempDir()
	d := &dockerSim{vers: []verResp{absent}, root: root}
	updates := 0
	d.answer = func(l string) (system.Result, error) {
		if l == aptLock+"update" {
			if updates++; updates == 1 {
				return system.Result{}, &system.ExitError{Code: 100, Stderr: "E: dead PPA"}
			}
			return system.Result{}, &system.ExitError{Code: 100, Stderr: "E: dead PPA\nE: Failed to fetch https://download.docker.com/linux/ubuntu/dists/noble/InRelease"}
		}
		r, _ := d.base(l)
		return r, nil
	}
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, "apt-get update failed with the Docker source Basalith added: Basalith removed it, apt is as before.", ue.Cause)
	assert.True(t, absentFile(t, root, "/etc/apt/sources.list.d/docker.sources"))
	assert.True(t, absentFile(t, root, "/etc/apt/keyrings/docker.asc"))
}

// The user's Docker source is fine but another repository fails: Basalith
// goes on with it.
func TestEnsureDocker_ExistingSourceOtherRepoFailingGoesOn(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "/etc/apt/sources.list.d/docker.list", userDockerList)
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: root}
	d.answer = func(l string) (system.Result, error) {
		if l == aptLock+"update" {
			return system.Result{}, &system.ExitError{Code: 100, Stderr: "E: dead PPA"}
		}
		r, _ := d.base(l)
		return r, nil
	}
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Equal(t, dockerCE, rep.Packages)
	assert.Len(t, rep.Notes, 1)
}

// Docker installed, then it does not start: the report still says what
// Basalith installed, so that it is recorded.
func TestEnsureDocker_StartFailureStillReports(t *testing.T) {
	d := &dockerSim{vers: []verResp{absent}}
	d.answer = func(l string) (system.Result, error) {
		if l == "systemctl enable --now docker" {
			return system.Result{}, &system.ExitError{Code: 1}
		}
		r, _ := d.base(l)
		return r, nil
	}
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	require.Error(t, err)
	assert.Equal(t, dockerCE, rep.Packages)
	assert.True(t, rep.WroteSource)
	assert.True(t, rep.WroteKey)
}

// containerd.io already installed (a Kubernetes node): it is not Basalith's.
func TestEnsureDocker_RecordsOnlyPackagesNotThereBefore(t *testing.T) {
	for _, existing := range []bool{false, true} {
		root := t.TempDir()
		if existing {
			writeFile(t, root, "/etc/apt/sources.list.d/docker.list", userDockerList)
		}
		d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: root}
		d.answer = func(l string) (system.Result, error) {
			if l == pkgQuery {
				return ok("containerd.io ii \ndocker-ce rc \n"), &system.ExitError{Code: 1}
			}
			r, _ := d.base(l)
			return r, nil
		}
		rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
		require.NoError(t, err)
		assert.Equal(t, []string{"docker-ce", "docker-ce-cli", "docker-buildx-plugin"}, rep.Packages, "existing source: %v", existing)
	}
}

// A held package ("hi") is the user's; a dpkg-query that cannot tell
// (broken database) installs as before but claims nothing (unknown).
func TestEnsureDocker_HeldOrUnknownIsNotClaimed(t *testing.T) {
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: t.TempDir()}
	d.answer = func(l string) (system.Result, error) {
		if l == pkgQuery {
			return ok("containerd.io hi \n"), &system.ExitError{Code: 1}
		}
		r, _ := d.base(l)
		return r, nil
	}
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: d.root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Equal(t, []string{"docker-ce", "docker-ce-cli", "docker-buildx-plugin"}, rep.Packages)
	assert.False(t, rep.PackagesUnknown)

	d = &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: t.TempDir()}
	d.answer = func(l string) (system.Result, error) {
		if l == pkgQuery {
			return system.Result{}, &system.ExitError{Code: 2, Stderr: "dpkg: error: database broken"}
		}
		r, _ := d.base(l)
		return r, nil
	}
	rep, err = units.EnsureDocker(context.Background(), d, system.Files{Root: d.root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Empty(t, rep.Packages)
	assert.True(t, rep.PackagesUnknown)
	assert.Contains(t, d.lines, aptLock+"install -y --no-install-recommends docker-ce docker-ce-cli containerd.io docker-buildx-plugin")
}

// A disabled deb822 stanza and a deb-src line are not a Docker source.
func TestEnsureDocker_DisabledOrSourceOnlyIsNotUsed(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "/etc/apt/sources.list.d/docker-old.sources",
		"Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nEnabled: no\n\n"+
			"Types: deb-src\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\n")
	writeFile(t, root, "/etc/apt/sources.list", "deb-src https://download.docker.com/linux/ubuntu noble stable\n")
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: root}
	d.answer = func(l string) (system.Result, error) { r, _ := d.base(l); return r, nil }
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.True(t, rep.WroteSource, "Basalith writes its own")
}

// A docker.sources exactly as Basalith writes it is a leftover of a run that
// was stopped: it is Basalith's, rewritten and recorded.
func TestEnsureDocker_LeftoverOwnSourceIsBasaliths(t *testing.T) {
	root := t.TempDir()
	own := "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nArchitectures: amd64\nSigned-By: /etc/apt/keyrings/docker.asc\n"
	writeFile(t, root, "/etc/apt/sources.list.d/docker.sources", own)
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: root}
	d.answer = func(l string) (system.Result, error) { r, _ := d.base(l); return r, nil }
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.True(t, rep.WroteSource)
	assert.Equal(t, own, readFile(t, root, "/etc/apt/sources.list.d/docker.sources"))
}

// A file Basalith wrote cannot be removed: the error and the report say
// which one is left.
func TestEnsureDocker_RollbackFailureNamesTheFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes files in a read-only folder")
	}
	root := t.TempDir()
	d := &dockerSim{vers: []verResp{absent}, root: root}
	updates := 0
	d.answer = func(l string) (system.Result, error) {
		if l == aptLock+"update" {
			if updates++; updates == 2 {
				require.NoError(t, os.Chmod(root+"/etc/apt/keyrings", 0o555))
				return system.Result{}, &system.ExitError{Code: 100, Stderr: "E: Conflicting values set for option Signed-By"}
			}
		}
		r, _ := d.base(l)
		return r, nil
	}
	t.Cleanup(func() { _ = os.Chmod(root+"/etc/apt/keyrings", 0o755) })
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Contains(t, ue.Cause, "/etc/apt/keyrings/docker.asc, which Basalith wrote, could not be removed")
	assert.True(t, rep.WroteKey, "still there: recorded")
	assert.False(t, rep.WroteSource, "removed")
	require.Len(t, rep.Notes, 1)
	assert.Contains(t, rep.Notes[0], "/etc/apt/keyrings/docker.asc")
}

// Real apt prints a "Hit:" or "Get:" line for every repository, Docker's
// included: only its error lines count. A dead PPA, with Docker's repository
// answering, never blames Docker's source.
const deadPPAOut = "Hit:1 https://download.docker.com/linux/ubuntu noble InRelease\n" +
	"Get:2 http://archive.ubuntu.com/ubuntu noble InRelease [256 kB]\n" +
	"Err:3 http://ppa.launchpadcontent.net/x/y/ubuntu noble Release\n  404  Not Found [IP: 185.125.190.80 80]\n"

const deadPPAErr = "E: The repository 'http://ppa.launchpadcontent.net/x/y/ubuntu noble Release' does not have a Release file.\n"

func deadPPA() (system.Result, error) {
	return system.Result{Stdout: []byte(deadPPAOut)}, &system.ExitError{Code: 100, Stderr: deadPPAErr}
}

func TestEnsureDocker_DeadPPAWithDockerHitGoesOn(t *testing.T) {
	for _, existing := range []bool{false, true} {
		root := t.TempDir()
		if existing {
			writeFile(t, root, "/etc/apt/sources.list.d/docker.list", userDockerList)
		}
		d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}, root: root}
		d.answer = func(l string) (system.Result, error) {
			if l == aptLock+"update" {
				return deadPPA()
			}
			r, _ := d.base(l)
			return r, nil
		}
		rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
		require.NoError(t, err, "existing source: %v", existing)
		assert.Equal(t, dockerCE, rep.Packages, "existing source: %v", existing)
		assert.Equal(t, !existing, rep.WroteSource, "no fallback to docker.io, source kept")
		assert.NotContains(t, d.lines, "apt-cache policy docker.io")
		assert.Len(t, rep.Notes, 1)
	}
}

// Docker's own repository fails after the write (apt already failing on a
// dead PPA before): Basalith's source is removed.
func TestEnsureDocker_DockerErrLineRollsBack(t *testing.T) {
	root := t.TempDir()
	d := &dockerSim{vers: []verResp{absent}, root: root}
	updates := 0
	d.answer = func(l string) (system.Result, error) {
		if l == aptLock+"update" {
			if updates++; updates == 1 {
				return deadPPA()
			}
			return system.Result{Stdout: []byte(deadPPAOut + "Err:4 https://download.docker.com/linux/ubuntu noble InRelease\n  Could not resolve 'download.docker.com'\n")},
				&system.ExitError{Code: 100, Stderr: deadPPAErr + "W: Failed to fetch https://download.docker.com/linux/ubuntu/dists/noble/InRelease  Could not resolve 'download.docker.com'\n"}
		}
		r, _ := d.base(l)
		return r, nil
	}
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, "apt-get update failed with the Docker source Basalith added: Basalith removed it, apt is as before.", ue.Cause)
	assert.True(t, absentFile(t, root, "/etc/apt/sources.list.d/docker.sources"))
}

// The fallback stops after its own rollback could not remove a file: that
// file is named once.
func TestEnsureDocker_FallbackRollbackNamedOnce(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes files in a read-only folder")
	}
	root := t.TempDir()
	d := fallbackSim("20.10.24+dfsg1-1", false)
	d.root = root
	inner := d.answer
	updates := 0
	d.answer = func(l string) (system.Result, error) {
		if l == aptLock+"update" {
			if updates++; updates == 2 {
				require.NoError(t, os.Chmod(root+"/etc/apt/keyrings", 0o555))
			}
		}
		return inner(l)
	}
	t.Cleanup(func() { _ = os.Chmod(root+"/etc/apt/keyrings", 0o755) })
	rep, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "resolute")
	require.Error(t, err)
	assert.Len(t, rep.Notes, 1, "%v", rep.Notes)
	assert.True(t, rep.WroteKey)
}
