package alerts

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
	"github.com/basalith/basalith/internal/upgrade"
)

// healthyRunner answers like a machine where everything runs: "systemctl show"
// gives each unit active and stable, "docker inspect" each container
// running. The other commands fail (the checks that depend on them
// are not used by the alerts tested here).
type healthyRunner struct{}

func (healthyRunner) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	var b strings.Builder
	switch {
	case c.Name == "systemctl" && len(c.Args) > 3 && c.Args[0] == "show":
		for i, u := range c.Args[3:] {
			if i > 0 {
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "Id=%s\nActiveState=active\nSubState=running\nNRestarts=0\nInvocationID=inv-%d\n", u, i)
		}
	case c.Name == "docker" && len(c.Args) > 3 && c.Args[0] == "inspect":
		for _, n := range c.Args[3:] {
			fmt.Fprintf(&b, "/%s running 0 2026-11-12T10:00:00.1Z\n", n)
		}
	default:
		return system.Result{}, errors.New("not available in this test")
	}
	return system.Result{Stdout: []byte(b.String())}, nil
}

type noDNS struct{}

func (noDNS) LookupIP(context.Context, string, string) ([]net.IP, error) {
	return nil, errors.New("no DNS in this test")
}

// realHealth returns install.HealthWith with the alert thresholds, on a fake
// machine: backup of "basalith" aged backupAge, free % free.
func realHealth(t *testing.T, set modules.Set, now time.Time, backupAge time.Duration, free float64, extra ...string) func(ctx context.Context, dbs []string) []hostcheck.Result {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "backups")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "basalith"), 0o755))
	name := fmt.Sprintf("basalith-%s.dump", now.Add(-backupAge).UTC().Format(backup.TimeLayout))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "basalith", name), []byte("PGDMP"), 0o640))
	// extra: folders of old backups (40 days), without a project.
	for _, db := range extra {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, db), 0o755))
		old := fmt.Sprintf("%s-%s.dump", db, now.Add(-40*24*time.Hour).UTC().Format(backup.TimeLayout))
		require.NoError(t, os.WriteFile(filepath.Join(dir, db, old), []byte("PGDMP"), 0o640))
	}
	files := system.Files{Root: root}
	hd := install.HealthDeps{
		Runner: healthyRunner{}, Files: files,
		Host:   hostcheck.Host{Runner: healthyRunner{}, Files: files, Resolver: noDNS{}, Interfaces: func() ([]net.Addr, error) { return nil, nil }},
		Config: config.Config{Settings: config.Settings{PublicHost: testHost, PoolerPort: 6432, Modules: set}, BackupDir: dir},
		Now:    func() time.Time { return now },
		Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("no network in this test")
		},
		SSHPorts:    func(context.Context) ([]int, error) { return []int{22}, nil },
		FreePercent: func(string) (float64, error) { return free, nil },
		Sleep:       func(context.Context, time.Duration) error { return nil },
	}
	return func(ctx context.Context, dbs []string) []hostcheck.Result {
		hd.Databases = dbs
		return install.HealthWith(ctx, hd, install.AlertThresholds)
	}
}

func baseDeps(now time.Time) DetectDeps {
	return DetectDeps{
		Health: func(context.Context, []string) []hostcheck.Result { return nil },
		Overview: func(context.Context) install.Overview {
			return install.Overview{CertUntil: now.Add(60 * 24 * time.Hour)}
		},
		Memory:  func(context.Context, time.Time) ([]store.MemPoint, error) { return nil, nil },
		Upgrade: func() (upgrade.State, error) { return upgrade.State{}, nil },
		Modules: modules.Defaults(),
		Now:     func() time.Time { return now },
	}
}

func keys(ps []Problem) []string {
	out := []string{}
	for _, p := range ps {
		if p.Keep {
			continue
		}
		out = append(out, p.Key)
	}
	return out
}

func find(t *testing.T, ps []Problem, key string) Problem {
	t.Helper()
	for _, p := range ps {
		if p.Key == key {
			return p
		}
	}
	t.Fatalf("no problem %q in %v", key, keys(ps))
	return Problem{}
}

func TestDetect_Backups36h(t *testing.T) {
	d := baseDeps(t0)
	d.Health = realHealth(t, modules.Defaults(), t0, 30*time.Hour, 40)
	assert.NotContains(t, keys(Detect(context.Background(), d)), "backups")

	d.Health = realHealth(t, modules.Defaults(), t0, 37*time.Hour, 40)
	p := find(t, Detect(context.Background(), d), "backups")
	assert.Equal(t, "Backups", p.Title)
	assert.Equal(t, "basalith: last backup 37 h ago", p.Detail)
	assert.Contains(t, p.Fix, "sudo basalith backup run")
	assert.Equal(t, RemindEvery, p.Repeat)
}

func TestDetect_BackupsSkippedWhenDisabled(t *testing.T) {
	set := modules.Defaults()
	set[modules.Backups] = false
	d := baseDeps(t0)
	d.Modules = set
	d.Health = realHealth(t, set, t0, 30*24*time.Hour, 40)
	assert.NotContains(t, keys(Detect(context.Background(), d)), "backups")

	// Even a blocking result does not alert if the module is turned off.
	d.Health = func(context.Context, []string) []hostcheck.Result {
		return []hostcheck.Result{{ID: "backups", Title: "Sauvegardes", Detail: "x", Status: hostcheck.Failed, Blocking: true}}
	}
	assert.NotContains(t, keys(Detect(context.Background(), d)), "backups")
}

