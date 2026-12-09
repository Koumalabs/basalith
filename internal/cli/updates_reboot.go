package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
)

// UpdatesRebootService reads and changes the automatic restart option
// (BASALITH_UPDATES_REBOOT in basalith.conf). Set does not take the common
// lock: the command holds it.
type UpdatesRebootService interface {
	Get(ctx context.Context) (bool, error)
	Set(ctx context.Context, on bool) error
}

const (
	rebootOnText  = "Automatic restart: on. The server restarts at night, after the security updates, when Ubuntu asks for it."
	rebootOffText = "Automatic restart: off. Basalith tells you when Ubuntu asks for a restart."
)

// newUpdatesAutoRebootCommand is "basalith updates auto-reboot [on|off]". No
// unit is restarted: "updates apply" reads basalith.conf again every night.
func newUpdatesAutoRebootCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "auto-reboot [on|off]",
		Short: "Show or change whether the server restarts at night when Ubuntu asks for it",
		Long: "Show or change whether the server restarts at night, after the security updates, when Ubuntu asks for it.\n" +
			"Off by default: Basalith then only tells you that a restart is pending.",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 || (len(args) == 1 && args[0] != "on" && args[0] != "off") {
				return &ExitError{Code: 1, Msg: "Use on or off."}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("updates auto-reboot")}
			}
			if deps.UpdatesReboot == nil {
				return &ExitError{Code: 1, Msg: "Error: the automatic restart option is not available"}
			}
			svc, cleanup, err := deps.UpdatesReboot()
			if cleanup != nil {
				defer cleanup()
			}
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			if len(args) == 0 {
				on, err := svc.Get(ctx)
				if err != nil {
					return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
				}
				fmt.Fprintln(out, "Automatic restart: "+onOff(on))
				return nil
			}
			unlock, err := takeLock(ctx, deps, out, 0, false)
			if err != nil {
				return err
			}
			defer unlock()
			on := args[0] == "on"
			if err := svc.Set(ctx, on); err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			if on {
				fmt.Fprintln(out, rebootOnText)
			} else {
				fmt.Fprintln(out, rebootOffText)
			}
			return nil
		},
	}
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
