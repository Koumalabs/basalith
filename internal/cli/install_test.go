package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
)

// fakeInstall plays the role of the installer: scripted checks and
// events.
type fakeInstall struct {
	events chan<- install.Event
	checks []hostcheck.Result
	saved  install.Inputs
	done   int
	tsIP   string
	// publicIP is what PublicIP returns.
	publicIP string
	runEvs   []install.Event
	runErr   error
	sum      install.Summary
	cancel   context.CancelFunc
	gotRun   *install.Inputs
	gotChk   *install.Inputs
	closed   bool
	// preview is what Preview returns; gotPrev what it received.
	preview    install.Preview
	previewErr error
	gotPrev    *install.Inputs
	// keep is what KeepCandidates returns; gotKeep what it received.
	keep    []install.Keep
	gotKeep *install.Inputs
	// reserved is what Reserved returns.
	reserved []install.Reserved
	// checksFor, if given, replaces checks: the results for these choices.
	checksFor func(install.Inputs) []hostcheck.Result
	// previewCheck, if given, refuses some choices in Preview.
	previewCheck func(install.Inputs) error
	// checkCalls and recheckCalls count the runs; gotRecheckPrev is the
	// last prev given to Recheck.
	checkCalls, recheckCalls int
	gotRecheckPrev           []hostcheck.Result
}

// Recheck plays Installer.Recheck: the results for these choices.
func (f *fakeInstall) Recheck(_ context.Context, in install.Inputs, prev []hostcheck.Result) []hostcheck.Result {
	f.recheckCalls++
	f.gotRecheckPrev = prev
	f.gotChk = &in
	if f.checksFor != nil {
		return f.checksFor(in)
	}
	return f.checks
}

func (f *fakeInstall) Reserved(context.Context, install.Inputs) ([]install.Reserved, error) {
	return f.reserved, nil
}

func (f *fakeInstall) KeepCandidates(_ context.Context, in install.Inputs) ([]install.Keep, error) {
	f.gotKeep = &in
	return f.keep, nil
}

func (f *fakeInstall) Checks(_ context.Context, in install.Inputs) []hostcheck.Result {
	f.checkCalls++
	f.gotChk = &in
	if f.checksFor != nil {
		return f.checksFor(in)
	}
	return f.checks
}

func (f *fakeInstall) Run(ctx context.Context, in install.Inputs) (install.Summary, error) {
	f.gotRun = &in
	for _, e := range f.runEvs {
		f.events <- e
	}
	if f.cancel != nil {
		f.cancel()
		return install.Summary{}, ctx.Err()
	}
	return f.sum, f.runErr
}

func (f *fakeInstall) Saved() (install.Inputs, int, error) { return f.saved, f.done, nil }

// Preview returns f.preview; without modules given, the default ones (console
// on: the password is asked for).
func (f *fakeInstall) Preview(in install.Inputs) (install.Preview, error) {
	f.gotPrev = &in
	p := f.preview
	if p.Settings.Modules == nil {
		p.Settings.Modules = modules.Defaults()
	}
	if f.previewCheck != nil {
		if err := f.previewCheck(in); err != nil {
			return p, err
		}
	}
	return p, f.previewErr
}

func (f *fakeInstall) Tailscale(context.Context) (string, string, bool) {
	return f.tsIP, "vps.ts.net", f.tsIP != ""
}

func (f *fakeInstall) DetectedIP() string { return f.publicIP }

func okChecks() []hostcheck.Result {
	return []hostcheck.Result{
		{ID: "system", Title: "System", Detail: "Ubuntu 24.04 · 4 cores · 7.8 GB RAM · 76 GB free", Status: hostcheck.OK},
		{ID: "conflicts", Title: "Ports and Postgres", Detail: "no Postgres, no service on 80, 5432, 6432, 7400", Status: hostcheck.OK},
		{ID: "docker", Title: "Docker", Detail: "Docker is not installed: I will install it", Status: hostcheck.OK},
		{ID: "dns", Title: "DNS", Detail: "db.example.com points to this server", Status: hostcheck.OK},
		{ID: "port80", Title: "Port 80", Detail: "reachable from the Internet", Status: hostcheck.OK},
		{ID: "pooler", Title: "Pooler port", Detail: "from your computer, run: nc -vz db.example.com 6432", Status: hostcheck.Pending},
	}
}

func allSteps() []install.Event {
	var evs []install.Event
	for i, title := range install.StepTitles() {
		evs = append(evs,
			install.Event{Kind: install.StepStarted, Step: i + 1, Title: title},
			install.Event{Kind: install.StepDone, Step: i + 1, Title: title, Detail: "done", Elapsed: 2 * time.Second})
	}
	return append(evs, install.Event{Kind: install.Finished, Elapsed: 161 * time.Second})
}

type installRun struct {
	code     int
	out, err string
	built    bool
}

func runInstall(t *testing.T, f *fakeInstall, stdin string, root bool, args ...string) installRun {
	t.Helper()
	var out, errb bytes.Buffer
	var r installRun
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if f.cancel != nil {
		f.cancel = cancel
	}
	cmd := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader(stdin),
		IsRoot: func() bool { return root },
		Install: func(events chan<- install.Event) (InstallService, func(), error) {
			r.built = true
			f.events = events
			return f, func() { f.closed = true }, nil
		},
	})
	cmd.SetArgs(append([]string{"install"}, args...))
	r.code = Run(ctx, cmd)
	r.out, r.err = out.String(), errb.String()
	return r
}

