package cachesetup_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const adminPw = "Adm1n-pa55-secret"

func TestRunArgs(t *testing.T) {
	args := cachesetup.RunArgs(990, 991, 992)
	line := " " + strings.Join(args, " ") + " "
	for _, want := range []string{
		" --name basalith-valkey ", " --restart unless-stopped ", " --network host ",
		" --log-driver journald ", " --user 990:991 ", " --group-add 992 ",
		" -v /var/lib/basalith/valkey-acl:/var/lib/basalith/valkey-acl ",
		" -v /run/basalith/valkey:/run/basalith/valkey ",
		" -v /etc/basalith/valkey:/etc/basalith/valkey:ro ",
		" -v /etc/basalith/tls:/etc/basalith/tls:ro ",
		" " + cachesetup.Image + " valkey-server /etc/basalith/valkey/valkey.conf ",
	} {
		assert.Contains(t, line, want)
	}
	for _, a := range args {
		assert.NotEqual(t, "-p", a)
		assert.NotContains(t, a, "--publish")
	}
	assert.Equal(t, "run", args[0])
}

// fakeAdmin plays the connection to Valkey.
type fakeAdmin struct {
	safe    []error // successive answers of CheckSafe; the last one repeats
	repairs int
	closed  bool
	// live: the settings Valkey runs with; missing keys answer the wanted ones.
	live map[string]string
	keys int64 // number of keys, and Valkey's memory in bytes
	mem  int64
	// refuse: the CONFIG SET of this setting is refused.
	refuse  string
	sizeErr error
	// rules counts UpdateRules; rulesErr is its answer.
	rules    int
	rulesErr error
	// only are the passwords given to OnlyPassword; onlyErr is its answer.
	only    []string
	onlyErr error
	// note records what was asked, among the commands (newEnv).
	note func(string)
}

func (a *fakeAdmin) did(s string) {
	if a.note != nil {
		a.note(s)
	}
}

func (a *fakeAdmin) SetConfig(_ context.Context, key, val string) error {
	a.did("config set " + key + " " + val)
	if key == a.refuse {
		return errors.New("ERR refused")
	}
	return nil
}
func (a *fakeAdmin) Size(context.Context) (int64, int64, error) { return a.keys, a.mem, a.sizeErr }
func (a *fakeAdmin) PauseWrites(_ context.Context, d time.Duration) error {
	a.did("pause " + d.String())
	return nil
}
func (a *fakeAdmin) ResumeWrites(context.Context) error { a.did("resume"); return nil }

func (a *fakeAdmin) Setting(_ context.Context, key string) (string, error) {
	if v, ok := a.live[key]; ok {
		return v, nil
	}
	return map[string]string{
		"tls-port": "6380", "maxmemory": "1073741824", "maxclients": "1000",
		"tls-cert-file": cachesetup.CertFile, "tls-key-file": cachesetup.KeyFile,
	}[key], nil
}

func (a *fakeAdmin) CheckSafe(context.Context) error {
	if len(a.safe) == 0 {
		return nil
	}
	err := a.safe[0]
	if len(a.safe) > 1 {
		a.safe = a.safe[1:]
	}
	return err
}
func (a *fakeAdmin) Repair(context.Context, string) error { a.repairs++; return nil }
func (a *fakeAdmin) OnlyPassword(_ context.Context, pw string) error {
	a.only = append(a.only, pw)
	return a.onlyErr
}
func (a *fakeAdmin) UpdateRules(context.Context) error {
	a.rules++
	return a.rulesErr
}
func (a *fakeAdmin) Close() { a.closed = true }

