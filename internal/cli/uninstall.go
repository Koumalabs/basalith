package cli

import (
	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/uninstall"
)

func newUninstallCommand(deps Deps) *cobra.Command {
	var o uninstall.Options
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Uninstall Basalith, keeping your data if you ask",
		Long: "Removes the units, containers, images, firewall, fail2ban, configuration,\n" +
			"and system accounts, then the binary. Docker stays installed.\n" +
			"--keep-data keeps Postgres 18 and the backups, --delete-data removes everything.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("uninstall")}
			}
			if deps.Uninstall == nil {
				return &ExitError{Code: 1, Msg: "Error: uninstall is not available"}
			}
			d, err := deps.Uninstall()
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			d.Out, d.In = cmd.OutOrStdout(), cmd.InOrStdin()
			d.Interactive = stdinIsTerminal(d.In)
			if err := uninstall.Run(cmd.Context(), d, o); err != nil {
				code := 1
				if cmd.Context().Err() != nil {
					code = 130
				}
				return &ExitError{Code: code, Msg: "Error: " + err.Error()}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.KeepData, "keep-data", false, "keep Postgres 18 and the backups")
	f.BoolVar(&o.DeleteData, "delete-data", false, "also delete all data")
	f.BoolVar(&o.Yes, "yes", false, "skip the confirmation prompt")
	return cmd
}