func TestInstallCommand_RequiresRoot(t *testing.T) {
	f := &fakeInstall{}
	r := runInstall(t, f, "solid-password\n", false, "--domain", "db.example.com", "--email", "you@example.com", "--yes")
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "Run it with sudo: sudo basalith install\n", r.err)
	assert.False(t, r.built)
}

func TestInstallCommand_TextMode(t *testing.T) {
	args := []string{"--domain", "db.example.com", "--email", "you@example.com", "--yes"}
	const pw = "solid-password"

	t.Run("success", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), sum: install.Summary{
			Elapsed: 161 * time.Second, SSHCommand: "ssh -L 7400:127.0.0.1:7400 admin@203.0.113.10",
			ConsoleURL: "http://localhost:7400", AdminEmail: "you@example.com", LogDir: "/var/log/basalith/",
		}}
		r := runInstall(t, f, pw+"\n", true, args...)
		require.Equal(t, 0, r.code, r.out+r.err)
		require.NotNil(t, f.gotRun)
		assert.Equal(t, install.Inputs{Domain: "db.example.com", Email: "you@example.com", AdminPassword: pw}, *f.gotRun,
			"pooler port not given: 0, the basalith.conf value is kept")
		assert.Equal(t, *f.gotRun, *f.gotChk)
		assert.True(t, f.closed)

		assert.Contains(t, r.out, "  ✓ System            Ubuntu 24.04 · 4 cores · 7.8 GB RAM · 76 GB free\n")
		assert.Contains(t, r.out, "  … Pooler port       from your computer, run: nc -vz db.example.com 6432\n")
		assert.Contains(t, r.out, "  … Docker\n")
		assert.Contains(t, r.out, "  ✓ Docker: done (2 s)\n")
		assert.Contains(t, r.out, "  ✓ Console and administrator account: done (2 s)\n")
		assert.Contains(t, r.out, "✓ Basalith is installed.  2 min 41 s\n")
		assert.Contains(t, r.out, "     ssh -L 7400:127.0.0.1:7400 admin@203.0.113.10\n")
		assert.Contains(t, r.out, "     then  http://localhost:7400\n")
		assert.Contains(t, r.out, "Administrator account  you@example.com · password chosen at install\n")
		assert.Contains(t, r.out, "Logs                   /var/log/basalith/\n")
		assert.NotContains(t, r.out, "Tailscale")
		assert.NotContains(t, r.out+r.err, pw)
	})

	t.Run("SSH outside the public IP", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), sum: install.Summary{
			SSHCommand: "ssh -L 7400:127.0.0.1:7400 " + install.SSHPlaceholder,
			ConsoleURL: "http://localhost:7400", AdminEmail: "you@example.com", LogDir: "/var/log/basalith/",
		}}
		r := runInstall(t, f, pw+"\n", true, args...)
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.Contains(t, r.out, "     ssh -L 7400:127.0.0.1:7400 <your-ssh-access>\n     "+install.SSHPlaceholderLine+"\n")
	})

	t.Run("blocking check failed", func(t *testing.T) {
		checks := okChecks()
		checks[4] = hostcheck.Result{ID: "port80", Title: "Port 80", Detail: "port 80 of this server is unreachable from the Internet",
			Fix: "Open 80/tcp in your hosting provider's firewall, then press Enter.", Status: hostcheck.Failed, Blocking: true}
		f := &fakeInstall{checks: checks}
		r := runInstall(t, f, pw+"\n", true, args...)
		assert.Equal(t, 1, r.code)
		assert.Nil(t, f.gotRun, "nothing is run")
		assert.Contains(t, r.out, "  ✗ Port 80           port 80 of this server is unreachable from the Internet\n"+
			"                      → Open 80/tcp in your hosting provider's firewall, then press Enter.\n")
		assert.Contains(t, r.out, "Nothing was changed.")
		assert.Contains(t, r.out, "Full log: /var/log/basalith/install.log")
	})

	t.Run("step failed", func(t *testing.T) {
		se := &install.StepError{Cause: "The container did not start: the disk is full (0.3 GB free).",
			Fix: "Free at least 5 GB, for example: sudo journalctl --vacuum-size=200M for the whole system journal.", Log: "/var/log/basalith/install.log"}
		evs := allSteps()[:6] // steps 1 to 3 done
		evs = append(evs,
			install.Event{Kind: install.StepStarted, Step: 4, Title: "Postgres"},
			install.Event{Kind: install.StepFailed, Step: 4, Title: "Postgres", Err: se})
		f := &fakeInstall{checks: okChecks(), runEvs: evs, runErr: se}
		r := runInstall(t, f, pw+"\n", true, args...)
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.out, "  ✗ Postgres\n"+
			"      The container did not start: the disk is full (0.3 GB free).\n"+
			"      → Free at least 5 GB, for example: sudo journalctl --vacuum-size=200M for the whole system journal.\n"+
			"      Full log: /var/log/basalith/install.log\n")
		assert.Contains(t, r.out, "Run sudo basalith install again: the 3 finished steps will not be redone.\n")
	})

	t.Run("Ctrl-C", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps()[:2], cancel: func() {}}
		r := runInstall(t, f, pw+"\n", true, args...)
		assert.Equal(t, 130, r.code)
		assert.Contains(t, r.err, "Canceled")
		assert.NotContains(t, r.out, "✗")
	})

	t.Run("password too short", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks()}
		r := runInstall(t, f, "short\n", true, args...)
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "12 characters minimum")
		assert.Nil(t, f.gotChk)
	})

	t.Run("missing domain", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks()}
		r := runInstall(t, f, pw+"\n", true, "--email", "you@example.com", "--yes")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "--domain")
		assert.Nil(t, f.gotChk)
	})

	t.Run("resume: the saved choices serve as defaults", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), done: 3, tsIP: "100.64.0.10",
			saved: install.Inputs{Domain: "db.example.com", Email: "you@example.com", AdminEmail: "admin@example.com", PoolerPort: 7432}}
		r := runInstall(t, f, pw+"\n", true, "--yes")
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.Equal(t, install.Inputs{Domain: "db.example.com", Email: "you@example.com", AdminEmail: "admin@example.com",
			AdminPassword: pw}, *f.gotRun, "Tailscale not chosen at the first install; the port stays the basalith.conf one")
	})

	t.Run("Tailscale detected: chosen by default, --no-tailscale rules it out", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), tsIP: "100.64.0.10",
			sum: install.Summary{TailscaleURL: "http://100.64.0.10:7400"}}
		r := runInstall(t, f, pw+"\n", true, args...)
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.True(t, f.gotRun.UseTailscale)
		assert.Contains(t, r.out, "Tailscale detected: also at http://100.64.0.10:7400\n")
		assert.Contains(t, r.out, "the console will also be at 100.64.0.10:7400.\n")

		// The console port comes from the settings.
		f = &fakeInstall{checks: okChecks(), runEvs: allSteps(), tsIP: "100.64.0.10",
			preview: install.Preview{Settings: config.Settings{ConsolePort: 7500}}}
		r = runInstall(t, f, pw+"\n", true, args...)
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.Contains(t, r.out, "the console will also be at 100.64.0.10:7500.\n")

		f = &fakeInstall{checks: okChecks(), runEvs: allSteps(), tsIP: "100.64.0.10"}
		r = runInstall(t, f, pw+"\n", true, append(args, "--no-tailscale")...)
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.False(t, f.gotRun.UseTailscale)
	})

	t.Run("--tailscale without Tailscale", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks()}
		r := runInstall(t, f, pw+"\n", true, append(args, "--tailscale")...)
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Tailscale")
		assert.Nil(t, f.gotChk)
	})
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0 s", 400 * time.Millisecond: "0 s", 38 * time.Second: "38 s", 161 * time.Second: "2 min 41 s",
		120 * time.Second: "2 min", 3725 * time.Second: "62 min 5 s",
	} {
		assert.Equal(t, want, formatDuration(d), d.String())
	}
}

