package main

import (
	"context"
	"os"

	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
)

// poolService connects "basalith pool" to the machine's installer.
type poolService struct{ i *install.Installer }

func (s poolService) Show(context.Context) (cli.PoolShow, error) {
	return cli.PoolShowFrom(s.i.Files)
}

func (s poolService) Apply(ctx context.Context, ch install.PoolChange) poolsettings.Result {
	return s.i.ApplyPool(ctx, ch)
}

// openPool prepares the installer for "basalith pool". Its progress (commands
// run) goes to the install log, except under systemd ("pool
// request", started by basalith-pool-request.service): the unit does not write
// to /var/log/basalith (ReadWritePaths), so the progress goes to the error
// output, in the unit's log. ApplyPool does not take the common lock:
// the command holds it.
func openPool() (cli.PoolService, func(), error) {
	if fromTimer() {
		return poolService{newInstaller(os.Stderr, nil)}, func() {}, nil
	}
	logFile, err := install.OpenLog(system.Files{})
	if err != nil {
		return nil, nil, err
	}
	return poolService{newInstaller(logFile, nil)}, func() { _ = logFile.Close() }, nil
}

// openPoolRequests connects "basalith pool request": only the requests of the
// basalith user (the console) are accepted.
func openPoolRequests() (cli.PoolRequests, error) {
	uid, _, err := system.LookupIDs("basalith", "")
	if err != nil {
		return cli.PoolRequests{}, err
	}
	return cli.PoolRequests{Files: system.Files{}, Owner: uint32(uid)}, nil
}
