package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
	"github.com/basalith/basalith/internal/upgrade"
)

// UpdatesLockWait bounds the wait for the common lock by the check started
// by systemd (TimeoutStartSec=15min on the service): enough for the end
// of an install or an update that started it.
const UpdatesLockWait = 8 * time.Minute

// startUpdatesCheck starts the update check (Deps.UpdatesStart),
// after a successful install or update. A refusal does not make anything
// fail: the timer will do it.
func startUpdatesCheck(ctx context.Context, deps Deps, out io.Writer) {
	if deps.UpdatesStart == nil {
		return
	}
	if err := deps.UpdatesStart(ctx); err != nil {
		fmt.Fprintf(out, "Warning: the first update check was not started (%s); its timer will do it.\n", err)
	}
}

// newUpdatesCommand builds the `updates` command: `auto-reboot` is public,
// `check`, `apply` and `request` are hidden. `check` is started as root by basalith-updates-check.timer every day (and by
// hand when doctor suggests it).
func newUpdatesCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "updates",
		Short: "Automatic updates settings",
	}
	verify := &cobra.Command{
		Use:    "check",
		Hidden: true,
		Short:  "Check for updates and write the state file (timer)",
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("updates check")}
			}
			// The check waits for the common lock to be free (end
			// of an install, an update...) then releases it right away:
			// held during the network and apt, it would make the nightly
			// automatic install refuse, whose time slot falls in the timer's
			// window. It is the only one to write its file (atomic);
			// an update started in the meantime is caught on the next
			// pass and by WithInstalled. Started by systemd (timer, or
			// started by install and upgrade apply which still hold it),
			// it waits UpdatesLockWait at most; by hand, immediate refusal
			// like the other commands.
			wait := time.Duration(0)
			if deps.FromTimer != nil && deps.FromTimer() {
				wait = UpdatesLockWait
			}
			unlock, err := takeLock(cmd.Context(), deps, cmd.OutOrStdout(), wait, true)
			if err != nil {
				return skipped(err)
			}
			unlock()
			if deps.UpdatesVerify == nil {
				return &ExitError{Code: 1, Msg: "Update check is not available"}
			}
			// The findings go to the state file: only a file that is not
			// written is a failure.
			if err := deps.UpdatesVerify(cmd.Context()); err != nil {
				return &ExitError{Code: 1, Msg: "Update check failed: " + err.Error()}
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Update check done: \"sudo basalith status\" summarizes it.")
			return nil
		},
	}
	cmd.AddCommand(verify, newUpdatesApplyCommand(deps), newUpdatesRequestCommand(deps), newUpdatesAutoRebootCommand(deps))
	return cmd
}

// newUpdatesApplyCommand is "basalith updates apply", started as root every
// night at the time slot by basalith-updates-auto.timer: the Basalith security
// update, then the restart requested by Ubuntu (updates.Apply).
// It does not take the common lock for the update: upgrade.Run takes it
// itself (taking it here would block it); it takes it for the
// restart. It exits with 0, unless the attempts file could not
// be read or written.
func newUpdatesApplyCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:    "apply",
		Hidden: true,
		Short:  "Apply the security updates in the time slot (timer)",
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("updates apply")}
			}
			out := cmd.OutOrStdout()
			if deps.UpdatesApply == nil {
				return &ExitError{Code: 1, Msg: "Applying the updates is not available"}
			}
			if deps.UpdatesLock != nil {
				unlock, err := deps.UpdatesLock()
				if errors.Is(err, upgrade.ErrBusy) {
					fmt.Fprintln(out, "An update asked for in the console is running: nothing to do tonight.")
					return nil
				} else if err != nil {
					return &ExitError{Code: 1, Msg: "Applying the updates failed: " + err.Error()}
				}
				defer unlock()
			}
			d, cleanup, err := deps.UpdatesApply()
			if cleanup != nil {
				defer cleanup()
			}
			if err != nil {
				// Unreadable settings: we do not know whether the module is on,
				// nothing is done; doctor says what is wrong. A "blocked" attempt
				// (one per night) triggers the alert.
				fmt.Fprintf(out, "Nothing is applied: %s\n", err)
				if d.Files != nil && d.Now != nil {
					if werr := updates.RecordSettingsUnreadable(d.Files, d.Now(), err); werr != nil {
						fmt.Fprintf(out, "Warning: %s\n", werr)
					}
				}
				return nil
			}
			// The upgrade (upgrade.log log) is opened only if it is used.
			var closeUpgrade func()
			ups := sync.OnceValues(func() (upgrade.Deps, error) {
				if deps.Upgrade == nil {
					return upgrade.Deps{}, errors.New("update is not available")
				}
				ud, c, err := deps.Upgrade()
				closeUpgrade = c
				return ud, err
			})
			defer func() {
				if closeUpgrade != nil {
					closeUpgrade()
				}
			}()
			d.Out = out
			d.Check = updatesCheck(deps, d.Files)
			d.UpgradeRunning = func() bool { return upgradeBusy(deps) }
			d.SupportsApply = func(ctx context.Context, _ string) (bool, error) {
				ud, err := ups()
				if err != nil {
					return false, err
				}
				if ud.SupportsApply == nil {
					return false, errors.New("probe of the binary in place is not available")
				}
				return ud.SupportsApply(ctx, upgrade.BinaryPath), nil
			}
			d.Upgrade = func(ctx context.Context, v string) (updates.Outcome, error) {
				ud, err := ups()
				if err != nil {
					return updates.Outcome{}, updates.Refused(fmt.Errorf("Error: %s", err))
				}
				return autoUpgrade(ctx, deps, ud, out, v)
			}
			d.LastBackup = func() (time.Time, error) { return lastBackup(deps) }
			d.Backup = func(ctx context.Context) error {
				_, err := upgradeBackup(deps, out, out)(ctx)
				if err == nil {
					return nil
				}
				// Kept in the attempts file: masked like the
				// rest of upgrade.
				var secrets []string
				if ud, uerr := ups(); uerr == nil {
					secrets = ud.Secrets
				}
				return errors.New(system.Redact(err.Error(), secrets))
			}
			d.Reboot = lockedReboot(deps, d.Reboot)
			if _, err := updates.Apply(cmd.Context(), d); err != nil {
				return &ExitError{Code: 1, Msg: "Applying the updates failed: " + err.Error()}
			}
			return nil
		},
	}
}

