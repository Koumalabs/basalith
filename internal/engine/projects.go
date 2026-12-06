package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// projectComment marks a database as a Basalith project (COMMENT ON DATABASE).
// Basalith keeps no other state about its projects.
const projectComment = "basalith:project"

// ProjectComment is this marker, for those who list projects without
// opening the engine (the alerts).
const ProjectComment = projectComment

// cleanupTimeout bounds the cancellation of a creation and the release of the lock,
// which run even if the caller's context is canceled.
const cleanupTimeout = 30 * time.Second

// ProjectInfo describes an existing project.
type ProjectInfo struct {
	Name          string
	SizeBytes     int64
	Connections   int
	Tables        int
	TablesUnknown bool
	// Cache: the database has a cache user (cache module). CacheUnknown:
	// Valkey did not answer, Cache is then false. Both false with the
	// module off.
	Cache        bool
	CacheUnknown bool
}

// opTimeout bounds a creation once it has started. The statements do not follow
// the caller's context: pgx would close the socket without canceling the
// request, and the server could commit a CREATE after we are gone (and
// after the lock, carried by this connection, is released).
const opTimeout = 2 * time.Minute

// Create creates the role, the database and the migration alias of project name, and
// returns its credentials. On failure or cancellation, nothing remains.
// The cancellation of ctx is taken into account between the steps, never in the middle.
//
// With opts.Cache, the cache user comes last, once the database exists. Its
// failure is not an error: the credentials come back with Warning set and
// without Cache, the database kept.
func (e *Engine) Create(ctx context.Context, name string, opts CreateOptions) (_ Credentials, err error) {
	if err := ValidateProjectName(name); err != nil {
		return Credentials{}, err
	}
	if opts.Cache {
		if err := e.cacheCheck(name); err != nil {
			return Credentials{}, err
		}
	}
	if e.settings.Cache != nil {
		defer e.afterCache(ctx) // after unlock: the retry takes the lock
	}
	defer e.tables.invalidate(name)
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return Credentials{}, fmt.Errorf("create project %s: %w", name, err)
	}
	defer unlock()

	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()

	// Steps taken, to undo in reverse order if the creation fails. A
	// step is noted before it is run: an error can occur after
	// the server applied it. The lock and the check below
	// guarantee that any object of this name comes from us, except a collision
	// reported by the server (role or database created outside Basalith), in which case
	// the step is removed: we never drop what is not ours.
	var roleTried, dbTried, explorerTried, aliasTried bool
	defer func() {
		if err == nil {
			return
		}
		if rbErr := e.rollback(ctx, conn, name, roleTried, dbTried, explorerTried, aliasTried); rbErr != nil {
			err = errors.Join(err, rbErr)
		}
	}()

	var password string
	fail := func(step string, cause error) error {
		if errors.Is(cause, ErrPoolerUnreachable) { // redact does not keep the error chain
			return fmt.Errorf("create project %s: %s: %v: %w", name, step, redact(cause, password, e.explorerPassword), ErrPoolerUnreachable)
		}
		if ce := opCtx.Err(); ce != nil { // redact does not keep the error chain
			return fmt.Errorf("create project %s: %s: %v: %w", name, step, redact(cause, password, e.explorerPassword), ce)
		}
		return fmt.Errorf("create project %s: %s: %w", name, step, redact(cause, password, e.explorerPassword))
	}
	// step checks the caller's cancellation before running a step.
	step := func(label string) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("create project %s: canceled before \"%s\": %w", name, label, err)
		}
		if e.beforeStep != nil {
			e.beforeStep(label)
		}
		return nil
	}
	exists := func() error {
		return fmt.Errorf("%w: %q (role or database already present)", ErrProjectExists, name)
	}

	ident := pgx.Identifier{name}.Sanitize()
	// An explorer role without a project (Delete neutralized it because it could not
	// drop it, see retireRole) is taken over: its prefix is
	// reserved to Basalith, and ensureExplorerRole resets it entirely.
	// A basalith_x_<name> role owning a database is that of a project
	// of the previous version (name then allowed): it is not taken over.
	var taken, orphanExplorer, explorerIsProject bool
	if err := conn.QueryRow(opCtx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)
	OR EXISTS (SELECT 1 FROM pg_database WHERE datname = $1),
	EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $2),
	EXISTS (SELECT 1 FROM pg_database d JOIN pg_roles r ON r.oid = d.datdba WHERE r.rolname = $2)`,
		name, ExplorerRole(name)).Scan(&taken, &orphanExplorer, &explorerIsProject); err != nil {
		return Credentials{}, fmt.Errorf("create project %s: check existence: %w", name, err)
	}
	if taken {
		return Credentials{}, exists()
	}
	if explorerIsProject {
		return Credentials{}, fmt.Errorf("%w: %q (its explorer role %s is that of an existing project; choose another name)", ErrProjectExists, name, ExplorerRole(name))
	}

	password, err = e.newPassword()
	if err != nil {
		return Credentials{}, fmt.Errorf("create project %s: generate the password: %w", name, err)
	}
	literal, err := scramLiteral(password)
	if err != nil {
		return Credentials{}, fmt.Errorf("create project %s: %w", name, err)
	}
	explorerLiteral, err := scramLiteral(e.explorerPassword)
	if err != nil {
		return Credentials{}, fmt.Errorf("create project %s: %w", name, err)
	}

	if err := step(stepCreateRole); err != nil {
		return Credentials{}, err
	}
	roleTried = true
	if _, err := conn.Exec(opCtx, "CREATE ROLE "+ident+" WITH LOGIN PASSWORD "+literal); err != nil {
		if pgCode(err) == "42710" { // duplicate_object: role created outside Basalith
			roleTried = false
			return Credentials{}, exists()
		}
		return Credentials{}, fail("create the role", err)
	}

	if err := step(stepCreateDatabase); err != nil {
		return Credentials{}, err
	}
	dbTried = true
	create := e.createDatabaseSQL(ident, ident)
	if _, err := conn.Exec(opCtx, create); err != nil {
		if pgCode(err) == "42P04" { // duplicate_database: database created outside Basalith
			dbTried = false
			return Credentials{}, exists()
		}
		return Credentials{}, fail("create the database", err)
	}

	for _, st := range []struct{ label, sql string }{
		{stepRevokePublic, "REVOKE ALL ON DATABASE " + ident + " FROM PUBLIC"},
		{stepComment, "COMMENT ON DATABASE " + ident + " IS '" + projectComment + "'"},
	} {
		if err := step(st.label); err != nil {
			return Credentials{}, err
		}
		if _, err := conn.Exec(opCtx, st.sql); err != nil {
			return Credentials{}, fail(st.label, err)
		}
	}

	// Explorer role (see explorerPrefix): one statement at a time,
	// noted before the CREATE like the other steps.
	if err := step(stepExplorer); err != nil {
		return Credentials{}, err
	}
	explorerTried = true
	if orphanExplorer {
		// The rights the orphan keeps on other databases or objects stay:
		// the explorer connects only to its project's database, they have
		// no effect (see ensureExplorerRole).
		if err := pgx.BeginFunc(opCtx, conn, func(tx pgx.Tx) error {
			if err := setLockTimeout(opCtx, tx, tenantLockTimeout); err != nil {
				return err
			}
			return ensureExplorerRole(opCtx, tx, name, e.explorerPassword, true)
		}); err != nil {
			return Credentials{}, fail(stepExplorer, err)
		}
	} else {
		xIdent := pgx.Identifier{ExplorerRole(name)}.Sanitize()
		for _, q := range []string{
			"CREATE ROLE " + xIdent + " WITH " + explorerAttrs + " PASSWORD " + explorerLiteral,
			explorerGrantSQL(name),
			"GRANT CONNECT ON DATABASE " + ident + " TO " + xIdent,
		} {
			if _, err := conn.Exec(opCtx, q); err != nil {
				if pgCode(err) == "42710" { // role created outside Basalith in the meantime
					explorerTried = false
					return Credentials{}, exists()
				}
				return Credentials{}, fail(stepExplorer, err)
			}
		}
	}

	if err := step(stepExtension); err != nil {
		return Credentials{}, err
	}
	if err := e.createExtension(opCtx, name); err != nil {
		return Credentials{}, fail(stepExtension, err)
	}

	if err := step(stepAlias); err != nil {
		return Credentials{}, err
	}
	aliasTried = true
	if err := e.pooler.AddMigrateAlias(opCtx, name); err != nil {
		return Credentials{}, fail(stepAlias, err)
	}
	if err := ctx.Err(); err != nil {
		return Credentials{}, fmt.Errorf("create project %s: canceled after adding the alias: %w", name, err)
	}
	creds := BuildCredentials(e.settings, name, password)
	if opts.Cache {
		e.createCache(opCtx, name, &creds)
	} else if e.settings.Cache != nil {
		e.dropPendingCache(opCtx, name)
	}
	return creds, nil
}

// Steps of Create, named in the errors and for the test hook.
const (
	stepCreateRole     = "create the role"
	stepCreateDatabase = "create the database"
	stepRevokePublic   = "revoke the rights of PUBLIC"
	stepExplorer       = "open the project to the explorer"
	stepComment        = "mark the database"
	stepExtension      = "create the pg_stat_statements extension"
	stepAlias          = "add the PgBouncer alias"
)

// createDatabaseSQL: the statement that creates database db for role owner (two
// identifiers already quoted), shared by Create and Replace.
func (e *Engine) createDatabaseSQL(db, owner string) string {
	return fmt.Sprintf("CREATE DATABASE %s OWNER %s TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER icu ICU_LOCALE '%s'",
		db, owner, e.settings.ICULocale)
}

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

func (e *Engine) createExtension(ctx context.Context, db string) error {
	c, err := e.connectDB(ctx, db)
	if err != nil {
		return err
	}
	defer c.Close(context.WithoutCancel(ctx))
	// Explicit SCHEMA: the pinned search_path contains only pg_catalog.
	_, err = c.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_stat_statements SCHEMA public`)
	return err
}

