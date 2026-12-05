package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/upgrade"
)

// requestAlerts plays the alerts service for "alerts request" and
// notes each call (with the state of the common lock).
type requestAlerts struct {
	env          *requestEnv
	configureErr error
	removeErr    error
	testErr      error
	gotValues    []string
	// onTest is called during each test (a request left in the middle of the
	// work, for example).
	onTest func()
}

func (f *requestAlerts) Configure(_ context.Context, ch string, v []string) error {
	f.env.record("Configure " + ch)
	f.gotValues = v
	return f.configureErr
}
func (f *requestAlerts) Remove(_ context.Context, ch string) error {
	f.env.record("Remove " + ch)
	return f.removeErr
}
func (f *requestAlerts) Test(context.Context) []alerts.TestResult {
	f.env.record("Test")
	return nil
}
func (f *requestAlerts) TestChannel(_ context.Context, ch string) alerts.TestResult {
	f.env.record("TestChannel " + ch)
	if f.onTest != nil {
		f.onTest()
	}
	return alerts.TestResult{Channel: ch, Err: f.testErr}
}
func (f *requestAlerts) Verify(context.Context, time.Time) error { return nil }

// requestModules plays the installer for "alerts request".
type requestModules struct {
	env      *requestEnv
	planErr  error
	noop     bool
	applyErr error
}

func (m *requestModules) Plan(_ context.Context, n modules.Name, enable bool, o install.ModuleOptions) (install.ModulePlan, error) {
	m.env.record(fmt.Sprintf("Plan %s %v", n, enable))
	assert.Equal(m.env.t, install.ModuleOptions{}, o)
	return install.ModulePlan{Module: n, Enable: enable, Noop: m.noop}, m.planErr
}
func (m *requestModules) Apply(_ context.Context, p install.ModulePlan) ([]string, error) {
	m.env.record(fmt.Sprintf("Apply %s %v", p.Module, p.Enable))
	return []string{"installer line"}, m.applyErr
}

type requestEnv struct {
	t       *testing.T
	files   system.Files
	now     time.Time
	alerts  *requestAlerts
	mods    *requestModules
	owner   uint32
	locked  bool
	lockErr error
	waits   []time.Duration
	calls   []string
	seq     int
}

func newRequestEnv(t *testing.T) *requestEnv {
	t.Helper()
	e := &requestEnv{t: t, files: system.Files{Root: t.TempDir()}, now: time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC),
		owner: uint32(os.Getuid())}
	e.alerts = &requestAlerts{env: e}
	e.mods = &requestModules{env: e}
	// The directories as tmpfiles creates them (root and the basalith group:
	// here the test's user and group).
	for _, d := range []struct {
		p    string
		mode os.FileMode
	}{{filepath.Dir(alerts.TempDir), 0o755}, {alerts.TempDir, 0o730 | os.ModeSticky}, {alerts.SpoolDir, 0o730 | os.ModeSticky}} {
		require.NoError(t, os.MkdirAll(e.path(d.p), 0o755))
		require.NoError(t, os.Chown(e.path(d.p), -1, os.Getegid()))
		require.NoError(t, os.Chmod(e.path(d.p), d.mode))
	}
	require.NoError(t, os.MkdirAll(e.path(filepath.Dir(alerts.ResultPath)), 0o755))
	return e
}

func (e *requestEnv) path(p string) string { return filepath.Join(e.files.Root, p) }

// record notes a call; "[lock]" when the common lock is held.
func (e *requestEnv) record(c string) {
	if e.locked {
		c += " [lock]"
	}
	e.calls = append(e.calls, c)
}

func (e *requestEnv) deps() Deps {
	return Deps{
		Now:    func() time.Time { return e.now },
		Alerts: func() (AlertsService, error) { return e.alerts, nil },
		Requests: func() (Requests, error) {
			return Requests{Files: e.files, Owner: e.owner, Modules: func() (ModuleService, func(), error) {
				return e.mods, func() {}, nil
			}}, nil
		},
		Lock: func(_ context.Context, wait time.Duration) (func(), error) {
			e.waits = append(e.waits, wait)
			if e.lockErr != nil {
				return nil, e.lockErr
			}
			e.locked = true
			return func() { e.locked = false }, nil
		},
	}
}

