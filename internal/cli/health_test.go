package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/upgrade"
)

type fakeHealth struct {
	results  []hostcheck.Result
	ov       install.Overview
	gotNames []string
	pool     bool
}

func (f *fakeHealth) Health(_ context.Context, projects []string) []hostcheck.Result {
	f.gotNames = projects
	return f.results
}

// WithPool: doctor asks for the pool settings check.
func (f *fakeHealth) WithPool() HealthService                   { f.pool = true; return f }
func (f *fakeHealth) Overview(context.Context) install.Overview { return f.ov }

var healthNow = time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)

func greenResults() []hostcheck.Result {
	return []hostcheck.Result{
		{ID: "containers", Title: "Containers", Detail: "basalith-postgres and basalith-pgbouncer running", Status: hostcheck.OK},
		{ID: "console", Title: "Console", Detail: "basalith-console.service active", Status: hostcheck.OK},
		{ID: "cert", Title: "Certificate", Detail: "valid until Mar 12, 2027 (60 days)", Status: hostcheck.OK},
	}
}

func greenOverview() install.Overview {
	return install.Overview{
		Version:    "v0.3.0",
		CertUntil:  time.Date(2027, 3, 12, 0, 0, 0, 0, time.UTC),
		LastBackup: healthNow.Add(-5 * time.Hour),
	}
}

type healthRun struct {
	code     int
	out, err string
}

func runHealthCmd(t *testing.T, sub string, f *fakeHealth, root bool, projects ...string) healthRun {
	t.Helper()
	return runHealthCmdState(t, sub, f, upgrade.State{}, nil, root, projects...)
}

// runHealthCmdState: like runHealthCmd, with the state of the last update.
func runHealthCmdState(t *testing.T, sub string, f *fakeHealth, st upgrade.State, stErr error, root bool, projects ...string) healthRun {
	t.Helper()
	return runHealthCmdUpgrade(t, sub, f, st, stErr, false, root, projects...)
}

// runHealthCmdUpgrade: running says whether the update lock is held.
func runHealthCmdUpgrade(t *testing.T, sub string, f *fakeHealth, st upgrade.State, stErr error, running, root bool, projects ...string) healthRun {
	t.Helper()
	var out, errb bytes.Buffer
	deps := Deps{
		UpgradeState:   func() (upgrade.State, error) { return st, stErr },
		UpgradeRunning: func() bool { return running },
		Out:            &out, Err: &errb, In: strings.NewReader(""),
		IsRoot: func() bool { return root },
		Now:    func() time.Time { return healthNow },
		Health: func() (HealthService, error) { return f, nil },
		Projects: func(context.Context) (ProjectService, func(), error) {
			if projects == nil {
				return nil, nil, errors.New("Postgres is not answering")
			}
			infos := make([]engine.ProjectInfo, len(projects))
			for i, p := range projects {
				infos[i] = engine.ProjectInfo{Name: p}
			}
			return &fakeService{infos: infos}, nil, nil
		},
	}
	cmd := NewRootCommand(deps)
	cmd.SetArgs([]string{sub})
	code := Run(context.Background(), cmd)
	return healthRun{code, out.String(), errb.String()}
}

