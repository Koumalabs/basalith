package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/buildinfo"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/tui"
)

// newInstaller prepares the installer: the /var/log/basalith/install.log log
// (0600) receives the commands, masked, and the progress of the steps.
func newInstaller(logFile *os.File, events chan<- install.Event) *install.Installer {
	files := system.Files{}
	r := system.NewExecRunner(logFile)
	// The ACME client's output goes to the log, never to the screen.
	acme.SetLog(logFile)
	return &install.Installer{
		Runner:  r,
		Files:   files,
		Host:    hostcheck.Host{Runner: r, Files: files},
		Version: buildinfo.Version,
		Now:     time.Now,
		Events:  events,
		Log:     logFile,
		// The configured alert channels (alerts.conf, root): copied
		// into modules.json, required by "module enable alerts".
		AlertChannels: alertChannels,
	}
}

// openInstaller prepares `basalith install` in text mode.
func openInstaller(events chan<- install.Event) (cli.InstallService, func(), error) {
	logFile, err := install.OpenLog(system.Files{})
	if err != nil {
		return nil, nil, err
	}
	return newInstaller(logFile, events), func() { _ = logFile.Close() }, nil
}

// installTUI starts the full-screen interface of `basalith install` (terminal,
// without --yes). The final screen stays displayed; only the exit codes are
// returned here.
func installTUI(ctx context.Context, defaults install.Inputs, tailscale *bool) error {
	logFile, err := install.OpenLog(system.Files{})
	if err != nil {
		return &cli.ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}
	defer logFile.Close()

	// tui.Run wires the installer's events itself.
	err = tui.Run(ctx, newInstaller(logFile, nil), defaults, tailscale)
	switch {
	case errors.Is(err, tui.ErrAborted):
		return &cli.ExitError{Code: 130, Msg: "Canceled: nothing was changed."}
	case errors.Is(err, tui.ErrCancelled):
		return &cli.ExitError{Code: 130}
	case errors.Is(err, tui.ErrFailed):
		return &cli.ExitError{Code: 1}
	}
	return err
}