func TestInstallCommand_TailscaleChoiceReachesTUI(t *testing.T) {
	old := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return true }
	t.Cleanup(func() { stdinIsTerminal = old })

	for _, c := range []struct {
		args []string
		want *bool
	}{
		{nil, nil},
		{[]string{"--tailscale"}, boolPtr(true)},
		{[]string{"--no-tailscale"}, boolPtr(false)},
	} {
		var got *bool
		var defaults install.Inputs
		called := false
		cmd := NewRootCommand(Deps{Out: io.Discard, Err: io.Discard, In: strings.NewReader(""),
			IsRoot: func() bool { return true },
			InstallTUI: func(_ context.Context, in install.Inputs, ts *bool) error {
				called, got, defaults = true, ts, in
				return nil
			}})
		cmd.SetArgs(append([]string{"install", "--domain", "db.example.com"}, c.args...))
		require.Equal(t, 0, Run(context.Background(), cmd), c.args)
		require.True(t, called, c.args)
		assert.Equal(t, c.want, got, c.args)
		assert.Equal(t, "db.example.com", defaults.Domain)
		assert.Zero(t, defaults.PoolerPort, "not given: the basalith.conf value")
	}
}

func boolPtr(b bool) *bool { return &b }

func TestInstallCommand_PrepFailure(t *testing.T) {
	args := []string{"--domain", "db.example.com", "--email", "you@example.com", "--yes"}
	se := &install.StepError{Cause: "basalith.conf has disappeared while Postgres is already installed: its passwords are lost.",
		Fix: "Put /etc/basalith/basalith.conf back from a backup of /etc/basalith.", Log: "/var/log/basalith/install.log"}
	want := "  ✗ Preparation\n" +
		"      basalith.conf has disappeared while Postgres is already installed: its passwords are lost.\n" +
		"      → Put /etc/basalith/basalith.conf back from a backup of /etc/basalith.\n" +
		"      Full log: /var/log/basalith/install.log\n"

	t.Run("with the event", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runErr: se,
			runEvs: []install.Event{{Kind: install.StepFailed, Step: 0, Title: install.PrepTitle, Err: se}}}
		r := runInstall(t, f, "solid-password\n", true, args...)
		assert.Equal(t, 1, r.code)
		assert.Equal(t, 1, strings.Count(r.out, "✗ Preparation"))
		assert.Contains(t, r.out, want)
	})
	t.Run("without an event", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runErr: se}
		r := runInstall(t, f, "solid-password\n", true, args...)
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.out, want)
		assert.Contains(t, r.out, "Run sudo basalith install again once the problem is fixed.")
	})
}