func TestDetect_Disk90(t *testing.T) {
	d := baseDeps(t0)
	d.Health = realHealth(t, modules.Defaults(), t0, time.Hour, 21)
	assert.NotContains(t, keys(Detect(context.Background(), d)), "disk")

	d.Health = realHealth(t, modules.Defaults(), t0, time.Hour, 9)
	p := find(t, Detect(context.Background(), d), "disk")
	assert.Equal(t, "Disk", p.Title)
	assert.Equal(t, "9% free on /var/lib (more than 10% needed)", p.Detail)
	assert.Contains(t, p.Fix, "sudo journalctl --vacuum-size=200M")
	assert.Equal(t, RemindEvery, p.Repeat)
	assert.Equal(t, StageDiskFull, p.Stage)
}

// 80 % used: one alert, never reminded.
func TestDetect_Disk80(t *testing.T) {
	d := baseDeps(t0)
	d.Health = realHealth(t, modules.Defaults(), t0, time.Hour, 15)
	p := find(t, Detect(context.Background(), d), "disk")
	assert.Equal(t, Problem{Key: "disk", Title: "Disk", Detail: "15% free on /var/lib: the disk is filling up",
		Fix: p.Fix, Stage: StageDiskFilling}, p)
	assert.Contains(t, p.Fix, "sudo journalctl --vacuum-size=200M")
	assert.Zero(t, p.Repeat)
}

func memPoints(now time.Time, vals ...float64) []store.MemPoint {
	var out []store.MemPoint
	for i, v := range vals {
		v := v
		out = append(out, store.MemPoint{At: now.Add(-time.Duration(len(vals)-1-i) * time.Minute), Percent: &v})
	}
	return out
}

func TestDetect_Memory10Minutes(t *testing.T) {
	var since time.Time
	d := baseDeps(t0)
	high := func(n int) []float64 {
		v := make([]float64, n)
		for i := range v {
			v[i] = 93
		}
		return v
	}
	d.Memory = func(_ context.Context, s time.Time) ([]store.MemPoint, error) {
		since = s
		return memPoints(t0, high(9)...), nil
	}
	assert.NotContains(t, keys(Detect(context.Background(), d)), "memory")
	assert.Equal(t, t0.Add(-MemWindow-30*time.Second), since)

	d.Memory = func(context.Context, time.Time) ([]store.MemPoint, error) { return memPoints(t0, high(11)...), nil }
	p := find(t, Detect(context.Background(), d), "memory")
	assert.Equal(t, "Memory", p.Title)
	assert.Equal(t, RemindEvery, p.Repeat)
	assert.Contains(t, p.Detail, "93%")

	vals := high(11)
	vals[4] = 85
	d.Memory = func(context.Context, time.Time) ([]store.MemPoint, error) { return memPoints(t0, vals...), nil }
	assert.NotContains(t, keys(Detect(context.Background(), d)), "memory")

	// A reading without a measure does not count as full.
	pts := memPoints(t0, high(11)...)
	pts[3].Percent = nil
	d.Memory = func(context.Context, time.Time) ([]store.MemPoint, error) { return pts, nil }
	assert.NotContains(t, keys(Detect(context.Background(), d)), "memory")

	// The store unreachable: nothing (doctor says so).
	d.Memory = func(context.Context, time.Time) ([]store.MemPoint, error) { return nil, errors.New("unreachable") }
	assert.NotContains(t, keys(Detect(context.Background(), d)), "memory")
}

func failingServices() []hostcheck.Result {
	return []hostcheck.Result{
		{ID: "containers", Title: "Containers", Status: hostcheck.Failed, Blocking: true,
			Detail:   "basalith-postgres: stopped (exited); basalith-pgbouncer: restarting in a loop",
			Fix:      "Run sudo docker start basalith-postgres.",
			Failures: []string{"basalith-postgres", "basalith-pgbouncer"}},
		{ID: "console", Title: "Console", Status: hostcheck.Failed, Blocking: true,
			Detail: "basalith-console.service stopped", Fix: "Look at sudo journalctl -u basalith-console.service -n 50.",
			Failures: []string{"basalith-console.service"}, FailureDetails: []string{"basalith-console.service stopped"}},
	}
}

func TestDetect_Services(t *testing.T) {
	d := baseDeps(t0)
	d.Health = func(context.Context, []string) []hostcheck.Result { return failingServices() }
	ps := Detect(context.Background(), d)
	assert.Equal(t, []string{"service:basalith-postgres", "service:basalith-pgbouncer", "service:basalith-console.service"}, keys(ps))
	pg := find(t, ps, "service:basalith-postgres")
	assert.Equal(t, "Containers (basalith-postgres)", pg.Title)
	assert.Equal(t, "basalith-postgres: stopped (exited)", pg.Detail)
	assert.Equal(t, "Run sudo docker start basalith-postgres.", pg.Fix)
	assert.Equal(t, RemindEvery, pg.Repeat)
	assert.Equal(t, "basalith-console.service stopped", find(t, ps, "service:basalith-console.service").Detail)
}