func TestStatus_AlwaysExitZero(t *testing.T) {
	t.Run("all is well: no pointer to doctor", func(t *testing.T) {
		r := runHealthCmd(t, "status", &fakeHealth{results: greenResults(), ov: greenOverview()}, true, "alpha", "beta")
		require.Equal(t, 0, r.code, r.err)
		assert.Contains(t, r.out, "Basalith v0.3.0\n")
		assert.Contains(t, r.out, "✓ Containers")
		assert.Contains(t, r.out, "✓ Console")
		assert.Contains(t, r.out, "valid until Mar 12, 2027")
		assert.Contains(t, r.out, "5 h ago")
		assert.Regexp(t, `Projects\s+2\n`, r.out)
		assert.NotContains(t, r.out, "doctor")
	})
	t.Run("self-signed: fingerprint line", func(t *testing.T) {
		ov := greenOverview()
		ov.CertFingerprint = "AB:CD"
		r := runHealthCmd(t, "status", &fakeHealth{results: greenResults(), ov: ov}, true, "alpha")
		assert.Contains(t, r.out, "Certificate: self-signed, fingerprint AB:CD\n")
		r = runHealthCmd(t, "status", &fakeHealth{results: greenResults(), ov: greenOverview()}, true, "alpha")
		assert.NotContains(t, r.out, "self-signed")
	})
	t.Run("a failure: code 0 and pointer to doctor", func(t *testing.T) {
		ov := greenOverview()
		res := greenResults()
		res[0] = hostcheck.Result{ID: "containers", Title: "Containers", Detail: "basalith-pgbouncer: stopped (exited)", Status: hostcheck.Failed, Blocking: true}
		f := &fakeHealth{results: res, ov: ov}
		r := runHealthCmd(t, "status", f, true, "alpha")
		assert.Equal(t, 0, r.code)
		assert.Contains(t, r.out, "✗ Containers")
		assert.Contains(t, r.out, "→ run \"sudo basalith doctor\"")
		assert.Equal(t, []string{"alpha"}, f.gotNames)
	})
	t.Run("unreadable projects: code 0 anyway", func(t *testing.T) {
		r := runHealthCmd(t, "status", &fakeHealth{results: greenResults(), ov: greenOverview()}, true)
		assert.Equal(t, 0, r.code)
		assert.Contains(t, r.out, "✗ Projects")
		assert.Contains(t, r.out, "sudo basalith doctor")
	})
	t.Run("certificate under 14 days: no more ✓, pointer to doctor", func(t *testing.T) {
		ov := greenOverview()
		ov.CertUntil = healthNow.Add(10 * 24 * time.Hour)
		r := runHealthCmd(t, "status", &fakeHealth{results: greenResults(), ov: ov}, true, "alpha")
		assert.Equal(t, 0, r.code)
		assert.Contains(t, r.out, "✗ Certificate")
		assert.Contains(t, r.out, "sudo basalith doctor")
		ov.CertUntil = healthNow.Add(15 * 24 * time.Hour)
		r = runHealthCmd(t, "status", &fakeHealth{results: greenResults(), ov: ov}, true, "alpha")
		assert.Contains(t, r.out, "✓ Certificate")
		assert.NotContains(t, r.out, "doctor")
	})
	t.Run("without certificate or backup", func(t *testing.T) {
		ov := greenOverview()
		ov.CertUntil, ov.LastBackup = time.Time{}, time.Time{}
		r := runHealthCmd(t, "status", &fakeHealth{results: greenResults(), ov: ov}, true, "alpha")
		assert.Equal(t, 0, r.code)
		assert.Contains(t, r.out, "✗ Certificate")
		assert.Contains(t, r.out, "none")
	})
	t.Run("without root: usage, not a health state", func(t *testing.T) {
		r := runHealthCmd(t, "status", &fakeHealth{}, false)
		assert.Equal(t, 1, r.code)
		assert.Equal(t, "Run it with sudo: sudo basalith status\n", r.err)
	})
}

