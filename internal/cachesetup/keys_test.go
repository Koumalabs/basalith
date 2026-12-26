package cachesetup_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
)

const formerImage = "valkey/valkey:9.0.0@sha256:0000000000000000000000000000000000000000000000000000000000000000"

// keysEnv is a Valkey that runs with keys. log keeps, in order, the docker
// commands that matter and what the admin was asked.
type keysEnv struct {
	*env
	log []string
	// copyErr: the answer of the copy. Without it, the copy writes KeysPart.
	copyErr error
	// atStart is told each docker command, before it runs.
	atStart func(line string)
	// slow: the copy takes until its context ends.
	slow bool
	// stopOnCancel: a command fails once the context is canceled.
	stopOnCancel bool
}

func (e *keysEnv) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	line := strings.Join(append([]string{c.Name}, c.Args...), " ")
	if e.atStart != nil {
		e.atStart(line)
	}
	if e.stopOnCancel && ctx.Err() != nil {
		return system.Result{}, ctx.Err()
	}
	if strings.Contains(line, "--rdb") {
		e.log = append(e.log, "copy")
		require.Contains(e.t, c.Secrets, adminPw)
		require.Contains(e.t, c.Env, "VALKEYCLI_AUTH="+adminPw)
		require.NoError(e.t, os.WriteFile(filepath.Join(e.root, cachesetup.KeysPart), []byte("half"), 0o600))
		if e.slow {
			<-ctx.Done()
			return system.Result{}, ctx.Err()
		}
		if e.copyErr != nil {
			return system.Result{}, e.copyErr
		}
		return system.Result{}, nil
	}
	for _, v := range []string{"stop", "rm", "run", "restart", "start", "unpause"} {
		if strings.HasPrefix(line, "docker "+v+" ") {
			e.log = append(e.log, v)
		}
	}
	return e.fake.Run(ctx, c)
}

func newKeysEnv(t *testing.T, image string) *keysEnv {
	t.Helper()
	e := &keysEnv{env: newEnv(t)}
	e.admin.keys, e.admin.mem = 1000, 50<<20
	e.admin.note = func(s string) { e.log = append(e.log, s) }
	existing(e.env, "running", image)
	e.fake.On("df -B1", system.Result{Stdout: []byte("      Avail\n21474836480\n")}, nil)
	p := filepath.Join(e.root, cachesetup.ACLFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, cachesetup.InitialACL(adminPw), 0o600))
	return e
}

// ensure runs Ensure and checks what holds in every case: no copy is left, and
// the password is in no argument.
func (e *keysEnv) ensure() cachesetup.Result {
	e.t.Helper()
	res, err := cachesetup.Ensure(context.Background(), e, e.files, testConfig(), adminPw)
	require.NoError(e.t, err)
	e.noCopyLeft()
	for _, l := range e.fake.Lines() {
		assert.NotContains(e.t, l, adminPw)
	}
	return res
}

func (e *keysEnv) noCopyLeft() {
	e.t.Helper()
	for _, p := range []string{cachesetup.KeysFile, cachesetup.KeysDir} {
		_, err := os.Lstat(filepath.Join(e.root, p))
		assert.ErrorIs(e.t, err, os.ErrNotExist, p)
	}
}

func TestKeys_NewImageKeepsThem(t *testing.T) {
	e := newKeysEnv(t, formerImage)
	loaded := false
	e.atStart = func(line string) {
		if strings.HasPrefix(line, "docker run") {
			_, err := os.Stat(filepath.Join(e.root, cachesetup.KeysFile))
			loaded = err == nil
		}
	}
	res := e.ensure()
	assert.Equal(t, []string{"config set repl-diskless-sync-delay 0", "pause 45s", "copy", "stop", "rm", "run"}, e.log,
		"the writes stay paused after a good copy")
	assert.True(t, loaded, "the copy is there when the new Valkey starts")
	assert.True(t, res.Changed)
	assert.Equal(t, cachesetup.KeysKept, res.Keys)
	assert.Empty(t, res.Why)
	assert.Positive(t, res.Downtime)
}

