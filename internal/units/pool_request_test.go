package units_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/units"
)

// The pool folder is the one where the console drops files (poolsettings), next to
// the alerts one, under /run/basalith.
func TestPoolSpool_Paths(t *testing.T) {
	assert.Equal(t, "/run/basalith/pool", units.PoolDropDir)
	assert.Equal(t, "/run/basalith/pool/requests", units.PoolSpoolDir)
	assert.Equal(t, poolsettings.TempDir, units.PoolDropDir)
	assert.Equal(t, poolsettings.SpoolDir, units.PoolSpoolDir)
	assert.Equal(t, units.SpoolPaths{Temp: units.PoolDropDir, Requests: units.PoolSpoolDir}, units.PoolSpool)
	assert.Equal(t, units.SpoolPaths{Temp: units.AlertsDropDir, Requests: units.AlertsSpoolDir}, units.AlertsSpool)
}

// The pool .path unit: same mechanism as the alerts one, on its
// own folder.
func TestPoolRequestUnits_Path(t *testing.T) {
	assert.Equal(t, "basalith-pool-request.path", units.PoolRequestPath)
	assert.Equal(t, "basalith-pool-request.service", units.PoolRequestService)
	p, _ := units.PoolRequestUnits()
	golden(t, units.PoolRequestPath, p)
	u := string(p)
	for _, l := range []string{
		"DirectoryNotEmpty=/run/basalith/pool/requests\n",
		"Unit=basalith-pool-request.service\n",
		"MakeDirectory=no\n",
		"After=systemd-tmpfiles-setup.service\n",
		"WantedBy=paths.target\n",
	} {
		assert.Contains(t, u, l)
	}
	assert.NotContains(t, u, "PathChanged")
	assert.NotContains(t, u, "PathExists")
}

// The service writes /etc/basalith (pgbouncer.ini, basalith.conf of
// Postgres and of Basalith), /var/lib/basalith (result, lock,
// install-state.json) and the request folder; nothing else. Neither the
// units, nor /var/log/basalith, nor /etc/tmpfiles.d.
func TestPoolRequestUnits_Service(t *testing.T) {
	_, s := units.PoolRequestUnits()
	golden(t, units.PoolRequestService, s)
	u := string(s)
	for _, l := range []string{
		"Type=oneshot\n", "User=root\n", "ExecStart=/usr/local/bin/basalith pool request\n",
		"After=docker.service\n", "TimeoutStartSec=6min\n",
		"StartLimitIntervalSec=60\n", "StartLimitBurst=30\n",
		"NoNewPrivileges=yes\n", "PrivateTmp=yes\n", "PrivateDevices=yes\n",
		"ProtectSystem=strict\n", "ProtectHome=read-only\n",
		"ReadWritePaths=/etc/basalith /var/lib/basalith -/run/basalith/pool\n",
		"CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE\n",
		"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6\n",
	} {
		assert.Contains(t, u, l)
	}
	assert.Equal(t, 1, strings.Count(u, "ReadWritePaths="))
	assert.NotContains(t, u, "PrivateNetwork", "PgBouncer and Postgres over local TCP")
	assert.NotContains(t, u, "[Install]", "started by the .path unit only")
	assert.NotContains(t, u, units.UnitDir)
	assert.NotContains(t, u, "/etc/tmpfiles.d")
	assert.NotContains(t, u, "/var/log/basalith")
	assert.NotContains(t, u, "/run/basalith/alerts")
}

// The two units are core: written whatever the modules,
// listed by Names (removed by uninstall), with their plain name.
func TestPoolRequestUnits_Core(t *testing.T) {
	for _, n := range []string{units.PoolRequestPath, units.PoolRequestService} {
		_, ok := moduleOfForTest(n)
		assert.False(t, ok, n)
		assert.Contains(t, units.Names(), n)
		assert.Equal(t, "Console requests for the pool", units.Label(n))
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
		for _, n := range []string{units.PoolRequestPath, units.PoolRequestService} {
			got, err := os.ReadFile(root + units.UnitDir + "/" + n)
			require.NoError(t, err, n)
			golden(t, n, got)
		}
	}
}

