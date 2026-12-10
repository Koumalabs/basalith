package firewall

import (
	"context"
	"errors"
	"io/fs"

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

// Saved says whether Basalith was filtering in nftables mode: firewall.json
// is there. It is written by every nftables load and removed when the
// module is disabled and when UFW takes over, so a table missing while
// firewall.json is there was flushed (systemctl restart nftables, a failed
// load at boot), not never loaded. An unreadable file counts as there: an
// update must not add ports on a doubt.
func Saved(f system.Files) bool {
	_, err := f.Read(SpecPath)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}