// rollback undoes a creation, on a best-effort basis, with a fresh context: a
// cancellation by the caller must not leave objects behind.
// KillDatabase is not called: a database killed in PgBouncer stays paused
// until RESUME, and DROP DATABASE ... WITH (FORCE) is enough here.
//
// The statements go through the lock connection, always held: if
// that connection is broken, the failure is reported rather than worked around.
func (e *Engine) rollback(ctx context.Context, conn *pgxpool.Conn, name string, role, db, explorer, alias bool) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	ident := pgx.Identifier{name}.Sanitize()
	var errs []error
	if alias {
		if err := e.pooler.RemoveMigrateAlias(rctx, name); err != nil {
			errs = append(errs, fmt.Errorf("remove the alias: %w", err))
		}
	}
	if db {
		if err := execLockBounded(rctx, conn, "DROP DATABASE IF EXISTS "+ident+" WITH (FORCE)"); err != nil {
			errs = append(errs, fmt.Errorf("drop the database: %w", redact(err, "")))
		}
	}
	// Roles: each in its own transaction, so that a failure on one lets
	// the other be dropped or neutralized. The project's role is marked first
	// (markDeleting): if it stays, Delete can finish the work.
	if role {
		if err := e.markDeleting(rctx, conn, name); err != nil && pgCode(err) != "42704" {
			errs = append(errs, fmt.Errorf("mark the role: %w", redact(err, "")))
		}
	}
	var drop []string
	if explorer {
		drop = append(drop, ExplorerRole(name))
	}
	if role {
		drop = append(drop, name)
	}
	for _, r := range drop {
		if err := e.retireRole(rctx, conn, r); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("incomplete rollback of project %s: %w", name, errors.Join(errs...))
}