func TestKeys_PortChangeKeepsThem(t *testing.T) {
	e := newKeysEnv(t, cachesetup.Image)
	e.admin.live = map[string]string{"tls-port": "6381", "maxmemory": "1"}
	res := e.ensure()
	assert.Equal(t, []string{"config set repl-diskless-sync-delay 0", "pause 45s", "copy", "restart"}, e.log)
	assert.Equal(t, cachesetup.KeysKept, res.Keys)
}

// The memory measured by the kernel changed by a few bytes: nothing restarts.
func TestKeys_MemoryAndClientsAppliedLive(t *testing.T) {
	e := newKeysEnv(t, cachesetup.Image)
	e.admin.live = map[string]string{"maxmemory": "1073737728", "maxclients": "500"}
	res := e.ensure()
	assert.Equal(t, []string{"config set maxmemory 1073741824", "config set maxclients 1000"}, e.log)
	assert.Equal(t, cachesetup.Result{Tuned: true}, res)

	t.Run("refused by Valkey", func(t *testing.T) {
		e := newKeysEnv(t, cachesetup.Image)
		e.admin.live, e.admin.refuse = map[string]string{"maxclients": "500"}, "maxclients"
		res := e.ensure()
		assert.Equal(t, []string{"config set maxclients 1000", "config set repl-diskless-sync-delay 0", "pause 45s", "copy", "restart"}, e.log)
		assert.True(t, res.Changed)
		assert.False(t, res.Tuned)
		assert.Equal(t, cachesetup.KeysKept, res.Keys)
	})
}

// The cache never blocks an update: whatever happens to the copy, Valkey is
// replaced, answers, and the reason is said.
func TestKeys_EmptiedWhenTheyCannotBeCopied(t *testing.T) {
	for name, c := range map[string]struct {
		setup   func(e *keysEnv)
		why     string
		resumed bool
	}{
		"disk full": {func(e *keysEnv) {
			e.fake.On("df -B1", system.Result{Stdout: []byte("Avail\n1073741824\n")}, nil)
		}, "not enough free disk space to copy its keys (1024 MiB free, 1074 MiB needed)", false},
		"disk unreadable": {func(e *keysEnv) {
			e.fake.On("df -B1", system.Result{}, errors.New("no df"))
		}, "the free disk space could not be read", false},
		"copy fails": {func(e *keysEnv) {
			e.copyErr = &system.ExitError{Cmd: "docker", Code: 1, Stderr: "Error reading RDB payload"}
		},
			"its keys could not be copied", true},
		"copy too long": {func(e *keysEnv) { e.copyErr = &system.ExitError{Cmd: "docker", Code: 124} },
			"copying its keys took more than 30 s", true},
		"no answer": {func(e *keysEnv) { e.dialErrs = []error{errors.New("i/o timeout")} },
			"Valkey did not answer before its restart", false},
		"frozen": {func(e *keysEnv) { e.admin.sizeErr = errors.New("BUSY") },
			"Valkey did not answer before its restart", false},
		"password lost": {func(e *keysEnv) { e.dialErrs = []error{errors.New("WRONGPASS invalid username-password pair")} },
			"Valkey refused the password of basalith-admin", false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newKeysEnv(t, formerImage)
			c.setup(e)
			res := e.ensure()
			assert.Equal(t, cachesetup.KeysEmptied, res.Keys)
			assert.Equal(t, c.why, res.Why)
			assert.Equal(t, []string{"stop", "rm", "run"}, e.log[len(e.log)-3:])
			assert.Equal(t, c.resumed, strings.Contains(strings.Join(e.log, " "), "resume"))
		})
	}
}

