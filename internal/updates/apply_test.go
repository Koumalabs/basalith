package updates_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
)

var paris = time.FixedZone("CET", 3600)

// night is the slot of night n (04:00:30 local time, n = 0: Nov
// 16, 2026).
func night(n int) time.Time { return time.Date(2026, 11, 16+n, 4, 0, 30, 0, paris) }

// guardFS refuses any write of the state file outside Check: only the
// check writes it.
type guardFS struct {
	system.Files
	inCheck *bool
}

func (g guardFS) Write(path string, data []byte, perm fs.FileMode, owner, group string) error {
	if path == updates.StatePath && !*g.inCheck {
		return errors.New("state file written outside the check")
	}
	return g.Files.Write(path, data, perm, owner, group)
}

type applyEnv struct {
	t       *testing.T
	root    string
	files   system.Files
	now     time.Time
	out     bytes.Buffer
	calls   []string
	inCheck bool

	installed  string
	uptime     time.Duration
	uptimeErr  error
	upgradeErr error
	downtime   time.Duration
	held       bool
	cache      string
	onUpgrade  func()
	supports   bool
	backupsOn  bool
	lastBackup time.Time
	backupErr  error
	rebootErr  error
	onReboot   func()
	running    bool
	moduleOff  bool
	networkOff bool
	// settings: the settings read again before the update and before the
	// restart (nil: never read again).
	// autoReboot: BASALITH_UPDATES_REBOOT read before the restart.
	autoReboot func() (bool, error)
	settings   func() (moduleOn, network bool, err error)
	checked    updates.State // returned (and written) by Check
	checkErr   error
	// versions of the installed packages (dpkg-query); dpkgErr: the command fails.
	versions map[string]string
	dpkgOut  string // forced output of dpkg-query
	dpkgErr  error
}

// dpkgRunner imitates "dpkg-query -W -f='${Package} ${Version}\n' <packages>".
type dpkgRunner struct{ e *applyEnv }

func (r dpkgRunner) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	line := strings.Join(append([]string{c.Name}, c.Args...), " ")
	r.e.calls = append(r.e.calls, line)
	if c.Name != "dpkg-query" {
		return system.Result{}, errors.New("unexpected command: " + line)
	}
	if r.e.dpkgErr != nil {
		return system.Result{}, r.e.dpkgErr
	}
	if r.e.dpkgOut != "" {
		return system.Result{Stdout: []byte(r.e.dpkgOut)}, nil
	}
	var b strings.Builder
	for _, p := range c.Args[2:] {
		name, _, _ := strings.Cut(p, ":")
		v, ok := r.e.versions[name]
		if !ok {
			return system.Result{}, &system.ExitError{Code: 1, Stderr: "dpkg-query: no packages found matching " + p}
		}
		fmt.Fprintf(&b, "%s %s\n", name, v)
	}
	return system.Result{Stdout: []byte(b.String())}, nil
}

