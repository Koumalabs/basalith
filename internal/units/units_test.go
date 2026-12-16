package units_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/units"
)

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	want, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got), name)
}

func TestUnits_Golden(t *testing.T) {
	golden(t, "basalith-console.service", units.ConsoleUnit())
	golden(t, "basalith-collector.service", units.CollectorUnit())
	s, tm := units.CertRenewUnits()
	golden(t, "basalith-cert-renew.service", s)
	golden(t, "basalith-cert-renew.timer", tm)
	s, tm = units.BackupUnits()
	golden(t, "basalith-backup.service", s)
	golden(t, "basalith-backup.timer", tm)
	golden(t, "basalith-pooler-log.service", units.PoolerLogUnit())
	s, tm = units.LogTrimUnits()
	golden(t, "basalith-log-trim.service", s)
	golden(t, "basalith-log-trim.timer", tm)
	s, tm = units.InventoryUnits()
	golden(t, "basalith-inventory.service", s)
	golden(t, "basalith-inventory.timer", tm)
}

// The server inventory: a root oneshot every minute, written with the core
// whatever the modules.
func TestWriteUnits_Inventory(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
	set := modules.Defaults()
	for _, n := range modules.All() {
		set[n] = false
	}
	require.NoError(t, units.WriteUnits(f, set, ""))
	svc, err := os.ReadFile(root + units.UnitDir + "/" + units.InventoryService)
	require.NoError(t, err)
	tm, err := os.ReadFile(root + units.UnitDir + "/" + units.InventoryTimer)
	require.NoError(t, err)
	for _, l := range []string{"Type=oneshot\n", "User=root\n", "ExecStart=/usr/local/bin/basalith inventory\n", "TimeoutStartSec=2min\n"} {
		assert.Contains(t, string(svc), l)
	}
	for _, l := range []string{"OnBootSec=1min\n", "OnUnitActiveSec=1min\n", "AccuracySec=10s\n", "WantedBy=timers.target\n"} {
		assert.Contains(t, string(tm), l)
	}
}

// Same hardening as basalith-log-trim.service, except what the
// doctor checks need: network (TLS handshake, DNS,
// Postgres), netlink (ss, nft), the capabilities of ss -p, nft and ufw, and
// CAP_CHOWN for the basalith group of the inventory. It writes only
// /var/lib/basalith (the inventory) and /run (iptables locks).
func TestInventoryUnits_Hardening(t *testing.T) {
	s, _ := units.InventoryUnits()
	u := string(s)
	for _, l := range []string{
		"NoNewPrivileges=yes\n", "PrivateTmp=yes\n", "PrivateDevices=yes\n",
		"ProtectSystem=strict\n", "ProtectHome=read-only\n",
		"ReadWritePaths=/var/lib/basalith /run\n",
		"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK\n",
		"SystemCallFilter=@system-service\n", "LockPersonality=yes\n", "MemoryDenyWriteExecute=yes\n",
		"CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_SYS_PTRACE CAP_NET_ADMIN CAP_NET_RAW\n",
	} {
		assert.Contains(t, u, l)
	}
	assert.NotContains(t, u, "PrivateNetwork")
	assert.Contains(t, units.InventoryPath, "/var/lib/basalith/")
}

func TestNames_IncludesInventory(t *testing.T) {
	assert.Contains(t, units.Names(), units.InventoryService)
	assert.Contains(t, units.Names(), units.InventoryTimer)
	_, ok := moduleOfForTest(units.InventoryTimer)
	assert.False(t, ok, "the inventory is core")
}

func moduleOfForTest(unit string) (modules.Name, bool) {
	for _, n := range modules.All() {
		for _, u := range units.ModuleUnits(n) {
			if u == unit {
				return n, true
			}
		}
	}
	return "", false
}

// The time displayed by the console is that of the timer.
func TestBackupOnCalendarTime(t *testing.T) {
	assert.Equal(t, "03:00", units.BackupOnCalendarTime)
	_, tm := units.BackupUnits()
	assert.Contains(t, string(tm), "OnCalendar=*-*-* "+units.BackupOnCalendarTime+":00\n")
}

func TestLogTrimUnits(t *testing.T) {
	s, tm := units.LogTrimUnits()
	assert.Equal(t, "basalith-log-trim.service", units.LogTrimService)
	assert.Equal(t, "basalith-log-trim.timer", units.LogTrimTimer)
	assert.Contains(t, string(s), "ExecStart=/usr/local/bin/basalith logs trim\n")
	assert.Contains(t, string(s), "User=root\n")
	assert.Contains(t, string(tm), "OnUnitActiveSec=10min")
	assert.Contains(t, units.Names(), units.LogTrimService)
	assert.Contains(t, units.Names(), units.LogTrimTimer)
}