func TestDetect_ConsoleOnlyIfActive(t *testing.T) {
	d := baseDeps(t0)
	d.Modules = modules.Defaults()
	d.Modules[modules.Console] = false
	d.Health = func(context.Context, []string) []hostcheck.Result { return failingServices() }
	assert.Equal(t, []string{"service:basalith-postgres", "service:basalith-pgbouncer"}, keys(Detect(context.Background(), d)))
}

func TestDetect_CertStages(t *testing.T) {
	day := 24 * time.Hour
	for left, want := range map[time.Duration]string{
		20 * day:  "",
		14 * day:  Stage14Days,
		4 * day:   Stage14Days,
		3 * day:   Stage3Days,
		time.Hour: Stage3Days,
		0:         StageExpired,
		-day:      StageExpired,
	} {
		d := baseDeps(t0)
		d.Overview = func(context.Context) install.Overview { return install.Overview{CertUntil: t0.Add(left)} }
		ps := Detect(context.Background(), d)
		if want == "" {
			assert.NotContains(t, keys(ps), "cert", left)
			continue
		}
		p := find(t, ps, "cert")
		assert.Equal(t, want, p.Stage, left)
		if want == StageExpired {
			assert.Equal(t, RemindEvery, p.Repeat)
		} else {
			assert.Zero(t, p.Repeat)
		}
	}
	d := baseDeps(t0)
	d.Overview = func(context.Context) install.Overview { return install.Overview{} }
	p := find(t, Detect(context.Background(), d), "cert")
	assert.Equal(t, StageUnreadable, p.Stage)
	assert.Equal(t, RemindEvery, p.Repeat)
	assert.Equal(t, "Certificate", p.Title)
	assert.Equal(t, "certificate unreadable in /etc/basalith/tls/fullchain.pem", p.Detail)
}

// Review Focus 1: the provided certificate was renewed (80 days), but the
// copy served by PgBouncer expires in 5 days. The alert goes out on the served
// copy, with doctor's text and action.
func TestDetect_CertUsesServedCopy(t *testing.T) {
	d := baseDeps(t0)
	d.Modules[modules.Certificate] = false
	d.Overview = func(context.Context) install.Overview { return install.Overview{CertUntil: t0.Add(5 * 24 * time.Hour)} }
	d.Health = func(context.Context, []string) []hostcheck.Result {
		return []hostcheck.Result{{ID: "cert", Title: "Certificate", Status: hostcheck.Failed, Blocking: true,
			Detail: "your certificate was renewed, but PgBouncer still serves the old one (until Nov 18, 2026)",
			Fix:    "Run sudo basalith cert reload, and add it to the renewal: " + install.DeployHookLine + "."}}
	}
	p := find(t, Detect(context.Background(), d), "cert")
	assert.Equal(t, Stage14Days, p.Stage)
	assert.Equal(t, "your certificate was renewed, but PgBouncer still serves the old one (until Nov 18, 2026)", p.Detail)
	assert.Contains(t, p.Fix, "sudo basalith cert reload")
	assert.Contains(t, p.Fix, install.DeployHookLine)

	// Without a failing result: the text comes from the date, the action from the module.
	d.Health = func(context.Context, []string) []hostcheck.Result { return nil }
	p = find(t, Detect(context.Background(), d), "cert")
	assert.Equal(t, "the served certificate expires on Nov 18, 2026 (in 5 days)", p.Detail)
	assert.Equal(t, "Renew it (for example sudo certbot renew), then run sudo basalith cert reload.", p.Fix)
	d.Modules[modules.Certificate] = true
	assert.Equal(t, "Run sudo basalith cert renew --force.", find(t, Detect(context.Background(), d), "cert").Fix)
}

func TestDetect_UpgradeRolledBack(t *testing.T) {
	at := time.Date(2026, 11, 13, 9, 58, 0, 0, time.UTC)
	d := baseDeps(t0)
	d.Upgrade = func() (upgrade.State, error) {
		return upgrade.State{From: "v1.2.0", To: "v1.3.0", Phase: upgrade.RolledBack, At: at}, nil
	}
	p := find(t, Detect(context.Background(), d), "upgrade:2026-11-13T09:58:00Z")
	assert.True(t, p.Event)
	assert.Zero(t, p.Repeat)
	assert.Equal(t, "Update", p.Title)
	assert.Contains(t, p.Detail, "v1.3.0")
	assert.Contains(t, p.Detail, "v1.2.0")

	for _, ph := range []upgrade.Phase{upgrade.Applied, upgrade.Staged, ""} {
		d.Upgrade = func() (upgrade.State, error) { return upgrade.State{Phase: ph, At: at}, nil }
		assert.Empty(t, keys(Detect(context.Background(), d)), ph)
	}
	d.Upgrade = func() (upgrade.State, error) { return upgrade.State{}, errors.New("unreadable") }
	assert.Empty(t, keys(Detect(context.Background(), d)))
}

// A deleted project keeps its backups: its folder never alerts.
func TestDetect_DeletedProjectBackupsNoAlert(t *testing.T) {
	d := baseDeps(t0)
	d.Health = realHealth(t, modules.Defaults(), t0, time.Hour, 40, "former")
	d.Projects = func(context.Context) ([]string, error) { return []string{}, nil }
	assert.NotContains(t, keys(Detect(context.Background(), d)), "backups")

	// Unreadable project list: the folders present stay expected.
	d.Projects = func(context.Context) ([]string, error) { return nil, errors.New("unreachable") }
	assert.Contains(t, keys(Detect(context.Background(), d)), "backups")
}