// The new Valkey refuses the copy (it is older: a rollback) or takes too long:
// the copy is erased before Valkey starts again, empty.
func TestKeys_EmptiedWhenTheyCannotBeLoaded(t *testing.T) {
	loading := errors.New("ping Valkey: LOADING Valkey is loading the dataset in memory")
	for name, c := range map[string]struct {
		status string
		errs   int
	}{
		"refused":  {"restarting", 1},
		"too long": {"running", 1000},
	} {
		t.Run(name, func(t *testing.T) {
			e := newKeysEnv(t, formerImage)
			t.Cleanup(cachesetup.SetLoadTimeout(20 * time.Millisecond))
			e.atStart = func(line string) {
				switch {
				case strings.HasPrefix(line, "docker run"):
					for range c.errs {
						e.dialErrs = append(e.dialErrs, loading)
					}
					existing(e.env, c.status, cachesetup.Image)
				case strings.HasPrefix(line, "docker restart"):
					e.noCopyLeft()
					e.dialErrs = nil
				}
			}
			res := e.ensure()
			assert.Equal(t, []string{"stop", "rm", "run", "restart"}, e.log[len(e.log)-4:])
			assert.Equal(t, cachesetup.KeysEmptied, res.Keys)
			assert.Equal(t, "Valkey could not load the copy of its keys", res.Why)
		})
	}
	t.Run("nothing in it", func(t *testing.T) {
		e := newKeysEnv(t, formerImage)
		e.atStart = func(line string) {
			if strings.HasPrefix(line, "docker run") {
				e.admin.keys = 0
			}
		}
		res := e.ensure()
		assert.Equal(t, cachesetup.KeysEmptied, res.Keys)
		assert.Equal(t, "Valkey found no key in the copy", res.Why)
	})
}

func TestKeys_NothingToKeep(t *testing.T) {
	e := newKeysEnv(t, formerImage)
	e.admin.keys = 0
	res := e.ensure()
	assert.Equal(t, []string{"stop", "rm", "run"}, e.log)
	assert.Empty(t, res.Keys)
	assert.True(t, res.Changed)

	t.Run("stopped", func(t *testing.T) {
		e := newKeysEnv(t, formerImage)
		existing(e.env, "exited", formerImage)
		assert.Empty(t, e.ensure().Keys)
		assert.Equal(t, []string{"stop", "rm", "run"}, e.log)
	})
}

// A run that was cut short left its copy: Valkey must not start with the keys
// of another day.
func TestKeys_LeftoverErasedFirst(t *testing.T) {
	for _, status := range []string{"running", "exited"} {
		e := newKeysEnv(t, cachesetup.Image)
		existing(e.env, status, cachesetup.Image)
		require.NoError(t, os.MkdirAll(filepath.Join(e.root, cachesetup.KeysDir), 0o700))
		for _, p := range []string{cachesetup.KeysFile, cachesetup.KeysPart} {
			require.NoError(t, os.WriteFile(filepath.Join(e.root, p), []byte("old"), 0o600))
		}
		e.atStart = func(line string) {
			if strings.HasPrefix(line, "docker") {
				e.noCopyLeft()
			}
		}
		e.ensure()
	}
}

// The accesses were deleted (users.acl) and the image changes in the same run:
// their keys must not come back, or a new access with an old name would read
// them.
func TestKeys_DeletedAccessesAreNotKept(t *testing.T) {
	for _, image := range []string{formerImage, cachesetup.Image} {
		e := newKeysEnv(t, image)
		require.NoError(t, os.Remove(filepath.Join(e.root, cachesetup.ACLFile)))
		res := e.ensure()
		assert.NotContains(t, e.log, "copy")
		assert.Equal(t, cachesetup.KeysEmptied, res.Keys)
		assert.Equal(t, "its accesses had been deleted", res.Why)
	}
}

