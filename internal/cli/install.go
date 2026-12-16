package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
)

// InstallService is what `basalith install` asks of the installer
// (*install.Installer satisfies it).
type InstallService interface {
	Checks(ctx context.Context, in install.Inputs) []hostcheck.Result
	// Recheck runs again only the checks of prev that did not succeed.
	Recheck(ctx context.Context, in install.Inputs, prev []hostcheck.Result) []hostcheck.Result
	Run(ctx context.Context, in install.Inputs) (install.Summary, error)
	// Saved returns the choices read from basalith.conf and the number of steps
	// done.
	Saved() (install.Inputs, int, error)
	// Preview says, without changing anything, the settings that the choices change in
	// basalith.conf and what to know about it.
	Preview(in install.Inputs) (install.Preview, error)
	// KeepCandidates lists, without changing anything, the ports that stay
	// open when the Basalith table starts filtering.
	KeepCandidates(ctx context.Context, in install.Inputs) ([]install.Keep, error)
	// Reserved lists the programs listening on the Postgres or console
	// port (closed without a possible question) and the ports published by
	// Docker.
	Reserved(ctx context.Context, in install.Inputs) ([]install.Reserved, error)
	Tailscale(ctx context.Context) (ip, dnsName string, ok bool)
	// DetectedIP is the address to install with when none is given: the
	// public one of this server, otherwise its private one, or "".
	DetectedIP() string
}

const (
	notRootMsg    = "Run it with sudo: sudo basalith install"
	installCancel = "Canceled: run \"sudo basalith install\" again to resume; the steps already done will not be redone."
)

type installFlags struct {
	domain, ip, email                     string
	poolerPort, postgresPort, consolePort int
	without, with                         []string
	certFile, keyFile, extraPorts         string
	tailscale, noTS, yes                  bool
	autoReboot, noAutoReboot              bool
	acmeDir, acmeCA                       string
}

func newInstallCommand(deps Deps) *cobra.Command {
	var fl installFlags
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install Basalith on this server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: notRootMsg}
			}
			if err := refuseFrenchLeftovers(deps); err != nil {
				return err
			}
			if fl.tailscale && fl.noTS {
				return &ExitError{Code: 1, Msg: "Choose --tailscale or --no-tailscale, not both."}
			}
			if fl.autoReboot && fl.noAutoReboot {
				return &ExitError{Code: 1, Msg: "Choose --auto-reboot or --no-auto-reboot, not both."}
			}
			if err := runLockedInstall(cmd, deps, fl); err != nil {
				return err
			}
			// The enabled timer could not run the first check
			// (the lock was held): it is started, lock released.
			startUpdatesCheck(cmd.Context(), deps, cmd.OutOrStdout())
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&fl.domain, "domain", "", "domain name of the server (optional; A record pointing to this server)")
	f.StringVar(&fl.ip, "ip", "", "IP address of the server, used when there is no --domain (default: the one detected, public first; a private one works on a local network or VPN)")
	f.StringVar(&fl.email, "email", "", "email for Let's Encrypt and the administrator account")
	def := config.DefaultSettings()
	f.IntVar(&fl.poolerPort, "pooler-port", 0, fmt.Sprintf("pooler port open to the Internet (%d by default)", def.PoolerPort))
	f.IntVar(&fl.postgresPort, "postgres-port", 0, fmt.Sprintf("Postgres port, on 127.0.0.1 only (%d by default)", def.PostgresPort))
	f.IntVar(&fl.consolePort, "console-port", 0, fmt.Sprintf("console port (%d by default)", def.ConsolePort))
	f.StringSliceVar(&fl.without, "without", nil, "module to disable (repeatable): "+moduleNames())
	f.StringSliceVar(&fl.with, "with", nil, "module off by default to enable (repeatable): "+optInNames())
	f.StringVar(&fl.certFile, "cert", "", "full certificate (chain included) to use without the certificate module")
	f.StringVar(&fl.keyFile, "key", "", "key of the provided certificate")
	f.StringVar(&fl.extraPorts, "open-ports", "", "ports to open in addition in the firewall, separated by commas (e.g. 443,8080)")
	f.BoolVar(&fl.tailscale, "tailscale", false, "also make the console reachable over Tailscale")
	f.BoolVar(&fl.noTS, "no-tailscale", false, "console on 127.0.0.1 only, even if Tailscale is there")
	f.BoolVar(&fl.autoReboot, "auto-reboot", false, "let the updates module restart the server at night when Ubuntu asks for it")
	f.BoolVar(&fl.noAutoReboot, "no-auto-reboot", false, "never restart the server by itself: Basalith tells you when Ubuntu asks for it (default on a new install)")
	f.BoolVar(&fl.yes, "yes", false, "no interface: text mode, password read from the first line of the standard input")
	f.StringVar(&fl.acmeDir, "acme-directory", "", "ACME directory (tests)")
	f.StringVar(&fl.acmeCA, "acme-ca-cert", "", "ACME authority certificate (tests)")
	_ = f.MarkHidden("acme-directory")
	_ = f.MarkHidden("acme-ca-cert")
	return cmd
}

