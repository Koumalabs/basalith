package install

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/units"
)

// Step 1 writes the tmpfiles rule of the requests folder and creates it right
// away (the basalith group already exists); step 7 enables the .path unit
// with the other core units, whether the alerts module is active or not.
func TestRun_SpoolDirAndRequestPath(t *testing.T) {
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
	assert.Equal(t, string(units.SpoolTmpfiles()), string(got))
	const create = "systemd-tmpfiles --create " + units.SpoolTmpfilesPath
	assert.Equal(t, 1, stepOf[create], "requests folder: step 1")
	lines := fx.fake.Lines()
	assert.Less(t, slices.Index(lines, "getent group basalith"), slices.Index(lines, create), "after the creation of the basalith group")

	core := "systemctl enable --now basalith-collector.service basalith-log-trim.timer basalith-inventory.timer basalith-updates-check.timer " + units.AlertsRequestPath
	assert.Equal(t, 7, stepOf[core])
	assert.False(t, fx.view().Modules[modules.Alerts], "alerts module disabled: the .path unit is enabled anyway")
	for _, n := range []string{units.AlertsRequestPath, units.AlertsRequestService} {
		_, err := os.Stat(filepath.Join(fx.root, units.UnitDir, n))
		assert.NoError(t, err, n)
	}
}

// fileStamp: content and date of a file, to see what a run
// wrote, even identically.
type fileStamp struct {
	content string
	mod     time.Time
}

func (fx *fixture) stamps() map[string]fileStamp {
	fx.t.Helper()
	out := map[string]fileStamp{}
	require.NoError(fx.t, filepath.WalkDir(fx.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		var b []byte
		if fi.Mode().IsRegular() {
			if b, err = os.ReadFile(p); err != nil {
				return err
			}
		}
		out[strings.TrimPrefix(p, fx.root)] = fileStamp{string(b), fi.ModTime()}
		return nil
	}))
	return out
}

// serviceWritable: the folders that basalith-alerts-request.service can
// write (its ReadWritePaths line).
func serviceWritable(t *testing.T) []string {
	t.Helper()
	_, s := units.AlertsRequestUnits()
	for _, l := range strings.Split(string(s), "\n") {
		if v, ok := strings.CutPrefix(l, "ReadWritePaths="); ok {
			var out []string
			for _, f := range strings.Fields(v) {
				out = append(out, strings.TrimPrefix(f, "-"))
			}
			return out
		}
	}
	t.Fatal("ReadWritePaths absent")
	return nil
}

// What "module enable|disable alerts" writes (the replay of step 7 that
// a "monitoring" request from the console does) stays under the folders
// that basalith-alerts-request.service can write: its hardening does not
// make the change fail. The requests folder and its tmpfiles rule
// are not redone (step 1).
func TestApplyModule_AlertsStaysInRequestWritablePaths(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.inst.AlertChannels = func() ([]string, error) { return []string{"discord"}, nil }
	allowed := serviceWritable(t)
	under := func(p string) bool {
		for _, a := range allowed {
			if p == a || strings.HasPrefix(p, a+"/") {
				return true
			}
		}
		return false
	}
	for _, enable := range []bool{true, false} {
		before := fx.stamps()
		// The dates of the rewritten files must be able to change.
		time.Sleep(10 * time.Millisecond)
		n := len(fx.fake.Lines())
		_, err := fx.apply(modules.Alerts, enable, ModuleOptions{})
		require.NoError(t, err)
		after := fx.stamps()
		var changed []string
		for p, a := range after {
			if b, ok := before[p]; !ok || b != a {
				changed = append(changed, p)
			}
		}
		for p := range before {
			if _, ok := after[p]; !ok {
				changed = append(changed, p)
			}
		}
		require.NotEmpty(t, changed)
		for _, p := range changed {
			// The folder that contains a rewritten file changes date:
			// it is the file that counts.
			if fi, err := os.Stat(filepath.Join(fx.root, p)); err == nil && fi.IsDir() && under(p+"/x") {
				continue
			}
			assert.True(t, under(p), "%s written outside ReadWritePaths (%v)", p, allowed)
		}
		for _, l := range fx.since(n) {
			assert.NotContains(t, l, "systemd-tmpfiles")
		}
		assert.Contains(t, fx.since(n), "systemctl enable --now basalith-collector.service basalith-log-trim.timer basalith-inventory.timer basalith-updates-check.timer "+units.AlertsRequestPath)
	}
}