func TestDoctor_ExitCode(t *testing.T) {
	t.Run("all is green: 0", func(t *testing.T) {
		r := runHealthCmd(t, "doctor", &fakeHealth{results: greenResults()}, true, "alpha")
		assert.Equal(t, 0, r.code, r.err)
		assert.Contains(t, r.out, "  ✓ Containers")
		assert.Contains(t, r.out, "Everything is in order.")
	})
	t.Run("blocking failure: 1, with the cause and the action", func(t *testing.T) {
		res := append(greenResults(), hostcheck.Result{ID: "sockets", Title: "Listening ports", Detail: "Postgres listens on 0.0.0.0:5432",
			Fix: "Postgres must listen only on 127.0.0.1", Status: hostcheck.Failed, Blocking: true})
		r := runHealthCmd(t, "doctor", &fakeHealth{results: res}, true, "alpha")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.out, "  ✗ Listening ports")
		assert.Contains(t, r.out, "Postgres listens on 0.0.0.0:5432")
		assert.Contains(t, r.out, "→ Postgres must listen only on 127.0.0.1")
		assert.Contains(t, r.out, "1 check(s) failed")
	})
	t.Run("non-blocking failure: 0, but displayed", func(t *testing.T) {
		res := append(greenResults(), hostcheck.Result{ID: "ports", Title: "Other ports", Detail: "8080", Fix: "Find the program", Status: hostcheck.Failed})
		r := runHealthCmd(t, "doctor", &fakeHealth{results: res}, true, "alpha")
		assert.Equal(t, 0, r.code)
		assert.Contains(t, r.out, "✗ Other ports")
		assert.Contains(t, r.out, "1 non-blocking note(s)")
	})
	t.Run("no domain: the note is a warning (⚠), never a failure (✗)", func(t *testing.T) {
		res := append(greenResults(), hostcheck.Result{ID: "domain", Title: "Domain", Status: hostcheck.Failed,
			Detail: "none: connections are encrypted, but applications cannot verify this server", Fix: "Add a domain"})
		r := runHealthCmd(t, "doctor", &fakeHealth{results: res}, true, "alpha")
		assert.Equal(t, 0, r.code)
		assert.Contains(t, r.out, "  ⚠ Domain")
		assert.NotContains(t, r.out, "✗")
		assert.Contains(t, r.out, "→ Add a domain")
		assert.Contains(t, r.out, "1 non-blocking note(s)")
	})
	t.Run("disk filling up: a note (⚠), exit 0", func(t *testing.T) {
		res := append(greenResults(), hostcheck.Result{ID: "disk", Title: "Disk", Status: hostcheck.Failed,
			Detail: "15% free on /var/lib: the disk is filling up", Fix: "Free up space"})
		r := runHealthCmd(t, "doctor", &fakeHealth{results: res}, true, "alpha")
		assert.Equal(t, 0, r.code)
		assert.Contains(t, r.out, "  ⚠ Disk")
		assert.NotContains(t, r.out, "✗")
		assert.Contains(t, r.out, "→ Free up space")
		assert.Contains(t, r.out, "1 non-blocking note(s)")
	})
	t.Run("without root", func(t *testing.T) {
		r := runHealthCmd(t, "doctor", &fakeHealth{}, false)
		assert.Equal(t, 1, r.code)
		assert.Equal(t, "Run it with sudo: sudo basalith doctor\n", r.err)
	})
	t.Run("unreadable projects: warned, disk databases checked", func(t *testing.T) {
		f := &fakeHealth{results: greenResults()}
		r := runHealthCmd(t, "doctor", f, true)
		assert.Equal(t, 0, r.code)
		assert.Contains(t, r.out, "The projects could not be listed")
		assert.Empty(t, f.gotNames)
	})
}

type fakeCert struct {
	res      install.RenewResult
	err      error
	gotForce bool
	calls    int
	// reload, reloadErr: what Reload returns; reloads counts the calls.
	reload    install.ReloadResult
	reloadErr error
	reloads   int
}

func (f *fakeCert) Reload(context.Context) (install.ReloadResult, error) {
	f.reloads++
	return f.reload, f.reloadErr
}

func (f *fakeCert) Renew(_ context.Context, force bool) (install.RenewResult, error) {
	f.calls++
	f.gotForce = force
	return f.res, f.err
}

func runCert(t *testing.T, f *fakeCert, root bool, args ...string) healthRun {
	t.Helper()
	return runCertACME(t, f, root, nil, args...)
}

