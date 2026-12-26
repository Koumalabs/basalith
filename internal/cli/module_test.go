package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/certfile"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

// fakeModules plays the role of the installer for "module".
type fakeModules struct {
	plan     install.ModulePlan
	planErr  error
	lines    []string
	applyErr error

	gotName   modules.Name
	gotEnable bool
	gotOpts   install.ModuleOptions
	applied   *install.ModulePlan
	opened    bool
}

func (f *fakeModules) Plan(_ context.Context, n modules.Name, enable bool, o install.ModuleOptions) (install.ModulePlan, error) {
	f.gotName, f.gotEnable, f.gotOpts = n, enable, o
	p := f.plan
	p.Module, p.Enable = n, enable
	return p, f.planErr
}

func (f *fakeModules) Apply(_ context.Context, p install.ModulePlan) ([]string, error) {
	f.applied = &p
	return f.lines, f.applyErr
}

type moduleRun struct {
	out, err string
	code     int
}

func runModule(t *testing.T, deps Deps, stdin string, args ...string) moduleRun {
	t.Helper()
	var out, errOut bytes.Buffer
	deps.Out, deps.Err, deps.In = &out, &errOut, strings.NewReader(stdin)
	if deps.IsRoot == nil {
		deps.IsRoot = func() bool { return true }
	}
	root := NewRootCommand(deps)
	root.SetArgs(append([]string{"module"}, args...))
	code := Run(context.Background(), root)
	return moduleRun{out: out.String(), err: errOut.String(), code: code}
}

func moduleDeps(f *fakeModules) Deps {
	return Deps{Modules: func() (ModuleService, func(), error) {
		f.opened = true
		return f, func() {}, nil
	}}
}

// terminalOut simulates an output on a terminal.
func terminalOut(t *testing.T) {
	t.Helper()
	old := stdoutIsTerminal
	stdoutIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { stdoutIsTerminal = old })
}

func listView() modules.View {
	return modules.View{
		Modules: map[modules.Name]bool{
			modules.Certificate: true, modules.Firewall: false, modules.Protection: true,
			modules.Backups: true, modules.Console: true, modules.Alerts: false,
		},
		Expect: map[modules.Name]string{
			modules.Firewall: "open the pooler port (6432) and SSH yourself in your firewall or your hosting provider's",
			modules.Alerts:   "nothing",
		},
		AlertChannels: []string{"telegram"},
	}
}

func TestModuleList_NoRoot(t *testing.T) {
	deps := Deps{
		IsRoot:     func() bool { return false },
		ModuleView: func() (modules.View, bool, error) { return listView(), false, nil },
	}
	r := runModule(t, deps, "", "list")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, ""+
		"certificate  enabled     Let's Encrypt on port 80, renewed twice a day\n"+
		"firewall     disabled    to do: open the pooler port (6432) and SSH yourself in your firewall or your hosting provider's\n"+
		"protection   enabled     fail2ban on the pooler and the cache\n"+
		"backups      enabled     every night around 3:00\n"+
		"cache        disabled    to do: nothing\n"+
		"console      enabled     web interface, locally or over Tailscale\n"+
		"alerts       disabled    Telegram: configured · Discord: not configured\n"+
		"updates      enabled     installs Basalith security updates by itself every night at 04:00; never restarts the server unless you allow it\n", r.out)
}

func TestModuleList_StaleView(t *testing.T) {
	deps := Deps{ModuleView: func() (modules.View, bool, error) { return listView(), true, nil }}
	r := runModule(t, deps, "", "list")
	require.Equal(t, 0, r.code)
	lines := strings.Split(strings.TrimSpace(r.out), "\n")
	assert.Equal(t, "basalith.conf changed since the last install: run \"sudo basalith install\" to apply it.", lines[len(lines)-1])

	r = runModule(t, Deps{ModuleView: func() (modules.View, bool, error) { return listView(), false, nil }}, "", "list")
	assert.NotContains(t, r.out, "was changed")
}

