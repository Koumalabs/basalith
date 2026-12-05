package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/backup"
)

// BackupService is what the `backup` commands ask of the system.
type BackupService interface {
	// Run backs up dbs, applies the rotation, then sends to S3.
	// complete: dbs lists every existing database, so the rotation may
	// clear the folders of deleted projects (backup.Job.RunComplete).
	Run(ctx context.Context, dbs []string, complete bool) backup.Report
	// List returns the backups of db (all databases if db is empty).
	List(db string) ([]backup.Backup, error)
}

// baseSystemDB is the console database, backed up along with the project ones.
const baseSystemDB = "basalith"

func newBackupCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "backup", Short: "Database backups"}

	cmd.AddCommand(&cobra.Command{
		Use:   "run",
		Short: "Back up all databases (run every night by systemd)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: "Error: run this command as root (sudo basalith backup run)"}
			}
			_, err := backupAll(cmd.Context(), deps, cmd.OutOrStdout(), cmd.ErrOrStderr())
			switch {
			case errors.Is(err, backup.ErrBusy):
				return &ExitError{Code: 1, Msg: backup.ErrBusy.Error() + "\nWait for it to finish (systemctl status basalith-backup), then run it again."}
			case errors.Is(err, errBackupFailed):
				fmt.Fprintln(cmd.ErrOrStderr(), "See \"journalctl -u basalith-backup\" for details, then run \"sudo basalith backup run\" again.")
				return &ExitError{Code: 1}
			case err != nil:
				return err
			}
			return nil
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "list [<database>]",
		Short: "List the backups",
		// The name is optional: without it, all databases (an exception to the
		// rule "a name = exactly one argument").
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := openBackups(deps, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			db := ""
			if len(args) == 1 {
				db = args[0]
			}
			list, err := svc.List(db)
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			return printBackups(cmd.OutOrStdout(), list)
		},
	})
	return cmd
}

// openBackups opens the service; trace receives the commands it runs.
func openBackups(deps Deps, trace io.Writer) (BackupService, error) {
	if deps.Backups == nil {
		return nil, &ExitError{Code: 1, Msg: "Error: backup service is not available"}
	}
	svc, err := deps.Backups(trace)
	if err != nil {
		return nil, &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}
	return svc, nil
}

// errBackupFailed: at least one database was not backed up (or sent,
// or the rotation failed); the detail is already written to stderr.
var errBackupFailed = errors.New("one or more backups failed")

// backupAll backs up all databases (the console one and those of the
// projects): this is "basalith backup run", which "basalith upgrade" also
// calls. It returns the files written. The errors: backup.ErrBusy, an
// *ExitError (service not available) or errBackupFailed.
func backupAll(ctx context.Context, deps Deps, stdout, stderr io.Writer) ([]string, error) {
	svc, err := openBackups(deps, stderr)
	if err != nil {
		return nil, err
	}
	failed := false
	dbs := []string{baseSystemDB}
	names, err := projectNames(ctx, deps)
	if err != nil {
		fmt.Fprintf(stderr, "Could not list the projects: %s\n", err)
		fmt.Fprintf(stderr, "Only the %s database is backed up. Check that Postgres is running, then run \"basalith backup run\" again.\n", baseSystemDB)
		failed = true
	}
	for _, n := range names {
		if n != baseSystemDB {
			dbs = append(dbs, n)
		}
	}

	rep := svc.Run(ctx, dbs, !failed)
	if errors.Is(rep.Fatal, backup.ErrBusy) {
		return nil, rep.Fatal
	}
	if rep.Fatal != nil {
		fmt.Fprintf(stderr, "Backup failed: %s\n", rep.Fatal)
		failed = true
	}
	sent := map[string]bool{}
	for _, b := range rep.Uploaded {
		sent[b.Path] = true
	}
	paths := make([]string, 0, len(rep.Dumped))
	for _, b := range rep.Dumped {
		paths = append(paths, b.Path)
		line := fmt.Sprintf("Backup of %s: %s (%s)", b.DB, b.Path, formatSize(b.Size))
		if sent[b.Path] {
			line += ", sent to S3"
		}
		fmt.Fprintln(stdout, line)
	}
	for _, f := range backup.Failures(rep.DumpErr) {
		fmt.Fprintf(stderr, "Backup of %s failed: %s\n", f.DB, f.Err)
		failed = true
	}
	for _, f := range backup.Failures(rep.UploadErr) {
		fmt.Fprintf(stderr, "Sending %s to S3 failed: %s\n", f.DB, f.Err)
		failed = true
	}
	if rep.PruneErr != nil {
		fmt.Fprintf(stderr, "Rotation of the old backups failed: %s\n", rep.PruneErr)
		failed = true
	}
	if failed {
		return paths, errBackupFailed
	}
	return paths, nil
}

// projectNames lists the projects through the engine. Without a service (or on
// error), returns the error: the caller then backs up `basalith` alone.
func projectNames(ctx context.Context, deps Deps) ([]string, error) {
	if deps.Projects == nil {
		return nil, errors.New("project service is not available")
	}
	svc, cleanup, err := deps.Projects(ctx)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return nil, err
	}
	infos, err := svc.List(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(infos))
	for _, p := range infos {
		names = append(names, p.Name)
	}
	return names, nil
}

func printBackups(w io.Writer, list []backup.Backup) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DATABASE\tDATE\tSIZE")
	for _, b := range list {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", b.DB, b.Time.In(time.Local).Format("2006-01-02 15:04"), formatSize(b.Size))
	}
	return tw.Flush()
}
