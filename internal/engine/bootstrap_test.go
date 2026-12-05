package engine

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/testenv"
)

func bootstrapped(t *testing.T) (*testenv.Stack, *pgxpool.Pool, context.Context) {
	t.Helper()
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
	return s, pool, ctx
}

func viaPooler(s *testenv.Stack, user, password, db string) string {
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		user, url.QueryEscape(password), s.PoolerHost, s.PoolerPort, db)
}

func ping(ctx context.Context, dsn string) error {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return err
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.ConnectTimeout = 10 * time.Second
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer c.Close(ctx)
	var one int
	return c.QueryRow(ctx, "SELECT 1").Scan(&one)
}

func TestBootstrap_Idempotent(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	require.NoError(t, Bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
	require.NoError(t, Bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
}

func TestBootstrap_StoresScramVerifierOnly(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	var stored string
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT rolpassword FROM pg_authid WHERE rolname='pgbouncer_auth'`).Scan(&stored))
	require.True(t, strings.HasPrefix(stored, "SCRAM-SHA-256$4096:"), stored)
	require.NotContains(t, stored, s.AuthPassword)
}

func TestBootstrap_OrdinaryRoleConnectsThroughPooler(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	_, err := pool.Exec(ctx, `CREATE ROLE app_user LOGIN PASSWORD 'app-pass'`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `GRANT CONNECT ON DATABASE postgres TO app_user`)
	require.NoError(t, err)
	require.NoError(t, ping(ctx, viaPooler(s, "app_user", "app-pass", "postgres")))
}

func TestBootstrap_SuperuserRefusedByPooler(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	_, err := pool.Exec(ctx, `ALTER ROLE postgres PASSWORD 'su-pass'`)
	require.NoError(t, err)
	require.Error(t, ping(ctx, viaPooler(s, "postgres", "su-pass", "postgres")))
}

func TestBootstrap_OrdinaryRoleCannotConnectToTemplate1(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	_, err := pool.Exec(ctx, `CREATE ROLE app_user LOGIN PASSWORD 'app-pass'`)
	require.NoError(t, err)
	u, err := url.Parse(s.AdminDSN)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	direct := fmt.Sprintf("postgres://app_user:app-pass@%s:%d/template1?sslmode=disable", u.Hostname(), port)
	err = ping(ctx, direct)
	require.Error(t, err)
	require.Contains(t, err.Error(), "permission denied")
}

func TestBootstrap_GetAuthExcludesSuperusers(t *testing.T) {
	_, pool, ctx := bootstrapped(t)
	_, err := pool.Exec(ctx, `CREATE ROLE nologin_role PASSWORD 'x'`)
	require.NoError(t, err)
	var n int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM pgbouncer.get_auth('postgres') ga`).Scan(&n))
	require.Zero(t, n)
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM pgbouncer.get_auth('nologin_role')`).Scan(&n))
	require.Zero(t, n)
}

func TestBootstrap_ErrorDoesNotLeakPassword(t *testing.T) {
	_, pool, ctx := bootstrapped(t)
	pool.Close()
	err := Bootstrap(ctx, pool, Secrets{AuthPassword: "sup3r-secret-pw", ExplorerPassword: "expl0rer-secret-pw"})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "sup3r-secret-pw")
	require.NotContains(t, err.Error(), "expl0rer-secret-pw")
}

func TestPgBouncerPooler_ReloadMakesAliasUsable(t *testing.T) {
	s, _, ctx := bootstrapped(t)
	p := NewPgBouncerPooler(s.ProjectsFile, s.PoolerAdminDSN, s.BackendHost, s.BackendPort)
	require.NoError(t, p.AddMigrateAlias(ctx, "postgres"))

	cfg, err := pgx.ParseConfig(s.PoolerAdminDSN)
	require.NoError(t, err)
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	admin, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer admin.Close(ctx)

	modes := showDatabases(t, ctx, admin)
	require.Equal(t, "session", modes["postgres_migrate"])

	require.NoError(t, p.KillDatabase(ctx, "postgres_migrate"))
	require.NoError(t, p.KillDatabase(ctx, "does_not_exist"))
	require.Equal(t, int64(1), pausedOf(t, ctx, admin, "postgres_migrate"))
	require.NoError(t, p.ResumeDatabase(ctx, "postgres_migrate"))
	require.Equal(t, int64(0), pausedOf(t, ctx, admin, "postgres_migrate"))
	require.NoError(t, p.ResumeDatabase(ctx, "postgres_migrate"), "database already active")
	require.NoError(t, p.ResumeDatabase(ctx, "does_not_exist"))

	require.NoError(t, p.RemoveMigrateAlias(ctx, "postgres"))
	_, ok := showDatabases(t, ctx, admin)["postgres_migrate"]
	require.False(t, ok)
}

func showDatabases(t *testing.T, ctx context.Context, c *pgx.Conn) map[string]string {
	t.Helper()
	rows, err := c.Query(ctx, "SHOW DATABASES")
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		vals, err := rows.Values()
		require.NoError(t, err)
		var name, mode string
		for i, f := range rows.FieldDescriptions() {
			switch f.Name {
			case "name":
				name, _ = vals[i].(string)
			case "pool_mode":
				mode, _ = vals[i].(string)
			}
		}
		out[name] = mode
	}
	require.NoError(t, rows.Err())
	return out
}

func pausedOf(t *testing.T, ctx context.Context, c *pgx.Conn, db string) int64 {
	t.Helper()
	rows, err := c.Query(ctx, "SHOW DATABASES")
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		vals, err := rows.Values()
		require.NoError(t, err)
		var name string
		var paused int64 = -1
		for i, f := range rows.FieldDescriptions() {
			switch f.Name {
			case "name":
				name, _ = vals[i].(string)
			case "paused":
				switch v := vals[i].(type) {
				case int64:
					paused = v
				case int32:
					paused = int64(v)
				case string:
					paused, _ = strconv.ParseInt(v, 10, 64)
				}
			}
		}
		if name == db {
			return paused
		}
	}
	require.NoError(t, rows.Err())
	t.Fatalf("%s missing from SHOW DATABASES", db)
	return 0
}

// freshStack starts a stack without a bootstrap.
func freshStack(t *testing.T) (*testenv.Stack, *pgxpool.Pool, context.Context) {
	t.Helper()
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return s, pool, ctx
}

func authVerifier(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	var v string
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT coalesce(rolpassword, '') FROM pg_authid WHERE rolname = 'pgbouncer_auth'`).Scan(&v))
	return v
}