type env struct {
	t         *testing.T
	root      string
	files     system.Files
	fake      *systemtest.Fake
	admin     *fakeAdmin
	dialErrs  []error // successive errors of the dial; nil answers connect
	bootstrap int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, root: t.TempDir(), admin: &fakeAdmin{}}
	e.files = system.Files{Root: e.root}
	e.fake = systemtest.New(t)
	// "docker ps" and "docker rmi": the pruning of the former pins.
	for _, c := range []string{"docker run", "docker start", "docker stop", "docker rm", "docker restart", "docker unpause", "docker logs", "docker ps", "docker rmi"} {
		e.fake.On(c, system.Result{}, nil)
	}
	e.fake.On("docker image inspect", system.Result{}, nil).
		On("docker inspect", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "Error: No such object: basalith-valkey"})
	t.Cleanup(cachesetup.SetTiming(50*time.Millisecond, time.Millisecond))
	t.Cleanup(cachesetup.SetLookup(func(string, string) (int, int, error) { return 990, 991, nil }))
	t.Cleanup(cachesetup.SetDial(func(context.Context, string, string) (cachesetup.Admin, error) {
		if len(e.dialErrs) > 0 {
			err := e.dialErrs[0]
			e.dialErrs = e.dialErrs[1:]
			if err != nil {
				return nil, err
			}
		}
		return e.admin, nil
	}))
	t.Cleanup(cachesetup.SetBootstrap(func(context.Context, string, string) error { e.bootstrap++; return nil }))
	return e
}

func (e *env) ensure() (bool, error) {
	res, err := cachesetup.Ensure(context.Background(), e.fake, e.files, testConfig(), adminPw)
	return res.Changed, err
}

func (e *env) read(p string) string {
	b, err := os.ReadFile(filepath.Join(e.root, p))
	require.NoError(e.t, err)
	return string(b)
}

func (e *env) ran(prefix string) bool {
	for _, l := range e.fake.Lines() {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

func TestEnsure_FirstInstall(t *testing.T) {
	e := newEnv(t)
	changed, err := e.ensure()
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, string(testConfig().Conf()), e.read(cachesetup.ConfPath))
	assert.Equal(t, string(cachesetup.InitialACL(adminPw)), e.read(cachesetup.ACLFile))
	assert.True(t, e.ran("docker run -d --name basalith-valkey"))
	assert.False(t, e.ran("docker pull"), "the image is already there")
	assert.True(t, e.admin.closed)
}

func TestEnsure_PullsMissingImage(t *testing.T) {
	e := newEnv(t)
	e.fake.On("docker pull", system.Result{}, nil).On("docker image inspect", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "No such image"})
	_, err := e.ensure()
	require.NoError(t, err)
	assert.True(t, e.ran("docker pull "+cachesetup.Image))
}

func TestEnsure_PullFailure(t *testing.T) {
	e := newEnv(t)
	e.fake.On("docker image inspect", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1}).
		On("docker pull", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "dial tcp: lookup registry-1.docker.io: no such host"})
	_, err := e.ensure()
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "download")
	assert.NotEmpty(t, se.Fix)
}

// An ACL file with project users in it is never overwritten.
func TestEnsure_KeepsExistingACL(t *testing.T) {
	e := newEnv(t)
	p := filepath.Join(e.root, cachesetup.ACLFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	const existing = "user default off\nuser myapp on #abc ~myapp:*\n"
	require.NoError(t, os.WriteFile(p, []byte(existing), 0o600))
	_, err := e.ensure()
	require.NoError(t, err)
	assert.Equal(t, existing, e.read(cachesetup.ACLFile))
}

// The missing ACL file cannot be written: the cause is the disk, not Docker.
func TestEnsure_ACLThatCannotBeWritten(t *testing.T) {
	for name, c := range map[string]struct{ status, before string }{
		"first install": {"", "docker inspect"},
		"stopped":       {"exited", "docker inspect"},
		"running":       {"running", "docker stop"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newKeysEnv(t, cachesetup.Image)
			require.NoError(t, os.Remove(filepath.Join(e.root, cachesetup.ACLFile)))
			if c.status == "" {
				e.gone()
			} else {
				existing(e.env, c.status, cachesetup.Image)
			}
			dir := filepath.Join(e.root, cachesetup.ACLDir)
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			e.atStart = func(line string) {
				if strings.HasPrefix(line, c.before) {
					require.NoError(t, os.Chmod(dir, 0o500))
					if c.status == "running" {
						existing(e.env, "exited", cachesetup.Image)
					}
				}
			}
			_, err := cachesetup.Ensure(context.Background(), e, e.files, testConfig(), adminPw)
			require.ErrorIs(t, err, fs.ErrPermission)
			assert.Contains(t, err.Error(), "preparing Valkey: ")
			assert.False(t, e.ran("docker logs"), "Docker is not the cause")
			assert.Equal(t, c.status == "running", strings.Contains(err.Error(), "the cache was emptied: Valkey did not start again"), err.Error())
		})
	}
}

