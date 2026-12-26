package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/units"
)

// Step 1 also creates the pool folder (same tmpfiles rule); step 7
// enables the pool .path unit, a core one, and writes its two units.
func TestRun_PoolSpoolDirAndRequestPath(t *testing.T) {
	fx := newFixture(t)
	stepOf := map[string]int{}
	fx.inst.Runner = checkedRunner{Runner: fx.fake, onCall: func(line string) {
		st, err := Load(fx.inst.Files, StatePath)
		if err != nil {
			stepOf[line] = 1
			return
		}
		n := 1
		for st.IsDone(n) {
			n++
		}
		stepOf[line] = n
	}}
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)

	got, err := os.ReadFile(filepath.Join(fx.root, units.SpoolTmpfilesPath))
	require.NoError(t, err)
	assert.Contains(t, string(got), "d "+units.PoolSpoolDir+" 1730 root basalith -\n")
	assert.Equal(t, 1, stepOf["systemd-tmpfiles --create "+units.SpoolTmpfilesPath])

	assert.Equal(t, 7, stepOf["systemctl enable --now "+units.PoolRequestPath])
	for _, n := range []string{units.PoolRequestPath, units.PoolRequestService} {
		_, err := os.Stat(filepath.Join(fx.root, units.UnitDir, n))
		assert.NoError(t, err, n)
	}
}

// makeHealthPoolSpool sets the pool folders like tmpfiles.
func makeHealthPoolSpool(t *testing.T, root string) {
	t.Helper()
	for _, p := range []string{units.PoolDropDir, units.PoolSpoolDir} {
		full := filepath.Join(root, p)
		require.NoError(t, os.MkdirAll(full, 0o755))
		require.NoError(t, os.Chown(full, -1, os.Getegid()))
		require.NoError(t, os.Chmod(full, 0o730|os.ModeSticky))
	}
}

// The pool .path unit is judged like the alerts one: absent, a
// blocking failure named in Absent; stopped, a failure with what
// to do. Its service is not judged.
func TestHealth_PoolRequestPath(t *testing.T) {
	fx := newHealthFix(t)
	delete(fx.units.state, units.PoolRequestPath)
	r := byID(t, Health(context.Background(), fx.d), "services")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Equal(t, []string{units.PoolRequestPath}, r.Failures)
	assert.Equal(t, []string{units.PoolRequestPath}, r.Absent)

	fx = newHealthFix(t)
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, units.UnitDir), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, units.UnitDir, units.PoolRequestPath), []byte("x"), 0o644))
	fx.unit(units.PoolRequestPath, unitProps{"inactive", "dead", "0", ""})
	r = byID(t, Health(context.Background(), fx.d), "services")
	assert.True(t, r.Blocking)
	assert.Equal(t, []string{units.PoolRequestPath}, r.Failures)
	assert.Empty(t, r.Absent)
	assert.Contains(t, r.Fix, "sudo journalctl -u basalith-pool-request")
	assert.Contains(t, r.Fix, "sudo systemctl reset-failed basalith-pool-request.service basalith-pool-request.path")
	assert.Contains(t, r.Fix, "sudo systemctl enable --now "+units.PoolRequestPath)
	assert.NotContains(t, r.Fix, "alerts")

	fx = newHealthFix(t)
	fx.units.lastRun = map[string][2]string{units.PoolRequestService: {"exit-code", "123456789"}}
	r = byID(t, Health(context.Background(), fx.d), "services")
	assert.Empty(t, r.Failures)
}