func newApplyEnv(t *testing.T) *applyEnv {
	root := t.TempDir()
	for _, d := range []string{"/var/lib/basalith", "/var/run"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	e := &applyEnv{t: t, root: root, files: system.Files{Root: root}, now: night(0),
		installed: "v1.4.2", uptime: 3 * time.Hour, supports: true, lastBackup: night(0).Add(-time.Hour),
		autoReboot: func() (bool, error) { return true, nil },
		versions:   map[string]string{"libc6": "2.39-0ubuntu8.4", "openssl": "3.0.13-0ubuntu3.5", "linux-image-6.8.0-45-generic": "6.8.0-45.45"}}
	e.writeState(securityState(e.now.Add(-time.Hour), "v1.4.3"))
	return e
}

// securityState: v latest, marked "security" for v1.4.2.
func securityState(checked time.Time, latest string) updates.State {
	return updates.State{CheckedAt: checked.UTC(), Basalith: updates.BasalithCheck{
		Status: updates.StatusAttention, Installed: "v1.4.2", Latest: latest,
		SecuritySince: latest, Security: true, LastSuccess: checked.UTC()}}
}

func (e *applyEnv) writeState(s updates.State) {
	require.NoError(e.t, updates.WriteState(e.files, s))
}

func (e *applyEnv) requireReboot(pkgs ...string) {
	s, err := updates.ReadState(e.files)
	require.NoError(e.t, err)
	s.Reboot = updates.RebootCheck{Required: true, Since: e.now.Add(-2 * time.Hour).UTC(), Packages: pkgs}
	e.writeState(s)
	require.NoError(e.t, os.WriteFile(filepath.Join(e.root, "/var/run/reboot-required"), []byte("*** System restart required ***\n"), 0o644))
	require.NoError(e.t, os.WriteFile(filepath.Join(e.root, "/var/run/reboot-required.pkgs"), []byte(strings.Join(pkgs, "\n")+"\n"), 0o644))
	e.rebootRequestAt(e.now.Add(-2 * time.Hour))
}

// rebootRequestAt dates the restart request (mtime of reboot-required),
// on the tests' clock and not the real clock.
func (e *applyEnv) rebootRequestAt(at time.Time) {
	require.NoError(e.t, os.Chtimes(filepath.Join(e.root, "/var/run/reboot-required"), at, at))
}

// stateWithRebootSince: a fresh state, security due, restart requested
// 2 h before night 0 (reboot-required already on disk).
func stateWithRebootSince(e *applyEnv) updates.State {
	s := securityState(e.now.Add(-time.Hour), "v1.4.3")
	s.Reboot = updates.RebootCheck{Required: true, Since: night(0).Add(-2 * time.Hour).UTC(), Packages: []string{"libc6"}}
	return s
}

// stateWithReboot: a fresh state (nothing to install) that asks for a
// restart for pkgs.
func stateWithReboot(e *applyEnv, pkgs ...string) updates.State {
	s := securityState(e.now.Add(-time.Hour), "v1.4.3")
	s.Reboot = updates.RebootCheck{Required: true, Packages: pkgs}
	return s
}

func (e *applyEnv) deps() updates.ApplyDeps {
	return updates.ApplyDeps{
		Files:     guardFS{Files: e.files, inCheck: &e.inCheck},
		Runner:    dpkgRunner{e},
		Out:       &e.out,
		Now:       func() time.Time { return e.now },
		Hour:      "04:00",
		ModuleOn:  !e.moduleOff,
		Network:   !e.networkOff,
		Installed: e.installed,
		Uptime:    func() (time.Duration, error) { return e.uptime, e.uptimeErr },
		Check: func(context.Context) (updates.State, error) {
			e.calls = append(e.calls, "check")
			if e.checkErr != nil {
				return updates.State{}, e.checkErr
			}
			e.inCheck = true
			defer func() { e.inCheck = false }()
			require.NoError(e.t, updates.WriteState(guardFS{Files: e.files, inCheck: &e.inCheck}, e.checked))
			return e.checked, nil
		},
		Upgrade: func(_ context.Context, v string) (updates.Outcome, error) {
			e.calls = append(e.calls, "upgrade:"+v)
			if e.onUpgrade != nil {
				e.onUpgrade()
			}
			return updates.Outcome{Downtime: e.downtime, Held: e.held, Cache: e.cache, CacheWhy: "its keys could not be copied"}, e.upgradeErr
		},
		SupportsApply: func(_ context.Context, v string) (bool, error) {
			e.calls = append(e.calls, "supports:"+v)
			return e.supports, nil
		},
		BackupsOn:  e.backupsOn,
		LastBackup: func() (time.Time, error) { return e.lastBackup, nil },
		Backup: func(context.Context) error {
			e.calls = append(e.calls, "backup")
			return e.backupErr
		},
		Reboot: func(context.Context) error {
			e.calls = append(e.calls, "reboot")
			if e.onReboot != nil {
				e.onReboot()
			}
			return e.rebootErr
		},
		UpgradeRunning: func() bool { return e.running },
		Settings:       e.settings,
		AutoReboot:     e.autoReboot,
	}
}

func (e *applyEnv) apply() []updates.Attempt {
	e.t.Helper()
	got, err := updates.Apply(context.Background(), e.deps())
	require.NoError(e.t, err)
	return got
}

func (e *applyEnv) attempts() []updates.Attempt {
	e.t.Helper()
	as, err := updates.ReadAttempts(e.files)
	require.NoError(e.t, err)
	return as
}

func (e *applyEnv) actions() []string {
	var out []string
	for _, c := range e.calls {
		if c == "check" || strings.HasPrefix(c, "upgrade:") || c == "backup" || c == "reboot" {
			out = append(out, c)
		}
	}
	return out
}

func TestApply_OutsideWindow(t *testing.T) {
	for _, now := range []time.Time{
		time.Date(2026, 11, 16, 14, 0, 0, 0, paris),
		time.Date(2026, 11, 16, 3, 59, 59, 0, paris),
		time.Date(2026, 11, 16, 5, 0, 0, 0, paris),
	} {
		t.Run(now.Format("15:04:05"), func(t *testing.T) {
			e := newApplyEnv(t)
			e.now = now
			e.requireReboot("libc6")
			assert.Empty(t, e.apply())
			assert.Empty(t, e.calls)
			_, err := os.Stat(filepath.Join(e.root, updates.AttemptsPath))
			assert.ErrorIs(t, err, fs.ErrNotExist, "no attempt written")
			assert.Contains(t, e.out.String(), "Outside the slot")
		})
	}
	t.Run("end of the slot", func(t *testing.T) {
		e := newApplyEnv(t)
		e.now = time.Date(2026, 11, 16, 4, 59, 59, 0, paris)
		e.apply()
		assert.Equal(t, []string{"upgrade:v1.4.3"}, e.actions())
	})
}

func TestInSlot(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 16, h, m, 0, 0, paris) }
	assert.True(t, updates.InSlot(at(4, 0), "04:00"))
	assert.True(t, updates.InSlot(at(4, 59), "04:00"))
	assert.False(t, updates.InSlot(at(5, 0), "04:00"))
	assert.False(t, updates.InSlot(at(3, 59), "04:00"))
	// A 23:30 slot spills over into the next day.
	assert.True(t, updates.InSlot(at(0, 10), "23:30"))
	assert.True(t, updates.InSlot(at(23, 45), "23:30"))
	assert.False(t, updates.InSlot(at(0, 30), "23:30"))
	for _, bad := range []string{"", "4h", "25:00", "04:60", "04:00:00", "-1:00"} {
		assert.False(t, updates.InSlot(at(4, 10), bad), bad)
	}
}

func TestApply_InstallsSecurity(t *testing.T) {
	e := newApplyEnv(t)
	e.downtime = 4200 * time.Millisecond
	got := e.apply()
	assert.Equal(t, []string{"upgrade:v1.4.3"}, e.actions())
	require.Len(t, got, 1)
	assert.Equal(t, updates.Attempt{At: e.now.UTC(), Version: "v1.4.3", Result: updates.ResultInstalled, DowntimeSeconds: 5, Consumed: true}, got[0])
	assert.Equal(t, got, e.attempts())
	assert.Contains(t, e.out.String(), "v1.4.3")

	fi, err := os.Stat(filepath.Join(e.root, updates.AttemptsPath))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o640), fi.Mode().Perm())
}