// drop leaves a request; it returns its identifier.
func (e *requestEnv) drop(action alerts.Action, ch string, values []string, watch *bool, age time.Duration) string {
	e.t.Helper()
	e.seq++
	id := fmt.Sprintf("%08x%024x", e.seq, 0)
	raw, err := json.Marshal(alerts.Request{ID: id, At: e.now.Add(-age), Action: action, Channel: ch, Values: values, Watch: watch})
	require.NoError(e.t, err)
	e.dropRaw(id+".json", raw)
	return id
}

func (e *requestEnv) dropRaw(name string, raw []byte) {
	e.t.Helper()
	require.NoError(e.t, os.WriteFile(filepath.Join(e.path(alerts.SpoolDir), name), raw, 0o600))
}

func (e *requestEnv) run() moduleRun {
	e.t.Helper()
	return runAlerts(e.t, e.deps(), "", "request")
}

func (e *requestEnv) result() alerts.Result {
	e.t.Helper()
	r, err := alerts.ReadResult(e.files)
	require.NoError(e.t, err)
	return r
}

func (e *requestEnv) spool() []string {
	e.t.Helper()
	names, err := e.files.ReadDir(alerts.SpoolDir)
	require.NoError(e.t, err)
	return names
}

func TestRequest_ConfigureDiscord(t *testing.T) {
	e := newRequestEnv(t)
	id := e.drop(alerts.ActConfigure, "discord", []string{"  " + cliWebhook + "\n"}, nil, time.Second)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"Configure discord [lock]"}, e.calls)
	assert.Equal(t, []string{cliWebhook}, e.alerts.gotValues, "cleaned value")
	assert.Equal(t, []time.Duration{10 * time.Second}, e.waits)
	assert.Empty(t, e.spool(), "request removed")
	res := e.result()
	require.NotNil(t, res.Last)
	assert.Equal(t, alerts.Outcome{ID: id, Action: alerts.ActConfigure, Channel: "discord", OK: true,
		Message: "Discord saved", At: e.now}, *res.Last)
	assert.Contains(t, r.err, id[:8])
	assert.Contains(t, r.err, "configure discord")
	assert.NotContains(t, r.out+r.err, cliWebhook)
}

func TestRequest_ConfigureAndWatch(t *testing.T) {
	e := newRequestEnv(t)
	e.drop(alerts.ActConfigure, "discord", []string{cliWebhook}, boolPtr(true), 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"Configure discord [lock]", "Plan alerts true [lock]", "Apply alerts true [lock]"}, e.calls)
	res := e.result()
	assert.True(t, res.Last.OK)
	assert.Equal(t, "Discord saved; monitoring turned on", res.Last.Message)
	assert.NotContains(t, r.out+r.err, "installer line")
}

func TestRequest_ConfigureWatchRefused(t *testing.T) {
	e := newRequestEnv(t)
	e.mods.planErr = &install.StepError{Cause: "basalith.conf was changed since the last install.", Fix: "Run \"sudo basalith install\" again."}
	e.drop(alerts.ActConfigure, "telegram", []string{cliToken, "42"}, boolPtr(true), 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"Configure telegram [lock]", "Plan alerts true [lock]"}, e.calls)
	res := e.result()
	assert.False(t, res.Last.OK)
	assert.Equal(t, "Telegram saved; monitoring not turned on: basalith.conf was changed since the last install. Run \"sudo basalith install\" again.", res.Last.Message)

	// Apply refused: same shape.
	e = newRequestEnv(t)
	e.mods.applyErr = errors.New("install unfinished")
	e.drop(alerts.ActConfigure, "discord", []string{cliWebhook}, boolPtr(true), 0)
	require.Equal(t, 0, e.run().code)
	assert.Equal(t, "Discord saved; monitoring not turned on: install unfinished", e.result().Last.Message)
	assert.False(t, e.result().Last.OK)
}