// deletingComment marks the role of a project being deleted (COMMENT
// ON ROLE, which a project cannot set: it needs CREATEROLE). Once the
// database is dropped, it is the only trace that lets Delete resume the
// deletion of the role.
const deletingComment = "basalith:deleting"

// markDeleting sets deletingComment on role name.
func (e *Engine) markDeleting(ctx context.Context, conn *pgxpool.Conn, name string) error {
	return e.inTx(ctx, conn, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "COMMENT ON ROLE "+pgx.Identifier{name}.Sanitize()+" IS '"+deletingComment+"'")
		return err
	})
}

// txBeginner: *pgxpool.Conn (lock connection) or *pgx.Conn (admin
// connection to a project database, see connectDB).
type txBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// inTx runs fn in a transaction on conn, under lock_timeout
// tenantLockTimeout: a project that holds a lock does not make anyone wait
// until opTimeout.
func (e *Engine) inTx(ctx context.Context, conn txBeginner, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if err := setLockTimeout(ctx, tx, tenantLockTimeout); err != nil {
			return err
		}
		return fn(tx)
	})
}

// retireRole drops role (see retireRole of the package) in its own
// transaction. A role that another project prevents from dropping through a right
// in its database (2BP01) is neutralized and logged, without error. Any other
// failure (lock held beyond tenantLockTimeout...) leaves the role
// neutralized and returns an error: a new attempt will drop it.
func (e *Engine) retireRole(ctx context.Context, conn *pgxpool.Conn, role string) error {
	scrub := func(err error) error { return redact(err, e.explorerPassword) }
	var dropErr error
	err := e.inTx(ctx, conn, func(tx pgx.Tx) error {
		var err error
		dropErr, err = retireRole(ctx, tx, role, e.log, scrub)
		return err
	})
	switch {
	case err != nil:
		return fmt.Errorf("%s: %w", role, scrub(err))
	case dropErr == nil:
		return nil
	case pgCode(dropErr) == "2BP01":
		e.log.Warn("role kept but neutralized: rights or objects still depend on it (another project, remaining database)", "role", role)
		return nil
	}
	return fmt.Errorf("%s: role neutralized but not dropped (%w): run the operation again", role, scrub(dropErr))
}