// runLockedInstall installs, in text mode or with the interface, under the
// common lock held until the end: a module change, a
// renewal or an update does not run at the same time.
func runLockedInstall(cmd *cobra.Command, deps Deps, fl installFlags) error {
	unlock, err := takeLock(cmd.Context(), deps, cmd.OutOrStdout(), 0, false)
	if err != nil {
		return err
	}
	defer unlock()
	if stdinIsTerminal(cmd.InOrStdin()) && !fl.yes && deps.InstallTUI != nil {
		in, err := fl.inputs(cmd)
		if err != nil {
			return err
		}
		if err := deps.InstallTUI(cmd.Context(), in, fl.tailscaleChoice()); err != nil {
			if cmd.Context().Err() != nil {
				return &ExitError{Code: 130, Msg: installCancel}
			}
			return err
		}
		return nil
	}
	return runTextInstall(cmd, deps, fl)
}

// autoRebootChoice keeps the difference between --auto-reboot,
// --no-auto-reboot and no option (nil: the value of basalith.conf, off on a
// new install; the interface asks the question).
func (fl installFlags) autoRebootChoice() *bool {
	switch {
	case fl.autoReboot:
		v := true
		return &v
	case fl.noAutoReboot:
		v := false
		return &v
	}
	return nil
}

// tailscaleChoice keeps the difference between --tailscale, --no-tailscale and
// no option (nil: the interface asks the question, "yes" by default).
func (fl installFlags) tailscaleChoice() *bool {
	switch {
	case fl.tailscale:
		v := true
		return &v
	case fl.noTS:
		v := false
		return &v
	}
	return nil
}

func moduleNames() string {
	var out []string
	for _, n := range modules.All() {
		out = append(out, string(n))
	}
	return strings.Join(out, ", ")
}

// optIn lists the modules --with takes: off by default and enabled by the
// installation alone. Alerts are not one: they need a channel first.
func optIn() []modules.Name {
	var out []modules.Name
	d := modules.Defaults()
	for _, n := range modules.All() {
		if !d.On(n) && n != modules.Alerts {
			out = append(out, n)
		}
	}
	return out
}

func optInNames() string {
	var out []string
	for _, n := range optIn() {
		out = append(out, string(n))
	}
	return strings.Join(out, ", ")
}

