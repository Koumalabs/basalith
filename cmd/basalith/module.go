package main

import (
	"context"
	"os"

	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/upgrade"
)

// moduleService connects "basalith module enable|disable" to the installer.
type moduleService struct{ i *install.Installer }

func (s moduleService) Plan(ctx context.Context, n modules.Name, enable bool, o install.ModuleOptions) (install.ModulePlan, error) {
	return s.i.PlanModule(ctx, n, enable, o)
}

func (s moduleService) Apply(ctx context.Context, p install.ModulePlan) ([]string, error) {
	return s.i.ApplyModule(ctx, p)
}

// openModules prepares the installer for a module change: same
// log as the install (install.log), lock shared with upgrade and
// uninstall.
func openModules() (cli.ModuleService, func(), error) {
	return openModulesWith(upgrade.FileLock(system.Files{}))
}

// openModulesUnderLock is openModules for a caller that already holds the
// common lock ("alerts request"): ApplyModule does not take it again, and
// since the lock is a flock, a second grab in the same process would be
// refused (upgrade.ErrBusy).
func openModulesUnderLock() (cli.ModuleService, func(), error) {
	return openModulesWith(nil)
}

func openModulesWith(lock func() (func(), error)) (cli.ModuleService, func(), error) {
	logFile, err := install.OpenLog(system.Files{})
	if err != nil {
		return nil, nil, err
	}
	i := newInstaller(logFile, nil)
	i.Lock = lock
	return moduleService{i}, func() { _ = logFile.Close() }, nil
}

// moduleView reads the module state for "basalith module list" (no root).
func moduleView() (modules.View, bool, error) {
	return cli.ModuleViewFrom(system.Files{})
}

// openDomain prepares the installer for "basalith domain set": same log as
// the install (install.log), except under systemd ("domain request", started
// by basalith-domain-request.service): the unit does not write to
// /var/log/basalith (ReadWritePaths), so the progress goes to the error
// output, in the unit's log. The command holds the common lock: the
// installer does not take it again.
func openDomain() (cli.DomainService, func(), error) {
	if fromTimer() {
		return newInstaller(os.Stderr, nil), func() {}, nil
	}
	logFile, err := install.OpenLog(system.Files{})
	if err != nil {
		return nil, nil, err
	}
	return newInstaller(logFile, nil), func() { _ = logFile.Close() }, nil
}

// openDomainRequests connects "basalith domain request": only the requests
// of the basalith user (the console) are accepted.
func openDomainRequests() (cli.DomainRequests, error) {
	uid, _, err := system.LookupIDs("basalith", "")
	if err != nil {
		return cli.DomainRequests{}, err
	}
	return cli.DomainRequests{Files: system.Files{}, Owner: uint32(uid)}, nil
}