func TestEnsure_RefusesACLThatIsNotAFile(t *testing.T) {
	e := newEnv(t)
	p := filepath.Join(e.root, cachesetup.ACLFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.Symlink("/etc/passwd", p))
	_, err := e.ensure()
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "not a regular file")
	assert.False(t, e.ran("docker run"))
}

func existing(e *env, status, image string) {
	e.fake.On("docker inspect -f {{.State.Status}}", system.Result{Stdout: []byte(status + "\n")}, nil).
		On("docker inspect -f {{.Config.Image}}", system.Result{Stdout: []byte(image + "\n")}, nil)
}

func TestEnsure_RunningUnchanged(t *testing.T) {
	e := newEnv(t)
	_, err := e.ensure()
	require.NoError(t, err)
	existing(e, "running", cachesetup.Image)
	before := len(e.fake.Lines())
	changed, err := e.ensure()
	require.NoError(t, err)
	assert.False(t, changed)
	for _, l := range e.fake.Lines()[before:] {
		assert.NotContains(t, l, "docker run")
		assert.NotContains(t, l, "docker restart")
		assert.NotContains(t, l, "docker rm")
	}
}

func TestEnsure_PortChangeRestarts(t *testing.T) {
	e := newEnv(t)
	_, err := e.ensure()
	require.NoError(t, err)
	existing(e, "running", cachesetup.Image)
	c := testConfig()
	c.Port = 7000
	res, err := cachesetup.Ensure(context.Background(), e.fake, e.files, c, adminPw)
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.True(t, e.ran("docker restart basalith-valkey"))
	assert.Contains(t, e.read(cachesetup.ConfPath), "tls-port 7000")
}

// A run that wrote valkey.conf and stopped before the restart: the file is
// already right, Valkey still listens on the old port.
func TestEnsure_RestartsOnLiveSettingsNotOnFile(t *testing.T) {
	e := newEnv(t)
	p := filepath.Join(e.root, cachesetup.ConfPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, testConfig().Conf(), 0o644))
	existing(e, "running", cachesetup.Image)
	e.admin.live = map[string]string{"tls-port": "6381"}
	changed, err := e.ensure()
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, e.ran("docker restart basalith-valkey"))
}

func TestEnsure_NoRestartWhenLiveSettingsMatch(t *testing.T) {
	e := newEnv(t)
	p := filepath.Join(e.root, cachesetup.ACLFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, cachesetup.InitialACL(adminPw), 0o600)) // the running Valkey's
	existing(e, "running", cachesetup.Image)
	changed, err := e.ensure()
	require.NoError(t, err)
	assert.False(t, changed)
	assert.False(t, e.ran("docker restart"))
}