func TestPoolerLogUnit(t *testing.T) {
	u := string(units.PoolerLogUnit())
	assert.Equal(t, "basalith-pooler-log.service", units.PoolerLogService)
	for _, l := range []string{
		"User=basalith-logs",
		"SupplementaryGroups=systemd-journal",
		"ExecStart=/usr/bin/journalctl --follow --output=cat --cursor-file=/var/lib/basalith-pooler-log/pooler.cursor CONTAINER_NAME=basalith-pgbouncer",
		"StandardOutput=append:/var/lib/basalith/logs/pgbouncer.log",
		"Restart=always",
		"RestartSec=5",
		"NoNewPrivileges=yes",
		"ProtectSystem=strict",
		"ProtectHome=yes",
		"PrivateTmp=yes",
		"PrivateDevices=yes",
		"StateDirectory=basalith-pooler-log",
		"UMask=0027",
		"RestrictAddressFamilies=AF_UNIX",
		"SystemCallFilter=@system-service",
		"LockPersonality=yes",
		"MemoryDenyWriteExecute=yes",
		"PrivateNetwork=yes",
		"CapabilityBoundingSet=\n",
		"After=docker.service",
		"Wants=docker.service",
		"WantedBy=multi-user.target",
	} {
		assert.Contains(t, u, l)
	}
}

// Copy file missing or unreadable: without a limit, systemd restarts
// journalctl every 5 s forever (209/STDOUT, measured in task 9). At
// most 5 starts in 300 s, then the unit stays failed (visible through doctor).
// These settings only apply in [Unit].
func TestPoolerLogUnit_StartLimit(t *testing.T) {
	unit, _, ok := strings.Cut(string(units.PoolerLogUnit()), "[Service]")
	require.True(t, ok)
	assert.Contains(t, unit, "\nStartLimitIntervalSec=300\n")
	assert.Contains(t, unit, "\nStartLimitBurst=5\n")
}

func TestPoolerLogUnit_NoWritableLogsDir(t *testing.T) {
	assert.NotContains(t, string(units.PoolerLogUnit()), "ReadWritePaths")
}

func TestConsoleUnit_LogsPath(t *testing.T) {
	u := string(units.ConsoleUnit())
	assert.Contains(t, u, "ReadWritePaths=/etc/basalith/pgbouncer/aliases /var/lib/basalith/backups /var/lib/basalith/logs -/run/basalith/alerts\n")
	assert.Contains(t, u, "\nCapabilityBoundingSet=\n")
	assert.NotContains(t, u, "SupplementaryGroups")
}

func TestCollectorUnit(t *testing.T) {
	u := string(units.CollectorUnit())
	assert.Equal(t, "basalith-collector.service", units.CollectorService)
	for _, l := range []string{
		"User=basalith\n",
		"ExecStart=/usr/local/bin/basalith collect\n",
		"ReadWritePaths=/var/lib/basalith/logs\n",
		"StartLimitIntervalSec=300\n",
		"StartLimitBurst=5\n",
		"Restart=on-failure\n",
		"RestartSec=5\n",
	} {
		assert.Contains(t, u, l)
	}
	assert.NotContains(t, u, "ListenStream")
	assert.NotContains(t, u, "Socket")
	assert.Contains(t, units.Names(), units.CollectorService)
}

func TestCollectorUnit_NotRoot(t *testing.T) {
	u := string(units.CollectorUnit())
	assert.Contains(t, u, "User=basalith\n")
	assert.Contains(t, u, "\nCapabilityBoundingSet=\n")
	assert.NotContains(t, u, "CAP_")
	assert.NotContains(t, u, "User=root")
}

func TestWriteUnits(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(root+"/etc/systemd/system", 0o755))
	require.NoError(t, units.WriteUnits(f, modules.Defaults(), ""))
	for _, n := range []string{"basalith-console.service", "basalith-cert-renew.service", "basalith-cert-renew.timer", "basalith-backup.service", "basalith-backup.timer", "basalith-pooler-log.service", "basalith-collector.service"} {
		st, err := os.Stat(root + "/etc/systemd/system/" + n)
		require.NoError(t, err, n)
		assert.Equal(t, os.FileMode(0o644), st.Mode().Perm(), n)
	}
}

