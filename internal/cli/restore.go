package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/engine"
)

// RestoreService is what `basalith restore` asks of the backups.
type RestoreService interface {
	// Open chooses and opens the database backup designated by selector (empty:
	// the most recent; YYYYMMDD; or a file name). The caller closes it.
	Open(base, selector string) (backup.Backup, error)
	// Check verifies, before any change, that b is a dump of its database.
	Check(ctx context.Context, b backup.Backup) error
	// Restore restores b into the target database, with owner as the role.
	Restore(ctx context.Context, b backup.Backup, target, owner string) error
}

const (
	restoreCancelMessage = "Canceled: nothing was changed."
	lockNotice           = "During the replacement, creating and deleting projects is blocked."
	restoreUsage         = "basalith restore <database> [<file or YYYYMMDD date>] [--into <name>] [--replace]"
	// doctorHint ends every failure: the output of the command (above) gives
	// the detailed cause, `doctor` checks the server.
	doctorHint = "The details are in the output above. Check the server with: sudo basalith doctor"
	// noAccountsCopied: a restore into a new database copies
	// no account (spec "Accounts of a database", section 7.6).
	noAccountsCopied = "No account is copied: create them again on the Accounts page."
	// accountsRetryHint: after a replacement, the accounts whose permissions
	// could not be set again have to be redone one by one.
	accountsRetryHint = "Redo the permissions on the Accounts page: for each account listed, Edit then Save, with the role and the tables shown."
	// oldCopyKeptHint: the accounts could not be read before the swap;
	// their tables are only known in the old copy, which is kept.
	oldCopyKeptHint = "The roles listed are those recorded in the account markers, which may not match the real permissions: check each account listed in the old copy (reopen it with the command above), then redo it on the Accounts page (Edit then Save). Then delete the old copy with the command above."
)

// restoreFailure formats a failure: the cause, the action to take, then the pointer
// to the output of the command and `doctor`.
func restoreFailure(cause, action string) *ExitError {
	msg := "Restore failed: " + cause
	if action != "" {
		msg += "\n" + action
	}
	return &ExitError{Code: 1, Msg: msg + "\n" + doctorHint}
}

func newRestoreCommand(deps Deps) *cobra.Command {
	var into string
	var replace bool
	cmd := &cobra.Command{
		Use:   "restore <database> [<file or YYYYMMDD date>]",
		Short: "Restore a backup, into a new project or by replacement",
		Long: "Restores the most recent backup of <database> (or the one of the day YYYYMMDD, or the given file)\n" +
			"into a new project <database>_restore_<YYYYMMDD>, with a new password shown only once.\n" +
			"With --replace, the project database is replaced (same password) after a typed confirmation;\n" +
			"the old database is deleted only once the restore has succeeded.\n" +
			"During the replacement, creating and deleting projects is blocked.",
		// A single database name; the second argument is a date or a file.
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) < 1 || len(args) > 2 {
				return &ExitError{Code: 1, Msg: "Error: give the name of the database to restore.\nUsage: " + restoreUsage}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			base, selector := args[0], ""
			if len(args) == 2 {
				selector = args[1]
			}
			return runRestore(cmd, deps, base, selector, into, replace)
		},
	}
	cmd.Flags().StringVar(&into, "into", "", "name of the new project (default: <database>_restore_<YYYYMMDD>)")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace the project database (typed confirmation)")
	return cmd
}

