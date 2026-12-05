package main

import (
	"os"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/uninstall"
	"github.com/basalith/basalith/internal/upgrade"
)

// openUninstall prepares `basalith uninstall`: commands run for real,
// with no log on disk (/var/log/basalith is being removed).
func openUninstall() (uninstall.Deps, error) {
	files := system.Files{}
	return uninstall.Deps{Runner: system.NewExecRunner(nil), Files: files, Out: os.Stdout, Lock: upgrade.FileLock(files)}, nil
}
