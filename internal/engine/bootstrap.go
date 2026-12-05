package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const authRole = "pgbouncer_auth"

// tenantLockTimeout bounds the wait for a lock a project can hold
// (a transaction left open on its database, on a role...): during
// bootstrap, the deletion of a project, the cancellation of a creation and the
// takeover of an orphan explorer role. Replaceable in tests.
var tenantLockTimeout = 10 * time.Second

// neutralizeLockTimeout bounds the neutralization of a role (neutralizeRole),
// which usually follows a first wait of tenantLockTimeout: no
// second long wait.
var neutralizeLockTimeout = time.Second

// explorerPrefix: prefix of the explorer login roles, one per
// project. The basalith_x_<project> role has no right of its own: it is a member of its
// project's role only, with SET but without INHERIT, and has CONNECT on its project's
// database only, so it does nothing but take on that project (SET ROLE). A RESET ROLE
// run by the project's code therefore returns only that role: not a superuser, and no
// access to another project.
const explorerPrefix = "basalith_x_"

// legacyExplorerRole: single role of the previous version, a member of all
// projects; Bootstrap drops it.
const legacyExplorerRole = "basalith_explorer"

// ExplorerRole returns the explorer login role for the project
// (name already validated: 11 + 41 characters, under Postgres' limit of 63).
func ExplorerRole(project string) string { return explorerPrefix + project }

// ExplorerConnLimit: at most this many simultaneous connections per explorer role.
const ExplorerConnLimit = 10

// explorerAttrs: pinned attributes of the explorer roles.
var explorerAttrs = "LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT CONNECTION LIMIT " + strconv.Itoa(ExplorerConnLimit) + " VALID UNTIL 'infinity'"

// explorerGrantSQL: the membership of the explorer role in the project role.
func explorerGrantSQL(project string) string {
	return "GRANT " + pgx.Identifier{project}.Sanitize() + " TO " + pgx.Identifier{ExplorerRole(project)}.Sanitize() +
		" WITH INHERIT FALSE, SET TRUE"
}

// Secrets: passwords of the internal roles that Basalith sets in Postgres.
type Secrets struct {
	// AuthPassword: pgbouncer_auth, shared with PgBouncer (BASALITH_AUTH_PASSWORD).
	AuthPassword string
	// ExplorerPassword: explorer roles, basalith_x_<project>, all the
	// same (BASALITH_EXPLORER_PASSWORD).
	ExplorerPassword string
}

// roleAttrs: pinned attributes of the pgbouncer_auth role, at creation and
// at every bootstrap.
const roleAttrs = "LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS"

// Bootstrap prepares Postgres: pgbouncer_auth role, pgbouncer.get_auth
// function (which never returns a superuser or an internal role,
// prefixed basalith_ or pgbouncer_, except the role of a project from the previous
// version that had such a name: owner of the database marked with the same
// name, see bootstrapExplorer), closing CONNECT on the system databases
// and the explorer role of each existing project (see explorerPrefix and
// bootstrapExplorer). Idempotent and safe in parallel: everything runs in one
// transaction, under the projects lock. No project can make it
// fail: what a project blocks is logged (slog.Default) and worked around.
//
// The password of an existing pgbouncer_auth role is never rewritten: it
// is only compared with AuthPassword (ErrAuthPasswordMismatch if it differs).
// A stale value of BASALITH_AUTH_PASSWORD would otherwise deprive PgBouncer of
// its auth_query, and so every application connection. That of the
// explorer roles, which only Basalith uses, is reset to
// ExplorerPassword.
func Bootstrap(ctx context.Context, admin *pgxpool.Pool, secrets Secrets) error {
	return bootstrap(ctx, admin, secrets, slog.Default())
}