func runRestore(cmd *cobra.Command, deps Deps, base, selector, into string, replace bool) error {
	ctx, stderr := cmd.Context(), cmd.ErrOrStderr()
	if replace && cmd.Flags().Changed("into") {
		return &ExitError{Code: 1, Msg: "Error: --into and --replace exclude each other: --into restores into a new project, --replace replaces the existing database."}
	}
	if cmd.Flags().Changed("into") {
		if err := engine.ValidateProjectName(into); err != nil {
			return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
		}
	}
	if deps.IsRoot != nil && !deps.IsRoot() {
		return &ExitError{Code: 1, Msg: "Error: run this command as root (sudo basalith restore ...)"}
	}
	if deps.Restores == nil || deps.Projects == nil {
		return &ExitError{Code: 1, Msg: "Error: restore service is not available"}
	}
	now := time.Now
	if deps.Now != nil {
		now = deps.Now
	}

	// The name of the new project is known before any action.
	target := into
	if !replace && target == "" {
		var err error
		if target, err = backup.RestoreNames(base, now()); err != nil {
			return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
		}
	}

	rs, err := deps.Restores()
	if err != nil {
		return restoreFailure(err.Error(), "Check the configuration: /etc/basalith/basalith.conf.")
	}
	if replace {
		fmt.Fprintln(stderr, lockNotice)
	}
	b, err := rs.Open(base, selector)
	if err != nil {
		return restoreFailure(err.Error(), fmt.Sprintf("List the backups with \"basalith backup list %s\".", base))
	}
	defer b.Close()
	if err := rs.Check(ctx, b); err != nil {
		return restoreFailure(err.Error(), fmt.Sprintf("Choose another backup with \"basalith backup list %s\".", base))
	}

	svc, cleanup, err := deps.Projects(ctx)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return restoreFailure(err.Error(), "Check that Postgres is running: docker ps.")
	}
	if replace {
		return replaceProject(cmd, svc, rs, b, base)
	}

	creds, err := svc.Create(ctx, target, engine.CreateOptions{})
	if err != nil {
		if errors.Is(err, engine.ErrProjectExists) {
			return restoreFailure(fmt.Sprintf("project %s already exists.", target), "Choose another name with --into <name>.")
		}
		return restoreFailure(err.Error(), "Fix the cause above, then run the command again.")
	}
	if err := rs.Restore(ctx, b, target, target); err != nil {
		// A half-restored project is useless to anyone: it is removed, with
		// a fresh context if Ctrl-C canceled the command's. Its
		// password was never shown.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		action := fmt.Sprintf("Project %s was deleted. Fix the cause above, then run the same command again.", target)
		if dErr := svc.Delete(dctx, target); dErr != nil {
			action = fmt.Sprintf("Project %s could not be deleted (%s): delete it with \"basalith project delete %s\", then run the command again.", target, dErr, target)
		}
		return restoreFailureOrCancel(ctx, err, action)
	}
	fmt.Fprintf(stderr, "Backup of %s restored into the new project %s.\n", localDate(b), target)
	fmt.Fprintln(stderr, noAccountsCopied)
	printCredentials(cmd, creds)
	return nil
}

// replaceProject replaces the database base with the backup b, after having
// its name typed again.
func replaceProject(cmd *cobra.Command, svc ProjectService, rs RestoreService, b backup.Backup, base string) error {
	ctx, stderr := cmd.Context(), cmd.ErrOrStderr()
	fmt.Fprintf(stderr, "Type %s to replace the %s database with the backup of %s: ", base, base, localDate(b))
	typed, err := readLine(ctx, cmd.InOrStdin())
	if err != nil {
		fmt.Fprintln(stderr)
		return err
	}
	if typed != base {
		return &ExitError{Code: 1, Msg: restoreCancelMessage}
	}
	accounts, err := svc.Replace(ctx, base, func(ctx context.Context, tmpDB string) error {
		return rs.Restore(ctx, b, tmpDB, base)
	})
	// The summary is filled in only once the swap is done, even if a later
	// step failed: it is always true.
	printAccountsReport(stderr, accounts)
	if err != nil {
		return replaceFailure(ctx, err, base)
	}
	fmt.Fprintf(stderr, "Database %s replaced with the backup of %s.\n", base, localDate(b))
	fmt.Fprintln(stderr, "The password did not change: replace PASSWORD with the one of your project (\"basalith project reset-password "+base+"\" generates a new one).")
	creds := svc.ConnectionURLs(base)
	fmt.Fprintf(cmd.OutOrStdout(), "DATABASE_URL=%s\nDIRECT_URL=%s\n", creds.DatabaseURL, creds.DirectURL)
	return nil
}

// printAccountsReport writes the accounts summary after a replacement.
func printAccountsReport(w io.Writer, r engine.AccountsReapplied) {
	if len(r.Reapplied) > 0 {
		names := make([]string, len(r.Reapplied))
		for i, a := range r.Reapplied {
			names[i] = a.Describe()
		}
		fmt.Fprintf(w, "Account permissions reapplied: %s.\n", strings.Join(names, ", "))
	}
	if len(r.Missing) > 0 {
		names := make([]string, len(r.Missing))
		for i, t := range r.Missing {
			names[i] = t.Schema + "." + t.Table
		}
		fmt.Fprintf(w, "Tables missing from the backup, removed from the custom accounts: %s.\n", strings.Join(names, ", "))
	}
	for _, n := range r.Emptied {
		fmt.Fprintf(w, "Account %s no longer has any table: it keeps only the connection to the database. Choose its tables on the Accounts page.\n", n)
	}
	for _, a := range r.Skipped {
		fmt.Fprintf(w, "Account %s left as is (%s): Basalith gave it no permission on the restored database. Fix it by hand or delete it on the Accounts page.\n", a.Name, a.Reason)
	}
}

