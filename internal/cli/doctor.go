package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/hostcheck"
)

func newDoctorCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check the whole installation and say what to fix",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("doctor")}
			}
			svc, err := openHealth(deps)
			if err != nil {
				return err
			}
			// Only doctor reads the pool settings in place: status, upgrade
			// and the inventory (once a minute) do not open a connection.
			if p, ok := svc.(interface{ WithPool() HealthService }); ok {
				svc = p.WithPool()
			}
			ctx := cmd.Context()
			out := cmd.OutOrStdout()

			names, nerr := projectNames(ctx, deps)
			if nerr != nil {
				// We can only back up "basalith" and what is already on disk.
				fmt.Fprintf(out, "The projects could not be listed (%s): backups are checked from the directories present.\n\n", nerr)
			}
			results := svc.Health(ctx, names)
			if ctx.Err() != nil {
				return &ExitError{Code: 130}
			}
			if r, ok := upgradeCheck(deps); ok {
				results = append(results, r)
			}
			printResults(out, results)

			failed, warned := 0, 0
			for _, r := range results {
				switch {
				case r.Status == hostcheck.Failed && r.Blocking:
					failed++
				case r.Status == hostcheck.Failed:
					warned++
				}
			}
			switch {
			case failed > 0:
				fmt.Fprintf(out, "\n%d check(s) failed: fix them, then run \"sudo basalith doctor\" again.\n", failed)
				return &ExitError{Code: 1}
			case warned > 0:
				fmt.Fprintf(out, "\nEverything is in order, with %d non-blocking note(s).\n", warned)
			default:
				fmt.Fprintln(out, "\nEverything is in order.")
			}
			return nil
		},
	}
}