// updatesCheck runs the check again (updates check, the only one to write the
// state file) then reads the file again.
func updatesCheck(deps Deps, f updates.Reader) func(ctx context.Context) (updates.State, error) {
	return func(ctx context.Context) (updates.State, error) {
		if deps.UpdatesVerify == nil {
			return updates.State{}, errors.New("update check is not available")
		}
		if err := deps.UpdatesVerify(ctx); err != nil {
			return updates.State{}, err
		}
		return updates.ReadState(f)
	}
}

// upgradeBusy: an update holds the lock, or an update was
// interrupted ("staged" state), or its state is unreadable (fail closed).
func upgradeBusy(deps Deps) bool {
	if deps.UpgradeRunning != nil && deps.UpgradeRunning() {
		return true
	}
	if deps.UpgradeState == nil {
		return false
	}
	st, err := deps.UpgradeState()
	return err != nil || st.Phase == upgrade.Staged
}

// autoUpgrade runs upgrade.Run to the signed version v, without
// --allow-unhealthy or --allow-downgrade, and returns the measured downtime
// (Report of the apply). A refusal before any change
// (upgrade.ErrNothingChanged) becomes updates.ErrRefused.
func autoUpgrade(ctx context.Context, deps Deps, d upgrade.Deps, out io.Writer, v string) (updates.Outcome, error) {
	scr := upgrade.NewScreen(out)
	defer scr.Close()
	tee := upgrade.NewTee(d.Log, scr)
	d.Out, d.In = scr, nil
	d.Health = healthCheck(deps)
	d.Backup = upgradeBackup(deps, tee, tee)
	var rep *upgrade.Report
	d.OnReport = func(r upgrade.Report) { rep = &r }
	if err := upgrade.Run(ctx, d, upgrade.Options{Version: v, Yes: true}); err != nil {
		if errors.Is(err, upgrade.ErrNothingChanged) {
			return updates.Outcome{}, updates.Refused(err)
		}
		return updates.Outcome{}, err
	}
	if rep == nil {
		return updates.Outcome{}, nil // already in place: nothing restarted
	}
	// Held only if PgBouncer itself was not restarted: its clients were then cut.
	return updates.Outcome{Downtime: rep.Downtime, Held: rep.PostgresPaused && !rep.PoolerRecreated,
		Cache: rep.CacheKeys, CacheWhy: rep.CacheWhy, CacheDowntime: rep.CacheDowntime}, nil
}

// lastBackup returns the most recent backup, all databases.
func lastBackup(deps Deps) (time.Time, error) {
	svc, err := openBackups(deps, io.Discard)
	if err != nil {
		return time.Time{}, err
	}
	list, err := svc.List("")
	if err != nil {
		return time.Time{}, err
	}
	var last time.Time
	for _, b := range list {
		if b.Time.After(last) {
			last = b.Time
		}
	}
	return last, nil
}

// lockedReboot takes the common lock (UpdatesLockWait at most), then the backup
// lock (without waiting: a restart would cut a backup
// in progress), before restarting. "systemctl reboot" returns right away:
// both locks stay held until the end of the process, when systemd
// stops the service during the server shutdown; no install, update
// or backup starts in the meantime. A refusal releases the locks.
func lockedReboot(deps Deps, reboot func(ctx context.Context) error) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if reboot == nil {
			return errors.New("restart is not available")
		}
		unlock := func() {}
		if deps.Lock != nil {
			u, err := deps.Lock(ctx, UpdatesLockWait)
			if err != nil {
				if errors.Is(err, upgrade.ErrBusy) {
					return errors.New("another Basalith command is running (lock " + upgrade.LockPath + ")")
				}
				return err
			}
			unlock = u
		}
		if deps.BackupLock != nil {
			ub, err := deps.BackupLock()
			if err != nil {
				unlock()
				if errors.Is(err, backup.ErrBusy) {
					return errors.New("backup in progress (systemctl status basalith-backup)")
				}
				return fmt.Errorf("backup lock: %w", err)
			}
			prev := unlock
			unlock = func() { ub(); prev() }
		}
		if err := reboot(ctx); err != nil {
			unlock()
			return err
		}
		return nil
	}
}
