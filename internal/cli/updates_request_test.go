package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/release/releasetest"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/updates"
	"github.com/basalith/basalith/internal/upgrade"
)

const updatesReqID = "0123456789abcdef0123456789abcdef"

// updatesReq: the fake machine of "updates apply", with the folder where the
// console drops its request.
type updatesReq struct {
	*updatesMachine
	d Deps
	// states: each state and step written, in order, as the console sees them.
	states []string
}

func newUpdatesReq(t *testing.T) *updatesReq {
	t.Helper()
	e := &updatesReq{updatesMachine: newUpdatesMachine(t, updatesServer(t, releasetest.Opts{}))}
	for _, d := range []struct {
		p    string
		mode os.FileMode
	}{{"/run/basalith", 0o755}, {units.UpdatesDropDir, 0o730 | os.ModeSticky}, {units.UpdatesSpoolDir, 0o730 | os.ModeSticky}} {
		p := filepath.Join(e.root, d.p)
		require.NoError(t, os.MkdirAll(p, 0o755))
		require.NoError(t, os.Chown(p, -1, os.Getegid()))
		require.NoError(t, os.Chmod(p, d.mode))
	}
	e.state("v1.4.3")
	e.d = e.deps()
	e.d.Now = func() time.Time { return e.now }
	e.d.UpdatesRequests = func() (UpdatesRequests, error) {
		return UpdatesRequests{Files: e.files, Owner: uint32(os.Getuid())}, nil
	}
	e.d.UpdatesLock = upgrade.ApplyLock(e.files)
	open := e.d.Upgrade
	e.d.Upgrade = func() (upgrade.Deps, func(), error) {
		ud, c, err := open()
		apply := ud.Apply
		ud.Apply = func(ctx context.Context, p string, a []string, w io.Writer) (upgrade.Report, error) {
			r := e.result()
			e.states = append(e.states, r.State+" "+r.Step)
			_, _ = io.WriteString(w, upgrade.CheckingLine+"\n")
			return apply(ctx, p, a, w)
		}
		return ud, c, err
	}
	return e
}

// state: the last check, which says that latest is available.
func (e *updatesReq) state(latest string) {
	e.t.Helper()
	require.NoError(e.t, updates.WriteState(e.files, updates.State{CheckedAt: e.now, Basalith: updates.BasalithCheck{
		Status: updates.StatusOK, Installed: "v1.4.2", Latest: latest}}))
}

func (e *updatesReq) drop(raw string) {
	e.t.Helper()
	require.NoError(e.t, os.WriteFile(filepath.Join(e.root, units.UpdatesSpoolDir, updatesReqID+".json"), []byte(raw), 0o600))
}

func (e *updatesReq) ask(version string) {
	raw, err := json.Marshal(updates.InstallRequest{ID: updatesReqID, At: e.now, Version: version})
	require.NoError(e.t, err)
	e.drop(string(raw))
}

func (e *updatesReq) request() int {
	e.t.Helper()
	cmd := NewRootCommand(e.d)
	cmd.SetArgs([]string{"updates", "request"})
	code := Run(context.Background(), cmd)
	names, err := e.files.ReadDir(units.UpdatesSpoolDir)
	require.NoError(e.t, err)
	assert.Empty(e.t, names, "the request always leaves the folder")
	return code
}

func (e *updatesReq) result() updates.Run {
	e.t.Helper()
	r, ok, err := updates.ReadRun(e.files)
	require.NoError(e.t, err)
	require.True(e.t, ok, "no result")
	return r
}