// During the upgrade, the attempt is already written as consumed: a
// cut (process killed) does not make it retry on its own.
func TestApply_InterruptedCountsAsConsumed(t *testing.T) {
	e := newApplyEnv(t)
	e.onUpgrade = func() {
		as := e.attempts()
		require.Len(t, as, 1)
		assert.Equal(t, "v1.4.3", as[0].Version)
		assert.Equal(t, updates.ResultFailed, as[0].Result)
		assert.True(t, as[0].Consumed)
		assert.Contains(t, as[0].Reason, "interrupted")
	}
	e.apply()
	assert.Equal(t, updates.ResultInstalled, e.attempts()[0].Result, "replaced by the result")
	assert.Len(t, e.attempts(), 1)
}

func TestApply_NormalReleaseNotInstalled(t *testing.T) {
	e := newApplyEnv(t)
	s := securityState(e.now.Add(-time.Hour), "v1.4.3")
	s.Basalith.SecuritySince, s.Basalith.Security, s.Basalith.Status = "", false, updates.StatusOK
	e.writeState(s)
	assert.Empty(t, e.apply())
	assert.Empty(t, e.actions())
	assert.Empty(t, e.attempts())
	assert.Contains(t, e.out.String(), "announced only")
}

// The state file carries the old binary: a server already updated does not
// apply again (WithInstalled).
func TestApply_AlreadyUpgraded(t *testing.T) {
	e := newApplyEnv(t)
	e.installed = "v1.4.3"
	assert.Empty(t, e.apply())
	assert.Empty(t, e.actions())
}

func TestApply_RefusalRetried(t *testing.T) {
	e := newApplyEnv(t)
	e.upgradeErr = updates.Refused(errors.New("Disk: 4% free on /\nNothing was modified."))
	got := e.apply()
	require.Len(t, got, 1)
	assert.Equal(t, updates.ResultBlocked, got[0].Result)
	assert.False(t, got[0].Consumed)
	assert.Equal(t, "Disk: 4% free on / Nothing was modified.", got[0].Reason)

	// The next night: new attempt.
	e.now = night(1)
	e.writeState(securityState(e.now.Add(-time.Hour), "v1.4.3"))
	e.upgradeErr = nil
	e.calls = nil
	got = e.apply()
	assert.Equal(t, []string{"upgrade:v1.4.3"}, e.actions())
	require.Len(t, got, 1)
	assert.Equal(t, updates.ResultInstalled, got[0].Result)
	assert.Len(t, e.attempts(), 2)
}

func TestApply_FailureConsumed(t *testing.T) {
	e := newApplyEnv(t)
	e.upgradeErr = errors.New("The update to Basalith v1.4.3 failed: apply\nBasalith v1.4.2 was put back in place.")
	got := e.apply()
	require.Len(t, got, 1)
	assert.Equal(t, updates.ResultFailed, got[0].Result)
	assert.True(t, got[0].Consumed)
	assert.Contains(t, got[0].Reason, "failed")

	// The next night: no new attempt for this version.
	e.now = night(1)
	e.writeState(securityState(e.now.Add(-time.Hour), "v1.4.3"))
	e.calls = nil
	assert.Empty(t, e.apply())
	assert.Empty(t, e.actions())
	assert.Contains(t, e.out.String(), "already attempted")
	assert.Contains(t, e.out.String(), "(failed)", "the displayed result")

	// A more recent version is tried.
	e.now = night(2)
	e.writeState(securityState(e.now.Add(-time.Hour), "v1.4.4"))
	e.upgradeErr = nil
	e.calls = nil
	e.apply()
	assert.Equal(t, []string{"upgrade:v1.4.4"}, e.actions())
}

func TestApply_NoRollbackVersion(t *testing.T) {
	e := newApplyEnv(t)
	e.supports = false
	got := e.apply()
	assert.Empty(t, e.actions())
	require.Len(t, got, 1)
	assert.Equal(t, updates.ResultAnnounced, got[0].Result)
	assert.Equal(t, "v1.4.3", got[0].Version)
	assert.False(t, got[0].Consumed)
	assert.Contains(t, got[0].Reason, "no rollback")

	// Announced only once.
	e.now = night(1)
	e.writeState(securityState(e.now.Add(-time.Hour), "v1.4.3"))
	assert.Empty(t, e.apply())
	assert.Len(t, e.attempts(), 1)
}

func TestApply_StaleCheckReruns(t *testing.T) {
	e := newApplyEnv(t)
	e.writeState(securityState(e.now.Add(-25*time.Hour), "v1.4.3"))
	e.checked = securityState(e.now, "v1.4.4")
	e.apply()
	assert.Equal(t, []string{"check", "upgrade:v1.4.4"}, e.actions(), "the check run again first, and its version taken")

	t.Run("file missing", func(t *testing.T) {
		e := newApplyEnv(t)
		require.NoError(t, os.Remove(filepath.Join(e.root, updates.StatePath)))
		e.checked = securityState(e.now, "v1.4.3")
		e.apply()
		assert.Equal(t, []string{"check", "upgrade:v1.4.3"}, e.actions())
	})
	t.Run("fresh check: not run again", func(t *testing.T) {
		e := newApplyEnv(t)
		e.apply()
		assert.NotContains(t, e.calls, "check")
	})
	t.Run("check failed", func(t *testing.T) {
		e := newApplyEnv(t)
		e.writeState(securityState(e.now.Add(-25*time.Hour), "v1.4.3"))
		e.requireReboot("libc6")
		e.writeState(securityState(e.now.Add(-25*time.Hour), "v1.4.3"))
		e.checkErr = errors.New("write failed")
		got := e.apply()
		assert.Equal(t, []string{"check"}, e.actions(), "no update and no restart")
		require.Len(t, got, 1)
		assert.Equal(t, updates.ResultBlocked, got[0].Result)
		assert.Contains(t, got[0].Reason, "write failed")
	})
}