// ProjectStat: figures of a project read without connecting to its database.
type ProjectStat struct {
	Name        string
	SizeBytes   int64
	Connections int
}

// Stats returns, sorted by name, the size and the connection count of each
// project, in one query on the shared catalog: no connection to the project
// databases, no table count. The collector calls it every
// minute; a superuser connection per project added queries there that
// pg_stat_database cannot separate from the projects' own.
func (e *Engine) Stats(ctx context.Context) ([]ProjectStat, error) {
	rows, err := e.pool.Query(ctx, `
SELECT d.datname,
       pg_database_size(d.oid),
       (SELECT count(*) FROM pg_stat_activity a
         WHERE a.datid = d.oid AND a.backend_type = 'client backend')
FROM pg_database d
WHERE shobj_description(d.oid, 'pg_database') = $1
ORDER BY d.datname`, projectComment)
	if err != nil {
		return nil, fmt.Errorf("list the projects: %w", err)
	}
	defer rows.Close()
	var out []ProjectStat
	for rows.Next() {
		var p ProjectStat
		if err := rows.Scan(&p.Name, &p.SizeBytes, &p.Connections); err != nil {
			return nil, fmt.Errorf("list the projects: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the projects: %w", err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// List returns the Basalith projects, sorted by name, with their table count.
// This count is kept for 5 minutes (tableCountTTL): without that, each list
// would open a superuser connection per project. It is read again as soon as a
// creation, a deletion, a replacement or an explorer action
// (InvalidateTableCount) may have changed the structure.
func (e *Engine) List(ctx context.Context) ([]ProjectInfo, error) {
	stats, err := e.Stats(ctx)
	if err != nil {
		return nil, err
	}
	users, cacheKnown := e.cacheFlags(ctx)
	if e.settings.Cache != nil {
		defer e.afterCache(ctx)
	}
	out := make([]ProjectInfo, 0, len(stats))
	for _, p := range stats {
		out = append(out, ProjectInfo{Name: p.Name, SizeBytes: p.SizeBytes, Connections: p.Connections,
			Cache: users[p.Name], CacheUnknown: !cacheKnown})
	}

	kept := out[:0]
	for _, p := range out {
		if n, ok := e.tables.get(p.Name, e.clock()); ok {
			p.Tables = n
			kept = append(kept, p)
			continue
		}
		gen := e.tables.generation(p.Name)
		if e.beforeCountTables != nil {
			e.beforeCountTables(p.Name)
		}
		n, err := e.countTables(ctx, p.Name)
		if pgCode(err) == "3D000" { // invalid_catalog_name: dropped in the meantime
			e.tables.invalidate(p.Name)
			continue
		}
		if err != nil {
			// A project can close its database or set a broken setting on it: it
			// must not deprive the others of the list. The caller's
			// cancellation, though, stops everything.
			if ctx.Err() != nil {
				return nil, fmt.Errorf("list the projects: %w", ctx.Err())
			}
			// Not the error text (Postgres copies names into it): the step
			// and the SQLSTATE only.
			e.log.Warn("table count unreadable", "project", p.Name, "step", "count_tables", "sqlstate", pgCode(err))
			p.TablesUnknown = true
			n = 0
		}
		if err == nil {
			e.tables.put(p.Name, n, gen, e.clock())
		}
		p.Tables = n
		kept = append(kept, p)
	}
	return kept, nil
}

// countTables counts the user tables (outside system schemas) of a database.
func (e *Engine) countTables(ctx context.Context, db string) (int, error) {
	c, err := e.connectDB(ctx, db)
	if err != nil {
		return 0, err
	}
	defer c.Close(context.WithoutCancel(ctx))
	var n int
	err = c.QueryRow(ctx, `
SELECT pg_catalog.count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace ns ON ns.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p')
  AND ns.nspname NOT IN ('pg_catalog', 'information_schema')
  AND ns.nspname NOT LIKE 'pg_toast%'`).Scan(&n)
	return n, err
}

// checkName validates the name passed to ResetPassword or Delete. The reserved names
// (postgres, pgbouncer_auth...) exist but are not projects.
func checkName(name string) error {
	if reservedNames[name] {
		return fmt.Errorf("%w: %q is a reserved name", ErrNotAProject, name)
	}
	return ValidateProjectName(name)
}

// checkProject checks, under the lock, that name is a Basalith project: database
// marked projectComment, role of the same name, non-superuser, owner of the
// database. Everything else is refused: we never touch what is not ours.
func checkProject(ctx context.Context, conn *pgxpool.Conn, name string) error {
	var hasDB, hasRole, marked bool
	err := conn.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1),
       EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1),
       EXISTS (SELECT 1 FROM pg_database d JOIN pg_roles r ON r.oid = d.datdba
                WHERE d.datname = $1 AND r.rolname = $1 AND NOT r.rolsuper
                  AND shobj_description(d.oid, 'pg_database') = $2)`,
		name, projectComment).Scan(&hasDB, &hasRole, &marked)
	switch {
	case err != nil:
		return fmt.Errorf("check the project: %w", err)
	case marked:
		return nil
	case !hasDB && !hasRole:
		return fmt.Errorf("%w: %q", ErrProjectNotFound, name)
	default:
		return fmt.Errorf("%w: %q", ErrNotAProject, name)
	}
}

// Steps of ResetPassword and Delete.
const (
	stepAlterPassword = "change the password"
	stepKill          = "cut the PgBouncer connections"
	stepTerminate     = "end the role's connections"
	stepDropDatabase  = "drop the database"
	stepDropRole      = "drop the role"
	stepDropAccounts  = "drop the accounts"
	stepRemoveAlias   = "remove the PgBouncer alias"
)

// ResetPassword replaces the password of the role of project name and returns its
// new credentials. Only the SCRAM verifier is sent to Postgres.
//
// A regeneration is usually for after a leak: the sessions open
// with the old password are cut. After ALTER ROLE, <name> and
// <name>_migrate are killed in PgBouncer (KILL), the remaining connections of the
// role are ended on the Postgres side, then both databases are resumed
// (RESUME), on every path. The application must therefore reconnect at the
// moment of the regeneration.
//
// Once the password is changed, the new credentials are always
// returned, even with an error (sessions not cut, RESUME failing) or
// a cancellation by the caller: without them, the project would become unreachable.
func (e *Engine) ResetPassword(ctx context.Context, name string) (Credentials, error) {
	wrap := func(err error) error { return fmt.Errorf("regenerate the password of %s: %w", name, err) }
	if err := checkName(name); err != nil {
		return Credentials{}, err
	}
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return Credentials{}, wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()

	if err := checkProject(opCtx, conn, name); err != nil {
		return Credentials{}, wrap(err)
	}
	password, err := e.newPassword()
	if err != nil {
		return Credentials{}, wrap(fmt.Errorf("generate the password: %w", err))
	}
	literal, err := scramLiteral(password)
	if err != nil {
		return Credentials{}, wrap(err)
	}
	if err := e.step(ctx, stepAlterPassword); err != nil {
		return Credentials{}, wrap(err)
	}
	if _, err := conn.Exec(opCtx, "ALTER ROLE "+pgx.Identifier{name}.Sanitize()+" WITH PASSWORD "+literal); err != nil {
		return Credentials{}, wrap(fmt.Errorf("%s: %w", stepAlterPassword, redact(err, password)))
	}
	creds := BuildCredentials(e.settings, name, password)

	// No more cancellation from here: the password is changed.
	killed, err := e.killSessions(opCtx, conn, name)
	if rErr := e.resume(ctx, killed); rErr != nil {
		err = errors.Join(err, rErr)
	}
	if err != nil {
		return creds, wrap(fmt.Errorf("password changed, but: %w", err))
	}
	return creds, nil
}

// ownsDatabaseSQL returns an SQL expression that is true if the role named by
// parameter param owns a database: it is then the role of a project (or
// of a database created outside Basalith), never that of an explorer.
func ownsDatabaseSQL(param string) string {
	return `EXISTS (SELECT 1 FROM pg_catalog.pg_database d JOIN pg_catalog.pg_roles r ON r.oid = d.datdba WHERE r.rolname = ` + param + `)`
}

// killSessions cuts the project's sessions: KILL of <name> and
// <name>_migrate in PgBouncer, then end of the role's connections on the
// Postgres side. Returns the killed databases (noted before each KILL), which
// the caller must resume.
func (e *Engine) killSessions(ctx context.Context, conn *pgxpool.Conn, name string) ([]string, error) {
	if e.beforeStep != nil {
		e.beforeStep(stepKill)
	}
	var killed []string
	for _, db := range []string{name, name + MigrateSuffix} {
		killed = append(killed, db)
		if err := e.pooler.KillDatabase(ctx, db); err != nil {
			return killed, fmt.Errorf("%s (%s): %w", stepKill, db, err)
		}
	}
	if e.beforeStep != nil {
		e.beforeStep(stepTerminate)
	}
	// The explorer role too: its sessions took on the project.
	// Unless it owns a database: it is then another project (previous
	// version, see bootstrapExplorer), whose sessions are not cut.
	if _, err := conn.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
WHERE (usename = $1 OR (usename = $2 AND NOT (`+ownsDatabaseSQL("$2")+`)))
  AND pid <> pg_backend_pid()`, name, ExplorerRole(name)); err != nil {
		return killed, fmt.Errorf("%s: %w", stepTerminate, err)
	}
	return killed, nil
}

// step checks the caller's cancellation before a step, then calls the
// test hook.
func (e *Engine) step(ctx context.Context, label string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("canceled before \"%s\": %w", label, err)
	}
	if e.beforeStep != nil {
		e.beforeStep(label)
	}
	return nil
}