func TestUpdatesRequest_Installs(t *testing.T) {
	e := newUpdatesReq(t)
	e.report = &upgrade.Report{Downtime: 2500 * time.Millisecond, PostgresPaused: true, CacheKeys: cachesetup.KeysKept, CacheDowntime: 700 * time.Millisecond}
	started := 0
	e.d.UpdatesStart = func(context.Context) error { started++; return nil }
	e.ask("v1.4.3")
	require.Equal(t, 0, e.request(), e.errOut.String())
	assert.Equal(t, "v1.4.3", e.installed())
	assert.Equal(t, []string{"running install"}, e.states, "written before the update, with its step")
	r := e.result()
	assert.Equal(t, updates.Run{ID: updatesReqID, From: "v1.4.2", Version: "v1.4.3", State: updates.RunInstalled, Step: upgrade.StepVerify,
		DowntimeSeconds: 3, Held: true, Cache: updates.CacheKept, Started: e.now.UTC(), At: e.now.UTC()}, r)
	assert.Equal(t, []updates.Attempt{{At: e.now.UTC(), Version: "v1.4.3", Result: updates.ResultInstalled, DowntimeSeconds: 3, Held: true,
		Source: updates.SourceConsole, Cache: updates.CacheKept}}, e.attempts())
	assert.Equal(t, 1, started, "the page shows the new version without waiting for the next check")
	assert.Zero(t, e.reboots)
}

// A server that loses power during the update must find it in the history: it
// is written before the update starts, then replaced by its result.
func TestUpdatesRequest_InTheHistoryBeforeItStarts(t *testing.T) {
	e := newUpdatesReq(t)
	older := updates.Attempt{At: e.now.Add(-time.Hour).UTC(), Version: "v1.4.2", Result: updates.ResultInstalled, Source: updates.SourceConsole}
	require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{older}))
	var during []updates.Attempt
	open := e.d.Upgrade
	e.d.Upgrade = func() (upgrade.Deps, func(), error) {
		ud, c, err := open()
		apply := ud.Apply
		ud.Apply = func(ctx context.Context, p string, a []string, w io.Writer) (upgrade.Report, error) {
			during = e.attempts()
			return apply(ctx, p, a, w)
		}
		return ud, c, err
	}
	e.ask("v1.4.3")
	require.Equal(t, 0, e.request(), e.errOut.String())
	assert.Equal(t, []updates.Attempt{older, {At: e.now.UTC(), Version: "v1.4.3", Result: updates.ResultFailed, Source: updates.SourceConsole,
		Reason: "interrupted during the update (log /var/log/basalith/upgrade.log)"}}, during)
	as := e.attempts()
	require.Len(t, as, 2)
	assert.Equal(t, older, as[0])
	assert.Equal(t, updates.ResultInstalled, as[1].Result)
}

// The server is never restarted from the console, whatever Ubuntu asks for and
// whatever the settings of the night.
func TestUpdatesRequest_NeverReboots(t *testing.T) {
	e := newUpdatesReq(t)
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "/var/run/reboot-required"), []byte("*** System restart required ***\n"), 0o644))
	open := e.d.UpdatesApply
	e.d.UpdatesApply = func() (updates.ApplyDeps, func(), error) {
		d, c, err := open()
		d.AutoReboot = func() (bool, error) { return true, nil }
		d.Reboot = func(context.Context) error { e.reboots++; return nil }
		return d, c, err
	}
	e.ask("v1.4.3")
	require.Equal(t, 0, e.request())
	assert.Equal(t, updates.RunInstalled, e.result().State)
	assert.Zero(t, e.reboots)
}

func TestUpdatesRequest_Fails(t *testing.T) {
	e := newUpdatesReq(t)
	e.applyErr[updatesNewBin] = errors.New("the pooler does not start")
	e.ask("v1.4.3")
	require.Equal(t, 0, e.request())
	assert.Equal(t, "v1.4.2", e.installed())
	r := e.result()
	assert.Equal(t, updates.RunFailed, r.State)
	assert.Equal(t, upgrade.StepRollback, r.Step)
	assert.Contains(t, r.Message, "the pooler does not start")
	as := e.attempts()
	require.Len(t, as, 1)
	assert.Equal(t, updates.ResultFailed, as[0].Result)
	assert.Equal(t, updates.SourceConsole, as[0].Source)
	assert.False(t, as[0].Consumed, "the night keeps its own attempt")
}