func TestRequest_ConfigureInvalidValues(t *testing.T) {
	e := newRequestEnv(t)
	bad := "https://example.fr/api/webhooks/42/secret-misplaced"
	e.drop(alerts.ActConfigure, "discord", []string{bad}, boolPtr(true), 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.calls, "nothing is applied")
	res := e.result()
	assert.False(t, res.Last.OK)
	assert.Contains(t, res.Last.Message, "https://discord.com/api/webhooks/")
	assert.NotContains(t, res.Last.Message, "secret-misplaced")

	// A service error that would quote the value is masked.
	e = newRequestEnv(t)
	e.alerts.configureErr = errors.New("write refused for " + cliToken)
	e.drop(alerts.ActConfigure, "telegram", []string{cliToken, "-1001234567890"}, nil, 0)
	r = e.run()
	require.Equal(t, 0, r.code, r.err)
	res = e.result()
	assert.False(t, res.Last.OK)
	assert.Equal(t, "write refused for "+system.Masque, res.Last.Message)
	raw, err := os.ReadFile(e.path(alerts.ResultPath))
	require.NoError(t, err)
	for _, s := range []string{cliToken, "-1001234567890"} {
		assert.NotContains(t, string(raw), s)
		assert.NotContains(t, r.out+r.err, s)
	}
}

func TestRequest_RemoveLastAndStopWatch(t *testing.T) {
	e := newRequestEnv(t)
	e.alerts.removeErr = ErrNoChannelLeft
	e.drop(alerts.ActRemove, "discord", nil, boolPtr(false), 0)
	require.Equal(t, 0, e.run().code)
	assert.Equal(t, []string{"Remove discord [lock]", "Plan alerts false [lock]", "Apply alerts false [lock]"}, e.calls)
	res := e.result()
	assert.True(t, res.Last.OK)
	assert.Equal(t, "Discord removed; monitoring turned off", res.Last.Message)

	// Without "monitoring": succeeded, with the text of ErrNoChannelLeft.
	e = newRequestEnv(t)
	e.alerts.removeErr = ErrNoChannelLeft
	e.drop(alerts.ActRemove, "discord", nil, nil, 0)
	require.Equal(t, 0, e.run().code)
	assert.Equal(t, []string{"Remove discord [lock]"}, e.calls)
	res = e.result()
	assert.True(t, res.Last.OK)
	assert.Equal(t, "Discord removed. "+ErrNoChannelLeft.Error(), res.Last.Message)

	// One channel is left: the monitoring is not touched.
	e = newRequestEnv(t)
	e.drop(alerts.ActRemove, "telegram", nil, boolPtr(false), 0)
	require.Equal(t, 0, e.run().code)
	assert.Equal(t, []string{"Remove telegram [lock]"}, e.calls)
	assert.Equal(t, "Telegram removed", e.result().Last.Message)

	// Turning off refused: partial failure.
	e = newRequestEnv(t)
	e.alerts.removeErr = ErrNoChannelLeft
	e.mods.applyErr = errors.New("install unfinished")
	e.drop(alerts.ActRemove, "telegram", nil, boolPtr(false), 0)
	require.Equal(t, 0, e.run().code)
	assert.False(t, e.result().Last.OK)
	assert.Equal(t, "Telegram removed; monitoring not turned off: install unfinished", e.result().Last.Message)
}

