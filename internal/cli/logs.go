package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
)

// newLogsCommand builds the hidden `logs` group, run by
// basalith-log-trim.timer (as root), not by people.
func newLogsCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "logs", Hidden: true, Short: "Postgres logs (internal use)"}
	cmd.AddCommand(&cobra.Command{
		Use:   "trim",
		Short: "Empty the Postgres logs that go over the cap",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("logs trim")}
			}
			if deps.TrimLogs == nil {
				return errors.New("log cleanup is not available")
			}
			names, err := deps.TrimLogs(cmd.Context())
			for _, n := range names {
				fmt.Fprintf(cmd.OutOrStdout(), "Log emptied: %s\n", n)
			}
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			return nil
		},
	})
	return cmd
}
