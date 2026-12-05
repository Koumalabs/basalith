package cli

import (
	"log/slog"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/console"
)

func newConsoleCommand(deps Deps) *cobra.Command {
	var allowPublic bool
	cmd := &cobra.Command{
		Use:   "console",
		Short: "Start the web console (local or private only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(config.DefaultFile)
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
			if err := console.Run(cmd.Context(), cfg, allowPublic, log); err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&allowPublic, "allow-public-listen", false, "reserved for later versions")
	_ = cmd.Flags().MarkHidden("allow-public-listen")
	return cmd
}
