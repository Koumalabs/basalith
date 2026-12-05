package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/upgrade"
)

func newUpgradeCommand(deps Deps) *cobra.Command {
	var o upgrade.Options
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Update Basalith, with a rollback on failure",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("upgrade")}
			}
			if deps.Upgrade == nil {
				return &ExitError{Code: 1, Msg: "Error: update is not available"}
			}
			d, cleanup, err := deps.Upgrade()
			if cleanup != nil {
				defer cleanup()
			}
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			// The screen never blocks the update (sudo's pty that no longer reads
			// after an SSH disconnect): everything goes through Screens, and the
			// log also receives the backup output.
			outScr, errScr := upgrade.NewScreen(cmd.OutOrStdout()), upgrade.NewScreen(cmd.ErrOrStderr())
			defer closeScreens(outScr, errScr)
			out, stderr := upgrade.NewTee(d.Log, outScr), upgrade.NewTee(d.Log, errScr)
			d.Out, d.In = outScr, cmd.InOrStdin()
			if hold := d.HoldSignals; hold != nil {
				d.HoldSignals = func(onHangup func()) {
					hold(func() { onHangup(); errScr.Stop() })
				}
			}
			d.Health = healthCheck(deps)
			d.Backup = upgradeBackup(deps, out, stderr)
			ctx := cmd.Context()
			if err := upgrade.Run(ctx, d, o); err != nil {
				code := 1
				if ctx.Err() != nil {
					code = 130
				}
				// Message through the screen that does not block; it is already in the log.
				fmt.Fprintln(errScr, err.Error())
				return &ExitError{Code: code}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Version, "version", "", "target version (vX.Y.Z); the latest by default")
	f.StringVar(&o.File, "file", "", "local binary, unsigned (development, test VM)")
	f.BoolVar(&o.AllowDowngrade, "allow-downgrade", false, "allow going back to an older version")
	f.BoolVar(&o.Yes, "yes", false, "do not ask for confirmation for an unsigned binary")
	f.BoolVar(&o.AllowUnhealthy, "allow-unhealthy", false, "update despite checks that are already failing (when the fix is in the new version); items that already fail (container, unit, database, disk, or the exact message of a check that does not name them) no longer count, any other failure after the update rolls back")
	cmd.AddCommand(newUpgradeApplyCommand(deps))
	return cmd
}

// upgradeBackup backs up all databases before an update (decision
// 3: the same path as "basalith backup run"); the error is a sentence
// for the upgrade message.
func upgradeBackup(deps Deps, out, stderr io.Writer) func(ctx context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		paths, err := backupAll(ctx, deps, out, stderr)
		var ee *ExitError
		switch {
		case errors.Is(err, backup.ErrBusy):
			return nil, errors.New(backup.ErrBusy.Error() + " (systemctl status basalith-backup)")
		case errors.Is(err, errBackupFailed):
			return nil, errors.New("one or more databases were not backed up (details above)")
		case errors.As(err, &ee):
			return nil, errors.New(ee.Msg)
		}
		return paths, err
	}
}

// closeScreens waits, a short delay at most, for the display to finish.
func closeScreens(ss ...*upgrade.Screen) {
	var wg sync.WaitGroup
	for _, s := range ss {
		wg.Add(1)
		go func() { defer wg.Done(); s.Close() }()
	}
	wg.Wait()
}

// healthCheck runs the doctor checks, projects included, for
// upgrade (before any change) and upgrade apply (after). The
// configuration is read again on each call: Reconcile may have changed it.
func healthCheck(deps Deps) func(ctx context.Context) []hostcheck.Result {
	return func(ctx context.Context) []hostcheck.Result {
		svc, err := openHealth(deps)
		if err != nil {
			return []hostcheck.Result{{ID: "health", Title: "Checks", Detail: err.Error(), Status: hostcheck.Failed, Blocking: true}}
		}
		// Without the project list, their backups are not
		// checked: that is a failure, not a partial success.
		names, nerr := projectNames(ctx, deps)
		rs := svc.Health(ctx, names)
		if nerr != nil {
			rs = append(rs, hostcheck.Result{ID: "projects", Title: "Projects", Detail: "unreadable: " + nerr.Error(), Status: hostcheck.Failed, Blocking: true})
		}
		return rs
	}
}

// upgradeCheck reports an interrupted update ("staged" state): a
// new binary may be running with the old one's configuration. ok is
// false when there is nothing to say.
func upgradeCheck(deps Deps) (r hostcheck.Result, ok bool) {
	if deps.UpgradeState == nil {
		return r, false
	}
	r = hostcheck.Result{ID: "upgrade", Title: "Update", Status: hostcheck.Failed, Blocking: true}
	st, err := deps.UpgradeState()
	if deps.UpgradeRunning != nil && deps.UpgradeRunning() {
		// "staged" is then normal: a note, not a failure. The lock
		// is common (install, uninstall, module, cert, alerts): the line cannot
		// say who holds it.
		r.Blocking = false
		r.Detail = "another Basalith command (install, update, uninstall, module, certificate or alerts) is running"
		if err == nil && st.Phase == upgrade.Staged {
			r.Detail += fmt.Sprintf(" (last update started: Basalith %s → %s)", st.From, st.To)
		}
		r.Fix = "wait for it to finish (update: log " + upgrade.LogPath + "), then run \"sudo basalith doctor\" again"
		return r, true
	}
	switch {
	case err != nil:
		r.Detail = "state unreadable: " + err.Error()
		r.Fix = "run \"sudo basalith upgrade\" and it will say what to do"
	case st.Phase == upgrade.Staged:
		r.Detail = fmt.Sprintf("interrupted (Basalith %s → %s): the new binary may be running with the old one's configuration", st.From, st.To)
		r.Fix = fmt.Sprintf("run \"sudo basalith upgrade\" again: it first puts Basalith %s back in place and reapplies its configuration, then retries the update", st.From)
	default:
		return r, false
	}
	return r, true
}

// newUpgradeApplyCommand is "basalith upgrade apply", started by
// "basalith upgrade" on the binary it has just put in place.
func newUpgradeApplyCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:    "apply",
		Short:  "Reapply the configuration after the binary is replaced",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("upgrade apply")}
			}
			if err := refuseFrenchLeftovers(deps); err != nil {
				return err
			}
			if deps.UpgradeApply == nil {
				return &ExitError{Code: 1, Msg: "Error: update is not available"}
			}
			out := cmd.OutOrStdout()
			events := make(chan install.Event)
			printed := make(chan stepsPrinted)
			go func() { printed <- printSteps(out, events) }()
			var once sync.Once
			finish := func() { once.Do(func() { close(events); <-printed }) }
			defer finish()

			d, cleanup, err := deps.UpgradeApply(events)
			if cleanup != nil {
				defer cleanup()
			}
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			d.Out = out
			// The steps are finished, nothing more arrives on the channel: the display
			// of the steps stops before the one of the checks.
			reconcile := d.Reconcile
			d.Reconcile = func(ctx context.Context) (install.Summary, error) {
				s, err := reconcile(ctx)
				finish()
				return s, err
			}
			d.Health = healthCheck(deps)
			ctx := cmd.Context()
			if err := upgrade.Apply(ctx, d); err != nil {
				if ctx.Err() != nil {
					return &ExitError{Code: 130}
				}
				return &ExitError{Code: 1, Msg: err.Error()}
			}
			// The state file still carries the old version: the
			// check is started by the new binary (the old one, which
			// runs the update, may not know it). It waits until
			// "upgrade" releases the lock.
			startUpdatesCheck(ctx, deps, out)
			return nil
		},
	}
}
