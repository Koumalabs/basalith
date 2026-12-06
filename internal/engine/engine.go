package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Engine creates and manages the projects of a Postgres server.
type Engine struct {
	pool     *pgxpool.Pool
	connCfg  *pgx.ConnConfig // admin configuration, copied to open a given database
	pooler   Pooler
	settings Settings
	// explorerPassword: password of the basalith_x_<project> roles (ConnectProject).
	explorerPassword string
	log              *slog.Logger

	// Table count per project, kept for tableCountTTL (see tablecache.go).
	tables tableCache

	// PgBouncer console outages seen by Pool (spaced-out log).
	outageOnce sync.Once
	outage     *OutageLog

	// What the engine knows of Valkey (cache module), see cache.go.
	cache cacheState

	// Replaceable in tests.
	now         func() time.Time // clock of the count cache; nil means time.Now
	newPassword func() (string, error)
	beforeStep  func(step string) // called right before each step of Create, Delete, ResetPassword and of the accounts
	// called by List right before counting the tables of a database
	beforeCountTables func(db string)
	// called by Replace before each step of the swap; an error simulates a failure
	swapHook func(step string) error
	// called by Replace before each rename attempt, once the sessions are ended
	beforeRename          func(attempt int)
	beforeExplorerConnect func()
}

// localeRe: an ICU locale ("en-US", "fr-FR", "und-u-ks-level2"...); nothing
// that could escape the string literal it is inserted in.
var localeRe = regexp.MustCompile(`^[A-Za-z0-9@=;_-]{1,64}$`)

// Open connects as administrator, bootstraps Postgres (see Bootstrap) and
// returns an engine ready to use. Close must be called afterwards.
func Open(ctx context.Context, adminDSN string, secrets Secrets, pooler Pooler, s Settings) (*Engine, error) {
	if pooler == nil {
		return nil, errors.New("open the engine: pooler missing")
	}
	if !localeRe.MatchString(s.ICULocale) {
		return nil, fmt.Errorf("open the engine: invalid ICU locale %q", s.ICULocale)
	}
	cfg, err := pgxpool.ParseConfig(adminDSN)
	if err != nil {
		// The pgx message may repeat the DSN, password included.
		return nil, errors.New("open the engine: invalid admin DSN")
	}
	withConnectTimeout(&cfg.ConnConfig.Config)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open the engine: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("open the engine: admin connection: %w", err)
	}
	log := s.Logger
	if log == nil {
		log = slog.Default()
	}
	if err := bootstrap(ctx, pool, secrets, log); err != nil {
		pool.Close()
		return nil, err
	}
	e := &Engine{
		pool:        pool,
		connCfg:     cfg.ConnConfig.Copy(),
		pooler:      pooler,
		settings:    s,
		newPassword: GeneratePassword,

		explorerPassword: secrets.ExplorerPassword,
		log:              log,
	}
	// The cache of databases deleted while Valkey did not answer. Bounded:
	// a cache outage never holds the console startup for long, and only
	// a pending delete makes it reach Valkey here.
	rctx, cancel := context.WithTimeout(ctx, startupCacheTimeout)
	defer cancel()
	e.retryCacheDeletes(rctx)
	return e, nil
}

// startupCacheTimeout bounds the pending cache deletes at Open.
const startupCacheTimeout = 5 * time.Second

// Close closes the admin connections.
func (e *Engine) Close() {
	e.pool.Close()
}

// pinnedSearchPath: search_path of every admin connection to a project
// database. The project role owns its database: it can set search_path there
// (ALTER DATABASE ... SET) and create functions or operators in public that
// shadow those of pg_catalog. Passed at connection startup, this setting
// wins over the database's.
const pinnedSearchPath = "pg_catalog, pg_temp"

// connectDB opens an admin connection (superuser) to database db, with
// search_path pinned (pinnedSearchPath) and role set to none (pinRole). The SQL
// that goes through it still qualifies system functions (pg_catalog.).
func (e *Engine) connectDB(ctx context.Context, db string) (*pgx.Conn, error) {
	cfg := e.connCfg.Copy()
	cfg.Database = db
	pinRole(cfg)
	cfg.RuntimeParams["search_path"] = pinnedSearchPath
	withConnectTimeout(&cfg.Config)
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := checkSessionUser(ctx, c, cfg.User); err != nil {
		closeQuietly(ctx, c)
		return nil, fmt.Errorf("admin connection to %s: %w", db, err)
	}
	return c, nil
}

// pinRole sets role to none at connection startup. The owner of a
// database can set ALTER DATABASE ... SET role = '<other>' on it; without this
// setting, which wins over the database's, every later connection to
// that database would run as that other role (for the superuser: any
// one).
func pinRole(cfg *pgx.ConnConfig) {
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["role"] = "none"
}