func TestModuleList_NeverShowsSecrets(t *testing.T) {
	const token = "123456789:AAH-telegram-token-secret"
	root := t.TempDir()
	files := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/etc/basalith"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "/etc/basalith/alerts.conf"),
		[]byte("BASALITH_TELEGRAM_TOKEN=\""+token+"\"\nBASALITH_TELEGRAM_CHAT=\"42\"\n"), 0o600))
	s := config.DefaultSettings()
	s.PublicHost, s.ACMEEmail = "db.example.com", "you@example.com"
	require.NoError(t, modules.WriteView(files, s.View([]string{"telegram"})))
	// basalith.conf, readable here, also carries secrets.
	vals := map[string]string{"BASALITH_POSTGRES_PASSWORD": "postgres-password-secret"}
	s.Put(vals)
	data, err := config.FormatFile(vals)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, config.DefaultFile), data, 0o640))
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(root, config.DefaultFile), old, old))

	deps := Deps{
		IsRoot:     func() bool { return false },
		ModuleView: func() (modules.View, bool, error) { return ModuleViewFrom(files) },
	}
	r := runModule(t, deps, "", "list")
	require.Equal(t, 0, r.code, r.err)
	assert.NotContains(t, r.out+r.err, token)
	assert.NotContains(t, r.out+r.err, "postgres-password-secret")
	assert.Contains(t, r.out, "Telegram: configured")
	assert.NotContains(t, r.out, "was changed", "modules.json is newer")
}

func TestModuleViewFrom(t *testing.T) {
	root := t.TempDir()
	files := system.Files{Root: root}
	s := config.DefaultSettings()
	require.NoError(t, modules.WriteView(files, s.View([]string{"discord"})))

	// basalith.conf missing or unreadable: modules.json.
	v, stale, err := ModuleViewFrom(files)
	require.NoError(t, err)
	assert.False(t, stale)
	assert.True(t, v.Modules[modules.Firewall])

	// basalith.conf newer, with the firewall disabled by hand: it prevails.
	s.Modules[modules.Firewall] = false
	vals := map[string]string{}
	s.Put(vals)
	data, err := config.FormatFile(vals)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, config.DefaultFile), data, 0o640))
	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(root, config.DefaultFile), later, later))
	v, stale, err = ModuleViewFrom(files)
	require.NoError(t, err)
	assert.True(t, stale)
	assert.False(t, v.Modules[modules.Firewall])
	assert.Equal(t, "open the pooler port (6432) and SSH yourself in your firewall or your hosting provider's", v.Expect[modules.Firewall])
	assert.Equal(t, []string{"discord"}, v.AlertChannels, "the channels always come from modules.json")
}

func TestModuleDisable_Noop(t *testing.T) {
	f := &fakeModules{plan: install.ModulePlan{Noop: true}}
	r := runModule(t, moduleDeps(f), "", "disable", "certificate")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "The certificate module is already disabled: nothing to do.\n", r.out)

	assert.Nil(t, f.applied)

	r = runModule(t, moduleDeps(f), "", "enable", "console")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "The console module is already enabled: nothing to do.\n", r.out)
}

func TestModuleEnable_ConfirmsThenApplies(t *testing.T) {
	f := &fakeModules{plan: install.ModulePlan{Actions: []string{"Basalith turns on the protection module."}},
		lines: []string{"Protection against password guessing: fail2ban watches port 6432"}}
	r := runModule(t, moduleDeps(f), "y\n", "enable", "protection")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "Basalith turns on the protection module.")
	assert.Contains(t, r.out, "Continue? [y/N] ")
	assert.Contains(t, r.out, "fail2ban watches port 6432")
	assert.Contains(t, r.out, "✓ Module protection enabled.")
	require.NotNil(t, f.applied)

	// Refused (Enter means no): nothing is applied.
	f = &fakeModules{}
	r = runModule(t, moduleDeps(f), "\n", "enable", "protection")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "Canceled: nothing was changed.")
	assert.Nil(t, f.applied)
}

func TestModuleDisableFirewall_StrongConfirmEvenWithYes(t *testing.T) {
	terminalOut(t)
	f := &fakeModules{plan: install.ModulePlan{StrongConfirm: true}}
	r := runModule(t, moduleDeps(f), "y\n", "disable", "firewall", "--yes")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.out, "Type \"firewall\" to confirm: ")
	assert.Nil(t, f.applied, "\"y\" is not enough")

	f = &fakeModules{plan: install.ModulePlan{StrongConfirm: true}}
	r = runModule(t, moduleDeps(f), "firewall\n", "disable", "firewall", "--yes")
	require.Equal(t, 0, r.code, r.err)
	require.NotNil(t, f.applied)
}

