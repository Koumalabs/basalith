package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

// InventoryError is a failure of the inventory: the step ("config",
// "write"...) and a short safe cause (errno, "missing"...). The text of the
// original errors is never part of it: it may carry a secret or
// a log line, and would go to the log of basalith-inventory.service.
type InventoryError struct {
	Step, Cause string
}

func (e *InventoryError) Error() string { return e.Step + " (" + e.Cause + ")" }

// newInventoryCommand builds the hidden `inventory` command, started as
// root by basalith-inventory.timer every minute. It writes nothing
// when all is well; on failure, one line with the step only.
func newInventoryCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:    "inventory",
		Hidden: true,
		Short:  "Server inventory for the console (internal use)",
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("inventory")}
			}
			if deps.Inventory == nil {
				return &ExitError{Code: 1, Msg: "Inventory is not available"}
			}
			if err := deps.Inventory(cmd.Context()); err != nil {
				return &ExitError{Code: 1, Msg: inventoryFailure(err)}
			}
			return nil
		},
	}
}

// inventoryFailure returns the failure line: the step of an InventoryError,
// otherwise "unknown" (the error text is never reused).
func inventoryFailure(err error) string {
	var ie *InventoryError
	if errors.As(err, &ie) {
		return "Inventory failed: step " + ie.Error()
	}
	return "Inventory failed: unknown step"
}