// checkSessionUser checks that the connection runs as its login
// role (current_user = session_user), and that this one is want.
// current_user and session_user are SQL keywords, not functions:
// nothing the project could have shadowed runs.
func checkSessionUser(ctx context.Context, c *pgx.Conn, want string) error {
	var current, session string
	if err := c.QueryRow(ctx, `SELECT current_user, session_user`).Scan(&current, &session); err != nil {
		return err
	}
	if current != session || session != want {
		return fmt.Errorf("the session runs as role %q (login %q): refused", current, session)
	}
	return nil
}

func closeQuietly(ctx context.Context, c *pgx.Conn) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	_ = c.Close(cctx)
}

// defaultConnectTimeout bounds how long a connection takes to establish when the DSN does not
// set connect_timeout: without it, an unreachable server would make
// callers wait until the system TCP timeout.
const defaultConnectTimeout = 10 * time.Second

func withConnectTimeout(c *pgconn.Config) {
	if c.ConnectTimeout == 0 {
		c.ConnectTimeout = defaultConnectTimeout
	}
}

// lockKey serializes project creations and deletions, including across
// several Basalith processes.
const lockKey int64 = 7022857781

// lock takes the advisory lock on a dedicated connection and returns that
// connection and the function that releases the lock; the latter must be called
// on all paths. The operation's statements go through that
// connection: callers waiting for the lock each hold a pool connection,
// which could otherwise run out and block the lock holder.
func (e *Engine) lock(ctx context.Context) (*pgxpool.Conn, func(), error) {
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("projects lock: connection: %w", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		// Connection in an uncertain state: close it, which releases any
		// session lock it may have obtained.
		_ = conn.Hijack().Close(context.WithoutCancel(ctx))
		return nil, nil, fmt.Errorf("projects lock: %w", err)
	}
	return conn, func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		var released bool
		if err := conn.QueryRow(uctx, `SELECT pg_advisory_unlock($1)`, lockKey).Scan(&released); err != nil || !released {
			_ = conn.Hijack().Close(uctx)
			return
		}
		conn.Release()
	}, nil
}

// ConnectProject opens a connection to the database of project name, as the
// project's role: what the connection does, it does with the project's rights.
//
// The connection is made as the project's explorer role,
// basalith_x_<name> (ExplorerRole), never as superuser, then switches to the
// project's role (SET ROLE). The project's code (trigger, function) can run
// RESET ROLE: it only gets back basalith_x_<name>, which has no rights
// of its own and cannot take on any other project. The checks (Basalith
// project, non-superuser role) go through the admin pool, in the
// postgres database, never in the project's database, whose search_path the
// project's role controls and can shadow the system functions.
//
// search_path takes the database default. statement_timeout is
// timeout; lock_timeout and idle_in_transaction_session_timeout are set
// to 5 s and 30 s. The caller closes the connection.
func (e *Engine) ConnectProject(ctx context.Context, name string, timeout time.Duration) (*pgx.Conn, error) {
	if err := ValidateProjectName(name); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("open project database %s: invalid execution timeout (%s), it must be positive", name, timeout)
	}
	if err := e.checkExplorable(ctx, name); err != nil {
		return nil, err
	}
	cfg := e.connCfg.Copy()
	cfg.Database = name
	cfg.User = ExplorerRole(name)
	cfg.Password = e.explorerPassword
	// Neither the project's role (ALTER DATABASE) nor the explorer's (ALTER
	// ROLE, after RESET ROLE) chooses the session's role.
	pinRole(cfg)
	withConnectTimeout(&cfg.Config)
	if e.beforeExplorerConnect != nil {
		e.beforeExplorerConnect()
	}
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil && pgCode(err) == "28P01" && e.repairExplorerPassword(ctx, name) {
		// The editor's text may have changed the role's password (RESET ROLE
		// then ALTER ROLE ... PASSWORD): it is restored, with a single new attempt.
		c, err = pgx.ConnectConfig(ctx, cfg)
	}
	if err != nil {
		switch pgCode(err) {
		case "3D000": // database dropped in the meantime
			return nil, fmt.Errorf("%w: %q", ErrProjectNotFound, name)
		case "42501": // CONNECT removed
			return nil, fmt.Errorf("open project database %s: %s does not have the CONNECT right on this database; restart the console, its bootstrap restores this right", name, ExplorerRole(name))
		case "53300": // connection limit (role or server): not a password repair
			return nil, fmt.Errorf("%w: %q", classifyTooManyConnections(err), name)
		case "28P01", "28000": // password refused, or role missing or without LOGIN
			return nil, e.explorerLoginRefused(ctx, name)
		}
		msg := err.Error()
		if e.explorerPassword != "" {
			msg = strings.ReplaceAll(msg, e.explorerPassword, "***")
		}
		return nil, fmt.Errorf("open project database %s: %s", name, msg)
	}
	if err := checkSessionUser(ctx, c, ExplorerRole(name)); err != nil {
		closeQuietly(ctx, c)
		return nil, fmt.Errorf("open project database %s: %w", name, err)
	}
	if err := setupProjectConn(ctx, c, name, timeout); err != nil {
		closeQuietly(ctx, c)
		return nil, err
	}
	return c, nil
}