func TestApply_BackupFirst(t *testing.T) {
	e := newApplyEnv(t)
	e.backupsOn = true
	e.lastBackup = e.now.Add(-25 * time.Hour)
	e.apply()
	assert.Equal(t, []string{"backup", "upgrade:v1.4.3"}, e.actions())

	t.Run("recent backup", func(t *testing.T) {
		e := newApplyEnv(t)
		e.backupsOn = true
		e.apply()
		assert.Equal(t, []string{"upgrade:v1.4.3"}, e.actions())
	})
	t.Run("backups module turned off", func(t *testing.T) {
		e := newApplyEnv(t)
		e.lastBackup = time.Time{}
		e.apply()
		assert.Equal(t, []string{"upgrade:v1.4.3"}, e.actions())
	})
	t.Run("backup failing", func(t *testing.T) {
		e := newApplyEnv(t)
		e.backupsOn = true
		e.lastBackup = time.Time{}
		e.backupErr = errors.New("pg_dump: No space left on device")
		e.requireReboot("libc6")
		got := e.apply()
		assert.Equal(t, []string{"backup"}, e.actions(), "no update and no restart")
		require.Len(t, got, 2)
		assert.Equal(t, updates.ResultBlocked, got[0].Result)
		assert.False(t, got[0].Consumed)
		assert.Contains(t, got[0].Reason, "No space left on device")
		assert.True(t, got[1].RebootRefused(), "restart postponed, written for the alert")
	})
}

func TestApply_Reboot(t *testing.T) {
	noUpdate := func(e *applyEnv) {
		e.installed = "v1.4.3"
	}
	t.Run("requested: attempt written then restart", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6", "linux-image-6.8.0-45-generic")
		e.onReboot = func() {
			as := e.attempts()
			require.Len(t, as, 1, "written before the restart")
			assert.Equal(t, updates.ResultRebooted, as[0].Result)
			assert.Equal(t, []string{"libc6", "linux-image-6.8.0-45-generic"}, as[0].Packages)
		}
		got := e.apply()
		assert.Equal(t, []string{"reboot"}, e.actions())
		require.Len(t, got, 1)
		assert.Equal(t, updates.ResultRebooted, got[0].Result)
	})
	t.Run("after a successful update", func(t *testing.T) {
		e := newApplyEnv(t)
		e.requireReboot("libc6")
		e.apply()
		assert.Equal(t, []string{"upgrade:v1.4.3", "reboot"}, e.actions())
	})
	t.Run("uptime 50 min", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		e.uptime = 50 * time.Minute
		assert.Empty(t, e.apply())
		assert.Empty(t, e.actions())
	})
	t.Run("uptime unreadable", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		e.uptimeErr = errors.New("/proc/uptime unreadable")
		assert.Empty(t, e.apply())
		assert.Empty(t, e.actions())
	})
	t.Run("already restarted today", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{{At: e.now.Add(-20 * time.Minute).UTC(), Result: updates.ResultRebooted, Packages: []string{"openssl"}}}))
		assert.Empty(t, e.apply())
		assert.Empty(t, e.actions())
	})
	// Same packages, same installed versions as at the last
	// automatic restart: it did not help (reboot-required is recreated at
	// boot, its date proves nothing). No loop; refusal written once.
	t.Run("same versions: refused, written once", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{{At: night(-1).UTC(), Result: updates.ResultRebooted,
			Packages: []string{"libc6"}, Versions: map[string]string{"libc6": "2.39-0ubuntu8.4"}}}))
		got := e.apply()
		assert.Empty(t, e.actions())
		require.Len(t, got, 1)
		assert.Equal(t, updates.ResultBlocked, got[0].Result)
		assert.Empty(t, got[0].Version)
		assert.Equal(t, []string{"libc6"}, got[0].Packages)
		assert.Equal(t, "the restart did not help: Ubuntu still asks for a restart for libc6; restart by hand after you have looked (sudo reboot)", got[0].Reason)
		assert.False(t, got[0].Consumed)
		for n := 1; n <= 2; n++ {
			e.now = night(n)
			e.writeState(stateWithReboot(e, "libc6"))
			e.calls = nil
			assert.Empty(t, e.apply())
			assert.Empty(t, e.actions())
		}
		assert.Len(t, e.attempts(), 2)
	})
	t.Run("version changed: allowed, versions written", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{{At: night(-1).UTC(), Result: updates.ResultRebooted,
			Packages: []string{"libc6"}, Versions: map[string]string{"libc6": "2.39-0ubuntu8.3"}}}))
		got := e.apply()
		assert.Equal(t, []string{"reboot"}, e.actions())
		require.Len(t, got, 1)
		assert.Equal(t, map[string]string{"libc6": "2.39-0ubuntu8.4"}, got[0].Versions)
		assert.Contains(t, e.calls, "dpkg-query -W -f=${Package} ${Version}\n libc6")
	})
	t.Run("dpkg-query failing: refused, written once", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		e.dpkgErr = errors.New("dpkg-query not found")
		got := e.apply()
		assert.Empty(t, e.actions())
		require.Len(t, got, 1)
		assert.Equal(t, updates.ResultBlocked, got[0].Result)
		assert.Equal(t, "package versions unreadable: dpkg-query: dpkg-query not found; restart by hand after you have looked (sudo reboot)", got[0].Reason)
		e.now = night(1)
		e.writeState(stateWithReboot(e, "libc6"))
		assert.Empty(t, e.apply())
		assert.Len(t, e.attempts(), 1)
	})
	t.Run("invalid dpkg-query output: refused", func(t *testing.T) {
		for name, out := range map[string]string{
			"booby-trapped version": "libc6 2.39\x1b[31m\n",
			"unexpected package":    "libc6 2.39-0ubuntu8.4\nopenssl 3.0\n",
			"missing package":       "\n",
			"odd line":              "libc6\n",
		} {
			t.Run(name, func(t *testing.T) {
				e := newApplyEnv(t)
				noUpdate(e)
				e.requireReboot("libc6")
				e.dpkgOut = out
				got := e.apply()
				assert.Empty(t, e.actions())
				require.Len(t, got, 1)
				assert.Equal(t, updates.ResultBlocked, got[0].Result)
			})
		}
	})
	// A restart dated after the start of the day, even in the future
	// (clock set back), counts for today.
	t.Run("restart dated in the future", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{{At: night(3).UTC(), Result: updates.ResultRebooted, Packages: []string{"openssl"}}}))
		assert.Empty(t, e.apply())
		assert.Empty(t, e.actions())
	})
	t.Run("other packages than at the last restart", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{{At: night(-2).UTC(), Result: updates.ResultRebooted, Packages: []string{"openssl"}}}))
		e.apply()
		assert.Equal(t, []string{"reboot"}, e.actions())
	})
	t.Run("upgrade failed tonight", func(t *testing.T) {
		e := newApplyEnv(t)
		e.requireReboot("libc6")
		e.upgradeErr = errors.New("failure")
		e.apply()
		assert.Equal(t, []string{"upgrade:v1.4.3"}, e.actions())
	})
	t.Run("upgrade blocked tonight", func(t *testing.T) {
		e := newApplyEnv(t)
		e.requireReboot("libc6")
		e.upgradeErr = updates.Refused(errors.New("doctor"))
		e.apply()
		assert.Equal(t, []string{"upgrade:v1.4.3"}, e.actions())
	})
	t.Run("request gone since the check", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		require.NoError(t, os.Remove(filepath.Join(e.root, "/var/run/reboot-required")))
		assert.Empty(t, e.apply())
		assert.Empty(t, e.actions())
	})
	t.Run("restart refused", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		e.requireReboot("libc6")
		e.rebootErr = errors.New("common lock held")
		got := e.apply()
		require.Len(t, got, 1)
		assert.Equal(t, updates.ResultBlocked, got[0].Result)
		assert.Contains(t, got[0].Reason, "common lock held")
		assert.Equal(t, got, e.attempts(), "a restart that did not happen does not count")
	})
	t.Run("downtime recorded on the next pass", func(t *testing.T) {
		e := newApplyEnv(t)
		noUpdate(e)
		at := night(-1).Add(10 * time.Second)
		require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{{At: at.UTC(), Result: updates.ResultRebooted, Packages: []string{"libc6"}}}))
		// The kernel restarted 40 s after the order.
		e.uptime = e.now.Sub(at.Add(40 * time.Second))
		e.apply()
		as := e.attempts()
		require.Len(t, as, 1)
		assert.Equal(t, 40, as[0].DowntimeSeconds)
	})
}