func TestInstall_WithoutFlag(t *testing.T) {
	f := &fakeInstall{checks: okChecks(), runEvs: allSteps()}
	r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes",
		"--without", "certificate", "--without", "firewall", "--cert", "/etc/ssl/fullchain.pem", "--key", "/etc/ssl/privkey.pem",
		"--postgres-port", "5433", "--console-port", "7500", "--pooler-port", "7000", "--open-ports", "443,8080")
	require.Equal(t, 0, r.code, r.out+r.err)
	require.NotNil(t, f.gotRun)
	assert.Equal(t, []modules.Name{modules.Certificate, modules.Firewall}, f.gotRun.Without)
	assert.Equal(t, "/etc/ssl/fullchain.pem", f.gotRun.CertFile)
	assert.Equal(t, "/etc/ssl/privkey.pem", f.gotRun.KeyFile)
	assert.Equal(t, 5433, f.gotRun.PostgresPort)
	assert.Equal(t, 7500, f.gotRun.ConsolePort)
	assert.Equal(t, 7000, f.gotRun.PoolerPort)
	assert.Equal(t, []int{443, 8080}, f.gotRun.ExtraPorts)
	require.NotNil(t, f.gotPrev)
	// Preview comes before reading the password: it says whether one is needed.
	want := *f.gotRun
	want.AdminPassword = ""
	assert.Equal(t, want, *f.gotPrev)
}

func TestInstall_OpenPortsInvalid(t *testing.T) {
	f := &fakeInstall{checks: okChecks()}
	r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes",
		"--open-ports", "443,abc")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "--open-ports")
	assert.Nil(t, f.gotRun)
}

func TestInstall_WithoutUnknownModule(t *testing.T) {
	f := &fakeInstall{checks: okChecks()}
	r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes",
		"--without", "nginx")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "unknown module")
	assert.Nil(t, f.gotChk)
	assert.Nil(t, f.gotRun)
}

func TestInstall_PrintsSettingChanges(t *testing.T) {
	warn := "The pooler port goes from 6432 to 7000: the apps' URLs change (DATABASE_URL and DIRECT_URL). Copy them again from the console once the install is finished."
	f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), preview: install.Preview{
		Changes:  []install.SettingChange{{Key: "BASALITH_POOLER_PORT", Old: "6432", New: "7000"}},
		Warnings: []string{warn},
	}}
	r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes",
		"--pooler-port", "7000")
	require.Equal(t, 0, r.code, r.out+r.err)
	change := strings.Index(r.out, "Setting changed: BASALITH_POOLER_PORT 6432 → 7000\n")
	w := strings.Index(r.out, warn+"\n")
	checks := strings.Index(r.out, "Checks")
	require.GreaterOrEqual(t, change, 0, r.out)
	assert.Greater(t, w, change)
	assert.Greater(t, checks, w, "before the checks")
}

func TestInstall_PreviewErrorStops(t *testing.T) {
	f := &fakeInstall{checks: okChecks(), previewErr: &install.StepError{
		Cause: "basalith.conf is invalid: BASALITH_CONSOLE_PORT and BASALITH_POOLER_PORT are both 6432: each component needs its own port.",
		Fix:   "Fix /etc/basalith/basalith.conf, then run \"sudo basalith install\" again.",
	}}
	r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "basalith.conf is invalid")
	assert.Contains(t, r.err, "Fix /etc/basalith/basalith.conf")
	assert.Nil(t, f.gotChk)
	assert.Nil(t, f.gotRun)
}

// keepInstall: the firewall is on and the table does not filter yet:
// nginx listens on 443, wireguard on 51820/udp and an app on a private
// address; the file's list already contains 8080.
func keepInstall() *fakeInstall {
	s := config.DefaultSettings()
	s.ExtraPorts = []int{8080}
	return &fakeInstall{checks: okChecks(), runEvs: allSteps(), preview: install.Preview{Settings: s},
		keep: []install.Keep{
			{PortProto: firewall.PortProto{Port: 443, Proto: "tcp"}, Program: "nginx"},
			{PortProto: firewall.PortProto{Port: 5000, Proto: "tcp"}, Program: "app"},
			{PortProto: firewall.PortProto{Port: 51820, Proto: "udp"}, Program: "wireguard"},
		},
		reserved: []install.Reserved{{Exposed: hostcheck.Exposed{Port: 8081, Program: "docker-proxy"}, What: install.WhatDockerPublished}}}
}

const (
	keepLine     = "These ports stay open: 443/tcp (nginx), 5000/tcp (app), 51820/udp (wireguard)\n"
	keepQuestion = "Type the ports to close (for example 8080/tcp 51820/udp), or press Enter to keep them all: "
	dockerLine   = "docker-proxy is listening on 8081: port published by a Docker container, which the Basalith firewall does not close: nothing to add.\n"
)

// Enter keeps every port: nothing to close, the installer adds them.
func TestInstall_KeepsEveryOpenPort(t *testing.T) {
	args := []string{"--domain", "db.example.com", "--email", "you@example.com"}
	f := keepInstall()
	r := runInstall(t, f, "solid-password\n\n", true, args...)
	require.Equal(t, 0, r.code, r.out+r.err)
	require.NotNil(t, f.gotKeep)
	assert.Contains(t, r.out, dockerLine)
	assert.Contains(t, r.out, keepLine+keepQuestion)
	require.NotNil(t, f.gotRun)
	assert.Empty(t, f.gotRun.ClosePorts)
	assert.Nil(t, f.gotRun.ExtraPorts, "the installer adds the kept ports itself")
	assert.Less(t, strings.Index(r.out, "Checks"), strings.Index(r.out, "These ports"))
	assert.Less(t, strings.Index(r.out, "These ports"), strings.Index(r.out, "Installation"))
}