// The pool folder refused: a non blocking remark on the console
// line, which names the Pool page and does not mention the alerts.
func TestHealth_PoolSpoolRefused(t *testing.T) {
	fx := newHealthFix(t)
	spool := filepath.Join(fx.root, units.PoolSpoolDir)
	require.NoError(t, os.Remove(spool))
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, "elsewhere"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(fx.root, "elsewhere"), spool))
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "console")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.False(t, Blocked(rs))
	assert.Contains(t, r.Detail, "requests folder refused: "+units.PoolSpoolDir)
	assert.Contains(t, r.Detail, "the Pool page cannot apply anything")
	assert.NotContains(t, r.Detail, "Alerts")
	assert.NotContains(t, r.Detail, fx.root)
	assert.Equal(t, "Look at ls -ld /run/basalith "+units.PoolDropDir+" "+units.PoolSpoolDir+
		"; move aside what is not a folder of root (sudo mv -T "+units.PoolSpoolDir+" "+units.PoolSpoolDir+".old)"+
		", then run sudo systemd-tmpfiles --create "+units.SpoolTmpfilesPath+".", r.Fix)

	// /run/basalith refused: every page, named once.
	fx = newHealthFix(t)
	require.NoError(t, os.Chmod(filepath.Join(fx.root, "/run/basalith"), 0o777))
	r = byID(t, Health(context.Background(), fx.d), "console")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Contains(t, r.Detail, "the Alerts, Pool, Domain and Updates pages cannot apply anything")
	assert.Equal(t, 1, strings.Count(r.Detail, "requests folder refused"))
	// Only its mode is wrong: tmpfiles resets it. Moving /run/basalith would
	// move /run/basalith/valkey with it and cut the Valkey socket.
	assert.Equal(t, "Look at ls -ld /run/basalith "+units.AlertsDropDir+" "+units.AlertsSpoolDir+" "+units.PoolDropDir+" "+units.PoolSpoolDir+
		" "+units.DomainDropDir+" "+units.DomainSpoolDir+" "+units.UpdatesDropDir+" "+units.UpdatesSpoolDir+", then run sudo systemd-tmpfiles --create "+units.SpoolTmpfilesPath+".", r.Fix)

	// Both refused for different reasons: each its own.
	fx = newHealthFix(t)
	require.NoError(t, os.Chmod(filepath.Join(fx.root, units.AlertsDropDir), 0o777))
	require.NoError(t, os.Chmod(filepath.Join(fx.root, units.PoolDropDir), 0o777))
	r = byID(t, Health(context.Background(), fx.d), "console")
	assert.Contains(t, r.Detail, units.AlertsDropDir+" is not a 1730 root:basalith folder; the Alerts page cannot apply anything")
	assert.Contains(t, r.Detail, units.PoolDropDir+" is not a 1730 root:basalith folder; the Pool page cannot apply anything")
	assert.Equal(t, "Look at ls -ld /run/basalith "+units.AlertsDropDir+" "+units.AlertsSpoolDir+" "+units.PoolDropDir+" "+units.PoolSpoolDir+
		", then run sudo systemd-tmpfiles --create "+units.SpoolTmpfilesPath+".", r.Fix)

	// A link and a file in place of two folders: both moved aside.
	fx = newHealthFix(t)
	for _, p := range []string{units.AlertsDropDir, units.PoolDropDir} {
		require.NoError(t, os.RemoveAll(filepath.Join(fx.root, p)))
	}
	require.NoError(t, os.Symlink(filepath.Join(fx.root, "elsewhere"), filepath.Join(fx.root, units.AlertsDropDir)))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, units.PoolDropDir), nil, 0o644))
	r = byID(t, Health(context.Background(), fx.d), "console")
	assert.Contains(t, r.Fix, "; move aside what is not a folder of root (sudo mv -T "+units.AlertsDropDir+" "+units.AlertsDropDir+".old and sudo mv -T "+units.PoolDropDir+" "+units.PoolDropDir+".old), then")

	// A missing folder: tmpfiles creates it, nothing to move.
	fx = newHealthFix(t)
	require.NoError(t, os.RemoveAll(filepath.Join(fx.root, units.PoolSpoolDir)))
	r = byID(t, Health(context.Background(), fx.d), "console")
	assert.Contains(t, r.Detail, "requests folder refused: "+units.PoolSpoolDir)
	assert.NotContains(t, r.Fix, "sudo mv")
	assert.Contains(t, r.Fix, ", then run sudo systemd-tmpfiles --create "+units.SpoolTmpfilesPath+".")

	// Console disabled: not read.
	fx = newHealthFix(t)
	require.NoError(t, os.RemoveAll(filepath.Join(fx.root, units.PoolDropDir)))
	set := modules.Defaults()
	set[modules.Console] = false
	fx.d.Config.Modules = set
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "console").Status)
}