// A new project never backed up alerts (beyond the installation's grace period).
func TestDetect_NewProjectNeverBackedUp(t *testing.T) {
	d := baseDeps(t0)
	d.Health = realHealth(t, modules.Defaults(), t0, time.Hour, 40)
	d.Projects = func(context.Context) ([]string, error) { return []string{"new"}, nil }
	p := find(t, Detect(context.Background(), d), "backups")
	assert.Equal(t, "new: no backup", p.Detail)
}

// I-2: copy on disk is new (renewed), but PgBouncer still serves
// the old certificate, which expires in 10 days (failed RELOAD). The alert
// follows the served certificate (doctor's TLS handshake), not the copy.
func TestDetect_CertServedOlderThanCopy(t *testing.T) {
	day := 24 * time.Hour
	d := baseDeps(t0)
	d.Overview = func(context.Context) install.Overview { return install.Overview{CertUntil: t0.Add(89 * day)} }
	d.Health = func(context.Context, []string) []hostcheck.Result {
		return []hostcheck.Result{
			{ID: "cert", Title: "Certificate", Status: hostcheck.Failed, Blocking: true,
				Detail: "the certificate was renewed, but PgBouncer still serves the old one (until Nov 23, 2026)",
				Fix:    "Run sudo basalith cert renew: it reloads again, without cutting connections."},
			{ID: "tls", Title: "TLS", Status: hostcheck.OK, CertNotAfter: t0.Add(10 * day)},
		}
	}
	p := find(t, Detect(context.Background(), d), "cert")
	assert.Equal(t, Stage14Days, p.Stage)
	assert.Equal(t, "the certificate was renewed, but PgBouncer still serves the old one (until Nov 23, 2026)", p.Detail)
	assert.Contains(t, p.Fix, "cert renew")
	assert.NotContains(t, p.Fix, "docker restart")

	// Even without the failing "cert" result: the served date is authoritative.
	d.Health = func(context.Context, []string) []hostcheck.Result {
		return []hostcheck.Result{{ID: "tls", Title: "TLS", Status: hostcheck.OK, CertNotAfter: t0.Add(2 * day)}}
	}
	assert.Equal(t, Stage3Days, find(t, Detect(context.Background(), d), "cert").Stage)

	// The served certificate newer than the copy: the copy counts.
	d.Overview = func(context.Context) install.Overview { return install.Overview{CertUntil: t0.Add(5 * day)} }
	d.Health = func(context.Context, []string) []hostcheck.Result {
		return []hostcheck.Result{{ID: "tls", Title: "TLS", Status: hostcheck.OK, CertNotAfter: t0.Add(89 * day)}}
	}
	assert.Equal(t, Stage14Days, find(t, Detect(context.Background(), d), "cert").Stage)
}

// M-5: the certificate alert's action is doctor's text, taken from
// the same constant.
func TestDetect_CertFixSharedWithDoctor(t *testing.T) {
	d := baseDeps(t0)
	d.Overview = func(context.Context) install.Overview { return install.Overview{CertUntil: t0.Add(2 * 24 * time.Hour)} }
	assert.Equal(t, install.CertRenewFix, find(t, Detect(context.Background(), d), "cert").Fix)
	d.Modules[modules.Certificate] = false
	assert.Equal(t, install.ProvidedCertRenewFix, find(t, Detect(context.Background(), d), "cert").Fix)
}

// --- updates ---

func updatesState(now time.Time, mut func(*updates.State)) updates.State {
	s := updates.State{
		CheckedAt: now.Add(-3 * time.Hour),
		Basalith: updates.BasalithCheck{Status: updates.StatusOK, Installed: "v1.4.1", Latest: "v1.4.1",
			LastSuccess: now.Add(-3 * time.Hour)},
		Postgres: updates.PostgresCheck{Status: updates.StatusOK, Embedded: "18.6", Upstream: "18.6"},
		Ubuntu:   updates.UbuntuCheck{Status: updates.StatusOK, Unattended: true},
	}
	if mut != nil {
		mut(&s)
	}
	return s
}

func securityState(now time.Time) updates.State {
	return updatesState(now, func(s *updates.State) {
		s.Basalith.Status, s.Basalith.Latest, s.Basalith.Security = updates.StatusAttention, "v1.4.2", true
		s.Basalith.Postgres = "18.6"
	})
}

func updatesDetect(t *testing.T, now time.Time, s updates.State, as []updates.Attempt, mut func(*DetectDeps)) []Problem {
	t.Helper()
	d := baseDeps(now)
	d.Updates = func() (updates.State, []updates.Attempt, error) { return s, as, nil }
	if mut != nil {
		mut(&d)
	}
	return Detect(context.Background(), d)
}

