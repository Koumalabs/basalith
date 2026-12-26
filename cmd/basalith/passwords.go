package main

import (
	"os/signal"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/upgrade"
)

// openPasswords prepares the installer for "basalith passwords rotate", with the
// same log as the install. The command holds the common lock.
func openPasswords() (cli.PasswordService, upgrade.ApplyDeps, func(), error) {
	logFile, err := install.OpenLog(system.Files{})
	if err != nil {
		return nil, upgrade.ApplyDeps{}, nil, err
	}
	// "ssh host sudo basalith passwords rotate" whose reader is gone: the write
	// fails, the command goes on. Killed halfway, it would lock the console out.
	signal.Ignore(syscall.SIGPIPE)
	inst := newInstaller(logFile, nil)
	// Nor does a Ctrl-C kill the docker or systemctl command that runs.
	inst.Runner = system.NewGroupRunner(logFile)
	inst.Host.Runner = inst.Runner
	return inst, upgrade.ApplyDeps{Reconcile: inst.Reconcile, Now: time.Now, Sleep: sleepCtx},
		func() { _ = logFile.Close() }, nil
}
