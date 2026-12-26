package install

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/units"
)

// Step 1 also creates the updates folder (same tmpfiles rule); step 7
// enables the updates .path unit, a core one, and writes its two units. An
// update (Reconcile) redoes both steps: an existing server gets them.
func TestRun_UpdatesSpoolDirAndRequestPath(t *testing.T) {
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
	assert.Contains(t, string(got), "d "+units.UpdatesSpoolDir+" 1730 root basalith -\n")
	assert.Equal(t, 7, stepOf["systemctl enable --now "+units.UpdatesRequestPath])
	for _, n := range []string{units.UpdatesRequestPath, units.UpdatesRequestService} {
		_, err := os.Stat(filepath.Join(fx.root, units.UnitDir, n))
		assert.NoError(t, err, n)
	}
}

// makeHealthUpdatesSpool sets the updates folders like tmpfiles.
func makeHealthUpdatesSpool(t *testing.T, root string) {
	t.Helper()
	for _, p := range []string{units.UpdatesDropDir, units.UpdatesSpoolDir} {
		full := filepath.Join(root, p)
		require.NoError(t, os.MkdirAll(full, 0o755))
		require.NoError(t, os.Chown(full, -1, os.Getegid()))
		require.NoError(t, os.Chmod(full, 0o730|os.ModeSticky))
	}
}

// The updates .path unit is judged like the pool one.
func TestHealth_UpdatesRequestPath(t *testing.T) {
	fx := newHealthFix(t)
	delete(fx.units.state, units.UpdatesRequestPath)
	r := byID(t, Health(context.Background(), fx.d), "services")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, []string{units.UpdatesRequestPath}, r.Failures)
	assert.Equal(t, []string{units.UpdatesRequestPath}, r.Absent)

	fx = newHealthFix(t)
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, units.UnitDir), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, units.UnitDir, units.UpdatesRequestPath), []byte("x"), 0o644))
	fx.unit(units.UpdatesRequestPath, unitProps{"inactive", "dead", "0", ""})
	r = byID(t, Health(context.Background(), fx.d), "services")
	assert.Equal(t, []string{units.UpdatesRequestPath}, r.Failures)
	assert.Contains(t, r.Fix, "sudo journalctl -u basalith-updates-request")
	assert.Contains(t, r.Fix, "sudo systemctl reset-failed basalith-updates-request.service basalith-updates-request.path")
	assert.Contains(t, r.Fix, "sudo systemctl enable --now "+units.UpdatesRequestPath)

	fx = newHealthFix(t)
	fx.units.lastRun = map[string][2]string{units.UpdatesRequestService: {"exit-code", "123456789"}}
	r = byID(t, Health(context.Background(), fx.d), "services")
	assert.Empty(t, r.Failures, "a failed request is not a breakdown")
}

// The updates folder refused: a non blocking remark that names the Updates
// page.
func TestHealth_UpdatesSpoolRefused(t *testing.T) {
	fx := newHealthFix(t)
	require.NoError(t, os.Chmod(filepath.Join(fx.root, units.UpdatesDropDir), 0o777))
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "console")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Contains(t, r.Detail, units.UpdatesDropDir+" is not a 1730 root:basalith folder; the Updates page cannot apply anything")
	assert.Equal(t, "Look at ls -ld /run/basalith "+units.UpdatesDropDir+" "+units.UpdatesSpoolDir+", then run sudo systemd-tmpfiles --create "+units.SpoolTmpfilesPath+".", r.Fix)
}