// Typing a port closes it; a port outside the list is asked again.
func TestInstall_TypedPortClosed(t *testing.T) {
	args := []string{"--domain", "db.example.com", "--email", "you@example.com"}
	f := keepInstall()
	r := runInstall(t, f, "solid-password\n51820/udp\n", true, args...)
	require.Equal(t, 0, r.code, r.out+r.err)
	assert.Equal(t, []firewall.PortProto{{Port: 51820, Proto: "udp"}}, f.gotRun.ClosePorts)

	f = keepInstall()
	r = runInstall(t, f, "solid-password\n9999\n5000 443\n", true, args...)
	require.Equal(t, 0, r.code, r.out+r.err)
	assert.Contains(t, r.out, "9999/tcp is not in the list.\n"+keepQuestion)
	assert.Equal(t, []firewall.PortProto{{Port: 5000, Proto: "tcp"}, {Port: 443, Proto: "tcp"}}, f.gotRun.ClosePorts)
}

func TestInstall_YesKeepsEveryOpenPort(t *testing.T) {
	f := keepInstall()
	r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes")
	require.Equal(t, 0, r.code, r.out+r.err)
	assert.Contains(t, r.out, keepLine)
	assert.NotContains(t, r.out, "Type the ports")
	assert.Empty(t, f.gotRun.ClosePorts)
}

// No candidate (table already filtering, UFW, new server): no list, no question.
func TestInstall_NothingToKeep(t *testing.T) {
	f := keepInstall()
	f.keep, f.reserved = nil, nil
	r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com")
	require.Equal(t, 0, r.code, r.out+r.err)
	assert.NotContains(t, r.out, "These ports")
	assert.NotContains(t, r.out, "Type the ports")
}

func TestInstall_KeepNotAskedWithoutFirewallOrOnFailure(t *testing.T) {
	args := []string{"--domain", "db.example.com", "--email", "you@example.com", "--yes"}
	// Firewall disabled: Basalith closes nothing.
	f := keepInstall()
	f.preview.Settings.Modules[modules.Firewall] = false
	r := runInstall(t, f, "solid-password\n", true, args...)
	require.Equal(t, 0, r.code, r.out+r.err)
	assert.Nil(t, f.gotKeep)
	assert.NotContains(t, r.out, "These ports")

	// Blocking check failed: no question.
	f = keepInstall()
	f.checks[4].Status, f.checks[4].Blocking = hostcheck.Failed, true
	r = runInstall(t, f, "solid-password\n", true, args...)
	assert.Equal(t, 1, r.code)
	assert.Nil(t, f.gotKeep)
}

func TestInstall_ReservedPortSaid(t *testing.T) {
	const line = "nginx is listening on 7400: this port will be closed (port reserved for the Basalith console).\n"
	for _, yes := range []bool{false, true} {
		args := []string{"--domain", "db.example.com", "--email", "you@example.com"}
		if yes {
			args = append(args, "--yes")
		}
		f := keepInstall()
		f.keep = nil
		f.reserved = []install.Reserved{{Exposed: hostcheck.Exposed{Port: 7400, Program: "nginx"}, What: hostcheck.WhatConsole}}
		r := runInstall(t, f, "solid-password\n", true, args...)
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.Contains(t, r.out, line, "--yes=%v", yes)
		assert.NotContains(t, r.out, "Type the ports")
		assert.Less(t, strings.Index(r.out, line), strings.Index(r.out, "Installation"))
		assert.Empty(t, f.gotRun.ClosePorts)
	}
	// Firewall disabled: nothing is closed, nothing is said.
	f := keepInstall()
	f.preview.Settings.Modules[modules.Firewall] = false
	f.reserved = []install.Reserved{{Exposed: hostcheck.Exposed{Port: 7400, Program: "nginx"}, What: hostcheck.WhatConsole}}
	r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes")
	require.Equal(t, 0, r.code, r.out+r.err)
	assert.NotContains(t, r.out, "reserved")
}

func TestPrintSummary_ProvidedCert(t *testing.T) {
	var b bytes.Buffer
	printSummary(&b, install.Summary{SSHCommand: "ssh x", ConsoleURL: "http://localhost:7400", AdminEmail: "a@b.c", LogDir: install.LogDir})
	assert.NotContains(t, b.String(), "cert reload")

	b.Reset()
	printSummary(&b, install.Summary{SSHCommand: "ssh x", ConsoleURL: "http://localhost:7400", AdminEmail: "a@b.c", LogDir: install.LogDir, ProvidedCert: true})
	assert.Contains(t, b.String(), install.DeployHookLine)
	assert.Contains(t, b.String(), install.DeployHookScript)
	assert.Contains(t, b.String(), "/usr/local/bin/basalith cert reload")
}