func TestDetect_Updates(t *testing.T) {
	now := t0
	ago := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	moduleOff := func(d *DetectDeps) { d.Modules[modules.Updates] = false }
	moduleOn := func(d *DetectDeps) { d.Modules[modules.Updates] = true; d.AutoReboot = true }
	moduleOnRebootOff := func(d *DetectDeps) { d.Modules[modules.Updates] = true }

	cases := []struct {
		name  string
		state updates.State
		as    []updates.Attempt
		deps  func(*DetectDeps)
		want  []string
	}{
		{"nothing to report", updatesState(now, nil), nil, moduleOn, nil},
		{"security, module on, nothing failed: the night handles it", securityState(now), nil, moduleOn, nil},
		{"security, module off", securityState(now), nil, moduleOff, []string{"updates:security"}},
		{"security, network off", updatesState(now, func(s *updates.State) {
			s.Basalith.Status, s.Basalith.Latest, s.Basalith.Security = updates.StatusOff, "v1.4.2", true
		}), nil, moduleOn, []string{"updates:security"}},
		{"security announced", securityState(now),
			[]updates.Attempt{{At: ago(5), Version: "v1.4.2", Result: updates.ResultAnnounced, Reason: "no rollback"}},
			moduleOn, []string{"updates:security"}},
		{"security failed", securityState(now),
			[]updates.Attempt{{At: ago(5), Version: "v1.4.2", Result: updates.ResultFailed, Consumed: true, Reason: "rolled back"}},
			moduleOn, []string{"updates:security", "updates:failed:v1.4.2"}},
		{"failure of an older version: nothing", securityState(now),
			[]updates.Attempt{{At: ago(50), Version: "v1.4.0", Result: updates.ResultFailed, Consumed: true}}, moduleOn, nil},
		{"failure of a version, a newer one came out: the failure stays", updatesState(now, func(s *updates.State) {
			s.Basalith.Installed, s.Basalith.Latest = "v1.4.1", "v1.4.3"
		}), []updates.Attempt{{At: ago(50), Version: "v1.4.2", Result: updates.ResultFailed, Consumed: true}}, moduleOn, []string{"updates:failed:v1.4.2"}},
		{"failure then installation of the same version", updatesState(now, nil),
			[]updates.Attempt{{At: ago(50), Version: "v1.4.1", Result: updates.ResultFailed, Consumed: true}}, moduleOn, nil},
		{"security, no source (not-configured)", updatesState(now, func(s *updates.State) {
			s.Basalith = updates.BasalithCheck{Status: updates.StatusNotConfigured, Installed: "dev"}
			s.Postgres = updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7", BehindSince: ago(24 * 20)}
		}), nil, moduleOff, nil},
		{"Postgres behind for 8 days", updatesState(now, func(s *updates.State) {
			s.Postgres = updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7", BehindSince: ago(24 * 8)}
		}), nil, moduleOn, []string{"updates:postgres"}},
		{"Postgres behind for 6 days", updatesState(now, func(s *updates.State) {
			s.Postgres = updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7", BehindSince: ago(24 * 6)}
		}), nil, moduleOn, nil},
		{"Postgres check failed but delay kept", updatesState(now, func(s *updates.State) {
			s.Postgres = updates.PostgresCheck{Status: updates.StatusError, Embedded: "18.6", Upstream: "18.7", BehindSince: ago(24 * 9)}
		}), nil, moduleOn, []string{"updates:postgres"}},
		{"restart for 30 h, module on, nothing refused", updatesState(now, func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: ago(30), Packages: []string{"libc6"}}
		}), nil, moduleOn, nil},
		{"restart for 30 h, automatic restart off", updatesState(now, func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: ago(30), Packages: []string{"libc6"}}
		}), nil, moduleOnRebootOff, []string{"updates:reboot"}},
		{"restart for 10 h, automatic restart off", updatesState(now, func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: ago(10), Packages: []string{"libc6"}}
		}), nil, moduleOnRebootOff, nil},
		{"restart for 30 h, module off", updatesState(now, func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: ago(30), Packages: []string{"libc6"}}
		}), nil, moduleOff, []string{"updates:reboot"}},
		{"restart for 10 h, module off", updatesState(now, func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: ago(10)}
		}), nil, moduleOff, nil},
		{"restart refused", updatesState(now, func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: ago(40), Packages: []string{"libc6"}}
		}), []updates.Attempt{
			{At: ago(30), Result: updates.ResultRebooted, Packages: []string{"libc6"}},
			{At: ago(20), Result: updates.ResultBlocked, Packages: []string{"libc6"}, Reason: "the restart did not help: libc6"},
		}, moduleOn, []string{"updates:reboot"}},
		// Held because the Basalith step did not complete or an
		// update is in progress: written by updates apply, alert beyond 24 h.
		{"restart postponed for 30 h", updatesState(now, func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: ago(30), Packages: []string{"libc6"}}
		}), []updates.Attempt{
			{At: ago(20), Version: "v1.4.3", Result: updates.ResultBlocked, Reason: "doctor failing"},
			{At: ago(20), Result: updates.ResultBlocked, Packages: []string{"libc6"}, Reason: "postponed: the Basalith update did not finish tonight"},
		}, moduleOn, []string{"updates:reboot"}},
		{"restart postponed for 10 h", updatesState(now, func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: ago(10), Packages: []string{"libc6"}}
		}), []updates.Attempt{
			{At: ago(5), Result: updates.ResultBlocked, Packages: []string{"libc6"}, Reason: "postponed: a Basalith update is running or interrupted"},
		}, moduleOn, nil},
		{"restart refused before the current request", updatesState(now, func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: ago(26), Packages: []string{"libc6"}}
		}), []updates.Attempt{
			{At: ago(60), Result: updates.ResultBlocked, Reason: "the restart did not help: libc6"},
		}, moduleOn, nil},
		{"restart no longer requested", updatesState(now, nil), []updates.Attempt{
			{At: ago(20), Result: updates.ResultBlocked, Reason: "the restart did not help: libc6"},
		}, moduleOn, nil},
		{"Ubuntu blocked", updatesState(now, func(s *updates.State) {
			s.Ubuntu = updates.UbuntuCheck{Status: updates.StatusAttention, Unattended: true, SecurityPending: 3, PendingSince: ago(72)}
		}), nil, moduleOn, []string{"updates:ubuntu"}},
		{"Ubuntu count failed: no alert", updatesState(now, func(s *updates.State) {
			s.Ubuntu = updates.UbuntuCheck{Status: updates.StatusError, Unattended: true}
		}), nil, moduleOn, nil},
		{"check failing for 4 days", updatesState(now, func(s *updates.State) {
			s.Basalith.Status, s.Basalith.Error = updates.StatusError, "unable to check: network"
			s.Basalith.LastSuccess, s.Basalith.FailingSince = ago(24*5), ago(24*4)
		}), nil, moduleOn, []string{"updates:check"}},
		{"check never succeeded, failing for 4 days", updatesState(now, func(s *updates.State) {
			s.Basalith.Status, s.Basalith.LastSuccess, s.Basalith.FailingSince = updates.StatusError, time.Time{}, ago(24*4)
		}), nil, moduleOn, []string{"updates:check"}},
		{"check failing for 4 days without a start date: nothing", updatesState(now, func(s *updates.State) {
			s.Basalith.Status, s.Basalith.LastSuccess = updates.StatusError, ago(24*4)
		}), nil, moduleOn, nil},
		{"check failing for 2 days", updatesState(now, func(s *updates.State) {
			s.Basalith.Status, s.Basalith.LastSuccess, s.Basalith.FailingSince = updates.StatusError, ago(24*5), ago(24*2)
		}), nil, moduleOn, nil},
		{"stale check (timer stopped)", updatesState(now, func(s *updates.State) { s.CheckedAt = ago(60) }), nil, moduleOn, []string{"updates:check"}},
		{"50 h check: not stale yet", updatesState(now, func(s *updates.State) { s.CheckedAt = ago(50) }), nil, moduleOn, nil},
		{"file missing: nothing", updates.State{}, nil, moduleOn, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := keys(updatesDetect(t, now, c.state, c.as, c.deps))
			assert.ElementsMatch(t, append([]string{}, c.want...), got)
		})
	}
}