// Delete deletes project name: connections cut in PgBouncer (KILL of
// <name> and <name>_migrate), database (DROP DATABASE ... WITH (FORCE)), role, then
// migration alias. Only Basalith projects are accepted (see
// checkProject).
//
// The cancellation of ctx is taken into account before the KILLs and before DROP
// DATABASE. Once the database is dropped, Delete goes all the way: stopping there
// would leave a role without a database, which Delete would then refuse (ErrNotAProject).
//
// After the KILLs, the killed databases are resumed (RESUME), whether Delete
// succeeds or not; on failure, the original error is returned.
//
// The project's role is marked (deletingComment) before DROP DATABASE. If
// another project keeps one of the roles locked beyond tenantLockTimeout,
// Delete fails with an error that invites a retry; the next
// deletion resumes at the roles (deletePending).
//
// With the cache module on, the cache user of the database goes last (see
// deleteCache). If Valkey does not answer, the database is still deleted and
// Delete returns ErrCacheDeletePending: the cache goes as soon as Valkey
// answers again.
func (e *Engine) Delete(ctx context.Context, name string) (err error) {
	wrap := func(err error) error { return fmt.Errorf("delete project %s: %w", name, err) }
	if err := checkName(name); err != nil {
		return err
	}
	if e.settings.Cache != nil {
		defer e.afterCache(ctx) // after unlock: the retry takes the lock
	}
	defer e.tables.invalidate(name)
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()

	pending, err := deletePending(opCtx, conn, name)
	if err != nil {
		return wrap(err)
	}
	if pending {
		// Previous deletion stopped after DROP DATABASE: the roles
		// and the alias remain.
		return e.finishDelete(opCtx, conn, wrap, name)
	}
	if err := checkProject(opCtx, conn, name); err != nil {
		// Neither database nor role: a stale alias line (previous deletion
		// interrupted) may remain. projects.ini belongs only to Basalith
		// and the name is valid: we remove it.
		if errors.Is(err, ErrProjectNotFound) {
			if rmErr := e.pooler.RemoveMigrateAlias(opCtx, name); rmErr != nil {
				err = errors.Join(err, fmt.Errorf("%s: %w", stepRemoveAlias, rmErr))
			}
		}
		return wrap(err)
	}
	// A superuser account would block deleteRoles: refused before touching anything.
	// An account that owns an object outside the database too: nothing is
	// touched, and the database stays (its accounts with it).
	accounts, supers, err := baseAccountRoles(opCtx, conn, name)
	if err != nil {
		return wrap(err)
	}
	if err := superAccountsErr(supers); err != nil {
		return wrap(err)
	}
	if err := accountsOwnedOutside(opCtx, conn, name, accounts); err != nil {
		return wrap(err)
	}

	// Databases killed in PgBouncer, noted before the KILL is sent, and resumed
	// (RESUME) at the end in all cases. A killed database stays paused: without
	// RESUME, any new client connection to this name would wait, including
	// to a future project of the same name (the <name> database goes through
	// PgBouncer's "*" entry, which keeps it after the deletion). The
	// <name>_migrate alias, on the other hand, disappears at RELOAD: its RESUME is then pointless.
	var killed []string
	defer func() {
		if len(killed) == 0 {
			return
		}
		if rErr := e.resume(ctx, killed); rErr != nil {
			if err == nil {
				err = wrap(fmt.Errorf("project deleted, but: %w", rErr))
			} else {
				err = errors.Join(err, rErr)
			}
		}
	}()

	if err := e.step(ctx, stepKill); err != nil {
		return wrap(err)
	}
	for _, db := range []string{name, name + MigrateSuffix} {
		killed = append(killed, db)
		if err := e.pooler.KillDatabase(opCtx, db); err != nil {
			return wrap(fmt.Errorf("%s (%s): %w", stepKill, db, err))
		}
	}

	ident := pgx.Identifier{name}.Sanitize()
	if err := e.step(ctx, stepDropDatabase); err != nil {
		return wrap(err)
	}
	// Marked before DROP DATABASE: if what follows fails, a new
	// deletion resumes there (deletePending).
	if err := e.markDeleting(opCtx, conn, name); err != nil {
		return wrap(fmt.Errorf("mark the role: %w", err))
	}
	if err := execLockBounded(opCtx, conn, "DROP DATABASE "+ident+" WITH (FORCE)"); err != nil {
		// The role that holds a lock on the database is named (a role
		// <name>.* outside Basalith, for example), never its password.
		err = withLockHolders(opCtx, conn, err, holderDatabase, name)
		if pgCode(err) == "55P03" {
			return wrap(fmt.Errorf("%s: another session holds a lock on the database, run the deletion again: %w", stepDropDatabase, err))
		}
		return wrap(fmt.Errorf("%s: %w", stepDropDatabase, err))
	}
	// No more cancellation from here (see above). The explorer
	// role no longer has any right on the database; a project from before
	// the explorer has none until the bootstrap has run (retireRole
	// ignores a missing role). A role to which another project granted
	// rights in its database stays, neutralized: the deletion goes all the way.
	// An explorer role left that way is taken over by Create; the
	// project's role, on the other hand, keeps the name taken (ErrProjectExists).
	return e.finishDelete(opCtx, conn, wrap, name)
}