func TestPrintSummary_SelfSigned(t *testing.T) {
	var b bytes.Buffer
	printSummary(&b, install.Summary{SSHCommand: "ssh x", ConsoleURL: "http://localhost:7400", AdminEmail: "a@b.c", LogDir: install.LogDir, CertFingerprint: "AB:CD"})
	assert.Contains(t, b.String(), "Certificate: self-signed, fingerprint AB:CD\n")
	b.Reset()
	printSummary(&b, install.Summary{SSHCommand: "ssh x", ConsoleURL: "http://localhost:7400", AdminEmail: "a@b.c", LogDir: install.LogDir})
	assert.NotContains(t, b.String(), "self-signed")
}

func TestPrintSummary_UnprovenAddress(t *testing.T) {
	var b bytes.Buffer
	printSummary(&b, install.Summary{SSHCommand: "ssh x", ConsoleURL: "http://localhost:7400", AdminEmail: "a@b.c", LogDir: install.LogDir, UnprovenAddress: "203.0.113.20"})
	assert.Contains(t, b.String(), install.AddressUnprovenLine("203.0.113.20")+"\n")
	b.Reset()
	printSummary(&b, install.Summary{ConsoleOff: true, LogDir: install.LogDir, UnprovenAddress: "203.0.113.20"})
	assert.Contains(t, b.String(), install.AddressUnprovenLine("203.0.113.20")+"\n")
	b.Reset()
	printSummary(&b, install.Summary{SSHCommand: "ssh x", ConsoleURL: "http://localhost:7400", AdminEmail: "a@b.c", LogDir: install.LogDir})
	assert.NotContains(t, b.String(), "Nothing proves")
}

func TestPrintSummary_PrivateAddress(t *testing.T) {
	var b bytes.Buffer
	printSummary(&b, install.Summary{SSHCommand: "ssh x", ConsoleURL: "http://localhost:7400", AdminEmail: "a@b.c", LogDir: install.LogDir, PrivateAddress: "192.168.64.3"})
	assert.Contains(t, b.String(), install.AddressPrivateLine("192.168.64.3")+"\n")
	b.Reset()
	printSummary(&b, install.Summary{ConsoleOff: true, LogDir: install.LogDir, PrivateAddress: "192.168.64.3"})
	assert.Contains(t, b.String(), install.AddressPrivateLine("192.168.64.3")+"\n")
	b.Reset()
	printSummary(&b, install.Summary{SSHCommand: "ssh x", ConsoleURL: "http://localhost:7400", AdminEmail: "a@b.c", LogDir: install.LogDir})
	assert.NotContains(t, b.String(), "private address")
}

func TestInstallCommand_PasswordOnlyForConsole(t *testing.T) {
	args := []string{"--domain", "db.example.com", "--email", "you@example.com", "--yes"}

	t.Run("console disabled: no password read", func(t *testing.T) {
		off := modules.Defaults()
		off[modules.Console] = false
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), preview: install.Preview{Settings: config.Settings{Modules: off}}}
		r := runInstall(t, f, "", true, args...)
		require.Equal(t, 0, r.code, r.out+r.err)
		require.NotNil(t, f.gotRun)
		assert.Empty(t, f.gotRun.AdminPassword)
		assert.NotContains(t, r.err, "12 characters minimum")
	})

	t.Run("step 8 done: no password read", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), done: 8,
			saved: install.Inputs{Domain: "db.example.com", Email: "you@example.com"}}
		r := runInstall(t, f, "", true, "--yes")
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.Empty(t, f.gotRun.AdminPassword)
	})

	t.Run("console on: password required", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), done: 7,
			saved: install.Inputs{Domain: "db.example.com", Email: "you@example.com"}}
		r := runInstall(t, f, "", true, "--yes")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "12 characters minimum")
		assert.Nil(t, f.gotRun)
	})
}

func TestPrintSummary_ConsoleOff(t *testing.T) {
	var b bytes.Buffer
	printSummary(&b, install.Summary{ConsoleOff: true, LogDir: install.LogDir})
	out := b.String()
	assert.Contains(t, out, "Console: disabled (sudo basalith module enable console to enable it)\n")
	assert.NotContains(t, out, "ssh")
	assert.NotContains(t, out, "http://")
	assert.NotContains(t, out, "Administrator account")
	assert.NotContains(t, out, "Tailscale")
	assert.Contains(t, out, "Logs                   /var/log/basalith/\n")
}

func TestPrintSummary_NoAdmin(t *testing.T) {
	var b bytes.Buffer
	printSummary(&b, install.Summary{SSHCommand: "ssh x", ConsoleURL: "http://localhost:7400", AdminEmail: "a@b.c", LogDir: install.LogDir, NoAdmin: true})
	assert.Contains(t, b.String(), "Administrator account  no administrator account: create one with sudo basalith admin create a@b.c\n")
	assert.NotContains(t, b.String(), "password chosen")
}

func TestInstallCommand_ConsoleOffNoTailscaleConsoleLine(t *testing.T) {
	off := modules.Defaults()
	off[modules.Console] = false
	f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), tsIP: "100.64.0.10",
		preview: install.Preview{Settings: config.Settings{Modules: off}}}
	r := runInstall(t, f, "", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes")
	require.Equal(t, 0, r.code, r.out+r.err)
	assert.NotContains(t, r.out, "the console will also be at")
}