// Automatic restart off: the detail says why the server waits; the
// title and the fix do not change.
func TestDetect_UpdatesRebootDetail(t *testing.T) {
	now := t0
	s := updatesState(now, func(s *updates.State) {
		s.Reboot = updates.RebootCheck{Required: true, Since: now.Add(-30 * time.Hour), Packages: []string{"libc6"}}
	})
	off := find(t, updatesDetect(t, now, s, nil, func(d *DetectDeps) { d.Modules[modules.Updates] = true }), "updates:reboot")
	assert.Equal(t, "Restart pending", off.Title)
	assert.Equal(t, "restart pending since "+install.FormatDate(s.Reboot.Since)+", requested by libc6; automatic restart is off", off.Detail)
	assert.Equal(t, "Restart the server when you can (sudo reboot).", off.Fix)

	refused := []updates.Attempt{{At: now.Add(-20 * time.Hour), Result: updates.ResultBlocked, Packages: []string{"libc6"}, Reason: "the restart did not help: libc6"}}
	on := find(t, updatesDetect(t, now, s, refused, func(d *DetectDeps) { d.Modules[modules.Updates] = true; d.AutoReboot = true }), "updates:reboot")
	assert.NotContains(t, on.Detail, "automatic restart is off")
}

func TestDetect_UpdatesTexts(t *testing.T) {
	now := t0
	d := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	ps := updatesDetect(t, now, securityState(now), []updates.Attempt{
		{At: d(5), Version: "v1.4.2", Result: updates.ResultFailed, Consumed: true, Reason: "rolled back: " + strings.Repeat("é", 1000)},
	}, nil)
	p := find(t, ps, "updates:security")
	assert.Equal(t, "Security update available", p.Title)
	assert.Equal(t, RemindEvery, p.Repeat)
	assert.Contains(t, p.Detail, "v1.4.2")
	assert.Contains(t, p.Fix, "sudo basalith upgrade")

	p = find(t, ps, "updates:failed:v1.4.2")
	assert.Equal(t, "Automatic update failed", p.Title)
	assert.Equal(t, "Run sudo basalith upgrade --version v1.4.2.", p.Fix)
	assert.Equal(t, RemindEvery, p.Repeat)
	assert.False(t, p.Event)
	assert.Less(t, len([]rune(p.Detail)), 400, "reason bounded")

	ps = updatesDetect(t, now, updatesState(now, func(s *updates.State) {
		s.Postgres = updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7", BehindSince: d(24 * 8)}
	}), nil, nil)
	p = find(t, ps, "updates:postgres")
	assert.Equal(t, "Postgres behind", p.Title)
	assert.Contains(t, p.Detail, "18.7")
	assert.Contains(t, p.Detail, "18.6")
	assert.Equal(t, RemindEvery, p.Repeat)
}