func bootstrap(ctx context.Context, admin *pgxpool.Pool, secrets Secrets, log *slog.Logger) (err error) {
	authPassword := secrets.AuthPassword
	if authPassword == "" {
		return errors.New("bootstrap: pgbouncer_auth password is empty")
	}
	if secrets.ExplorerPassword == "" {
		return errors.New("bootstrap: explorer roles password is empty (BASALITH_EXPLORER_PASSWORD)")
	}
	// scrub removes the two secrets from each message.
	scrub := func(err error) error { return redact(err, authPassword, secrets.ExplorerPassword) }
	role := pgx.Identifier{authRole}.Sanitize()

	tx, err := admin.Begin(ctx)
	if err != nil {
		return fmt.Errorf("bootstrap: transaction: %w", scrub(err))
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	// Same key as the project operations: serializes concurrent
	// bootstraps (CREATE ROLE, CREATE OR REPLACE FUNCTION, GRANT...).
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
		return fmt.Errorf("bootstrap: lock: %w", scrub(err))
	}
	if err := setLockTimeout(ctx, tx, tenantLockTimeout); err != nil {
		return fmt.Errorf("bootstrap: lock_timeout: %w", scrub(err))
	}

	var db string
	if err := tx.QueryRow(ctx, `SELECT current_database()`).Scan(&db); err != nil {
		return fmt.Errorf("bootstrap: current database: %w", scrub(err))
	}
	if db != "postgres" {
		return fmt.Errorf("bootstrap: the admin DSN must target the postgres database (PgBouncer's auth_dbname), not %q", db)
	}

	var exists bool
	var stored *string
	err = tx.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = $1`, authRole).Scan(&stored)
	switch {
	case err == nil:
		exists = true
	case errors.Is(err, pgx.ErrNoRows):
		err = nil
	default:
		return fmt.Errorf("bootstrap: read role %s: %w", authRole, scrub(err))
	}

	if exists {
		if stored == nil {
			return fmt.Errorf("bootstrap: %w (the role has no password)", ErrAuthPasswordMismatch)
		}
		match, ok, merr := scramMatches(*stored, authPassword)
		switch {
		case merr != nil:
			return fmt.Errorf("bootstrap: %w", merr)
		case !ok:
			return fmt.Errorf("bootstrap: %w (role password is not SCRAM-SHA-256)", ErrAuthPasswordMismatch)
		case !match:
			return fmt.Errorf("bootstrap: %w", ErrAuthPasswordMismatch)
		}
		if _, err := tx.Exec(ctx, "ALTER ROLE "+role+" WITH "+roleAttrs); err != nil {
			return fmt.Errorf("bootstrap: attributes of role %s: %w", authRole, scrub(err))
		}
	} else {
		literal, err := scramLiteral(authPassword)
		if err != nil {
			return fmt.Errorf("bootstrap: %w", err)
		}
		// Only the SCRAM verifier appears in the statement, never the
		// password; errors are redacted all the same.
		if _, err := tx.Exec(ctx, "CREATE ROLE "+role+" WITH "+roleAttrs+" PASSWORD "+literal); err != nil {
			return fmt.Errorf("bootstrap: create role %s: %w", authRole, scrub(err))
		}
	}

	fn := "pgbouncer.get_auth(text)"
	stmts := []string{
		`CREATE SCHEMA IF NOT EXISTS pgbouncer`,
		`CREATE OR REPLACE FUNCTION pgbouncer.get_auth(p_usename text)
RETURNS TABLE(usename name, passwd text)
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog AS
$$ SELECT a.rolname, a.rolpassword FROM pg_authid a
   WHERE a.rolname = p_usename AND a.rolcanlogin AND NOT a.rolsuper
     AND a.rolname NOT IN ('pgbouncer_auth', 'pgbouncer_admin')
     AND (NOT (starts_with(a.rolname, 'basalith_') OR starts_with(a.rolname, 'pgbouncer_'))
          OR EXISTS (SELECT 1 FROM pg_database d WHERE d.datname = a.rolname AND d.datdba = a.oid
                       AND shobj_description(d.oid, 'pg_database') = '` + projectComment + `')) $$`,
		`REVOKE ALL ON SCHEMA pgbouncer FROM PUBLIC`,
		`GRANT USAGE ON SCHEMA pgbouncer TO ` + role,
		`REVOKE ALL ON FUNCTION ` + fn + ` FROM PUBLIC`,
		`GRANT EXECUTE ON FUNCTION ` + fn + ` TO ` + role,
		`REVOKE CONNECT ON DATABASE postgres FROM PUBLIC`,
		`REVOKE CONNECT ON DATABASE template1 FROM PUBLIC`,
		`GRANT CONNECT ON DATABASE postgres TO ` + role,
	}
	for _, q := range stmts {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("bootstrap: %s: %w", firstLine(q), scrub(err))
		}
	}
	if err := bootstrapExplorer(ctx, tx, secrets.ExplorerPassword, scrub, log); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("bootstrap: commit: %w", scrub(err))
	}
	return nil
}

// bootstrapExplorer drops the global role of the previous version and the
// explorer roles without a project, then, for each project, creates or resets
// basalith_x_<project> (see ensureExplorerRole).
//
// No project must be able to prevent the bootstrap, so the startup of the
// console and of the CLI, or touch another project's explorer: each
// role is handled in a savepoint. An error that comes from a
// project (lock held, row modified at the same time...) is logged, and
// only that project's explorer role is neutralized (neutralizeRole).
// Only an infrastructure error (see infraError) stops the bootstrap.
func bootstrapExplorer(ctx context.Context, tx pgx.Tx, password string, scrub func(error) error, log *slog.Logger) error {
	fail := func(what string, err error) error {
		return fmt.Errorf("bootstrap: explorer roles: %s: %w", what, scrub(err))
	}

	rows, err := tx.Query(ctx, `
SELECT d.datname::text FROM pg_catalog.pg_database d
  JOIN pg_catalog.pg_roles r ON r.oid = d.datdba
 WHERE r.rolname = d.datname AND NOT r.rolsuper
   AND pg_catalog.shobj_description(d.oid, 'pg_database') = $1`, projectComment)
	if err != nil {
		return fail("list the projects", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fail("list the projects", err)
	}
	projects := map[string]bool{}
	for _, n := range names {
		if err := ValidateProjectName(n); err != nil {
			// Project of the previous version, with a name now reserved: its
			// applications work (get_auth serves it), the explorer does not.
			log.Warn("bootstrap: existing project with a name now reserved: its applications work, but the explorer does not open it; restore it under another name (basalith restore --into) to explore it", "project", n)
			continue
		}
		projects[n] = true
	}

	// A role owning a database is a project's (or that of a database
	// created outside Basalith), never an explorer role: it is neither
	// dropped nor neutralized, and no project takes it for its
	// explorer (project basalith_x_foo of the previous version, and project foo).
	rows, err = tx.Query(ctx, `
SELECT DISTINCT r.rolname::text FROM pg_catalog.pg_database d
  JOIN pg_catalog.pg_roles r ON r.oid = d.datdba`)
	if err != nil {
		return fail("list the database owners", err)
	}
	ownerList, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fail("list the database owners", err)
	}
	owners := map[string]bool{}
	for _, o := range ownerList {
		owners[o] = true
	}

	// Roles to drop: the global role, and any basalith_x_* without a project. The
	// prefix is reserved to Basalith (ValidateProjectName). DROP OWNED may
	// wait for a lock of another project (row of its database, if it granted
	// a right to the role): at worst tenantLockTimeout, then the orphan role,
	// which serves no project, is only neutralized.
	rows, err = tx.Query(ctx, `
SELECT rolname::text FROM pg_catalog.pg_roles
 WHERE rolname = $1 OR pg_catalog.starts_with(rolname, $2)`, legacyExplorerRole, explorerPrefix)
	if err != nil {
		return fail("list the roles", err)
	}
	existing, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fail("list the roles", err)
	}
	have := map[string]bool{}
	for _, r := range existing {
		if owners[r] {
			continue
		}
		project, isX := strings.CutPrefix(r, explorerPrefix)
		if isX && projects[project] {
			have[r] = true
			continue
		}
		dropErr, err := retireRole(ctx, tx, r, log, scrub)
		if err != nil {
			return fail("drop "+r, err)
		}
		if dropErr != nil {
			log.Warn("bootstrap: orphan explorer role kept, neutralized", "role", r, "err", scrub(dropErr))
		}
	}

	for _, p := range names {
		if !projects[p] {
			continue
		}
		x := ExplorerRole(p)
		if owners[x] {
			log.Warn("bootstrap: explorer role not created: its name is that of another project; restore that project under another name (basalith restore --into) to explore it", "project", p, "role", x)
			continue
		}
		var tenantErr error
		for range 2 { // one new attempt on retryable
			tenantErr, err = inSavepoint(ctx, tx, func(sp pgx.Tx) error {
				return ensureExplorerRole(ctx, sp, p, password, have[x])
			})
			if err != nil {
				return fail(x, err)
			}
			if !retryable(tenantErr) {
				break
			}
		}
		if tenantErr == nil {
			continue
		}
		if !have[x] { // nothing to neutralize: the creation was canceled
			log.Warn("bootstrap: explorer role not created", "project", p, "err", scrub(tenantErr))
			continue
		}
		log.Warn("bootstrap: explorer role not reset, neutralized", "project", p, "err", scrub(tenantErr))
		if err := neutralizeRole(ctx, tx, x, log, scrub); err != nil {
			return fail("neutralize "+x, err)
		}
	}
	return nil
}

// inSavepoint runs fn in a savepoint of tx. If fn fails, the
// savepoint is rolled back; the error is returned first (error
// due to a project, tx stays usable) or second (infrastructure error,
// see infraError, or rollback failed: tx is lost).
func inSavepoint(ctx context.Context, tx pgx.Tx, fn func(pgx.Tx) error) (tenantErr, err error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if ferr := fn(sp); ferr != nil {
		if rbErr := sp.Rollback(ctx); rbErr != nil {
			return nil, errors.Join(ferr, rbErr)
		}
		if infraError(ctx, ferr) {
			return nil, ferr
		}
		return ferr, nil
	}
	return nil, sp.Commit(ctx)
}

// infraError: the error comes from the infrastructure (cancellation or timeout of
// the caller, non-Postgres error including lost connection, server
// shutdown 57P01 to 57P03, classes 08, 53 and 58). Any other SQLSTATE is
// attributed to the project: a project can cause many, including XX000
// ("tuple concurrently updated", by modifying its database's row while
// it is being written), 40001, 40P01 or 55P03.
func infraError(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return true
	}
	code := pgCode(err)
	if code == "" {
		return true
	}
	switch code {
	case "57P01", "57P02", "57P03": // admin_shutdown, crash_shutdown, cannot_connect_now
		return true
	}
	switch code[:2] {
	case "08", "53", "58":
		return true
	}
	return false
}

// retryable: an error a second attempt can clear (concurrent modification,
// serialization failure).
func retryable(err error) bool {
	switch pgCode(err) {
	case "XX000", "40001":
		return true
	}
	return false
}

// setLockTimeout sets lock_timeout for the rest of transaction q.
func setLockTimeout(ctx context.Context, q pgx.Tx, d time.Duration) error {
	_, err := q.Exec(ctx, `SELECT pg_catalog.set_config('lock_timeout', $1, true)`, fmt.Sprintf("%dms", d.Milliseconds()))
	return err
}

// withLockTimeout runs fn under lock_timeout d, then restores the previous
// value. To call inside a savepoint: if it is rolled back, the
// setting is too.
func withLockTimeout(ctx context.Context, q pgx.Tx, d time.Duration, fn func() error) error {
	var prev string
	if err := q.QueryRow(ctx, `SELECT pg_catalog.current_setting('lock_timeout')`).Scan(&prev); err != nil {
		return err
	}
	if err := setLockTimeout(ctx, q, d); err != nil {
		return err
	}
	if err := fn(); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `SELECT pg_catalog.set_config('lock_timeout', $1, true)`, prev)
	return err
}

// retireRole drops role (an explorer role or the role of a project whose database
// is already dropped): DROP OWNED removes its rights on the databases and the
// objects of the postgres database, DROP ROLE its memberships. A missing role is
// ignored. If the drop fails, the error is returned first (dropErr)
// and the role is neutralized (neutralizeRole). This is expected when another
// project granted it a right in its database, which DROP OWNED does not see
// from the postgres database (2BP01), or holds a transaction that targets it
// (55P03 after lock_timeout). err signals an infrastructure error.
func retireRole(ctx context.Context, tx pgx.Tx, role string, log *slog.Logger, scrub func(error) error) (dropErr, err error) {
	// An explorer role (prefix basalith_) never owns a database:
	// if it owns one, it is the role of a project of the previous version with a
	// name now reserved (basalith_x_foo for project foo): never dropped.
	if strings.HasPrefix(role, "basalith_") {
		var owner bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_database d
  JOIN pg_catalog.pg_roles r ON r.oid = d.datdba WHERE r.rolname = $1)`, role).Scan(&owner); err != nil {
			return nil, err
		}
		if owner {
			log.Warn("role kept: it owns a database, it is a project's role", "role", role)
			return nil, nil
		}
	}
	ident := pgx.Identifier{role}.Sanitize()
	dropErr, err = inSavepoint(ctx, tx, func(sp pgx.Tx) error {
		for _, s := range []string{"DROP OWNED BY " + ident, "DROP ROLE " + ident} {
			if _, err := sp.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || dropErr == nil || pgCode(dropErr) == "42704" { // undefined_object: already absent
		return nil, err
	}
	return dropErr, neutralizeRole(ctx, tx, role, log, scrub)
}

// neutralizeRole removes from role every way to act: no more membership
// in either direction (pg_auth_members, which no project can
// write or lock), then NOLOGIN without a password. Only the role
// itself can hold a lock on its pg_authid row (ALTER ROLE ...
// PASSWORD in an open transaction): this step has its own
// short lock_timeout (neutralizeLockTimeout). Its rights on the databases and
// its parameters stay: without a login, they have no effect. Each step
// has its savepoint; a failure caused by a project is logged, only
// an infrastructure error is returned.
func neutralizeRole(ctx context.Context, tx pgx.Tx, role string, log *slog.Logger, scrub func(error) error) error {
	ident := pgx.Identifier{role}.Sanitize()
	steps := []struct {
		what string
		fn   func(pgx.Tx) error
	}{
		{"memberships", func(sp pgx.Tx) error { return revokeMemberships(ctx, sp, role, "") }},
		{"login", func(sp pgx.Tx) error {
			return withLockTimeout(ctx, sp, neutralizeLockTimeout, func() error {
				_, err := sp.Exec(ctx, "ALTER ROLE "+ident+" WITH NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT PASSWORD NULL")
				return err
			})
		}},
	}
	for _, s := range steps {
		tenantErr, err := inSavepoint(ctx, tx, s.fn)
		if err != nil {
			return err
		}
		if tenantErr != nil {
			log.Error("role badly neutralized", "role", role, "step", s.what, "err", scrub(tenantErr))
		}
	}
	return nil
}

// resetSettings removes the parameters of role (ALTER ROLE ... SET), global and
// per database.
func resetSettings(ctx context.Context, q pgx.Tx, role string) error {
	ident := pgx.Identifier{role}.Sanitize()
	rows, err := q.Query(ctx, `
SELECT s.setdatabase = 0, d.datname::text FROM pg_catalog.pg_db_role_setting s
  LEFT JOIN pg_catalog.pg_database d ON d.oid = s.setdatabase
 WHERE s.setrole = (SELECT oid FROM pg_catalog.pg_roles WHERE rolname = $1)`, role)
	if err != nil {
		return err
	}
	type setting struct {
		global bool
		db     *string
	}
	settings, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (setting, error) {
		var s setting
		err := r.Scan(&s.global, &s.db)
		return s, err
	})
	if err != nil {
		return err
	}
	for _, s := range settings {
		stmt := "ALTER ROLE " + ident + " RESET ALL"
		switch {
		case s.global:
		case s.db != nil:
			stmt = "ALTER ROLE " + ident + " IN DATABASE " + pgx.Identifier{*s.db}.Sanitize() + " RESET ALL"
		default:
			continue
		}
		if _, err := q.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}
	return nil
}

// revokeMemberships removes every membership of role in another role, except
// "keep, SET, without INHERIT or ADMIN" (empty keep: none), and every member of
// role. With CASCADE: what role passed on must not block the removal.
func revokeMemberships(ctx context.Context, q pgx.Tx, role, keep string) error {
	rows, err := q.Query(ctx, `
SELECT r.rolname::text, u.rolname::text, g.rolname::text,
       m.admin_option, m.inherit_option, m.set_option
  FROM pg_catalog.pg_auth_members m
  JOIN pg_catalog.pg_roles r ON r.oid = m.roleid
  JOIN pg_catalog.pg_roles u ON u.oid = m.member
  JOIN pg_catalog.pg_roles g ON g.oid = m.grantor
 WHERE $1 IN (r.rolname, u.rolname)`, role)
	if err != nil {
		return err
	}
	type grant struct {
		role, member, grantor string
		admin, inherit, set   bool
	}
	grants, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (grant, error) {
		var g grant
		err := r.Scan(&g.role, &g.member, &g.grantor, &g.admin, &g.inherit, &g.set)
		return g, err
	})
	if err != nil {
		return err
	}
	for _, g := range grants {
		if keep != "" && g.member == role && g.role == keep && !g.admin && !g.inherit && g.set {
			continue
		}
		stmt := "REVOKE " + pgx.Identifier{g.role}.Sanitize() + " FROM " + pgx.Identifier{g.member}.Sanitize() +
			" GRANTED BY " + pgx.Identifier{g.grantor}.Sanitize() + " CASCADE"
		if _, err := q.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}
	return nil
}