func TestWriteUnits_OnlyActiveModules(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
	set := modules.Defaults()
	set[modules.Console] = false
	set[modules.Backups] = false
	require.NoError(t, units.WriteUnits(f, set, ""))
	for _, n := range []string{units.ConsoleService, units.BackupService, units.BackupTimer} {
		_, err := os.Stat(root + units.UnitDir + "/" + n)
		assert.True(t, os.IsNotExist(err), n)
	}
	for _, n := range []string{units.CollectorService, units.PoolerLogService, units.LogTrimService, units.LogTrimTimer, units.CertRenewService, units.CertRenewTimer} {
		_, err := os.Stat(root + units.UnitDir + "/" + n)
		assert.NoError(t, err, n)
	}

	// Without a certificate: no renewal unit (step 3 removes them).
	root = t.TempDir()
	f = system.Files{Root: root}
	require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
	set = modules.Defaults()
	set[modules.Certificate] = false
	set[modules.Firewall] = false
	require.NoError(t, units.WriteUnits(f, set, ""))
	for _, n := range []string{units.CertRenewService, units.CertRenewTimer, "basalith-firewall.service"} {
		_, err := os.Stat(root + units.UnitDir + "/" + n)
		assert.True(t, os.IsNotExist(err), n)
	}
	_, err := os.Stat(root + units.UnitDir + "/" + units.ConsoleService)
	assert.NoError(t, err)
}

func TestModuleUnits(t *testing.T) {
	assert.Equal(t, []string{units.CertRenewService, units.CertRenewTimer}, units.ModuleUnits(modules.Certificate))
	assert.Equal(t, []string{units.BackupService, units.BackupTimer}, units.ModuleUnits(modules.Backups))
	assert.Equal(t, []string{units.ConsoleService}, units.ModuleUnits(modules.Console))
	assert.Equal(t, []string{"basalith-firewall.service", "basalith-firewall-nftables.service",
		"basalith-firewall-ssh.path", "basalith-firewall-ssh.service"}, units.ModuleUnits(modules.Firewall))
	for _, u := range units.ModuleUnits(modules.Firewall) {
		assert.Contains(t, units.Names(), u)
	}
	assert.Empty(t, units.ModuleUnits(modules.Protection))
}

func TestModuleUnits_Alerts(t *testing.T) {
	assert.Equal(t, "basalith-alerts.service", units.AlertsService)
	assert.Equal(t, "basalith-alerts.timer", units.AlertsTimer)
	assert.Equal(t, []string{units.AlertsService, units.AlertsTimer}, units.ModuleUnits(modules.Alerts))
}

func TestAlertsUnits(t *testing.T) {
	s, tm := units.AlertsUnits()
	golden(t, "basalith-alerts.service", s)
	golden(t, "basalith-alerts.timer", tm)
	assert.Contains(t, string(s), "Type=oneshot\n")
	assert.Contains(t, string(s), "User=root\n")
	assert.Contains(t, string(tm), "OnUnitActiveSec=5min\n")

	// Written only with the module.
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
	require.NoError(t, units.WriteUnits(f, modules.Defaults(), ""))
	for _, n := range []string{units.AlertsService, units.AlertsTimer} {
		_, err := os.Stat(root + units.UnitDir + "/" + n)
		assert.True(t, os.IsNotExist(err), n)
	}
	set := modules.Defaults()
	set[modules.Alerts] = true
	require.NoError(t, units.WriteUnits(f, set, ""))
	for _, n := range []string{units.AlertsService, units.AlertsTimer} {
		got, err := os.ReadFile(root + units.UnitDir + "/" + n)
		require.NoError(t, err, n)
		golden(t, n, got)
	}
}

func TestNames_IncludesAlertsUnits(t *testing.T) {
	assert.Contains(t, units.Names(), units.AlertsService)
	assert.Contains(t, units.Names(), units.AlertsTimer)
}

func TestEnableNow(t *testing.T) {
	f := systemtest.New(t).
		On("systemctl daemon-reload", system.Result{}, nil).
		On("systemctl reset-failed", system.Result{}, nil).
		On("systemctl enable --now", system.Result{}, nil)
	require.NoError(t, units.EnableNow(context.Background(), f, "basalith-console.service", "basalith-backup.timer"))
	assert.Equal(t, []string{
		"systemctl daemon-reload",
		"systemctl reset-failed basalith-console.service basalith-backup.timer",
		"systemctl enable --now basalith-console.service basalith-backup.timer",
	}, f.Lines())
}

