// Package cli holds the basalith command tree.
package cli

import (
	"context"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/uninstall"
	"github.com/basalith/basalith/internal/updates"
	"github.com/basalith/basalith/internal/upgrade"
)

// Deps carries everything commands need from the outside world.
type Deps struct {
	Out io.Writer
	Err io.Writer
	In  io.Reader
	// Projects returns a ProjectService and a cleanup function.
	Projects func(ctx context.Context) (ProjectService, func(), error)
	// CacheAccess returns the service of the cache accesses (basalith cache)
	// and a cleanup function; a nil service and cacheaccess.ErrOff when the
	// cache module is off.
	CacheAccess func(ctx context.Context) (CacheAccessService, func(), error)
	// Admins returns an AdminService and a cleanup function.
	Admins func(ctx context.Context) (AdminService, func(), error)
	// Collect runs the metrics collector until ctx is cancelled (basalith
	// collect, started by basalith-collector.service).
	Collect func(ctx context.Context) error
	// FirewallBoot reloads the firewall at boot (basalith firewall boot).
	FirewallBoot func(ctx context.Context) error
	// Firewall prepares "basalith firewall" (list, open, close, refresh);
	// the returned function closes the log. SetPort and Refresh do not take
	// the common lock: the command holds it.
	Firewall func() (FirewallService, func(), error)
	// Backups returns the BackupService (backup run, backup list); trace
	// receives the commands it runs.
	Backups func(trace io.Writer) (BackupService, error)
	// Restores returns the RestoreService (basalith restore).
	Restores func() (RestoreService, error)
	// Now gives the current time; nil means time.Now.
	Now func() time.Time
	// IsRoot reports whether the process runs as root; nil means "do not check".
	IsRoot func() bool
	// Install prepares the installer for text mode (basalith install); events
	// receives its progress. The cleanup function closes the install log.
	Install func(events chan<- install.Event) (InstallService, func(), error)
	// InstallTUI runs the interactive installer (terminal without --yes);
	// nil means text mode everywhere. tailscale is the --tailscale (true) or
	// --no-tailscale (false) choice, nil when neither was given.
	// Health returns the HealthService (basalith status, basalith doctor).
	Health func() (HealthService, error)
	// Cert returns the CertService (basalith cert renew); a is the ACME
	// authority given by the hidden test flags, zero for Let's Encrypt.
	Cert       func(a CertACME) (CertService, error)
	InstallTUI func(ctx context.Context, defaults install.Inputs, tailscale *bool) error
	// Upgrade prepares "basalith upgrade": everything except the screen, the input and
	// the backup, which the command provides. The returned function closes the log.
	Upgrade func() (upgrade.Deps, func(), error)
	// UpgradeApply prepares "basalith upgrade apply": events receives the
	// progress of the conformance run; the screen and the health check
	// are provided by the command.
	UpgradeApply func(events chan<- install.Event) (upgrade.ApplyDeps, func(), error)
	// FrenchLeftovers lists the French names of an older Basalith still on
	// the server (install.HostFrenchLeftovers); "install" and "upgrade apply"
	// refuse to run when it is not empty. nil: not checked.
	FrenchLeftovers func() []string
	// Uninstall prepares "basalith uninstall": runner and files of the
	// machine; the command provides the screen and the input.
	Uninstall func() (uninstall.Deps, error)
	// UpgradeState reads the state of the last update (doctor, status);
	// nil: not checked.
	UpgradeState func() (upgrade.State, error)
	// UpgradeRunning says whether an update holds its lock right now;
	// nil: never.
	UpgradeRunning func() bool
	// Modules prepares "basalith module enable|disable"; the returned function
	// closes the log.
	Modules func() (ModuleService, func(), error)
	// ModuleView reads the module state for "basalith module list", without
	// root: see ModuleViewFrom. stale: basalith.conf is newer than
	// modules.json.
	ModuleView func() (view modules.View, stale bool, err error)
	// TrimLogs caps the logs that are too big (basalith logs trim) and
	// returns one line per log it emptied or shortened.
	TrimLogs func(ctx context.Context) ([]string, error)
	// Alerts prepares "basalith alerts" (channels, test, timer
	// check); AlertsChannels is its channels part.
	Alerts func() (AlertsService, error)
	// Requests prepares "basalith alerts request" (requests left by
	// the console); nil: unavailable.
	Requests func() (Requests, error)
	// Pool prepares "basalith pool" (show, set, request); the returned function
	// releases. Apply does not take the common lock: the command holds
	// it.
	Pool func() (PoolService, func(), error)
	// Domain prepares "basalith domain set"; the returned function closes
	// the log. AddDomain does not take the common lock: the command holds it.
	Domain func() (DomainService, func(), error)
	// Passwords prepares "basalith passwords rotate": the installer, and what
	// upgrade.Apply needs to apply basalith.conf again and check (Out, Health and
	// Known are the command's). The returned function closes the log.
	// RotatePasswords does not take the common lock: the command holds it.
	Passwords func() (PasswordService, upgrade.ApplyDeps, func(), error)
	// DomainRequests prepares "basalith domain request" (requests from the
	// console's Domain page); nil: unavailable.
	DomainRequests func() (DomainRequests, error)
	// PoolRequests prepares "basalith pool request" (requests from the
	// console); nil: unavailable.
	PoolRequests func() (PoolRequests, error)
	// Lock takes the common lock (upgrade.WaitLock), waiting at most
	// wait; upgrade.ErrBusy if it stays held. The returned function releases it.
	// nil: no lock (tests).
	Lock func(ctx context.Context, wait time.Duration) (func(), error)
	// FromTimer says whether systemd started the command (timer); nil:
	// never.
	FromTimer func() bool
	// Inventory takes the server inventory and writes it (basalith inventory,
	// started by basalith-inventory.timer). An error is an
	// *InventoryError: only its step is printed.
	Inventory func(ctx context.Context) error
	// UpdatesVerify runs the update check and writes the state file
	// (basalith updates check, started by basalith-updates-check.timer). An
	// error: the file was not written; findings are not errors.
	UpdatesVerify func(ctx context.Context) error
	// UpdatesStart starts basalith-updates-check.service without waiting for it, after
	// a successful install or update; nil: nothing.
	UpdatesStart func(ctx context.Context) error
	// UpdatesApply prepares "basalith updates apply": files, clock,
	// time slot, settings, version in place, uptime and
	// restart (systemctl reboot). The command adds the check,
	// the upgrade, the backups and the lock. The returned function releases.
	UpdatesApply func() (updates.ApplyDeps, func(), error)
	// UpdatesRequests prepares "basalith updates request" (requests from the
	// console's Updates page); nil: unavailable.
	UpdatesRequests func() (UpdatesRequests, error)
	// UpdatesLock takes, without waiting, the lock shared by "updates apply" and
	// "updates request" (upgrade.ApplyLock); held: upgrade.ErrBusy. nil: none.
	UpdatesLock func() (func(), error)
	// UpdatesReboot prepares "basalith updates auto-reboot"; the returned
	// function releases. Set does not take the common lock: the command holds it.
	UpdatesReboot func() (UpdatesRebootService, func(), error)
	// BackupLock takes the backup lock without waiting
	// (backup.TryLock); held: backup.ErrBusy. nil: none.
	BackupLock func() (func(), error)
}

// NewRootCommand builds the root `basalith` command.
func NewRootCommand(deps Deps) *cobra.Command {
	root := &cobra.Command{
		Use:           "basalith",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	if deps.Out != nil {
		root.SetOut(deps.Out)
	}
	if deps.Err != nil {
		root.SetErr(deps.Err)
	}
	if deps.In != nil {
		root.SetIn(deps.In)
	}
	root.AddCommand(newVersionCommand(), newProjectCommand(deps), newAdminCommand(deps), newConsoleCommand(deps), newCollectCommand(deps), newFirewallCommand(deps), newBackupCommand(deps), newRestoreCommand(deps), newInstallCommand(deps), newStatusCommand(deps), newDoctorCommand(deps), newCertCommand(deps), newUpgradeCommand(deps), newUninstallCommand(deps), newLogsCommand(deps), newModuleCommand(deps), newAlertsCommand(deps), newInventoryCommand(deps), newUpdatesCommand(deps), newPoolCommand(deps), newDomainCommand(deps), newCacheCommand(deps), newPasswordsCommand(deps))
	return root
}
