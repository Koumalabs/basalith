package cli

import (
	"bytes"
	"context"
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
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

const (
	cliToken   = "123456789:AAH-telegram-token-secret"
	cliWebhook = "https://discord.com/api/webhooks/42/webhook-secret-discord"
)

// fakeAlerts plays the alerts service.
type fakeAlerts struct {
	gotChannel string
	gotValues  []string
	removeErr  error
	results    []alerts.TestResult
	verifiedAt *time.Time
}

func (f *fakeAlerts) Configure(_ context.Context, ch string, v []string) error {
	f.gotChannel, f.gotValues = ch, v
	return nil
}
func (f *fakeAlerts) Remove(_ context.Context, ch string) error {
	f.gotChannel = ch
	return f.removeErr
}
func (f *fakeAlerts) Test(context.Context) []alerts.TestResult { return f.results }
func (f *fakeAlerts) TestChannel(_ context.Context, ch string) alerts.TestResult {
	return alerts.TestResult{Channel: ch}
}
func (f *fakeAlerts) Verify(_ context.Context, now time.Time) error {
	f.verifiedAt = &now
	return nil
}

func runAlerts(t *testing.T, deps Deps, stdin string, args ...string) moduleRun {
	t.Helper()
	var out, errOut bytes.Buffer
	deps.Out, deps.Err, deps.In = &out, &errOut, strings.NewReader(stdin)
	if deps.IsRoot == nil {
		deps.IsRoot = func() bool { return true }
	}
	root := NewRootCommand(deps)
	root.SetArgs(append([]string{"alerts"}, args...))
	code := Run(context.Background(), root)
	return moduleRun{out: out.String(), err: errOut.String(), code: code}
}

func alertsDeps(svc AlertsService) Deps {
	return Deps{Alerts: func() (AlertsService, error) { return svc, nil }}
}

// installedFiles: an installed machine (basalith.conf), alerts on or off.
func installedFiles(t *testing.T, alertsOn bool) system.Files {
	t.Helper()
	root := t.TempDir()
	files := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/etc/basalith"), 0o755))
	s := config.DefaultSettings()
	s.PublicHost, s.ACMEEmail = "db.example.com", "you@example.com"
	s.Modules[modules.Alerts] = alertsOn
	vals := map[string]string{}
	s.Put(vals)
	data, err := config.FormatFile(vals)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, config.DefaultFile), data, 0o640))
	return files
}

func TestAlertsConfigure_ReadsStdinNotArgs(t *testing.T) {
	f := &fakeAlerts{}
	r := runAlerts(t, alertsDeps(f), "", "configure", "telegram", cliToken, "42")
	assert.NotEqual(t, 0, r.code)
	assert.Empty(t, f.gotChannel, "a value as an argument is refused")
	assert.NotContains(t, r.out+r.err, cliToken)

	r = runAlerts(t, alertsDeps(f), cliToken+"\n42\n", "configure", "telegram")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "telegram", f.gotChannel)
	assert.Equal(t, []string{cliToken, "42"}, f.gotValues)
	assert.NotContains(t, r.out+r.err, cliToken)

	r = runAlerts(t, alertsDeps(f), cliWebhook+"\n", "configure", "discord")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{cliWebhook}, f.gotValues)

	// A value missing on the standard input.
	f.gotChannel = ""
	r = runAlerts(t, alertsDeps(f), cliToken+"\n", "configure", "telegram")
	assert.Equal(t, 1, r.code)
	assert.Empty(t, f.gotChannel)
	assert.Contains(t, r.err, "one value per line")

	r = runAlerts(t, alertsDeps(f), "", "configure", "slack")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "telegram or discord")
}