// A unit in "start-limit-hit" (restarted 5 times in 5 min, VM: two
// updates and their rollbacks) refuses "enable --now" and
// "restart" as long as its counter is not reset. A
// reset-failed failure (unit still unknown to systemd) stops nothing.
func TestEnableNow_ResetFailedIgnored(t *testing.T) {
	f := systemtest.New(t).
		On("systemctl daemon-reload", system.Result{}, nil).
		On("systemctl reset-failed", system.Result{}, &system.ExitError{Code: 1, Stderr: "not loaded"}).
		On("systemctl enable --now", system.Result{}, nil)
	require.NoError(t, units.EnableNow(context.Background(), f, "basalith-pooler-log.service"))
	assert.Equal(t, "systemctl enable --now basalith-pooler-log.service", f.Lines()[2])
}

func TestEnableNow_Failure(t *testing.T) {
	f := systemtest.New(t).
		On("systemctl daemon-reload", system.Result{}, nil).
		On("systemctl reset-failed", system.Result{}, nil).
		On("systemctl enable --now", system.Result{}, &system.ExitError{Code: 1, Stderr: "boom"})
	err := units.EnableNow(context.Background(), f, "basalith-console.service")
	var ue *units.Error
	require.True(t, errors.As(err, &ue))
	assert.Contains(t, ue.Fix, "journalctl -u basalith-console.service")
}

func TestEnableNow_NoUnits(t *testing.T) {
	require.Error(t, units.EnableNow(context.Background(), systemtest.New(t)))
}

func ok(s string) system.Result { return system.Result{Stdout: []byte(s)} }

func TestEnsureUsers_Idempotent(t *testing.T) {
	// The Fake answers by prefix and the last rule wins: shortest first.
	f := systemtest.New(t).
		On("getent passwd 999", ok("basalith-postgres:x:999:985::/nonexistent:/usr/sbin/nologin\n"), nil).
		On("id -u basalith", ok("997\n"), nil).
		On("id -u basalith-pgbouncer", ok("998\n"), nil).
		On("id -u basalith-logs", ok("995\n"), nil).
		On("getent group basalith", ok("basalith:x:997:\n"), nil).
		On("getent group basalith-pgbouncer", ok("basalith-pgbouncer:x:996:\n"), nil).
		On("id -u basalith-postgres", ok("999\n"), nil).
		On("id -g basalith-postgres", ok("985\n"), nil)
	b, p, g, pu, pg, err := units.EnsureUsers(context.Background(), f)
	require.NoError(t, err)
	assert.Equal(t, [5]int{997, 998, 996, 999, 985}, [5]int{b, p, g, pu, pg})
	for _, l := range f.Lines() {
		assert.NotContains(t, l, "useradd")
		assert.NotContains(t, l, "groupadd")
	}
}

func TestUnits_RootServicesKeepDockerConfigReadable(t *testing.T) {
	s, _ := units.CertRenewUnits()
	b, _ := units.BackupUnits()
	for _, u := range [][]byte{s, b} {
		assert.NotContains(t, string(u), "ProtectHome")
		assert.NotContains(t, string(u), "ProtectSystem")
	}
}

func TestEnsureUsers_Creates(t *testing.T) {
	missing := &system.ExitError{Code: 1}
	created := map[string]bool{}
	r := funcRunner(func(c system.Cmd) (system.Result, error) {
		line := c.Name + " " + join(c.Args)
		switch line {
		case "id -u basalith-postgres":
			return ok("999\n"), nil
		case "id -g basalith-postgres":
			return ok("985\n"), nil
		case "id -u basalith":
			if !created["basalith"] {
				return system.Result{}, missing
			}
			return ok("990\n"), nil
		case "id -u basalith-pgbouncer":
			if !created["basalith-pgbouncer"] {
				return system.Result{}, missing
			}
			return ok("991\n"), nil
		case "id -u basalith-logs":
			if !created["basalith-logs"] {
				return system.Result{}, missing
			}
			return ok("992\n"), nil
		case "id -u basalith-valkey":
			if !created["basalith-valkey"] {
				return system.Result{}, missing
			}
			return ok("993\n"), nil
		case "getent group basalith":
			return ok("basalith:x:990:\n"), nil
		case "getent group basalith-pgbouncer":
			return ok("basalith-pgbouncer:x:991:\n"), nil
		}
		for _, n := range []string{"basalith", "basalith-pgbouncer", "basalith-logs", "basalith-valkey"} {
			if line == "useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin "+n {
				created[n] = true
				return system.Result{}, nil
			}
		}
		t.Errorf("unexpected command: %s", line)
		return system.Result{}, errors.New("x")
	})
	b, p, g, _, _, err := units.EnsureUsers(context.Background(), r)
	require.NoError(t, err)
	assert.Equal(t, [3]int{990, 991, 991}, [3]int{b, p, g})
	assert.True(t, created["basalith"] && created["basalith-pgbouncer"] && created["basalith-logs"])
}

