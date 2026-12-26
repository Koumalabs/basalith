package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

var t0 = time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)

const (
	oldBin = "old-binary"
	newBin = "new-binary"
)

// recFS records the writes in calls, then writes for real under Root.
type recFS struct {
	system.Files
	calls *[]string
	fail  map[string]error // path → write error
	// failFrom: path → number (from 1) of the first failing write.
	failFrom map[string]int
	count    map[string]int
}

func (f recFS) Write(path string, data []byte, perm fs.FileMode, owner, group string) error {
	*f.calls = append(*f.calls, "write:"+path)
	if err := f.fail[path]; err != nil {
		return err
	}
	f.count[path]++
	if n, ok := f.failFrom[path]; ok && f.count[path] >= n {
		return errors.New("no space left on device")
	}
	return f.Files.Write(path, data, perm, owner, group)
}

// env is a fake machine: the binaries are strings, each with
// its version and the result of its apply.
type env struct {
	t        *testing.T
	root     string
	calls    []string
	out, log bytes.Buffer
	in       string

	versions   map[string]string // content of the binary → version
	applyErr   map[string]error  // content of the binary → apply failure
	report     Report
	release    release.Release
	fetchErr   error
	backupErr  error
	writeFail  map[string]error
	installed  error
	file       string           // path of a --file
	noApply    map[string]bool  // content of the binary → does not know "upgrade apply"
	noModules  map[string]bool  // content of the binary → does not know the modules
	modulesOff []modules.Name   // disabled modules
	modulesErr error            // state of the modules unreadable
	probeErr   map[string]error // content of the binary → modules probe failed
	forgetErr  error
	failFrom   map[string]int
	secrets    []string
	readFile   func(string) ([]byte, error)
	restartErr error
	disableErr error
	// health is the result of the checks before the update.
	health []hostcheck.Result
	// applyHealth, if given, makes the fake apply go through the real
	// Apply, with these checks after the reconcile.
	applyHealth func() []hostcheck.Result
	gotKnown    [][]string // checks already failing passed to each apply
	screen      io.Writer  // screen; nil: out
	hangup      func()     // callback given to HoldSignals
	applyOut    string     // extra output of the fake apply
	onApply     func()     // called at the start of the fake apply
	preflight   error      // refusal of the current installation (Deps.Preflight)
	ipMode      bool       // the server has no domain (Deps.IPMode)
	pgUID       int        // uid of basalith-postgres (Deps.PostgresUID)
}

func newEnv(t *testing.T) *env {
	e := &env{
		t:         t,
		root:      t.TempDir(),
		versions:  map[string]string{oldBin: "v0.3.0", newBin: "v0.4.0"},
		applyErr:  map[string]error{},
		pgUID:     999,
		release:   release.Release{Version: "v0.4.0", Binary: []byte(newBin)},
		writeFail: map[string]error{},
		noApply:   map[string]bool{},
		noModules: map[string]bool{},
		probeErr:  map[string]error{},
		failFrom:  map[string]int{},
	}
	for _, d := range []string{"/usr/local/bin", "/var/lib/basalith"} {
		require.NoError(t, os.MkdirAll(filepath.Join(e.root, d), 0o755))
	}
	e.put(BinaryPath, oldBin)
	return e
}

func (e *env) put(path, content string) {
	require.NoError(e.t, os.WriteFile(filepath.Join(e.root, path), []byte(content), 0o755))
}

func (e *env) get(path string) string {
	b, err := os.ReadFile(filepath.Join(e.root, path))
	if errors.Is(err, fs.ErrNotExist) {
		return "<absent>"
	}
	require.NoError(e.t, err)
	return string(b)
}

func (e *env) state() State {
	var s State
	require.NoError(e.t, json.Unmarshal([]byte(e.get(StatePath)), &s))
	return s
}

func (e *env) deps() Deps {
	files := system.Files{Root: e.root}
	// The installed binaries are under Root; a copy of --file, elsewhere.
	read := func(path string) []byte {
		var b []byte
		var err error
		if path == BinaryPath || path == PreviousPath {
			b, err = files.Read(path)
		} else {
			b, err = os.ReadFile(path)
		}
		require.NoError(e.t, err)
		return b
	}
	readFile := e.readFile
	if readFile == nil {
		readFile = os.ReadFile
	}
	var screen io.Writer = &e.out
	if e.screen != nil {
		screen = e.screen
	}
	return Deps{
		Files:     recFS{Files: files, calls: &e.calls, fail: e.writeFail, failFrom: e.failFrom, count: map[string]int{}},
		Lock:      FileLock(files),
		Secrets:   e.secrets,
		Out:       screen,
		Log:       &e.log,
		In:        strings.NewReader(e.in),
		Now:       func() time.Time { return t0 },
		Installed: func() error { return e.installed },
		Fetch: func(_ context.Context, version string) (release.Release, error) {
			e.calls = append(e.calls, "fetch:"+version)
			return e.release, e.fetchErr
		},
		ReadFile: readFile,
		Version: func(_ context.Context, path string) (string, error) {
			c := string(read(path))
			e.calls = append(e.calls, "version:"+c)
			if path != BinaryPath {
				e.calls = append(e.calls, "version-path:"+path)
			}
			v, ok := e.versions[c]
			if !ok {
				return "", errors.New("unknown binary")
			}
			return v, nil
		},
		Health: func(context.Context) []hostcheck.Result {
			e.calls = append(e.calls, "health")
			return e.health
		},
		HoldSignals: func(onHangup func()) { e.calls = append(e.calls, "hold-signals"); e.hangup = onHangup },
		Apply: func(ctx context.Context, path string, known []string, out io.Writer) (Report, error) {
			c := string(read(path))
			e.calls = append(e.calls, "apply:"+c)
			e.gotKnown = append(e.gotKnown, known)
			if e.onApply != nil {
				e.onApply()
			}
			io.WriteString(out, e.applyOut)
			if e.applyHealth != nil && c == newBin {
				c := &clock{now: t0}
				return Report{}, Apply(ctx, ApplyDeps{Out: out, Known: known,
					Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{}, nil },
					Health:    func(context.Context) []hostcheck.Result { return e.applyHealth() },
					Now:       c.Now, Sleep: c.Sleep})
			}
			io.WriteString(out, "apply output ("+c+")\n")
			// A secret split between two writes.
			io.WriteString(out, "password s3cr")
			io.WriteString(out, "3t-pass\n")
			if err := e.applyErr[c]; err != nil {
				return Report{}, err
			}
			return e.report, nil
		},
		SupportsApply: func(_ context.Context, path string) bool {
			c := string(read(path))
			e.calls = append(e.calls, "probe:"+c)
			return !e.noApply[c]
		},
		SupportsModules: func(_ context.Context, path string) (bool, error) {
			c := string(read(path))
			e.calls = append(e.calls, "probe-modules:"+c)
			if path != BinaryPath && path != PreviousPath {
				e.calls = append(e.calls, "probe-modules-path:"+path)
			}
			if err := e.probeErr[c]; err != nil {
				return false, err
			}
			return !e.noModules[c], nil
		},
		ModulesOff: func() ([]modules.Name, error) { return e.modulesOff, e.modulesErr },
		Preflight: func(context.Context) error {
			e.calls = append(e.calls, "preflight")
			return e.preflight
		},
		IPMode:      func() (bool, error) { e.calls = append(e.calls, "ipmode"); return e.ipMode, nil },
		PostgresUID: func() (int, error) { e.calls = append(e.calls, "pguid"); return e.pgUID, nil },
		ProbeDir:    filepath.Join(e.root, "/var/lib/basalith"),
		ForgetUnits: func(context.Context) error {
			e.calls = append(e.calls, "forget-units")
			return e.forgetErr
		},
		Restart: func(_ context.Context, units ...string) error {
			e.calls = append(e.calls, "restart:"+strings.Join(units, " "))
			return e.restartErr
		},
		DisableUnits: func(_ context.Context, units ...string) error {
			e.calls = append(e.calls, "disable:"+strings.Join(units, " "))
			return e.disableErr
		},
		Backup: func(context.Context) ([]string, error) {
			e.calls = append(e.calls, "backup")
			if e.backupErr != nil {
				return nil, e.backupErr
			}
			return []string{"/var/backups/basalith/basalith/2026-11-12.dump"}, nil
		},
	}
}

func (e *env) run(o Options) error { return Run(context.Background(), e.deps(), o) }

// only keeps the calls whose prefix is in keep.
func only(calls []string, keep ...string) []string {
	var out []string
	for _, c := range calls {
		for _, k := range keep {
			if strings.HasPrefix(c, k) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

func TestUpgrade_HappyPath(t *testing.T) {
	e := newEnv(t)
	e.report = Report{PoolerRecreated: true, PostgresRecreated: true}
	require.NoError(t, e.run(Options{}))

	assert.Equal(t, []string{
		"backup",
		"write:" + PreviousPath,
		"write:" + StatePath,
		"write:" + BinaryPath,
		"apply:" + newBin,
		"write:" + StatePath,
	}, only(e.calls, "backup", "write:", "apply:"))
	assert.Equal(t, newBin, e.get(BinaryPath))
	assert.Equal(t, oldBin, e.get(PreviousPath))
	assert.Equal(t, State{From: "v0.3.0", To: "v0.4.0", Phase: Applied, At: t0}, e.state())
	assert.NotContains(t, e.calls, "version:"+newBin, "a signed candidate is never run before it is in place")

	out := e.out.String()
	assert.Contains(t, out, "Basalith v0.3.0 → v0.4.0: up to date\n")
	assert.Contains(t, out, "apply output ("+newBin+")")
	i := strings.Index(out, "up to date\n")
	assert.Contains(t, out[i:], "the pooler was restarted: a few seconds of refused connections")
	assert.Contains(t, out[i:], "Postgres was recreated")
	assert.Contains(t, e.log.String(), "apply output ("+newBin+")", "the apply output also goes to the log")
}

func TestUpgrade_HappyPath_NoPoolerLineWhenNotRecreated(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.run(Options{}))
	assert.NotContains(t, e.out.String(), "pooler")
	assert.NotContains(t, e.out.String(), "Postgres was")
}

func TestUpgrade_ApplyFailsRollsBack(t *testing.T) {
	e := newEnv(t)
	e.applyErr[newBin] = errors.New("the command failed (code 1)")
	err := e.run(Options{})
	require.Error(t, err)

	// "write:/usr/local/bin/basalith" also covers basalith.previous (prefix).
	assert.Equal(t, []string{"write:" + PreviousPath, "write:" + BinaryPath, "apply:" + newBin, "write:" + BinaryPath, "apply:" + oldBin},
		only(e.calls, "apply:", "write:"+BinaryPath), "the old binary is put back, then its apply run")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, Phase(RolledBack), e.state().Phase)
	assert.Contains(t, err.Error(), "the command failed (code 1)")
	assert.Contains(t, err.Error(), LogPath)
	assert.Contains(t, err.Error(), "v0.3.0")
}

func TestUpgrade_RollbackApplyFails(t *testing.T) {
	e := newEnv(t)
	e.applyErr[newBin] = errors.New("new failure")
	e.applyErr[oldBin] = errors.New("old failure")
	err := e.run(Options{})
	require.Error(t, err)
	msg := err.Error()
	assert.Contains(t, msg, "inconsistent")
	assert.Contains(t, msg, "sudo basalith doctor")
	assert.Contains(t, msg, "/var/backups/basalith/basalith/2026-11-12.dump")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, Phase(RolledBack), e.state().Phase)
}

func TestUpgrade_ResumesAfterInterruptedApply(t *testing.T) {
	e := newEnv(t)
	// Cut during step 4: new binary in place, old one kept, state "staged".
	e.put(BinaryPath, newBin)
	e.put(PreviousPath, oldBin)
	raw, _ := json.Marshal(State{From: "v0.3.0", To: "v0.4.0", Phase: Staged, At: t0.Add(-time.Hour)})
	e.put(StatePath, string(raw))
	// The relaunched update targets a version already in place after the return: nothing to do.
	e.release = release.Release{Version: "v0.3.0", Binary: []byte(oldBin)}

	require.NoError(t, e.run(Options{}))
	calls := only(e.calls, "apply:", "fetch:", "backup", "write:"+BinaryPath)
	require.GreaterOrEqual(t, len(calls), 3)
	assert.Equal(t, []string{"write:" + BinaryPath, "apply:" + oldBin, "fetch:"}, calls[:3],
		"rollback before any download")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Contains(t, e.out.String(), "an interrupted update was canceled")
	assert.Equal(t, Phase(RolledBack), e.state().Phase)
}

