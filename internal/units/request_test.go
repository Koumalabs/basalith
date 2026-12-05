package units_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/units"
)

// The .path unit watches the folder of ready requests through
// DirectoryNotEmpty (judged again at the end of each pass: a request that arrived
// just after the last read is not lost, unlike with
// PathChanged); the console's temporary files are in the parent
// folder, not watched. The folders come from tmpfiles, never from the unit.
func TestAlertsRequestUnits_Path(t *testing.T) {
	assert.Equal(t, "basalith-alerts-request.path", units.AlertsRequestPath)
	assert.Equal(t, "basalith-alerts-request.service", units.AlertsRequestService)
	p, _ := units.AlertsRequestUnits()
	golden(t, units.AlertsRequestPath, p)
	u := string(p)
	for _, l := range []string{
		"DirectoryNotEmpty=/run/basalith/alerts/requests\n",
		"Unit=basalith-alerts-request.service\n",
		"MakeDirectory=no\n",
		"After=systemd-tmpfiles-setup.service\n",
		"WantedBy=paths.target\n",
	} {
		assert.Contains(t, u, l)
	}
	assert.Equal(t, alerts.SpoolDir, units.AlertsSpoolDir)
	assert.Equal(t, alerts.TempDir, units.AlertsDropDir)
	assert.Equal(t, alerts.TempDir, filepath.Dir(alerts.SpoolDir), "same file system: atomic rename")
	assert.NotContains(t, u, "PathChanged")
	assert.NotContains(t, u, "PathExists")
}

// The service does what "alerts configure|remove|test" and
// "module enable|disable alerts" do (replay of step 7): it writes
// exactly these folders, and nothing else is opened for writing.
//   - /var/lib/basalith: result, shared lock, install-state.json,
//     updates-notice ;
//   - /run/basalith/alerts: the requests (under requests/), deleted
//     once read, and the abandoned temporary files;
//   - /etc/basalith: alerts.conf, basalith.conf, modules.json;
//   - /etc/systemd/system: WriteUnits and RemoveUnits of step 7;
//   - /var/log/basalith: install.log of the module change.
func TestAlertsRequestUnits_Service(t *testing.T) {
	_, s := units.AlertsRequestUnits()
	golden(t, units.AlertsRequestService, s)
	u := string(s)
	for _, l := range []string{
		"Type=oneshot\n", "User=root\n", "ExecStart=/usr/local/bin/basalith alerts request\n",
		"After=network-online.target\n", "Wants=network-online.target\n",
		"StartLimitIntervalSec=60\n", "StartLimitBurst=30\n", "TimeoutStartSec=5min\n",
		"NoNewPrivileges=yes\n", "PrivateTmp=yes\n", "PrivateDevices=yes\n",
		"ProtectSystem=strict\n", "ProtectHome=read-only\n",
		"ReadWritePaths=/var/lib/basalith -/run/basalith/alerts /etc/basalith /etc/systemd/system /var/log/basalith\n",
		"CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE\n",
		"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6\n",
		"SystemCallFilter=@system-service\n", "LockPersonality=yes\n", "MemoryDenyWriteExecute=yes\n",
	} {
		assert.Contains(t, u, l)
	}
	assert.NotContains(t, u, "PrivateNetwork")
	assert.NotContains(t, u, "[Install]", "started by the .path unit only")
	// Neither /etc/tmpfiles.d nor /run/basalith: step 1, which writes them, is
	// never replayed by a module change.
	assert.NotContains(t, u, "/etc/tmpfiles.d")
	assert.NotContains(t, u, " /run ")
}

// The two units are core: written whether the alerts module is active
// or not (this is how the console enables it), listed by Names
// (removed by uninstall).
func TestAlertsRequestUnits_Core(t *testing.T) {
	for _, n := range []string{units.AlertsRequestPath, units.AlertsRequestService} {
		_, ok := moduleOfForTest(n)
		assert.False(t, ok, n)
		assert.Contains(t, units.Names(), n)
		assert.Equal(t, "Console requests for alerts", units.Label(n))
	}
	for _, on := range []bool{false, true} {
		root := t.TempDir()
		f := system.Files{Root: root}
		require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
		set := modules.Defaults()
		for _, n := range modules.All() {
			set[n] = on
		}
		require.NoError(t, units.WriteUnits(f, set, ""))
		for _, n := range []string{units.AlertsRequestPath, units.AlertsRequestService} {
			got, err := os.ReadFile(root + units.UnitDir + "/" + n)
			require.NoError(t, err, n)
			golden(t, n, got)
		}
	}
}

// The console gains only one writable path: the request folder.
func TestConsoleUnit_SpoolDir(t *testing.T) {
	assert.Contains(t, string(units.ConsoleUnit()),
		"ReadWritePaths=/etc/basalith/pgbouncer/aliases /var/lib/basalith/backups /var/lib/basalith/logs -/run/basalith/alerts\n")
}

// The request folder is optional at startup ("-" prefix): if it
// is missing, the console starts anyway (otherwise 226/NAMESPACE, console down);
// the request service follows the same rule.
func TestUnits_SpoolDirIsOptional(t *testing.T) {
	assert.Contains(t, string(units.ConsoleUnit()), " -/run/basalith/alerts\n")
	assert.NotContains(t, string(units.ConsoleUnit()), " /run/basalith/alerts")
	_, s := units.AlertsRequestUnits()
	assert.Contains(t, string(s), " -/run/basalith/alerts ")
	assert.NotContains(t, string(s), " /run/basalith/alerts")
}