func TestEnsureUsers_NeverDockerGroup(t *testing.T) {
	r := funcRunner(func(c system.Cmd) (system.Result, error) {
		for _, a := range c.Args {
			assert.NotContains(t, a, "docker")
		}
		if c.Name == "getent" && c.Args[0] == "passwd" {
			return ok("basalith-postgres:x:999:985::/nonexistent:/usr/sbin/nologin\n"), nil
		}
		if c.Name == "getent" {
			return ok(c.Args[1] + ":x:5:\n"), nil
		}
		return ok("5\n"), nil
	})
	_, _, _, _, _, err := units.EnsureUsers(context.Background(), r)
	require.NoError(t, err)
}

func TestRestart(t *testing.T) {
	f := systemtest.New(t).
		On("systemctl reset-failed", system.Result{}, &system.ExitError{Code: 1, Stderr: "ignored"}).
		On("systemctl restart", system.Result{}, nil)
	require.NoError(t, units.Restart(context.Background(), f, "basalith-console.service", "basalith-pooler-log.service"))
	assert.Equal(t, []string{
		"systemctl reset-failed basalith-console.service",
		"systemctl restart basalith-console.service",
		"systemctl reset-failed basalith-pooler-log.service",
		"systemctl restart basalith-pooler-log.service",
	}, f.Lines())
}

func TestRestart_FailureStops(t *testing.T) {
	f := systemtest.New(t).
		On("systemctl reset-failed", system.Result{}, nil).
		On("systemctl restart", system.Result{}, &system.ExitError{Code: 1, Stderr: "boom"})
	err := units.Restart(context.Background(), f, "basalith-console.service", "basalith-pooler-log.service")
	var ue *units.Error
	require.True(t, errors.As(err, &ue))
	assert.Contains(t, ue.Cause, "basalith-console.service")
	assert.Len(t, f.Lines(), 2)
	require.Error(t, units.Restart(context.Background(), systemtest.New(t)))
}

func TestDaemonReload(t *testing.T) {
	f := systemtest.New(t).On("systemctl daemon-reload", system.Result{}, nil)
	require.NoError(t, units.DaemonReload(context.Background(), f))
	assert.Equal(t, []string{"systemctl daemon-reload"}, f.Lines())
}

func TestUnitsRemove_Idempotent(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	ctx := context.Background()
	require.NoError(t, os.MkdirAll(root+"/etc/systemd/system", 0o755))
	require.NoError(t, units.WriteUnits(f, modules.Defaults(), ""))
	// The firewall units are written by firewall.Apply.
	for _, n := range firewall.UnitNames() {
		require.NoError(t, f.Write(units.UnitDir+"/"+n, []byte("x"), 0o644, "", ""))
	}

	fk := systemtest.New(t).On("systemctl", system.Result{}, nil)
	require.NoError(t, units.Remove(ctx, fk, f))
	lines := fk.Lines()
	assert.Contains(t, lines, "systemctl disable --now basalith-console.service")
	assert.Contains(t, lines, "systemctl disable --now basalith-firewall.service")
	// A failed unit would stay listed "not-found failed" until the
	// reboot: reset-failed after the reread, like Restart.
	require.GreaterOrEqual(t, len(lines), 2)
	assert.Equal(t, "systemctl daemon-reload", lines[len(lines)-2])
	// The alerts units have no file yet: Remove ignores them.
	var written []string
	for _, n := range units.Names() {
		if n != units.AlertsService && n != units.AlertsTimer {
			written = append(written, n)
		}
	}
	assert.Equal(t, "systemctl reset-failed "+strings.Join(written, " "), lines[len(lines)-1])
	for _, n := range units.Names() {
		_, err := os.Stat(root + units.UnitDir + "/" + n)
		assert.True(t, os.IsNotExist(err), n)
	}

	// Second time: no unit, systemctl is not called at all.
	fk = systemtest.New(t)
	require.NoError(t, units.Remove(ctx, fk, f))
	assert.Empty(t, fk.Lines())

	// A unit unknown to systemd (disable fails) does not prevent deleting the file.
	require.NoError(t, units.WriteUnits(f, modules.Defaults(), ""))
	fk = systemtest.New(t).On("systemctl disable", system.Result{}, &system.ExitError{Code: 1, Stderr: "not loaded"}).
		On("systemctl daemon-reload", system.Result{}, nil).
		On("systemctl reset-failed", system.Result{}, &system.ExitError{Code: 1, Stderr: "not loaded"})
	require.NoError(t, units.Remove(ctx, fk, f))
	_, err := os.Stat(root + units.UnitDir + "/" + units.ConsoleService)
	assert.True(t, os.IsNotExist(err))
}

