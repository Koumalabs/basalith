package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/basalith/basalith/internal/certfile"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

// ModuleService changes a module after the install (*install.Installer,
// through PlanModule and ApplyModule).
type ModuleService interface {
	Plan(ctx context.Context, name modules.Name, enable bool, o install.ModuleOptions) (install.ModulePlan, error)
	Apply(ctx context.Context, p install.ModulePlan) ([]string, error)
}

// stdoutIsTerminal is replaced by the tests.
var stdoutIsTerminal = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func newModuleCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "module", Short: "View, enable or disable the Basalith modules"}
	list := &cobra.Command{
		Use:   "list",
		Short: "Show the module state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.ModuleView == nil {
				return &ExitError{Code: 1, Msg: "Error: module state is not available"}
			}
			v, stale, err := deps.ModuleView()
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			printModules(cmd.OutOrStdout(), v, stale)
			return nil
		},
	}
	cmd.AddCommand(list, newModuleChangeCommand(deps, true), newModuleChangeCommand(deps, false))
	return cmd
}

// printModules writes one line per module: the state, then what Basalith does
// (enabled) or what is left to do (disabled). Alerts say which
// channels are configured, never their tokens.
func printModules(w io.Writer, v modules.View, stale bool) {
	for _, n := range modules.All() {
		state, text := "disabled", v.Expect[n]
		if text == "" {
			text = modules.Describe(n).UserMustDo
		}
		text = "to do: " + text
		if v.Set().On(n) {
			state, text = "enabled", modules.DescribeAt(n, v.UpdatesTime).WhenOn
		}
		if n == modules.Alerts {
			text = channelsLine(v.AlertChannels)
		}
		fmt.Fprintf(w, "%-13s%-12s%s\n", n, state, text)
	}
	if stale {
		fmt.Fprintln(w, "basalith.conf changed since the last install: run \"sudo basalith install\" to apply it.")
	}
}

func channelsLine(channels []string) string {
	var parts []string
	for _, c := range []struct{ id, title string }{{"telegram", "Telegram"}, {"discord", "Discord"}} {
		state := "not configured"
		for _, got := range channels {
			if got == c.id {
				state = "configured"
			}
		}
		parts = append(parts, c.title+": "+state)
	}
	return strings.Join(parts, " · ")
}

// ModuleViewFrom builds the "module list" view: the states and the
// instructions come from basalith.conf if it is readable (root, or the
// basalith group), otherwise from modules.json; the alert channels always come
// from modules.json (alerts.conf is readable only by root and is never
// opened here). stale: basalith.conf is newer than modules.json.
func ModuleViewFrom(f system.Files) (modules.View, bool, error) {
	view, verr := modules.ReadView(f)
	stale := verr != nil
	if ci, err := f.Lstat(config.DefaultFile); err == nil {
		if vi, err := f.Lstat(modules.ViewPath); err == nil && ci.ModTime().After(vi.ModTime()) {
			stale = true
		}
	}
	raw, cerr := f.Read(config.DefaultFile)
	if cerr != nil {
		if verr != nil {
			return modules.View{}, false, verr
		}
		return view, stale, nil
	}
	conf, err := config.ParseFile(bytes.NewReader(raw))
	if err != nil {
		if verr != nil {
			return modules.View{}, false, verr
		}
		return view, true, nil
	}
	// Invalid settings cannot be read: the view of the last
	// install, flagged as stale (the install will say what is wrong).
	s, err := config.ParseSettings(conf)
	if err != nil {
		if verr != nil {
			return modules.View{}, false, verr
		}
		return view, true, nil
	}
	return s.View(view.AlertChannels), stale, nil
}

type moduleFlags struct {
	yes               bool
	certFile, keyFile string
	acmeDir, acmeCA   string
}