// The right password does not rewrite the verifier (same salt).
func TestBootstrap_KeepsExistingVerifier(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	before := authVerifier(t, ctx, pool)
	require.NoError(t, Bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
	require.Equal(t, before, authVerifier(t, ctx, pool))

	e, err := Open(ctx, s.AdminDSN, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword},
		NewPgBouncerPooler(s.ProjectsFile, s.PoolerAdminDSN, s.BackendHost, s.BackendPort), testSettings(s))
	require.NoError(t, err)
	e.Close()
	require.Equal(t, before, authVerifier(t, ctx, pool))
}

// A wrong password is refused without touching the role: PgBouncer
// keeps authenticating the applications.
func TestBootstrap_WrongPasswordRefused(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	before := authVerifier(t, ctx, pool)

	err := Bootstrap(ctx, pool, Secrets{AuthPassword: "wrong-auth-password", ExplorerPassword: s.ExplorerPassword})
	require.ErrorIs(t, err, ErrAuthPasswordMismatch)
	require.NotContains(t, err.Error(), "wrong-auth-password")
	require.NotContains(t, err.Error(), s.AuthPassword)

	_, err = Open(ctx, s.AdminDSN, Secrets{AuthPassword: "wrong-auth-password", ExplorerPassword: s.ExplorerPassword},
		NewPgBouncerPooler(s.ProjectsFile, s.PoolerAdminDSN, s.BackendHost, s.BackendPort), testSettings(s))
	require.ErrorIs(t, err, ErrAuthPasswordMismatch)

	require.Equal(t, before, authVerifier(t, ctx, pool))
	_, err = pool.Exec(ctx, `CREATE ROLE app_user LOGIN PASSWORD 'app-pass'`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `GRANT CONNECT ON DATABASE postgres TO app_user`)
	require.NoError(t, err)
	require.NoError(t, ping(ctx, viaPooler(s, "app_user", "app-pass", "postgres")))
}