// The console gains exactly one writable path, the pool folder,
// optional at startup like the alerts one.
func TestConsoleUnit_PoolSpoolDir(t *testing.T) {
	var paths []string
	for _, l := range strings.Split(string(units.ConsoleUnit()), "\n") {
		if v, ok := strings.CutPrefix(l, "ReadWritePaths="); ok {
			paths = append(paths, strings.Fields(v)...)
		}
	}
	assert.Equal(t, []string{
		"/etc/basalith/pgbouncer/aliases", "/var/lib/basalith/backups", "/var/lib/basalith/logs",
		"-/run/basalith/alerts", "-/run/basalith/pool", "-/run/basalith/domain", "-/run/basalith/updates", "-/run/basalith/valkey",
		"-/var/lib/basalith/cache.lock",
	}, paths)
}

// The two pool folders, in the same tmpfiles rule as the
// alerts ones, with the same permissions.
func TestSpoolTmpfiles_Pool(t *testing.T) {
	c := string(units.SpoolTmpfiles())
	assert.Contains(t, c, "\nd /run/basalith/pool 1730 root basalith -\nd /run/basalith/pool/requests 1730 root basalith -\n")
}

// makePoolSpool adds the pool folders to those of makeSpool.
func makePoolSpool(t *testing.T, root string) {
	t.Helper()
	makeSpool(t, root)
	for _, p := range []string{units.PoolDropDir, units.PoolSpoolDir} {
		full := filepath.Join(root, p)
		require.NoError(t, os.MkdirAll(full, 0o755))
		require.NoError(t, os.Chown(full, -1, os.Getegid()))
		require.NoError(t, os.Chmod(full, 0o730|os.ModeSticky))
	}
}

func TestOpenSpoolAt_Pool(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	ids, err := units.SpoolOwners(f)
	require.NoError(t, err)
	makePoolSpool(t, root)
	s, err := units.OpenSpoolAt(f, ids, units.PoolSpool)
	require.NoError(t, err)
	s.Close()

	cases := map[string]func(root string){
		"requests is a link": func(root string) {
			spool := filepath.Join(root, units.PoolSpoolDir)
			require.NoError(t, os.Remove(spool))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "elsewhere"), 0o755))
			require.NoError(t, os.Symlink(filepath.Join(root, "elsewhere"), spool))
		},
		"pool folder is a link to the alerts one": func(root string) {
			drop := filepath.Join(root, units.PoolDropDir)
			require.NoError(t, os.RemoveAll(drop))
			require.NoError(t, os.Symlink(filepath.Join(root, units.AlertsDropDir), drop))
		},
		"requests missing":  func(root string) { require.NoError(t, os.Remove(filepath.Join(root, units.PoolSpoolDir))) },
		"wrong permissions": func(root string) { require.NoError(t, os.Chmod(filepath.Join(root, units.PoolDropDir), 0o777)) },
		"no sticky":         func(root string) { require.NoError(t, os.Chmod(filepath.Join(root, units.PoolSpoolDir), 0o730)) },
		"open parent":       func(root string) { require.NoError(t, os.Chmod(filepath.Join(root, "/run/basalith"), 0o777)) },
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			makePoolSpool(t, root)
			plant(root)
			_, err := units.OpenSpoolAt(system.Files{Root: root}, ids, units.PoolSpool)
			var se *units.SpoolError
			require.ErrorAs(t, err, &se)
			assert.NotContains(t, se.Reason, root, "only the known paths")
			assert.Contains(t, se.Reason, "/run/basalith")
		})
	}

	// Wrong owner or group. The owner is judged from
	// /run/basalith; the basalith group at the pool folder (/run/basalith
	// is root:root).
	root = t.TempDir()
	makePoolSpool(t, root)
	other := ids
	other.Root++
	_, err = units.OpenSpoolAt(system.Files{Root: root}, other, units.PoolSpool)
	var owner *units.SpoolError
	require.ErrorAs(t, err, &owner)
	assert.Equal(t, "/run/basalith is not a 0755 folder owned by root", owner.Reason)
	other = ids
	other.Group++
	_, err = units.OpenSpoolAt(system.Files{Root: root}, other, units.PoolSpool)
	var group *units.SpoolError
	require.ErrorAs(t, err, &group)
	assert.Equal(t, units.PoolDropDir+" is not a 1730 root:basalith folder", group.Reason)
	assert.NotContains(t, group.Reason, root)

	// The missing pool folder does not prevent opening the alerts one.
	root = t.TempDir()
	makeSpool(t, root)
	s, err = units.OpenSpoolAt(system.Files{Root: root}, ids, units.AlertsSpool)
	require.NoError(t, err)
	s.Close()
	_, err = units.OpenSpoolAt(system.Files{Root: root}, ids, units.PoolSpool)
	var se *units.SpoolError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Reason, units.PoolDropDir)
}

