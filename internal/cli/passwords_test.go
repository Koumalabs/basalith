package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/upgrade"
)

// fakePasswords plays the installer for "basalith passwords rotate".
type fakePasswords struct {
	err        error
	opened     int
	rotated    int
	reconciled int
	applyErr   error
	summary    install.Summary
	onRotate   func()
}

func (f *fakePasswords) RotatePasswords(ctx context.Context, o install.PasswordOptions) error {
	f.rotated++
	o.Start(ctx)
	if f.onRotate != nil {
		f.onRotate()
	}
	o.Progress("a step")
	f.applyErr = o.Apply(ctx)
	return f.err
}

func (f *fakePasswords) deps() Deps {
	now := time.Now()
	return Deps{Passwords: func() (PasswordService, upgrade.ApplyDeps, func(), error) {
		f.opened++
		return f, upgrade.ApplyDeps{
			Reconcile: func(context.Context) (install.Summary, error) { f.reconciled++; return f.summary, nil },
			Now:       func() time.Time { return now },
			Sleep:     func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
		}, func() {}, nil
	}}
}

// failing makes the checks report one blocking failure while on is true.
type failing struct{ on bool }

func (h *failing) Health(context.Context, []string) []hostcheck.Result {
	r := hostcheck.Result{ID: "console", Title: "Console", Status: hostcheck.OK}
	if h.on {
		r.Status, r.Blocking, r.Detail = hostcheck.Failed, true, "not answering"
	}
	return []hostcheck.Result{r}
}

func (h *failing) Overview(context.Context) install.Overview { return install.Overview{} }

func runPasswords(t *testing.T, deps Deps, args ...string) moduleRun {
	t.Helper()
	var out, errOut bytes.Buffer
	deps.Out, deps.Err, deps.In = &out, &errOut, strings.NewReader("")
	if deps.IsRoot == nil {
		deps.IsRoot = func() bool { return true }
	}
	root := NewRootCommand(deps)
	root.SetArgs(append([]string{"passwords"}, args...))
	code := Run(context.Background(), root)
	return moduleRun{out: out.String(), err: errOut.String(), code: code}
}

func TestPasswordsRotate_RequiresRoot(t *testing.T) {
	f := &fakePasswords{}
	deps := f.deps()
	deps.IsRoot = func() bool { return false }
	r := runPasswords(t, deps, "rotate")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "Run it with sudo: sudo basalith passwords rotate")
	assert.Zero(t, f.opened)
}

func TestPasswordsRotate_UnderBothLocks(t *testing.T) {
	f := &fakePasswords{}
	deps := f.deps()
	common, backups := false, false
	deps.Lock = func(context.Context, time.Duration) (func(), error) {
		common = true
		return func() { common = false }, nil
	}
	deps.BackupLock = func() (func(), error) {
		backups = true
		return func() { backups = false }, nil
	}
	f.onRotate = func() {
		assert.True(t, common)
		assert.True(t, backups, "a backup reads the password when it starts")
	}
	r := runPasswords(t, deps, "rotate")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, 1, f.rotated)
	assert.Equal(t, 1, f.reconciled)
	assert.NoError(t, f.applyErr)
	assert.False(t, common)
	assert.False(t, backups)
	assert.Contains(t, r.out, "a step")
	assert.Contains(t, r.out, "✓ The internal passwords were changed.")
	assert.Contains(t, r.out, "DATABASE_URL", "says that the applications have nothing to do")
}

func TestPasswordsRotate_Busy(t *testing.T) {
	for name, c := range map[string]struct {
		lock, backup error
		want         string
	}{
		"another command": {lock: upgrade.ErrBusy, want: upgrade.ErrBusy.Error()},
		"a backup":        {backup: backup.ErrBusy, want: backup.ErrBusy.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakePasswords{}
			deps := f.deps()
			released := false
			deps.Lock = func(context.Context, time.Duration) (func(), error) {
				if c.lock != nil {
					return nil, c.lock
				}
				return func() { released = true }, nil
			}
			deps.BackupLock = func() (func(), error) { return func() {}, c.backup }
			r := runPasswords(t, deps, "rotate")
			assert.Equal(t, 1, r.code)
			assert.Contains(t, r.err, c.want)
			assert.Zero(t, f.rotated)
			assert.Equal(t, c.lock == nil, released)
		})
	}
}

// A check that starts failing with the new passwords is a failure of the
// command; one that failed before is not, or a server left broken by a cut could
// never be repaired.
func TestPasswordsRotate_Checks(t *testing.T) {
	t.Run("new failure", func(t *testing.T) {
		f := &fakePasswords{}
		h := &failing{}
		deps := f.deps()
		deps.Health = func() (HealthService, error) { return h, nil }
		f.onRotate = func() { h.on = true }
		runPasswords(t, deps, "rotate")
		require.Error(t, f.applyErr)
		assert.Contains(t, f.applyErr.Error(), "not answering")
	})
	t.Run("already failing", func(t *testing.T) {
		f := &fakePasswords{}
		deps := f.deps()
		deps.Health = func() (HealthService, error) { return &failing{on: true}, nil }
		r := runPasswords(t, deps, "rotate")
		require.Equal(t, 0, r.code, r.err)
		assert.NoError(t, f.applyErr)
		assert.Contains(t, r.out, "Still failing, as before: Console")
	})
}

// Applying the configuration can restart a service (memory of the server
// changed): the command says so, as an update does.
func TestPasswordsRotate_SaysWhatRestarted(t *testing.T) {
	f := &fakePasswords{summary: install.Summary{PostgresRestarted: true}}
	r := runPasswords(t, f.deps(), "rotate")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "Postgres was restarted: a few seconds of downtime.")
}

func TestPasswordsRotate_Failure(t *testing.T) {
	f := &fakePasswords{err: &install.StepError{Cause: "Postgres said no. Nothing was changed.", Fix: "Check Postgres."}}
	r := runPasswords(t, f.deps(), "rotate")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "Error: Postgres said no. Nothing was changed.\nCheck Postgres.")
	assert.NotContains(t, r.out, "✓")
}

func TestPasswordsRotate_InterruptedBefore(t *testing.T) {
	f := &fakePasswords{err: errors.Join(install.ErrNothingChanged, context.Canceled)}
	r := runPasswords(t, f.deps(), "rotate")
	assert.Equal(t, 130, r.code)
	assert.Contains(t, r.err, "Interrupted: nothing was changed.")
}
