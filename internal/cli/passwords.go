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
		Short: "Change the passwords of the Postgres superuser and of the PgBouncer administrator",
		Long: "Replaces the two passwords Basalith uses to administer the server, kept in\n" +
			"/etc/basalith/basalith.conf: the Postgres superuser and the PgBouncer administrator.\n" +
			"Neither is printed. The passwords of the databases do not change: the applications\n" +
			"have nothing to do, and no connection is cut. The console restarts.\n" +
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
	// What already fails does not count: a server left broken by a command that
	// was killed is precisely what this one repairs.
	d.Out, d.Health = out, healthCheck(deps)
	d.Known = upgrade.KnownFailures(d.Health(ctx))
	err = svc.RotatePasswords(ctx, install.PasswordOptions{
		Progress: func(l string) { fmt.Fprintln(out, l) },
		Apply:    func(ctx context.Context) error { return upgrade.Apply(ctx, d) },
	})
	if errors.Is(err, install.ErrNothingChanged) && ctxCanceled(err) {
		return &ExitError{Code: 130, Msg: "Interrupted: nothing was changed."}
	}
	if err != nil {
		return &ExitError{Code: 1, Msg: errMsg(err)}
	}
	fmt.Fprintln(out, "✓ The internal passwords were changed.")
	fmt.Fprintln(out, "The databases keep theirs: DATABASE_URL and DIRECT_URL do not change.")
	return nil
}

func ctxCanceled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