// The page says that the previous version was put back, unless it was not.
func TestUpdatesRequest_RollbackFailsToo(t *testing.T) {
	e := newUpdatesReq(t)
	e.applyErr[updatesNewBin] = errors.New("the pooler does not start")
	e.ask("v1.4.3")
	require.Equal(t, 0, e.request())
	assert.False(t, e.result().Inconsistent)

	e = newUpdatesReq(t)
	e.applyErr[updatesNewBin] = errors.New("the pooler does not start")
	e.applyErr[updatesOldBin] = errors.New("Docker does not answer")
	e.ask("v1.4.3")
	require.Equal(t, 0, e.request())
	r := e.result()
	assert.Equal(t, updates.RunFailed, r.State)
	assert.True(t, r.Inconsistent)
	assert.Contains(t, r.Message, "sudo basalith doctor")
}

// Refused by the update itself, before any change: in the history too.
func TestUpdatesRequest_RefusedByTheUpdate(t *testing.T) {
	e := newUpdatesReq(t)
	e.srv = updatesServer(t, releasetest.Opts{ServeBinary: []byte("tampered binary")})
	e.ask("v1.4.3")
	require.Equal(t, 0, e.request())
	assert.Equal(t, "v1.4.2", e.installed())
	r := e.result()
	assert.Equal(t, updates.RunRefused, r.State)
	assert.Contains(t, r.Message, "Incorrect checksum")
	assert.Contains(t, r.Message, "signed version. Nothing was changed.")
	assert.Equal(t, 1, strings.Count(strings.ToLower(r.Message), "nothing was changed"), r.Message)
	as := e.attempts()
	require.Len(t, as, 1)
	assert.Equal(t, updates.ResultBlocked, as[0].Result)
}

func TestUpdatesRequest_RefusedBeforeTheUpdate(t *testing.T) {
	for name, c := range map[string]struct {
		set     func(e *updatesReq)
		version string
		says    string
	}{
		"not the latest":         {func(*updatesReq) {}, "v1.4.4", "not the latest version"},
		"network off":            {func(e *updatesReq) { e.settings(func(d *updates.ApplyDeps) { d.Network = false }) }, "v1.4.3", "network check is turned off"},
		"never checked":          {func(e *updatesReq) { require.NoError(t, os.Remove(filepath.Join(e.root, updates.StatePath))) }, "v1.4.3", "not the latest version"},
		"another update running": {func(e *updatesReq) { e.d.UpgradeRunning = func() bool { return true } }, "v1.4.3", "in progress or was interrupted"},
		"an update was cut": {func(e *updatesReq) {
			e.d.UpgradeState = func() (upgrade.State, error) { return upgrade.State{Phase: upgrade.Staged}, nil }
		}, "v1.4.3", "in progress or was interrupted"},
		"nightly update running": {func(e *updatesReq) { hold(t, upgrade.ApplyLock(e.files)) }, "v1.4.3", "automatic update is running"},
		"no rollback":            {func(e *updatesReq) { e.noRollback() }, "v1.4.3", "sudo basalith upgrade"},
		"settings unreadable": {func(e *updatesReq) {
			e.d.UpdatesApply = func() (updates.ApplyDeps, func(), error) { return updates.ApplyDeps{}, nil, errors.New("bad line 3") }
		}, "v1.4.3", "bad line 3"},
		"another command runs now": {func(e *updatesReq) { hold(t, upgrade.FileLock(e.files)) }, "v1.4.3", "already running"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newUpdatesReq(t)
			c.set(e)
			e.ask(c.version)
			require.Equal(t, 0, e.request())
			r := e.result()
			assert.Equal(t, updates.RunRefused, r.State)
			assert.Contains(t, r.Message, c.says)
			assert.Equal(t, 1, strings.Count(strings.ToLower(r.Message), "nothing was changed"), r.Message)
			assert.Equal(t, "v1.4.2", e.installed())
			assert.Empty(t, e.applies)
		})
	}
}

// An unreadable request with a readable ID gets its answer: its author waits.
func TestUpdatesRequest_Unreadable(t *testing.T) {
	e := newUpdatesReq(t)
	at := e.now.Format(time.RFC3339)
	e.drop(`{"id":"` + updatesReqID + `","at":"` + at + `","version":"v1.4.3","allowDowngrade":true}`)
	require.Equal(t, 0, e.request())
	assert.Equal(t, updates.RunRefused, e.result().State)
	assert.Contains(t, e.result().Message, "unknown field")

	e = newUpdatesReq(t)
	e.drop(`{"id":"../x"}`)
	require.Equal(t, 0, e.request())
	_, ok, err := updates.ReadRun(e.files)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, e.applies)
}