// doctor follows the requests .path unit like the core timers:
// absent, a blocking failure named in Absent (the upgrade that adds it is not
// blocked by it); present but stopped, a failure: the console
// would wait for an answer that never comes. Its service is not judged: a
// refused request is not a breakdown of the machine.
func TestHealth_RequestPath(t *testing.T) {
	fx := newHealthFix(t)
	r := byID(t, Health(context.Background(), fx.d), "services")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	assert.Contains(t, r.Detail, "console requests")

	fx = newHealthFix(t)
	delete(fx.units.state, units.AlertsRequestPath)
	r = byID(t, Health(context.Background(), fx.d), "services")
	assert.True(t, r.Blocking)
	assert.Equal(t, []string{units.AlertsRequestPath}, r.Failures)
	assert.Equal(t, []string{units.AlertsRequestPath}, r.Absent)

	fx = newHealthFix(t)
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, units.UnitDir), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, units.UnitDir, units.AlertsRequestPath), []byte("x"), 0o644))
	fx.unit(units.AlertsRequestPath, unitProps{"inactive", "dead", "0", ""})
	r = byID(t, Health(context.Background(), fx.d), "services")
	assert.True(t, r.Blocking)
	assert.Equal(t, []string{units.AlertsRequestPath}, r.Failures)
	assert.Empty(t, r.Absent, "the file is there: only stopped")
	assert.Contains(t, r.Fix, "sudo systemctl enable --now "+units.AlertsRequestPath)
	assert.Contains(t, r.Fix, "sudo journalctl -u basalith-alerts-request")
	assert.Contains(t, r.Fix, "sudo systemctl reset-failed basalith-alerts-request.service basalith-alerts-request.path")

	fx = newHealthFix(t)
	fx.units.lastRun = map[string][2]string{units.AlertsRequestService: {"exit-code", "123456789"}}
	r = byID(t, Health(context.Background(), fx.d), "services")
	assert.Empty(t, r.Failures)
}

// makeHealthSpool sets the requests folders like tmpfiles (root and
// the basalith group: here the user and group of the test).
func makeHealthSpool(t *testing.T, root string) {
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

// A requests folder refused by "alerts request" (link put in its
// place, permissions changed, absent) shows in the console line: a
// failure to look at, non blocking (the update that replaces it is not
// prevented). Console disabled: not read.
func TestHealth_SpoolRefused(t *testing.T) {
	fx := newHealthFix(t)
	spool := filepath.Join(fx.root, units.AlertsSpoolDir)
	require.NoError(t, os.Remove(spool))
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, "elsewhere"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(fx.root, "elsewhere"), spool))
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "console")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.False(t, Blocked(rs))
	assert.Contains(t, r.Detail, "requests folder refused: "+units.AlertsSpoolDir)
	assert.NotContains(t, r.Detail, fx.root)
	assert.Contains(t, r.Fix, "(sudo mv -T "+units.AlertsSpoolDir+" "+units.AlertsSpoolDir+".old), then run sudo systemd-tmpfiles --create "+units.SpoolTmpfilesPath+".")

	fx = newHealthFix(t)
	require.NoError(t, os.Chmod(filepath.Join(fx.root, units.AlertsDropDir), 0o777))
	assert.Equal(t, hostcheck.Failed, byID(t, Health(context.Background(), fx.d), "console").Status)

	fx = newHealthFix(t)
	require.NoError(t, os.RemoveAll(filepath.Join(fx.root, "/run/basalith")))
	set := modules.Defaults()
	set[modules.Console] = false
	fx.d.Config.Modules = set
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "console").Status)
}
