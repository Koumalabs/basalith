package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Temporary databases of Replace: <name>_rtmp receives the restore, <name>_rold
// keeps the old database during the swap. They never carry the
// projectComment marker (except <name> itself), so List and checkProject ignore them.
const (
	tmpSuffix = "_rtmp"
	oldSuffix = "_rold"
)

// Steps of the Replace swap, named in the errors and for swapHook.
const (
	stepSwapTmp    = "create the temporary database"
	stepSwapOld    = "rename the old database"
	stepSwapNew    = "rename the restored database"
	stepSwapMark   = "mark the restored database"
	stepSwapCommit = "commit the swap"
	// stepSwapAfterCommit: test hook only, after a successful COMMIT.
	stepSwapAfterCommit = "after the commit"
	stepSwapDrop        = "drop the old database"
)

// An ALTER DATABASE ... RENAME fails as long as a session stays open on the
// database (55006); a connection can open between the end of the sessions and the
// rename. Variables so the tests do not wait.
var (
	renameRetries = 10
	renameWait    = 200 * time.Millisecond
)

// Replace replaces the data of project name with what restore writes
// into a temporary database <name>_rtmp, created for the project's role with the
// Create options (owner, PUBLIC closed, pg_stat_statements). The role
// and its password do not change.
//
// <name> always holds the old or the new database, never nothing:
//   - if restore fails (or if ctx is canceled), <name>_rtmp is dropped and
//     <name> is not touched;
//   - otherwise, under the engine lock, the connections are cut (KILL in
//     PgBouncer, pg_terminate_backend), then ONE transaction renames <name> to
//     <name>_rold and <name>_rtmp to <name> and moves the project's marker: a
//     hard stop never leaves the project missing or without a marker. PgBouncer
//     is resumed (RESUME), then <name>_rold is dropped.
//
// The accounts of the database (roles <name>.*, server-wide) survive
// the swap, but the restored database has none of their rights. Replace reads them
// in the old database before the restore, under the lock, then
// reapplies them after the swap (see reapplyAccounts) and returns the summary. A
// failure to read or reapply never undoes the swap: it gives
// ErrAccountsNotReapplied, with the accounts to redo. If the read
// failed, <name>_rold is kept (ErrOldCopyKept): the previous rights are
// only there.
//
// Replace refuses what is not a project (ErrNotAProject), and a database
// <name>_rtmp or <name>_rold already present (ErrRestoreLeftover or, if <name>
// is missing or without a marker, ErrSwapInterrupted with the repair
// commands). In that case PgBouncer is resumed on a best-effort basis. The lock is held
// during restore: project creations and deletions wait.
//
// Errors: ErrUntouched (nothing changed), ErrSwapIncomplete,
// ErrPoolerPaused, ErrOldCopyLeft, ErrAccountsNotReapplied (see errors.go).
func (e *Engine) Replace(ctx context.Context, name string, restore func(ctx context.Context, tmpDB string) error) (AccountsReapplied, error) {
	var rep AccountsReapplied
	err := e.replaceDatabase(ctx, name, restore, &rep)
	return rep, err
}

