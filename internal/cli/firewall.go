package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/upgrade"
)

// FirewallService: the Basalith firewall on the machine (*install.Installer).
// SetPort and Refresh do not take the common lock: the command holds it.
type FirewallService interface {
	// Ports reads the three lists (open, published by Docker, blocked).
	Ports(ctx context.Context) (ports.View, error)
	// SetPort opens or closes a port (install.Installer.SetFirewallPort):
	// install.ErrPortAlreadyOpen and install.ErrPortNotOpen when there is
	// nothing to change.
	SetPort(ctx context.Context, p firewall.PortProto, open bool) error
	// Refresh adds the SSH ports sshd uses now and reloads without probe;
	// it returns the ports added.
	Refresh(ctx context.Context) ([]int, error)
}

// firewallRefreshDelay groups the changes of the sshd configuration: an
// editor or a script often writes several files in a row, the path unit
// fires for each; refresh started by systemd waits, then reads once. The
// tests shorten it.
var firewallRefreshDelay = 3 * time.Second

// firewallRefreshWait bounds the lock wait of refresh typed by hand. Started
// by systemd, refresh waits without limit (upgrade.WaitForever): the oneshot
// is never retried, and giving up during a long install or update would
// leave a new SSH port out of the firewall.
const firewallRefreshWait = 2 * time.Minute

func newFirewallCommand(deps Deps) *cobra.Command {
	open := func(sub string) (FirewallService, func(), error) {
		if deps.IsRoot != nil && !deps.IsRoot() {
			return nil, nil, &ExitError{Code: 1, Msg: rootMsg(strings.TrimSpace("firewall " + sub))}
		}
		if deps.Firewall == nil {
			return nil, nil, &ExitError{Code: 1, Msg: "Error: firewall is not available"}
		}
		svc, cleanup, err := deps.Firewall()
		if err != nil {
			if cleanup != nil {
				cleanup()
			}
			return nil, nil, &ExitError{Code: 1, Msg: "Error: " + err.Error()}
		}
		if cleanup == nil {
			cleanup = func() {}
		}
		return svc, cleanup, nil
	}
	cmd := &cobra.Command{
		Use:   "firewall",
		Short: "Show the open, Docker and blocked ports; open or close a port",
		Long: "Show the ports open to the outside, those published by Docker and those that listen but are\n" +
			"blocked by the firewall, with the command that changes each one.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, cleanup, err := open("")
			if err != nil {
				return err
			}
			defer cleanup()
			v, err := svc.Ports(cmd.Context())
			if err != nil {
				return &ExitError{Code: 1, Msg: errMsg(err)}
			}
			printPorts(cmd.OutOrStdout(), v)
			return nil
		},
	}
	cmd.AddCommand(newFirewallSetCommand(deps, open, true), newFirewallSetCommand(deps, open, false))
	cmd.AddCommand(&cobra.Command{
		Use:   "refresh",
		Short: "Add the SSH ports sshd now uses to the firewall",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runFirewallRefresh(cmd, deps, open)
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:    "boot",
		Short:  "Reload the firewall at boot",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.FirewallBoot == nil {
				return errors.New("firewall is not available")
			}
			return deps.FirewallBoot(cmd.Context())
		},
	})
	return cmd
}

func newFirewallSetCommand(deps Deps, open func(string) (FirewallService, func(), error), opening bool) *cobra.Command {
	verb, short := "close", "Close a port kept open"
	refused := "An SSH port sshd uses and the ports of Basalith are refused."
	if opening {
		verb, short = "open", "Open a port to the outside"
		refused = "Postgres and the console are never opened."
	}
	return &cobra.Command{
		Use:   verb + " <port>[/tcp|/udp]",
		Short: short,
		Long:  short + " (TCP when no protocol is given). " + refused + "\nThe rules are reloaded with the usual safety net: if SSH no longer answers, they are removed.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := firewall.ParsePortProto(args[0])
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			svc, cleanup, err := open(verb + " " + args[0])
			if err != nil {
				return err
			}
			defer cleanup()
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			unlock, err := takeLock(ctx, deps, out, 0, false)
			if err != nil {
				return err
			}
			defer unlock()
			switch err := svc.SetPort(ctx, p, opening); {
			case errors.Is(err, install.ErrPortAlreadyOpen):
				fmt.Fprintln(out, p.String()+" is already open.")
			case errors.Is(err, install.ErrPortNotOpen):
				fmt.Fprintln(out, p.String()+" is not open.")
			case err != nil:
				if ctx.Err() != nil {
					return &ExitError{Code: 130, Msg: "Interrupted: run \"sudo basalith firewall\" to see the real state."}
				}
				return &ExitError{Code: 1, Msg: errMsg(err)}
			case opening:
				fmt.Fprintln(out, p.String()+" is open.")
			default:
				fmt.Fprintln(out, p.String()+" is closed.")
			}
			return nil
		},
	}
}

