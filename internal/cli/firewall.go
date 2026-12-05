package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

// newFirewallCommand builds the hidden `firewall` group, run by
// basalith-firewall.service at boot, not by people.
func newFirewallCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "firewall", Hidden: true, Short: "Firewall (internal use)"}
	cmd.AddCommand(&cobra.Command{
		Use:   "boot",
		Short: "Reload the firewall at boot",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.FirewallBoot == nil {
				return errors.New("firewall is not available")
			}
			return deps.FirewallBoot(cmd.Context())
		},
	})
	return cmd
}
