package tui

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bconfig "github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

var update = flag.Bool("update", false, "regenerate the .golden files")

const (
	testDomain   = "db.example.com"
	testEmail    = "you@example.com"
	testPassword = "a-very-secret-password"
)

// fakeService plays the installer.
type fakeService struct {
	mu      sync.Mutex
	checks  []hostcheck.Result
	recheck []hostcheck.Result
	run     func(ctx context.Context, in install.Inputs) (install.Summary, error)

	// warnings and previewErr: what Preview returns; keep and reserved:
	// what KeepCandidates and Reserved return.
	warnings   []string
	previewErr error
	// previewCheck, if given, refuses some choices (like the
	// merged settings); changes: the settings changed.
	previewCheck func(install.Inputs) error
	changes      []install.SettingChange
	keep         []install.Keep
	reserved     []install.Reserved

	checkCalls int
	keepCalls  int
	gotPrev    []hostcheck.Result
	gotRecheck []install.Inputs
	gotRun     []install.Inputs
	gotPreview []install.Inputs
}

func (f *fakeService) Checks(context.Context, install.Inputs) []hostcheck.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkCalls++
	return f.checks
}

func (f *fakeService) Recheck(_ context.Context, in install.Inputs, prev []hostcheck.Result) []hostcheck.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotPrev = prev
	f.gotRecheck = append(f.gotRecheck, in)
	return f.recheck
}

// Preview merges the choices onto the default settings, as the
// installer would without basalith.conf.
func (f *fakeService) Preview(in install.Inputs) (install.Preview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotPreview = append(f.gotPreview, in)
	if f.previewErr != nil {
		return install.Preview{}, f.previewErr
	}
	if f.previewCheck != nil {
		if err := f.previewCheck(in); err != nil {
			return install.Preview{}, err
		}
	}
	s := bconfig.DefaultSettings()
	for _, n := range in.With {
		s.Modules[n] = true
	}
	for _, n := range in.Without {
		s.Modules[n] = false
	}
	s.TLSCertFile, s.TLSKeyFile = in.CertFile, in.KeyFile
	return install.Preview{Settings: s, Warnings: f.warnings, Changes: f.changes}, nil
}

func (f *fakeService) KeepCandidates(context.Context, install.Inputs) ([]install.Keep, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keepCalls++
	return f.keep, nil
}

func (f *fakeService) Reserved(context.Context, install.Inputs) ([]install.Reserved, error) {
	return f.reserved, nil
}

func (f *fakeService) Run(ctx context.Context, in install.Inputs) (install.Summary, error) {
	f.mu.Lock()
	f.gotRun = append(f.gotRun, in)
	run := f.run
	f.mu.Unlock()
	if run != nil {
		return run(ctx, in)
	}
	return install.Summary{}, nil
}

// testClock is a frozen clock, advanced by hand.
type testClock struct{ t time.Time }

func (c *testClock) now() time.Time { return c.t }

// testConfig: 80 columns, no color, spinner frozen on ⠼, no
// animation.
func testConfig(svc service, clk *testClock) config {
	return config{
		svc:        svc,
		defaults:   install.Inputs{PoolerPort: install.DefaultPoolerPort},
		modules:    modules.Defaults(),
		publicIP:   "203.0.113.10",
		detectedIP: "203.0.113.10",
		ramGo:      "7.8",
		tsIP:       "100.64.0.10",
		now:        clk.now,
		spinner:    spinner.Spinner{Frames: []string{"⠼"}, FPS: time.Second},
		styles:     styles{},
		readLog:    func() []string { return nil },
		// The probe waits for a connection; the tests send probeMsg themselves.
		probe: func(ctx context.Context, _ int, _ bool) (net.IP, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
}

func newTest(t *testing.T, cfg config) Model {
	t.Helper()
	return newModel(context.Background(), cfg)
}

func keyMsg(k string) tea.KeyPressMsg {
	switch k {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	}
	r := []rune(k)[0]
	return tea.KeyPressMsg{Code: r, Text: k}
}

// send passes a message to the model.
func send(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	nm, cmd := m.Update(msg)
	out, ok := nm.(Model)
	require.True(t, ok)
	views = append(views, out.render())
	return out, cmd
}

// views keeps all the rendered screens, to check that the password is never
// in them.
var views []string

func press(t *testing.T, m Model, keys ...string) Model {
	t.Helper()
	for _, k := range keys {
		m, _ = send(t, m, keyMsg(k))
	}
	return m
}

func typeText(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m, _ = send(t, m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

// toModules enters domain and email, answers Enter to the Tailscale question
// if it is asked, and stops on the module list.
func toModules(t *testing.T, m Model) Model {
	t.Helper()
	m = typeText(t, m, testDomain)
	m = press(t, m, "enter")
	m = typeText(t, m, testEmail)
	m = press(t, m, "enter")
	if m.input.field == fieldTailscale {
		m = press(t, m, "enter")
	}
	require.Equal(t, fieldModules, m.input.field)
	return m
}

// fillInputs enters domain and email, keeps the modules, enters the password
// twice, and returns the checks command.
func fillInputs(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	return fromModules(t, toModules(t, m))
}

// fromModules validates the module list and enters the password twice.
// passe.
func fromModules(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	m = press(t, m, "enter")
	m = typeText(t, m, testPassword)
	m = press(t, m, "enter")
	m = typeText(t, m, testPassword)
	return send(t, m, keyMsg("enter"))
}

// mockupChecks: the checks of mockup 6 (port 80 failing).
func mockupChecks() []hostcheck.Result {
	return []hostcheck.Result{
		{ID: "system", Title: "System", Detail: "Ubuntu 26.04 · 4 cores · 7.8 GB RAM · 76 GB free", Status: hostcheck.OK},
		{ID: "conflicts", Title: "Ports and Postgres", Detail: "no Postgres, no service on 80, 5432, 6432, 7400", Status: hostcheck.OK},
		{ID: "docker", Title: "Docker", Detail: "Docker is not installed: I will install it", Status: hostcheck.OK},
		{ID: "dns", Title: "DNS", Detail: "db.example.com points to this server", Status: hostcheck.OK},
		{ID: "port80", Title: "Port 80", Detail: "unreachable from the Internet", Status: hostcheck.Failed, Blocking: true,
			Fix: "Open 80/tcp in your hosting provider's firewall, then press Enter."},
		{ID: "pooler", Title: "Pooler port", Detail: "from your computer, run: nc -vz db.example.com 6432", Status: hostcheck.Pending,
			Fix: "Open 6432/tcp in your hosting provider's firewall (non-blocking check)."},
	}
}

func okChecks() []hostcheck.Result {
	r := mockupChecks()
	r[4] = hostcheck.Result{ID: "port80", Title: "Port 80", Detail: "reachable from the Internet (real test with Let's Encrypt)", Status: hostcheck.OK}
	return r
}

// atChecks brings the model to the checks screen with these results.
func atChecks(t *testing.T, cfg config, results []hostcheck.Result) (Model, tea.Cmd) {
	t.Helper()
	m, cmd := fillInputs(t, newTest(t, cfg))
	require.Equal(t, phaseChecks, m.phase)
	require.NotNil(t, cmd)
	return send(t, m, checksMsg{results})
}

// atInstall brings the model to the install (the pooler received a
// connection, no port to keep); the returned command runs Run.
func atInstall(t *testing.T, cfg config) (Model, tea.Cmd) {
	t.Helper()
	m, cmd := atChecks(t, cfg, okChecks())
	require.NotNil(t, cmd, "the pooler probe starts")
	m, cmd = send(t, m, probeMsg{ip: net.ParseIP("198.51.100.7")})
	m, cmd = throughKeep(t, m, cmd)
	require.Equal(t, phaseInstall, m.phase)
	return m, cmd
}

// throughKeep goes through the search for the ports to keep (firewall checked): the
// command is run and its result handed to the model.
func throughKeep(t *testing.T, m Model, cmd tea.Cmd) (Model, tea.Cmd) {
	t.Helper()
	if m.phase != phaseChecks || !m.prep.fetching {
		return m, cmd
	}
	require.NotNil(t, cmd)
	return send(t, m, cmd())
}

func golden(t *testing.T, name string, m Model) {
	t.Helper()
	got := m.View().Content
	assert.NotContains(t, got, "\x1b", "no ANSI sequence without color")
	for _, l := range strings.Split(got, "\n") {
		assert.LessOrEqual(t, width(l), 80, "line too wide: %q", l)
	}
	assert.NotContains(t, got, testPassword)
	path := filepath.Join("testdata", name+".golden")
	if *update {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(path, []byte(got+"\n"), 0o644))
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "run go test -update to create %s", path)
	assert.Equal(t, string(want), got+"\n")
}

func stepEvents(upTo int) []install.Event {
	details := []string{
		"Docker installed",
		"80 and 6432 open · console local only",
		"for db.example.com (valid until Feb 8, 2027)",
		"Postgres 18 tuned for 7.8 GB of memory · shared_buffers = 2GB · effective_cache_size = 6GB",
		"TLS on port 6432, transaction mode + migrations access",
		"fail2ban watches port 6432",
		"every night around 3:00, kept 14 days",
		"console on 127.0.0.1:7400 · account you@example.com",
	}
	elapsed := []time.Duration{38, 2, 11, 30, 9, 4, 1, 6}
	var evs []install.Event
	for i, title := range install.StepTitles()[:upTo] {
		evs = append(evs,
			install.Event{Kind: install.StepStarted, Step: i + 1, Title: title},
			install.Event{Kind: install.StepDone, Step: i + 1, Title: title, Detail: details[i], Elapsed: elapsed[i] * time.Second})
	}
	return evs
}

func feed(t *testing.T, m Model, evs ...install.Event) Model {
	t.Helper()
	for _, e := range evs {
		m, _ = send(t, m, eventMsg(e))
	}
	return m
}

func TestLabelsMatchSteps(t *testing.T) {
	n := len(install.StepTitles())
	assert.Len(t, pendingLabels, n)
	assert.Len(t, shortLabels, n)
	assert.Len(t, donePrefixes, n)
}

func TestGolden_PreparePort80Failed(t *testing.T) {
	m, cmd := atChecks(t, testConfig(&fakeService{}, &testClock{}), mockupChecks())
	assert.Nil(t, cmd, "a blocking check fails: the pooler probe does not start")
	golden(t, "prepare_port80_failed", m)
}

func TestGolden_ProgressStep4(t *testing.T) {
	clk := &testClock{t: time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)}
	m, _ := atInstall(t, testConfig(&fakeService{}, clk))
	m = feed(t, m, stepEvents(3)...)
	m = feed(t, m,
		install.Event{Kind: install.StepStarted, Step: 4, Title: "Postgres"},
		install.Event{Kind: install.StepDetail, Step: 4, Title: "Postgres", Detail: "shared_buffers = 2GB · effective_cache_size = 6GB"})
	clk.t = clk.t.Add(14 * time.Second)
	golden(t, "progress_step4", m)
}

func TestGolden_FailedDiskFull(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m = feed(t, m, stepEvents(3)...)
	se := &install.StepError{
		Cause: "The container did not start: the disk is full (0.3 GB free).",
		Fix:   "Free at least 5 GB, for example: sudo journalctl --vacuum-size=200M for the whole system journal.",
		Log:   install.LogPath,
	}
	m = feed(t, m,
		install.Event{Kind: install.StepStarted, Step: 4, Title: "Postgres"},
		install.Event{Kind: install.StepFailed, Step: 4, Title: "Postgres", Err: se})
	m, cmd := send(t, m, runMsg{err: se})
	assert.Equal(t, phaseFailed, m.phase)
	assertQuit(t, cmd)
	golden(t, "failed_disk_full", m)
}

func TestGolden_DoneTailscale(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m = feed(t, m, stepEvents(8)...)
	m = feed(t, m, install.Event{Kind: install.Finished, Elapsed: 161 * time.Second})
	m, cmd := send(t, m, runMsg{sum: install.Summary{
		Elapsed:      161 * time.Second,
		SSHCommand:   "ssh -L 7400:127.0.0.1:7400 admin@203.0.113.10",
		ConsoleURL:   "http://localhost:7400",
		TailscaleURL: "http://100.64.0.10:7400",
		AdminEmail:   testEmail,
		LogDir:       install.LogDir,
	}})
	assert.Equal(t, phaseDone, m.phase)
	assertQuit(t, cmd)
	golden(t, "done_tailscale", m)
	assert.NotContains(t, m.render(), "Update")
}

func TestDone_AdminExisted(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail, ConsoleURL: "http://localhost:7400"}})
	v := m.render()
	assert.Contains(t, v, "you@example.com · password chosen in step 1")
	assert.NotContains(t, v, "Tailscale detected")

	m, _ = atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail, AdminExisted: true}})
	// The line is cut at 80 columns.
	assert.Contains(t, flat(m.render()), "you@example.com · account already exists, password unchanged")
}