func runFirewallRefresh(cmd *cobra.Command, deps Deps, open func(string) (FirewallService, func(), error)) error {
	svc, cleanup, err := open("refresh")
	if err != nil {
		return err
	}
	defer cleanup()
	ctx, out := cmd.Context(), cmd.OutOrStdout()
	// Only when started by the path unit (systemd sets INVOCATION_ID, see
	// Deps.FromTimer): typed by hand, there is nothing to group.
	if firewallRefreshDelay > 0 && deps.FromTimer != nil && deps.FromTimer() {
		t := time.NewTimer(firewallRefreshDelay)
		select {
		case <-ctx.Done():
			t.Stop()
			return &ExitError{Code: 130, Msg: "Interrupted: nothing was changed."}
		case <-t.C:
		}
	}
	if ctx.Err() != nil {
		return &ExitError{Code: 130, Msg: "Interrupted: nothing was changed."}
	}
	wait := firewallRefreshWait
	if deps.FromTimer != nil && deps.FromTimer() {
		wait = upgrade.WaitForever
	}
	unlock, err := takeLock(ctx, deps, out, wait, false)
	if err != nil {
		return err
	}
	defer unlock()
	added, err := svc.Refresh(ctx)
	if err != nil {
		return &ExitError{Code: 1, Msg: fwErrMsg(err)}
	}
	switch len(added) {
	case 0:
		fmt.Fprintln(out, "No new SSH port.")
	case 1:
		fmt.Fprintln(out, "SSH port "+strconv.Itoa(added[0])+" added to the firewall.")
	default:
		fmt.Fprintln(out, "SSH ports "+firewall.JoinPorts(added)+" added to the firewall.")
	}
	return nil
}

// fwErrMsg is errMsg for the errors of the firewall package.
func fwErrMsg(err error) string {
	var fe *firewall.Error
	if errors.As(err, &fe) && fe.Fix != "" {
		return "Error: " + fe.Cause + "\n" + fe.Fix
	}
	return errMsg(err)
}

// printPorts writes the three lists: each port on a line ("443/tcp  nginx
// kept open"), the command that changes it under it, then the note.
func printPorts(w io.Writer, v ports.View) {
	for i, l := range []struct {
		title   string
		entries []ports.Entry
	}{
		{"Open to the outside", v.Open},
		{"Published by Docker", v.Docker},
		{"Listening, blocked by the firewall", v.Blocked},
	} {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, l.title)
		if len(l.entries) == 0 {
			fmt.Fprintln(w, "  none")
			continue
		}
		portW, progW := 0, 0
		for _, e := range l.entries {
			portW = max(portW, len(portOf(e)))
			progW = max(progW, len(programOf(e)))
		}
		for _, e := range l.entries {
			line := fmt.Sprintf("  %-*s  %-*s  %s", portW, portOf(e), progW, programOf(e), e.Origin)
			fmt.Fprintln(w, strings.TrimRight(line, " "))
			if e.Command != "" {
				fmt.Fprintln(w, "    "+e.Command)
			}
		}
	}
	if v.Note != "" {
		fmt.Fprintln(w)
		fmt.Fprintln(w, v.Note)
	}
	if v.NoteCommand != "" {
		fmt.Fprintln(w, "    "+v.NoteCommand)
	}
}

func portOf(e ports.Entry) string { return strconv.Itoa(e.Port) + "/" + e.Proto }

// programOf: "-" when nothing listens or the program is unknown.
func programOf(e ports.Entry) string {
	if e.Program == "" {
		return "-"
	}
	return e.Program
}