// The history is only a history: unreadable, it is left for the nightly run,
// which keeps a copy of it, and the update goes on.
func TestUpdatesRequest_HistoryUnreadable(t *testing.T) {
	e := newUpdatesReq(t)
	p := filepath.Join(e.root, updates.AttemptsPath)
	require.NoError(t, os.WriteFile(p, []byte("{broken"), 0o640))
	e.ask("v1.4.3")
	require.Equal(t, 0, e.request())
	assert.Equal(t, updates.RunInstalled, e.result().State)
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	assert.Equal(t, "{broken", string(b))
}

// The result cannot be written: nobody could follow the update, nothing is done.
func TestUpdatesRequest_ResultNotWritten(t *testing.T) {
	e := newUpdatesReq(t)
	require.NoError(t, os.MkdirAll(filepath.Join(e.root, updates.RunPath, "x"), 0o755))
	e.ask("v1.4.3")
	assert.Equal(t, 1, e.request())
	assert.Equal(t, "v1.4.2", e.installed())
}

// A request dropped during the update is for the binary now in place: this
// process is the old one.
func TestUpdatesRequest_DoesNotReadTheFolderAgain(t *testing.T) {
	e := newUpdatesReq(t)
	open := e.d.Upgrade
	e.d.Upgrade = func() (upgrade.Deps, func(), error) {
		ud, c, err := open()
		apply := ud.Apply
		ud.Apply = func(ctx context.Context, p string, a []string, w io.Writer) (upgrade.Report, error) {
			e.ask("v1.4.3")
			return apply(ctx, p, a, w)
		}
		return ud, c, err
	}
	e.ask("v1.4.3")
	cmd := NewRootCommand(e.d)
	cmd.SetArgs([]string{"updates", "request"})
	require.Equal(t, 0, Run(context.Background(), cmd))
	names, err := e.files.ReadDir(units.UpdatesSpoolDir)
	require.NoError(t, err)
	assert.Len(t, names, 1)
	assert.Equal(t, updates.RunInstalled, e.result().State)
}

func TestUpdatesRequest_NotRoot(t *testing.T) {
	var out, errOut bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &errOut, IsRoot: func() bool { return false }})
	root.SetArgs([]string{"updates", "request"})
	var ee *ExitError
	require.ErrorAs(t, root.Execute(), &ee)
	assert.Equal(t, "Run it with sudo: sudo basalith updates request", ee.Msg)
	cmd, _, err := root.Find([]string{"updates", "request"})
	require.NoError(t, err)
	assert.True(t, cmd.Hidden)
}

// The night steps aside while the console installs.
func TestUpdatesApply_ConsoleInstalling(t *testing.T) {
	e := newUpdatesReq(t)
	hold(t, upgrade.ApplyLock(e.files))
	cmd := NewRootCommand(e.d)
	cmd.SetArgs([]string{"updates", "apply"})
	require.Equal(t, 0, Run(context.Background(), cmd))
	assert.Contains(t, e.out.String(), "An update asked for in the console is running: nothing to do tonight.")
	assert.Empty(t, e.applies)
	assert.NoFileExists(t, filepath.Join(e.root, updates.AttemptsPath))
}

func hold(t *testing.T, lock func() (func(), error)) {
	t.Helper()
	unlock, err := lock()
	require.NoError(t, err)
	t.Cleanup(unlock)
}

func (e *updatesReq) settings(change func(*updates.ApplyDeps)) {
	open := e.d.UpdatesApply
	e.d.UpdatesApply = func() (updates.ApplyDeps, func(), error) {
		d, c, err := open()
		change(&d)
		return d, c, err
	}
}

func (e *updatesReq) noRollback() {
	open := e.d.Upgrade
	e.d.Upgrade = func() (upgrade.Deps, func(), error) {
		ud, c, err := open()
		ud.SupportsApply = func(context.Context, string) bool { return false }
		return ud, c, err
	}
}