// A run cut before Valkey restarts on the new access file must not make the
// next one believe that the accesses never changed.
func TestKeys_DeletedAccessesAreNotKeptAfterACutRun(t *testing.T) {
	for _, image := range []string{formerImage, cachesetup.Image} {
		for _, cut := range []string{"docker image inspect ", "docker stop "} {
			e := newKeysEnv(t, image)
			p := filepath.Join(e.root, cachesetup.ACLFile)
			require.NoError(t, os.Remove(p))
			ctx, cancel := context.WithCancel(context.Background())
			e.atStart = func(line string) {
				if strings.HasPrefix(line, cut) {
					cancel()
				}
			}
			e.stopOnCancel = true
			_, err := cachesetup.Ensure(ctx, e, e.files, testConfig(), adminPw)
			require.Error(t, err, cut)
			assert.NoFileExists(t, p, cut)
			e.atStart, e.stopOnCancel, e.log = nil, false, nil
			res := e.ensure()
			assert.NotContains(t, e.log, "copy")
			assert.Equal(t, cachesetup.KeysEmptied, res.Keys, "%s %s", image, cut)
			assert.FileExists(t, p)
		}
	}
}

// The command is stopped during the copy: the writes go again at once, nothing
// is stopped.
func TestKeys_CancelledDuringTheCopy(t *testing.T) {
	e := newKeysEnv(t, formerImage)
	e.slow = true
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	_, err := cachesetup.Ensure(ctx, e, e.files, testConfig(), adminPw)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []string{"config set repl-diskless-sync-delay 0", "pause 45s", "copy", "resume"}, e.log)
	e.noCopyLeft()
}

// The new Valkey does not start at all: the error is returned, without a copy
// left behind.
func TestKeys_NewValkeyDoesNotStart(t *testing.T) {
	e := newKeysEnv(t, formerImage)
	e.fake.On("docker run", system.Result{}, &system.ExitError{Cmd: "docker", Code: 125, Stderr: "address already in use"})
	e.atStart = func(line string) {
		if strings.HasPrefix(line, "docker rm") {
			e.gone()
		}
	}
	_, err := cachesetup.Ensure(context.Background(), e, e.files, testConfig(), adminPw)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "Port 6380 is already used by another program. The cache was emptied: Valkey did not start again.", se.Cause)
	assert.NotEmpty(t, se.Fix)
	e.noCopyLeft()
}

// gone: the container was removed.
func (e *keysEnv) gone() {
	e.fake.On("docker inspect -f {{.State.Status}}", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "Error: No such object: basalith-valkey"})
}

// Valkey started again but never answered, then stopped.
func TestKeys_NewValkeyStops(t *testing.T) {
	e := newKeysEnv(t, formerImage)
	e.atStart = func(line string) {
		if strings.HasPrefix(line, "docker run") || strings.HasPrefix(line, "docker restart") {
			existing(e.env, "exited", cachesetup.Image)
			e.dialErrs = slices.Repeat([]error{errors.New("connection refused")}, 1000)
		}
	}
	_, err := cachesetup.Ensure(context.Background(), e, e.files, testConfig(), adminPw)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, " The cache was emptied: Valkey did not start again.")
}

// Nothing is said of the keys when they are still there, or when there was
// none.
func TestKeys_FailureThatLosesNothing(t *testing.T) {
	t.Run("not stopped", func(t *testing.T) {
		e := newKeysEnv(t, formerImage)
		e.fake.On("docker stop", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "cannot stop container"})
		_, err := cachesetup.Ensure(context.Background(), e, e.files, testConfig(), adminPw)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "emptied")
		assert.Equal(t, "resume", e.log[len(e.log)-1], "the writes go on")
	})
	t.Run("no key", func(t *testing.T) {
		e := newKeysEnv(t, formerImage)
		e.admin.keys = 0
		e.fake.On("docker run", system.Result{}, &system.ExitError{Cmd: "docker", Code: 125, Stderr: "address already in use"})
		e.atStart = func(line string) {
			if strings.HasPrefix(line, "docker rm") {
				e.gone()
			}
		}
		_, err := cachesetup.Ensure(context.Background(), e, e.files, testConfig(), adminPw)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "emptied")
	})
}
