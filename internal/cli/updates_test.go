package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/upgrade"
)

func TestUpdatesVerify_NotRoot(t *testing.T) {
	called := false
	var out, errOut bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &errOut, IsRoot: func() bool { return false },
		UpdatesVerify: func(context.Context) error { called = true; return nil }})
	root.SetArgs([]string{"updates", "check"})
	var ee *ExitError
	require.ErrorAs(t, root.Execute(), &ee)
	assert.Equal(t, 1, ee.Code)
	assert.Equal(t, "Run it with sudo: sudo basalith updates check", ee.Msg)
	assert.False(t, called)

	cmd, _, err := root.Find([]string{"updates", "check"})
	require.NoError(t, err)
	assert.True(t, cmd.Hidden)
}

func runUpdatesVerify(t *testing.T, l *fakeLock, fromTimer bool) (code int, called int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	root := NewRootCommand(Deps{Out: &o, Err: &e, IsRoot: func() bool { return true },
		Lock:      l.take,
		FromTimer: func() bool { return fromTimer },
		UpdatesVerify: func(context.Context) error {
			called++
			assert.Equal(t, len(l.waits), 1, "lock taken before the check")
			// The time slot of the automatic installs (4 h) falls in the
			// timer's window: the check does not keep the lock.
			assert.Equal(t, 1, l.released, "lock released before the check")
			return nil
		}})
	root.SetArgs([]string{"updates", "check"})
	code = Run(context.Background(), root)
	return code, called, o.String(), e.String()
}

// Started by systemd (timer, or started by install and upgrade apply which
// still hold the lock), the check waits for the common lock at
// most UpdatesLockWait, then releases it right away: the check (network, apt)
// does not keep it.
func TestUpdatesVerify_TimerWaitsForLock(t *testing.T) {
	l := &fakeLock{}
	code, called, out, _ := runUpdatesVerify(t, l, true)
	assert.Equal(t, 0, code)
	assert.Equal(t, 1, called)
	assert.Equal(t, []time.Duration{UpdatesLockWait}, l.waits)
	assert.Equal(t, 8*time.Minute, UpdatesLockWait)
	assert.Equal(t, 1, l.released)
	assert.Contains(t, out, "Update check done")
}

// Still held after the wait: the run is skipped, without a failure.
func TestUpdatesVerify_TimerStillBusySkips(t *testing.T) {
	l := &fakeLock{busy: true}
	code, called, out, errOut := runUpdatesVerify(t, l, true)
	assert.Equal(t, 0, code)
	assert.Zero(t, called)
	assert.Equal(t, SkippedLine+"\n", out)
	assert.Empty(t, errOut)
}

// By hand, like the other commands: immediate refusal, code 1.
func TestUpdatesVerify_ManualBusyRefused(t *testing.T) {
	l := &fakeLock{busy: true}
	code, called, _, errOut := runUpdatesVerify(t, l, false)
	assert.Equal(t, 1, code)
	assert.Zero(t, called)
	assert.Equal(t, []time.Duration{0}, l.waits)
	assert.Equal(t, upgrade.ErrBusy.Error()+"\n", errOut)

	l = &fakeLock{}
	code, called, _, _ = runUpdatesVerify(t, l, false)
	assert.Equal(t, 0, code)
	assert.Equal(t, 1, called)
}

// The findings (security update, pending restart...) are in
// the state file: the command exits with 0 as soon as it is written, otherwise the
// service would fail and doctor would take it for a breakdown.
func TestUpdatesVerify_ExitZeroWithFindings(t *testing.T) {
	called := 0
	var out, errOut bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &errOut, IsRoot: func() bool { return true },
		UpdatesVerify: func(ctx context.Context) error {
			called++
			assert.NotNil(t, ctx)
			return nil
		}})
	root.SetArgs([]string{"updates", "check"})
	assert.Equal(t, 0, Run(context.Background(), root))
	assert.Equal(t, 1, called)
	assert.Equal(t, "Update check done: \"sudo basalith status\" summarizes it.\n", out.String())
	assert.Empty(t, errOut.String())
}