func runCertACME(t *testing.T, f *fakeCert, root bool, got *CertACME, args ...string) healthRun {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader(""),
		IsRoot: func() bool { return root },
		Cert: func(a CertACME) (CertService, error) {
			if got != nil {
				*got = a
			}
			return f, nil
		},
	})
	cmd.SetArgs(append([]string{"cert", "renew"}, args...))
	code := Run(context.Background(), cmd)
	return healthRun{code, out.String(), errb.String()}
}

func runCertReload(t *testing.T, f *fakeCert, root bool, args ...string) healthRun {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader(""),
		IsRoot: func() bool { return root },
		Cert:   func(CertACME) (CertService, error) { return f, nil },
	})
	cmd.SetArgs(append([]string{"cert", "reload"}, args...))
	code := Run(context.Background(), cmd)
	return healthRun{code, out.String(), errb.String()}
}

func TestCertReload_PrintsResult(t *testing.T) {
	until := time.Date(2027, 2, 8, 0, 0, 0, 0, time.UTC)
	t.Run("copied and reloaded", func(t *testing.T) {
		f := &fakeCert{reload: install.ReloadResult{Changed: true, NotAfter: until}}
		r := runCertReload(t, f, true)
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, "✓ Provided certificate copied, valid until Feb 8, 2027.\n✓ PgBouncer reloaded it.\n", r.out)
		assert.Equal(t, 1, f.reloads)
		assert.Zero(t, f.calls, "no renewal")
	})
	t.Run("unchanged", func(t *testing.T) {
		f := &fakeCert{reload: install.ReloadResult{NotAfter: until}}
		r := runCertReload(t, f, true)
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, "Provided certificate unchanged, valid until Feb 8, 2027: nothing to do.\n", r.out)
	})
	t.Run("refused: cause, action, code 1", func(t *testing.T) {
		f := &fakeCert{reloadErr: &install.StepError{Cause: "The provided certificate expired on Nov 2, 2026.", Fix: "Renew it (for example \"sudo certbot renew\"), then run it again."}}
		r := runCertReload(t, f, true)
		assert.Equal(t, 1, r.code)
		assert.Equal(t, "✗ The provided certificate expired on Nov 2, 2026.\n→ Renew it (for example \"sudo certbot renew\"), then run it again.\n", r.err)
		assert.Empty(t, r.out)
	})
	t.Run("unexpected error: code 1", func(t *testing.T) {
		r := runCertReload(t, &fakeCert{reloadErr: errors.New("boom")}, true)
		assert.Equal(t, 1, r.code)
		assert.Equal(t, "Error: boom\n", r.err)
	})
	t.Run("no argument", func(t *testing.T) {
		r := runCertReload(t, &fakeCert{}, true, "other")
		assert.Equal(t, 1, r.code)
	})
}

func TestCertReload_RequiresRoot(t *testing.T) {
	f := &fakeCert{}
	r := runCertReload(t, f, false)
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "Run it with sudo: sudo basalith cert reload\n", r.err)
	assert.Zero(t, f.reloads)
}

// The install with Pebble (--acme-directory, --acme-ca-cert) must be able to
// renew with the same authority: without these options, "cert renew"
// always went to Let's Encrypt (seen on the VM of task 16).
func TestCertRenew_ACMEOptions(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "pebble.pem")
	require.NoError(t, os.WriteFile(ca, []byte("PEM DE TEST"), 0o600))
	t.Run("passed to the service", func(t *testing.T) {
		var got CertACME
		r := runCertACME(t, &fakeCert{}, true, &got, "--force", "--acme-directory", "https://localhost:14000/dir", "--acme-ca-cert", ca)
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, CertACME{Directory: "https://localhost:14000/dir", CACertPEM: []byte("PEM DE TEST")}, got)
	})
	t.Run("missing: Let's Encrypt", func(t *testing.T) {
		got := CertACME{Directory: "untouched"}
		r := runCertACME(t, &fakeCert{}, true, &got)
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, CertACME{}, got)
	})
	t.Run("unreadable certificate: code 1, service not opened", func(t *testing.T) {
		f := &fakeCert{}
		r := runCertACME(t, f, true, nil, "--acme-ca-cert", filepath.Join(t.TempDir(), "absent.pem"))
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "absent.pem")
		assert.Zero(t, f.calls)
	})
	t.Run("hidden in the help", func(t *testing.T) {
		var out bytes.Buffer
		cmd := NewRootCommand(Deps{Out: &out, Err: &out})
		cmd.SetArgs([]string{"cert", "renew", "--help"})
		require.NoError(t, cmd.Execute())
		assert.NotContains(t, out.String(), "acme-directory")
		assert.NotContains(t, out.String(), "acme-ca-cert")
	})
}

