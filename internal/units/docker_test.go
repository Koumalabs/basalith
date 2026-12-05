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
	detail, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Equal(t, "Docker 27.3.1 already installed", detail)
	assert.Equal(t, []string{dockerVersion}, d.lines)
}

func TestEnsureDocker_OfficialRepo(t *testing.T) {
	root := t.TempDir()
	d := &dockerSim{vers: []verResp{absent, {out: "27.3.1\n"}}}
	d.answer = func(l string) (system.Result, error) {
		r, _ := d.base(l)
		return r, nil
	}
	detail, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "noble")
	require.NoError(t, err)
	assert.Equal(t, "Docker 27.3.1 installed", detail)
	assert.Equal(t, []string{
		dockerVersion,
		aptLock + "install -y --no-install-recommends ca-certificates curl gnupg",
		"install -m 0755 -d /etc/apt/keyrings",
		"curl -fsSL --max-time 30 -o /etc/apt/keyrings/docker.asc https://download.docker.com/linux/ubuntu/gpg",
		"chmod a+r /etc/apt/keyrings/docker.asc",
		gpgShow,
		"dpkg --print-architecture",
		aptLock + "update",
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
			if updates == 1 {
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
		detail, err := units.EnsureDocker(context.Background(), d, system.Files{Root: root}, "ubuntu", "resolute")
		require.NoError(t, err)
		assert.Equal(t, "Docker 26.1.3 installed", detail)
		assert.Equal(t, []string{
			dockerVersion,
			aptLock + "install -y --no-install-recommends ca-certificates curl gnupg",
			"install -m 0755 -d /etc/apt/keyrings",
			"curl -fsSL --max-time 30 -o /etc/apt/keyrings/docker.asc https://download.docker.com/linux/ubuntu/gpg",
			"chmod a+r /etc/apt/keyrings/docker.asc",
			gpgShow,
			"dpkg --print-architecture",
			aptLock + "update",
			aptLock + "update",
			"apt-cache policy docker.io",
			aptLock + "install -y --no-install-recommends docker.io",
			"systemctl enable --now docker",
			dockerVersion,
		}, d.lines)
		_, err = os.Stat(root + "/etc/apt/sources.list.d/docker.sources")
		assert.True(t, os.IsNotExist(err), "the Docker source is removed")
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
	detail, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "debian", "bookworm")
	require.NoError(t, err)
	assert.Equal(t, "Docker 27.0.1 already installed", detail)
	assert.Equal(t, []string{dockerVersion, "systemctl enable --now docker", dockerVersion}, d.lines)
}

func TestEnsureDocker_TooOldPresentIsNotReinstalled(t *testing.T) {
	d := &dockerSim{vers: []verResp{{out: "20.10.24\n"}}}
	_, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "debian", "bookworm")
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Contains(t, ue.Cause, "20.10.24")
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
			detail, err := units.EnsureDocker(context.Background(), d, system.Files{Root: t.TempDir()}, "ubuntu", "noble")
			assert.Equal(t, []string{dockerVersion, "systemctl enable --now docker", dockerVersion}, d.lines)
			if second.err == nil {
				require.NoError(t, err)
				assert.Equal(t, "Docker 27.0.1 already installed", detail)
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
		require.NoError(t, os.MkdirAll(root+"/etc/apt/keyrings", 0o755))
		require.NoError(t, os.WriteFile(root+"/etc/apt/keyrings/docker.asc", []byte("k"), 0o644))
		d := &dockerSim{vers: []verResp{absent}}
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
		assert.True(t, os.IsNotExist(serr), "the key is deleted")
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
