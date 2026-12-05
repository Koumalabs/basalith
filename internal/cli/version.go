package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/buildinfo"
)

func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:  "version",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "basalith %s\n", buildinfo.Version)
			return err
		},
	}
}