func TestCertRenewHelp_WarnsAboutRateLimit(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRootCommand(Deps{Out: &out, Err: &out})
	cmd.SetArgs([]string{"cert", "renew", "--help"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "Always requests a new certificate: Let's Encrypt limits repeated requests.")
}

func TestCertRenewCommand(t *testing.T) {
	until := time.Date(2027, 3, 12, 0, 0, 0, 0, time.UTC)
	t.Run("nothing to do", func(t *testing.T) {
		f := &fakeCert{res: install.RenewResult{NotAfter: until}}
		r := runCert(t, f, true)
		assert.Equal(t, 0, r.code)
		assert.Equal(t, "Certificate valid until Mar 12, 2027: nothing to do.\n", r.out)
		assert.False(t, f.gotForce)
	})
	t.Run("self-signed: nothing to renew", func(t *testing.T) {
		f := &fakeCert{res: install.RenewResult{SelfSigned: true, NotAfter: until}}
		r := runCert(t, f, true)
		assert.Equal(t, 0, r.code)
		assert.Equal(t, "Self-signed certificate: nothing to renew.\n", r.out)
	})
	t.Run("renewed, --force passed", func(t *testing.T) {
		f := &fakeCert{res: install.RenewResult{Renewed: true, NotAfter: until}}
		r := runCert(t, f, true, "--force")
		assert.Equal(t, 0, r.code)
		assert.True(t, f.gotForce)
		assert.Contains(t, r.out, "Certificate renewed, valid until Mar 12, 2027")
		assert.Contains(t, r.out, "PgBouncer reloaded it")
	})
	t.Run("RELOAD redone alone (I-2)", func(t *testing.T) {
		f := &fakeCert{res: install.RenewResult{Reloaded: true, NotAfter: until}}
		r := runCert(t, f, true)
		assert.Equal(t, 0, r.code)
		assert.Equal(t, "✓ PgBouncer reloaded the certificate that was already renewed, valid until Mar 12, 2027.\n", r.out)
	})
	t.Run("failure: cause, action, code 1 so that systemd fails", func(t *testing.T) {
		f := &fakeCert{err: &install.StepError{Cause: "The certificate was not renewed: port 80 is closed.", Fix: "Open port 80."}}
		r := runCert(t, f, true)
		assert.Equal(t, 1, r.code)
		assert.Equal(t, "✗ The certificate was not renewed: port 80 is closed.\n→ Open port 80.\n", r.err)
		assert.Empty(t, r.out)
	})
	t.Run("unexpected error: code 1", func(t *testing.T) {
		r := runCert(t, &fakeCert{err: errors.New("boom")}, true)
		assert.Equal(t, 1, r.code)
		assert.Equal(t, "Error: boom\n", r.err)
	})
	t.Run("without root", func(t *testing.T) {
		f := &fakeCert{}
		r := runCert(t, f, false)
		assert.Equal(t, 1, r.code)
		assert.Equal(t, "Run it with sudo: sudo basalith cert renew\n", r.err)
		assert.Zero(t, f.calls)
	})
	t.Run("no argument", func(t *testing.T) {
		r := runCert(t, &fakeCert{}, true, "other")
		assert.Equal(t, 1, r.code)
	})
}

// An interrupted update ("staged" state) leaves a new binary with the
// old one's configuration: doctor and status say so, as a blocking failure.
func TestHealth_InterruptedUpgrade(t *testing.T) {
	staged := upgrade.State{From: "v0.3.0", To: "v0.4.0", Phase: upgrade.Staged}
	want := "run \"sudo basalith upgrade\" again: it first puts Basalith v0.3.0 back in place and reapplies its configuration, then retries the update"

	r := runHealthCmdState(t, "doctor", &fakeHealth{results: greenResults()}, staged, nil, true, "alpha")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.out, "  ✗ Update")
	assert.Contains(t, r.out, "interrupted (Basalith v0.3.0 → v0.4.0)")
	assert.Contains(t, r.out, want)
	assert.Contains(t, r.out, "1 check(s) failed")

	r = runHealthCmdState(t, "status", &fakeHealth{results: greenResults(), ov: greenOverview()}, staged, nil, true, "alpha")
	assert.Equal(t, 0, r.code)
	assert.Contains(t, r.out, "✗ Update")
	assert.Contains(t, r.out, "interrupted (Basalith v0.3.0 → v0.4.0)")
	assert.Contains(t, r.out, "→ run \"sudo basalith doctor\"")

	for _, ph := range []upgrade.Phase{upgrade.Applied, upgrade.RolledBack, ""} {
		st := upgrade.State{From: "v0.3.0", To: "v0.4.0", Phase: ph}
		r = runHealthCmdState(t, "doctor", &fakeHealth{results: greenResults()}, st, nil, true, "alpha")
		assert.Equal(t, 0, r.code, ph)
		assert.NotContains(t, r.out, "Update", ph)
	}

	r = runHealthCmdState(t, "doctor", &fakeHealth{results: greenResults()}, upgrade.State{}, errors.New("upgrade-state.json is unreadable"), true, "alpha")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.out, "✗ Update")
	assert.Contains(t, r.out, "upgrade-state.json is unreadable")
}

