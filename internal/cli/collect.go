package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

// newCollectCommand: "basalith collect", started by basalith-collector.service.
// Hidden command: nobody types it by hand.
func newCollectCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:    "collect",
		Short:  "Collect the server metrics (started by basalith-collector.service)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if deps.Collect == nil {
				return errors.New("collection is not available")
			}
			if err := deps.Collect(cmd.Context()); err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			return nil
		},
	}
}