// A step already done is recognized by install.DetailAlreadyDone, not by
// its wording: one line, no duration.
func TestPrintSteps_AlreadyDone(t *testing.T) {
	events := make(chan install.Event, 2)
	events <- install.Event{Kind: install.StepDone, Step: 1, Title: "Docker", Detail: install.DetailAlreadyDone}
	events <- install.Event{Kind: install.StepDone, Step: 2, Title: "Firewall", Detail: "80 open", Elapsed: 2 * time.Second}
	close(events)
	var out strings.Builder
	p := printSteps(&out, events)
	assert.Equal(t, 2, p.done)
	assert.Equal(t, "  ✓ Docker: already done\n  ✓ Firewall: 80 open ("+formatDuration(2*time.Second)+")\n", out.String())
}

func TestInstallFlags_IP(t *testing.T) {
	const pw = "solid-password"

	t.Run("--ip fills Inputs.IP", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps()}
		r := runInstall(t, f, pw+"\n", true, "--ip", "203.0.113.5", "--email", "you@example.com", "--yes")
		require.Equal(t, 0, r.code, r.err)
		require.NotNil(t, f.gotRun)
		assert.Equal(t, "203.0.113.5", f.gotRun.IP)
		assert.Empty(t, f.gotRun.Domain)
	})

	t.Run("--domain and --ip together", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks()}
		r := runInstall(t, f, pw+"\n", true, "--domain", "db.example.com", "--ip", "203.0.113.5", "--email", "you@example.com", "--yes")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Give --domain or --ip, not both")
		assert.Nil(t, f.gotChk)
	})

	t.Run("neither, no public IP detected", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks()}
		r := runInstall(t, f, pw+"\n", true, "--email", "you@example.com", "--yes")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "No IP address found on this server: give it with --ip <address>, or give a domain with --domain")
		assert.Nil(t, f.gotChk)
	})

	t.Run("neither: the detected IP is used", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps(), publicIP: "203.0.113.7"}
		r := runInstall(t, f, pw+"\n", true, "--email", "you@example.com", "--yes")
		require.Equal(t, 0, r.code, r.err)
		require.NotNil(t, f.gotRun)
		assert.Equal(t, "203.0.113.7", f.gotRun.IP)
	})
}

func TestInstall_WithCache(t *testing.T) {
	f := &fakeInstall{checks: okChecks(), runEvs: allSteps()}
	r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes",
		"--with", "cache")
	require.Equal(t, 0, r.code, r.out+r.err)
	require.NotNil(t, f.gotRun)
	assert.Equal(t, []modules.Name{modules.Cache}, f.gotRun.With)
}

func TestInstall_WithOnlyOptIn(t *testing.T) {
	for _, m := range []string{"firewall", "alerts", "nginx"} {
		f := &fakeInstall{checks: okChecks()}
		r := runInstall(t, f, "solid-password\n", true, "--domain", "db.example.com", "--email", "you@example.com", "--yes",
			"--with", m)
		assert.Equal(t, 1, r.code, m)
		assert.Contains(t, r.err, "--with", m)
		assert.Nil(t, f.gotRun, m)
	}
}

func TestInstall_AutoRebootFlags(t *testing.T) {
	base := []string{"--domain", "db.example.com", "--email", "you@example.com", "--yes"}

	t.Run("both flags", func(t *testing.T) {
		f := &fakeInstall{checks: okChecks()}
		r := runInstall(t, f, "solid-password\n", true, append(base, "--auto-reboot", "--no-auto-reboot")...)
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Choose --auto-reboot or --no-auto-reboot, not both.")
		assert.Nil(t, f.gotChk)
	})

	for _, c := range []struct {
		args []string
		want *bool
	}{
		// --yes: no question, nil keeps the file value (off on a new install).
		{nil, nil},
		{[]string{"--auto-reboot"}, boolPtr(true)},
		{[]string{"--no-auto-reboot"}, boolPtr(false)},
	} {
		f := &fakeInstall{checks: okChecks(), runEvs: allSteps()}
		r := runInstall(t, f, "solid-password\n", true, append(base, c.args...)...)
		require.Equal(t, 0, r.code, r.out+r.err)
		require.NotNil(t, f.gotRun)
		assert.Equal(t, c.want, f.gotRun.AutoReboot, c.args)
		assert.NotContains(t, r.out, "Restart the server by itself", c.args)
	}
}

func TestInstall_AutoRebootReachesTUI(t *testing.T) {
	old := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return true }
	t.Cleanup(func() { stdinIsTerminal = old })

	for _, c := range []struct {
		args []string
		want *bool
	}{
		{nil, nil},
		{[]string{"--auto-reboot"}, boolPtr(true)},
		{[]string{"--no-auto-reboot"}, boolPtr(false)},
	} {
		var defaults install.Inputs
		cmd := NewRootCommand(Deps{Out: io.Discard, Err: io.Discard, In: strings.NewReader(""),
			IsRoot: func() bool { return true },
			InstallTUI: func(_ context.Context, in install.Inputs, _ *bool) error {
				defaults = in
				return nil
			}})
		cmd.SetArgs(append([]string{"install", "--domain", "db.example.com"}, c.args...))
		require.Equal(t, 0, Run(context.Background(), cmd), c.args)
		assert.Equal(t, c.want, defaults.AutoReboot, c.args)
	}
}