// The state file could not be written: there, it is a failure.
func TestUpdatesVerify_WriteFailure(t *testing.T) {
	var out, errOut bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &errOut, IsRoot: func() bool { return true },
		UpdatesVerify: func(context.Context) error {
			return errors.New("writing /var/lib/basalith/updates.json: no space left on device")
		}})
	root.SetArgs([]string{"updates", "check"})
	assert.Equal(t, 1, Run(context.Background(), root))
	assert.Equal(t, "Update check failed: writing /var/lib/basalith/updates.json: no space left on device\n", errOut.String())

	errOut.Reset()
	root = NewRootCommand(Deps{Out: &out, Err: &errOut, IsRoot: func() bool { return true }})
	root.SetArgs([]string{"updates", "check"})
	assert.Equal(t, 1, Run(context.Background(), root))
	assert.Equal(t, "Update check is not available\n", errOut.String())
}

// The timer enabled by the install does not by itself fire a
// first check that runs to the end: the install starts it, once
// finished and the lock released.
func TestInstall_StartsFirstUpdatesCheck(t *testing.T) {
	args := []string{"install", "--domain", "db.example.com", "--email", "you@example.com", "--yes"}
	run := func(f *fakeInstall, startErr error) (code int, starts []int, out string) {
		var o, e bytes.Buffer
		l := &fakeLock{}
		cmd := NewRootCommand(Deps{
			Out: &o, Err: &e, In: strings.NewReader("solid-password\n"),
			IsRoot: func() bool { return true },
			Lock:   l.take,
			Install: func(events chan<- install.Event) (InstallService, func(), error) {
				f.events = events
				return f, func() {}, nil
			},
			UpdatesStart: func(ctx context.Context) error {
				assert.NotNil(t, ctx)
				starts = append(starts, l.released)
				return startErr
			},
		})
		cmd.SetArgs(args)
		code = Run(context.Background(), cmd)
		return code, starts, o.String()
	}
	ok := func() *fakeInstall {
		return &fakeInstall{checks: okChecks(), runEvs: allSteps(), sum: install.Summary{ConsoleURL: "http://localhost:7400", AdminEmail: "you@example.com", LogDir: "/var/log/basalith/"}}
	}

	code, starts, _ := run(ok(), nil)
	require.Equal(t, 0, code)
	assert.Equal(t, []int{1}, starts, "once, lock already released")

	// A refused start does not make the install fail: the timer
	// will do it.
	code, _, out := run(ok(), errors.New("Unit basalith-updates-check.service not found."))
	assert.Equal(t, 0, code)
	assert.Contains(t, out, "Warning: the first update check was not started (Unit basalith-updates-check.service not found.); its timer will do it.\n")

	// Failed install: nothing is started.
	checks := okChecks()
	checks[4] = hostcheck.Result{ID: "port80", Title: "Port 80", Status: hostcheck.Failed, Blocking: true}
	code, starts, _ = run(&fakeInstall{checks: checks}, nil)
	assert.Equal(t, 1, code)
	assert.Empty(t, starts)
}

// After an update, "upgrade apply" (the new binary) starts the
// check: the state file is rebuilt for the new version. The
// service waits for "upgrade" to release the lock.
func TestUpgradeApply_StartsUpdatesCheck(t *testing.T) {
	run := func(res []hostcheck.Result) (int, int) {
		starts := 0
		now := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
		cmd := NewRootCommand(Deps{
			Out: io.Discard, Err: io.Discard, In: strings.NewReader(""),
			IsRoot: func() bool { return true },
			Health: func() (HealthService, error) { return &fakeHealth{results: res}, nil },
			Projects: func(context.Context) (ProjectService, func(), error) {
				return &fakeService{infos: []engine.ProjectInfo{{Name: "alpha"}}}, nil, nil
			},
			UpgradeApply: func(chan<- install.Event) (upgrade.ApplyDeps, func(), error) {
				return upgrade.ApplyDeps{
					Reconcile: func(context.Context) (install.Summary, error) { return install.Summary{}, nil },
					Now:       func() time.Time { return now },
					Sleep:     func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
				}, func() {}, nil
			},
			UpdatesStart: func(context.Context) error { starts++; return nil },
		})
		cmd.SetArgs([]string{"upgrade", "apply"})
		return Run(context.Background(), cmd), starts
	}
	code, starts := run(greenResults())
	require.Equal(t, 0, code)
	assert.Equal(t, 1, starts)

	// Apply failed: rollback, nothing is started.
	code, starts = run([]hostcheck.Result{{ID: "containers", Title: "Containers", Detail: "stopped", Status: hostcheck.Failed, Blocking: true}})
	assert.Equal(t, 1, code)
	assert.Zero(t, starts)
}
