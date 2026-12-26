package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/upgrade"
)

// PasswordService changes the internal passwords (*install.Installer). The
// common lock is held by the caller.
type PasswordService interface {
	RotatePasswords(ctx context.Context, o install.PasswordOptions) error
}

func newPasswordsCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "passwords", Short: "Internal passwords of the server"}
	cmd.AddCommand(&cobra.Command{
		Use:   "rotate",
		Short: "Change the passwords of the administrators of Postgres, PgBouncer and the cache",
		Long: "Replaces the passwords Basalith uses to administer the server, kept in\n" +
			"/etc/basalith/basalith.conf: the administrators of Postgres, PgBouncer and the cache.\n" +
			"None is printed. The passwords of the databases and of the cache accesses do not\n" +
			"change: the applications have nothing to do. The console restarts.\n" +
			"The configuration is applied again, as by an update: a service restarts only if its\n" +
			"settings have to change.\n" +
			"A failure puts the old passwords back; if the command is killed, run it again.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return rotatePasswords(cmd, deps) },
	})
	return cmd
}

func rotatePasswords(cmd *cobra.Command, deps Deps) error {
	if deps.IsRoot != nil && !deps.IsRoot() {
		return &ExitError{Code: 1, Msg: rootMsg("passwords rotate")}
	}
	if deps.Passwords == nil {
		return &ExitError{Code: 1, Msg: "Error: password change is not available"}
	}
	ctx, out := cmd.Context(), cmd.OutOrStdout()
	unlock, err := takeLock(ctx, deps, out, 0, false)
	if err != nil {
		return err
	}
	defer unlock()
	// A backup reads the password when it starts and opens connections until its
	// last database.
	if deps.BackupLock != nil {
		release, err := deps.BackupLock()
		if errors.Is(err, backup.ErrBusy) {
			return &ExitError{Code: 1, Msg: backup.ErrBusy.Error() + "\nWait for it to finish (systemctl status basalith-backup), then run it again."}
		}
		if err != nil {
			return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
		}
		defer release()
	}
	svc, d, cleanup, err := deps.Passwords()
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}
	d.Out, d.Health = out, healthCheck(deps)
	d.WriteReport = func(rep upgrade.Report) error {
		for _, l := range rep.Restarts() {
			fmt.Fprintln(out, l)
		}
		return nil
	}
	err = svc.RotatePasswords(ctx, install.PasswordOptions{
		Progress: func(l string) { fmt.Fprintln(out, l) },
		// What already fails does not count: a server left broken by a command that
		// was killed is precisely what this one repairs.
		Start: func(ctx context.Context) {
			fmt.Fprintln(out, upgrade.CheckingLine)
			d.Known = upgrade.KnownFailures(d.Health(ctx))
		},
		Apply: func(ctx context.Context) error { return upgrade.Apply(ctx, d) },
	})
	if errors.Is(err, install.ErrNothingChanged) && ctxCanceled(err) {
		return &ExitError{Code: 130, Msg: "Interrupted: nothing was changed."}
	}
	if err != nil {
		return &ExitError{Code: 1, Msg: errMsg(err)}
	}
	fmt.Fprintln(out, "✓ The internal passwords were changed.")
	fmt.Fprintln(out, "The applications have nothing to do: DATABASE_URL, DIRECT_URL and REDIS_URL do not change.")
	return nil
}

func ctxCanceled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