func TestPrintSummary_AutoReboot(t *testing.T) {
	var out bytes.Buffer
	printSummary(&out, install.Summary{ConsoleOff: true, LogDir: install.LogDir, AutoReboot: install.AutoRebootOff})
	assert.Contains(t, out.String(), "Automatic restart      off · Basalith tells you when Ubuntu asks for one\n")
	out.Reset()
	printSummary(&out, install.Summary{ConsoleOff: true, LogDir: install.LogDir, AutoReboot: install.AutoRebootOn})
	assert.Contains(t, out.String(), "Automatic restart      on · at night, after the security updates\n")
	out.Reset()
	printSummary(&out, install.Summary{ConsoleOff: true, LogDir: install.LogDir})
	assert.NotContains(t, out.String(), "Automatic restart")
}

func TestPrintSummary_AlertsOffer(t *testing.T) {
	var out bytes.Buffer
	printSummary(&out, install.Summary{ConsoleOff: true, LogDir: install.LogDir, AlertsOff: true, ProvidedCert: true})
	assert.True(t, strings.HasSuffix(out.String(), "\n"+install.AlertsOffer+"\n"), "the offer is the last line")
	out.Reset()
	printSummary(&out, install.Summary{ConsoleOff: true, LogDir: install.LogDir})
	assert.NotContains(t, out.String(), install.AlertsOffer)
}

// portChecks: the Postgres port 5432 (the default, 0) is held by an apt
// Postgres; any other port is free.
func portChecks(in install.Inputs) []hostcheck.Result {
	r := okChecks()
	if in.PostgresPort == 0 || in.PostgresPort == 5432 {
		taken := hostcheck.TakenPort{Port: 5432, Program: "postgres", Free: 5433}
		r[1] = hostcheck.Result{ID: "conflicts", Title: "Ports and Postgres", Status: hostcheck.Failed, Blocking: true,
			Detail: hostcheck.PostgresPortCause(taken), Fix: hostcheck.PostgresPortFix(taken.Free), PostgresPortTaken: &taken}
		return r
	}
	r[1].Detail = hostcheck.AptPostgresLine(5432, in.PostgresPort) + " No other service on 80, 6432, 7400"
	return r
}

func TestInstallCommand_PostgresPortTaken(t *testing.T) {
	const pw = "solid-password"
	base := []string{"--domain", "db.example.com", "--email", "you@example.com"}
	const question = "Port 5432 is used by postgres. Postgres port for Basalith [5433]: "

	t.Run("Enter takes the suggested port", func(t *testing.T) {
		f := &fakeInstall{checksFor: portChecks, runEvs: allSteps()}
		r := runInstall(t, f, pw+"\n\n", true, base...)
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.Contains(t, r.out, question)
		require.NotNil(t, f.gotRun)
		assert.Equal(t, 5433, f.gotRun.PostgresPort)
		assert.Contains(t, r.out, "A Postgres installed with apt is on port 5432: Basalith uses port 5433.")
		assert.NotContains(t, r.out, "✗")
		// Only the failed checks run again (no new DNS or Let's Encrypt test).
		assert.Equal(t, 1, f.checkCalls)
		assert.Equal(t, 1, f.recheckCalls)
		assert.Equal(t, portChecks(install.Inputs{}), f.gotRecheckPrev)
	})

	t.Run("a typed port, after a wrong answer", func(t *testing.T) {
		f := &fakeInstall{checksFor: portChecks, runEvs: allSteps(),
			previewCheck: func(in install.Inputs) error {
				if in.PostgresPort == 6432 {
					return errors.New("the Postgres port and the pooler port are the same (6432)")
				}
				return nil
			}}
		r := runInstall(t, f, pw+"\nabc\n6432\n6000\n", true, base...)
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.Equal(t, 3, strings.Count(r.out, question), r.out)
		assert.Contains(t, r.out, "Enter a port number between 1 and 65535.")
		assert.Contains(t, r.out, "the Postgres port and the pooler port are the same (6432)")
		require.NotNil(t, f.gotRun)
		assert.Equal(t, 6000, f.gotRun.PostgresPort)
	})

	t.Run("--yes refuses with the option to add", func(t *testing.T) {
		f := &fakeInstall{checksFor: portChecks, runEvs: allSteps()}
		r := runInstall(t, f, pw+"\n", true, append(base, "--yes")...)
		assert.Equal(t, 1, r.code)
		assert.Nil(t, f.gotRun, "nothing is run")
		assert.NotContains(t, r.out, "Postgres port for Basalith")
		assert.Contains(t, r.out, "  ✗ Ports and Postgres Port 5432 is used by postgres.\n"+
			"                      → Choose another port: sudo basalith install --postgres-port 5433\n")
		assert.Contains(t, r.out, "Nothing was changed.")
	})

	t.Run("no answer refuses, nothing chosen alone", func(t *testing.T) {
		f := &fakeInstall{checksFor: portChecks, runEvs: allSteps()}
		r := runInstall(t, f, pw+"\n", true, base...)
		assert.Equal(t, 1, r.code)
		assert.Nil(t, f.gotRun)
		assert.Contains(t, r.out, question)
		assert.Contains(t, r.out, "→ Choose another port: sudo basalith install --postgres-port 5433\n")
	})

	t.Run("--postgres-port is used as given", func(t *testing.T) {
		f := &fakeInstall{checksFor: portChecks, runEvs: allSteps()}
		r := runInstall(t, f, pw+"\n", true, append(base, "--yes", "--postgres-port", "5433")...)
		require.Equal(t, 0, r.code, r.out+r.err)
		assert.Equal(t, 5433, f.gotRun.PostgresPort)
		assert.NotContains(t, r.out, "Postgres port for Basalith")
	})
}