// A role without a password (or non-SCRAM) is refused too.
func TestBootstrap_RoleWithoutScramPasswordRefused(t *testing.T) {
	s, pool, ctx := freshStack(t)
	_, err := pool.Exec(ctx, `CREATE ROLE pgbouncer_auth LOGIN`)
	require.NoError(t, err)
	require.ErrorIs(t, Bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}), ErrAuthPasswordMismatch)
	require.Empty(t, authVerifier(t, ctx, pool))
}

// The role's attributes are pinned, even if it preexisted as a superuser.
func TestBootstrap_PinsRoleAttributes(t *testing.T) {
	s, pool, ctx := freshStack(t)
	literal, err := scramLiteral(s.AuthPassword)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `CREATE ROLE pgbouncer_auth SUPERUSER CREATEDB CREATEROLE REPLICATION BYPASSRLS NOLOGIN PASSWORD `+literal)
	require.NoError(t, err)
	require.NoError(t, Bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))

	var super, createdb, createrole, repl, bypass, login bool
	require.NoError(t, pool.QueryRow(ctx, `
SELECT rolsuper, rolcreatedb, rolcreaterole, rolreplication, rolbypassrls, rolcanlogin
FROM pg_roles WHERE rolname = 'pgbouncer_auth'`).Scan(&super, &createdb, &createrole, &repl, &bypass, &login))
	require.False(t, super)
	require.False(t, createdb)
	require.False(t, createrole)
	require.False(t, repl)
	require.False(t, bypass)
	require.True(t, login)
}

// Several simultaneous bootstraps on a new stack all succeed.
func TestBootstrap_Concurrent(t *testing.T) {
	s, _, ctx := freshStack(t)
	const n = 4
	errs := make(chan error, n)
	start := make(chan struct{})
	for range n {
		go func() {
			pool, err := pgxpool.New(ctx, s.AdminDSN)
			if err != nil {
				errs <- err
				return
			}
			defer pool.Close()
			if err := pool.Ping(ctx); err != nil {
				errs <- err
				return
			}
			<-start
			errs <- Bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword})
		}()
	}
	close(start)
	for range n {
		require.NoError(t, <-errs)
	}
}

// auth_dbname is postgres: bootstrapping another database makes no sense.
func TestBootstrap_RefusesOtherDatabase(t *testing.T) {
	s, pool, ctx := freshStack(t)
	_, err := pool.Exec(ctx, `CREATE DATABASE other`)
	require.NoError(t, err)
	otherDSN := strings.Replace(s.AdminDSN, "/postgres?", "/other?", 1)
	require.NotEqual(t, s.AdminDSN, otherDSN)
	other, err := pgxpool.New(ctx, otherDSN)
	require.NoError(t, err)
	defer other.Close()

	err = Bootstrap(ctx, other, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword})
	require.Error(t, err)
	require.Contains(t, err.Error(), "postgres")
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname = 'pgbouncer_auth'`).Scan(&n))
	require.Zero(t, n)

	_, err = Open(ctx, otherDSN, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword},
		NewPgBouncerPooler(s.ProjectsFile, s.PoolerAdminDSN, s.BackendHost, s.BackendPort), testSettings(s))
	require.Error(t, err)
}

// get_auth never returns PgBouncer's own roles.
func TestBootstrap_GetAuthExcludesPoolerRoles(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	_, err := pool.Exec(ctx, `CREATE ROLE pgbouncer_admin LOGIN PASSWORD 'admin-pass'`)
	require.NoError(t, err)
	u, err := url.Parse(s.AdminDSN)
	require.NoError(t, err)
	direct := fmt.Sprintf("postgres://pgbouncer_auth:%s@%s:%s/postgres?sslmode=disable",
		url.QueryEscape(s.AuthPassword), u.Hostname(), u.Port())
	c, err := pgx.Connect(ctx, direct)
	require.NoError(t, err)
	defer c.Close(ctx)
	for _, r := range []string{"pgbouncer_auth", "pgbouncer_admin"} {
		var n int
		require.NoError(t, c.QueryRow(ctx, `SELECT count(*) FROM pgbouncer.get_auth($1)`, r).Scan(&n))
		require.Zero(t, n, r)
	}
}

func TestPooler_Waiting(t *testing.T) {
	s, _, ctx := bootstrapped(t)
	p := NewPgBouncerPooler(s.ProjectsFile, s.PoolerAdminDSN, s.BackendHost, s.BackendPort)
	n, err := p.Waiting(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, n)
}