func TestModuleDisableFirewall_YesWithoutTerminal(t *testing.T) {
	f := &fakeModules{plan: install.ModulePlan{StrongConfirm: true}}
	r := runModule(t, moduleDeps(f), "", "disable", "firewall", "--yes")
	require.Equal(t, 0, r.code, r.err)
	require.NotNil(t, f.applied)
	assert.NotContains(t, r.out, "Type")

	// Without --yes or a terminal: the strong confirmation is still asked.
	f = &fakeModules{plan: install.ModulePlan{StrongConfirm: true}}
	r = runModule(t, moduleDeps(f), "y\n", "disable", "firewall")
	assert.Equal(t, 1, r.code)
	assert.Nil(t, f.applied)
}

func keepPlan() install.ModulePlan {
	return install.ModulePlan{
		Keep: []install.Keep{
			{PortProto: firewall.PortProto{Port: 443, Proto: "tcp"}, Program: "caddy"},
			{PortProto: firewall.PortProto{Port: 51820, Proto: "udp"}},
		},
		Reserved: []install.Reserved{{Exposed: hostcheck.Exposed{Port: 5432, Program: "postgres"}, What: hostcheck.WhatPostgres}},
	}
}

// Review Focus 3: module enable firewall shows the same list as the first
// install; Enter keeps them all.
func TestModuleEnableFirewall_KeepsEveryOpenPort(t *testing.T) {
	f := &fakeModules{plan: keepPlan()}
	r := runModule(t, moduleDeps(f), "\ny\n", "enable", "firewall")
	require.Equal(t, 0, r.code, r.err)
	p := keepPlan()
	assert.Contains(t, r.out, install.ReservedNotice(p.Reserved[0]))
	assert.Contains(t, r.out, "These ports stay open: 443/tcp (caddy), 51820/udp\n"+install.KeepQuestion+" ")
	require.NotNil(t, f.applied)
	assert.Empty(t, f.applied.ClosePorts)
}

func TestModuleEnableFirewall_TypedPortClosed(t *testing.T) {
	f := &fakeModules{plan: keepPlan()}
	r := runModule(t, moduleDeps(f), "51820/udp\ny\n", "enable", "firewall")
	require.Equal(t, 0, r.code, r.err)
	require.NotNil(t, f.applied)
	assert.Equal(t, []firewall.PortProto{{Port: 51820, Proto: "udp"}}, f.applied.ClosePorts)

	// The French answers o and oui are not answers to "Continue?".
	for _, in := range []string{"o\n", "oui\n", "OUI\n"} {
		f = &fakeModules{plan: install.ModulePlan{Actions: []string{"Basalith turns on the protection module."}}}
		r = runModule(t, moduleDeps(f), in, "enable", "protection")
		assert.Equal(t, 1, r.code, "answer %q", in)
		assert.Contains(t, r.err, "Canceled: nothing was changed.")
		assert.Nil(t, f.applied, "answer %q", in)
	}
}

func TestModuleEnableFirewall_YesKeepsAll(t *testing.T) {
	f := &fakeModules{plan: keepPlan()}
	r := runModule(t, moduleDeps(f), "", "enable", "firewall", "--yes")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "These ports stay open: 443/tcp (caddy), 51820/udp\n")
	assert.NotContains(t, r.out, install.KeepQuestion)
	require.NotNil(t, f.applied)
	assert.Empty(t, f.applied.ClosePorts)
	assert.NotContains(t, r.out, "Continue?")
}

func TestModuleDisableCertificate_InvalidCertChangesNothing(t *testing.T) {
	f := &fakeModules{planErr: &certfile.Error{Cause: "The provided certificate expired on Jan 1, 2026.", Fix: "Renew it, then run it again."}}
	r := runModule(t, moduleDeps(f), "y\n", "disable", "certificate", "--cert", "/c.pem", "--key", "/k.pem", "--yes")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "The provided certificate expired on Jan 1, 2026.")
	assert.Contains(t, r.err, "Renew it, then run it again.")
	assert.Nil(t, f.applied, "Apply never called")
	assert.Equal(t, install.ModuleOptions{CertFile: "/c.pem", KeyFile: "/k.pem"}, f.gotOpts)
	assert.Equal(t, modules.Certificate, f.gotName)
	assert.False(t, f.gotEnable)
}

func TestModuleEnable_ApplyFailure(t *testing.T) {
	f := &fakeModules{applyErr: &install.StepError{Cause: "Let's Encrypt cannot reach this server.", Fix: "Open port 80."}}
	r := runModule(t, moduleDeps(f), "", "enable", "certificate", "--yes")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "Let's Encrypt cannot reach this server.\nOpen port 80.")
}