// finishDelete: the roles and the alias (deleteRoles), then the cache.
func (e *Engine) finishDelete(ctx context.Context, conn *pgxpool.Conn, wrap func(error) error, name string) error {
	if err := e.deleteRoles(ctx, conn, wrap, name); err != nil {
		return err
	}
	if e.settings.Cache == nil {
		return nil
	}
	if err := e.deleteCache(ctx, name); err != nil {
		return wrap(err)
	}
	return nil
}

// deleteRoles finishes Delete, once the database is dropped: accounts of the database
// (baseAccountRoles, retireAccount), explorer role, project role,
// each in its own transaction, then alias. A role locked by another
// project beyond tenantLockTimeout makes Delete fail, the project's role
// still marked: a new deletion resumes here, remaining accounts
// included. A removed account is first deprived of login: if interrupted,
// the deletion leaves no account able to connect, except the one
// whose very deactivation failed (the error names it).
func (e *Engine) deleteRoles(ctx context.Context, conn *pgxpool.Conn, wrap func(error) error, name string) error {
	if e.beforeStep != nil {
		e.beforeStep(stepDropAccounts)
	}
	accounts, supers, err := baseAccountRoles(ctx, conn, name)
	if err != nil {
		return wrap(fmt.Errorf("%s: %w", stepDropAccounts, err))
	}
	var blocked []error
	for _, r := range accounts {
		if err := e.retireAccount(ctx, conn, name, r); err != nil {
			if errors.Is(err, ErrAccountManualFix) {
				blocked = append(blocked, err) // account not touched: the others first
				continue
			}
			return wrap(fmt.Errorf("%s: %w", stepDropAccounts,
				withLockHolders(ctx, conn, err, holderRole, r)))
		}
	}
	// The other accounts are removed; a superuser or an account to fix by
	// hand stops what follows (project role still marked: the deletion
	// resumes here).
	if err := errors.Join(append(blocked, superAccountsErr(supers))...); err != nil {
		return wrap(fmt.Errorf("%s: %w", stepDropAccounts, err))
	}
	if e.beforeStep != nil {
		e.beforeStep(stepDropRole)
	}
	for _, r := range []string{ExplorerRole(name), name} {
		if err := e.retireRole(ctx, conn, r); err != nil {
			return wrap(fmt.Errorf("%s: %w", stepDropRole,
				withLockHolders(ctx, conn, err, holderRole, r)))
		}
	}
	if e.beforeStep != nil {
		e.beforeStep(stepRemoveAlias)
	}
	if err := e.pooler.RemoveMigrateAlias(ctx, name); err != nil {
		return wrap(fmt.Errorf("%s: %w", stepRemoveAlias, err))
	}
	return nil
}

// deletePending: role name remains, marked deletingComment, without its database.
func deletePending(ctx context.Context, conn *pgxpool.Conn, name string) (bool, error) {
	var pending bool
	err := conn.QueryRow(ctx, `
SELECT NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)
   AND EXISTS (SELECT 1 FROM pg_roles r WHERE r.rolname = $1 AND NOT r.rolsuper
                  AND shobj_description(r.oid, 'pg_authid') = $2)`, name, deletingComment).Scan(&pending)
	if err != nil {
		return false, fmt.Errorf("check a deletion in progress: %w", err)
	}
	return pending, nil
}

// resume resumes the killed databases on a best-effort basis, with a fresh context.
func (e *Engine) resume(ctx context.Context, dbs []string) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	var errs []error
	for _, db := range dbs {
		if err := e.pooler.ResumeDatabase(rctx, db); err != nil {
			errs = append(errs, fmt.Errorf("resume %s in PgBouncer: %w", db, err))
		}
	}
	return errors.Join(errs...)
}