func TestDetect_UpdatesInstalled(t *testing.T) {
	now := t0
	at := now.Add(-5 * time.Hour)
	as := []updates.Attempt{{At: at, Version: "v1.4.2", Result: updates.ResultInstalled, Consumed: true, DowntimeSeconds: 5}}
	st := updatesState(now, func(s *updates.State) { s.Basalith.Installed, s.Basalith.Latest = "v1.4.2", "v1.4.2" })

	d := baseDeps(now)
	d.Updates = func() (updates.State, []updates.Attempt, error) { return st, as, nil }
	p := find(t, Detect(context.Background(), d), "updates:installed:v1.4.2")
	assert.True(t, p.Event)
	assert.Zero(t, p.Repeat)
	assert.Equal(t, "Security update installed", p.Title)
	assert.Contains(t, p.Detail, "v1.4.2")
	assert.Contains(t, p.Detail, "5 s")

	// Three checks in a row, the state does not change: a single message.
	var state State
	var sent int
	for i := 0; i < 3; i++ {
		d.Now = func() time.Time { return now.Add(time.Duration(i) * 5 * time.Minute) }
		var msgs []Message
		state, msgs = Plan(state, Detect(context.Background(), d), []string{"telegram"}, "srv", d.Now())
		state = Record(state, msgs, d.Now())
		sent += len(msgs)
	}
	assert.Equal(t, 1, sent)

	// A new version, a new key: never swallowed by the burst.
	as = append(as, updates.Attempt{At: now.Add(time.Hour), Version: "v1.4.3", Result: updates.ResultInstalled, Consumed: true})
	d.Now = func() time.Time { return now.Add(time.Hour) }
	_, msgs := Plan(state, Detect(context.Background(), d), []string{"telegram"}, "srv", d.Now())
	require.Len(t, msgs, 1)
	assert.Equal(t, "updates:installed:v1.4.3", msgs[0].Key)

	// An old installation is no longer reported.
	as = []updates.Attempt{{At: now.Add(-10 * 24 * time.Hour), Version: "v1.4.2", Result: updates.ResultInstalled}}
	assert.Empty(t, keys(Detect(context.Background(), d)))
}

func TestDetect_UpdatesBlocked(t *testing.T) {
	now := t0
	ago := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	blocked := func(h int, v, reason string) updates.Attempt {
		return updates.Attempt{At: ago(h), Version: v, Result: updates.ResultBlocked, Reason: reason}
	}
	moduleOn := func(d *DetectDeps) { d.Modules[modules.Updates] = true }

	p := find(t, updatesDetect(t, now, securityState(now), []updates.Attempt{blocked(5, "v1.4.2", "backup failed: disk full")}, moduleOn), "updates:blocked")
	assert.Equal(t, "Automatic update blocked", p.Title)
	assert.Contains(t, p.Detail, "backup failed: disk full")
	assert.Contains(t, p.Detail, "v1.4.2")
	assert.Equal(t, RemindEvery, p.Repeat)

	for name, c := range map[string]struct {
		state updates.State
		as    []updates.Attempt
	}{
		"most recent only": {securityState(now), []updates.Attempt{
			blocked(30, "v1.4.2", "old reason"), blocked(5, "v1.4.2", "new reason")}},
		"night without a block after: installed": {updatesState(now, nil), []updates.Attempt{
			blocked(30, "v1.4.2", "doctor"), {At: ago(5), Version: "v1.4.2", Result: updates.ResultInstalled}}},
		"nothing left to install":  {updatesState(now, nil), []updates.Attempt{blocked(5, "v1.4.2", "doctor")}},
		"not renewed for two days": {securityState(now), []updates.Attempt{blocked(60, "v1.4.2", "doctor")}},
		"restart refused: updates:reboot handles it": {updatesState(now, nil), []updates.Attempt{
			{At: ago(5), Result: updates.ResultBlocked, Reason: "restart failed: backup running"}}},
	} {
		ps := updatesDetect(t, now, c.state, c.as, moduleOn)
		if name == "most recent only" {
			require.Contains(t, keys(ps), "updates:blocked")
			assert.Contains(t, find(t, ps, "updates:blocked").Detail, "new reason")
			assert.NotContains(t, find(t, ps, "updates:blocked").Detail, "old reason")
			continue
		}
		assert.NotContains(t, keys(ps), "updates:blocked", name)
	}

	// Settings unreadable at launch of updates apply: blocked without a version.
	ps0 := updatesDetect(t, now, updatesState(now, nil), []updates.Attempt{blocked(5, "", "settings unreadable: BASALITH_UPDATES_TIME invalid")}, moduleOn)
	assert.Contains(t, keys(ps0), "updates:blocked")
	assert.NotContains(t, keys(ps0), "updates:reboot")

	// A failing check at night: blocked without a version.
	ps := updatesDetect(t, now, updatesState(now, nil), []updates.Attempt{blocked(5, "", "update check failed: network")}, moduleOn)
	assert.Contains(t, keys(ps), "updates:blocked")
}