// During an update in progress (lock held), "staged" is normal:
// doctor and status say "in progress", without a blocking failure.
func TestHealth_UpgradeInProgress(t *testing.T) {
	staged := upgrade.State{From: "v0.3.0", To: "v0.4.0", Phase: upgrade.Staged}
	r := runHealthCmdUpgrade(t, "doctor", &fakeHealth{results: greenResults()}, staged, nil, true, true, "alpha")
	assert.Equal(t, 0, r.code, r.out)
	assert.Contains(t, r.out, "Update")
	// The lock is also taken by uninstall: the line cannot decide.
	assert.Contains(t, r.out, "another Basalith command (install, update, uninstall, module, certificate or alerts) is running")
	assert.Contains(t, r.out, "Basalith v0.3.0 → v0.4.0")
	assert.NotContains(t, r.out, "interrupted")
	assert.Contains(t, r.out, "1 non-blocking note(s)")

	r = runHealthCmdUpgrade(t, "status", &fakeHealth{results: greenResults(), ov: greenOverview()}, upgrade.State{Phase: upgrade.Applied}, nil, true, true, "alpha")
	assert.Equal(t, 0, r.code)
	assert.Contains(t, r.out, "Update")
	assert.Contains(t, r.out, "another Basalith command (install, update, uninstall, module, certificate or alerts) is running")
}

func TestUpgradeRunning(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	f := system.Files{Root: root}
	assert.False(t, upgrade.Running(f))
	unlock, err := upgrade.FileLock(f)()
	require.NoError(t, err)
	assert.True(t, upgrade.Running(f))
	unlock()
	assert.False(t, upgrade.Running(f))
}