// replaceDatabase is Replace; the account summary is written into rep.
func (e *Engine) replaceDatabase(ctx context.Context, name string, restore func(ctx context.Context, tmpDB string) error, rep *AccountsReapplied) error {
	wrap := func(err error) error { return fmt.Errorf("replace project %s: %w", name, err) }
	if err := checkName(name); err != nil {
		return err
	}
	defer e.tables.invalidate(name)
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return wrap(err)
	}
	defer unlock()

	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()
	tmp, old := name+tmpSuffix, name+oldSuffix

	// Before checkProject: a stop in the middle of a swap leaves <name> missing
	// or without a marker, and checkProject would say "not a Basalith project".
	st, err := snapshot(opCtx, conn, name)
	if err != nil {
		return wrap(err)
	}
	if st.tmp.exists || st.old.exists {
		// PgBouncer may have stayed paused (KILL without RESUME): best effort.
		_ = e.resume(ctx, []string{name, name + MigrateSuffix})
		return wrap(leftoverError(name, st))
	}
	if err := checkProject(opCtx, conn, name); err != nil {
		return wrap(err)
	}
	// The accounts and their chosen tables, read before any change. A
	// failure does not block the restore (the database to replace may be
	// damaged): it is returned after the swap, accounts not reapplied.
	accounts, capErr := e.captureAccounts(opCtx, name)
	if capErr != nil {
		e.log.Warn("restore: accounts not read, the restore continues; their rights will not be reapplied",
			"project", name, "sqlstate", pgCode(capErr))
	}

	ident := pgx.Identifier{name}.Sanitize()
	tmpIdent := pgx.Identifier{tmp}.Sanitize()
	oldIdent := pgx.Identifier{old}.Sanitize()

	if err := e.swapStep(ctx, stepSwapTmp); err != nil {
		return wrap(err)
	}
	if _, err := conn.Exec(opCtx, e.createDatabaseSQL(tmpIdent, ident)); err != nil {
		return wrap(fmt.Errorf("%s: %w", stepSwapTmp, err))
	}
	// dropTmp is the only cleanup of the temporary database; FORCE cuts a
	// pg_restore that stayed connected. It goes through the pool, not through the
	// lock connection, which may have been cut.
	dropTmp := func() error {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if err := e.poolExecLockBounded(dctx, "DROP DATABASE IF EXISTS "+tmpIdent+" WITH (FORCE)"); err != nil {
			return fmt.Errorf("drop the temporary database %s: %w (drop it with: %s)", tmp, err, dropHint(tmp))
		}
		return nil
	}
	// untouched: the failure changed nothing in <name>; the temporary database is removed.
	untouched := func(err error) error {
		err = fmt.Errorf("%w: %w", ErrUntouched, err)
		if dErr := dropTmp(); dErr != nil {
			err = errors.Join(err, dErr)
		}
		return wrap(err)
	}
	if _, err := conn.Exec(opCtx, "REVOKE ALL ON DATABASE "+tmpIdent+" FROM PUBLIC"); err != nil {
		return untouched(fmt.Errorf("%s: %w", stepRevokePublic, err))
	}
	// The explorer is secondary next to a restore: without its role
	// (bootstrap could not create it), we log and continue; the
	// next bootstrap restores its CONNECT right (repairDatabaseACL).
	// A basalith_x_<name> role owning a database is another project
	// (previous version, see bootstrapExplorer): it receives nothing.
	var explorerIsProject bool
	if err := conn.QueryRow(opCtx, "SELECT "+ownsDatabaseSQL("$1"), ExplorerRole(name)).Scan(&explorerIsProject); err != nil {
		return untouched(fmt.Errorf("check the explorer role: %w", err))
	}
	if !explorerIsProject {
		if _, err := conn.Exec(opCtx, "GRANT CONNECT ON DATABASE "+tmpIdent+" TO "+pgx.Identifier{ExplorerRole(name)}.Sanitize()); err != nil {
			e.log.Warn("restore: explorer right not granted, the restore continues; restart the console to restore it",
				"project", name, "role", ExplorerRole(name), "sqlstate", pgCode(err))
		}
	}
	if err := e.createExtension(opCtx, tmp); err != nil {
		return untouched(fmt.Errorf("%s: %w", stepExtension, err))
	}

	if err := restore(ctx, tmp); err != nil {
		return untouched(err)
	}
	// Nothing stops on cancellation from the swap on, except here: the
	// restore is done but <name> has not moved yet.
	if err := ctx.Err(); err != nil {
		return untouched(fmt.Errorf("canceled before the database swap: %w", err))
	}

	swapCtx, cancelSwap := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelSwap()
	killed, err := e.killSessions(swapCtx, conn, name)
	if err != nil {
		if rErr := e.resume(ctx, killed); rErr != nil {
			err = errors.Join(err, fmt.Errorf("%w: %w", ErrPoolerPaused, rErr))
		}
		return untouched(err)
	}
	swapErr := e.swap(swapCtx, conn, name, tmp, old)
	if swapErr != nil {
		// If the swap failed, or if the COMMIT reply was lost, the real
		// state of the databases says what happened.
		qctx, cancelQ := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		after, qErr := snapshot(qctx, e.pool, name)
		cancelQ()
		var cErr *commitError
		switch {
		case qErr == nil && after.committed():
			swapErr = nil // the COMMIT went through: we continue as after a success
		case qErr == nil && after.rolledBack() && !errors.As(swapErr, &cErr):
			// The error comes from before the COMMIT: the transaction was never committed.
			err := swapErr
			if rErr := e.resume(ctx, killed); rErr != nil {
				err = errors.Join(err, fmt.Errorf("%w: %w", ErrPoolerPaused, rErr))
			}
			return untouched(err)
		case qErr == nil && after.rolledBack():
			// The COMMIT failed client-side: we do not know whether the server
			// received it. The re-read shows the previous state, but nothing is claimed
			// or dropped. ErrStateUnknown: the CLI points to \l and doctor.
			_ = e.resume(ctx, killed)
			return wrap(fmt.Errorf("%w: %w; according to the re-read %s still holds the old database and %s the restore, "+
				"but the swap may have gone through on the server. Check with: %s", ErrStateUnknown, swapErr, name, tmp, psqlCmd(`\l`)))
		default:
			// Unexpected state: nothing is dropped, PgBouncer is resumed and
			// the operator gets the commands.
			_ = e.resume(ctx, killed)
			return wrap(incompleteError(name, after, qErr, swapErr))
		}
	}

	var errs []error
	if rErr := e.resume(ctx, killed); rErr != nil {
		errs = append(errs, fmt.Errorf("%w: %w", ErrPoolerPaused, rErr))
	}
	if capErr != nil {
		// The previous rights are only in <name>_rold: it is
		// kept, and the accounts are named from the shared catalog.
		errs = append(errs, fmt.Errorf("%w: %w: %s: the accounts could not be read before the swap (%v); their previous rights are in %s. "+
			"Accounts to redo: %s. %s; once the accounts are redone, drop it with: %s",
			ErrAccountsNotReapplied, ErrOldCopyKept, old, scrubAccountErr(capErr), old, e.sharedAccountList(ctx, name), e.oldCopyLockText(ctx, name, old), dropHint(old)))
	} else {
		r, aErr := e.reapplyAccounts(ctx, name, accounts)
		*rep = r
		if aErr != nil {
			errs = append(errs, aErr)
		}
		if err := e.dropOld(ctx, oldIdent); err != nil {
			errs = append(errs, fmt.Errorf("%w: %s: %v (%s; drop it with: %s)", ErrOldCopyLeft, old, err, e.oldCopyLockText(ctx, name, old), dropHint(old)))
		}
	}
	if len(errs) > 0 {
		return wrap(errors.Join(errs...))
	}
	return nil
}

