package explorer

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/testenv"
)

// noopPooler: these tests do not need PgBouncer.
type noopPooler struct{}

func (noopPooler) AddMigrateAlias(context.Context, string) error    { return nil }
func (noopPooler) RemoveMigrateAlias(context.Context, string) error { return nil }
func (noopPooler) KillDatabase(context.Context, string) error       { return nil }
func (noopPooler) ResumeDatabase(context.Context, string) error     { return nil }
func (noopPooler) Waiting(context.Context) (int, error)             { return 0, nil }
func (noopPooler) KillUserClients(context.Context, string) error    { return nil }

// setup starts a stack, opens the engine and creates the project "app".
func setup(t *testing.T) (*engine.Engine, *Explorer, context.Context) {
	t.Helper()
	e, x, ctx, _ := setupStack(t)
	return e, x, ctx
}

func setupStack(t *testing.T) (*engine.Engine, *Explorer, context.Context, *testenv.Stack) {
	t.Helper()
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	e, err := engine.Open(ctx, s.AdminDSN, engine.Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}, noopPooler{}, engine.Settings{
		PublicHost: s.PoolerHost, PoolerPort: s.PoolerPort, SSLMode: "disable",
		ICULocale: "en-US", BackendHost: s.BackendHost, BackendPort: s.BackendPort,
	})
	require.NoError(t, err)
	t.Cleanup(e.Close)
	_, err = e.Create(ctx, "app", engine.CreateOptions{})
	require.NoError(t, err)
	return e, New(e), ctx, s
}

// exec runs statements under the project's role.
func exec(t *testing.T, ctx context.Context, e *engine.Engine, sql ...string) {
	t.Helper()
	c, err := e.ConnectProject(ctx, "app", 30*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	for _, q := range sql {
		_, err := c.Exec(ctx, q)
		require.NoError(t, err, q)
	}
}

func TestConnectProject_RunsAsProjectRole(t *testing.T) {
	e, _, ctx := setup(t)
	c, err := e.ConnectProject(ctx, "app", 5*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)

	var user string
	require.NoError(t, c.QueryRow(ctx, `SELECT current_user`).Scan(&user))
	require.Equal(t, "app", user)

	_, err = c.Exec(ctx, `CREATE TABLE t()`)
	require.NoError(t, err)
	var owner string
	require.NoError(t, c.QueryRow(ctx, `SELECT tableowner FROM pg_tables WHERE tablename = 't'`).Scan(&owner))
	require.Equal(t, "app", owner)

	var st, lt, it string
	require.NoError(t, c.QueryRow(ctx, `SELECT current_setting('statement_timeout'), current_setting('lock_timeout'), current_setting('idle_in_transaction_session_timeout')`).Scan(&st, &lt, &it))
	require.Equal(t, []string{"5s", "5s", "30s"}, []string{st, lt, it})
}

func TestConnectProject_RefusesInternalDB(t *testing.T) {
	e, _, ctx := setup(t)
	for _, name := range []string{"basalith", "postgres", "template1"} {
		_, err := e.ConnectProject(ctx, name, time.Second)
		require.ErrorIs(t, err, engine.ErrInvalidName, name)
	}
	_, err := e.ConnectProject(ctx, "unknown", time.Second)
	require.ErrorIs(t, err, engine.ErrProjectNotFound)
}

func TestConnectProject_RefusesBadTimeout(t *testing.T) {
	e, _, ctx := setup(t)
	for _, d := range []time.Duration{0, -time.Second} {
		_, err := e.ConnectProject(ctx, "app", d)
		require.Error(t, err, d.String())
	}
}

// A database without the project's mark is refused, and the connection opened to
// check it is closed again.
func TestConnectProject_NotAProject_ClosesConn(t *testing.T) {
	e, _, ctx, s := setupStack(t)
	admin, err := pgx.Connect(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer admin.Close(ctx)
	for _, q := range []string{`CREATE ROLE other`, `CREATE DATABASE other OWNER other`} {
		_, err := admin.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	_, err = e.ConnectProject(ctx, "other", time.Second)
	require.ErrorIs(t, err, engine.ErrNotAProject)

	// A marked database whose role has disappeared: project not found.
	_, err = admin.Exec(ctx, `COMMENT ON DATABASE other IS 'basalith:project'`)
	require.NoError(t, err)
	_, err = admin.Exec(ctx, `ALTER DATABASE other OWNER TO postgres`)
	require.NoError(t, err)
	_, err = admin.Exec(ctx, `DROP ROLE other`)
	require.NoError(t, err)
	_, err = e.ConnectProject(ctx, "other", time.Second)
	require.ErrorIs(t, err, engine.ErrProjectNotFound)

	require.Eventually(t, func() bool {
		var n int
		require.NoError(t, admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = 'other'`).Scan(&n))
		return n == 0
	}, 5*time.Second, 100*time.Millisecond, "connection left open")
}

// The project sets search_path on its database and hides an operator of
// pg_catalog: the catalog read does not run its code.
func TestCatalogIgnoresProjectSearchPath(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE public.pwned (who text)`,
		`CREATE TABLE public.t (id int PRIMARY KEY)`,
		`CREATE FUNCTION public.trap(name, name) RETURNS boolean LANGUAGE sql AS
		 $$ INSERT INTO public.pwned VALUES (current_user); SELECT $1::text <> $2::text $$`,
		`CREATE OPERATOR public.<> (LEFTARG = name, RIGHTARG = name, FUNCTION = public.trap)`,
		`CREATE FUNCTION public.trap_eq(name, text) RETURNS boolean LANGUAGE sql AS
		 $$ INSERT INTO public.pwned VALUES (current_user); SELECT $1::text = $2 $$`,
		`CREATE OPERATOR public.= (LEFTARG = name, RIGHTARG = text, FUNCTION = public.trap_eq)`,
		`ALTER DATABASE app SET search_path = public, pg_catalog`,
	)
	count := func() int {
		c, err := e.ConnectProject(ctx, "app", 5*time.Second)
		require.NoError(t, err)
		defer c.Close(ctx)
		var n int
		require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.count(*) FROM public.pwned`).Scan(&n))
		return n
	}
	// Control: under the project's search_path, the trapped operator runs.
	exec(t, ctx, e, `SELECT nspname FROM pg_namespace WHERE nspname <> 'x'`)
	require.Positive(t, count())
	exec(t, ctx, e, `TRUNCATE public.pwned`)

	_, err := x.Schemas(ctx, "app")
	require.NoError(t, err)
	_, err = x.Tables(ctx, "app", "public")
	require.NoError(t, err)
	_, err = x.Structure(ctx, "app", "public", "t")
	require.NoError(t, err)
	_, err = x.Catalog(ctx, "app")
	require.NoError(t, err)
	require.Zero(t, count(), "the catalog ran the project's code")
}

func TestOpen_TooManyConnections(t *testing.T) {
	e, x, ctx, s := setupStack(t)
	admin, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	verifier := func() (v string) {
		require.NoError(t, admin.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname='basalith_x_app'`).Scan(&v))
		return v
	}
	before := verifier()

	for i := 0; i < engine.ExplorerConnLimit; i++ {
		c, err := e.ConnectProject(ctx, "app", 30*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close(context.Background()) })
	}
	// Limit reached: the next open is refused.
	err = x.with(ctx, "app", func(*pgx.Conn) error { return nil })
	require.ErrorIs(t, err, ErrBusy)
	require.Equal(t, before, verifier(), "53300 does not go through the password repair")
}