// Paths that are not a folder of /run/basalith and its
// subfolder are refused without opening anything: opening by
// descriptor would not verify what the name announces.
func TestOpenSpoolAt_RejectsOtherPaths(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	ids, err := units.SpoolOwners(f)
	require.NoError(t, err)
	makePoolSpool(t, root)
	for _, p := range []units.SpoolPaths{
		{Temp: "/run/other/pool", Requests: "/run/other/pool/requests"},
		{Temp: units.PoolDropDir, Requests: "/run/basalith/requests"},
		{Temp: "/run/basalith/pool/x", Requests: "/run/basalith/pool/x/requests"},
		{Temp: "/run/basalith/..", Requests: "/run/basalith/../requests"},
		{},
	} {
		_, err := units.OpenSpoolAt(f, ids, p)
		var se *units.SpoolError
		assert.ErrorAs(t, err, &se, "%+v", p)
	}
}

// What occupies a pool folder without being a root folder is removed
// (without following links) before tmpfiles, as for the alerts.
func TestEnsureSpool_ReplacesPoolPaths(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	makePoolSpool(t, root)
	spool := filepath.Join(root, units.PoolSpoolDir)
	require.NoError(t, os.Remove(spool))
	target := filepath.Join(root, "etc-a-proteger")
	require.NoError(t, os.MkdirAll(target, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o644))
	require.NoError(t, os.Symlink(target, spool))

	fk := systemtest.New(t).On("systemd-tmpfiles", system.Result{}, nil)
	require.NoError(t, units.EnsureSpool(context.Background(), fk, f))
	_, err := os.Lstat(spool)
	assert.True(t, os.IsNotExist(err), "link removed: tmpfiles recreates the folder")
	assert.FileExists(t, filepath.Join(target, "keep"))
	assert.DirExists(t, filepath.Join(root, units.PoolDropDir), "compliant root folder: kept")
	assert.DirExists(t, filepath.Join(root, units.AlertsSpoolDir), "alerts untouched")

	// A file, then a link, in place of the pool temporary folder.
	drop := filepath.Join(root, units.PoolDropDir)
	require.NoError(t, os.RemoveAll(drop))
	require.NoError(t, os.WriteFile(drop, []byte("x"), 0o644))
	require.NoError(t, units.EnsureSpool(context.Background(), fk, f))
	_, err = os.Lstat(drop)
	assert.True(t, os.IsNotExist(err))

	require.NoError(t, os.Symlink(target, drop))
	require.NoError(t, units.EnsureSpool(context.Background(), fk, f))
	_, err = os.Lstat(drop)
	assert.True(t, os.IsNotExist(err))
	assert.FileExists(t, filepath.Join(target, "keep"))
}