func newModuleChangeCommand(deps Deps, enable bool) *cobra.Command {
	var fl moduleFlags
	use, short := "disable <module>", "Disable a module (only its steps are redone)"
	if enable {
		use, short = "enable <module>", "Enable a module (only its steps are redone)"
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long: short + ".\nModules: " + moduleNames() + ".\n" +
			"PgBouncer is never restarted: the apps stay connected.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runModuleChange(cmd, deps, enable, args[0], fl)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&fl.yes, "yes", false, "do not ask for confirmation (disabling the firewall or the cache is still confirmed on a terminal)")
	if enable {
		f.StringVar(&fl.acmeDir, "acme-directory", "", "ACME directory (tests)")
		f.StringVar(&fl.acmeCA, "acme-ca-cert", "", "ACME authority certificate (tests)")
		_ = f.MarkHidden("acme-directory")
		_ = f.MarkHidden("acme-ca-cert")
	} else {
		f.StringVar(&fl.certFile, "cert", "", "full certificate (chain included) to use without the certificate module")
		f.StringVar(&fl.keyFile, "key", "", "key of the provided certificate")
	}
	return cmd
}

const moduleCancel = "Canceled: nothing was changed."

func runModuleChange(cmd *cobra.Command, deps Deps, enable bool, arg string, fl moduleFlags) error {
	verb := "disable"
	if enable {
		verb = "enable"
	}
	if deps.IsRoot != nil && !deps.IsRoot() {
		return &ExitError{Code: 1, Msg: rootMsg("module " + verb)}
	}
	name, err := modules.Parse(strings.TrimSpace(arg))
	if err != nil {
		return &ExitError{Code: 1, Msg: "Error: " + err.Error() + "."}
	}
	o := install.ModuleOptions{CertFile: fl.certFile, KeyFile: fl.keyFile, ACMEDirectory: fl.acmeDir}
	if fl.acmeCA != "" {
		ca, err := os.ReadFile(fl.acmeCA)
		if err != nil {
			return &ExitError{Code: 1, Msg: "Error: could not read " + fl.acmeCA + ": " + err.Error()}
		}
		o.ACMECACert = ca
	}
	if deps.Modules == nil {
		return &ExitError{Code: 1, Msg: "Error: module change is not available"}
	}
	svc, cleanup, err := deps.Modules()
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	p, err := svc.Plan(ctx, name, enable, o)
	if err != nil {
		return &ExitError{Code: 1, Msg: moduleErrMsg(err)}
	}
	done := "disabled"
	if enable {
		done = "enabled"
	}
	if p.Noop {
		fmt.Fprintf(out, "The %s module is already %s: nothing to do.\n", name, done)
		return nil
	}
	for _, a := range p.Actions {
		fmt.Fprintln(out, a)
	}
	for _, e := range p.Expect {
		fmt.Fprintln(out, "To do on your side: "+e)
	}

	answers := bufio.NewReader(cmd.InOrStdin())
	if len(p.Reserved)+len(p.Exposed) > 0 {
		fmt.Fprintln(out)
	}
	for _, r := range p.Reserved {
		fmt.Fprintln(out, install.ReservedNotice(r))
	}
	for _, e := range p.Exposed {
		if fl.yes {
			fmt.Fprintln(out, exposedYesLine(e))
			p.AddPorts = append(p.AddPorts, e.Port)
			continue
		}
		fmt.Fprint(out, install.ExposedQuestion(e)+" [Y/n] ")
		line, err := readAnswer(out, answers)
		if err != nil {
			return err
		}
		switch strings.ToLower(line) {
		case "", "y", "yes":
			p.AddPorts = append(p.AddPorts, e.Port)
		}
	}

	// Disabling the firewall or the cache is typed in full: on a terminal
	// even with --yes; without a terminal, --yes is enough (script).
	phrase := p.ConfirmPhrase
	if phrase == "" {
		phrase = string(name)
	}
	if p.StrongConfirm && fl.yes && !stdoutIsTerminal(out) {
		p.Confirmation = phrase
	}
	switch {
	case p.StrongConfirm && (stdoutIsTerminal(out) || !fl.yes):
		fmt.Fprintf(out, "Type \"%s\" to confirm: ", phrase)
		line, err := readAnswer(out, answers)
		if err != nil {
			return err
		}
		if line != phrase {
			return &ExitError{Code: 1, Msg: moduleCancel}
		}
		p.Confirmation = line
	case !fl.yes:
		fmt.Fprint(out, "Continue? [y/N] ")
		line, err := readAnswer(out, answers)
		if err != nil {
			return err
		}
		switch strings.ToLower(line) {
		case "y", "yes":
		default:
			return &ExitError{Code: 1, Msg: moduleCancel}
		}
	}

	lines, err := svc.Apply(ctx, p)
	for _, l := range lines {
		fmt.Fprintln(out, "  "+l)
	}
	if err != nil {
		if ctx.Err() != nil {
			return &ExitError{Code: 130, Msg: "Interrupted: run \"sudo basalith install\" to bring everything back in line with " + config.DefaultFile + "."}
		}
		return &ExitError{Code: 1, Msg: moduleErrMsg(err)}
	}
	fmt.Fprintf(out, "✓ Module %s %s.\n", name, done)
	return nil
}

// readAnswer reads an answer line; the end of the input counts as an empty
// answer.
func readAnswer(out io.Writer, answers *bufio.Reader) (string, error) {
	line, err := answers.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", &ExitError{Code: 1, Msg: "Error: could not read the answer"}
	}
	if errors.Is(err, io.EOF) {
		fmt.Fprintln(out)
	}
	return strings.TrimSpace(line), nil
}

// moduleErrMsg writes a refusal: the cause, then the action (those of
// the installer and of the provided certificate).
func moduleErrMsg(err error) string {
	var ce *certfile.Error
	if errors.As(err, &ce) && ce.Fix != "" {
		return "Error: " + ce.Cause + "\n" + ce.Fix
	}
	return errMsg(err)
}