// swapStep is step for the swap: cancellation, test hook.
func (e *Engine) swapStep(ctx context.Context, label string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("canceled before \"%s\": %w", label, err)
	}
	return e.swapHook0(label)
}

func (e *Engine) swapHook0(label string) error {
	if e.swapHook == nil {
		return nil
	}
	return e.swapHook(label)
}

// swap does the swap in one transaction: name becomes old, tmp becomes name,
// and the projectComment marker moves from one to the other. An error cancels everything.
// The sessions open on name and tmp are ended before each attempt:
// PgBouncer is already cut, but Postgres refuses the rename as long as a
// session remains (55006, retried).
func (e *Engine) swap(ctx context.Context, conn *pgxpool.Conn, name, tmp, old string) error {
	var err error
	for i := 0; i < renameRetries; i++ {
		if _, err = conn.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
WHERE datname IN ($1, $2) AND pid <> pg_backend_pid()`, name, tmp); err != nil {
			return err
		}
		if e.beforeRename != nil {
			e.beforeRename(i)
		}
		if err = e.swapOnce(ctx, conn, name, tmp, old); pgCode(err) != "55006" { // object_in_use
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(renameWait):
		}
	}
	return fmt.Errorf("%s: sessions are still open after %d attempts: %w", stepSwapOld, renameRetries, err)
}

func (e *Engine) swapOnce(ctx context.Context, conn *pgxpool.Conn, name, tmp, old string) (err error) {
	ident, tmpIdent, oldIdent := pgx.Identifier{name}.Sanitize(), pgx.Identifier{tmp}.Sanitize(), pgx.Identifier{old}.Sanitize()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			defer cancel()
			_ = tx.Rollback(rctx)
		}
	}()
	// A project can lock another's database: the swap then fails
	// cleanly (55P03) instead of waiting opTimeout.
	if err = setLockTimeout(ctx, tx, tenantLockTimeout); err != nil {
		return err
	}
	for _, st := range []struct{ label, sql string }{
		{stepSwapOld, "ALTER DATABASE " + ident + " RENAME TO " + oldIdent},
		{"", "COMMENT ON DATABASE " + oldIdent + " IS NULL"},
		{stepSwapNew, "ALTER DATABASE " + tmpIdent + " RENAME TO " + ident},
		{stepSwapMark, "COMMENT ON DATABASE " + ident + " IS '" + projectComment + "'"},
	} {
		if st.label != "" {
			if err = e.swapHook0(st.label); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, st.sql); err != nil {
			if pgCode(err) == "55006" {
				return err
			}
			label := st.label
			if label == "" {
				label = stepSwapOld
			}
			return fmt.Errorf("%s: %w", label, err)
		}
	}
	if err = e.swapHook0(stepSwapCommit); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return &commitError{fmt.Errorf("%s: %w", stepSwapCommit, err)}
	}
	return e.swapHook0(stepSwapAfterCommit)
}

// commitError: the failure comes from the COMMIT itself (reply lost: the server
// may have committed).
type commitError struct{ error }

func (c *commitError) Unwrap() error { return c.error }

func (e *Engine) dropOld(ctx context.Context, oldIdent string) error {
	if err := e.swapHook0(stepSwapDrop); err != nil {
		return err
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	return e.poolExecLockBounded(dctx, "DROP DATABASE "+oldIdent+" WITH (FORCE)")
}

// dbState describes a database: present, marked as a project, role of the same name.
type dbState struct{ exists, marked, hasRole bool }

// isProject: a real project (marker and role), never a leftover.
func (d dbState) isProject() bool { return d.exists && d.marked && d.hasRole }

// swapState is the state of the three databases of Replace.
type swapState struct{ base, tmp, old dbState }

// committed: the swap is done (the temporary database became <name>).
func (s swapState) committed() bool { return s.base.marked && !s.tmp.exists && s.old.exists }

// rolledBack: the swap changed nothing (the restore waits in <name>_rtmp).
func (s swapState) rolledBack() bool { return s.base.marked && s.tmp.exists && !s.old.exists }

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func snapshot(ctx context.Context, q querier, name string) (swapState, error) {
	var s swapState
	for db, dst := range map[string]*dbState{name: &s.base, name + tmpSuffix: &s.tmp, name + oldSuffix: &s.old} {
		if err := q.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1),
       EXISTS (SELECT 1 FROM pg_database WHERE datname = $1
                  AND shobj_description(oid, 'pg_database') = $2),
       EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, db, projectComment).Scan(&dst.exists, &dst.marked, &dst.hasRole); err != nil {
			return swapState{}, fmt.Errorf("check database %s: %w", db, err)
		}
	}
	return s, nil
}

// leftoverError explains a restore leftover found at the start of Replace.
// A project that carries the name of the temporary database is not a leftover: we
// then never advise dropping it.
func leftoverError(name string, s swapState) error {
	tmp, old := name+tmpSuffix, name+oldSuffix
	for _, c := range []struct {
		db string
		st dbState
	}{{tmp, s.tmp}, {old, s.old}} {
		if c.st.isProject() {
			return fmt.Errorf("%w: %q is the name of an existing project, which blocks the replacement of %s", ErrRestoreLeftover, c.db, name)
		}
	}
	if !s.base.exists || !s.base.marked {
		if !s.base.hasRole {
			// Not a Basalith project: no repair command to suggest.
			return fmt.Errorf("%w: %s already exists while %s is not a Basalith project. Check with: %s; do not drop anything before you know who owns these databases",
				ErrRestoreLeftover, existing(name, s), name, psqlCmd(`\l`))
		}
		return fmt.Errorf("%w: %s", ErrSwapInterrupted, interruptedText(name, s))
	}
	var left []string
	for _, c := range []struct {
		db string
		st dbState
	}{{tmp, s.tmp}, {old, s.old}} {
		if c.st.exists {
			left = append(left, c.db)
		}
	}
	return fmt.Errorf("%w: %s already exists (restore interrupted?). Check that %s holds the right data, then drop it with: %s",
		ErrRestoreLeftover, strings.Join(left, " and "), name, dropHint(left...))
}

func existing(name string, s swapState) string {
	var left []string
	if s.tmp.exists {
		left = append(left, name+tmpSuffix)
	}
	if s.old.exists {
		left = append(left, name+oldSuffix)
	}
	return strings.Join(left, " and ")
}

// incompleteError: the swap failed and the state is neither the old nor the new one.
func incompleteError(name string, s swapState, qErr, cause error) error {
	if qErr != nil {
		return fmt.Errorf("%w: %w: %v; the state of the databases could not be read again (%v). Check with: %s. "+
			"The data is in %s, %s or %s: do not drop anything before you have checked them. %s",
			ErrSwapIncomplete, ErrStateUnknown, cause, qErr, psqlCmd(`\l`), name, name+oldSuffix, name+tmpSuffix, resumeText(name))
	}
	return fmt.Errorf("%w: %v. %s", ErrSwapIncomplete, cause, interruptedText(name, s))
}

// interruptedText describes where each copy is and gives the commands that put
// the original back in place, then resume PgBouncer.
func interruptedText(name string, s swapState) string {
	tmp, old := name+tmpSuffix, name+oldSuffix
	where := func(db string, st dbState, role string) string {
		if !st.exists {
			return db + " is missing"
		}
		return db + " exists (" + role + ")"
	}
	var b strings.Builder
	switch {
	case !s.base.exists:
		b.WriteString(name + " is missing. ")
	default:
		b.WriteString(name + " exists but is not marked as a project. ")
	}
	b.WriteString(where(old, s.old, "old database") + "; " + where(tmp, s.tmp, "restored database") + ". ")
	mark := "COMMENT ON DATABASE " + name + " IS '" + projectComment + "'"
	switch {
	case !s.base.exists && s.old.exists:
		b.WriteString("Put the old database back in place with: " +
			psqlCmd("ALTER DATABASE "+old+" RENAME TO "+name, mark))
	case !s.base.exists && s.tmp.exists:
		b.WriteString("Put the restored database back in place with: " +
			psqlCmd("ALTER DATABASE "+tmp+" RENAME TO "+name, mark))
	default:
		b.WriteString("To keep the database in place: " + psqlCmd(mark))
		if s.old.exists && !s.tmp.exists {
			b.WriteString("; to put the old database back: " +
				psqlCmd("ALTER DATABASE "+name+" RENAME TO "+tmp, "ALTER DATABASE "+old+" RENAME TO "+name, mark))
		}
	}
	return b.String() + ". " + resumeText(name)
}

func resumeText(name string) string {
	return "Then resume PgBouncer: \"RESUME " + name + "\" and \"RESUME " + name + MigrateSuffix +
		"\" on its admin console, or sudo docker restart basalith-pgbouncer."
}

// psqlCmd: the psql command that runs the given statements.
func psqlCmd(sqls ...string) string {
	var b strings.Builder
	b.WriteString("docker exec basalith-postgres psql -U postgres")
	for _, q := range sqls {
		b.WriteString(` -c "` + q + `"`)
	}
	return b.String()
}

// dropHint: the command that drops the leftover databases (validated names).
func dropHint(dbs ...string) string {
	var sqls []string
	for _, db := range dbs {
		sqls = append(sqls, "DROP DATABASE "+db)
	}
	return psqlCmd(sqls...)
}