func TestUpgrade_ResumeRollbackFailsStops(t *testing.T) {
	e := newEnv(t)
	e.put(BinaryPath, newBin)
	e.put(PreviousPath, oldBin)
	raw, _ := json.Marshal(State{From: "v0.3.0", To: "v0.4.0", Phase: Staged, At: t0})
	e.put(StatePath, string(raw))
	e.applyErr[oldBin] = errors.New("old failure")

	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sudo basalith doctor")
	assert.Contains(t, err.Error(), "sudo basalith backup list")
	assert.Empty(t, only(e.calls, "fetch:", "backup"))
}

func TestUpgrade_BackupFailureTouchesNothing(t *testing.T) {
	e := newEnv(t)
	e.backupErr = errors.New("pg_dump: No space left on device")
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "df -h")
	assert.Contains(t, err.Error(), "No space left on device")
	assert.Contains(t, err.Error(), "the backup before the update failed (S3 upload included): nothing was changed")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, "<absent>", e.get(PreviousPath))
	assert.Equal(t, "<absent>", e.get(StatePath))
	assert.Empty(t, only(e.calls, "write:", "apply:"))
}

func TestUpgrade_PreviousCopyFailureTouchesNothing(t *testing.T) {
	e := newEnv(t)
	e.writeFail[PreviousPath] = errors.New("no space left on device")
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "df -h")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, "<absent>", e.get(StatePath))
	assert.Empty(t, only(e.calls, "apply:"))
}

func TestUpgrade_SameOrOlderVersion(t *testing.T) {
	t.Run("same digest: already up to date, code 0", func(t *testing.T) {
		e := newEnv(t)
		e.release = release.Release{Version: "v0.3.0", Binary: []byte(oldBin)}
		require.NoError(t, e.run(Options{}))
		assert.Contains(t, e.out.String(), "Basalith v0.3.0 is already up to date")
		assert.Empty(t, only(e.calls, "backup", "write:", "apply:"))
	})
	t.Run("same signed version: already up to date", func(t *testing.T) {
		e := newEnv(t)
		e.release = release.Release{Version: "v0.3.0", Binary: []byte("other-build")}
		require.NoError(t, e.run(Options{}))
		assert.Contains(t, e.out.String(), "Basalith v0.3.0 is already up to date")
		assert.Empty(t, only(e.calls, "backup", "write:", "apply:"))
	})
	t.Run("older: refused", func(t *testing.T) {
		e := newEnv(t)
		e.release = release.Release{Version: "v0.2.0", Binary: []byte("binary-v2")}
		err := e.run(Options{Version: "v0.2.0"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--allow-downgrade")
		assert.Equal(t, oldBin, e.get(BinaryPath))
		assert.Empty(t, only(e.calls, "backup", "write:", "apply:", "version:binary-v2"))
	})
	t.Run("older with --allow-downgrade", func(t *testing.T) {
		e := newEnv(t)
		e.release = release.Release{Version: "v0.2.0", Binary: []byte("binary-v2")}
		require.NoError(t, e.run(Options{Version: "v0.2.0", AllowDowngrade: true}))
		assert.Equal(t, "binary-v2", e.get(BinaryPath))
		assert.Contains(t, e.out.String(), "Basalith v0.3.0 → v0.2.0: up to date")
	})
	t.Run("--version passed to Fetch", func(t *testing.T) {
		e := newEnv(t)
		require.NoError(t, e.run(Options{Version: "v0.4.0"}))
		assert.Contains(t, e.calls, "fetch:v0.4.0")
	})
}

func TestUpgrade_UnsignedFileNeedsConfirmation(t *testing.T) {
	setup := func(t *testing.T) *env {
		e := newEnv(t)
		e.file = filepath.Join(t.TempDir(), "basalith")
		require.NoError(t, os.WriteFile(e.file, []byte(newBin), 0o755))
		return e
	}
	t.Run("without the phrase: refused, nothing run", func(t *testing.T) {
		e := setup(t)
		e.in = "yes\n"
		err := e.run(Options{File: e.file})
		require.Error(t, err)
		assert.Contains(t, e.out.String(), "Unsigned binary")
		assert.Empty(t, only(e.calls, "version:"+newBin, "backup", "write:", "apply:", "fetch:"))
		assert.Equal(t, oldBin, e.get(BinaryPath))
	})
	t.Run("with the phrase: version read by running the file", func(t *testing.T) {
		e := setup(t)
		e.in = "unsigned\n"
		require.NoError(t, e.run(Options{File: e.file}))
		assert.Contains(t, e.calls, "version:"+newBin)
		assert.Empty(t, only(e.calls, "fetch:"))
		assert.Equal(t, newBin, e.get(BinaryPath))
		assert.Contains(t, e.out.String(), "Basalith v0.3.0 → v0.4.0: up to date")
	})
	t.Run("--yes: no question, warning anyway", func(t *testing.T) {
		e := setup(t)
		require.NoError(t, e.run(Options{File: e.file, Yes: true}))
		assert.Contains(t, e.out.String(), "Unsigned binary")
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("development version: no comparison", func(t *testing.T) {
		e := setup(t)
		e.versions[newBin] = "dev"
		require.NoError(t, e.run(Options{File: e.file, Yes: true}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("--file and --version together: refused", func(t *testing.T) {
		e := setup(t)
		require.Error(t, e.run(Options{File: e.file, Version: "v0.4.0", Yes: true}))
		assert.Empty(t, only(e.calls, "version:", "fetch:", "backup", "write:"))
	})
}

func TestUpgrade_SignatureFailureTouchesNothing(t *testing.T) {
	e := newEnv(t)
	e.fetchErr = errors.New("invalid signature for checksums.txt")
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid signature")
	assert.Contains(t, err.Error(), "Nothing was changed")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, "<absent>", e.get(PreviousPath))
	assert.Empty(t, only(e.calls, "backup", "write:", "apply:"))
}

func TestUpgrade_NotInstalled(t *testing.T) {
	e := newEnv(t)
	e.installed = errors.New("the installation is not finished: run sudo basalith install again")
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sudo basalith install")
	assert.Empty(t, only(e.calls, "fetch:", "backup", "write:"))
}

// --- upgrade apply ---------------------------------------------------------

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }
func (c *clock) Sleep(_ context.Context, d time.Duration) error {
	c.now = c.now.Add(d)
	return nil
}

var (
	bad  = []hostcheck.Result{{ID: "containers", Title: "Containers", Detail: "basalith-pgbouncer: stopped", Status: hostcheck.Failed, Blocking: true}}
	good = []hostcheck.Result{{ID: "containers", Title: "Containers", Status: hostcheck.OK}, {ID: "backups", Title: "Sauvegardes", Status: hostcheck.Failed}}
)

func TestUpgradeApply_WaitsForHealth(t *testing.T) {
	c := &clock{now: t0}
	n := 0
	var got Report
	var out bytes.Buffer
	err := Apply(context.Background(), ApplyDeps{
		Out:       &out,
		Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{PoolerRecreated: true}, nil },
		Health: func(context.Context) []hostcheck.Result {
			n++
			if n <= 2 {
				return bad
			}
			return good
		},
		Now: c.Now, Sleep: c.Sleep,
		WriteReport: func(r Report) error { got = r; return nil },
	})
	require.NoError(t, err)
	// First clean reading at 6 s; a single clean reading is no longer enough:
	// it takes clean, identical readings over 10 s (18 s).
	assert.Equal(t, 7, n)
	assert.Equal(t, t0.Add(18*time.Second), c.now, "one try every 3 s")
	assert.Equal(t, Report{PoolerRecreated: true}, got)
}

func consoleOK(inst string) []hostcheck.Result {
	return []hostcheck.Result{{ID: "console", Title: "Console", Status: hostcheck.OK, Instances: []string{"basalith-console.service=" + inst}}}
}

// A service restarted between two clean readings (other InvocationID or
// NRestarts) restarts the 10 s stability window.
func TestUpgradeApply_RestartResetsStableWindow(t *testing.T) {
	c := &clock{now: t0}
	n := 0
	var out bytes.Buffer
	err := Apply(context.Background(), ApplyDeps{
		Out:       &out,
		Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{}, nil },
		Health: func(context.Context) []hostcheck.Result {
			n++
			if n == 1 {
				return consoleOK("a/0")
			}
			return consoleOK("b/1")
		},
		Now: c.Now, Sleep: c.Sleep,
	})
	require.NoError(t, err)
	assert.Equal(t, 6, n, "clean at 0 s (a), restarted at 3 s (b), stable from 3 to 15 s")
	assert.Equal(t, t0.Add(15*time.Second), c.now)
	assert.Contains(t, out.String(), "Installation verified.")
}

// A container restarted (StartedAt or RestartCount changed) also restarts
// the window.
func TestUpgradeApply_ContainerRestartResetsStableWindow(t *testing.T) {
	c := &clock{now: t0}
	n := 0
	err := Apply(context.Background(), ApplyDeps{
		Out:       io.Discard,
		Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{}, nil },
		Health: func(context.Context) []hostcheck.Result {
			n++
			inst := "basalith-postgres=T2/1"
			if n <= 2 {
				inst = "basalith-postgres=T1/0"
			}
			return append(consoleOK("a/0"), hostcheck.Result{ID: "containers", Title: "Containers", Status: hostcheck.OK, Instances: []string{inst}})
		},
		Now: c.Now, Sleep: c.Sleep,
	})
	require.NoError(t, err)
	assert.Equal(t, 7, n, "clean at 0 s, container restarted at 6 s, stable from 6 to 18 s")
	assert.Equal(t, t0.Add(18*time.Second), c.now)
}

// Measured on a VM: a console in a restart loop sometimes gave a
// clean reading. Clean readings but always another invocation: failure.
func TestUpgradeApply_NeverStableFails(t *testing.T) {
	c := &clock{now: t0}
	n := 0
	var out bytes.Buffer
	err := Apply(context.Background(), ApplyDeps{
		Out:       &out,
		Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{}, nil },
		Health: func(context.Context) []hostcheck.Result {
			n++
			return consoleOK(fmt.Sprintf("i%d/%d", n, n))
		},
		Now: c.Now, Sleep: c.Sleep,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "basalith-console.service")
	assert.Contains(t, err.Error(), "restart")
	assert.NotContains(t, out.String(), "Installation verified.")
	assert.Equal(t, t0.Add(90*time.Second), c.now)
}

func TestUpgradeApply_HealthTimeout(t *testing.T) {
	c := &clock{now: t0}
	reported := false
	err := Apply(context.Background(), ApplyDeps{
		Out:       io.Discard,
		Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{}, nil },
		Health:    func(context.Context) []hostcheck.Result { return bad },
		Now:       c.Now, Sleep: c.Sleep,
		WriteReport: func(Report) error { reported = true; return nil },
	})
	require.Error(t, err)
	assert.Equal(t, t0.Add(90*time.Second), c.now)
	assert.Contains(t, err.Error(), "basalith-pgbouncer: stopped")
	assert.False(t, reported)
}

func TestUpgradeApply_ReconcileFails(t *testing.T) {
	c := &clock{now: t0}
	checked := false
	err := Apply(context.Background(), ApplyDeps{
		Out: io.Discard,
		Reconcile: func(context.Context) (install.Summary, error) {
			return install.Summary{}, errors.New("step 5 failed")
		},
		Health: func(context.Context) []hostcheck.Result { checked = true; return good },
		Now:    c.Now, Sleep: c.Sleep,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "step 5 failed")
	assert.False(t, checked)
}

// --- running the binaries --------------------------------------------------

func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "basalith")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755))
	return p
}