// An update started from the console: someone was looking at the page. Its
// failure or refusal is not reported as an automatic one, and its success is
// not announced.
func TestDetect_UpdatesFromConsole(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	s := securityState(now)
	v := s.Basalith.Latest
	at := func(h int, version, result, source string) updates.Attempt {
		return updates.Attempt{At: now.Add(-time.Duration(h) * time.Hour), Version: version, Result: result, Reason: "why", Source: source}
	}
	const console = updates.SourceConsole
	for name, c := range map[string]struct {
		as   []updates.Attempt
		want []string
	}{
		"failed":                             {[]updates.Attempt{at(1, v, updates.ResultFailed, console)}, []string{}},
		"refused":                            {[]updates.Attempt{at(1, v, updates.ResultBlocked, console)}, []string{}},
		"night blocked, then console failed": {[]updates.Attempt{at(8, v, updates.ResultBlocked, ""), at(1, v, updates.ResultFailed, console)}, []string{"updates:blocked"}},
		"night blocked, then console did it": {[]updates.Attempt{at(8, v, updates.ResultBlocked, ""), at(1, v, updates.ResultInstalled, console)}, []string{}},
		"night failed, then console refused": {[]updates.Attempt{at(8, v, updates.ResultFailed, ""), at(1, v, updates.ResultBlocked, console)}, []string{"updates:security", "updates:failed:" + v}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.ElementsMatch(t, c.want, keys(updatesDetect(t, now, s, c.as, nil)))
		})
	}
	t.Run("installed", func(t *testing.T) {
		done := updatesState(now, nil)
		as := []updates.Attempt{at(1, done.Basalith.Installed, updates.ResultInstalled, console)}
		assert.Empty(t, keys(updatesDetect(t, now, done, as, nil)))
	})
}

func TestDetect_UpdatesUnreadable(t *testing.T) {
	now := t0
	boom := errors.New("unreadable")
	run := func(s updates.State, as []updates.Attempt) []string {
		d := baseDeps(now)
		d.Updates = func() (updates.State, []updates.Attempt, error) { return s, as, boom }
		return keys(Detect(context.Background(), d))
	}
	// File damaged before any check: doctor says so.
	assert.Empty(t, run(updates.State{}, nil))
	// Recent date of the damaged file: nothing.
	assert.Empty(t, run(updates.State{CheckedAt: now.Add(-3 * time.Hour)}, nil))
	// Old date (> 54 h): the check is stale.
	assert.Equal(t, []string{"updates:check"}, run(updates.State{CheckedAt: now.Add(-60 * time.Hour)}, nil))
	// No other finding on an unreadable file.
	st := securityState(now)
	st.Reboot = updates.RebootCheck{Required: true, Since: now.Add(-48 * time.Hour)}
	assert.Empty(t, run(st, nil))
}

func TestDetect_UpdatesNil(t *testing.T) {
	d := baseDeps(t0)
	assert.Empty(t, Detect(context.Background(), d))
}

// Unreadable history: no alert born from the history is emitted, and
// the entries already known are kept (neither "resolved" nor a new send).
func TestDetect_UpdatesAttemptsUnreadable(t *testing.T) {
	now := t0
	ok := baseDeps(now)
	st := updatesState(now, func(s *updates.State) { s.Basalith.Installed, s.Basalith.Latest = "v1.4.2", "v1.4.2" })
	as := []updates.Attempt{{At: now.Add(-time.Hour), Version: "v1.4.2", Result: updates.ResultInstalled, Consumed: true}}
	ok.Updates = func() (updates.State, []updates.Attempt, error) { return st, as, nil }

	var state State
	run := func(d DetectDeps, at time.Time) []Message {
		var msgs []Message
		state, msgs = Plan(state, Detect(context.Background(), d), []string{"telegram"}, "srv", at)
		state = Record(state, msgs, at)
		return msgs
	}
	require.Len(t, run(ok, now), 1)

	bad := ok
	bad.Updates = func() (updates.State, []updates.Attempt, error) {
		return st, nil, fmt.Errorf("%w: boom", ErrUpdatesAttempts)
	}
	for i := 1; i <= 5; i++ {
		assert.Empty(t, run(bad, now.Add(time.Duration(i)*5*time.Minute)), "reading %d", i)
	}
	assert.Contains(t, state.Entries, "updates:installed:v1.4.2")

	// Readable again: still a single send for this version.
	assert.Empty(t, run(ok, now.Add(time.Hour)))
}

// A known blocked night is not resolved while the history is unreadable.
func TestPlan_KeepsEntriesUnderPrefix(t *testing.T) {
	now := t0
	p := Problem{Key: "updates:blocked", Title: "x", Detail: "y", Fix: "z", Repeat: RemindEvery}
	state, msgs := Plan(State{}, []Problem{p}, []string{"telegram"}, "srv", now)
	state = Record(state, msgs, now)
	keep := Problem{Key: "updates:blocked", Keep: true}
	for i := 1; i <= 6; i++ {
		var m []Message
		state, m = Plan(state, []Problem{keep}, []string{"telegram"}, "srv", now.Add(time.Duration(i)*5*time.Minute))
		assert.Empty(t, m)
	}
	assert.Contains(t, state.Entries, "updates:blocked")
	assert.NotContains(t, state.Entries, keep.Key+"x")
}

// The "domain" note of IP mode (a non-blocking Failed result) never alerts.
func TestDetect_DomainNoteNeverAlerts(t *testing.T) {
	d := baseDeps(t0)
	d.Health = func(context.Context, []string) []hostcheck.Result {
		return []hostcheck.Result{{ID: "domain", Title: "Domain", Status: hostcheck.Failed,
			Detail: "none: connections are encrypted, but applications cannot verify this server"}}
	}
	assert.Empty(t, keys(Detect(context.Background(), d)))
}