// The request folder, on tmpfs, recreated at each boot: the console
// (basalith group) creates files there without being able to list the folder or
// delete those of another user (1730, sticky); root reads them.
func TestSpoolTmpfiles(t *testing.T) {
	assert.Equal(t, "/etc/tmpfiles.d/basalith-requests.conf", units.SpoolTmpfilesPath)
	c := units.SpoolTmpfiles()
	golden(t, "basalith-requests.conf", c)
	assert.Contains(t, string(c), "\nd /run/basalith 0755 root root -\n")
	assert.Contains(t, string(c), "\nd /run/basalith/alerts 1730 root basalith -\nd /run/basalith/alerts/requests 1730 root basalith -\n")
}

func TestEnsureSpool(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	fk := systemtest.New(t).On("systemd-tmpfiles", system.Result{}, nil)
	require.NoError(t, units.EnsureSpool(context.Background(), fk, f))
	got, err := os.ReadFile(root + units.SpoolTmpfilesPath)
	require.NoError(t, err)
	assert.Equal(t, string(units.SpoolTmpfiles()), string(got))
	st, err := os.Stat(root + units.SpoolTmpfilesPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), st.Mode().Perm())
	// Only this file: the other tmpfiles rules are not
	// replayed during the install.
	assert.Equal(t, []string{"systemd-tmpfiles --create /etc/tmpfiles.d/basalith-requests.conf"}, fk.Lines())

	fk = systemtest.New(t).On("systemd-tmpfiles", system.Result{}, errors.New("boom"))
	err = units.EnsureSpool(context.Background(), fk, f)
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Contains(t, ue.Cause, alerts.SpoolDir)
	assert.Contains(t, ue.Fix, "sudo systemd-tmpfiles --create /etc/tmpfiles.d/basalith-requests.conf")
}

// makeSpool sets up the three folders with the expected permissions under root.
func makeSpool(t *testing.T, root string) {
	t.Helper()
	for _, d := range []struct {
		p    string
		mode os.FileMode
	}{{"/run/basalith", 0o755}, {units.AlertsDropDir, 0o730 | os.ModeSticky}, {units.AlertsSpoolDir, 0o730 | os.ModeSticky}} {
		full := filepath.Join(root, d.p)
		require.NoError(t, os.MkdirAll(full, 0o755))
		require.NoError(t, os.Chown(full, -1, os.Getegid()))
		require.NoError(t, os.Chmod(full, d.mode))
	}
}

func TestOpenSpool(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	ids, err := units.SpoolOwners(f)
	require.NoError(t, err)
	makeSpool(t, root)
	s, err := units.OpenSpool(f, ids)
	require.NoError(t, err)
	s.Close()

	cases := map[string]func(root string){
		"requests is a link": func(root string) {
			spool := filepath.Join(root, units.AlertsSpoolDir)
			require.NoError(t, os.Remove(spool))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "elsewhere"), 0o755))
			require.NoError(t, os.Symlink(filepath.Join(root, "elsewhere"), spool))
		},
		"requests missing":  func(root string) { require.NoError(t, os.Remove(filepath.Join(root, units.AlertsSpoolDir))) },
		"wrong permissions": func(root string) { require.NoError(t, os.Chmod(filepath.Join(root, units.AlertsDropDir), 0o777)) },
		"no sticky":         func(root string) { require.NoError(t, os.Chmod(filepath.Join(root, units.AlertsSpoolDir), 0o730)) },
		"open parent":       func(root string) { require.NoError(t, os.Chmod(filepath.Join(root, "/run/basalith"), 0o777)) },
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			makeSpool(t, root)
			plant(root)
			_, err := units.OpenSpool(system.Files{Root: root}, ids)
			var se *units.SpoolError
			require.ErrorAs(t, err, &se)
			assert.NotContains(t, se.Reason, root, "only the known paths")
		})
	}

	// Wrong owner or group.
	root = t.TempDir()
	makeSpool(t, root)
	other := ids
	other.Root++
	_, err = units.OpenSpool(system.Files{Root: root}, other)
	require.Error(t, err)
	other = ids
	other.Group++
	_, err = units.OpenSpool(system.Files{Root: root}, other)
	require.Error(t, err)
}

// A link placed in place of the request folder (the console can write
// in its parent) is removed, without touching its target, before tmpfiles.
func TestEnsureSpool_ReplacesPlantedLink(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	makeSpool(t, root)
	spool := filepath.Join(root, units.AlertsSpoolDir)
	require.NoError(t, os.Remove(spool))
	target := filepath.Join(root, "etc-a-proteger")
	require.NoError(t, os.MkdirAll(target, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o644))
	require.NoError(t, os.Symlink(target, spool))
	require.NoError(t, os.WriteFile(filepath.Join(root, "file"), []byte("x"), 0o644))

	fk := systemtest.New(t).On("systemd-tmpfiles", system.Result{}, nil)
	require.NoError(t, units.EnsureSpool(context.Background(), fk, f))
	_, err := os.Lstat(spool)
	assert.True(t, os.IsNotExist(err), "link removed: tmpfiles recreates the folder")
	assert.FileExists(t, filepath.Join(target, "keep"))
	assert.DirExists(t, filepath.Join(root, units.AlertsDropDir), "compliant root folder: kept")

	// A file in place of the temporary folder: removed too.
	drop := filepath.Join(root, units.AlertsDropDir)
	require.NoError(t, os.RemoveAll(drop))
	require.NoError(t, os.WriteFile(drop, []byte("x"), 0o644))
	require.NoError(t, units.EnsureSpool(context.Background(), fk, f))
	_, err = os.Lstat(drop)
	assert.True(t, os.IsNotExist(err))
}