// repairDatabaseACL brings the rights of role on db, its project's database,
// back to CONNECT only, granted by the owner, without GRANT OPTION. If that
// is already the case, nothing is written: the db row in pg_database, which the
// project can lock, is touched only for a repair.
//
// As superuser, REVOKE acts as the owner and removes only what the
// owner granted; GRANTED BY accepts, for an object, only the current
// user. A right granted by a third party (to whom the project gave GRANT
// OPTION on its database) is therefore removed as the role that granted it: SET
// LOCAL ROLE, no project code runs during a REVOKE. All of it with
// CASCADE, for what role passed on with its own GRANT OPTION.
func repairDatabaseACL(ctx context.Context, q pgx.Tx, db, role string) error {
	rows, err := q.Query(ctx, `
SELECT g.rolname::text, a.grantor = d.datdba, a.privilege_type, a.is_grantable
  FROM pg_catalog.pg_database d, pg_catalog.aclexplode(d.datacl) a, pg_catalog.pg_roles g
 WHERE d.datname = $1 AND g.oid = a.grantor
   AND a.grantee = (SELECT oid FROM pg_catalog.pg_roles WHERE rolname = $2)`, db, role)
	if err != nil {
		return err
	}
	type entry struct {
		grantor   string
		owner     bool
		privilege string
		grantable bool
	}
	entries, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (entry, error) {
		var en entry
		err := r.Scan(&en.grantor, &en.owner, &en.privilege, &en.grantable)
		return en, err
	})
	if err != nil {
		return err
	}
	if len(entries) == 1 && entries[0].owner && entries[0].privilege == "CONNECT" && !entries[0].grantable {
		return nil
	}
	dbIdent, ident := pgx.Identifier{db}.Sanitize(), pgx.Identifier{role}.Sanitize()
	revoke := "REVOKE ALL ON DATABASE " + dbIdent + " FROM " + ident + " CASCADE"
	var stmts []string
	seen := map[string]bool{}
	owner := false
	for _, en := range entries {
		if en.owner {
			owner = true
			continue
		}
		if !seen[en.grantor] {
			seen[en.grantor] = true
			stmts = append(stmts, "SET LOCAL ROLE "+pgx.Identifier{en.grantor}.Sanitize(), revoke, "RESET ROLE")
		}
	}
	if owner {
		stmts = append(stmts, revoke)
	}
	stmts = append(stmts, "GRANT CONNECT ON DATABASE "+dbIdent+" TO "+ident)
	for _, s := range stmts {
		if _, err := q.Exec(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	return nil
}

// ensureExplorerRole creates or resets basalith_x_<project>: attributes and
// password, parameters (global and per database), memberships in both directions
// (only one kept, to the project), CONNECT on the project's database.
//
// The role's rights on other databases or on objects, which another project
// may have granted it, stay in place: the explorer connects only to its
// project's database, projects are NOCREATEROLE (they cannot grant
// any membership) and no unsafe extension (dblink...) can be installed.
// These rights therefore have no effect; removing them would make the reset wait on
// locks the other project holds (the row of its database).
//
// No step waits for a lock another project can hold:
//   - the role's row in pg_authid: only the role itself modifies it
//     (ALTER ROLE ... PASSWORD), so the project; ALTER ROLE takes no
//     lock on the role object (which a GRANT from another project to the role takes as
//     AccessShare);
//   - pg_db_role_setting of the role: only the role writes it; ALTER ROLE ... IN
//     DATABASE d takes an AccessShare lock on the database, which only DROP
//     DATABASE, RENAME and SET TABLESPACE conflict with, and no project can
//     hold it (NOCREATEDB, connected to its own database only, which it can neither
//     drop nor move);
//   - pg_auth_members: no project writes it (NOCREATEROLE, without ADMIN);
//   - the row of the project's database (repairDatabaseACL, only if it is
//     to be repaired): the project, or a role to which it itself opened its database.
func ensureExplorerRole(ctx context.Context, q pgx.Tx, project, password string, exists bool) error {
	name := ExplorerRole(project)
	role := pgx.Identifier{name}.Sanitize()
	keep := false
	if exists {
		var stored *string
		if err := q.QueryRow(ctx, `SELECT rolpassword FROM pg_catalog.pg_authid WHERE rolname = $1`, name).Scan(&stored); err != nil {
			return err
		}
		if stored != nil {
			// An unreadable verifier is rewritten, without error.
			match, ok, err := scramMatches(*stored, password)
			keep = err == nil && ok && match
		}
	}
	stmt := "ALTER ROLE " + role + " WITH " + explorerAttrs
	if !exists {
		stmt = "CREATE ROLE " + role + " WITH " + explorerAttrs
	}
	if !keep {
		literal, err := scramLiteral(password)
		if err != nil {
			return err
		}
		stmt += " PASSWORD " + literal // SCRAM verifier only
	}
	if _, err := q.Exec(ctx, stmt); err != nil {
		return err
	}
	if err := resetSettings(ctx, q, name); err != nil {
		return err
	}
	if err := revokeMemberships(ctx, q, name, project); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, explorerGrantSQL(project)); err != nil {
		return fmt.Errorf("%s: %w", explorerGrantSQL(project), err)
	}
	return repairDatabaseACL(ctx, q, project, name)
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// redact keeps only the server message of the error, without the passwords.
func redact(err error, secrets ...string) error {
	var pgErr *pgconn.PgError
	msg := err.Error()
	if errors.As(err, &pgErr) {
		msg = pgErr.Message
	}
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "***")
		}
	}
	return errors.New(msg)
}

// sessionExecer: a connection that keeps its session settings between two
// statements (*pgx.Conn, *pgxpool.Conn).
type sessionExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// execLockBounded runs sql, which cannot run in a transaction
// (DROP DATABASE), under lock_timeout tenantLockTimeout, then restores the
// session setting. A project can hold a lock on another's database
// (ALTER ROLE <it> IN DATABASE <other> SET ... in an open
// transaction): without a bound, the deletion would wait opTimeout while holding the
// global projects lock.
func execLockBounded(ctx context.Context, c sessionExecer, sql string) error {
	if _, err := c.Exec(ctx, `SELECT pg_catalog.set_config('lock_timeout', $1, false)`,
		fmt.Sprintf("%dms", tenantLockTimeout.Milliseconds())); err != nil {
		return err
	}
	_, err := c.Exec(ctx, sql)
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, rerr := c.Exec(rctx, `RESET lock_timeout`); rerr != nil && err == nil {
		err = rerr
	}
	return err
}

// poolExecLockBounded: execLockBounded on a connection borrowed from the pool.
func (e *Engine) poolExecLockBounded(ctx context.Context, sql string) error {
	c, err := e.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	return execLockBounded(ctx, c, sql)
}