func TestUnitsRemoveUsers(t *testing.T) {
	ctx := context.Background()
	// basalith and basalith-logs exist; the other accounts do not.
	var seen []string
	present := map[string]bool{"basalith": true, "basalith-logs": true}
	fr := funcRunner(func(c system.Cmd) (system.Result, error) {
		seen = append(seen, c.Name+" "+join(c.Args))
		if c.Name == "id" && !present[c.Args[1]] {
			return system.Result{}, &system.ExitError{Code: 1, Stderr: "no such user"}
		}
		return system.Result{}, nil
	})
	require.NoError(t, units.RemoveUsers(ctx, fr))
	var del []string
	for _, l := range seen {
		if strings.HasPrefix(l, "userdel") {
			del = append(del, l)
		}
	}
	assert.Equal(t, []string{"userdel basalith", "userdel basalith-logs"}, del)
	for _, l := range del {
		assert.NotContains(t, l, "-r")
	}

	// No account: no deletion, no error.
	fk := systemtest.New(t).On("id -u", system.Result{}, &system.ExitError{Code: 1})
	require.NoError(t, units.RemoveUsers(ctx, fk))
	for _, l := range fk.Lines() {
		assert.NotContains(t, l, "userdel")
	}

	// A userdel error does not prevent the next ones and is reported.
	fk = systemtest.New(t).On("id -u", system.Result{}, nil).
		On("userdel", system.Result{}, &system.ExitError{Code: 8, Stderr: "user is currently used by process"})
	err := units.RemoveUsers(ctx, fk)
	require.Error(t, err)
	n := 0
	for _, l := range fk.Lines() {
		if strings.HasPrefix(l, "userdel") {
			n++
		}
	}
	assert.Equal(t, len(units.Accounts()), n)
}

func TestUnitsRemoveUsers_KeepAndLock(t *testing.T) {
	ctx := context.Background()
	var seen []string
	fr := funcRunner(func(c system.Cmd) (system.Result, error) {
		seen = append(seen, c.Name+" "+join(c.Args))
		switch {
		case c.Name == "id" && c.Args[0] == "-u":
			return system.Result{Stdout: []byte("999\n")}, nil
		case c.Name == "id" && c.Args[0] == "-g":
			return system.Result{Stdout: []byte("998\n")}, nil
		}
		return system.Result{}, nil
	})
	assert.Equal(t, []string{"basalith-postgres", "basalith", "basalith-valkey"}, units.KeptAccounts())

	require.NoError(t, units.RemoveUsers(ctx, fr, units.KeptAccounts()...))
	assert.Equal(t, []string{"userdel basalith-pgbouncer", "userdel basalith-logs"}, filter(seen, "userdel"))

	seen = nil
	locked, err := units.LockUsers(ctx, fr, units.KeptAccounts()...)
	require.NoError(t, err)
	assert.Equal(t, []string{"basalith-postgres (uid 999, gid 998)", "basalith (uid 999, gid 998)", "basalith-valkey (uid 999, gid 998)"}, locked)
	assert.Equal(t, []string{"usermod -L -s /usr/sbin/nologin basalith-postgres", "usermod -L -s /usr/sbin/nologin basalith",
		"usermod -L -s /usr/sbin/nologin basalith-valkey"}, filter(seen, "usermod"))

	// Missing account: ignored.
	absent := funcRunner(func(c system.Cmd) (system.Result, error) {
		return system.Result{}, &system.ExitError{Code: 1}
	})
	locked, err = units.LockUsers(ctx, absent, "basalith")
	require.NoError(t, err)
	assert.Empty(t, locked)
}

func filter(lines []string, prefix string) []string {
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return out
}

// M9: no filter in the copier (--grep would require PCRE2 and the pattern
// could be bypassed by a base name or a client user name); the
// admin account lines are discarded at read time, on the validated
// fields (TestReadPoolerLog_AdminLines).
func TestPoolerLogUnit_NoJournalFilter(t *testing.T) {
	assert.NotContains(t, string(units.PoolerLogUnit()), "--grep")
}