func TestExecVersion(t *testing.T) {
	v, err := ExecVersion(context.Background(), script(t, `[ "$1" = version ] && echo "basalith v1.2.3"`))
	require.NoError(t, err)
	assert.Equal(t, "v1.2.3", v)

	_, err = ExecVersion(context.Background(), script(t, `echo "something else"`))
	assert.Error(t, err)
}

func TestExecApply_PassesReport(t *testing.T) {
	p := script(t, `[ "$1 $2" = "upgrade apply" ] || exit 2
echo "steps"
printf '{"poolerRecreated":true}' > "$`+ReportEnv+`"`)
	var out bytes.Buffer
	rep, err := ExecApply(context.Background(), p, nil, &out)
	require.NoError(t, err)
	assert.Equal(t, Report{PoolerRecreated: true}, rep)
	assert.Equal(t, "steps\n", out.String())
}

func TestExecApply_FailureAndNoReport(t *testing.T) {
	rep, err := ExecApply(context.Background(), script(t, "echo failed >&2\nexit 3"), nil, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "code 3")
	assert.Equal(t, Report{}, rep)

	rep, err = ExecApply(context.Background(), script(t, "exit 0"), nil, io.Discard)
	require.NoError(t, err, "an old binary without a summary is not a failure")
	assert.Equal(t, Report{}, rep)
}

func TestWriteReportFromEnv(t *testing.T) {
	p := filepath.Join(t.TempDir(), "report.json")
	t.Setenv(ReportEnv, p)
	require.NoError(t, WriteReportFromEnv(Report{PostgresRestarted: true}))
	raw, err := os.ReadFile(p)
	require.NoError(t, err)
	assert.JSONEq(t, `{"postgresRestarted":true,"postgresRecreated":false,"poolerRecreated":false}`, string(raw))

	t.Setenv(ReportEnv, "")
	assert.NoError(t, WriteReportFromEnv(Report{}))
}

// --- review, round 1 -----------------------------------------------------

