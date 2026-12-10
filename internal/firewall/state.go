package firewall

import (
	"context"

	"github.com/basalith/basalith/internal/system"
)

// Filtering says whether the inet basalith table is loaded: true when
// "nft list table inet basalith" succeeds. A missing table, or nft missing,
// is false without an error; any other failure is returned. Read only.
func Filtering(ctx context.Context, r system.Runner) (bool, error) {
	_, err := r.Run(ctx, system.Cmd{Name: "nft", Args: []string{"list", "table", "inet", "basalith"}})
	switch {
	case err == nil:
		return true, nil
	case tableAbsent(err):
		return false, nil
	}
	return false, err
}