// inputs reads the options; the values not given stay empty (zero,
// nil): those of basalith.conf are kept.
func (fl installFlags) inputs(cmd *cobra.Command) (install.Inputs, error) {
	in := install.Inputs{
		Domain: strings.TrimSpace(fl.domain), IP: strings.TrimSpace(fl.ip), Email: strings.TrimSpace(fl.email),
		PoolerPort: fl.poolerPort, PostgresPort: fl.postgresPort, ConsolePort: fl.consolePort,
		CertFile: strings.TrimSpace(fl.certFile), KeyFile: strings.TrimSpace(fl.keyFile),
		UseTailscale: fl.tailscale, ACMEDirectory: fl.acmeDir,
		AutoReboot: fl.autoRebootChoice(),
	}
	if in.Domain != "" && in.IP != "" {
		return in, &ExitError{Code: 1, Msg: "Give --domain or --ip, not both"}
	}
	for _, v := range fl.without {
		n, err := modules.Parse(strings.TrimSpace(v))
		if err != nil {
			return in, &ExitError{Code: 1, Msg: "Error: " + err.Error() + ". Fix the --without option."}
		}
		in.Without = append(in.Without, n)
	}
	for _, v := range fl.with {
		n, err := modules.Parse(strings.TrimSpace(v))
		if err != nil {
			return in, &ExitError{Code: 1, Msg: "Error: " + err.Error() + ". Fix the --with option."}
		}
		if !slices.Contains(optIn(), n) {
			return in, &ExitError{Code: 1, Msg: "Error: --with only takes a module that is off by default (" + optInNames() + "): " + string(n) + " is on unless --without disables it."}
		}
		in.With = append(in.With, n)
	}
	if cmd.Flags().Changed("open-ports") {
		ports, err := parsePorts(fl.extraPorts)
		if err != nil {
			return in, &ExitError{Code: 1, Msg: "Error: --open-ports must be a list of ports separated by commas (e.g. 443,8080)."}
		}
		in.ExtraPorts = ports
	}
	if fl.acmeCA != "" {
		ca, err := os.ReadFile(fl.acmeCA)
		if err != nil {
			return in, &ExitError{Code: 1, Msg: "Error: could not read " + fl.acmeCA + ": " + err.Error()}
		}
		in.ACMECACert = ca
	}
	return in, nil
}

// parsePorts reads "443,8080"; an empty list gives an empty list (not
// nil): it empties the list of basalith.conf.
func parsePorts(s string) ([]int, error) {
	ports := []int{}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, err
		}
		ports = append(ports, n)
	}
	return ports, nil
}

// errMsg writes an installer error: the cause, then the action.
func errMsg(err error) string {
	var se *install.StepError
	if errors.As(err, &se) && se.Fix != "" {
		return "Error: " + se.Cause + "\n" + se.Fix
	}
	return "Error: " + err.Error()
}