// The documented fix for a lost or mismatched admin password: users.acl
// deleted, install run again. The running Valkey keeps the old ACL in memory:
// it is restarted on the new file before the first dial, never left to answer
// WRONGPASS again (nor to write the old users back with a later ACL SAVE).
func TestEnsure_NewACLFileRestartsRunningValkey(t *testing.T) {
	for _, status := range []string{"running", "paused"} {
		e := newEnv(t)
		existing(e, status, cachesetup.Image)
		var linesAtDial []string
		t.Cleanup(cachesetup.SetDial(func(context.Context, string, string) (cachesetup.Admin, error) {
			if linesAtDial == nil {
				linesAtDial = append([]string{}, e.fake.Lines()...)
			}
			return e.admin, nil
		}))
		changed, err := e.ensure()
		require.NoError(t, err, status)
		assert.True(t, changed, status)
		assert.Equal(t, string(cachesetup.InitialACL(adminPw)), e.read(cachesetup.ACLFile))
		restarted := false
		for _, l := range linesAtDial {
			restarted = restarted || strings.HasPrefix(l, "docker restart basalith-valkey")
		}
		assert.True(t, restarted, "%s: restarted on the new ACL file before the first dial", status)
	}
}

func TestEnsure_NewImageRecreates(t *testing.T) {
	e := newEnv(t)
	_, err := e.ensure()
	require.NoError(t, err)
	existing(e, "running", "valkey/valkey:9.0.0@sha256:"+strings.Repeat("0", 64))
	changed, err := e.ensure()
	require.NoError(t, err)
	assert.True(t, changed)
	lines := e.fake.Lines()
	var stop, rm, run int = -1, -1, -1
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "docker stop basalith-valkey"):
			stop = i
		case strings.HasPrefix(l, "docker rm basalith-valkey"):
			rm = i
		case strings.HasPrefix(l, "docker run") && i > 1:
			run = i
		}
	}
	assert.True(t, stop >= 0 && rm > stop && run > rm, lines)
}

func TestEnsure_StoppedContainerStarts(t *testing.T) {
	e := newEnv(t)
	_, err := e.ensure()
	require.NoError(t, err)
	existing(e, "exited", cachesetup.Image)
	changed, err := e.ensure()
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, e.ran("docker start basalith-valkey"))
}

func TestEnsure_WaitsForTheSocket(t *testing.T) {
	e := newEnv(t)
	e.dialErrs = []error{errors.New("dial unix /run/basalith/valkey/valkey.sock: connect: no such file or directory"), nil}
	_, err := e.ensure()
	require.NoError(t, err)
	assert.Equal(t, 0, e.bootstrap)
}

func TestEnsure_SocketNeverComes(t *testing.T) {
	e := newEnv(t)
	e.dialErrs = []error{errors.New("connection refused"), errors.New("connection refused"), errors.New("connection refused"),
		errors.New("connection refused"), errors.New("connection refused"), errors.New("connection refused")}
	for i := 0; i < 100; i++ {
		e.dialErrs = append(e.dialErrs, errors.New("connection refused"))
	}
	e.fake.On("docker logs", system.Result{Stderr: []byte("Fatal error loading the ACL file: Permission denied")}, nil)
	_, err := e.ensure()
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.NotEmpty(t, se.Fix)
	assert.NotContains(t, se.Cause+se.Fix, adminPw)
}

// The ACL file lost basalith-admin: default is on, so the installer sets the
// admin up through the socket.
func TestEnsure_BootstrapsMissingAdmin(t *testing.T) {
	e := newEnv(t)
	e.dialErrs = []error{errors.New("WRONGPASS invalid username-password pair or user is disabled."), nil}
	_, err := e.ensure()
	require.NoError(t, err)
	assert.Equal(t, 1, e.bootstrap)
}

func TestEnsure_WrongAdminPassword(t *testing.T) {
	e := newEnv(t)
	e.dialErrs = []error{errors.New("WRONGPASS invalid username-password pair or user is disabled.")}
	t.Cleanup(cachesetup.SetBootstrap(func(context.Context, string, string) error {
		return errors.New("NOAUTH Authentication required.")
	}))
	_, err := e.ensure()
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "password")
	assert.Contains(t, se.Fix, "BASALITH_VALKEY_ADMIN_PASSWORD")
	assert.NotContains(t, se.Cause+se.Fix, adminPw)
}