func TestAlertsConfigure_RewritesModulesView(t *testing.T) {
	files := installedFiles(t, false)
	svc := AlertsChannels{Files: files}
	r := runAlerts(t, alertsDeps(svc), cliToken+"\n42\n", "configure", "telegram")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "Channel Telegram saved.")

	v, err := modules.ReadView(files)
	require.NoError(t, err)
	assert.Equal(t, []string{"telegram"}, v.AlertChannels)
	raw, err := os.ReadFile(filepath.Join(files.Root, modules.ViewPath))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), cliToken)
	assert.NotContains(t, r.out+r.err, cliToken)

	c, err := alerts.LoadChannels(files)
	require.NoError(t, err)
	assert.Equal(t, alerts.Channels{TelegramToken: cliToken, TelegramChat: "42"}, c)

	// Discord is added without erasing Telegram; an invalid URL is refused
	// without being copied.
	r = runAlerts(t, alertsDeps(svc), "https://example.com/hook-secret\n", "configure", "discord")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "https://discord.com/api/webhooks/")
	assert.NotContains(t, r.err, "hook-secret")
	r = runAlerts(t, alertsDeps(svc), cliWebhook+"\n", "configure", "discord")
	require.Equal(t, 0, r.code, r.err)
	v, err = modules.ReadView(files)
	require.NoError(t, err)
	assert.Equal(t, []string{"telegram", "discord"}, v.AlertChannels)
	assert.NotContains(t, r.out+r.err, cliWebhook)
}

func TestAlertsConfigure_KeepsAPIURLNeverSetsIt(t *testing.T) {
	files := installedFiles(t, false)
	require.NoError(t, alerts.SaveChannels(files, alerts.Channels{DiscordWebhook: cliWebhook, APIURL: "http://127.0.0.1:18089"}))
	svc := AlertsChannels{Files: files}
	r := runAlerts(t, alertsDeps(svc), cliToken+"\n42\n", "configure", "telegram")
	require.Equal(t, 0, r.code, r.err)
	c, err := alerts.LoadChannels(files)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:18089", c.APIURL, "kept as is")
	assert.Equal(t, cliWebhook, c.DiscordWebhook)

	files = installedFiles(t, false)
	svc = AlertsChannels{Files: files}
	r = runAlerts(t, alertsDeps(svc), cliToken+"\nhttp://127.0.0.1:1\n", "configure", "telegram")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "chat ID")
	assert.NotContains(t, r.err, cliToken)
	c, err = alerts.LoadChannels(files)
	require.NoError(t, err)
	assert.Equal(t, alerts.Channels{}, c, "nothing is written")
}

func TestAlertsRemove_LastChannelWarns(t *testing.T) {
	const warn = "No channel left: disable the module (sudo basalith module disable alerts) or set up a channel."
	files := installedFiles(t, true)
	require.NoError(t, alerts.SaveChannels(files, alerts.Channels{TelegramToken: cliToken, TelegramChat: "42", DiscordWebhook: cliWebhook}))
	svc := AlertsChannels{Files: files}

	r := runAlerts(t, alertsDeps(svc), "", "remove", "discord")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "Channel Discord removed.")
	assert.NotContains(t, r.out+r.err, warn)
	v, err := modules.ReadView(files)
	require.NoError(t, err)
	assert.Equal(t, []string{"telegram"}, v.AlertChannels)

	r = runAlerts(t, alertsDeps(svc), "", "remove", "telegram")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "Channel Telegram removed.")
	assert.Contains(t, r.out+r.err, warn)
	v, err = modules.ReadView(files)
	require.NoError(t, err)
	assert.Empty(t, v.AlertChannels)
	c, err := alerts.LoadChannels(files)
	require.NoError(t, err)
	assert.Empty(t, c.Configured())

	// Module disabled: no warning.
	files = installedFiles(t, false)
	require.NoError(t, alerts.SaveChannels(files, alerts.Channels{DiscordWebhook: cliWebhook}))
	r = runAlerts(t, alertsDeps(AlertsChannels{Files: files}), "", "remove", "discord")
	require.Equal(t, 0, r.code, r.err)
	assert.NotContains(t, r.out+r.err, warn)
}

func TestAlertsTest_ReportsEachChannel(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if strings.HasPrefix(r.URL.Path, "/api/webhooks/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	files := installedFiles(t, true)
	require.NoError(t, alerts.SaveChannels(files, alerts.Channels{TelegramToken: cliToken, TelegramChat: "42",
		DiscordWebhook: cliWebhook, APIURL: srv.URL}))
	r := runAlerts(t, alertsDeps(AlertsChannels{Files: files}), "", "test")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.out, "✓ Telegram: test message sent\n")
	assert.Contains(t, r.out, "✗ Discord: token or webhook refused (HTTP 404)\n")
	assert.NotContains(t, r.out+r.err, cliToken)
	assert.NotContains(t, r.out+r.err, cliWebhook)
	assert.Equal(t, 2, hits, "one send per channel")

	// All succeeded: code 0.
	ok := &fakeAlerts{results: []alerts.TestResult{{Channel: "telegram"}}}
	r = runAlerts(t, alertsDeps(ok), "", "test")
	assert.Equal(t, 0, r.code, r.err)

	// No channel.
	r = runAlerts(t, alertsDeps(&fakeAlerts{}), "", "test")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "No alert channel is configured.")
	assert.Contains(t, r.err, "sudo basalith alerts configure telegram")
}