func TestRequest_TestOneChannel(t *testing.T) {
	e := newRequestEnv(t)
	old := alerts.Outcome{ID: strings.Repeat("a", 32), Action: alerts.ActTest, Channel: "telegram", OK: true,
		Message: "Test message sent on Telegram", At: e.now.Add(-time.Hour)}
	require.NoError(t, alerts.WriteResult(e.files, alerts.Result{Tests: map[string]alerts.Outcome{"telegram": old}}))
	id := e.drop(alerts.ActTest, "discord", nil, nil, 0)
	require.Equal(t, 0, e.run().code)
	assert.Equal(t, []string{"TestChannel discord [lock]"}, e.calls)
	res := e.result()
	want := alerts.Outcome{ID: id, Action: alerts.ActTest, Channel: "discord", OK: true, Message: "Test message sent on Discord", At: e.now}
	assert.Equal(t, want, *res.Last)
	assert.Equal(t, map[string]alerts.Outcome{"telegram": old, "discord": want}, res.Tests, "the Telegram test is kept")

	// Send failure: the reason from sendReason; the test stays stored.
	e.calls = nil
	e.alerts.testErr = &alerts.SendError{Channel: "discord", Reason: "token or webhook refused (HTTP 404)"}
	e.drop(alerts.ActTest, "discord", nil, nil, 0)
	require.Equal(t, 0, e.run().code)
	res = e.result()
	assert.False(t, res.Last.OK)
	assert.Equal(t, "Discord: token or webhook refused (HTTP 404)", res.Last.Message)
	assert.Equal(t, *res.Last, res.Tests["discord"])
	assert.Equal(t, old, res.Tests["telegram"])

	// Another action keeps the tests.
	e.drop(alerts.ActRemove, "telegram", nil, nil, 0)
	require.Equal(t, 0, e.run().code)
	res = e.result()
	assert.Equal(t, alerts.ActRemove, res.Last.Action)
	assert.Len(t, res.Tests, 2)
}

func TestRequest_Watch(t *testing.T) {
	e := newRequestEnv(t)
	e.drop(alerts.ActWatch, "", nil, boolPtr(true), 0)
	require.Equal(t, 0, e.run().code)
	assert.Equal(t, []string{"Plan alerts true [lock]", "Apply alerts true [lock]"}, e.calls)
	assert.Equal(t, "Monitoring turned on", e.result().Last.Message)
	assert.True(t, e.result().Last.OK)

	e = newRequestEnv(t)
	e.mods.noop = true
	e.drop(alerts.ActWatch, "", nil, boolPtr(false), 0)
	require.Equal(t, 0, e.run().code)
	assert.Equal(t, []string{"Plan alerts false [lock]"}, e.calls)
	assert.Equal(t, "Monitoring is already off", e.result().Last.Message)

	e = newRequestEnv(t)
	e.mods.planErr = errors.New("no alert channel is configured")
	e.drop(alerts.ActWatch, "", nil, boolPtr(true), 0)
	require.Equal(t, 0, e.run().code)
	assert.False(t, e.result().Last.OK)
	assert.Equal(t, "Monitoring not turned on: no alert channel is configured", e.result().Last.Message)
}

func TestRequest_LockBusy(t *testing.T) {
	e := newRequestEnv(t)
	e.lockErr = upgrade.ErrBusy
	id := e.drop(alerts.ActConfigure, "discord", []string{cliWebhook}, boolPtr(true), 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.calls, "nothing applied")
	assert.Equal(t, []time.Duration{10 * time.Second}, e.waits)
	assert.Empty(t, e.spool())
	res := e.result()
	assert.Equal(t, id, res.Last.ID)
	assert.False(t, res.Last.OK)
	assert.Equal(t, "busy: an update or an install is running, try again in a few minutes", res.Last.Message)
}

func TestRequest_ExpiredIgnored(t *testing.T) {
	e := newRequestEnv(t)
	e.drop(alerts.ActConfigure, "discord", []string{cliWebhook}, nil, 46*time.Second)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.calls)
	assert.Empty(t, e.waits, "lock not even requested")
	assert.Empty(t, e.spool())
	_, err := os.Stat(e.path(alerts.ResultPath))
	assert.True(t, os.IsNotExist(err), "no result written")
	assert.Contains(t, r.err, "too old")
}