func TestEnsure_RepairsDefaultUserOn(t *testing.T) {
	e := newEnv(t)
	e.admin.safe = []error{cache.ACLProblem("the Valkey default user is on"), nil}
	_, err := e.ensure()
	require.NoError(t, err)
	assert.Equal(t, 1, e.admin.repairs)
}

func TestEnsure_UnsafeButNotRepairable(t *testing.T) {
	e := newEnv(t)
	e.admin.safe = []error{errors.New("Valkey maxmemory is 0")}
	_, err := e.ensure()
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "maxmemory")
	assert.Equal(t, 0, e.admin.repairs)
}

func TestEnsure_StillUnsafeAfterRepair(t *testing.T) {
	e := newEnv(t)
	e.admin.safe = []error{cache.ACLProblem("the Valkey default user is on")}
	_, err := e.ensure()
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, 1, e.admin.repairs)
}

// The accesses a former version created get the rule of today, on a Valkey
// that did not have to restart too.
func TestEnsure_UpdatesTheRulesOfTheAccesses(t *testing.T) {
	e := newEnv(t)
	_, err := e.ensure()
	require.NoError(t, err)
	assert.Equal(t, 1, e.admin.rules)
	existing(e, "running", cachesetup.Image)
	changed, err := e.ensure()
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, 2, e.admin.rules)
}

func TestEnsure_RulesThatCannotBeUpdated(t *testing.T) {
	e := newEnv(t)
	e.admin.rulesErr = errors.New("save the Valkey ACL file: ERR no space")
	_, err := e.ensure()
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "accesses")
	assert.Contains(t, se.Cause, "no space")
	assert.NotEmpty(t, se.Fix)
	assert.True(t, e.admin.closed)
}

func TestEnsure_RefusesRoot(t *testing.T) {
	e := newEnv(t)
	t.Cleanup(cachesetup.SetLookup(func(string, string) (int, int, error) { return 0, 991, nil }))
	_, err := e.ensure()
	require.Error(t, err)
	assert.False(t, e.ran("docker run"))
}

func TestEnsure_InvalidConfig(t *testing.T) {
	e := newEnv(t)
	c := testConfig()
	c.Port = 0
	_, err := cachesetup.Ensure(context.Background(), e.fake, e.files, c, adminPw)
	require.Error(t, err)
	assert.Empty(t, e.fake.Lines())
}

func TestRemove(t *testing.T) {
	f := systemtest.New(t).On("docker rm", system.Result{}, nil)
	require.NoError(t, cachesetup.Remove(context.Background(), f))
	assert.Equal(t, []string{"docker rm -f basalith-valkey"}, f.Lines())

	f = systemtest.New(t).On("docker rm", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "Error response from daemon: No such container: basalith-valkey"})
	assert.NoError(t, cachesetup.Remove(context.Background(), f))

	f = systemtest.New(t).On("docker rm", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "permission denied"})
	assert.Error(t, cachesetup.Remove(context.Background(), f))
}

// The password of basalith.conf becomes the only one of basalith-admin: after a
// change of password that was killed, the old one still opened from the Internet.
func TestEnsure_OnlyThePasswordOfTheConf(t *testing.T) {
	t.Run("asked", func(t *testing.T) {
		e := newKeysEnv(t, cachesetup.Image)
		_, err := cachesetup.Ensure(context.Background(), e, e.files, testConfig(), adminPw)
		require.NoError(t, err)
		assert.Equal(t, []string{adminPw}, e.admin.only)
	})
	t.Run("refused", func(t *testing.T) {
		e := newKeysEnv(t, cachesetup.Image)
		e.admin.onlyErr = errors.New("save the Valkey ACL file: ERR no space near " + adminPw)
		_, err := cachesetup.Ensure(context.Background(), e, e.files, testConfig(), adminPw)
		var se *cachesetup.StartError
		require.ErrorAs(t, err, &se, "the run must not end as if all were applied")
		assert.Contains(t, se.Cause, "a former password")
		assert.NotContains(t, se.Cause, adminPw)
		assert.NotEmpty(t, se.Fix)
	})
}