// An update in progress or interrupted ("staged"): nothing is attempted,
// but a requested, held restart is written, once, for the alert.
func TestApply_UpgradeRunning(t *testing.T) {
	t.Run("restart requested: held, written once", func(t *testing.T) {
		e := newApplyEnv(t)
		e.running = true
		e.requireReboot("libc6")
		got := e.apply()
		assert.Empty(t, e.calls)
		require.Len(t, got, 1)
		assert.Equal(t, updates.ResultBlocked, got[0].Result)
		assert.Empty(t, got[0].Version)
		assert.True(t, got[0].RebootRefused(), got[0].Reason)
		assert.Equal(t, "postponed: a Basalith update is in progress or interrupted (sudo basalith status); restart by hand once it is finished (sudo reboot)", got[0].Reason)
		assert.Equal(t, []string{"libc6"}, got[0].Packages)
		assert.Equal(t, got, e.attempts())

		e.now = night(1)
		assert.Empty(t, e.apply(), "not rewritten the next night")
		assert.Len(t, e.attempts(), 1)
	})
	t.Run("no restart requested: nothing written", func(t *testing.T) {
		e := newApplyEnv(t)
		e.running = true
		assert.Empty(t, e.apply())
		assert.Empty(t, e.calls)
		assert.Empty(t, e.attempts())
	})
}

// Basalith step blocked or failed: the restart waits, and this is written
// once (reason of a refused restart), for the alert and the banner.
func TestApply_RebootHeldByBasalith(t *testing.T) {
	for name, err := range map[string]error{
		"blocked": updates.Refused(errors.New("doctor failing")),
		"failed":  errors.New("apply failing"),
	} {
		t.Run(name, func(t *testing.T) {
			e := newApplyEnv(t)
			e.requireReboot("libc6")
			e.upgradeErr = err
			got := e.apply()
			assert.Equal(t, []string{"upgrade:v1.4.3"}, e.actions(), "no restart")
			require.Len(t, got, 2)
			assert.Equal(t, "v1.4.3", got[0].Version)
			assert.Empty(t, got[1].Version)
			assert.True(t, got[1].RebootRefused(), got[1].Reason)
			assert.Equal(t, "postponed: the Basalith update did not complete tonight (sudo basalith status); restart by hand after you have looked (sudo reboot)", got[1].Reason)

			// The next night, still blocked: the refusal is not rewritten.
			e.now = night(1)
			e.writeState(stateWithRebootSince(e))
			e.upgradeErr = updates.Refused(errors.New("doctor failing"))
			e.calls = nil
			got = e.apply()
			for _, a := range got {
				assert.False(t, a.RebootRefused(), "written once: %+v", a)
			}
		})
	}
}

// After a restart done by hand (no "restarted" entry), a
// new held restart request is written again: the alert
// and the banner only count the refusals after the current request.
func TestApply_RebootHeldAfterManualReboot(t *testing.T) {
	e := newApplyEnv(t)
	e.requireReboot("libc6")
	e.upgradeErr = updates.Refused(errors.New("doctor failing"))
	got := e.apply()
	require.Len(t, got, 2)
	require.True(t, got[1].RebootRefused(), got[1].Reason)

	// Manual restart, then a new request from Ubuntu two days later.
	e.now = night(2)
	e.writeState(stateWithRebootSince(e))
	e.rebootRequestAt(night(2).Add(-time.Hour))
	e.calls = nil
	got = e.apply()
	var held int
	for _, a := range got {
		if a.RebootRefused() {
			held++
			assert.Contains(t, a.Reason, "the Basalith update did not complete")
		}
	}
	assert.Equal(t, 1, held, "new episode: the refusal is rewritten")

	// The next night, same request: not rewritten.
	e.now = night(3)
	e.calls = nil
	for _, a := range e.apply() {
		assert.False(t, a.RebootRefused(), "written once per request: %+v", a)
	}
}