// stdinIsTerminal is replaced by the tests.
var stdinIsTerminal = isTerminal

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// runTextInstall is the text mode: one line per check then per
// step, and code 1 at the first blocking failure.
func runTextInstall(cmd *cobra.Command, deps Deps, fl installFlags) error {
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	in, err := fl.inputs(cmd)
	if err != nil {
		return err
	}
	if deps.Install == nil {
		return &ExitError{Code: 1, Msg: "Error: installer is not available"}
	}
	// The password and the answers to the questions are read from the same
	// input: a single buffer, otherwise reading the password would swallow
	// the answers. A terminal is read without a buffer by readPassword.
	answers := bufio.NewReader(cmd.InOrStdin())
	if !isTerminal(cmd.InOrStdin()) {
		cmd.SetIn(answers)
	}

	events := make(chan install.Event)
	svc, cleanup, err := deps.Install(events)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}

	saved, done, err := svc.Saved()
	if err != nil {
		return &ExitError{Code: 1, Msg: errMsg(err)}
	}
	if in.Domain == "" && in.IP == "" {
		in.Domain = saved.Domain
	}
	if in.Domain == "" && in.IP == "" {
		if in.IP = svc.DetectedIP(); in.IP == "" {
			return &ExitError{Code: 1, Msg: install.MsgNoPublicIP}
		}
	}
	if in.Email == "" {
		in.Email = saved.Email
		in.AdminEmail = saved.AdminEmail
	}
	if in.Email == "" {
		return &ExitError{Code: 1, Msg: "The email is missing: sudo basalith install --email you@example.com"}
	}

	tsIP, _, tsOK := svc.Tailscale(ctx)
	switch {
	case fl.tailscale && !tsOK:
		return &ExitError{Code: 1, Msg: "Tailscale is not running on this server: run \"sudo tailscale up\", or run again without --tailscale."}
	case fl.tailscale, fl.noTS:
	case done > 0:
		in.UseTailscale = saved.UseTailscale && tsOK
	default:
		// Same default as the interface: yes if Tailscale is there.
		in.UseTailscale = tsOK
	}
	if err := in.Validate(); err != nil {
		return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}
	preview, err := svc.Preview(in)
	if err != nil {
		return &ExitError{Code: 1, Msg: errMsg(err)}
	}
	// The password is only used to create the console account.
	if install.NeedsPassword(preview.Settings, done) {
		password, err := readPassword(cmd)
		if err != nil {
			return err
		}
		if utf8.RuneCountInString(password) < minPasswordRunes {
			return errTooShort
		}
		in.AdminPassword = password
	}
	if in.UseTailscale && preview.Settings.Modules.On(modules.Console) {
		port := preview.Settings.WithDefaultPorts().ConsolePort
		fmt.Fprintf(out, "Tailscale detected (%s): the console will also be at %s.\n\n", tsIP, net.JoinHostPort(tsIP, strconv.Itoa(port)))
	}
	printPreview(out, preview)

	// The events of the checks and of the steps go through the same
	// channel; only the steps are displayed from them.
	printed := make(chan stepsPrinted)
	go func() { printed <- printSteps(out, events) }()
	finish := func() stepsPrinted {
		close(events)
		return <-printed
	}

	fmt.Fprintln(out, "Checks")
	results := svc.Checks(ctx, in)
	// The Postgres port is taken: another port is asked, then the failed
	// checks run again (not the DNS or Let's Encrypt tests that passed). --yes, or no answer: the refusal says the option to add;
	// nothing is chosen alone.
	for taken := install.PostgresPortTaken(results); taken != nil && !fl.yes && ctx.Err() == nil; taken = install.PostgresPortTaken(results) {
		port, ok := askPostgresPort(out, answers, svc, in, *taken)
		if !ok {
			break
		}
		in.PostgresPort = port
		results = svc.Recheck(ctx, in, results)
	}
	if ctx.Err() != nil {
		finish()
		return &ExitError{Code: 130, Msg: installCancel}
	}
	blocked := false
	for _, r := range results {
		printCheck(out, r)
		if r.Status != hostcheck.OK && r.Blocking {
			blocked = true
		}
	}
	if blocked {
		finish()
		fmt.Fprintf(out, "\nA blocking check failed. Nothing was changed.\nFix it, then run \"sudo basalith install\" again.\nFull log: %s\n", install.LogPath)
		return &ExitError{Code: 1}
	}
	if preview.Settings.Modules.On(modules.Firewall) {
		closePorts, err := askKeep(ctx, out, answers, svc, in, fl.yes)
		if err != nil {
			finish()
			return err
		}
		in.ClosePorts = closePorts
	}

	fmt.Fprintln(out, "\nInstallation")
	sum, err := svc.Run(ctx, in)
	p := finish()
	if ctx.Err() != nil {
		return &ExitError{Code: 130, Msg: installCancel}
	}
	var se *install.StepError
	if errors.As(err, &se) {
		if !p.failed {
			// Failure without an event: we display it anyway, with the action.
			printFailure(out, install.PrepTitle, se)
		}
		fmt.Fprintln(out)
		fmt.Fprintln(out, install.RelaunchLine(p.done))
		return &ExitError{Code: 1}
	}
	if err != nil {
		return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}
	printSummary(out, sum)
	return nil
}

// askPostgresPort asks for another Postgres port until the answer is a
// port the settings accept (Preview); false without an answer (end of the
// input).
func askPostgresPort(out io.Writer, answers *bufio.Reader, svc InstallService, in install.Inputs, taken hostcheck.TakenPort) (int, bool) {
	for {
		fmt.Fprint(out, hostcheck.PostgresPortQuestion(taken)+" ")
		line, err := answers.ReadString('\n')
		eof := err != nil
		if eof {
			fmt.Fprintln(out)
			if strings.TrimSpace(line) == "" {
				return 0, false
			}
		}
		port, perr := install.ParsePostgresPort(line, taken.Free)
		if perr == nil {
			in.PostgresPort = port
			if perr = in.Validate(); perr == nil {
				_, perr = svc.Preview(in)
			}
		}
		if perr == nil {
			return port, true
		}
		if eof {
			return 0, false
		}
		fmt.Fprintln(out, strings.TrimPrefix(errMsg(perr), "Error: "))
	}
}