func assertQuit(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	require.NotNil(t, cmd)
	_, ok := cmd().(tea.QuitMsg)
	assert.True(t, ok, "the program ends")
}

// Enter runs again only the failed checks: the others stay
// ✓ and are not asked again.
func TestEnterRechecks(t *testing.T) {
	svc := &fakeService{recheck: okChecks()}
	m, _ := atChecks(t, testConfig(svc, &testClock{}), mockupChecks())

	m, cmd := send(t, m, keyMsg("enter"))
	require.NotNil(t, cmd)
	assert.Equal(t, map[int]bool{checkPort80: true}, m.prep.rechecking)
	v := m.render()
	assert.Contains(t, v, "  ✓ System")
	assert.Contains(t, v, "  ✓ DNS")
	assert.Contains(t, v, "  ⠼ Port 80")
	assert.NotContains(t, v, "→ Open 80/tcp", "no action under a check in progress")

	msg := cmd()
	assert.Equal(t, 0, svc.checkCalls, "Checks is not run again: only Recheck")
	assert.Equal(t, mockupChecks(), svc.gotPrev, "Recheck receives the previous results")
	m, cmd = send(t, m, msg)
	assert.Contains(t, m.render(), "  ✓ Port 80")
	assert.NotNil(t, cmd, "all is good: the pooler probe starts")
	assert.Contains(t, m.render(), "Pooler port")
	assert.Contains(t, m.render(), "[p] skip")

	// Nothing is failing: Enter runs nothing again.
	_, cmd = send(t, m, keyMsg("enter"))
	assert.Nil(t, cmd)
}

func TestPasswordMismatch(t *testing.T) {
	m := newTest(t, testConfig(&fakeService{}, &testClock{}))
	m = typeText(t, m, testDomain)
	m = press(t, m, "enter")
	m = typeText(t, m, testEmail)
	m = press(t, m, "enter", "enter")
	m = typeText(t, m, testPassword)
	m = press(t, m, "enter")
	m = typeText(t, m, testPassword+"x")
	m, cmd := send(t, m, keyMsg("enter"))

	assert.Equal(t, phaseInput, m.phase)
	assert.Equal(t, fieldPassword, m.input.field, "back to the first entry")
	assert.Empty(t, m.input.password.Value())
	assert.Empty(t, m.input.confirm.Value())
	assert.Contains(t, m.render(), "The two passwords do not match.")
	_ = cmd

	// The next input clears the message.
	m = typeText(t, m, "a")
	assert.NotContains(t, m.render(), "The two passwords do not match.")
}

func TestPasswordTooShortAndInvalidFields(t *testing.T) {
	m := newTest(t, testConfig(&fakeService{}, &testClock{}))
	m = typeText(t, m, "pasundomaine")
	m = press(t, m, "enter")
	assert.Equal(t, fieldDomain, m.input.field)
	assert.Contains(t, m.render(), "Invalid domain name")

	m = newTest(t, testConfig(&fakeService{}, &testClock{}))
	m = typeText(t, m, testDomain)
	m = press(t, m, "enter")
	m = typeText(t, m, "not-an-email")
	m = press(t, m, "enter")
	assert.Equal(t, fieldEmail, m.input.field)
	assert.Contains(t, m.render(), "Invalid email address")

	m = typeText(t, m, "@example.com")
	m = press(t, m, "enter", "enter")
	m = typeText(t, m, "court")
	m = press(t, m, "enter")
	assert.Equal(t, fieldPassword, m.input.field)
	assert.Contains(t, m.render(), "Password too short: 12 characters minimum.")
}

func TestDefaultsPrefilled(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.defaults.Domain, cfg.defaults.Email, cfg.defaults.AdminEmail = testDomain, testEmail, "admin@example.com"
	m := newTest(t, cfg)
	m = press(t, m, "enter", "enter", "enter")
	assert.Equal(t, fieldPassword, m.input.field)
	in := m.inputs(false)
	assert.Equal(t, testDomain, in.Domain)
	assert.Equal(t, "admin@example.com", in.AdminEmail, "email kept: the administrator account kept too")
}

// The default answer is yes on a first install, and the choice
// kept on resume; the prompt shows this default.
func TestTailscaleQuestion(t *testing.T) {
	for _, c := range []struct {
		name      string
		tsDefault bool
		key       string
		prompt    string
		want      bool
	}{
		{"first run, Enter", true, "enter", "[Y/n]", true},
		{"first run, n", true, "n", "[Y/n]", false},
		{"resume without Tailscale, Enter", false, "enter", "[y/N]", false},
		{"resume without Tailscale, y", false, "y", "[y/N]", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := testConfig(&fakeService{}, &testClock{})
			cfg.askTailscale, cfg.tsDefault = true, c.tsDefault
			m := newTest(t, cfg)
			m = typeText(t, m, testDomain)
			m = press(t, m, "enter")
			m = typeText(t, m, testEmail)
			m = press(t, m, "enter")
			assert.Equal(t, fieldTailscale, m.input.field)
			assert.Equal(t, phaseInput, m.phase)
			assert.Contains(t, m.render(), "Also make the console reachable over Tailscale (100.64.0.10)? "+c.prompt)
			m, _ = send(t, m, keyMsg(c.key))
			assert.Equal(t, fieldModules, m.input.field, "then the modules")
			assert.Equal(t, c.want, m.inputs(false).UseTailscale)
			m, cmd := fromModules(t, m)
			assert.Equal(t, phaseChecks, m.phase)
			assert.NotNil(t, cmd)
			assert.Equal(t, c.want, m.inputs(false).UseTailscale)
		})
	}

	// Without Tailscale detected (or with an option), no question.
	m, _ := fillInputs(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
	assert.Equal(t, phaseChecks, m.phase)
}