func TestRequest_UnsafeFilesRemovedUnread(t *testing.T) {
	e := newRequestEnv(t)
	spool := e.path(alerts.SpoolDir)
	secret := filepath.Join(e.files.Root, "secret.json")
	valid, err := json.Marshal(alerts.Request{ID: strings.Repeat("b", 32), At: e.now, Action: alerts.ActTest, Channel: "discord"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(secret, valid, 0o600))
	require.NoError(t, os.Symlink(secret, filepath.Join(spool, "link.json")))
	require.NoError(t, os.MkdirAll(filepath.Join(spool, "directory", "sub"), 0o755))
	big := append(append([]byte{}, valid[:len(valid)-1]...), []byte(`,"x":"`+strings.Repeat("y", alerts.MaxRequestSize)+`"}`)...)
	e.dropRaw("big.json", big)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.calls, "no file was read")
	assert.Empty(t, e.spool())
	assert.FileExists(t, secret, "the link target is intact")
	_, err = os.Stat(e.path(alerts.ResultPath))
	assert.True(t, os.IsNotExist(err))
	assert.Equal(t, 3, strings.Count(r.err, "Request ignored"), r.err)
	assert.NotContains(t, r.err, "bbbbbbbb")

	// An owner other than basalith.
	e = newRequestEnv(t)
	e.owner++
	e.drop(alerts.ActTest, "discord", nil, nil, 0)
	r = e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.calls)
	assert.Empty(t, e.spool())
	assert.Contains(t, r.err, "Request ignored")
}

func TestRequest_InvalidRequest(t *testing.T) {
	e := newRequestEnv(t)
	id := strings.Repeat("c", 32)
	e.dropRaw("a.json", []byte(`{"id":"`+id+`","at":"`+e.now.Format(time.RFC3339)+`","action":"test","channel":"discord","token":"`+cliToken+`"}`))
	e.dropRaw("b.json", []byte(`not json `+cliWebhook))
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.calls)
	assert.Empty(t, e.spool())
	res := e.result()
	require.NotNil(t, res.Last)
	assert.Equal(t, id, res.Last.ID, "the refusal is returned to the request that got it")
	assert.False(t, res.Last.OK)
	assert.Contains(t, res.Last.Message, "unknown field")
	assert.NotContains(t, r.out+r.err, cliToken)
	assert.NotContains(t, r.out+r.err, cliWebhook)
}

func TestRequest_ProcessedInOrder(t *testing.T) {
	e := newRequestEnv(t)
	second := e.drop(alerts.ActTest, "telegram", nil, nil, time.Second)
	first := e.drop(alerts.ActTest, "discord", nil, nil, 3*time.Second)
	require.Equal(t, 0, e.run().code)
	assert.Equal(t, []string{"TestChannel discord [lock]", "TestChannel telegram [lock]"}, e.calls)
	assert.Equal(t, []time.Duration{10 * time.Second}, e.waits, "a single lock")
	res := e.result()
	assert.Equal(t, second, res.Last.ID)
	assert.Equal(t, first, res.Tests["discord"].ID)
}

func TestRequest_RequiresRoot(t *testing.T) {
	e := newRequestEnv(t)
	e.drop(alerts.ActTest, "discord", nil, nil, 0)
	deps := e.deps()
	deps.IsRoot = func() bool { return false }
	r := runAlerts(t, deps, "", "request")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "sudo basalith alerts request")
	assert.Len(t, e.spool(), 1)
}

func TestRequest_ResultWriteFails(t *testing.T) {
	e := newRequestEnv(t)
	require.NoError(t, os.RemoveAll(e.path(filepath.Dir(alerts.ResultPath))))
	require.NoError(t, os.WriteFile(e.path(filepath.Dir(alerts.ResultPath)), nil, 0o600))
	e.drop(alerts.ActTest, "discord", nil, nil, 0)
	r := e.run()
	assert.Equal(t, 1, r.code)
	assert.Empty(t, e.spool())
}

func TestRequest_Hidden(t *testing.T) {
	root := NewRootCommand(Deps{})
	cmd, _, err := root.Find([]string{"alerts", "request"})
	require.NoError(t, err)
	assert.True(t, cmd.Hidden)
	r := runAlerts(t, Deps{}, "", "--help")
	assert.NotContains(t, r.out, "request")
}