func TestModule_RequiresRoot(t *testing.T) {
	for _, sub := range []string{"enable", "disable"} {
		f := &fakeModules{}
		deps := moduleDeps(f)
		deps.IsRoot = func() bool { return false }
		r := runModule(t, deps, "", sub, "protection")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Run it with sudo: sudo basalith module "+sub)
		assert.False(t, f.opened)
	}
}

func TestModule_UnknownName(t *testing.T) {
	f := &fakeModules{}
	r := runModule(t, moduleDeps(f), "", "enable", "xyz")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "unknown module: xyz (modules: certificate, firewall, protection, backups, cache, console, alerts, updates)")
	assert.False(t, f.opened)
}

// The old French name of a module fails exactly like any unknown module.
func TestModule_FrenchNameUnknown(t *testing.T) {
	f := &fakeModules{}
	unknown := runModule(t, moduleDeps(f), "", "enable", "xyz")
	r := runModule(t, moduleDeps(f), "", "enable", "certificat")
	assert.Equal(t, unknown.code, r.code)
	assert.Equal(t, unknown.out, r.out)
	assert.Equal(t, strings.ReplaceAll(unknown.err, "xyz", "certificat"), r.err)
	assert.False(t, f.opened)
	assert.Nil(t, f.applied)
}

func TestModuleEnable_ACMEOptionsHidden(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(ca, []byte("CA"), 0o600))
	f := &fakeModules{}
	r := runModule(t, moduleDeps(f), "", "enable", "certificate", "--yes", "--acme-directory", "https://pebble/dir", "--acme-ca-cert", ca)
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, install.ModuleOptions{ACMEDirectory: "https://pebble/dir", ACMECACert: []byte("CA")}, f.gotOpts)

	r = runModule(t, moduleDeps(f), "", "enable", "--help")
	assert.NotContains(t, r.out, "acme")
}

// Decision: on or off, alerts say which channels are configured.
func TestModuleList_AlertsOnShowsChannels(t *testing.T) {
	v := listView()
	v.Modules[modules.Alerts] = true
	v.AlertChannels = []string{"discord"}
	r := runModule(t, Deps{ModuleView: func() (modules.View, bool, error) { return v, false, nil }}, "", "list")
	require.Equal(t, 0, r.code)
	assert.Contains(t, r.out, "alerts       enabled     Telegram: not configured · Discord: configured\n")
}

// A basalith.conf that does not read as settings: the view from
// modules.json, flagged as stale.
func TestModuleViewFrom_InvalidConfFallsBack(t *testing.T) {
	root := t.TempDir()
	files := system.Files{Root: root}
	s := config.DefaultSettings()
	require.NoError(t, modules.WriteView(files, s.View(nil)))
	data, err := config.FormatFile(map[string]string{"BASALITH_MODULE_FIREWALL": "maybe", "BASALITH_POOLER_PORT": "x"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, config.DefaultFile), data, 0o640))
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(root, config.DefaultFile), old, old))

	v, stale, err := ModuleViewFrom(files)
	require.NoError(t, err)
	assert.True(t, stale)
	assert.Equal(t, s.View(nil).Modules, v.Modules)
}

func TestModuleDisableCache_TypedPhrase(t *testing.T) {
	plan := install.ModulePlan{StrongConfirm: true, ConfirmPhrase: install.CacheRemovePhrase}
	f := &fakeModules{plan: plan}
	r := runModule(t, moduleDeps(f), "cache\n", "disable", "cache")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.out, "Type \"remove cache\" to confirm: ")
	assert.Nil(t, f.applied, "the module name is not the phrase")

	f = &fakeModules{plan: plan}
	r = runModule(t, moduleDeps(f), "remove cache\n", "disable", "cache")
	require.Equal(t, 0, r.code, r.err)
	require.NotNil(t, f.applied)
	assert.Equal(t, install.CacheRemovePhrase, f.applied.Confirmation)

	// A script: --yes without a terminal confirms.
	f = &fakeModules{plan: plan}
	r = runModule(t, moduleDeps(f), "", "disable", "cache", "--yes")
	require.Equal(t, 0, r.code, r.err)
	require.NotNil(t, f.applied)
	assert.Equal(t, install.CacheRemovePhrase, f.applied.Confirmation)
}