// The settings are read again just before the update and just before the
// restart: turned off in the meantime, nothing is done or consumed.
func TestApply_SettingsReread(t *testing.T) {
	off := func(after int, moduleOn, network bool) func(e *applyEnv) func() (bool, bool, error) {
		return func(e *applyEnv) func() (bool, bool, error) {
			n := 0
			return func() (bool, bool, error) {
				n++
				e.calls = append(e.calls, "settings")
				if n > after {
					return moduleOn, network, nil
				}
				return true, true, nil
			}
		}
	}
	unreadable := func(e *applyEnv) func() (bool, bool, error) {
		return func() (bool, bool, error) { return false, false, errors.New("basalith.conf unreadable") }
	}
	for name, c := range map[string]struct {
		settings func(e *applyEnv) func() (bool, bool, error)
		actions  []string
	}{
		"module off before the update":          {off(0, false, true), nil},
		"network off before the update":         {off(0, true, false), nil},
		"settings unreadable before the update": {unreadable, nil},
		"module off before the restart":         {off(1, false, true), []string{"upgrade:v1.4.3"}},
		"network off before the restart":        {off(1, true, false), []string{"upgrade:v1.4.3"}},
		"still on":                              {off(2, false, false), []string{"upgrade:v1.4.3", "reboot"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newApplyEnv(t)
			e.requireReboot("libc6")
			e.settings = c.settings(e)
			got := e.apply()
			assert.Equal(t, c.actions, e.actions())
			rebooted := slices.Contains(c.actions, "reboot")
			for _, a := range got {
				if !rebooted {
					assert.NotEqual(t, updates.ResultRebooted, a.Result)
				}
				if a.Version != "" {
					assert.Equal(t, updates.ResultInstalled, a.Result, "nothing consumed without an update")
				}
			}
			if c.actions == nil {
				assert.Empty(t, e.attempts(), "nothing written")
			}
		})
	}
}

// Settings unreadable at launch: one "blocked" entry per night at most,
// for the alert.
func TestRecordSettingsUnreadable(t *testing.T) {
	e := newApplyEnv(t)
	cause := errors.New("BASALITH_UPDATES_TIME must be a time HH:MM")
	require.NoError(t, updates.RecordSettingsUnreadable(e.files, e.now, cause))
	as := e.attempts()
	require.Len(t, as, 1)
	assert.Equal(t, updates.ResultBlocked, as[0].Result)
	assert.Empty(t, as[0].Version)
	assert.False(t, as[0].RebootRefused())
	assert.Equal(t, "settings unreadable: BASALITH_UPDATES_TIME must be a time HH:MM", as[0].Reason)

	// Run again the same night: no duplicate.
	require.NoError(t, updates.RecordSettingsUnreadable(e.files, e.now.Add(10*time.Minute), cause))
	assert.Len(t, e.attempts(), 1)
	// The next night: rewritten, the alert stays fresh.
	require.NoError(t, updates.RecordSettingsUnreadable(e.files, night(1), cause))
	assert.Len(t, e.attempts(), 2)
}

func TestApply_ModuleOrNetworkOff(t *testing.T) {
	for name, set := range map[string]func(e *applyEnv){
		"module turned off": func(e *applyEnv) { e.moduleOff = true },
		"network off":       func(e *applyEnv) { e.networkOff = true },
	} {
		t.Run(name, func(t *testing.T) {
			e := newApplyEnv(t)
			e.writeState(securityState(e.now.Add(-25*time.Hour), "v1.4.3"))
			e.requireReboot("libc6")
			set(e)
			assert.Empty(t, e.apply())
			assert.Empty(t, e.calls)
			assert.Empty(t, e.attempts())
		})
	}
}

// The state file is only written by the check (Check): guardFS
// makes any other write fail, and Apply must attempt none.
func TestApply_NeverTouchesStateFileDirectly(t *testing.T) {
	e := newApplyEnv(t)
	e.writeState(securityState(e.now.Add(-25*time.Hour), "v1.4.3"))
	e.checked = securityState(e.now, "v1.4.3")
	e.requireReboot("libc6")
	e.writeState(securityState(e.now.Add(-25*time.Hour), "v1.4.3"))
	before, err := os.ReadFile(filepath.Join(e.root, updates.StatePath))
	require.NoError(t, err)
	e.checked.CheckedAt = e.now.Add(-time.Minute).UTC()
	e.apply()
	after, err := os.ReadFile(filepath.Join(e.root, updates.StatePath))
	require.NoError(t, err)
	assert.NotEqual(t, before, after, "rewritten by Check only")
	want, err := json.MarshalIndent(e.checked, "", "  ")
	require.NoError(t, err)
	assert.Equal(t, string(want)+"\n", string(after))
}

// --- attempts file ------------------------------------------------------

func TestAttempts_RoundTripAndBounded(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, "/var/lib/basalith"), 0o755))
	as, err := updates.ReadAttempts(f)
	require.NoError(t, err)
	assert.Empty(t, as, "missing: none")

	var many []updates.Attempt
	for i := range 130 {
		many = append(many, updates.Attempt{At: night(i).UTC(), Version: fmt.Sprintf("v1.%d.0", i), Result: updates.ResultBlocked})
	}
	require.NoError(t, updates.WriteAttempts(f, many))
	got, err := updates.ReadAttempts(f)
	require.NoError(t, err)
	require.Len(t, got, updates.MaxAttempts)
	assert.Equal(t, 100, updates.MaxAttempts)
	assert.Equal(t, many[30:], got, "the most recent are kept")
}