// askKeep reports the reserved ports (Postgres, console, Docker), then
// lists the ports that stay open when the table starts filtering and asks
// which ones to close (Enter keeps them all). --yes keeps them all.
func askKeep(ctx context.Context, out io.Writer, answers *bufio.Reader, svc InstallService, in install.Inputs, yes bool) ([]firewall.PortProto, error) {
	reserved, err := svc.Reserved(ctx, in)
	if err != nil {
		return nil, &ExitError{Code: 1, Msg: errMsg(err)}
	}
	keep, err := svc.KeepCandidates(ctx, in)
	if err != nil {
		return nil, &ExitError{Code: 1, Msg: errMsg(err)}
	}
	return askClose(out, answers, reserved, keep, yes)
}

// askClose is the text part of askKeep, shared with "module enable
// firewall": it returns the ports the user typed to close.
func askClose(out io.Writer, answers *bufio.Reader, reserved []install.Reserved, keep []install.Keep, yes bool) ([]firewall.PortProto, error) {
	if len(reserved)+len(keep) == 0 {
		return nil, nil
	}
	fmt.Fprintln(out)
	for _, r := range reserved {
		fmt.Fprintln(out, install.ReservedNotice(r))
	}
	if len(keep) == 0 {
		return nil, nil
	}
	fmt.Fprintln(out, install.KeepLine(keep))
	if yes {
		return nil, nil
	}
	for {
		fmt.Fprint(out, install.KeepQuestion+" ")
		line, err := answers.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, &ExitError{Code: 1, Msg: "Error: could not read the answer"}
		}
		eof := errors.Is(err, io.EOF)
		if eof {
			fmt.Fprintln(out)
		}
		closePorts, perr := install.ParseClose(line, keep)
		if perr == nil {
			return closePorts, nil
		}
		if eof {
			return nil, &ExitError{Code: 1, Msg: "Error: " + perr.Error() + "."}
		}
		fmt.Fprintln(out, perr.Error()+".")
	}
}

// printPreview says the settings that the options change in basalith.conf,
// then what to know before applying.
func printPreview(w io.Writer, p install.Preview) {
	for _, c := range p.Changes {
		fmt.Fprintln(w, install.ChangeLine(c))
	}
	for _, warn := range p.Warnings {
		fmt.Fprintln(w, warn)
	}
	if len(p.Changes)+len(p.Warnings) > 0 {
		fmt.Fprintln(w)
	}
}

func checkSymbol(s hostcheck.Status) string {
	switch s {
	case hostcheck.OK:
		return "✓"
	case hostcheck.Failed:
		return "✗"
	default:
		return "…"
	}
}

func printCheck(w io.Writer, r hostcheck.Result) {
	sym := checkSymbol(r.Status)
	// No domain (IP mode) and a disk filling up are reminders, never
	// failures. Only these notes: the other non-blocking ones keep their symbol.
	if (r.ID == "domain" || r.ID == "disk") && r.Status == hostcheck.Failed && !r.Blocking {
		sym = "⚠"
	}
	fmt.Fprintf(w, "  %s %-17s %s\n", sym, r.Title, r.Detail)
	if r.Status == hostcheck.Failed && r.Fix != "" {
		fmt.Fprintf(w, "%s→ %s\n", strings.Repeat(" ", 22), r.Fix)
	}
}

type stepsPrinted struct {
	done   int  // steps done
	failed bool // a failure was displayed
}