// restoreFailureOrCancel: Ctrl-C gives code 130, like the other commands.
func restoreFailureOrCancel(ctx context.Context, err error, action string) *ExitError {
	if ctx.Err() != nil {
		return &ExitError{Code: 130, Msg: "Canceled: " + err.Error() + "\n" + action}
	}
	return restoreFailure(err.Error(), action)
}

func localDate(b backup.Backup) string {
	return b.Time.In(time.Local).Format("2006-01-02 15:04")
}

// readLine reads a line from in. The blocking read runs in a
// goroutine: if ctx is canceled (Ctrl-C), the command stops with code 130.
// Without input (EOF), the line is empty.
func readLine(ctx context.Context, in io.Reader) (string, error) {
	ch := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(in).ReadString('\n')
		ch <- strings.TrimSpace(line)
	}()
	select {
	case <-ctx.Done():
		return "", &ExitError{Code: 130, Msg: "Canceled: nothing was changed."}
	case line := <-ch:
		return line, nil
	}
}

// accountsRetry: the instruction for the accounts to redo, if there are any
// (oldCopyKeptHint if the old copy is kept, otherwise accountsRetryHint).
func accountsRetry(err error) string {
	if errors.Is(err, engine.ErrOldCopyKept) {
		return "\n" + oldCopyKeptHint
	}
	if errors.Is(err, engine.ErrAccountsNotReapplied) {
		return "\n" + accountsRetryHint
	}
	return ""
}

// replaceFailure translates a Replace error. Each message says what is
// true of the state of the databases and the next step.
func replaceFailure(ctx context.Context, err error, base string) *ExitError {
	switch {
	case errors.Is(err, engine.ErrNotAProject):
		return &ExitError{Code: 1, Msg: fmt.Sprintf("%s is not a Basalith project. Check the name with \"basalith project list\".", base)}
	case errors.Is(err, engine.ErrProjectNotFound):
		return &ExitError{Code: 1, Msg: fmt.Sprintf("No project %s. Check the name with \"basalith project list\".", base)}
	case errors.Is(err, engine.ErrStateUnknown):
		return restoreFailure(err.Error(), "Check the state of the databases with the command given above (\\l), do not delete anything before, then run \"sudo basalith doctor\".")
	case errors.Is(err, engine.ErrSwapInterrupted), errors.Is(err, engine.ErrSwapIncomplete):
		// The engine message says where each copy is and gives the commands.
		return restoreFailure(err.Error(), "Nothing was deleted: put the databases back in place with the commands above, then run the command again.")
	case errors.Is(err, engine.ErrRestoreLeftover):
		return restoreFailure(err.Error(), "")
	case errors.Is(err, engine.ErrPoolerPaused):
		msg := fmt.Sprintf("Database replaced, but PgBouncer is still paused: run \"sudo docker restart basalith-pgbouncer\" or \"RESUME %s\" on the admin console.", base)
		if errors.Is(err, engine.ErrOldCopyLeft) || errors.Is(err, engine.ErrUntouched) || errors.Is(err, engine.ErrAccountsNotReapplied) {
			msg += "\n" + err.Error()
		}
		if errors.Is(err, engine.ErrUntouched) {
			msg = "The replacement failed: " + err.Error() + "\nPgBouncer is still paused: run \"sudo docker restart basalith-pgbouncer\" or \"RESUME " + base + "\" on the admin console."
		}
		return &ExitError{Code: 1, Msg: msg + accountsRetry(err) + "\n" + doctorHint}
	case errors.Is(err, engine.ErrOldCopyKept):
		return &ExitError{Code: 1, Msg: fmt.Sprintf("Database %s replaced, but its accounts could not be read before the swap: the old copy %s%s is kept.\n%s\n%s\n%s",
			base, base, "_rold", err, oldCopyKeptHint, doctorHint)}
	case errors.Is(err, engine.ErrOldCopyLeft):
		return &ExitError{Code: 1, Msg: fmt.Sprintf("Database replaced, but the old copy %s%s could not be deleted: %s%s\n%s",
			base, "_rold", err, accountsRetry(err), doctorHint)}
	case errors.Is(err, engine.ErrAccountsNotReapplied):
		return &ExitError{Code: 1, Msg: fmt.Sprintf("Database %s replaced, but the permissions of some accounts were not reapplied: %s\n%s\n%s",
			base, err, accountsRetryHint, doctorHint)}
	case errors.Is(err, engine.ErrUntouched):
		return restoreFailureOrCancel(ctx, err,
			fmt.Sprintf("%s still contains its original data. Fix the cause above, then run the same command again.", base))
	}
	// Unknown cause: nothing is claimed about the state of the databases.
	return restoreFailureOrCancel(ctx, err,
		"The state of the databases is not known: check with \"basalith project list\" and read the cause above before running again.")
}