// The default of the question comes from the state: yes without an install
// started, otherwise the choice kept (like the text mode).
func TestRun_TailscaleDefaultFromState(t *testing.T) {
	for _, c := range []struct {
		name  string
		state string
		want  bool
	}{
		{"first run", "", true},
		{"resume, Tailscale refused", `{"version":1,"inputs":{"domain":"db.example.com","email":"you@example.com","adminEmail":"you@example.com","poolerPort":6432,"useTailscale":false},"done":{"1":"2026-11-11T10:00:00Z"}}`, false},
		{"resume, Tailscale chosen", `{"version":1,"inputs":{"domain":"db.example.com","email":"you@example.com","adminEmail":"you@example.com","poolerPort":6432,"useTailscale":true},"done":{"1":"2026-11-11T10:00:00Z"}}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			inst, _, root := newRunInstaller(t, true)
			if c.state != "" {
				require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(install.StatePath)), 0o711))
				require.NoError(t, os.WriteFile(filepath.Join(root, install.StatePath), []byte(c.state), 0o600))
			}
			cfg, err := prepareConfig(context.Background(), inst, install.Inputs{PoolerPort: install.DefaultPoolerPort}, nil)
			require.NoError(t, err)
			assert.True(t, cfg.askTailscale)
			assert.Equal(t, c.want, cfg.tsDefault)
		})
	}
}

// No install as long as a blocking check fails: [p] skips
// only the pooler port.
func TestNoInstallWhileBlocked(t *testing.T) {
	svc := &fakeService{}
	m, _ := atChecks(t, testConfig(svc, &testClock{}), mockupChecks())
	m, cmd := send(t, m, keyMsg("p"))
	assert.Nil(t, cmd)
	assert.Equal(t, phaseChecks, m.phase)
	assert.NotContains(t, m.render(), "Pooler port")
	m, cmd = send(t, m, probeMsg{ip: net.ParseIP("198.51.100.7")})
	assert.Nil(t, cmd)
	assert.Equal(t, phaseChecks, m.phase)
	assert.Empty(t, svc.gotRun)
}

func TestSkipPooler(t *testing.T) {
	svc := &fakeService{}
	m, cmd := atChecks(t, testConfig(svc, &testClock{}), okChecks())
	require.NotNil(t, cmd)
	assert.True(t, m.prep.probing)
	assert.Contains(t, m.render(), "  ⠼ Pooler port       from your computer, run: nc -vz db.example.com 6432")

	// The probe is running: [p] stops it, then the install starts.
	m, cmd = send(t, m, keyMsg("p"))
	assert.Nil(t, cmd)
	assert.True(t, m.prep.skipping)
	m, cmd = send(t, m, probeMsg{err: context.Canceled})
	m, cmd = throughKeep(t, m, cmd)
	require.Equal(t, phaseInstall, m.phase)
	require.NotNil(t, cmd)
	_, isRun := cmd().(runMsg)
	assert.True(t, isRun)
	require.Len(t, svc.gotRun, 1)
	assert.Equal(t, testPassword, svc.gotRun[0].AdminPassword)
	assert.Equal(t, testDomain, svc.gotRun[0].Domain)
	assert.Empty(t, m.input.password.Value(), "the model does not keep the password")
	assert.Empty(t, m.input.confirm.Value())
}

func TestProbeStartsAndStops(t *testing.T) {
	started := make(chan int, 1)
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.probe = func(ctx context.Context, port int, _ bool) (net.IP, error) {
		started <- port
		<-ctx.Done()
		return nil, ctx.Err()
	}
	m, cmd := atChecks(t, cfg, okChecks())
	require.NotNil(t, cmd)
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	assert.Equal(t, 6432, <-started)
	m, _ = send(t, m, keyMsg("p"))
	msg := <-got // [p] canceled the listening
	m, cmd = send(t, m, msg)
	m, cmd = throughKeep(t, m, cmd)
	assert.Equal(t, phaseInstall, m.phase)
	assert.NotNil(t, cmd)
}

// On a reinstall or a resume after step 5, PgBouncer holds the port: the
// listening fails, the screen says why and Enter continues (the user's nc
// reaches PgBouncer and cannot turn the check green).
func TestProbeListenFailsKeepsCheck(t *testing.T) {
	m, _ := atChecks(t, testConfig(&fakeService{}, &testClock{}), okChecks())
	m, cmd := send(t, m, probeMsg{err: errors.New("listening on port 6432 failed: address already in use")})
	assert.Nil(t, cmd)
	assert.Equal(t, phaseChecks, m.phase)
	v := m.render()
	assert.Contains(t, v, "  ○ Pooler port       port 6432 is already in use (Basalith's pooler on a\n")
	assert.Contains(t, v, "if nc -vz db.example.com 6432 succeeds from")
	assert.NotContains(t, v, "address already in use")
	assert.Contains(t, v, "[Enter] continue")
	m, cmd = send(t, m, keyMsg("enter"))
	m, cmd = throughKeep(t, m, cmd)
	assert.Equal(t, phaseInstall, m.phase)
	assert.NotNil(t, cmd)
}

func TestProbeListenFailsSkipStillWorks(t *testing.T) {
	m, _ := atChecks(t, testConfig(&fakeService{}, &testClock{}), okChecks())
	m, _ = send(t, m, probeMsg{err: errors.New("address already in use")})
	m, cmd := send(t, m, keyMsg("p"))
	m, cmd = throughKeep(t, m, cmd)
	assert.Equal(t, phaseInstall, m.phase)
	assert.NotNil(t, cmd)
}

func TestCtrlCDuringInstallCancels(t *testing.T) {
	svc := &fakeService{run: func(ctx context.Context, _ install.Inputs) (install.Summary, error) {
		<-ctx.Done()
		return install.Summary{}, ctx.Err()
	}}
	m, cmd := atInstall(t, testConfig(svc, &testClock{}))
	m = feed(t, m, stepEvents(3)...)
	m = feed(t, m, install.Event{Kind: install.StepStarted, Step: 4, Title: "Postgres"})
	got := make(chan tea.Msg, 1)
	// cmd is reassigned further down: the goroutine keeps its own copy.
	run := cmd
	go func() { got <- run() }()

	m, _ = send(t, m, keyMsg("q"))
	assert.Equal(t, phaseInstall, m.phase, "q does not interrupt the install")
	m, cmd = send(t, m, keyMsg("ctrl+c"))
	assert.Equal(t, phaseCancelling, m.phase)
	assert.Nil(t, cmd, "we wait for Run to return")
	assert.Contains(t, m.render(), "Canceling")

	m, cmd = send(t, m, <-got)
	assert.Equal(t, phaseCancelled, m.phase)
	assertQuit(t, cmd)
	v := m.render()
	assert.Contains(t, v, "Postgres 18: canceled")
	assert.Contains(t, v, "Canceled: run \"sudo basalith install\" again")
	assert.NotContains(t, v, "✗")
	assert.NotContains(t, v, "Full log")
}

// The last events can arrive after the result of Run.
func TestFinishWaitsForLastEvent(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.events = make(chan install.Event)
	m, _ := atInstall(t, cfg)
	se := &install.StepError{Cause: "Breakdown.", Fix: "Repair."}
	m, cmd := send(t, m, runMsg{err: se})
	assert.Equal(t, phaseInstall, m.phase)
	assert.Nil(t, cmd)
	m, cmd = send(t, m, eventMsg{Kind: install.StepFailed, Step: 2, Title: "Firewall", Err: se})
	assert.Equal(t, phaseFailed, m.phase)
	require.NotNil(t, cmd)
	assert.Contains(t, m.render(), "✗ Firewall")

	m, _ = atInstall(t, cfg)
	m, cmd = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail}})
	assert.Nil(t, cmd)
	m, _ = send(t, m, eventMsg{Kind: install.Finished})
	assert.Equal(t, phaseDone, m.phase)
}

// A failure from before step 1 (step 0, "Preparation"): no step
// finished.
func TestPrepFailure(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	se := &install.StepError{Cause: "The install that was started is for other.example.com.",
		Fix: "Run \"sudo basalith install --domain other.example.com\" again.", Log: install.LogPath}
	m = feed(t, m, install.Event{Kind: install.StepFailed, Step: 0, Title: install.PrepTitle, Err: se})
	m, _ = send(t, m, runMsg{err: se})
	require.Equal(t, phaseFailed, m.phase)
	v := m.render()
	assert.Contains(t, v, "  ✗ Preparation\n      The install that was started is for other.example.com.\n      → Run \"sudo basalith install --domain other.example.com\" again.")
	assert.Contains(t, v, "Full log: /var/log/basalith/install.log")
	assert.Contains(t, v, install.RelaunchLine(0))
}

func TestLogKey(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.readLog = func() []string { return []string{"== Step 1/8: Docker", "   docker version"} }
	m, _ := atInstall(t, cfg)
	m, cmd := send(t, m, keyMsg("l"))
	require.NotNil(t, cmd)
	m, _ = send(t, m, cmd())
	v := m.render()
	assert.Contains(t, v, "Detailed log  /var/log/basalith/install.log")
	assert.Contains(t, v, "    == Step 1/8: Docker")
	assert.Contains(t, v, "[l] hide the log")
	m, _ = send(t, m, keyMsg("l"))
	assert.NotContains(t, m.render(), "Detailed log")
}

func TestTail_Last20Lines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "install.log")
	var b strings.Builder
	for i := 1; i <= 30; i++ {
		b.WriteString("line " + strconv.Itoa(i) + "\n")
	}
	require.NoError(t, os.WriteFile(p, []byte(b.String()), 0o600))
	got := tail(p, logLines)
	require.Len(t, got, 20)
	assert.Equal(t, "line 11", got[0])
	assert.Equal(t, "line 30", got[19])
}

// The password does not appear in any screen rendered by the tests.
func TestPasswordNeverShown(t *testing.T) {
	views = nil
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	_ = m

	// The error screens too: different passwords, then too short.
	const other, short = "another-secret-password", "short-sec"
	m = newTest(t, testConfig(&fakeService{}, &testClock{}))
	m = typeText(t, m, testDomain)
	m = press(t, m, "enter")
	m = typeText(t, m, testEmail)
	m = press(t, m, "enter", "enter")
	m = typeText(t, m, testPassword)
	m = press(t, m, "enter")
	m = typeText(t, m, other)
	m = press(t, m, "enter")
	require.Contains(t, m.render(), msgMismatch)
	m = typeText(t, m, short)
	m = press(t, m, "enter")
	require.Contains(t, m.render(), msgTooShort)

	require.NotEmpty(t, views)
	for _, v := range views {
		for _, secret := range []string{testPassword, other, short} {
			require.NotContains(t, v, secret)
			require.NotContains(t, v, secret[:6])
		}
	}
	entries, err := os.ReadDir("testdata")
	require.NoError(t, err)
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join("testdata", e.Name()))
		require.NoError(t, err)
		assert.NotContains(t, string(data), testPassword, e.Name())
	}
}

// NO_COLOR: newStyles(false) produces no ANSI sequence, on any
// screen, input field included.
func TestNoColor(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.styles = newStyles(false)
	cfg.askTailscale = true
	var screens []string
	render := func(m Model) { screens = append(screens, m.render()) }

	m := newTest(t, cfg)
	render(m) // empty field, with the example text
	m = typeText(t, m, testDomain)
	render(m)
	m = press(t, m, "enter")
	m = typeText(t, m, testEmail)
	m = press(t, m, "enter")
	render(m) // question Tailscale
	m = press(t, m, "enter")
	render(m) // modules
	m = press(t, m, "space")
	render(m) // certificate unchecked
	m = press(t, m, "enter")
	render(m) // provided certificate
	m = typeText(t, m, "/etc/ssl/fullchain.pem")
	m = press(t, m, "enter")
	m = typeText(t, m, "/etc/ssl/privkey.pem")
	m = press(t, m, "enter")
	m = typeText(t, m, "court")
	m = press(t, m, "enter")
	render(m) // error
	m = typeText(t, m, testPassword)
	m = press(t, m, "enter")
	m = typeText(t, m, testPassword)
	m, _ = send(t, m, keyMsg("enter"))
	m, _ = send(t, m, checksMsg{mockupChecks()})
	render(m)

	cfg.askTailscale = false
	p, _ := atInstall(t, cfg)
	p = feed(t, p, stepEvents(3)...)
	p = feed(t, p, install.Event{Kind: install.StepStarted, Step: 4, Title: "Postgres"},
		install.Event{Kind: install.StepDetail, Step: 4, Detail: "shared_buffers = 2GB"})
	render(p)
	f, _ := send(t, p, eventMsg{Kind: install.StepFailed, Step: 4, Err: &install.StepError{Cause: "Breakdown.", Fix: "Repair."}})
	f, _ = send(t, f, runMsg{err: &install.StepError{Cause: "Panne."}})
	render(f)
	d, _ := send(t, p, runMsg{sum: install.Summary{AdminEmail: testEmail, TailscaleURL: "http://100.64.0.10:7400"}})
	render(d)
	d, _ = send(t, p, runMsg{sum: install.Summary{ConsoleOff: true, ProvidedCert: true}})
	render(d)
	c, _ := send(t, p, keyMsg("ctrl+c"))
	render(c)
	c, _ = send(t, c, keyMsg("ctrl+c"))
	render(c)

	for i, v := range screens {
		assert.NotContains(t, v, "\x1b", "screen %d:\n%s", i, v)
	}
	// With color, the styles do produce sequences.
	assert.Contains(t, newStyles(true).ok.Render("✓"), "\x1b")
}

// Second Ctrl-C during the cancellation: forced stop, without waiting for Run.
func TestSecondCtrlCForcesQuit(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m = feed(t, m, stepEvents(3)...)
	m = feed(t, m, install.Event{Kind: install.StepStarted, Step: 4, Title: "Postgres"})
	m, _ = send(t, m, keyMsg("ctrl+c"))
	require.Equal(t, phaseCancelling, m.phase)
	m, cmd := send(t, m, keyMsg("ctrl+c"))
	assert.Equal(t, phaseForced, m.phase)
	assertQuit(t, cmd)
	v := m.render()
	assert.Contains(t, strings.Join(strings.Fields(v), " "), msgForced)
	assert.Equal(t, "Forced stop: the step in progress may be incomplete. Run \"sudo basalith install\" again.", msgForced)
	assert.NotContains(t, v, "✗")
}

// sendInputs enters everything in the real program.
func sendInputs(p *tea.Program) {
	for _, s := range []string{testDomain, "\r", testEmail, "\r", "\r", testPassword, "\r", testPassword, "\r"} {
		if s == "\r" {
			p.Send(keyMsg("enter"))
			continue
		}
		for _, r := range s {
			p.Send(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
}

var noTerminal = []tea.ProgramOption{tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithWindowSize(80, 40)}

// runWithin runs runModel and fails after 10 s.
func runWithin(t *testing.T, ctx context.Context, m Model, out io.Writer, onStart func(*tea.Program)) error {
	t.Helper()
	errc := make(chan error, 1)
	go func() { errc <- runModel(ctx, m, out, onStart, noTerminal...) }()
	select {
	case err := <-errc:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("runModel does not return")
		return nil
	}
}

// q during the checks: runModel returns only once the
// checks goroutine has finished (the port 80 test cleans up its
// temporary directory).
func TestRunModel_QuitDuringChecksWaitsForChecks(t *testing.T) {
	entered := make(chan struct{})
	var returned atomic.Bool
	svc := &checksBlocking{entered: entered, returned: &returned}
	cfg := testConfig(svc, &testClock{t: time.Now()})
	cfg.animate = true
	err := runWithin(t, context.Background(), newModel(context.Background(), cfg), io.Discard, func(p *tea.Program) {
		sendInputs(p)
		<-entered
		p.Send(keyMsg("q"))
	})
	assert.ErrorIs(t, err, ErrAborted)
	assert.True(t, returned.Load(), "Checks had finished before the return")
}

type checksBlocking struct {
	fakeService
	entered  chan struct{}
	returned *atomic.Bool
}

func (c *checksBlocking) Checks(ctx context.Context, _ install.Inputs) []hostcheck.Result {
	close(c.entered)
	<-ctx.Done()
	time.Sleep(50 * time.Millisecond) // the cleanup of the port 80 test
	c.returned.Store(true)
	return nil
}

// endToEnd prepares a service whose Run does steps 1 to 3 then starts
// the 4th; release unblocks the rest.
func endToEnd(t *testing.T, honorCtx bool) (config, chan struct{}, chan struct{}) {
	t.Helper()
	events := make(chan install.Event)
	started, release := make(chan struct{}), make(chan struct{})
	svc := &fakeService{checks: okChecks()}
	svc.run = func(ctx context.Context, _ install.Inputs) (install.Summary, error) {
		// The final StepDetail serves as a witness: waitEvent is run again only after
		// Update has handled the previous event, so this send only
		// goes through once step 4 is marked "in progress" in the model.
		// Without it, canceling right after could render the final screen before
		// the StepStarted of step 4 is applied.
		for _, e := range append(stepEvents(3),
			install.Event{Kind: install.StepStarted, Step: 4, Title: "Postgres"},
			install.Event{Kind: install.StepDetail, Step: 4, Title: "Postgres", Detail: "starting"}) {
			events <- e
		}
		close(started)
		if honorCtx {
			<-ctx.Done()
			return install.Summary{}, ctx.Err()
		}
		<-release
		return install.Summary{}, ctx.Err()
	}
	cfg := testConfig(svc, &testClock{t: time.Now()})
	cfg.events, cfg.animate = events, true
	cfg.probe = func(context.Context, int, bool) (net.IP, error) { return net.ParseIP("198.51.100.7"), nil }
	return cfg, started, release
}

// Context canceled during the install (SIGTERM): Run is canceled,
// runModel returns ErrCancelled and the final screen says "canceled", without ✗.
func TestRunModel_ContextCancelledDuringInstall(t *testing.T) {
	cfg, started, _ := endToEnd(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out strings.Builder
	err := runWithin(t, ctx, newModel(ctx, cfg), &out, func(p *tea.Program) {
		sendInputs(p)
		<-started
		cancel()
	})
	assert.ErrorIs(t, err, ErrCancelled)
	assert.Contains(t, out.String(), "Postgres 18: canceled")
	assert.Contains(t, out.String(), "Canceled: run \"sudo basalith install\" again")
	assert.NotContains(t, out.String(), "✗")
}

// Second Ctrl-C: runModel returns without waiting for Run.
func TestRunModel_ForcedQuitDoesNotWait(t *testing.T) {
	cfg, started, release := endToEnd(t, false)
	defer close(release)
	var out strings.Builder
	err := runWithin(t, context.Background(), newModel(context.Background(), cfg), &out, func(p *tea.Program) {
		sendInputs(p)
		<-started
		p.Send(keyMsg("ctrl+c"))
		p.Send(keyMsg("ctrl+c"))
	})
	assert.ErrorIs(t, err, ErrCancelled)
	assert.Contains(t, out.String(), "Forced stop")
}

// The real tui.Run, context already canceled: we quit before the install,
// nothing is touched, no ✗.
func TestRun_CancelledContext(t *testing.T) {
	inst, fake, root := newRunInstaller(t, false)
	before := tree(t, root)
	var out strings.Builder
	oldOut, oldOpts := stdout, programOptions
	stdout, programOptions = &out, noTerminal
	t.Cleanup(func() { stdout, programOptions = oldOut, oldOpts })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	errc := make(chan error, 1)
	go func() {
		errc <- Run(ctx, inst, install.Inputs{Domain: testDomain, Email: testEmail, PoolerPort: 6432}, nil)
	}()
	select {
	case err := <-errc:
		assert.ErrorIs(t, err, ErrAborted)
	case <-time.After(10 * time.Second):
		t.Fatal("Run does not return")
	}
	assert.NotContains(t, out.String(), "✗")
	for _, l := range fake.Lines() {
		assert.True(t, strings.HasPrefix(l, "tailscale status"), "only allowed command: %s", l)
	}
	assert.Equal(t, before, tree(t, root))
}

// Real checks (installer and fake runner), then q or Ctrl-C:
// no command that changes the machine, no file written.
func TestQuitBeforeInstallTouchesNothing(t *testing.T) {
	readOnly := []string{"ss ", "dpkg-query ", "systemctl is-active ", "docker ps ", "docker version ", "docker --version", "tailscale status"}

	t.Run("ctrl+c during the input", func(t *testing.T) {
		inst, fake, root := newRunInstaller(t, false)
		before := tree(t, root)
		m := newTest(t, testConfig(inst, &testClock{}))
		m = typeText(t, m, testDomain)
		m, cmd := send(t, m, keyMsg("ctrl+c"))
		assert.Equal(t, phaseAborted, m.phase)
		assertQuit(t, cmd)
		assert.Empty(t, fake.Lines(), "no command")
		assert.Equal(t, before, tree(t, root))
	})

	t.Run("q after the checks", func(t *testing.T) {
		inst, fake, root := newRunInstaller(t, false)
		before := tree(t, root)
		m, cmd := fillInputs(t, newTest(t, testConfig(inst, &testClock{})))
		require.NotNil(t, cmd)
		m, cmd = send(t, m, cmd()) // the real checks
		assert.Nil(t, cmd, "DNS failed: no probe")
		require.True(t, m.prep.blocked())
		assert.Contains(t, m.render(), "✗ DNS")

		m, cmd = send(t, m, keyMsg("q"))
		assert.Equal(t, phaseAborted, m.phase)
		assertQuit(t, cmd)
		require.NotEmpty(t, fake.Lines())
		for _, l := range fake.Lines() {
			ok := false
			for _, p := range readOnly {
				ok = ok || strings.HasPrefix(l, p)
			}
			assert.True(t, ok, "command that is not read-only: %s", l)
		}
		assert.Equal(t, before, tree(t, root), "no file created or modified")
		_, err := os.Stat(filepath.Join(root, install.StatePath))
		assert.True(t, errors.Is(err, fs.ErrNotExist))
	})
}

// newRunInstaller: a real Installer on a fake runner that answers
// "missing" to everything (except Tailscale if tailscale), a temporary
// tree, a DNS without a record.
func newRunInstaller(t *testing.T, tailscale bool) (*install.Installer, *systemtest.Fake, string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "etc"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "etc/os-release"),
		[]byte("ID=ubuntu\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\n"), 0o644))
	fake := systemtest.New(t)
	fake.On("", system.Result{}, errors.New("absent"))
	if tailscale {
		fake.On("tailscale status", system.Result{Stdout: []byte(`{"BackendState":"Running","Self":{"DNSName":"vps.ts.net.","TailscaleIPs":["100.64.0.10"]}}`)}, nil)
	}
	files := system.Files{Root: root}
	inst := &install.Installer{
		Runner: fake,
		Files:  files,
		Host: hostcheck.Host{
			Runner: fake, Files: files,
			Resolver: noRecords{},
			Interfaces: func() ([]net.Addr, error) {
				return []net.Addr{&net.IPNet{IP: net.ParseIP("203.0.113.10"), Mask: net.CIDRMask(24, 32)}}, nil
			},
			Resources: func() (int, uint64, uint64, string, error) { return 4, 8 << 30, 76 << 30, "amd64", nil },
		},
	}
	return inst, fake, root
}

type noRecords struct{}

func (noRecords) LookupIP(context.Context, string, string) ([]net.IP, error) {
	return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
}

func tree(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		paths = append(paths, p+" "+info.Mode().String()+" "+strconv.FormatInt(info.Size(), 10))
		return nil
	}))
	sort.Strings(paths)
	return paths
}

// The real Bubble Tea program, without a terminal: input, checks,
// pooler probe, then Run which sends its events on the channel, like
// the installer.
func TestProgram_EndToEnd(t *testing.T) {
	events := make(chan install.Event)
	svc := &fakeService{checks: okChecks()}
	svc.run = func(ctx context.Context, in install.Inputs) (install.Summary, error) {
		for _, e := range append(stepEvents(8), install.Event{Kind: install.Finished, Elapsed: time.Minute}) {
			select {
			case events <- e:
			case <-ctx.Done():
				return install.Summary{}, ctx.Err()
			}
		}
		return install.Summary{AdminEmail: in.AdminEmail, ConsoleURL: "http://localhost:7400"}, nil
	}
	cfg := testConfig(svc, &testClock{t: time.Now()})
	cfg.events = events
	cfg.animate = true
	cfg.probe = func(context.Context, int, bool) (net.IP, error) { return net.ParseIP("198.51.100.7"), nil }

	p := tea.NewProgram(newModel(context.Background(), cfg),
		tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignalHandler(), tea.WithWindowSize(80, 40))
	go sendInputs(p)
	done := make(chan struct{})
	var final tea.Model
	var err error
	go func() {
		final, err = p.Run()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		p.Kill()
		t.Fatal("the program did not finish")
	}
	require.NoError(t, err)
	fm := final.(Model)
	assert.Equal(t, phaseDone, fm.phase)
	assert.Equal(t, 8, fm.prog.done)
	require.Len(t, svc.gotRun, 1)
	assert.Equal(t, testPassword, svc.gotRun[0].AdminPassword)
	assert.Contains(t, fm.render(), "✓ Basalith is installed.")
}

// A check that ignores its context (lego.NewClient does not take one) does not
// block the exit: the wait is bounded, then a message says so (T14).
func TestRunModel_QuitDuringStuckCheckIsBounded(t *testing.T) {
	defer setPrepWaitTimeout(100 * time.Millisecond)()
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	svc := &checksStuck{entered: entered, release: release}
	cfg := testConfig(svc, &testClock{t: time.Now()})
	cfg.animate = true
	var out bytes.Buffer
	start := time.Now()
	err := runWithin(t, context.Background(), newModel(context.Background(), cfg), &out, func(p *tea.Program) {
		sendInputs(p)
		<-entered
		p.Send(keyMsg("q"))
	})
	assert.ErrorIs(t, err, ErrAborted)
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.Contains(t, out.String(), "A check did not stop in time: nothing was changed.")
}

type checksStuck struct {
	fakeService
	entered, release chan struct{}
}

func (c *checksStuck) Checks(context.Context, install.Inputs) []hostcheck.Result {
	close(c.entered)
	<-c.release // ignores the context
	return nil
}

func setPrepWaitTimeout(d time.Duration) (restore func()) {
	old := prepWaitTimeout
	prepWaitTimeout = d
	return func() { prepWaitTimeout = old }
}

// moduleRow is the line of a module in the list.
func moduleRow(n modules.Name, on bool) string {
	mark := "[ ]"
	if on {
		mark = "[x]"
	}
	return mark + " " + string(n) + "  " + modules.Describe(n).WhenOn
}

// flat puts a screen on one line: the cut texts come back whole,
// the spaces inside a line are kept.
func flat(v string) string {
	var parts []string
	for _, l := range strings.Split(v, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			parts = append(parts, l)
		}
	}
	return strings.Join(parts, " ")
}

// atModule brings the list cursor to module n.
func atModule(t *testing.T, m Model, n modules.Name) Model {
	t.Helper()
	for i, x := range modules.All() {
		if x == n {
			for m.input.cursor < i {
				m = press(t, m, "down")
			}
			for m.input.cursor > i {
				m = press(t, m, "up")
			}
			require.Equal(t, i, m.input.cursor)
			return m
		}
	}
	t.Fatalf("unknown module %s", n)
	return m
}

func TestModules_AllCheckedExceptAlerts(t *testing.T) {
	m := toModules(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
	v := flat(m.render())
	assert.Contains(t, m.render(), "[x] certificate  Let's Encrypt on port 80, renewed twice a day")
	for _, n := range modules.All() {
		assert.Contains(t, v, moduleRow(n, n != modules.Alerts && n != modules.Cache))
	}
	in := m.inputs(false)
	assert.Equal(t, []modules.Name{modules.Cache}, in.Without, "the cache is opt-in")
	assert.ElementsMatch(t, []modules.Name{modules.Certificate, modules.Firewall, modules.Protection, modules.Backups, modules.Console, modules.Updates}, in.With)
}

// An unchecked module shows what the user takes care of.
func TestModules_UncheckShowsUserMustDo(t *testing.T) {
	m := toModules(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
	m = atModule(t, m, modules.Backups)
	assert.NotContains(t, flat(m.render()), modules.Describe(modules.Backups).UserMustDo)
	m = press(t, m, "space")
	v := flat(m.render())
	assert.Contains(t, v, moduleRow(modules.Backups, false))
	assert.Contains(t, v, moduleRow(modules.Backups, false)+" "+modules.Describe(modules.Backups).UserMustDo)
	m = press(t, m, "space")
	assert.Contains(t, flat(m.render()), moduleRow(modules.Backups, true))
}

func TestModules_UncheckCertificateAsksPaths(t *testing.T) {
	svc := &fakeService{}
	m := toModules(t, newTest(t, testConfig(svc, &testClock{})))
	m = press(t, m, "space")
	assert.Contains(t, flat(m.render()), modules.Describe(modules.Certificate).UserMustDo)
	m = press(t, m, "enter")
	require.Equal(t, fieldCert, m.input.field)
	assert.Contains(t, m.render(), "Full certificate (fullchain.pem)")

	// An empty path is refused.
	m = press(t, m, "enter")
	assert.Equal(t, fieldCert, m.input.field)

	m = typeText(t, m, "/etc/ssl/fullchain.pem")
	m = press(t, m, "enter")
	require.Equal(t, fieldKey, m.input.field)
	assert.Contains(t, m.render(), "Key (privkey.pem)")
	m = typeText(t, m, "/etc/ssl/privkey.pem")
	m = press(t, m, "enter")
	require.Equal(t, fieldPassword, m.input.field, "the console stays checked: the password is asked for")

	in := m.inputs(false)
	assert.Equal(t, []modules.Name{modules.Certificate, modules.Cache}, in.Without)
	assert.Equal(t, "/etc/ssl/fullchain.pem", in.CertFile)
	assert.Equal(t, "/etc/ssl/privkey.pem", in.KeyFile)

	m = typeText(t, m, testPassword)
	m = press(t, m, "enter")
	m = typeText(t, m, testPassword)
	m, _ = send(t, m, keyMsg("enter"))
	require.Equal(t, phaseChecks, m.phase)
	v := m.render()
	assert.Contains(t, v, "Provided certificate", "title of no. 5 before the result")
	assert.NotContains(t, v, "Port 80")
	assert.NotContains(t, v, "80/tcp", "no port 80 instruction without the certificate module")
	assert.Contains(t, v, "6432/tcp", "the pooler instruction stays")
}

// No. 5 "Provided certificate" failing blocks: its detail and its action
// are visible, nothing is run.
func TestChecks_ProvidedCertFailureBlocks(t *testing.T) {
	svc := &fakeService{}
	cfg := testConfig(svc, &testClock{})
	cfg.modules[modules.Certificate] = false
	results := okChecks()
	results[checkPort80] = hostcheck.Result{ID: "provided-cert", Title: "Provided certificate", Status: hostcheck.Failed, Blocking: true,
		Detail: "the certificate does not cover db.example.com", Fix: "Give a certificate for db.example.com."}
	m := toModules(t, newTest(t, cfg))
	m = press(t, m, "enter")
	m = typeText(t, m, "/etc/ssl/fullchain.pem")
	m = press(t, m, "enter")
	m = typeText(t, m, "/etc/ssl/privkey.pem")
	m = press(t, m, "enter")
	m, _ = fromPassword(t, m)
	m, cmd := send(t, m, checksMsg{results})
	assert.Nil(t, cmd, "no pooler probe")
	assert.True(t, m.prep.blocked())
	v := m.render()
	assert.Contains(t, v, "✗ Provided certificate the certificate does not cover db.example.com")
	assert.Contains(t, v, "→ Give a certificate for db.example.com.")
	assert.NotContains(t, v, "Let's Encrypt (test environment)")
	m, cmd = send(t, m, keyMsg("p"))
	assert.Nil(t, cmd)
	assert.Equal(t, phaseChecks, m.phase)
	assert.Empty(t, svc.gotRun)
}

// fromPassword enters the password twice.
func fromPassword(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	require.Equal(t, fieldPassword, m.input.field)
	m = typeText(t, m, testPassword)
	m = press(t, m, "enter")
	m = typeText(t, m, testPassword)
	return send(t, m, keyMsg("enter"))
}

func TestModules_UncheckConsoleHidesPassword(t *testing.T) {
	// Console checked: Enter on the list leads to the password.
	m := toModules(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
	m, _ = send(t, m, keyMsg("enter"))
	require.Equal(t, fieldPassword, m.input.field)
	assert.Contains(t, m.render(), "Password")

	// Console unchecked: neither password nor confirmation, the checks
	// start right away, and Run receives no password.
	svc := &fakeService{checks: okChecks()}
	m = toModules(t, newTest(t, testConfig(svc, &testClock{})))
	m = atModule(t, m, modules.Console)
	m = press(t, m, "space")
	m, cmd := send(t, m, keyMsg("enter"))
	require.Equal(t, phaseChecks, m.phase, "no password without the console")
	require.NotNil(t, cmd)
	assert.False(t, m.input.needPassword)
	require.NotEmpty(t, svc.gotPreview)
	assert.Contains(t, svc.gotPreview[len(svc.gotPreview)-1].Without, modules.Console, "Preview judged without the console")
	m, _ = send(t, m, checksMsg{okChecks()})
	m, cmd = send(t, m, probeMsg{ip: net.ParseIP("198.51.100.7")})
	m, cmd = throughKeep(t, m, cmd)
	require.Equal(t, phaseInstall, m.phase)
	_ = cmd()
	require.Len(t, svc.gotRun, 1)
	assert.Empty(t, svc.gotRun[0].AdminPassword)
	assert.Contains(t, svc.gotRun[0].Without, modules.Console)
}

// The account already created (step 8 done): no password asked.
func TestModules_NoPasswordWhenConsoleDone(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.done = 8
	m := toModules(t, newTest(t, cfg))
	m, _ = send(t, m, keyMsg("enter"))
	assert.Equal(t, phaseChecks, m.phase)
}

func TestModules_AlertsNotToggleable(t *testing.T) {
	m := toModules(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
	m = atModule(t, m, modules.Alerts)
	m = press(t, m, "space")
	v := flat(m.render())
	assert.Contains(t, v, moduleRow(modules.Alerts, false))
	assert.Contains(t, v, "Set up a channel first: sudo basalith alerts configure telegram, then sudo basalith module enable alerts")
	assert.False(t, m.input.modules.On(modules.Alerts))
	in := m.inputs(false)
	assert.NotContains(t, in.With, modules.Alerts)
	assert.NotContains(t, in.Without, modules.Alerts)
	// The next key clears the message.
	m = press(t, m, "up")
	assert.NotContains(t, flat(m.render()), "Set up a channel first")
}

func TestModules_InputsCarryWithout(t *testing.T) {
	m := toModules(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
	m = atModule(t, m, modules.Backups)
	m = press(t, m, "space")
	m = atModule(t, m, modules.Protection) // go back up
	m = press(t, m, "space")
	in := m.inputs(true)
	assert.Equal(t, []modules.Name{modules.Protection, modules.Backups, modules.Cache}, in.Without)
	assert.NotContains(t, in.With, modules.Backups)
}

// Resume: a module that is off in basalith.conf is shown unchecked;
// checking it again turns it back on (With), because Without only disables.
func TestModules_RecheckReenables(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.modules[modules.Backups] = false
	m := toModules(t, newTest(t, cfg))
	assert.Contains(t, flat(m.render()), moduleRow(modules.Backups, false))
	m = atModule(t, m, modules.Backups)
	m = press(t, m, "space")
	in := m.inputs(true)
	assert.Contains(t, in.With, modules.Backups)
	assert.NotContains(t, in.Without, modules.Backups)
}

// The starting modules come from basalith.conf (Preview), on the real
// installer.
func TestRun_ModulesFromConf(t *testing.T) {
	inst, _, root := newRunInstaller(t, false)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "etc/basalith"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, bconfig.DefaultFile),
		[]byte(modules.Backups.Key()+"=\"off\"\n"), 0o640))
	cfg, err := prepareConfig(context.Background(), inst, install.Inputs{PoolerPort: install.DefaultPoolerPort}, nil)
	require.NoError(t, err)
	assert.False(t, cfg.modules.On(modules.Backups))
	assert.True(t, cfg.modules.On(modules.Certificate))
	assert.False(t, cfg.modules.On(modules.Alerts))
}

func TestPrepare_ShowsPoolerPortWarning(t *testing.T) {
	warn := "The pooler port goes from 6432 to 7000: the apps' URLs change (DATABASE_URL and DIRECT_URL). Copy them again from the console once the install is finished."
	svc := &fakeService{warnings: []string{warn}}
	m, _ := atChecks(t, testConfig(svc, &testClock{}), okChecks())
	v := m.render()
	assert.Contains(t, flat(v), warn)
	assert.Less(t, strings.Index(v, "The pooler port goes"), strings.Index(v, "Checks"), "above the checks")
}

// A Preview error (invalid basalith.conf) stays on the list, with
// the cause and the action.
func TestModules_PreviewErrorShown(t *testing.T) {
	svc := &fakeService{previewErr: &install.StepError{Cause: "basalith.conf is invalid: port.", Fix: "Fix the file."}}
	m := toModules(t, newTest(t, testConfig(svc, &testClock{})))
	m = press(t, m, "enter")
	assert.Equal(t, fieldModules, m.input.field)
	assert.Contains(t, flat(m.render()), "basalith.conf is invalid: port. Fix the file.")
}

func keepSvc() *fakeService {
	return &fakeService{
		keep: []install.Keep{
			{PortProto: firewall.PortProto{Port: 443, Proto: "tcp"}, Program: "nginx"},
			{PortProto: firewall.PortProto{Port: 5000, Proto: "tcp"}, Program: "app"},
			{PortProto: firewall.PortProto{Port: 51820, Proto: "udp"}},
		},
		reserved: []install.Reserved{{Exposed: hostcheck.Exposed{Port: 7400, Program: "node"}, What: hostcheck.WhatConsole}},
	}
}

// atKeep brings the model to the list of ports that stay open.
func atKeep(t *testing.T, svc *fakeService) Model {
	t.Helper()
	m, _ := atChecks(t, testConfig(svc, &testClock{}), okChecks())
	m, cmd := send(t, m, probeMsg{ip: net.ParseIP("198.51.100.7")})
	require.True(t, m.prep.fetching)
	m, _ = throughKeep(t, m, cmd)
	require.Equal(t, phaseChecks, m.phase)
	return m
}

// Every port is checked: Enter keeps them all.
func TestChecks_KeepListAllChecked(t *testing.T) {
	svc := keepSvc()
	m := atKeep(t, svc)
	v := flat(m.render())
	assert.Contains(t, v, "These ports stay open (uncheck a port to close it):")
	assert.Contains(t, v, "[x] 443/tcp")
	assert.Contains(t, v, "[x] 5000/tcp")
	assert.Contains(t, v, "[x] 51820/udp")
	assert.NotContains(t, v, "[ ]")
	assert.Contains(t, v, install.ReservedNotice(svc.reserved[0]))
	m, cmd := send(t, m, keyMsg("enter"))
	require.Equal(t, phaseInstall, m.phase)
	_ = cmd()
	require.Len(t, svc.gotRun, 1)
	assert.Empty(t, svc.gotRun[0].ClosePorts)
	assert.Nil(t, svc.gotRun[0].ExtraPorts)
}

// Unchecking a port closes it: it goes to ClosePorts.
func TestChecks_KeepListUncheckCloses(t *testing.T) {
	svc := keepSvc()
	m := atKeep(t, svc)
	m = press(t, m, "down", "down", "space")
	v := flat(m.render())
	assert.Contains(t, v, "[ ] 51820/udp")
	assert.Contains(t, v, "[x] 443/tcp")
	// Checked again, then the first one unchecked.
	m = press(t, m, "space", "up", "up", "up", "space")
	m, cmd := send(t, m, keyMsg("enter"))
	require.Equal(t, phaseInstall, m.phase)
	_ = cmd()
	require.Len(t, svc.gotRun, 1)
	assert.Equal(t, []firewall.PortProto{{Port: 443, Proto: "tcp"}}, svc.gotRun[0].ClosePorts)
}

// Only reserved ports: they are reported, Enter continues.
func TestChecks_ReservedOnly(t *testing.T) {
	svc := keepSvc()
	svc.keep = nil
	m := atKeep(t, svc)
	v := flat(m.render())
	assert.Contains(t, v, install.ReservedNotice(svc.reserved[0]))
	assert.NotContains(t, v, "These ports stay open")
	m, _ = send(t, m, keyMsg("enter"))
	assert.Equal(t, phaseInstall, m.phase)
}

// Without the firewall module, no list: nothing would be closed.
func TestChecks_NoKeepListWithoutFirewall(t *testing.T) {
	svc := keepSvc()
	cfg := testConfig(svc, &testClock{})
	cfg.modules[modules.Firewall] = false
	m, _ := atChecks(t, cfg, okChecks())
	m, _ = send(t, m, probeMsg{ip: net.ParseIP("198.51.100.7")})
	assert.Equal(t, phaseInstall, m.phase)
	assert.Zero(t, svc.keepCalls)
}

func TestDone_ShowsDeployHook(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail, ConsoleURL: "http://localhost:7400", ProvidedCert: true}})
	v := flat(m.render())
	assert.Contains(t, v, install.DeployHookLine)
	for _, l := range install.ProvidedCertLines() {
		assert.Contains(t, v, l)
	}

	m, _ = atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail}})
	assert.NotContains(t, m.render(), install.DeployHookLine)
}

func TestDone_UnprovenAddress(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail, ConsoleURL: "http://localhost:7400", UnprovenAddress: "203.0.113.20"}})
	assert.Contains(t, flat(m.render()), install.AddressUnprovenLine("203.0.113.20"))

	m, _ = atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail, ConsoleURL: "http://localhost:7400"}})
	assert.NotContains(t, flat(m.render()), "Nothing proves")
}

func TestDone_PrivateAddress(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail, ConsoleURL: "http://localhost:7400", PrivateAddress: "192.168.64.3"}})
	assert.Contains(t, flat(m.render()), install.AddressPrivateLine("192.168.64.3"))

	m, _ = atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail, ConsoleURL: "http://localhost:7400"}})
	assert.NotContains(t, flat(m.render()), "private address")
}

// Console disabled: no tunnel, no address, no account; no empty line
// in their place.
func TestDone_ConsoleOff(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{ConsoleOff: true, LogDir: install.LogDir}})
	v := m.render()
	assert.Contains(t, v, "Console: disabled (sudo basalith module enable console to enable it)")
	assert.NotContains(t, v, "Open the console")
	assert.NotContains(t, v, "Administrator account")
	assert.NotContains(t, v, "\n\n\n", "never two empty lines in a row")
	for _, l := range strings.Split(v, "\n") {
		assert.Equal(t, strings.TrimRight(l, " "), l, "no empty field at the end of a line: %q", l)
	}
}

// Console without an account: the line that says how to create it.
func TestDone_NoAdmin(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{NoAdmin: true, ConsoleURL: "http://localhost:7400", SSHCommand: "ssh -L 7400:127.0.0.1:7400 admin@203.0.113.10"}})
	v := m.render()
	assert.Contains(t, flat(v), install.NoAdminLine(""))
	assert.NotContains(t, v, "password chosen")
}

func TestGolden_PrepareModules(t *testing.T) {
	m := toModules(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
	m = press(t, m, "space") // certificate unchecked
	m = atModule(t, m, modules.Backups)
	m = press(t, m, "space")
	golden(t, "prepare_modules", m)
}

func TestGolden_PrepareKeepPorts(t *testing.T) {
	m := atKeep(t, keepSvc())
	golden(t, "prepare_keep_ports", press(t, m, "down", "down", "space"))
}

// A relative path stays on its field, with a clean message.
func TestModules_CertPathMustBeAbsolute(t *testing.T) {
	m := toModules(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
	m = press(t, m, "space", "enter")
	require.Equal(t, fieldCert, m.input.field)
	m = typeText(t, m, "fullchain.pem")
	m = press(t, m, "enter")
	assert.Equal(t, fieldCert, m.input.field)
	assert.Contains(t, flat(m.render()), msgNotAbsolute)
	assert.NotContains(t, m.render(), "basalith.conf")

	m.input.cert.SetValue("/etc/ssl/fullchain.pem")
	m = press(t, m, "enter")
	require.Equal(t, fieldKey, m.input.field)
	m = typeText(t, m, "privkey.pem")
	m = press(t, m, "enter")
	assert.Equal(t, fieldKey, m.input.field)
	// M-13: the example is the field's (the key, not the certificate).
	assert.Contains(t, flat(m.render()), msgKeyNotAbsolute)
	assert.Contains(t, msgKeyNotAbsolute, "privkey.pem")
	assert.NotContains(t, flat(m.render()), "fullchain.pem.")
}

// Preview still refuses the provided certificate: back to the
// certificate field, without blaming basalith.conf.
func TestModules_CertRefusedByPreviewGoesBack(t *testing.T) {
	svc := &fakeService{previewCheck: func(in install.Inputs) error {
		if in.CertFile != "" && slices.Contains(in.Without, modules.Certificate) {
			return &install.StepError{Cause: "basalith.conf is invalid: BASALITH_TLS_CERT_FILE refused.", Fix: "Fix /etc/basalith/basalith.conf."}
		}
		return nil
	}}
	m := toModules(t, newTest(t, testConfig(svc, &testClock{})))
	m = press(t, m, "space", "enter")
	m = typeText(t, m, "/etc/ssl/fullchain.pem")
	m = press(t, m, "enter")
	m = typeText(t, m, "/etc/ssl/privkey.pem")
	m = press(t, m, "enter")
	assert.Equal(t, fieldCert, m.input.field, "back to the certificate")
	v := m.render()
	assert.Contains(t, flat(v), msgCertRefused)
	assert.NotContains(t, v, "basalith.conf")

	// basalith.conf itself invalid: the installer's error, as is.
	svc = &fakeService{previewCheck: func(install.Inputs) error {
		return &install.StepError{Cause: "basalith.conf is invalid: port.", Fix: "Fix the file."}
	}}
	m = toModules(t, newTest(t, testConfig(svc, &testClock{})))
	m = press(t, m, "space", "enter")
	m = typeText(t, m, "/etc/ssl/fullchain.pem")
	m = press(t, m, "enter")
	m = typeText(t, m, "/etc/ssl/privkey.pem")
	m = press(t, m, "enter")
	assert.Contains(t, flat(m.render()), "basalith.conf is invalid: port. Fix the file.")
}

// Alerts already on (resume): Space says how to turn them off.
func TestModules_AlertsOnShowsHowToDisable(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.modules[modules.Alerts] = true
	m := toModules(t, newTest(t, cfg))
	m = atModule(t, m, modules.Alerts)
	m = press(t, m, "space")
	assert.True(t, m.input.modules.On(modules.Alerts))
	assert.Contains(t, flat(m.render()), msgAlertsOn)
}

// "nothing" to take care of is not displayed.
func TestModules_NothingToDoHidden(t *testing.T) {
	m := toModules(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
	m = atModule(t, m, modules.Console)
	m = press(t, m, "space")
	for _, l := range strings.Split(m.render(), "\n") {
		assert.NotEqual(t, modules.NothingToDo, strings.TrimSpace(l))
	}
}

// The settings changed are displayed like in text mode.
func TestPrepare_ShowsChanges(t *testing.T) {
	c := install.SettingChange{Key: "BASALITH_POOLER_PORT", Old: "6432", New: "7000"}
	svc := &fakeService{changes: []install.SettingChange{c}}
	m, _ := atChecks(t, testConfig(svc, &testClock{}), okChecks())
	v := m.render()
	assert.Contains(t, v, install.ChangeLine(c))
	assert.Less(t, strings.Index(v, install.ChangeLine(c)), strings.Index(v, "Checks"))
}

// The tailscale question: o and O (French yes) are not answers, the
// question stays; y still answers yes.
func TestTailscaleQuestion_FrenchKeysIgnored(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.askTailscale, cfg.tsDefault = true, false
	m := newTest(t, cfg)
	m = typeText(t, m, testDomain)
	m = press(t, m, "enter")
	m = typeText(t, m, testEmail)
	m = press(t, m, "enter")
	require.Equal(t, fieldTailscale, m.input.field)
	for _, k := range []string{"o", "O"} {
		m, _ = send(t, m, keyMsg(k))
		assert.Equal(t, fieldTailscale, m.input.field, "key %q", k)
	}
	m, _ = send(t, m, keyMsg("Y"))
	assert.Equal(t, fieldModules, m.input.field)
	assert.True(t, m.inputs(false).UseTailscale)
}

// N-1: "firewall" box unchecked under UFW without a rule for the pooler:
// the installer refuses before step 1; the interface shows the same message
// as "module disable firewall" and goes no further.
func TestPrepFailure_UFWWithoutFirewall(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	se := &install.StepError{
		Cause: "UFW is active and none of your UFW rules opens port 6432: without the firewall module, Basalith removes its rules and UFW would close it right away.",
		Fix:   "First run \"sudo ufw allow 6432/tcp\", then run \"sudo basalith install\" again.", Log: install.LogPath}
	m = feed(t, m, install.Event{Kind: install.StepFailed, Step: 0, Title: install.PrepTitle, Err: se})
	m, _ = send(t, m, runMsg{err: se})
	require.Equal(t, phaseFailed, m.phase)
	v := m.render()
	flat := strings.Join(strings.Fields(v), " ")
	assert.Contains(t, flat, "✗ Preparation "+se.Cause+" → "+se.Fix)
	assert.NotContains(t, v, "✓ Docker")
}

// The pooler listening says what it waits for, since when and for how long
// at most; past this delay, it stops, says so, and can be started again.
func TestProbeWaitIsVisibleAndBounded(t *testing.T) {
	clk := &testClock{t: time.Date(2026, 5, 4, 10, 0, 0, 0, time.UTC)}
	cfg := testConfig(&fakeService{}, clk)
	deadlines := make(chan time.Duration, 2)
	cfg.probe = func(ctx context.Context, _ int, _ bool) (net.IP, error) {
		d, ok := ctx.Deadline()
		require.True(t, ok, "the listening has a limit")
		deadlines <- time.Until(d)
		return nil, context.DeadlineExceeded
	}
	m, cmd := atChecks(t, cfg, okChecks())
	require.NotNil(t, cmd)
	require.True(t, m.prep.probing)
	v := m.render()
	assert.Contains(t, v, "  ⠼ Pooler port       from your computer, run: nc -vz db.example.com 6432\n"+
		"                      Waiting for a connection: 0:00, 2 min at most\n")
	assert.Contains(t, v, "[p] skip")

	clk.t = clk.t.Add(42 * time.Second)
	assert.Contains(t, m.render(), "Waiting for a connection: 0:42, 2 min at most")

	msg := cmd()
	assert.LessOrEqual(t, <-deadlines, poolerProbeTimeout)
	m, cmd = send(t, m, msg)
	assert.Nil(t, cmd)
	assert.False(t, m.prep.probing)
	assert.Equal(t, phaseChecks, m.phase, "non-blocking, but nothing starts by itself")
	v = m.render()
	assert.Contains(t, v, "  ○ Pooler port       no connection received in 2 min: check 6432/tcp at your\n"+
		"                      hosting provider (non-blocking)\n")
	assert.NotContains(t, v, "Waiting for")
	assert.Contains(t, v, "[Enter] listen again   [p] skip   [q] quit")

	// [Enter] starts the listening again; [p] always skips.
	m, cmd = send(t, m, keyMsg("enter"))
	require.NotNil(t, cmd)
	assert.True(t, m.prep.probing)
	assert.Contains(t, m.render(), "Waiting for a connection")
	m, cmd = send(t, m, keyMsg("p"))
	assert.Nil(t, cmd)
	m, cmd = send(t, m, probeMsg{err: context.Canceled})
	m, _ = throughKeep(t, m, cmd)
	assert.Equal(t, phaseInstall, m.phase)
}

// SSH does not come in through the public IP: the tunnel target is to be replaced, and
// the screen says so.
func TestDone_SSHPlaceholder(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m = feed(t, m, stepEvents(8)...)
	m, _ = send(t, m, runMsg{sum: install.Summary{
		SSHCommand: "ssh -L 7400:127.0.0.1:7400 " + install.SSHPlaceholder,
		ConsoleURL: "http://localhost:7400", AdminEmail: testEmail, LogDir: install.LogDir,
	}})
	v := m.render()
	assert.Contains(t, v, "     ssh -L 7400:127.0.0.1:7400 <your-ssh-access>\n")
	assert.Contains(t, v, "     (replace <your-ssh-access> with your usual SSH access: UFW does not open\n     SSH on the public IP)\n")
}

// A step already done is recognized by install.DetailAlreadyDone, not by
// its wording: its short label, no duration.
func TestDoneLine_AlreadyDone(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	line := m.doneLine(1, stepRow{status: stepDone, detail: install.DetailAlreadyDone, elapsed: 3 * time.Second})
	assert.Contains(t, line, shortLabels[0]+": already done")
	assert.Equal(t, "  ✓ "+shortLabels[0]+": already done", strings.TrimRight(line, " "))
	assert.Equal(t, 1, strings.Count(line, install.DetailAlreadyDone), "the detail is not repeated")
	assert.NotContains(t, line, "3 s")
}

func TestIPField(t *testing.T) {
	t.Run("empty domain: IP field prefilled with the detected IP", func(t *testing.T) {
		m := newTest(t, testConfig(&fakeService{}, &testClock{}))
		m = press(t, m, "enter")
		require.Equal(t, fieldIP, m.input.field)
		out := m.render()
		assert.Contains(t, out, "IP address")
		assert.Contains(t, out, "203.0.113.10")
		assert.Contains(t, strings.Join(strings.Fields(out), " "), "Detected on this server. Behind NAT (AWS, GCP, floating IP), type the public IP address instead.")
		assert.Equal(t, "203.0.113.10", m.inputs(false).IP)
		m = press(t, m, "enter")
		assert.Equal(t, fieldEmail, m.input.field)
	})

	t.Run("a domain hides it", func(t *testing.T) {
		m := newTest(t, testConfig(&fakeService{}, &testClock{}))
		m = typeText(t, m, testDomain)
		m = press(t, m, "enter")
		assert.Equal(t, fieldEmail, m.input.field)
		assert.NotContains(t, m.render(), "IP address")
		assert.Empty(t, m.inputs(false).IP)
	})

	t.Run("domain hint", func(t *testing.T) {
		m := newTest(t, testConfig(&fakeService{}, &testClock{}))
		assert.Contains(t, m.render(), "Optional. With a domain, applications can verify this server.")
	})

	t.Run("a private IP is accepted", func(t *testing.T) {
		m := newTest(t, testConfig(&fakeService{}, &testClock{}))
		m = press(t, m, "enter")
		for range len("203.0.113.10") {
			m = press(t, m, "backspace")
		}
		m = typeText(t, m, "192.168.64.3")
		m = press(t, m, "enter")
		assert.Equal(t, fieldEmail, m.input.field)
		assert.Equal(t, "192.168.64.3", m.inputs(false).IP)
	})

	t.Run("a loopback IP is refused", func(t *testing.T) {
		m := newTest(t, testConfig(&fakeService{}, &testClock{}))
		m = press(t, m, "enter")
		for range len("203.0.113.10") {
			m = press(t, m, "backspace")
		}
		m = typeText(t, m, "127.0.0.1")
		m = press(t, m, "enter")
		assert.Equal(t, fieldIP, m.input.field)
		assert.Contains(t, flat(m.render()), "cannot be reached from another machine")
	})
}

func TestIPField_EmptyWithoutDetectedIPIsRefused(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.publicIP, cfg.detectedIP = "", ""
	m := newTest(t, cfg)
	m = press(t, m, "enter")
	require.Equal(t, fieldIP, m.input.field)
	m = press(t, m, "enter")
	assert.Equal(t, fieldIP, m.input.field)
	assert.Contains(t, strings.Join(strings.Fields(m.render()), " "), install.MsgNoPublicIP)
}

func TestChecksScreen_NoDomain(t *testing.T) {
	m := newTest(t, testConfig(&fakeService{}, &testClock{}))
	m = press(t, m, "enter") // no domain: IP field, prefilled
	m = press(t, m, "enter")
	assert.Equal(t, "Address", m.checkTitle(checkDNS))
	m.phase = phaseChecks
	m.prep.results = make([]hostcheck.Result, checkCount)
	v := strings.Join(strings.Fields(m.render()), " ")
	assert.Contains(t, v, "1. No DNS record needed: applications connect to 203.0.113.10")
	assert.NotContains(t, v, "Create a DNS record")
}

// Without a domain the certificate is self-signed: port 80 is not listed
// among the openings, whatever the address.
func TestChecksScreen_NoDomainNoPort80(t *testing.T) {
	for _, tc := range []struct {
		detected string
		port80   bool
	}{{"192.168.64.3", false}, {"203.0.113.10", false}} {
		cfg := testConfig(&fakeService{}, &testClock{})
		cfg.publicIP, cfg.detectedIP = "", tc.detected
		m := newTest(t, cfg)
		m = press(t, m, "enter")
		m = press(t, m, "enter")
		m.phase = phaseChecks
		m.prep.results = make([]hostcheck.Result, checkCount)
		v := strings.Join(strings.Fields(m.render()), " ")
		assert.Equal(t, tc.port80, strings.Contains(v, "80/tcp"), tc.detected)
		assert.Contains(t, v, "6432/tcp Postgres connections from your applications")
	}
}

// No public address: the private one detected prefills the field, and the
// hint says who reaches it and names the other addresses.
func TestIPField_PrivateDetected(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	cfg.publicIP, cfg.detectedIP, cfg.otherIPs = "", "192.168.64.3", []string{"192.168.5.15"}
	m := newTest(t, cfg)
	m = press(t, m, "enter")
	require.Equal(t, fieldIP, m.input.field)
	out := flat(m.render())
	assert.Contains(t, out, "192.168.64.3")
	assert.Contains(t, out, "Private address: only machines on the same local network or VPN reach the server. Behind NAT (AWS, GCP, floating IP), type the public IP address instead. Other addresses of this server: 192.168.5.15.")
	m = press(t, m, "enter")
	assert.Equal(t, fieldEmail, m.input.field)
	assert.Equal(t, "192.168.64.3", m.inputs(false).IP)
}

// Without a domain, Port 80 is skipped (not needed): that must not block the
// installation, nor the listening on the pooler port.
func TestPrep_SkippedCheckDoesNotBlock(t *testing.T) {
	p := prepState{results: make([]hostcheck.Result, checkCount)}
	for i := range p.results {
		p.results[i].Status = hostcheck.OK
	}
	p.results[checkPooler].Status = hostcheck.Pending
	p.results[4] = hostcheck.Result{ID: "port80", Status: hostcheck.Skipped, Detail: "no domain: not needed"}
	assert.False(t, p.blocked())

	p.results[3].Status, p.results[3].Blocking = hostcheck.Failed, true
	assert.True(t, p.blocked(), "a failed check still blocks")
}

// Installed on a private address, the listening counts a connection from the
// local network; on a public one, only from the Internet.
func TestProbe_LocalOnPrivateAddress(t *testing.T) {
	for _, tc := range []struct {
		detected string
		local    bool
	}{{"192.168.64.3", true}, {"203.0.113.10", false}} {
		cfg := testConfig(&fakeService{}, &testClock{})
		cfg.publicIP, cfg.detectedIP = "", tc.detected
		got := make(chan bool, 1)
		cfg.probe = func(ctx context.Context, _ int, local bool) (net.IP, error) {
			got <- local
			<-ctx.Done()
			return nil, ctx.Err()
		}
		m := newTest(t, cfg)
		next, cmd := m.startProbe()
		go cmd()
		assert.Equal(t, tc.local, <-got, tc.detected)
		next.(Model).prep.cancelProbe()
	}
}

func TestChecks_CachePortToOpen(t *testing.T) {
	cfg := testConfig(&fakeService{}, &testClock{})
	m, _ := atChecks(t, cfg, mockupChecks())
	assert.NotContains(t, m.View().Content, "6380/tcp", "cache module off: nothing to open")

	cfg.modules = modules.Defaults()
	cfg.modules[modules.Cache] = true
	m, _ = atChecks(t, cfg, mockupChecks())
	assert.Contains(t, m.View().Content, "6380/tcp")
	assert.Contains(t, m.View().Content, "nc -vz db.example.com 6380")
}

// An empty field shows its whole example, not only its first letter, which
// looked like a typed character (textinput keeps one rune without a width).
func TestInputs_EmptyFieldShowsWholePlaceholder(t *testing.T) {
	m := newTest(t, testConfig(&fakeService{}, &testClock{}))
	require.Contains(t, m.render(), "db.example.com")

	m = press(t, m, "enter") // no domain: the IP field, filled with the detected address
	m = press(t, m, "enter")
	require.Contains(t, m.render(), "you@example.com")

	m = typeText(t, m, "a")
	require.NotContains(t, m.render(), "you@example.com")
}

// The automatic restart question comes after the modules, on a new install
// with the updates module on and no option; No by default.
func TestAutoRebootQuestion(t *testing.T) {
	for _, c := range []struct {
		name string
		key  string
		want bool
	}{
		{"Enter keeps No", "enter", false},
		{"n", "n", false},
		{"y", "y", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := testConfig(&fakeService{}, &testClock{})
			cfg.askReboot = true
			m := toModules(t, newTest(t, cfg))
			m = press(t, m, "enter")
			require.Equal(t, fieldReboot, m.input.field)
			assert.Equal(t, phaseInput, m.phase)
			v := flat(m.render())
			assert.Contains(t, v, rebootQuestion+" [y/N]")
			assert.Contains(t, v, "[y] yes   [n] no   [Ctrl-C] quit")
			m = press(t, m, c.key)
			assert.Equal(t, fieldPassword, m.input.field, "then the password")
			in := m.inputs(false)
			require.NotNil(t, in.AutoReboot)
			assert.Equal(t, c.want, *in.AutoReboot)
			answer := "no"
			if c.want {
				answer = "yes"
			}
			assert.Regexp(t, `Automatic restart +`+answer, m.render())
			assert.NotContains(t, m.render(), rebootQuestion)
		})
	}

	t.Run("updates module unchecked: no question", func(t *testing.T) {
		cfg := testConfig(&fakeService{}, &testClock{})
		cfg.askReboot = true
		m := toModules(t, newTest(t, cfg))
		for range slices.Index(modules.All(), modules.Updates) {
			m = press(t, m, "down")
		}
		m = press(t, m, "space")
		require.False(t, m.input.modules.On(modules.Updates))
		m = press(t, m, "enter")
		assert.Equal(t, fieldPassword, m.input.field)
		assert.NotContains(t, m.render(), rebootQuestion)
		assert.Nil(t, m.inputs(false).AutoReboot, "not asked: the file decides (off)")
	})

	t.Run("not asked", func(t *testing.T) {
		m := toModules(t, newTest(t, testConfig(&fakeService{}, &testClock{})))
		m = press(t, m, "enter")
		assert.Equal(t, fieldPassword, m.input.field)
		assert.Nil(t, m.inputs(false).AutoReboot)
	})
}

// prepareConfig asks the question only on a new install without an option;
// an option reaches the install unchanged.
func TestRun_AutoRebootAsked(t *testing.T) {
	on := true
	for _, c := range []struct {
		name   string
		state  string
		choice *bool
		ask    bool
	}{
		{"new install, no option", "", nil, true},
		{"new install, --auto-reboot", "", &on, false},
		{"re-install, no option", `{"version":1,"inputs":{"domain":"db.example.com","email":"you@example.com","adminEmail":"you@example.com","poolerPort":6432,"useTailscale":false},"done":{"1":"2026-11-11T10:00:00Z"}}`, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			inst, _, root := newRunInstaller(t, false)
			if c.state != "" {
				require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(install.StatePath)), 0o711))
				require.NoError(t, os.WriteFile(filepath.Join(root, install.StatePath), []byte(c.state), 0o600))
			}
			cfg, err := prepareConfig(context.Background(), inst, install.Inputs{PoolerPort: install.DefaultPoolerPort, AutoReboot: c.choice}, nil)
			require.NoError(t, err)
			assert.Equal(t, c.ask, cfg.askReboot)
			assert.Equal(t, c.choice, cfg.defaults.AutoReboot)
		})
	}
}

func TestDone_AutoRebootLine(t *testing.T) {
	for _, c := range []struct {
		value, want string
	}{
		{install.AutoRebootOff, "off · Basalith tells you when Ubuntu asks for one"},
		{install.AutoRebootOn, "on · at night, after the security updates"},
	} {
		m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
		m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail, ConsoleURL: "http://localhost:7400", AutoReboot: c.value}})
		assert.Regexp(t, `\n  Automatic restart +`+regexp.QuoteMeta(c.want)+`\n`, m.render()+"\n")
	}
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail}})
	assert.NotContains(t, m.render(), "Automatic restart", "updates module off: no line")
}

func TestDone_AlertsOffer(t *testing.T) {
	m, _ := atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail, ConsoleURL: "http://localhost:7400", AlertsOff: true}})
	v := m.render()
	assert.Contains(t, flat(v), install.AlertsOffer)
	assert.NotContains(t, v, "\n\n\n")
	assert.True(t, strings.HasSuffix(strings.TrimSpace(flat(v)), install.AlertsOffer), "the offer is the last thing shown")
	m, _ = atInstall(t, testConfig(&fakeService{}, &testClock{}))
	m, _ = send(t, m, runMsg{sum: install.Summary{AdminEmail: testEmail}})
	assert.NotContains(t, flat(m.render()), "alerts configure")
}

// takenChecks: the Postgres port 5432 is held by an apt Postgres.
func takenChecks() []hostcheck.Result {
	r := okChecks()
	taken := hostcheck.TakenPort{Port: 5432, Program: "postgres", Free: 5433}
	r[1] = hostcheck.Result{ID: "conflicts", Title: "Ports and Postgres", Status: hostcheck.Failed, Blocking: true,
		Detail: hostcheck.PostgresPortCause(taken), Fix: hostcheck.PostgresPortFix(taken.Free), PostgresPortTaken: &taken}
	return r
}

// The Postgres port taken: the same question as the text mode, as an input;
// Enter takes the suggested port and checks again.
func TestChecks_PostgresPortTakenAsks(t *testing.T) {
	svc := &fakeService{recheck: okChecks()}
	m, cmd := atChecks(t, testConfig(svc, &testClock{}), takenChecks())
	v := flat(m.render())
	assert.Contains(t, v, "Port 5432 is used by postgres. Postgres port for Basalith [5433]:")
	assert.NotContains(t, v, "→ Choose another port", "the question replaces the option to add")
	assert.Contains(t, v, "[Enter] use this port")
	require.NotNil(t, m.View().Cursor, "the cursor is in the port field")
	_ = cmd

	m, cmd = send(t, m, keyMsg("enter"))
	require.NotNil(t, cmd)
	m, _ = send(t, m, cmd())
	require.Len(t, svc.gotRecheck, 1)
	assert.Equal(t, 5433, svc.gotRecheck[0].PostgresPort)
	assert.NotContains(t, m.render(), "Postgres port for Basalith")
	assert.Equal(t, 5433, m.inputs(false).PostgresPort, "the chosen port goes to the install")
}

// A typed port; a wrong answer is refused with a message, nothing is run.
func TestChecks_PostgresPortTyped(t *testing.T) {
	svc := &fakeService{recheck: okChecks(), previewCheck: func(in install.Inputs) error {
		if in.PostgresPort == 6432 {
			return errors.New("the Postgres port and the pooler port are the same (6432)")
		}
		return nil
	}}
	m, _ := atChecks(t, testConfig(svc, &testClock{}), takenChecks())
	m = typeText(t, m, "abc")
	m, cmd := send(t, m, keyMsg("enter"))
	assert.Nil(t, cmd)
	assert.Contains(t, flat(m.render()), install.MsgPortNumber)
	assert.Empty(t, svc.gotRecheck)

	m = press(t, m, "backspace", "backspace", "backspace")
	m = typeText(t, m, "6432")
	m, cmd = send(t, m, keyMsg("enter"))
	assert.Nil(t, cmd)
	assert.Contains(t, flat(m.render()), "The Postgres port and the pooler port are the same (6432)")

	m = press(t, m, "backspace", "backspace", "backspace", "backspace")
	m = typeText(t, m, "6000")
	m, cmd = send(t, m, keyMsg("enter"))
	require.NotNil(t, cmd)
	_, _ = send(t, m, cmd())
	require.Len(t, svc.gotRecheck, 1)
	assert.Equal(t, 6000, svc.gotRecheck[0].PostgresPort)
}

func TestGolden_PreparePostgresPort(t *testing.T) {
	m, _ := atChecks(t, testConfig(&fakeService{}, &testClock{}), takenChecks())
	golden(t, "prepare_postgres_port", m)
}