// repairExplorerPassword restores the password of the explorer role
// (same SCRAM verifier as the bootstrap) if it exists and can log in,
// and says whether it is done. A missing or neutralized role is not touched.
func (e *Engine) repairExplorerPassword(ctx context.Context, name string) bool {
	x := ExplorerRole(name)
	var ok bool
	// A role owning a database is a project's role (see bootstrapExplorer): never touched.
	if err := e.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_roles r WHERE r.rolname = $1 AND r.rolcanlogin
   AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_database d WHERE d.datdba = r.oid))`, x).Scan(&ok); err != nil || !ok {
		return false
	}
	literal, err := scramLiteral(e.explorerPassword)
	if err != nil {
		return false
	}
	_, err = e.pool.Exec(ctx, "ALTER ROLE "+pgx.Identifier{x}.Sanitize()+" PASSWORD "+literal)
	return err == nil
}

// TerminateBackend ends session pid if it is a session of the explorer
// role of this project, on this project's database. Any other pid is
// ignored: the editor has no way to end another session.
func (e *Engine) TerminateBackend(ctx context.Context, project string, pid int) error {
	_, err := e.pool.Exec(ctx, `SELECT pg_catalog.pg_terminate_backend(pid) FROM pg_catalog.pg_stat_activity
WHERE pid = $1 AND usename = $2 AND datname = $3`, int32(pid), ExplorerRole(project), project)
	if err != nil {
		return fmt.Errorf("end session %d: %w", pid, err)
	}
	return nil
}

// explorerLoginRefused explains a refused login of the explorer
// role. Postgres answers the same to a wrong password and to a
// missing role: the project may have been deleted between the check and the
// connection (ErrProjectNotFound), or its explorer role removed or
// neutralized.
func (e *Engine) explorerLoginRefused(ctx context.Context, name string) error {
	if err := e.checkExplorable(ctx, name); err != nil {
		return err
	}
	x := ExplorerRole(name)
	var exists, login bool
	if err := e.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = $1),
       EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = $1 AND rolcanlogin)`, x).Scan(&exists, &login); err != nil {
		return fmt.Errorf("open project database %s: login of %s refused, and the check failed: %w", name, x, err)
	}
	switch {
	case !exists:
		return fmt.Errorf("open project database %s: role %s does not exist; restart the console, its bootstrap recreates it", name, x)
	case !login:
		return fmt.Errorf("open project database %s: role %s is neutralized (see the console log); restart the console, its bootstrap restores it", name, x)
	}
	return fmt.Errorf("open project database %s: password of %s refused; check BASALITH_EXPLORER_PASSWORD, then restart the console", name, x)
}

// checkExplorable checks, in the postgres database, that name is a Basalith
// project (same check as checkProject, without the lock).
func (e *Engine) checkExplorable(ctx context.Context, name string) error {
	var hasDB, hasRole, marked bool
	err := e.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_database WHERE datname = $1),
       EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = $1 AND NOT rolsuper),
       EXISTS (SELECT 1 FROM pg_catalog.pg_database d JOIN pg_catalog.pg_roles r ON r.oid = d.datdba
                WHERE d.datname = $1 AND r.rolname = $1
                  AND pg_catalog.shobj_description(d.oid, 'pg_database') = $2)`,
		name, projectComment).Scan(&hasDB, &hasRole, &marked)
	switch {
	case err != nil:
		return fmt.Errorf("check project %s: %w", name, err)
	case !hasDB || !hasRole:
		return fmt.Errorf("%w: %q", ErrProjectNotFound, name)
	case !marked:
		return fmt.Errorf("%w: %q", ErrNotAProject, name)
	}
	return nil
}

// setupProjectConn switches to the project's role and sets up the session. No
// function is called: nothing the project could have shadowed runs.
func setupProjectConn(ctx context.Context, c *pgx.Conn, name string, timeout time.Duration) error {
	for _, q := range []string{
		"SET ROLE " + pgx.Identifier{name}.Sanitize(),
		"SET search_path TO DEFAULT",
		fmt.Sprintf("SET statement_timeout = %d", timeout.Milliseconds()),
		"SET lock_timeout = '5s'",
		"SET idle_in_transaction_session_timeout = '30s'",
	} {
		if _, err := c.Exec(ctx, q); err != nil {
			return fmt.Errorf("set up the connection to project %s (%s): %w", name, firstLine(q), err)
		}
	}
	return nil
}

// classifyTooManyConnections tells apart the two causes of SQLSTATE 53300:
// the role limit ("too many connections for role") gives ErrExplorerBusy,
// any other (max_connections, reserved slots) ErrServerFull. The
// Postgres message is read only to sort, never returned.
func classifyTooManyConnections(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && strings.Contains(pgErr.Message, "too many connections for role") {
		return ErrExplorerBusy
	}
	return ErrServerFull
}
