package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/upgrade"
)

// fakeLock plays the common lock (upgrade.WaitLock).
type fakeLock struct {
	busy      bool
	cancelled bool // the wait is stopped by a signal (N-5)
	waits     []time.Duration
	released  int
}

func (l *fakeLock) take(ctx context.Context, wait time.Duration) (func(), error) {
	l.waits = append(l.waits, wait)
	if l.cancelled {
		return nil, context.Canceled
	}
	if l.busy {
		return nil, upgrade.ErrBusy
	}
	return func() { l.released++ }, nil
}

func runWith(t *testing.T, deps Deps, stdin string, args ...string) healthRun {
	t.Helper()
	var out, errb bytes.Buffer
	deps.Out, deps.Err, deps.In = &out, &errb, strings.NewReader(stdin)
	deps.IsRoot = func() bool { return true }
	cmd := NewRootCommand(deps)
	cmd.SetArgs(args)
	code := Run(context.Background(), cmd)
	return healthRun{code, out.String(), errb.String()}
}

// I-3: install takes the common lock before anything; held, it refuses without
// running anything.
func TestInstall_TakesCommonLock(t *testing.T) {
	args := []string{"install", "--domain", "db.example.com", "--email", "you@example.com", "--yes"}
	newDeps := func(f *fakeInstall, l *fakeLock) Deps {
		return Deps{Lock: l.take, Install: func(events chan<- install.Event) (InstallService, func(), error) {
			f.events = events
			return f, func() {}, nil
		}}
	}

	f := &fakeInstall{checks: okChecks(), runEvs: allSteps()}
	l := &fakeLock{}
	r := runWith(t, newDeps(f, l), "solid-password\n", args...)
	require.Equal(t, 0, r.code, r.out+r.err)
	assert.Equal(t, []time.Duration{0}, l.waits)
	assert.Equal(t, 1, l.released)

	f = &fakeInstall{checks: okChecks(), runEvs: allSteps()}
	l = &fakeLock{busy: true}
	r = runWith(t, newDeps(f, l), "solid-password\n", args...)
	assert.Equal(t, 1, r.code)
	assert.Equal(t, upgrade.ErrBusy.Error()+"\n", r.err)
	assert.Nil(t, f.gotRun, "nothing is run")
	assert.Nil(t, f.gotPrev)
}

// I-3: cert renew. Started by the timer, it skips its run (code 0,
// one line); by hand, it refuses.
func TestCertRenew_LockHeld(t *testing.T) {
	for _, timer := range []bool{true, false} {
		f := &fakeCert{}
		l := &fakeLock{busy: true}
		r := runWith(t, Deps{Lock: l.take, FromTimer: func() bool { return timer },
			Cert: func(CertACME) (CertService, error) { return f, nil }}, "", "cert", "renew")
		assert.Zero(t, f.calls, "no renewal")
		if timer {
			assert.Equal(t, 0, r.code)
			assert.Equal(t, SkippedLine+"\n", r.out)
		} else {
			assert.Equal(t, 1, r.code)
			assert.Equal(t, upgrade.ErrBusy.Error()+"\n", r.err)
		}
	}

	f := &fakeCert{}
	l := &fakeLock{}
	r := runWith(t, Deps{Lock: l.take, Cert: func(CertACME) (CertService, error) { return f, nil }}, "", "cert", "renew")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, 1, f.calls)
	assert.Equal(t, 1, l.released)
}

// I-3: cert reload, started by the certbot hook, waits for the lock
// (bounded) rather than fail right away: otherwise the renewed certificate
// would never be reloaded.
func TestCertReload_WaitsForLock(t *testing.T) {
	f := &fakeCert{}
	l := &fakeLock{}
	r := runWith(t, Deps{Lock: l.take, FromTimer: func() bool { return true },
		Cert: func(CertACME) (CertService, error) { return f, nil }}, "", "cert", "reload")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []time.Duration{CertReloadWait}, l.waits)
	assert.Equal(t, 1, f.reloads)

	f = &fakeCert{}
	l = &fakeLock{busy: true}
	r = runWith(t, Deps{Lock: l.take, FromTimer: func() bool { return true },
		Cert: func(CertACME) (CertService, error) { return f, nil }}, "", "cert", "reload")
	assert.Equal(t, 1, r.code, "never skipped: the hook visibly fails")
	assert.Equal(t, upgrade.ErrBusy.Error()+"\n", r.err)
	assert.Zero(t, f.reloads)
}

// I-3: alerts configure|remove take the lock, before reading the
// values.
func TestAlertsConfigureRemove_LockHeld(t *testing.T) {
	for _, args := range [][]string{{"alerts", "configure", "discord"}, {"alerts", "remove", "discord"}} {
		f := &fakeAlerts{}
		l := &fakeLock{busy: true}
		deps := alertsDeps(f)
		deps.Lock = l.take
		r := runWith(t, deps, cliWebhook+"\n", args...)
		assert.Equal(t, 1, r.code, args)
		assert.Equal(t, upgrade.ErrBusy.Error()+"\n", r.err)
		assert.Empty(t, f.gotChannel, "nothing is written")

		l = &fakeLock{}
		deps.Lock = l.take
		r = runWith(t, deps, cliWebhook+"\n", args...)
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, 1, l.released)
	}
}

// I-3 and M-4: alerts check does not take the lock (it does not change the
// machine), but skips its run while another command holds it:
// an intended stop (install, upgrade) sends neither "problem" nor "resolved".
func TestAlertsCheck_SkippedWhileLockHeld(t *testing.T) {
	for _, timer := range []bool{true, false} {
		f := &fakeAlerts{}
		deps := alertsDeps(f)
		deps.UpgradeRunning = func() bool { return true }
		deps.FromTimer = func() bool { return timer }
		r := runWith(t, deps, "", "alerts", "check")
		assert.Nil(t, f.verifiedAt, "no check")
		if timer {
			assert.Equal(t, 0, r.code)
			assert.Equal(t, SkippedLine+"\n", r.out)
		} else {
			assert.Equal(t, 1, r.code)
			assert.Equal(t, upgrade.ErrBusy.Error()+"\n", r.err)
		}
	}
	f := &fakeAlerts{}
	deps := alertsDeps(f)
	deps.UpgradeRunning = func() bool { return false }
	r := runWith(t, deps, "", "alerts", "check")
	assert.Equal(t, 0, r.code, r.err)
	assert.NotNil(t, f.verifiedAt)
}

// N-5: "cert reload" stopped (SIGTERM, Ctrl+C) while waiting for the
// lock exits right away, code 130, without reloading anything.
func TestCertReload_LockWaitInterrupted(t *testing.T) {
	l := &fakeLock{cancelled: true}
	called := false
	r := runWith(t, Deps{Lock: l.take, Cert: func(CertACME) (CertService, error) { called = true; return nil, nil }}, "", "cert", "reload")
	assert.Equal(t, 130, r.code)
	assert.Contains(t, r.err, "Interrupted: the served certificate may not have been reloaded; run \"sudo basalith cert reload\" again.")
	assert.False(t, called)
}