func TestUpgrade_LockHeldRefuses(t *testing.T) {
	e := newEnv(t)
	files := system.Files{Root: e.root}
	f, err := files.OpenLock(LockPath, 0o600)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

	err = e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Another Basalith command (installation, update, uninstall, module, certificate or alerts) is already running")
	assert.Empty(t, only(e.calls, "fetch:", "backup", "write:", "apply:", "version:"))
	assert.Equal(t, oldBin, e.get(BinaryPath))
	require.NoError(t, f.Close())

	// Released after a normal run.
	require.NoError(t, e.run(Options{}))
	g, err := files.OpenLock(LockPath, 0o600)
	require.NoError(t, err)
	defer g.Close()
	assert.NoError(t, syscall.Flock(int(g.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
}

func TestUpgrade_StagedWhileLockedIsNotRolledBack(t *testing.T) {
	e := newEnv(t)
	e.put(BinaryPath, newBin)
	e.put(PreviousPath, oldBin)
	raw, _ := json.Marshal(State{From: "v0.3.0", To: "v0.4.0", Phase: Staged, At: t0})
	e.put(StatePath, string(raw))
	f, err := system.Files{Root: e.root}.OpenLock(LockPath, 0o600)
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

	require.Error(t, e.run(Options{}))
	assert.Equal(t, newBin, e.get(BinaryPath), "the update in progress is not undone")
	assert.Equal(t, Phase(Staged), e.state().Phase)
}

func TestUpgrade_OldBinaryWithoutApplyNeedsConfirmation(t *testing.T) {
	t.Run("without the phrase: refused before any change", func(t *testing.T) {
		e := newEnv(t)
		e.noApply[oldBin] = true
		err := e.run(Options{})
		require.Error(t, err)
		assert.Contains(t, e.out.String(), "the old version cannot roll back automatically: if it fails, you will have to run sudo basalith install again with the old binary")
		assert.Empty(t, only(e.calls, "backup", "write:", "apply:"))
		assert.Equal(t, oldBin, e.get(BinaryPath))
	})
	t.Run("with the phrase", func(t *testing.T) {
		e := newEnv(t)
		e.noApply[oldBin] = true
		e.in = "no rollback\n"
		require.NoError(t, e.run(Options{}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("--yes", func(t *testing.T) {
		e := newEnv(t)
		e.noApply[oldBin] = true
		require.NoError(t, e.run(Options{Yes: true}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("--file then old without apply: two phrases on the same input", func(t *testing.T) {
		e := newEnv(t)
		e.noApply[oldBin] = true
		e.file = filepath.Join(t.TempDir(), "basalith")
		require.NoError(t, os.WriteFile(e.file, []byte(newBin), 0o755))
		e.in = "unsigned\nno rollback\n"
		require.NoError(t, e.run(Options{File: e.file}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("old with apply: no question", func(t *testing.T) {
		e := newEnv(t)
		require.NoError(t, e.run(Options{}))
		assert.Contains(t, e.calls, "probe:"+oldBin)
		assert.NotContains(t, e.out.String(), "no rollback")
	})
}

func TestUpgrade_RollbackWithoutApplyRestartsUnits(t *testing.T) {
	e := newEnv(t)
	e.noApply[oldBin] = true
	e.applyErr[newBin] = errors.New("new failure")
	err := e.run(Options{Yes: true})
	require.Error(t, err)
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.NotContains(t, e.calls, "apply:"+oldBin)
	assert.Contains(t, e.calls, "restart:basalith-console.service basalith-pooler-log.service")
	assert.Equal(t, Phase(RolledBack), e.state().Phase)
	msg := err.Error()
	assert.Contains(t, msg, "new failure")
	assert.Contains(t, msg, "configuration of Basalith v0.4.0 may have remained")
	assert.Contains(t, msg, LogPath)
	assert.Contains(t, msg, "sudo basalith doctor")
	assert.NotContains(t, msg, "inconsistent")
}

func TestUpgrade_RollbackWithoutApplyRestartFails(t *testing.T) {
	e := newEnv(t)
	e.noApply[oldBin] = true
	e.applyErr[newBin] = errors.New("new failure")
	e.restartErr = errors.New("systemctl failed")
	err := e.run(Options{Yes: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "systemctl failed")
	assert.Contains(t, err.Error(), "sudo basalith doctor")
	assert.Equal(t, oldBin, e.get(BinaryPath))
}

func TestUpgrade_RolledBackStateWriteFailsIsWarning(t *testing.T) {
	e := newEnv(t)
	e.applyErr[newBin] = errors.New("new failure")
	e.failFrom[StatePath] = 2 // "staged" passes, "rolled-back" fails
	err := e.run(Options{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "inconsistent")
	assert.Contains(t, err.Error(), "put back in place")
	assert.Contains(t, e.out.String(), "Warning")
	assert.Contains(t, e.out.String(), StatePath)
	assert.Equal(t, oldBin, e.get(BinaryPath))
}

func TestUpgrade_FileReadOnceCopyExecuted(t *testing.T) {
	e := newEnv(t)
	e.file = filepath.Join(t.TempDir(), "basalith")
	require.NoError(t, os.WriteFile(e.file, []byte(newBin), 0o755))
	reads := 0
	e.readFile = func(p string) ([]byte, error) {
		reads++
		b, err := os.ReadFile(p)
		// The file changes right after being read: we install what was read anyway.
		require.NoError(t, os.WriteFile(p, []byte("trapped"), 0o755))
		return b, err
	}
	require.NoError(t, e.run(Options{File: e.file, Yes: true}))
	assert.Equal(t, 1, reads)
	assert.Equal(t, newBin, e.get(BinaryPath))
	var paths []string
	for _, c := range only(e.calls, "version-path:") {
		paths = append(paths, strings.TrimPrefix(c, "version-path:"))
	}
	require.Len(t, paths, 1)
	assert.NotEqual(t, e.file, paths[0], "the version is read from a private copy")
	_, err := os.Stat(paths[0])
	assert.True(t, errors.Is(err, fs.ErrNotExist), "copy deleted afterwards")
}

func TestUpgrade_ApplyOutputRedacted(t *testing.T) {
	e := newEnv(t)
	e.secrets = []string{"s3cr3t-pass"}
	require.NoError(t, e.run(Options{}))
	for name, s := range map[string]string{"screen": e.out.String(), "log": e.log.String()} {
		assert.NotContains(t, s, "s3cr3t-pass", name)
		assert.Contains(t, s, "password "+system.Masque+"\n", name)
	}
}

func TestExecSupportsApply(t *testing.T) {
	assert.True(t, ExecSupportsApply(context.Background(), script(t, `[ "$1 $2 $3" = "upgrade apply --help" ]`)))
	assert.False(t, ExecSupportsApply(context.Background(), script(t, `echo 'unknown command "upgrade"' >&2; exit 1`)))
}

func TestExecSupportsModules(t *testing.T) {
	ok, err := ExecSupportsModules(context.Background(), script(t, `[ "$1 $2 $3" = "module list --help" ]`))
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = ExecSupportsModules(context.Background(), script(t, `echo 'unknown command "module"' >&2; exit 1`))
	require.NoError(t, err)
	assert.False(t, ok)

	// Cannot run (non executable file, like on a noexec /tmp):
	// an error, not "does not know the modules".
	p := filepath.Join(t.TempDir(), "basalith")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o600))
	_, err = ExecSupportsModules(context.Background(), p)
	require.Error(t, err)
}

// --- final review ------------------------------------------------------

var diskLow = hostcheck.Result{ID: "disk", Title: "Disk", Detail: "4% free on /", Status: hostcheck.Failed, Blocking: true}

// A blocking failure from before the update would make it fail after 90 s,
// after backup, reconcile and rollback: refused right away.
func TestUpgrade_UnhealthyRefusesBeforeAnything(t *testing.T) {
	e := newEnv(t)
	e.health = []hostcheck.Result{{ID: "containers", Status: hostcheck.OK}, diskLow}
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Nothing was changed: first fix Disk: 4% free on /")
	assert.Contains(t, err.Error(), "sudo basalith doctor")
	assert.Contains(t, err.Error(), "--allow-unhealthy")
	assert.Empty(t, only(e.calls, "backup", "write:", "apply:", "hold-signals"))
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, "<absent>", e.get(PreviousPath))
	assert.Equal(t, "<absent>", e.get(StatePath))
}

// The disk filling up (80 % used) is a note: it neither refuses the
// update nor makes it roll back.
func TestUpgrade_DiskNoteDoesNotBlock(t *testing.T) {
	e := newEnv(t)
	note := hostcheck.Result{ID: "disk", Title: "Disk", Detail: "15% free on /var/lib: the disk is filling up", Status: hostcheck.Failed}
	e.health = []hostcheck.Result{{ID: "containers", Status: hostcheck.OK}, note}
	e.applyHealth = func() []hostcheck.Result { return []hostcheck.Result{{ID: "containers", Status: hostcheck.OK}, note} }
	require.NoError(t, e.run(Options{}))
	assert.Equal(t, newBin, e.get(BinaryPath))
}

// Health is checked before the backup (step 2).
func TestUpgrade_HealthCheckedBeforeBackup(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.run(Options{}))
	assert.Equal(t, []string{"health", "backup"}, only(e.calls, "health", "backup"))
	assert.Equal(t, [][]string{nil}, e.gotKnown)
}

// --allow-unhealthy: the checks already failing do not make it roll
// back if they still fail after the update.
func TestUpgrade_AllowUnhealthySameFailureSucceeds(t *testing.T) {
	e := newEnv(t)
	e.health = []hostcheck.Result{diskLow}
	e.applyHealth = func() []hostcheck.Result { return []hostcheck.Result{diskLow} }
	require.NoError(t, e.run(Options{AllowUnhealthy: true}))
	assert.Equal(t, newBin, e.get(BinaryPath))
	assert.Equal(t, Phase(Applied), e.state().Phase)
	assert.Equal(t, [][]string{{"disk|4% free on /"}}, e.gotKnown)
	assert.Contains(t, e.out.String(), "--allow-unhealthy")
	assert.Contains(t, e.out.String(), "Still failing, as before the update: Disk")
}

// --allow-unhealthy: a check that passed before and fails after is a
// regression, so rollback.
func TestUpgrade_AllowUnhealthyNewFailureRollsBack(t *testing.T) {
	e := newEnv(t)
	e.health = []hostcheck.Result{diskLow}
	e.applyHealth = func() []hostcheck.Result { return append([]hostcheck.Result{diskLow}, bad...) }
	err := e.run(Options{AllowUnhealthy: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "basalith-pgbouncer: stopped")
	assert.NotContains(t, err.Error(), "4% free", "only the regression is cited")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, Phase(RolledBack), e.state().Phase)
	assert.Equal(t, [][]string{{"disk|4% free on /"}, {"disk|4% free on /"}}, e.gotKnown, "the rollback ignores the same items")
}

// The terminal may disappear: the hangup is ignored as soon as the
// replacement starts, and during a resumed rollback.
func TestUpgrade_HoldsSignalsFromReplace(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.run(Options{}))
	assert.Equal(t, []string{"backup", "hold-signals", "write:" + PreviousPath},
		only(e.calls, "backup", "hold-signals", "write:"+PreviousPath))

	e = newEnv(t)
	e.put(BinaryPath, newBin)
	e.put(PreviousPath, oldBin)
	raw, _ := json.Marshal(State{From: "v0.3.0", To: "v0.4.0", Phase: Staged, At: t0})
	e.put(StatePath, string(raw))
	e.release = release.Release{Version: "v0.3.0", Binary: []byte(oldBin)}
	require.NoError(t, e.run(Options{}))
	calls := only(e.calls, "hold-signals", "write:"+BinaryPath)
	require.GreaterOrEqual(t, len(calls), 2, "%v", calls)
	assert.Equal(t, []string{"hold-signals", "write:" + BinaryPath}, calls[:2])
}

type brokenScreen struct{}

func (brokenScreen) Write([]byte) (int, error) { return 0, syscall.EIO }

// After an SSH cut, the screen returns EIO: the log must receive everything.
func TestUpgrade_ScreenErrorsDoNotStopLog(t *testing.T) {
	e := newEnv(t)
	e.screen = brokenScreen{}
	require.NoError(t, e.run(Options{}))
	log := e.log.String()
	assert.Contains(t, log, "Putting Basalith v0.4.0 in place")
	assert.Contains(t, log, "apply output ("+newBin+")")
	assert.Contains(t, log, "Basalith v0.3.0 → v0.4.0: up to date")
}

func TestReadState(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	st, err := ReadState(f)
	require.NoError(t, err)
	assert.Equal(t, State{}, st)

	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	raw, _ := json.Marshal(State{From: "v0.3.0", To: "v0.4.0", Phase: Staged, At: t0})
	require.NoError(t, os.WriteFile(filepath.Join(root, StatePath), raw, 0o600))
	st, err = ReadState(f)
	require.NoError(t, err)
	assert.Equal(t, State{From: "v0.3.0", To: "v0.4.0", Phase: Staged, At: t0}, st)
}

func TestExecApply_NamesKillingSignal(t *testing.T) {
	_, err := ExecApply(context.Background(), script(t, "kill -HUP $$\nsleep 5"), nil, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "killed by signal SIGHUP")
	assert.NotContains(t, err.Error(), "code -1")
}

// The child runs in its own group: the terminal hangup, sent
// to the foreground group, does not touch it.
func TestExecApply_OwnProcessGroup(t *testing.T) {
	var out bytes.Buffer
	_, err := ExecApply(context.Background(), script(t, `ps -o pgid= -p $$`), nil, &out)
	require.NoError(t, err)
	assert.NotEqual(t, strconv.Itoa(syscall.Getpgrp()), strings.TrimSpace(out.String()))
}

func TestExecApply_PassesKnownFailures(t *testing.T) {
	var out bytes.Buffer
	known := []string{"console/basalith-backup.timer", "disk|4% free, on /"}
	_, err := ExecApply(context.Background(), script(t, `printf '%s' "$`+KnownFailuresEnv+`"`), known, &out)
	require.NoError(t, err)

	t.Setenv(KnownFailuresEnv, out.String())
	assert.Equal(t, known, KnownFailuresFromEnv(), "commas and spaces kept")
	t.Setenv(KnownFailuresEnv, "")
	assert.Nil(t, KnownFailuresFromEnv())
}

func TestUpgradeApply_IgnoresKnownFailures(t *testing.T) {
	c := &clock{now: t0}
	var out bytes.Buffer
	err := Apply(context.Background(), ApplyDeps{
		Out: &out, Known: []string{"disk|4% free on /"},
		Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{}, nil },
		Health:    func(context.Context) []hostcheck.Result { return []hostcheck.Result{diskLow} },
		Now:       c.Now, Sleep: c.Sleep,
	})
	require.NoError(t, err)
	// No wait due to the known failure: only the stability window
	// (10 s, readings every 3 s), like a healthy installation.
	assert.Equal(t, t0.Add(12*time.Second), c.now, "no wait for a known failure beyond the stability window")
}

func consoleDown(units ...string) hostcheck.Result {
	return hostcheck.Result{ID: "console", Title: "Console", Detail: strings.Join(units, "; ") + " is inactive",
		Status: hostcheck.Failed, Blocking: true, Failures: units}
}

// The new binary checks what only its version installs: a unit whose
// file does not exist yet does not block the preliminary check; it
// is required after the reconcile.
func TestUpgrade_AbsentUnitDoesNotBlockPreCheck(t *testing.T) {
	e := newEnv(t)
	absent := consoleDown("basalith-pooler-log.service")
	absent.Absent = []string{"basalith-pooler-log.service"}
	e.health = []hostcheck.Result{absent}
	e.applyHealth = func() []hostcheck.Result { return nil }
	require.NoError(t, e.run(Options{}))
	assert.Equal(t, Phase(Applied), e.state().Phase)
	assert.Equal(t, [][]string{nil}, e.gotKnown, "the absent unit is not a known failure: apply requires it")

	// Still absent after apply: rollback.
	e = newEnv(t)
	e.health = []hostcheck.Result{absent}
	e.applyHealth = func() []hostcheck.Result { return []hostcheck.Result{consoleDown("basalith-pooler-log.service")} }
	require.Error(t, e.run(Options{}))
	assert.Equal(t, Phase(RolledBack), e.state().Phase)

	// Present but inactive: refused.
	e = newEnv(t)
	e.health = []hostcheck.Result{consoleDown("basalith-pooler-log.service")}
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "first fix Console")
	assert.Empty(t, only(e.calls, "backup", "write:"))
}

// The detail rebuilt without the absent items keeps the separator of
// doctor: "; ".
func TestInstalledFailures_DetailJoinedWithSemicolon(t *testing.T) {
	r := hostcheck.Result{ID: "console", Title: "Console", Status: hostcheck.Failed, Blocking: true,
		Failures:       []string{"a.service", "b.timer", "c.service"},
		FailureDetails: []string{"a.service is inactive", "b.timer is inactive", "c.service is inactive"},
		Absent:         []string{"b.timer"}}
	out := installedFailures([]hostcheck.Result{r})
	require.Len(t, out, 1)
	assert.Equal(t, "a.service is inactive; c.service is inactive", out[0].Detail)
}

// The refusal and the warning only cite the items really failing,
// not those that the new version will install (absent).
func TestUpgrade_RefusalOmitsAbsentElements(t *testing.T) {
	mixed := hostcheck.Result{ID: "console", Title: "Console",
		Detail: "basalith-backup.timer is inactive; basalith-pooler-log.service is inactive",
		Status: hostcheck.Failed, Blocking: true,
		Failures:       []string{"basalith-backup.timer", "basalith-pooler-log.service"},
		FailureDetails: []string{"basalith-backup.timer is inactive", "basalith-pooler-log.service is inactive"},
		Absent:         []string{"basalith-pooler-log.service"}}
	e := newEnv(t)
	e.health = []hostcheck.Result{mixed}
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "first fix Console: basalith-backup.timer is inactive (details")
	assert.NotContains(t, err.Error(), "pooler-log")

	e = newEnv(t)
	e.health = []hostcheck.Result{mixed}
	e.applyHealth = func() []hostcheck.Result { return []hostcheck.Result{consoleDown("basalith-backup.timer")} }
	require.NoError(t, e.run(Options{AllowUnhealthy: true}))
	assert.Contains(t, e.out.String(), "checks already failing: Console: basalith-backup.timer is inactive.")
	assert.NotContains(t, e.out.String(), "pooler-log")
}

// --allow-unhealthy compares the failing items, not the check: backup
// timer stopped before, console that no longer starts after → rollback.
func TestUpgrade_AllowUnhealthyComparesElements(t *testing.T) {
	e := newEnv(t)
	e.health = []hostcheck.Result{consoleDown("basalith-backup.timer")}
	e.applyHealth = func() []hostcheck.Result {
		return []hostcheck.Result{consoleDown("basalith-backup.timer", "basalith-console.service")}
	}
	err := e.run(Options{AllowUnhealthy: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "basalith-console.service")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, Phase(RolledBack), e.state().Phase)
	assert.Equal(t, []string{"console/basalith-backup.timer"}, e.gotKnown[0])

	// The same item alone, still failing: success.
	e = newEnv(t)
	e.health = []hostcheck.Result{consoleDown("basalith-backup.timer")}
	e.applyHealth = func() []hostcheck.Result { return []hostcheck.Result{consoleDown("basalith-backup.timer")} }
	require.NoError(t, e.run(Options{AllowUnhealthy: true}))
	assert.Contains(t, e.out.String(), "Still failing, as before the update: Console: basalith-backup.timer")
}

// A check that does not name its items is compared by its exact message.
// (The disk names its item since pass 3: the certificate serves as an example.)
func TestUpgrade_AllowUnhealthyUnnamedComparesDetail(t *testing.T) {
	cert := hostcheck.Result{ID: "cert", Title: "Certificate", Detail: "expires on Nov 20, 2026 (in 7 days)", Status: hostcheck.Failed, Blocking: true}
	e := newEnv(t)
	e.health = []hostcheck.Result{cert}
	worse := cert
	worse.Detail = "expired since 12/11/2026"
	e.applyHealth = func() []hostcheck.Result { return []hostcheck.Result{worse} }
	require.Error(t, e.run(Options{AllowUnhealthy: true}))
	assert.Equal(t, Phase(RolledBack), e.state().Phase)
}

// Disk at 6% before, 5% after (backups, image): same item
// "/var/lib", no regression.
func TestUpgrade_AllowUnhealthyDiskRoundingIsNotRegression(t *testing.T) {
	disk := func(pct int) hostcheck.Result {
		return hostcheck.Result{ID: "disk", Title: "Disk", Detail: fmt.Sprintf("%d%% free on /var/lib (more than 10%% needed)", pct),
			Status: hostcheck.Failed, Blocking: true, Failures: []string{"/var/lib"}}
	}
	e := newEnv(t)
	e.health = []hostcheck.Result{disk(6)}
	e.applyHealth = func() []hostcheck.Result { return []hostcheck.Result{disk(5)} }
	require.NoError(t, e.run(Options{AllowUnhealthy: true}))
	assert.Equal(t, Phase(Applied), e.state().Phase)
	assert.Equal(t, []string{"disk//var/lib"}, e.gotKnown[0])
}

// blockedScreen imitates the sudo pty after an SSH cut: the write does not
// return an error, it never returns.
type blockedScreen struct{ n atomic.Int64 }

func (b *blockedScreen) Write(p []byte) (int, error) {
	b.n.Add(1)
	select {}
}

// The screen never blocks the update: it finishes, the state goes to
// applied, the lock is released and the log is complete.
func TestUpgrade_BlockedScreenDoesNotBlock(t *testing.T) {
	old := screenDrain
	screenDrain = 50 * time.Millisecond
	t.Cleanup(func() { screenDrain = old })
	e := newEnv(t)
	e.screen = &blockedScreen{}
	e.applyOut = strings.Repeat("apply output line, long enough to fill the buffer\n", 10000) // ~620 KiB
	done := make(chan error, 1)
	go func() { done <- e.run(Options{}) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("upgrade blocked by the screen")
	}
	assert.Equal(t, Phase(Applied), e.state().Phase)
	unlock, err := FileLock(system.Files{Root: e.root})()
	require.NoError(t, err, "lock released")
	unlock()
	log := e.log.String()
	assert.Contains(t, log, "Basalith v0.3.0 → v0.4.0: up to date")
	assert.Equal(t, 1, strings.Count(log, "screen output lost"), "noted only once")
}

// After the hangup, nothing goes to the screen anymore.
//
// Stop drops what was still waiting to be written (the terminal is no longer there
// to read it): whether "Putting…", written right before the apply, is already
// on the screen at the time of the hangup depends on the scheduling of the
// screen goroutine. The test therefore waits until it has written everything before
// hanging up: it checks what follows the hangup, not a race.
func TestUpgrade_HangupStopsScreen(t *testing.T) {
	e := newEnv(t)
	scr := NewScreen(&e.out)
	t.Cleanup(scr.Close)
	e.screen = scr
	e.onApply = func() {
		require.NotNil(t, e.hangup)
		require.True(t, scr.drain(5*time.Second), "screen drained before the hangup")
		e.hangup()
	}
	require.NoError(t, e.run(Options{}))
	assert.Contains(t, e.out.String(), "Putting Basalith v0.4.0 in place")
	assert.NotContains(t, e.out.String(), "apply output", "written after the hangup")
	assert.Contains(t, e.log.String(), "apply output ("+newBin+")")
	assert.Contains(t, e.log.String(), "Basalith v0.3.0 → v0.4.0: up to date")
}

// Ctrl-C or SIGTERM: the whole group of the child is stopped (SIGTERM, then
// SIGKILL after a delay) before the rollback begins; a
// grandchild that ignores SIGTERM does not survive.
func TestExecApply_CancelKillsWholeGroup(t *testing.T) {
	old := applyKillDelay
	applyKillDelay = 200 * time.Millisecond
	t.Cleanup(func() { applyKillDelay = old })
	pidFile := filepath.Join(t.TempDir(), "pid")
	p := script(t, `sh -c 'trap "" TERM; while :; do sleep 1; done' &
echo $! > `+pidFile+`
wait`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			if raw, err := os.ReadFile(pidFile); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
				cancel()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	start := time.Now()
	_, err := ExecApply(ctx, p, nil, io.Discard)
	require.Error(t, err)
	require.Less(t, time.Since(start), 5*time.Second)
	raw, rerr := os.ReadFile(pidFile)
	require.NoError(t, rerr)
	pid, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, perr)
	// The grandchild is dead (or a zombie reclaimed by init): kill -0 fails.
	require.Eventually(t, func() bool { return syscall.Kill(pid, 0) != nil }, 2*time.Second, 20*time.Millisecond,
		"grandchild %d still alive", pid)
}

// After the resume of an interrupted update in the same run, the
// refusal for health does not say "Nothing was changed": it says what was.
func TestUpgrade_HealthRefusalAfterResumeSaysWhatChanged(t *testing.T) {
	e := newEnv(t)
	e.put(BinaryPath, newBin)
	e.put(PreviousPath, oldBin)
	raw, _ := json.Marshal(State{From: "v0.3.0", To: "v0.4.0", Phase: Staged, At: t0})
	e.put(StatePath, string(raw))
	e.health = []hostcheck.Result{diskLow}
	err := e.run(Options{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "Nothing was changed")
	assert.Contains(t, err.Error(), "The interrupted update to Basalith v0.4.0 was canceled: Basalith v0.3.0 is back in place. Nothing else was changed: first fix Disk")
}

// Cut during the health check: the log says that nothing was changed.
func TestUpgrade_CancelDuringHealthSaysNothingChanged(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	d := e.deps()
	d.Health = func(context.Context) []hostcheck.Result { cancel(); return nil }
	err := Run(ctx, d, Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Interrupted during the installation check: nothing was changed.")
	assert.Contains(t, e.log.String(), "failed: Interrupted during the installation check: nothing was changed.")
	assert.Empty(t, only(e.calls, "backup", "write:"))
}

// The lock is common to all the commands that change the machine
// (install, upgrade, uninstall, module, cert, alerts): the message cannot
// say which one holds it.
func TestErrBusy_Generic(t *testing.T) {
	assert.Equal(t, "Another Basalith command (installation, update, uninstall, module, certificate or alerts) is already running (lock /var/lib/basalith/upgrade.lock): wait for it to finish, then run again.", ErrBusy.Error())
}

// applyWith runs Apply with these known failures and this health reading.
func applyWith(t *testing.T, known []string, rs ...hostcheck.Result) (string, error) {
	t.Helper()
	c := &clock{now: t0}
	var out bytes.Buffer
	err := Apply(context.Background(), ApplyDeps{
		Out: &out, Known: known,
		Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{}, nil },
		Health:    func(context.Context) []hostcheck.Result { return rs },
		Now:       c.Now, Sleep: c.Sleep,
	})
	return out.String(), err
}

// First update from a version from before the modules: the earlier binary
// named the timers and the log copy under "console".
// The same unit, filed elsewhere by the new binary, stays known.
func TestUpgradeApply_LegacyUnitKeysStillKnown(t *testing.T) {
	for _, c := range []struct{ old, id, unit string }{
		{"console/basalith-backup.timer", "backups", "basalith-backup.timer"},
		{"console/basalith-cert-renew.timer", "cert", "basalith-cert-renew.timer"},
		{"console/basalith-pooler-log.service", "services", "basalith-pooler-log.service"},
	} {
		r := hostcheck.Result{ID: c.id, Title: c.id, Detail: c.unit + " is inactive", Status: hostcheck.Failed, Blocking: true,
			Failures: []string{c.unit}, FailureDetails: []string{c.unit + " is inactive"}}
		out, err := applyWith(t, []string{c.old}, r)
		require.NoError(t, err, c.old)
		assert.Contains(t, out, "Still failing, as before the update: "+c.id+": "+c.unit)

		// Another unit failing remains a regression.
		r2 := r
		r2.Failures = []string{c.unit, "basalith-collector.service"}
		r2.FailureDetails = []string{c.unit + " is inactive", "basalith-collector.service is inactive"}
		r2.Detail = strings.Join(r2.FailureDetails, "; ")
		_, err = applyWith(t, []string{c.old}, r2)
		require.Error(t, err, c.old)
		assert.Contains(t, err.Error(), "basalith-collector.service")
	}

	// A known message without an item ("cert|…") is the same named message.
	cert := hostcheck.Result{ID: "cert", Title: "Certificate", Detail: "expires on Nov 20, 2026 (in 7 days); basalith-cert-renew.timer is inactive",
		Status: hostcheck.Failed, Blocking: true,
		Failures:       []string{"expires on Nov 20, 2026 (in 7 days)", "basalith-cert-renew.timer"},
		FailureDetails: []string{"expires on Nov 20, 2026 (in 7 days)", "basalith-cert-renew.timer is inactive"}}
	_, err := applyWith(t, []string{"cert|expires on Nov 20, 2026 (in 7 days)", "console/basalith-cert-renew.timer"}, cert)
	require.NoError(t, err)
	// Another message, for its part, is a regression.
	_, err = applyWith(t, []string{"cert|expired since Nov 12, 2026", "console/basalith-cert-renew.timer"}, cert)
	require.Error(t, err)
}

// A foreign program on a module's port: the check from before (old
// binary) did not see it. After the update, it is not a
// regression: a remark, with the message and the action of doctor.
func TestUpgradeApply_NewCheckIsRemark(t *testing.T) {
	detail := "nginx is listening on port 80: the certificate renewal (Let's Encrypt, port 80) will fail"
	fix := "Free port 80, or disable the certificate module and provide your certificate (sudo basalith module disable certificate --cert … --key …)."
	sockets := hostcheck.Result{ID: "sockets", Title: "Listening ports", Detail: detail, Fix: fix, Status: hostcheck.Failed, Blocking: true,
		Failures: []string{detail}, FailureDetails: []string{detail}, NewChecks: []string{detail}, NewCheckFixes: []string{fix}}
	out, err := applyWith(t, nil, sockets)
	require.NoError(t, err)
	assert.Contains(t, out, "Note: "+detail+"\n  → "+fix+"\n")

	// With another problem of the same check: regression.
	both := sockets
	both.Failures = []string{"Postgres is listening on 0.0.0.0:5432: reachable from outside the server", detail}
	both.FailureDetails = both.Failures
	_, err = applyWith(t, nil, both)
	require.Error(t, err)
}

// Key from before the modules for an unreadable backups folder: the same
// message, named next to the timer, stays known.
func TestUpgradeApply_LegacyBackupReadErrorKnown(t *testing.T) {
	readErr := "cannot read /var/lib/basalith/backups: open /var/lib/basalith/backups: permission denied"
	r := hostcheck.Result{ID: "backups", Title: "Backups", Detail: "basalith-backup.timer is inactive; " + readErr,
		Status: hostcheck.Failed, Blocking: true,
		Failures:       []string{"basalith-backup.timer", readErr},
		FailureDetails: []string{"basalith-backup.timer is inactive", readErr}}
	_, err := applyWith(t, []string{"backups|" + readErr, "console/basalith-backup.timer"}, r)
	require.NoError(t, err)
}

// The exposure of the console next to a foreign program on its port is
// a regression; only the foreign program is a remark.
func TestUpgradeApply_ConsoleExposureBesideNewCheckIsRegression(t *testing.T) {
	held := "nginx is listening on console port 7400"
	exposed := "The console is listening on 0.0.0.0:7400: reachable from outside the server"
	r := hostcheck.Result{ID: "sockets", Title: "Listening ports", Detail: held + "; " + exposed, Status: hostcheck.Failed, Blocking: true,
		Failures: []string{held, exposed}, FailureDetails: []string{held, exposed}, NewChecks: []string{held}, NewCheckFixes: []string{"To keep it, choose another port for the console (BASALITH_CONSOLE_PORT in /etc/basalith/basalith.conf), then run sudo basalith install again."}}
	_, err := applyWith(t, nil, r)
	require.Error(t, err)
	assert.Contains(t, err.Error(), exposed)
}

// A key "ID|message" is never read as "ID/unit".
func TestIsKnown_MessageKeyIsNotUnitKey(t *testing.T) {
	assert.False(t, isKnown("services", "basalith-collector.service", []string{"cert|see a/basalith-collector.service"}))
	assert.True(t, isKnown("services", "basalith-collector.service", []string{"console/basalith-collector.service"}))
}

func TestUpgrade_ToNoModulesRefusedWhenModuleOff(t *testing.T) {
	e := newEnv(t)
	e.noModules[newBin] = true
	e.modulesOff = []modules.Name{modules.Certificate}
	err := e.run(Options{})
	require.EqualError(t, err, "Basalith v0.4.0 does not know the modules, and certificate is disabled: it would turn back on everything you disabled (port 80, firewall…). Nothing was changed. First enable these modules again (sudo basalith module enable certificate), or stay on this version.")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, "<absent>", e.get(PreviousPath))
	assert.Equal(t, "<absent>", e.get(StatePath))
	assert.Empty(t, only(e.calls, "backup", "write:", "apply:", "forget-units", "restart:"))

	// The candidate is queried on a private copy, deleted afterwards.
	var paths []string
	for _, c := range only(e.calls, "probe-modules-path:") {
		paths = append(paths, strings.TrimPrefix(c, "probe-modules-path:"))
	}
	require.Len(t, paths, 1)
	_, serr := os.Stat(paths[0])
	assert.True(t, errors.Is(serr, fs.ErrNotExist), "copy deleted afterwards")
	assert.True(t, strings.HasPrefix(paths[0], filepath.Join(e.root, "/var/lib/basalith")+"/"), "copy under ProbeDir, not in /tmp: %s", paths[0])

	t.Run("several modules", func(t *testing.T) {
		e := newEnv(t)
		e.noModules[newBin] = true
		e.modulesOff = []modules.Name{modules.Certificate, modules.Firewall}
		err := e.run(Options{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not know the modules, and the certificate and firewall modules are disabled: it would turn back on")
		assert.Contains(t, err.Error(), "(sudo basalith module enable certificate, then sudo basalith module enable firewall)")
		assert.Equal(t, oldBin, e.get(BinaryPath))
	})
	t.Run("alerts only: a binary without modules does not have them", func(t *testing.T) {
		e := newEnv(t)
		e.noModules[newBin] = true
		e.modulesOff = []modules.Name{modules.Alerts}
		require.NoError(t, e.run(Options{}))
		assert.Equal(t, newBin, e.get(BinaryPath))
		assert.Contains(t, e.calls, "forget-units")
	})
	t.Run("candidate that knows the modules", func(t *testing.T) {
		e := newEnv(t)
		e.modulesOff = []modules.Name{modules.Certificate}
		require.NoError(t, e.run(Options{}))
		assert.Equal(t, newBin, e.get(BinaryPath))
		assert.NotContains(t, e.calls, "forget-units")
	})
}

func TestUpgrade_ToNoModulesAllOnForgetsNewUnits(t *testing.T) {
	e := newEnv(t)
	e.noModules[newBin] = true
	require.NoError(t, e.run(Options{}))
	assert.Equal(t, []string{"write:" + BinaryPath, "forget-units", "apply:" + newBin},
		only(e.calls, "write:"+BinaryPath, "forget-units", "apply:")[1:], "after the put in place, before apply")
	assert.Empty(t, only(e.calls, "probe-modules-path:"), "all active: the signed candidate is only queried once in place")
	assert.Equal(t, newBin, e.get(BinaryPath))

	t.Run("candidate that knows the modules: nothing is removed", func(t *testing.T) {
		e := newEnv(t)
		require.NoError(t, e.run(Options{}))
		assert.NotContains(t, e.calls, "forget-units")
	})
	t.Run("removal failed: rollback", func(t *testing.T) {
		e := newEnv(t)
		e.noModules[newBin] = true
		e.forgetErr = errors.New("removal refused")
		err := e.run(Options{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "removal refused")
		assert.NotContains(t, e.calls, "apply:"+newBin)
		assert.Contains(t, e.calls, "apply:"+oldBin)
		assert.Equal(t, oldBin, e.get(BinaryPath))
		assert.Equal(t, Phase(RolledBack), e.state().Phase)
	})
}

func TestUpgrade_RollbackToNoModulesForgetsNewUnits(t *testing.T) {
	e := newEnv(t)
	e.noModules[oldBin] = true
	e.applyHealth = func() []hostcheck.Result {
		return []hostcheck.Result{{ID: "pooler", Title: "Pooler", Status: hostcheck.Failed, Blocking: true, Detail: "stopped"}}
	}
	err := e.run(Options{})
	require.Error(t, err)
	assert.Equal(t, []string{"apply:" + newBin, "write:" + BinaryPath, "forget-units", "apply:" + oldBin},
		only(e.calls, "apply:", "write:"+BinaryPath, "forget-units")[2:])
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Equal(t, Phase(RolledBack), e.state().Phase)

	t.Run("old without upgrade apply: before the restart", func(t *testing.T) {
		e := newEnv(t)
		e.noModules[oldBin] = true
		e.noApply[oldBin] = true
		e.applyErr[newBin] = errors.New("new failure")
		err := e.run(Options{Yes: true})
		require.Error(t, err)
		assert.Equal(t, []string{"forget-units", "restart:basalith-console.service basalith-pooler-log.service"},
			only(e.calls, "forget-units", "restart:"))
		assert.Equal(t, oldBin, e.get(BinaryPath))
	})
	t.Run("old that knows the modules: nothing is removed", func(t *testing.T) {
		e := newEnv(t)
		e.applyErr[newBin] = errors.New("new failure")
		require.Error(t, e.run(Options{}))
		assert.NotContains(t, e.calls, "forget-units")
	})
	t.Run("removal failed: apply anyway, failure reported", func(t *testing.T) {
		e := newEnv(t)
		e.noModules[oldBin] = true
		e.applyErr[newBin] = errors.New("new failure")
		e.forgetErr = errors.New("removal refused")
		err := e.run(Options{})
		require.Error(t, err)
		assert.Contains(t, e.calls, "apply:"+oldBin)
		assert.Contains(t, err.Error(), "removal refused")
		assert.Contains(t, err.Error(), "sudo basalith doctor")
	})
	t.Run("removal and reapply failed: both, joined with a semicolon", func(t *testing.T) {
		e := newEnv(t)
		e.noModules[oldBin] = true
		e.applyErr[newBin] = errors.New("new failure")
		e.applyErr[oldBin] = errors.New("old failure")
		e.forgetErr = errors.New("removal refused")
		err := e.run(Options{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "removal refused; the configuration of Basalith")
		assert.NotContains(t, err.Error(), " ; ")
	})
}

func TestUpgrade_ModulesStateUnreadableFailsClosed(t *testing.T) {
	e := newEnv(t)
	e.noModules[newBin] = true
	e.modulesErr = errors.New("cannot read /etc/basalith/basalith.conf: permission denied")
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Basalith v0.4.0 does not know the modules, and the state of the modules could not be read (cannot read /etc/basalith/basalith.conf: permission denied)")
	assert.Contains(t, err.Error(), "Nothing was changed.")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Empty(t, only(e.calls, "backup", "write:", "apply:", "forget-units"))

	t.Run("candidate that knows the modules", func(t *testing.T) {
		e := newEnv(t)
		e.modulesErr = errors.New("unreadable")
		require.NoError(t, e.run(Options{}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
}

func TestUpgrade_ProbeExecFailureSaysSo(t *testing.T) {
	e := newEnv(t)
	e.modulesOff = []modules.Name{modules.Certificate}
	e.probeErr[newBin] = errors.New("basalith module list --help failed: permission denied")
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Basalith v0.4.0 could not be run to find out whether it knows the modules")
	assert.Contains(t, err.Error(), "permission denied")
	assert.Contains(t, err.Error(), "Nothing was changed.")
	assert.NotContains(t, err.Error(), "does not know the modules,")
	assert.Equal(t, oldBin, e.get(BinaryPath))
	assert.Empty(t, only(e.calls, "backup", "write:", "apply:", "forget-units"))

	t.Run("in place: rollback", func(t *testing.T) {
		e := newEnv(t)
		e.probeErr[newBin] = errors.New("exec format error")
		err := e.run(Options{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "exec format error")
		assert.NotContains(t, e.calls, "apply:"+newBin)
		assert.Equal(t, oldBin, e.get(BinaryPath))
	})
	t.Run("old binary: probe failed, units removed to be safe", func(t *testing.T) {
		e := newEnv(t)
		e.applyErr[newBin] = errors.New("new failure")
		e.probeErr[oldBin] = errors.New("exec format error")
		require.Error(t, e.run(Options{}))
		assert.Equal(t, []string{"forget-units", "apply:" + oldBin}, only(e.calls, "forget-units", "apply:"+oldBin))
	})
}

// WaitLock waits for the lock to be released, within the given limit; beyond that,
// ErrBusy, like FileLock.
func TestWaitLock(t *testing.T) {
	root := t.TempDir()
	files := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(LockPath)), 0o755))
	unlock, err := FileLock(files)()
	require.NoError(t, err)

	_, err = WaitLock(context.Background(), files, 50*time.Millisecond)
	require.ErrorIs(t, err, ErrBusy, "held during the whole wait")

	// N-5: a stop signal (context canceled) stops the wait.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = WaitLock(ctx, files, time.Hour)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)

	go func() { time.Sleep(100 * time.Millisecond); unlock() }()
	got, err := WaitLock(context.Background(), files, 5*time.Second)
	require.NoError(t, err, "released during the wait")
	got()
}

// WaitForever: no limit, only a stop signal or the release ends the wait.
func TestWaitLock_Forever(t *testing.T) {
	root := t.TempDir()
	files := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(LockPath)), 0o755))
	unlock, err := FileLock(files)()
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	_, err = WaitLock(ctx, files, WaitForever)
	require.ErrorIs(t, err, context.DeadlineExceeded, "still waiting, not ErrBusy")

	go func() { time.Sleep(100 * time.Millisecond); unlock() }()
	got, err := WaitLock(context.Background(), files, WaitForever)
	require.NoError(t, err)
	got()
}

// N-1: the reconcile would refuse (firewall turned off by hand under
// UFW without a rule for the pooler); the binary in place says so before any
// backup or write, otherwise the rollback (old binary) would remove
// the rules anyway.
func TestUpgrade_PreflightRefusesBeforeAnything(t *testing.T) {
	e := newEnv(t)
	e.preflight = errors.New("UFW is active and none of your UFW rules opens port 6432")
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "UFW is active")
	assert.Contains(t, err.Error(), "Nothing was changed.")
	assert.Contains(t, e.calls, "preflight")
	assert.Empty(t, only(e.calls, "backup", "write:", "apply:"))
	assert.Equal(t, oldBin, e.get(BinaryPath))
}

// A server without a domain cannot go back to a version that does not know
// IP mode: it would ask Let's Encrypt for an IP, or reject the configuration.
func TestUpgrade_RefusesDowngradeBelowIPMode(t *testing.T) {
	below := "v0.0.9" // older than release.FirstIPModeVersion
	setup := func(t *testing.T, ip bool) *env {
		e := newEnv(t)
		e.ipMode = ip
		e.versions[newBin] = below
		e.file = filepath.Join(t.TempDir(), "basalith")
		require.NoError(t, os.WriteFile(e.file, []byte(newBin), 0o755))
		return e
	}
	t.Run("IP-mode server: refused before any change", func(t *testing.T) {
		e := setup(t, true)
		err := e.run(Options{File: e.file, AllowDowngrade: true, Yes: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "This server has no domain: Basalith v0.0.9 cannot run it. Add a domain first (console, Server > Domain).")
		assert.ErrorIs(t, err, ErrNothingChanged)
		assert.Empty(t, only(e.calls, "backup", "write:", "apply:", "preflight"))
		assert.Equal(t, oldBin, e.get(BinaryPath))
	})
	t.Run("domain server: allowed as before", func(t *testing.T) {
		e := setup(t, false)
		require.NoError(t, e.run(Options{File: e.file, AllowDowngrade: true, Yes: true}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("IP-mode server, version that knows IP mode: allowed", func(t *testing.T) {
		e := setup(t, true)
		e.versions[newBin] = release.FirstIPModeVersion
		require.NoError(t, e.run(Options{File: e.file, AllowDowngrade: true, Yes: true}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("IP-mode server, development version: not refused", func(t *testing.T) {
		e := setup(t, true)
		e.versions[newBin] = "dev"
		require.NoError(t, e.run(Options{File: e.file, Yes: true}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("automatic rollback to the old binary is not affected", func(t *testing.T) {
		e := setup(t, true)
		e.versions[oldBin] = below
		e.versions[newBin] = release.FirstIPModeVersion
		e.applyErr[newBin] = errors.New("new failure")
		require.Error(t, e.run(Options{File: e.file, Yes: true}))
		assert.Equal(t, oldBin, e.get(BinaryPath))
	})
}

// A server whose Postgres runs as another uid than 999 (uid 999 was held
// by another account at install time) cannot go back to a version that runs
// Postgres without --user: the container would run as 999, which does not
// own the data.
func TestUpgrade_RefusesDowngradeBelowCustomPostgresUID(t *testing.T) {
	const msg = "This server's Postgres runs with a user id other than 999, which versions before 0.3.0 cannot start. Stay on this version."
	assert.Equal(t, "0.3.0", MinVersionCustomPostgresUID)
	setup := func(t *testing.T, uid int, target string) *env {
		e := newEnv(t)
		e.versions[oldBin] = "v0.4.0"
		e.versions[newBin] = target
		e.pgUID = uid
		e.file = filepath.Join(t.TempDir(), "basalith")
		require.NoError(t, os.WriteFile(e.file, []byte(newBin), 0o755))
		return e
	}
	t.Run("uid 998, v0.2.0: refused before any change", func(t *testing.T) {
		e := setup(t, 998, "v0.2.0")
		err := e.run(Options{File: e.file, AllowDowngrade: true, Yes: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), msg)
		assert.ErrorIs(t, err, ErrNothingChanged)
		assert.Empty(t, only(e.calls, "backup", "write:", "apply:", "preflight"))
		assert.Equal(t, oldBin, e.get(BinaryPath))
	})
	t.Run("uid 999, v0.2.0: allowed as before", func(t *testing.T) {
		e := setup(t, 999, "v0.2.0")
		require.NoError(t, e.run(Options{File: e.file, AllowDowngrade: true, Yes: true}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("uid 998, version that knows --user: allowed", func(t *testing.T) {
		e := setup(t, 998, "v"+MinVersionCustomPostgresUID)
		require.NoError(t, e.run(Options{File: e.file, AllowDowngrade: true, Yes: true}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
	t.Run("uid 998, development version: not refused", func(t *testing.T) {
		e := setup(t, 998, "dev")
		require.NoError(t, e.run(Options{File: e.file, Yes: true}))
		assert.Equal(t, newBin, e.get(BinaryPath))
	})
}

// A binary without modules does not know "basalith inventory": its
// timer would fail every minute.
func TestForgottenUnits_IncludeInventory(t *testing.T) {
	assert.Contains(t, ForgottenUnits, units.InventoryService)
	assert.Contains(t, ForgottenUnits, units.InventoryTimer)
}

// Likewise for "basalith updates check": an old binary does not know it,
// its timer would fail every day.
func TestForgottenUnits_IncludeUpdatesVerif(t *testing.T) {
	assert.Contains(t, ForgottenUnits, units.UpdatesCheckService)
	assert.Contains(t, ForgottenUnits, units.UpdatesCheckTimer)
	assert.Equal(t, []string{units.InventoryTimer, units.UpdatesCheckTimer, units.UpdatesAutoTimer, units.AlertsRequestPath, units.PoolRequestPath, units.DomainRequestPath, units.UpdatesRequestPath,
		firewall.SSHPathName, firewall.SSHServiceName}, StoppedOnRollback)
}

// v0.2.0 does not know "firewall refresh": after a rollback to it, the SSH
// path unit would start a service that fails at each change of the sshd
// configuration. Both are stopped; the next install enables them again.
func TestStoppedOnRollback_FirewallSSHUnits(t *testing.T) {
	assert.Contains(t, StoppedOnRollback, firewall.SSHPathName)
	assert.Contains(t, StoppedOnRollback, firewall.SSHServiceName)
}

// Every rollback stops the inventory timer before the apply of the old
// binary: a binary that does not know "inventory" would let it
// fail every minute; a binary that knows it enables it again at its apply.
func TestUpgrade_RollbackDisablesInventoryTimer(t *testing.T) {
	e := newEnv(t)
	e.applyErr[newBin] = errors.New("new failure")
	require.Error(t, e.run(Options{}))
	assert.Equal(t, []string{"apply:" + newBin, "disable:" + units.InventoryTimer + " " + units.UpdatesCheckTimer + " " + units.UpdatesAutoTimer + " " + units.AlertsRequestPath + " " + units.PoolRequestPath + " " + units.DomainRequestPath + " " + units.UpdatesRequestPath + " " + firewall.SSHPathName + " " + firewall.SSHServiceName, "apply:" + oldBin},
		only(e.calls, "apply:", "disable:"))

	t.Run("old without upgrade apply", func(t *testing.T) {
		e := newEnv(t)
		e.noApply[oldBin] = true
		e.applyErr[newBin] = errors.New("new failure")
		require.Error(t, e.run(Options{Yes: true}))
		assert.Contains(t, e.calls, "disable:"+units.InventoryTimer+" "+units.UpdatesCheckTimer+" "+units.UpdatesAutoTimer+" "+units.AlertsRequestPath+" "+units.PoolRequestPath+" "+units.DomainRequestPath+" "+units.UpdatesRequestPath+" "+firewall.SSHPathName+" "+firewall.SSHServiceName)
	})
	t.Run("stop failure: reported, the rollback goes to the end", func(t *testing.T) {
		e := newEnv(t)
		e.applyErr[newBin] = errors.New("new failure")
		e.disableErr = errors.New("boom")
		err := e.run(Options{})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "inconsistent")
		assert.Contains(t, e.calls, "apply:"+oldBin)
		assert.Equal(t, Phase(RolledBack), e.state().Phase)
		assert.Contains(t, e.out.String(), "Warning: basalith-inventory.timer, basalith-updates-check.timer, basalith-updates-auto.timer, basalith-alerts-request.path, basalith-pool-request.path, basalith-domain-request.path, basalith-updates-request.path, basalith-firewall-ssh.path and basalith-firewall-ssh.service could not be stopped; run sudo systemctl disable --now "+units.InventoryTimer+" "+units.UpdatesCheckTimer+" "+units.UpdatesAutoTimer+" "+units.AlertsRequestPath+" "+units.PoolRequestPath+" "+units.DomainRequestPath+" "+units.UpdatesRequestPath+" "+firewall.SSHPathName+" "+firewall.SSHServiceName+".")
	})
	t.Run("no rollback: nothing is stopped", func(t *testing.T) {
		e := newEnv(t)
		require.NoError(t, e.run(Options{}))
		assert.Empty(t, only(e.calls, "disable:"))
	})
}

// The disabled updates module does not make a binary without
// modules refused: such a binary installs nothing by itself (like the alerts).
func TestCheckModules_IgnoresUpdates(t *testing.T) {
	e := newEnv(t)
	e.noModules[newBin] = true
	e.modulesOff = []modules.Name{modules.Updates, modules.Alerts}
	require.NoError(t, e.run(Options{}))
	assert.Equal(t, newBin, e.get(BinaryPath))
	assert.Empty(t, only(e.calls, "probe-modules-path:"), "nothing to protect: the candidate is not queried before it is put in place")
}

// The cache is off unless enabled: on every server that never enabled it,
// it must not make the candidate queried nor a binary without modules
// refused (such a binary has no cache to turn on).
func TestCheckModules_IgnoresCache(t *testing.T) {
	e := newEnv(t)
	e.noModules[newBin] = true
	e.modulesOff = []modules.Name{modules.Cache}
	require.NoError(t, e.run(Options{}))
	assert.Equal(t, newBin, e.get(BinaryPath))
	assert.Empty(t, only(e.calls, "probe-modules-path:"), "nothing to protect: the candidate is not queried before it is put in place")
}

// The units of the automatic apply: removed before a binary without
// modules, stopped at each rollback (an old binary does not have
// "updates apply").
func TestForgottenUnits_IncludeUpdatesAuto(t *testing.T) {
	assert.Contains(t, ForgottenUnits, units.UpdatesAutoService)
	assert.Contains(t, ForgottenUnits, units.UpdatesAutoTimer)
	assert.Contains(t, StoppedOnRollback, units.UpdatesAutoTimer)
}

// First move to a version that knows the module: key absent
// (module on by default) and not announced yet; the announcement is written once,
// after the checks, then marked (Noticed).
func TestUpgradeAnnouncesUpdates(t *testing.T) {
	const want = "Automatic security updates are on, every night at 04:00; to turn them off, run sudo basalith module disable updates."
	def := config.DefaultSettings()
	assert.Equal(t, want, UpdatesNotice(map[string]string{}, def, false))
	assert.Empty(t, UpdatesNotice(map[string]string{}, def, true), "already announced")
	off := config.DefaultSettings()
	off.Modules[modules.Updates] = false
	assert.Empty(t, UpdatesNotice(map[string]string{modules.Updates.Key(): "off"}, off, false))
	assert.Empty(t, UpdatesNotice(map[string]string{modules.Updates.Key(): "on"}, def, false), "set by hand: nothing to announce")
	late := config.DefaultSettings()
	late.UpdatesHour = "05:30"
	assert.Contains(t, UpdatesNotice(map[string]string{}, late, false), "every night at 05:30;")

	// Checks failing (rollback), then success, then another
	// success: announced only once, at the first success.
	marked := false
	apply := func(healthy bool) (string, error) {
		c := &clock{now: t0}
		var out bytes.Buffer
		err := Apply(context.Background(), ApplyDeps{
			Out:       &out,
			Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{}, nil },
			Health: func(context.Context) []hostcheck.Result {
				if healthy {
					return good
				}
				return bad
			},
			Now: c.Now, Sleep: c.Sleep,
			Notice:  UpdatesNotice(map[string]string{}, def, marked),
			Noticed: func() error { marked = true; return nil },
		})
		return out.String(), err
	}
	out, err := apply(false)
	require.Error(t, err)
	assert.NotContains(t, out, want)
	assert.False(t, marked, "failure: no mark")

	out, err = apply(true)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(out, want))
	assert.Less(t, strings.Index(out, "Installation verified."), strings.Index(out, want))
	assert.True(t, marked)

	out, err = apply(true)
	require.NoError(t, err)
	assert.NotContains(t, out, want)
}

// Every exit before any change wraps ErrNothingChanged (the automatic
// update retries it the following night), without changing the text;
// no exit after a change wraps it.
func TestRun_NothingChangedSentinel(t *testing.T) {
	staged := func(e *env) {
		e.put(BinaryPath, newBin)
		e.put(PreviousPath, oldBin)
		raw, _ := json.Marshal(State{From: "v0.3.0", To: "v0.4.0", Phase: Staged, At: t0})
		e.put(StatePath, string(raw))
	}
	refusals := map[string]struct {
		setup func(e *env)
		o     Options
	}{
		"versions":     {o: Options{Version: "v0.4.0", File: "/tmp/basalith"}},
		"lock":         {setup: func(e *env) { holdLock(e) }},
		"state":        {setup: func(e *env) { e.put(StatePath, "{not json") }},
		"installation": {setup: func(e *env) { e.installed = errors.New("Basalith is not installed") }},
		"download":     {setup: func(e *env) { e.fetchErr = errors.New("invalid signature") }},
		"reading --file": {o: Options{File: "/nowhere", Yes: true}, setup: func(e *env) {
			e.readFile = func(string) ([]byte, error) { return nil, errors.New("absent") }
		}},
		"reading the binary in place": {setup: func(e *env) { require.NoError(t, os.Remove(filepath.Join(e.root, BinaryPath))) }},
		"unreadable version in place": {setup: func(e *env) { delete(e.versions, oldBin) }},
		"older": {setup: func(e *env) {
			e.versions[newBin] = "v0.2.0"
			e.release = release.Release{Version: "v0.2.0", Binary: []byte(newBin)}
		}},
		"modules": {setup: func(e *env) {
			e.noModules[newBin] = true
			e.modulesOff = []modules.Name{modules.Certificate}
		}},
		"Preflight":            {setup: func(e *env) { e.preflight = errors.New("firewall refused") }},
		"doctor":               {setup: func(e *env) { e.health = []hostcheck.Result{diskLow} }},
		"confirmation":         {setup: func(e *env) { e.noApply[oldBin] = true }},
		"backup":               {setup: func(e *env) { e.backupErr = errors.New("pg_dump: No space left on device") }},
		"copy of PreviousPath": {setup: func(e *env) { e.writeFail[PreviousPath] = errors.New("no space left on device") }},
		"writing Staged":       {setup: func(e *env) { e.writeFail[StatePath] = errors.New("no space left on device") }},
	}
	for name, c := range refusals {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			if c.setup != nil {
				c.setup(e)
			}
			err := e.run(c.o)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrNothingChanged)
			assert.NotContains(t, err.Error(), ErrNothingChanged.Error()+":", "the text shown does not change")
			assert.NotContains(t, e.calls, "apply:"+newBin)
		})
	}

	changes := map[string]func(e *env){
		"apply failing, rollback": func(e *env) { e.applyErr[newBin] = errors.New("new failure") },
		"rollback failing": func(e *env) {
			e.applyErr[newBin] = errors.New("new failure")
			e.applyErr[oldBin] = errors.New("old failure")
		},
		"writing the binary": func(e *env) { e.writeFail[BinaryPath] = errors.New("no space left on device") },
		"resume failing":     func(e *env) { staged(e); e.applyErr[oldBin] = errors.New("old failure") },
		// The resume already put the old binary back in place: the machine
		// changed, even if the update is then refused.
		"refusal after resume": func(e *env) { staged(e); e.health = []hostcheck.Result{diskLow} },
	}
	for name, setup := range changes {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			setup(e)
			err := e.run(Options{})
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrNothingChanged)
		})
	}
}

// holdLock holds the common lock until the end of the test.
func holdLock(e *env) {
	f, err := system.Files{Root: e.root}.OpenLock(LockPath, 0o600)
	require.NoError(e.t, err)
	require.NoError(e.t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	e.t.Cleanup(func() { _ = f.Close() })
}

// OnReport receives the Report of the successful apply (measured cut included),
// and only it.
func TestRun_OnReport(t *testing.T) {
	e := newEnv(t)
	e.report = Report{PoolerRecreated: true, Downtime: 7 * time.Second}
	var got []Report
	d := e.deps()
	d.OnReport = func(r Report) { got = append(got, r) }
	require.NoError(t, Run(context.Background(), d, Options{}))
	assert.Equal(t, []Report{e.report}, got)

	e = newEnv(t)
	e.applyErr[newBin] = errors.New("new failure")
	got = nil
	d = e.deps()
	d.OnReport = func(r Report) { got = append(got, r) }
	require.Error(t, Run(context.Background(), d, Options{}))
	assert.Empty(t, got, "no Report for a failing apply nor for the rollback")
}

// upgrade apply passes on the cut measured by the reconcile.
func TestUpgradeApply_ReportsDowntime(t *testing.T) {
	c := &clock{now: t0}
	var got Report
	err := Apply(context.Background(), ApplyDeps{Out: io.Discard,
		Reconcile: func(context.Context) (install.Summary, error) {
			return install.Summary{PoolerRecreated: true, Downtime: 3 * time.Second}, nil
		},
		Health: func(context.Context) []hostcheck.Result { return nil },
		Now:    c.Now, Sleep: c.Sleep,
		WriteReport: func(r Report) error { got = r; return nil },
	})
	require.NoError(t, err)
	assert.Equal(t, Report{PoolerRecreated: true, Downtime: 3 * time.Second}, got)
}

// A binary that does not know "basalith alerts request": without the
// modules, its units are removed; with them, the .path unit is stopped at
// each rollback (each console drop would make the
// service fail), and the apply of a binary that knows it enables it again.
func TestForgottenUnits_IncludeAlertsRequest(t *testing.T) {
	assert.Contains(t, ForgottenUnits, units.AlertsRequestPath)
	assert.Contains(t, ForgottenUnits, units.AlertsRequestService)
	assert.Contains(t, StoppedOnRollback, units.AlertsRequestPath)
	assert.NotContains(t, StoppedOnRollback, units.AlertsRequestService, "started by the .path unit only")
}

// A binary that does not know "basalith pool request": likewise, without
// the modules its units are removed; with them, the .path unit is stopped at
// each rollback.
func TestForgottenUnits_IncludeUpdatesRequest(t *testing.T) {
	assert.Contains(t, ForgottenUnits, units.UpdatesRequestPath)
	assert.Contains(t, ForgottenUnits, units.UpdatesRequestService)
	assert.Contains(t, StoppedOnRollback, units.UpdatesRequestPath)
	assert.NotContains(t, StoppedOnRollback, units.UpdatesRequestService, "it may run this rollback")
}

// The lock of "updates apply" and "updates request" is not the common one,
// which upgrade.Run takes under it.
func TestApplyLock(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, "/var/lib/basalith"), 0o755))
	unlock, err := ApplyLock(f)()
	require.NoError(t, err)
	_, err = ApplyLock(f)()
	require.ErrorIs(t, err, ErrBusy)
	common, err := FileLock(f)()
	require.NoError(t, err)
	common()
	unlock()
	unlock, err = ApplyLock(f)()
	require.NoError(t, err)
	unlock()
}

func TestForgottenUnits_IncludeDomainRequest(t *testing.T) {
	assert.Contains(t, ForgottenUnits, units.DomainRequestPath)
	assert.Contains(t, ForgottenUnits, units.DomainRequestService)
	assert.Contains(t, StoppedOnRollback, units.DomainRequestPath)
	assert.NotContains(t, StoppedOnRollback, units.DomainRequestService, "started by the .path unit only")
}

func TestForgottenUnits_IncludePoolRequest(t *testing.T) {
	assert.Contains(t, ForgottenUnits, units.PoolRequestPath)
	assert.Contains(t, ForgottenUnits, units.PoolRequestService)
	assert.Contains(t, StoppedOnRollback, units.PoolRequestPath)
	assert.NotContains(t, StoppedOnRollback, units.PoolRequestService, "started by the .path unit only")
}

// The update that adds the requests .path unit: doctor says it
// absent (Absent), the preliminary check is not blocked by it; it is
// required after the reconcile.
func TestUpgrade_AbsentRequestPathDoesNotBlockPreCheck(t *testing.T) {
	services := func(absent bool) hostcheck.Result {
		r := hostcheck.Result{ID: "services", Title: "Core services", Detail: units.AlertsRequestPath + " is inactive",
			Status: hostcheck.Failed, Blocking: true, Failures: []string{units.AlertsRequestPath},
			FailureDetails: []string{units.AlertsRequestPath + " is inactive"}}
		if absent {
			r.Absent = []string{units.AlertsRequestPath}
		}
		return r
	}
	e := newEnv(t)
	e.health = []hostcheck.Result{services(true)}
	e.applyHealth = func() []hostcheck.Result { return nil }
	require.NoError(t, e.run(Options{}))
	assert.Equal(t, Phase(Applied), e.state().Phase)

	e = newEnv(t)
	e.health = []hostcheck.Result{services(true)}
	e.applyHealth = func() []hostcheck.Result { return []hostcheck.Result{services(false)} }
	require.Error(t, e.run(Options{}))
	assert.Equal(t, Phase(RolledBack), e.state().Phase)

	e = newEnv(t)
	e.health = []hostcheck.Result{services(false)}
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "first fix Core services")
}

// The parent sends its known failures with the English names: the child
// uses the keys as they are. An old French unit name is not translated, so
// it does not match the English unit.
func TestKnownFailures_KeysUsedAsIs(t *testing.T) {
	t.Setenv(KnownFailuresEnv, `["services/basalith-alertes.service","updates-auto/basalith-updates-auto.timer"]`)
	known := KnownFailuresFromEnv()
	assert.Equal(t, []string{"services/basalith-alertes.service", "updates-auto/basalith-updates-auto.timer"}, known)

	child := []hostcheck.Result{
		{ID: "updates-auto", Title: "Automatic updates", Detail: units.UpdatesAutoTimer + " is inactive", Status: hostcheck.Failed, Blocking: true, Failures: []string{units.UpdatesAutoTimer}},
	}
	assert.Empty(t, regressions(child, known), "failure already known")

	other := []hostcheck.Result{{ID: "services", Title: "Services", Detail: units.AlertsService + " is inactive", Status: hostcheck.Failed, Blocking: true, Failures: []string{units.AlertsService}}}
	assert.Len(t, regressions(other, known), 1, "a French unit name does not match the English unit")
}

// The old binary joins the problems of a check with " ; ", the new one with
// "; ": a check already failing with two problems before the update stays
// known after it, whichever separator its detail was recorded with.
func TestKnownFailures_AcceptsBothSeparators(t *testing.T) {
	t.Setenv(KnownFailuresEnv, `["firewall|port 5432 is closed ; port 6432 is closed","cert|expired; wrong name"]`)
	known := KnownFailuresFromEnv()

	child := []hostcheck.Result{
		{ID: "firewall", Title: "Firewall", Detail: "port 5432 is closed; port 6432 is closed", Status: hostcheck.Failed, Blocking: true},
		{ID: "cert", Title: "Certificate", Detail: "expired; wrong name", Status: hostcheck.Failed, Blocking: true},
	}
	assert.Empty(t, regressions(child, known), "same problems, other separator")

	other := []hostcheck.Result{{ID: "firewall", Title: "Firewall", Detail: "port 5432 is closed; port 443 is closed", Status: hostcheck.Failed, Blocking: true}}
	assert.Len(t, regressions(other, known), 1, "a new problem still counts")
}

// The summary says whether the applications were held (PgBouncer in pause)
// or cut, and mentions the pooler only when it was really recreated.
func TestUpgrade_RestartSummary(t *testing.T) {
	cases := []struct {
		name    string
		rep     Report
		want    []string
		notWant []string
	}{
		{"recreated, paused", Report{PostgresRecreated: true, PostgresPaused: true, Downtime: 6 * time.Second},
			[]string{"Postgres was recreated on its new image (data kept): requests through PgBouncer waited 6s, no connection was refused.\n"},
			[]string{"a few seconds of downtime", "the pooler was restarted"}},
		{"restarted, paused", Report{PostgresRestarted: true, PostgresPaused: true, Downtime: 6 * time.Second},
			[]string{"Postgres was restarted: requests through PgBouncer waited 6s, no connection was refused.\n"},
			[]string{"a few seconds of downtime"}},
		{"restarted, paused, under a second", Report{PostgresRestarted: true, PostgresPaused: true, Downtime: 400 * time.Millisecond},
			[]string{"Postgres was restarted: requests through PgBouncer waited less than a second, no connection was refused.\n"}, nil},
		{"paused, but the pooler was recreated too", Report{PostgresRecreated: true, PostgresPaused: true, PoolerRecreated: true, Downtime: 6 * time.Second},
			[]string{"Postgres was recreated on its new image (data kept): a few seconds of downtime.\n", "the pooler was restarted"},
			[]string{"no connection was refused"}},
		{"recreated, not paused", Report{PostgresRecreated: true},
			[]string{"Postgres was recreated on its new image (data kept): a few seconds of downtime.\n"}, nil},
		{"nothing restarted", Report{},
			nil, []string{"Postgres was", "the pooler was restarted"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.report = c.rep
			require.NoError(t, e.run(Options{}))
			out := e.out.String()
			out = out[strings.Index(out, "up to date\n"):]
			for _, w := range c.want {
				assert.Contains(t, out, w)
			}
			for _, w := range c.notWant {
				assert.NotContains(t, out, w)
			}
		})
	}
}

func TestUpgradeApply_ReportsPause(t *testing.T) {
	c := &clock{now: t0}
	var got Report
	err := Apply(context.Background(), ApplyDeps{Out: io.Discard,
		Reconcile: func(context.Context) (install.Summary, error) {
			return install.Summary{PostgresRestarted: true, PostgresPaused: true, Downtime: 2 * time.Second}, nil
		},
		Health: func(context.Context) []hostcheck.Result { return nil },
		Now:    c.Now, Sleep: c.Sleep,
		WriteReport: func(r Report) error { got = r; return nil },
	})
	require.NoError(t, err)
	assert.Equal(t, Report{PostgresRestarted: true, PostgresPaused: true, Downtime: 2 * time.Second}, got)
}

// The report of a candidate that does not know the pause.
func TestReport_OldCandidateHasNoPause(t *testing.T) {
	var r Report
	require.NoError(t, json.Unmarshal([]byte(`{"postgresRestarted":true,"poolerRecreated":false}`), &r))
	assert.Equal(t, Report{PostgresRestarted: true}, r)
}

// "ssh-rules" (doctor, since the flexible firewall) names no item: an update
// on a server where it already fails is let through by its exact message.
// From a binary without the check, a failure after the update is a
// regression: the reconcile has just reloaded the rules with every SSH port
// sshd uses, so an SSH port still missing is real and the update rolls back.
func TestKnownFailures_SSHRules(t *testing.T) {
	failing := []hostcheck.Result{{ID: "ssh-rules", Title: "SSH in the firewall",
		Detail: "sshd listens on 2222, which the firewall does not let in", Fix: "Run sudo basalith firewall refresh.",
		Status: hostcheck.Failed, Blocking: true}}
	assert.Empty(t, regressions(failing, []string{"ssh-rules|sshd listens on 2222, which the firewall does not let in"}), "already failing")
	assert.Len(t, regressions(failing, nil), 1, "new after the update")
	assert.Len(t, regressions(failing, []string{"firewall|SSH port 2222 is not accepted by the inet basalith table"}), 1,
		"the old firewall message does not cover the new check")
}