// printSteps displays the steps as the events come.
func printSteps(w io.Writer, events <-chan install.Event) stepsPrinted {
	var p stepsPrinted
	for e := range events {
		switch e.Kind {
		case install.StepStarted:
			fmt.Fprintf(w, "  … %s\n", e.Title)
		case install.StepDetail:
			fmt.Fprintf(w, "      │ %s\n", e.Detail)
		case install.StepDone:
			p.done++
			if e.Detail == install.DetailAlreadyDone {
				fmt.Fprintf(w, "  ✓ %s: already done\n", e.Title)
				continue
			}
			fmt.Fprintf(w, "  ✓ %s: %s (%s)\n", e.Title, e.Detail, formatDuration(e.Elapsed))
		case install.StepFailed:
			p.failed = true
			printFailure(w, e.Title, e.Err)
		}
	}
	return p
}

func printFailure(w io.Writer, title string, se *install.StepError) {
	fmt.Fprintf(w, "  ✗ %s\n", title)
	if se == nil {
		return
	}
	fmt.Fprintf(w, "      %s\n", se.Cause)
	if se.Fix != "" {
		fmt.Fprintf(w, "      → %s\n", se.Fix)
	}
	log := se.Log
	if log == "" {
		log = install.LogPath
	}
	fmt.Fprintf(w, "      Full log: %s\n", log)
}

func printSummary(w io.Writer, s install.Summary) {
	fmt.Fprintf(w, "\n✓ Basalith is installed.  %s\n\n", formatDuration(s.Elapsed))
	if s.ConsoleOff {
		fmt.Fprintln(w, install.ConsoleOffLine)
		fmt.Fprintln(w)
	} else {
		fmt.Fprintln(w, "Open the console  from your computer:")
		fmt.Fprintf(w, "     %s\n", s.SSHCommand)
		if strings.Contains(s.SSHCommand, install.SSHPlaceholder) {
			fmt.Fprintf(w, "     %s\n", install.SSHPlaceholderLine)
		}
		fmt.Fprintf(w, "     then  %s\n", s.ConsoleURL)
		if s.TailscaleURL != "" {
			fmt.Fprintf(w, "Tailscale detected: also at %s\n", s.TailscaleURL)
		}
		account := s.AdminEmail + " · password chosen at install"
		switch {
		case s.NoAdmin:
			account = install.NoAdminLine(s.AdminEmail)
		case s.AdminExisted:
			account = s.AdminEmail + " · account already exists, password unchanged"
		}
		fmt.Fprintf(w, "\nAdministrator account  %s\n", account)
	}
	fmt.Fprintf(w, "Logs                   %s\n", s.LogDir)
	if s.AutoReboot != "" {
		fmt.Fprintf(w, "Automatic restart      %s\n", s.AutoReboot)
	}
	if s.Memory != "" {
		fmt.Fprintln(w, s.Memory)
	}
	if s.CertFingerprint != "" {
		fmt.Fprintf(w, "Certificate: self-signed, fingerprint %s\n", s.CertFingerprint)
	}
	if s.UnprovenAddress != "" {
		fmt.Fprintln(w, install.AddressUnprovenLine(s.UnprovenAddress))
	}
	if s.PrivateAddress != "" {
		fmt.Fprintln(w, install.AddressPrivateLine(s.PrivateAddress))
	}
	if s.ProvidedCert {
		fmt.Fprintln(w)
		for _, l := range install.ProvidedCertLines() {
			fmt.Fprintln(w, l)
		}
	}
	if s.AlertsOff {
		fmt.Fprintln(w)
		fmt.Fprintln(w, install.AlertsOffer)
	}
}

// formatDuration writes "38 s" or "2 min 41 s".
func formatDuration(d time.Duration) string {
	s := int(d / time.Second)
	if s < 60 {
		return fmt.Sprintf("%d s", s)
	}
	if s%60 == 0 {
		return fmt.Sprintf("%d min", s/60)
	}
	return fmt.Sprintf("%d min %d s", s/60, s%60)
}

// refuseFrenchLeftovers refuses to go on when the server still carries the
// French names of an older Basalith: nothing has been changed yet.
func refuseFrenchLeftovers(deps Deps) error {
	if deps.FrenchLeftovers == nil {
		return nil
	}
	if found := deps.FrenchLeftovers(); len(found) > 0 {
		return &ExitError{Code: 1, Msg: install.FrenchLeftoversMessage(found)}
	}
	return nil
}