// Pruning always keeps the last entry that consumes each version
// and the last automatic restart.
func TestAttempts_PruneKeepsConsumedAndLastReboot(t *testing.T) {
	e := newApplyEnv(t)
	as := []updates.Attempt{
		{At: night(-200).UTC(), Version: "v1.4.3", Result: updates.ResultFailed, Consumed: true},
		{At: night(-199).UTC(), Result: updates.ResultRebooted, Packages: []string{"libc6"}},
	}
	for i := range 150 {
		as = append(as, updates.Attempt{At: night(-150 + i).UTC(), Version: "v1.4.1", Result: updates.ResultBlocked, Reason: "doctor"})
	}
	require.NoError(t, updates.WriteAttempts(e.files, as))
	got := e.attempts()
	require.Len(t, got, updates.MaxAttempts+2)
	assert.Equal(t, as[0], got[0])
	assert.Equal(t, as[1], got[1])
	assert.Equal(t, as[len(as)-updates.MaxAttempts:], got[2:])

	assert.Empty(t, e.apply())
	assert.Empty(t, e.actions(), "v1.4.3 consumed: never retried")
}

// Damaged file: fail closed. A copy is kept, nothing is installed
// tonight (the restart may happen), a new file says
// why.
func TestAttempts_BadFileFailsClosed(t *testing.T) {
	for name, content := range map[string]string{
		"not json":    "{not json",
		"wrong shape": `["x"]`,
		"too big":     `{"attempts":[` + strings.Repeat(" ", 2<<20) + `]}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newApplyEnv(t)
			e.requireReboot("libc6")
			require.NoError(t, os.WriteFile(filepath.Join(e.root, updates.AttemptsPath), []byte(content), 0o600))
			got := e.apply()
			assert.Equal(t, []string{"reboot"}, e.actions(), "nothing installed; the restart happens")
			require.Len(t, got, 2)
			assert.Equal(t, updates.ResultBlocked, got[0].Result)
			assert.Equal(t, "attempt history unreadable: copy in /var/lib/basalith/updates-attempts.json.corrupt; no automatic update tonight", got[0].Reason)
			assert.Equal(t, updates.ResultRebooted, got[1].Result)
			assert.Equal(t, got, e.attempts(), "new file, healthy")
			copied, err := os.ReadFile(filepath.Join(e.root, updates.AttemptsPath+".corrupt"))
			require.NoError(t, err)
			assert.Equal(t, content, string(copied))
			fi, err := os.Stat(filepath.Join(e.root, updates.AttemptsPath+".corrupt"))
			require.NoError(t, err)
			assert.Equal(t, fs.FileMode(0o640), fi.Mode().Perm())
		})
	}
}

// A readable entry that consumes the version protects it, even if other
// fields are damaged; an entry without a valid version is dropped.
func TestAttempts_ConsumedEntryKeptWhenFieldsDamaged(t *testing.T) {
	e := newApplyEnv(t)
	raw := `{"attempts":[
	  {"at":"2026-11-15T03:00:00Z","version":"v1.4.3","result":"weird","reason":"a\u0007b","consumed":true,"packages":["ok","NOT OK"],"downtimeSeconds":-5},
	  {"at":"2026-11-15T03:00:00Z","version":"not-a-version","result":"installed","consumed":true}
	]}`
	require.NoError(t, os.WriteFile(filepath.Join(e.root, updates.AttemptsPath), []byte(raw), 0o640))
	as := e.attempts()
	require.Len(t, as, 1)
	assert.Equal(t, updates.Attempt{At: time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC), Version: "v1.4.3", Result: updates.ResultFailed,
		Reason: "a b", Consumed: true, Packages: []string{"ok"}}, as[0])
	assert.Empty(t, e.apply())
	assert.Empty(t, e.actions(), "version consumed: no new attempt")
}

func TestAttempts_ReasonCleaned(t *testing.T) {
	e := newApplyEnv(t)
	e.upgradeErr = errors.New(strings.Repeat("é", 400) + "\x1b[31m")
	got := e.apply()
	require.Len(t, got, 1)
	assert.LessOrEqual(t, len([]rune(got[0].Reason)), 300)
	assert.NotContains(t, got[0].Reason, "\x1b")
}

func TestReadUptime(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, "/proc"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.Root, "/proc/uptime"), []byte("3725.42 12000.00\n"), 0o644))
	d, err := updates.ReadUptime(f)
	require.NoError(t, err)
	assert.Equal(t, 3725*time.Second+420*time.Millisecond, d)

	require.NoError(t, os.WriteFile(filepath.Join(f.Root, "/proc/uptime"), []byte("whatever\n"), 0o444))
	_, err = updates.ReadUptime(f)
	assert.Error(t, err)
}

// RebootRefused recognizes the reboot refusals (loop, versions unreadable,
// restart failed, postponed) and nothing else. The old French reasons are
// not recognized.
func TestAttempt_RebootRefused(t *testing.T) {
	for reason, want := range map[string]bool{
		"the restart did not help: Ubuntu still asks for libc6":         true,
		"package versions unreadable: dpkg-query":                       true,
		"restart failed: backup running":                                true,
		"postponed: the Basalith update did not finish":                 true,
		"settings unreadable: basalith.conf":                            false,
		"attempt history unreadable: copy":                              false,
		"le redémarrage n'a pas suffi : Ubuntu demande toujours libc6":  false,
		"versions des paquets illisibles : dpkg-query":                  false,
		"redémarrage impossible : sauvegarde en cours":                  false,
		"remis à plus tard : la mise à jour de Basalith n'a pas abouti": false,
		"réglages illisibles : basalith.conf":                           false,
		"vérification des mises à jour impossible : réseau":             false,
		"historique des tentatives illisible : copie":                   false,
		"sauvegarde impossible : disque plein":                          false,
	} {
		a := updates.Attempt{Result: updates.ResultBlocked, Reason: reason}
		assert.Equal(t, want, a.RebootRefused(), reason)
		a.Version = "v1.4.3"
		assert.False(t, a.RebootRefused(), "with a version: "+reason)
		a.Version, a.Result = "", updates.ResultFailed
		assert.False(t, a.RebootRefused(), "other result: "+reason)
	}
}

// An attempts file written before step 2 of "Basalith in English" may hold
// French reasons: they are not recognized any more, so the English refusal
// is written as if there were none.
func TestAttempts_FrenchReasonsNotRecognized(t *testing.T) {
	t.Run("postponed", func(t *testing.T) {
		e := newApplyEnv(t)
		e.running = true
		e.requireReboot("libc6")
		old := updates.Attempt{At: e.now.Add(-time.Hour).UTC(), Result: updates.ResultBlocked, Packages: []string{"libc6"},
			Reason: "remis à plus tard : une mise à jour de Basalith est en cours ou interrompue"}
		require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{old}))
		e.apply()
		as := e.attempts()
		require.Len(t, as, 2)
		assert.True(t, strings.HasPrefix(as[1].Reason, "postponed: "), as[1].Reason)
	})
	t.Run("settings unreadable", func(t *testing.T) {
		e := newApplyEnv(t)
		old := updates.Attempt{At: e.now.Add(-10 * time.Minute).UTC(), Result: updates.ResultBlocked,
			Reason: "réglages illisibles : BASALITH_UPDATES_TIME doit être une heure HH:MM"}
		require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{old}))
		require.NoError(t, updates.RecordSettingsUnreadable(e.files, e.now, errors.New("BASALITH_UPDATES_TIME must be a time HH:MM")))
		assert.Len(t, e.attempts(), 2)
	})
}

// PgBouncer held the requests during the Postgres restart: the attempt says
// so, and the output does not speak of downtime.
func TestApply_RecordsTheCache(t *testing.T) {
	e := newApplyEnv(t)
	e.cache = updates.CacheEmptied
	got := e.apply()
	require.Len(t, got, 1)
	assert.Equal(t, updates.CacheEmptied, got[0].Cache)
	assert.Equal(t, got, e.attempts())
	assert.Contains(t, e.out.String(), "The cache was emptied: its keys could not be copied.")
}

func TestApply_InstallsSecurityHeld(t *testing.T) {
	e := newApplyEnv(t)
	e.downtime = 4200 * time.Millisecond
	e.held = true
	got := e.apply()
	require.Len(t, got, 1)
	assert.Equal(t, updates.Attempt{At: e.now.UTC(), Version: "v1.4.3", Result: updates.ResultInstalled, DowntimeSeconds: 5, Held: true, Consumed: true}, got[0])
	assert.Contains(t, e.out.String(), "requests waited 5 s, none refused")
	assert.NotContains(t, e.out.String(), "downtime")
}

func TestApply_NoRestartWhenAutoRebootOff(t *testing.T) {
	e := newApplyEnv(t)
	e.installed = "v1.4.3"
	e.requireReboot("libc6")
	e.autoReboot = func() (bool, error) { return false, nil }
	assert.Empty(t, e.apply(), "no restart attempt recorded")
	assert.Empty(t, e.actions())
	assert.Empty(t, e.attempts())
	assert.Contains(t, e.out.String(), "Restart requested by Ubuntu (libc6): automatic restart is off. Restart when you can: sudo reboot.")
}

func TestApply_NoRestartWhenAutoRebootUnreadable(t *testing.T) {
	e := newApplyEnv(t)
	e.installed = "v1.4.3"
	e.requireReboot("libc6")
	e.autoReboot = func() (bool, error) { return false, errors.New("BASALITH_UPDATES_REBOOT must be on or off") }
	assert.Empty(t, e.apply())
	assert.Empty(t, e.actions())
	assert.Empty(t, e.attempts())
	assert.Contains(t, e.out.String(), "settings")
	assert.Contains(t, e.out.String(), "BASALITH_UPDATES_REBOOT must be on or off")
}

func TestApply_NoRestartWhenAutoRebootNotWired(t *testing.T) {
	e := newApplyEnv(t)
	e.installed = "v1.4.3"
	e.requireReboot("libc6")
	e.autoReboot = nil
	assert.Empty(t, e.apply())
	assert.Empty(t, e.actions())
}

func TestApply_RestartWhenAutoRebootOn(t *testing.T) {
	e := newApplyEnv(t)
	e.installed = "v1.4.3"
	e.requireReboot("libc6")
	e.autoReboot = func() (bool, error) { return true, nil }
	got := e.apply()
	assert.Equal(t, []string{"reboot"}, e.actions())
	require.Len(t, got, 1)
	assert.Equal(t, updates.ResultRebooted, got[0].Result)
}

func TestApply_AutoRebootTurnedOffBeforeRestart(t *testing.T) {
	e := newApplyEnv(t)
	e.installed = "v1.4.3"
	e.requireReboot("libc6")
	n := 0
	e.autoReboot = func() (bool, error) { n++; return n == 1, nil }
	assert.Empty(t, e.apply())
	assert.GreaterOrEqual(t, n, 2, "read again just before the restart")
	assert.Empty(t, e.actions())
	assert.Empty(t, e.attempts())
}

func TestApply_ModuleOffAutoRebootOn(t *testing.T) {
	e := newApplyEnv(t)
	e.installed = "v1.4.3"
	e.requireReboot("libc6")
	e.moduleOff = true
	e.autoReboot = func() (bool, error) { return true, nil }
	assert.Empty(t, e.apply())
	assert.Empty(t, e.actions())
}