// Disabled modules: the modules line first, the backups and the
// console reported as disabled, without a pointer to doctor.
func TestStatus_ModulesAndBackupsDisabled(t *testing.T) {
	line := "certificate, firewall, protection on · backups disabled · console disabled · alerts disabled"
	res := []hostcheck.Result{
		{ID: "modules", Title: "Modules", Detail: line, Status: hostcheck.OK},
		{ID: "containers", Title: "Containers", Detail: "basalith-postgres and basalith-pgbouncer running", Status: hostcheck.OK},
		{ID: "console", Title: "Console", Detail: "disabled", Status: hostcheck.OK},
		{ID: "backups", Title: "Backups", Detail: "backups disabled", Fix: "To turn them back on: sudo basalith module enable backups.", Status: hostcheck.Failed},
	}
	ov := greenOverview()
	ov.LastBackup = time.Time{}
	set := modules.Defaults()
	set[modules.Backups], set[modules.Console] = false, false
	ov.Modules = set
	r := runHealthCmd(t, "status", &fakeHealth{results: res, ov: ov}, true, "alpha")
	require.Equal(t, 0, r.code, r.err)
	body := strings.SplitN(r.out, "\n\n", 2)[1]
	first := strings.SplitN(body, "\n", 2)[0]
	assert.Contains(t, first, "Modules")
	assert.Contains(t, first, line)
	assert.Regexp(t, `Console\s+disabled\n`, r.out)
	assert.Regexp(t, `Last backup\s+disabled\n`, r.out)
	assert.NotContains(t, r.out, "none")
	assert.NotContains(t, r.out, "doctor")
}

func TestDoctor_DisabledModulesExitZero(t *testing.T) {
	res := append(greenResults(),
		hostcheck.Result{ID: "firewall", Title: "Firewall", Detail: "disabled: managed outside Basalith", Status: hostcheck.OK},
		hostcheck.Result{ID: "backups", Title: "Backups", Detail: "backups disabled", Fix: "To turn them back on: sudo basalith module enable backups.", Status: hostcheck.Failed})
	r := runHealthCmd(t, "doctor", &fakeHealth{results: res}, true, "alpha")
	assert.Equal(t, 0, r.code)
	assert.Contains(t, r.out, "✗ Backups")
	assert.Contains(t, r.out, "To turn them back on: sudo basalith module enable backups.")
	assert.Contains(t, r.out, "1 non-blocking note(s)")
}

// Only doctor asks for the pool settings check.
func TestPoolCheck_OnlyDoctor(t *testing.T) {
	for sub, want := range map[string]bool{"doctor": true, "status": false} {
		f := &fakeHealth{results: greenResults()}
		runHealthCmd(t, sub, f, true, "p")
		assert.Equal(t, want, f.pool, sub)
	}
}

// With the cache module on, Valkey reloads the certificate too: both say so.
func TestCertRenew_SaysValkey(t *testing.T) {
	until := time.Date(2027, 3, 12, 0, 0, 0, 0, time.UTC)
	r := runCert(t, &fakeCert{res: install.RenewResult{Renewed: true, Valkey: true, NotAfter: until}}, true)
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "✓ Certificate renewed, valid until Mar 12, 2027.\n✓ PgBouncer and Valkey reloaded it.\n", r.out)
	r = runCert(t, &fakeCert{res: install.RenewResult{Renewed: true, NotAfter: until}}, true)
	assert.Equal(t, "✓ Certificate renewed, valid until Mar 12, 2027.\n✓ PgBouncer reloaded it.\n", r.out)
	r = runCert(t, &fakeCert{res: install.RenewResult{Reloaded: true, Valkey: true, NotAfter: until}}, true)
	assert.Equal(t, "✓ PgBouncer and Valkey reloaded the certificate that was already renewed, valid until Mar 12, 2027.\n", r.out)

	r = runCertReload(t, &fakeCert{reload: install.ReloadResult{Changed: true, Valkey: true, NotAfter: until}}, true)
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "✓ Provided certificate copied, valid until Mar 12, 2027.\n✓ PgBouncer and Valkey reloaded it.\n", r.out)
	r = runCertReload(t, &fakeCert{reload: install.ReloadResult{Changed: true, NotAfter: until}}, true)
	assert.Equal(t, "✓ Provided certificate copied, valid until Mar 12, 2027.\n✓ PgBouncer reloaded it.\n", r.out)
}