func TestAlertsTestChannel_OnlyThatChannel(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	files := installedFiles(t, true)
	require.NoError(t, alerts.SaveChannels(files, alerts.Channels{TelegramToken: cliToken, TelegramChat: "42",
		DiscordWebhook: cliWebhook, APIURL: srv.URL}))
	got := AlertsChannels{Files: files}.TestChannel(context.Background(), "discord")
	assert.Equal(t, "discord", got.Channel)
	assert.Equal(t, "token or webhook refused (HTTP 404)", sendReason(got.Err))
	require.Len(t, paths, 1)
	assert.True(t, strings.HasPrefix(paths[0], "/api/webhooks/"), paths[0])

	// Channel not configured.
	require.NoError(t, alerts.SaveChannels(files, alerts.Channels{TelegramToken: cliToken, TelegramChat: "42", APIURL: srv.URL}))
	got = AlertsChannels{Files: files}.TestChannel(context.Background(), "discord")
	assert.Equal(t, "discord", got.Channel)
	require.Error(t, got.Err)
	assert.Contains(t, got.Err.Error(), "Discord is not configured")
	assert.Len(t, paths, 1, "no send")
}

func TestRequest_DroppedWhileWorking(t *testing.T) {
	e := newRequestEnv(t)
	var second string
	e.alerts.onTest = func() {
		if second == "" {
			second = e.drop(alerts.ActRemove, "telegram", nil, nil, 0)
		}
	}
	first := e.drop(alerts.ActTest, "discord", nil, nil, 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"TestChannel discord [lock]", "Remove telegram [lock]"}, e.calls)
	assert.Equal(t, []time.Duration{10 * time.Second}, e.waits, "a single lock")
	assert.Empty(t, e.spool())
	res := e.result()
	assert.Equal(t, second, res.Last.ID, "the second is handled after the first")
	assert.Equal(t, first, res.Tests["discord"].ID)
	assert.Less(t, strings.Index(r.err, first[:8]), strings.Index(r.err, second[:8]))
}