func TestAlerts_RequiresRoot(t *testing.T) {
	for _, args := range [][]string{{"configure", "telegram"}, {"remove", "discord"}, {"test"}, {"check"}} {
		f := &fakeAlerts{}
		deps := alertsDeps(f)
		deps.IsRoot = func() bool { return false }
		r := runAlerts(t, deps, cliToken+"\n42\n", args...)
		assert.Equal(t, 1, r.code, args)
		assert.Contains(t, r.err, "Run it with sudo: sudo basalith alerts "+args[0], args)
		assert.Empty(t, f.gotChannel, args)
		assert.Nil(t, f.verifiedAt, args)
	}
}

func TestAlertsCheck_Now(t *testing.T) {
	f := &fakeAlerts{}
	r := runAlerts(t, alertsDeps(f), "", "check", "--now", "2026-11-13T10:05:00Z")
	require.Equal(t, 0, r.code, r.err)
	require.NotNil(t, f.verifiedAt)
	assert.True(t, f.verifiedAt.Equal(time.Date(2026, 11, 13, 10, 5, 0, 0, time.UTC)))

	f = &fakeAlerts{}
	r = runAlerts(t, alertsDeps(f), "", "check")
	require.Equal(t, 0, r.code, r.err)
	require.NotNil(t, f.verifiedAt)
	assert.True(t, f.verifiedAt.IsZero(), "without --now: the real time")

	f = &fakeAlerts{}
	r = runAlerts(t, alertsDeps(f), "", "check", "--now", "tomorrow")
	assert.Equal(t, 1, r.code)
	assert.Nil(t, f.verifiedAt)
	assert.Contains(t, r.err, "RFC 3339")
}

// M-2: basalith.conf modified but not applied yet. alerts configure
// only copies the channels into modules.json: the module states
// stay those applied, and "module list" still says that basalith.conf
// changed since.
func TestAlertsConfigure_KeepsAppliedViewAndStaleness(t *testing.T) {
	files := installedFiles(t, false)
	applied := config.DefaultSettings()
	applied.Modules[modules.Alerts] = false
	require.NoError(t, modules.WriteView(files, applied.View(nil)))
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(files.Root, modules.ViewPath), old, old))
	// Modified by hand afterwards: alerts and console off, not applied.
	edited := installedFiles(t, true)
	raw, err := os.ReadFile(filepath.Join(edited.Root, config.DefaultFile))
	require.NoError(t, err)
	raw = append(raw, []byte("BASALITH_MODULE_CONSOLE=\"off\"\n")...)
	require.NoError(t, os.WriteFile(filepath.Join(files.Root, config.DefaultFile), raw, 0o640))
	_, stale, err := ModuleViewFrom(files)
	require.NoError(t, err)
	require.True(t, stale)

	r := runAlerts(t, alertsDeps(AlertsChannels{Files: files}), cliToken+"\n42\n", "configure", "telegram")
	require.Equal(t, 0, r.code, r.err)
	v, err := modules.ReadView(files)
	require.NoError(t, err)
	assert.Equal(t, []string{"telegram"}, v.AlertChannels)
	assert.False(t, v.Modules[modules.Alerts], "applied state kept")
	assert.True(t, v.Modules[modules.Console], "applied state kept")
	_, stale, err = ModuleViewFrom(files)
	require.NoError(t, err)
	assert.True(t, stale, "the hand modification is still flagged")
}

func TestAlertsConfigure_QuotesNewTestCommand(t *testing.T) {
	r := runAlerts(t, alertsDeps(&fakeAlerts{}), cliWebhook+"\n", "configure", "discord")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "Try it: sudo basalith alerts test;")
	assert.Contains(t, r.out, "sudo basalith module enable alerts")
}