func TestRemoveUnits_Named(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	ctx := context.Background()
	require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
	require.NoError(t, units.WriteUnits(f, modules.Defaults(), ""))

	fk := systemtest.New(t).On("systemctl", system.Result{}, nil)
	require.NoError(t, units.RemoveUnits(ctx, fk, f, units.CertRenewService, units.CertRenewTimer))
	assert.Equal(t, []string{
		"systemctl disable --now basalith-cert-renew.service",
		"systemctl disable --now basalith-cert-renew.timer",
		"systemctl daemon-reload",
		"systemctl reset-failed basalith-cert-renew.service basalith-cert-renew.timer",
	}, fk.Lines())
	for _, n := range units.Names() {
		_, err := os.Stat(root + units.UnitDir + "/" + n)
		switch n {
		case units.CertRenewService, units.CertRenewTimer:
			assert.True(t, os.IsNotExist(err), n)
		case units.AlertsService, units.AlertsTimer:
		default:
			if slices.Contains(firewall.UnitNames(), n) {
				continue // written by firewall.Apply, not WriteUnits
			}
			assert.NoError(t, err, "%s is not named: it stays", n)
		}
	}

	// Already removed: systemctl is not called.
	fk = systemtest.New(t)
	require.NoError(t, units.RemoveUnits(ctx, fk, f, units.CertRenewService, units.CertRenewTimer))
	assert.Empty(t, fk.Lines())
}

// The daily update check: core, written whatever the
// modules, root oneshot with the network (Basalith versions,
// postgresql.org), which writes only to /var/lib/basalith.
func TestUpdatesUnits(t *testing.T) {
	assert.Equal(t, "basalith-updates-check.service", units.UpdatesCheckService)
	assert.Equal(t, "basalith-updates-check.timer", units.UpdatesCheckTimer)
	s, tm := units.UpdatesVerifUnits()
	golden(t, "basalith-updates-check.service", s)
	golden(t, "basalith-updates-check.timer", tm)
	u := string(s)
	for _, l := range []string{
		"Type=oneshot\n", "User=root\n", "ExecStart=/usr/local/bin/basalith updates check\n", "TimeoutStartSec=15min\n",
		"After=network-online.target\n", "Wants=network-online.target\n",
		"NoNewPrivileges=yes\n", "PrivateTmp=yes\n", "PrivateDevices=yes\n",
		"ProtectSystem=strict\n", "ReadWritePaths=/var/lib/basalith\n",
		"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6\n",
		"SystemCallFilter=@system-service\n", "LockPersonality=yes\n", "MemoryDenyWriteExecute=yes\n",
	} {
		assert.Contains(t, u, l)
	}
	assert.NotContains(t, u, "PrivateNetwork")
	for _, l := range []string{"OnCalendar=daily\n", "RandomizedDelaySec=6h\n", "OnBootSec=15min\n", "Persistent=true\n", "WantedBy=timers.target\n"} {
		assert.Contains(t, string(tm), l)
	}

	_, ok := moduleOfForTest(units.UpdatesCheckTimer)
	assert.False(t, ok, "the check is core")
	assert.Contains(t, units.Names(), units.UpdatesCheckService)
	assert.Contains(t, units.Names(), units.UpdatesCheckTimer)
	assert.Equal(t, "Update check", units.Label(units.UpdatesCheckService))
	assert.Equal(t, "Update check", units.Label(units.UpdatesCheckTimer))

	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
	set := modules.Defaults()
	for _, n := range modules.All() {
		set[n] = false
	}
	require.NoError(t, units.WriteUnits(f, set, ""))
	for _, n := range []string{units.UpdatesCheckService, units.UpdatesCheckTimer} {
		got, err := os.ReadFile(root + units.UnitDir + "/" + n)
		require.NoError(t, err, n)
		golden(t, n, got)
	}
}