func TestRequest_EndlessDropsBounded(t *testing.T) {
	e := newRequestEnv(t)
	e.alerts.onTest = func() { e.drop(alerts.ActTest, "discord", nil, nil, 0) }
	e.drop(alerts.ActTest, "discord", nil, nil, 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Len(t, e.calls, requestMaxPasses)
	assert.Len(t, e.spool(), 1, "the last one waits for the next trigger")
	assert.Contains(t, r.err, "Stopped after 50 passes")
}

// The console's temporary files are in TempDir, outside the watched
// directory: never taken for a request; removed after 45 s. The
// requests directory itself is not touched.
func TestRequest_TempFiles(t *testing.T) {
	e := newRequestEnv(t)
	tmp := e.path(alerts.TempDir)
	valid, err := json.Marshal(alerts.Request{ID: strings.Repeat("c", 32), At: e.now, Action: alerts.ActTest, Channel: "discord"})
	require.NoError(t, err)
	fresh, stale := filepath.Join(tmp, ".fresh.tmp"), filepath.Join(tmp, ".old.tmp")
	require.NoError(t, os.WriteFile(fresh, valid, 0o600))
	require.NoError(t, os.WriteFile(stale, valid, 0o600))
	require.NoError(t, os.Chtimes(fresh, e.now.Add(-time.Second), e.now.Add(-time.Second)))
	old := e.now.Add(-alerts.MaxRequestAge - time.Second)
	require.NoError(t, os.Chtimes(stale, old, old))
	require.NoError(t, os.Chtimes(e.path(alerts.SpoolDir), old, old))
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.FileExists(t, fresh, "being written: left alone")
	assert.NoFileExists(t, stale, "older than 45 s: removed")
	assert.DirExists(t, e.path(alerts.SpoolDir), "the requests directory stays")
	assert.Empty(t, e.calls, "a temporary file is never a request")
	assert.Empty(t, e.waits)
	_, err = os.Stat(e.path(alerts.ResultPath))
	assert.True(t, os.IsNotExist(err))
}

// In the watched directory, nothing stays after a run (otherwise
// DirectoryNotEmpty would restart the service endlessly): a name starting with ".",
// an unreadable, stale or refused request are removed.
func TestRequest_NonRequestEntriesRemoved(t *testing.T) {
	e := newRequestEnv(t)
	spool := e.path(alerts.SpoolDir)
	e.dropRaw(".stray.tmp", []byte("{"))
	e.dropRaw("unreadable.json", []byte("not json"))
	e.drop(alerts.ActTest, "discord", nil, nil, 46*time.Second)
	e.dropRaw("big.json", []byte(strings.Repeat("y", alerts.MaxRequestSize+1)))
	require.NoError(t, os.MkdirAll(filepath.Join(spool, "sous", "plus"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(spool, "sous", "plus", "f"), []byte("x"), 0o600))
	target := filepath.Join(e.files.Root, "target")
	require.NoError(t, os.MkdirAll(target, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(target, "kept"), []byte("x"), 0o600))
	require.NoError(t, os.Symlink(target, filepath.Join(spool, "lien")))
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.spool())
	assert.Empty(t, e.calls)
	assert.FileExists(t, filepath.Join(target, "kept"), "the link target is intact")
	assert.Contains(t, r.err, "temporary file name")
}

// The console can write in the parent directory: a link placed in the place
// of requests/ never leads root elsewhere. Nothing is read or removed,
// code 0 (the log line quotes only known paths).
func TestRequest_PlantedSpoolLinkRefused(t *testing.T) {
	e := newRequestEnv(t)
	spool := e.path(alerts.SpoolDir)
	require.NoError(t, os.Remove(spool))
	target := filepath.Join(e.files.Root, "elsewhere")
	require.NoError(t, os.MkdirAll(target, 0o755))
	valid, err := json.Marshal(alerts.Request{ID: strings.Repeat("d", 32), At: e.now, Action: alerts.ActTest, Channel: "discord"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(target, "d.json"), valid, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(target, ".old"), []byte("x"), 0o600))
	old := e.now.Add(-time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(target, ".old"), old, old))
	require.NoError(t, os.Symlink(target, spool))

	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.calls, "nothing is handled")
	assert.Empty(t, e.waits)
	assert.FileExists(t, filepath.Join(target, "d.json"), "nothing is removed in the target")
	assert.FileExists(t, filepath.Join(target, ".old"))
	assert.Contains(t, r.err, "Requests directory refused")
	assert.NotContains(t, r.err, e.files.Root)
}

// Permissions or owner other than those of tmpfiles: refused the same way.
func TestRequest_SpoolWrongModeRefused(t *testing.T) {
	for _, dir := range []string{alerts.TempDir, alerts.SpoolDir} {
		e := newRequestEnv(t)
		require.NoError(t, os.Chmod(e.path(dir), 0o777))
		id := e.drop(alerts.ActTest, "discord", nil, nil, 0)
		r := e.run()
		require.Equal(t, 0, r.code, r.err)
		assert.Empty(t, e.calls, dir)
		assert.Equal(t, []string{id + ".json"}, e.spool(), "nothing is removed")
		assert.Contains(t, r.err, "1730 root:basalith")
	}
}

func TestRequest_LockErrorsWithoutPath(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("lock %s: %w", upgrade.LockPath, upgrade.ErrBusy), requestBusy},
		{context.DeadlineExceeded, "interrupted: nothing was done"},
		{errors.New("lock " + upgrade.LockPath + " refused: it does not belong to root"),
			"Basalith's common lock could not be taken, nothing was done: see \"sudo journalctl -u basalith-alerts-request\""},
	} {
		e := newRequestEnv(t)
		e.lockErr = c.err
		e.drop(alerts.ActTest, "discord", nil, nil, 0)
		r := e.run()
		require.Equal(t, 0, r.code, r.err)
		assert.Empty(t, e.calls)
		res := e.result()
		assert.False(t, res.Last.OK)
		assert.Equal(t, c.want, res.Last.Message)
		assert.NotContains(t, res.Last.Message, upgrade.LockPath)
		assert.Contains(t, r.err, c.err.Error(), "the detail goes to the log")
	}
}