// The timer for applying security updates: at the slot,
// without catch-up (Persistent=false, a server off at 4 am installs nothing
// in the middle of the day) nor random delay; the service runs "upgrade",
// so only rootHardening.
func TestUpdatesAutoUnits(t *testing.T) {
	assert.Equal(t, "basalith-updates-auto.service", units.UpdatesAutoService)
	assert.Equal(t, "basalith-updates-auto.timer", units.UpdatesAutoTimer)
	s, tm := units.UpdatesAutoUnits("04:00")
	golden(t, "basalith-updates-auto.service", s)
	golden(t, "basalith-updates-auto.timer", tm)
	_, tm = units.UpdatesAutoUnits("23:15")
	assert.Contains(t, string(tm), "OnCalendar=*-*-* 23:15:00\n")
	assert.Contains(t, string(tm), "Persistent=false\n")
	assert.NotContains(t, string(tm), "RandomizedDelaySec")
	assert.Equal(t, "Automatic security updates", units.Label(units.UpdatesAutoService))
	assert.Equal(t, "Automatic security updates", units.Label(units.UpdatesAutoTimer))
	assert.Contains(t, units.Names(), units.UpdatesAutoService)
	assert.Contains(t, units.Names(), units.UpdatesAutoTimer)
}

func TestModuleUnits_UpdatesAuto(t *testing.T) {
	assert.Equal(t, []string{units.UpdatesAutoService, units.UpdatesAutoTimer}, units.ModuleUnits(modules.Updates))
	n, ok := moduleOfForTest(units.UpdatesAutoTimer)
	assert.True(t, ok)
	assert.Equal(t, modules.Updates, n)

	// Module off: neither written nor present.
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
	set := modules.Defaults()
	set[modules.Updates] = false
	require.NoError(t, units.WriteUnits(f, set, "04:00"))
	for _, n := range []string{units.UpdatesAutoService, units.UpdatesAutoTimer} {
		_, err := os.Stat(root + units.UnitDir + "/" + n)
		assert.True(t, os.IsNotExist(err), n)
	}

	// Module on: the timer carries the slot; empty, the default one.
	require.NoError(t, units.WriteUnits(f, modules.Defaults(), "05:30"))
	got, err := os.ReadFile(root + units.UnitDir + "/" + units.UpdatesAutoTimer)
	require.NoError(t, err)
	assert.Contains(t, string(got), "OnCalendar=*-*-* 05:30:00\n")
	require.NoError(t, units.WriteUnits(f, modules.Defaults(), ""))
	got, err = os.ReadFile(root + units.UnitDir + "/" + units.UpdatesAutoTimer)
	require.NoError(t, err)
	golden(t, units.UpdatesAutoTimer, got)
	got, err = os.ReadFile(root + units.UnitDir + "/" + units.UpdatesAutoService)
	require.NoError(t, err)
	golden(t, units.UpdatesAutoService, got)
}

// basalith-updates-auto.service runs "updates apply", so the update
// and its rollback: removing it must never stop it (it would
// kill itself). Its timer is stopped, its files removed.
func TestRemoveUnits_NeverStopsUpdatesAutoService(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	ctx := context.Background()
	require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
	require.NoError(t, units.WriteUnits(f, modules.Defaults(), "04:00"))

	fk := systemtest.New(t).On("systemctl", system.Result{}, nil)
	require.NoError(t, units.RemoveUnits(ctx, fk, f, units.UpdatesAutoService, units.UpdatesAutoTimer))
	assert.Equal(t, []string{
		"systemctl disable basalith-updates-auto.service",
		"systemctl disable --now basalith-updates-auto.timer",
		"systemctl daemon-reload",
		"systemctl reset-failed basalith-updates-auto.service basalith-updates-auto.timer",
	}, fk.Lines())
	for _, n := range []string{units.UpdatesAutoService, units.UpdatesAutoTimer} {
		_, err := os.Stat(root + units.UnitDir + "/" + n)
		assert.True(t, os.IsNotExist(err), n)
	}
}

// The console and the collector reach Valkey through its socket, optional
// at startup: the folder exists only once tmpfiles made it, and the cache
// module may be off.
func TestUnits_ValkeySocketWritable(t *testing.T) {
	for name, u := range map[string][]byte{"console": units.ConsoleUnit(), "collector": units.CollectorUnit()} {
		assert.Contains(t, string(u), "\nReadWritePaths=-/run/basalith/valkey\n", name)
		assert.Contains(t, string(u), "AF_UNIX", name)
	}
}

// The console takes the lock of the cache accesses (a file it opens for
// writing); the pending-delete folder is gone.
func TestConsoleUnit_CacheLockWritable(t *testing.T) {
	assert.Contains(t, string(units.ConsoleUnit()), "\nReadWritePaths=-/var/lib/basalith/cache.lock\n")
	assert.NotContains(t, string(units.ConsoleUnit()), "cache-pending-delete")
	assert.NotContains(t, string(units.CollectorUnit()), "cache.lock")
}

func TestLabel_Valkey(t *testing.T) {
	assert.Equal(t, "Cache (Valkey)", units.Label("basalith-valkey"))
}
