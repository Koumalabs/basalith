package engine

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// asExplorer opens a session of the project's explorer and goes back to the
// login role (RESET ROLE), as the project's code can do.
func asExplorer(t *testing.T, ctx context.Context, e *testEngine, project string) *pgx.Conn {
	t.Helper()
	c, err := e.ConnectProject(ctx, project, 30*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	_, err = c.Exec(ctx, `RESET ROLE`)
	require.NoError(t, err)
	return c
}

func exec(t *testing.T, ctx context.Context, c interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, qs ...string) {
	t.Helper()
	for _, q := range qs {
		_, err := c.Exec(ctx, q)
		require.NoError(t, err, q)
	}
}

// databaseACL returns the ACL of the database, as text.
func databaseACL(t *testing.T, ctx context.Context, e *testEngine, db string) string {
	t.Helper()
	var acl string
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT coalesce(datacl::text, '') FROM pg_database WHERE datname = $1`, db).Scan(&acl))
	return acl
}

func canLogin(t *testing.T, ctx context.Context, e *testEngine, role string) bool {
	t.Helper()
	var login bool
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT rolcanlogin FROM pg_roles WHERE rolname = $1`, role).Scan(&login))
	return login
}

func twoPlainProjects(t *testing.T) (*testEngine, context.Context, Credentials, Credentials) {
	t.Helper()
	e, ctx := openEngine(t, nil)
	a, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	b, err := e.Create(ctx, "b", CreateOptions{})
	require.NoError(t, err)
	return e, ctx, a, b
}

// Project b gives CONNECT on its database, with GRANT OPTION, to its
// explorer's role, which passes it on to role a: without CASCADE, the bootstrap's
// REVOKE fails (2BP01). Only the rights on the project's database are
// put back: those on other databases have no effect (see ensureExplorerRole).
func TestBootstrap_GrantOptionChainDoesNotBlock(t *testing.T) {
	e, ctx, _, b := twoPlainProjects(t)
	exec(t, ctx, connect(t, ctx, b.DirectURL), `GRANT CONNECT ON DATABASE b TO basalith_x_b WITH GRANT OPTION`)
	exec(t, ctx, asExplorer(t, ctx, e, "b"), `GRANT CONNECT ON DATABASE b TO a`)
	require.Contains(t, databaseACL(t, ctx, e, "b"), "a=c/basalith_x_b")

	require.NoError(t, Bootstrap(ctx, e.admin, secretsOf(e)))
	acl := databaseACL(t, ctx, e, "b")
	require.Contains(t, acl, "basalith_x_b=c/b")
	require.NotContains(t, acl, "basalith_x_b=c*")
	require.NotContains(t, acl, "/basalith_x_b")
	explorerWorks(t, ctx, e, "b")
}

// A CONNECT on the project's database granted to the explorer role by someone
// other than the owner (here role a, to whom b gave GRANT OPTION)
// is removed too, under the role that granted it.
func TestBootstrap_RevokesGrantsFromOtherGrantors(t *testing.T) {
	e, ctx, a, b := twoPlainProjects(t)
	exec(t, ctx, connect(t, ctx, b.DirectURL), `GRANT CONNECT ON DATABASE b TO a WITH GRANT OPTION`)
	exec(t, ctx, connect(t, ctx, a.DirectURL), `GRANT CONNECT ON DATABASE b TO basalith_x_b`)
	require.Contains(t, databaseACL(t, ctx, e, "b"), "basalith_x_b=c/a")

	require.NoError(t, Bootstrap(ctx, e.admin, secretsOf(e)))
	acl := databaseACL(t, ctx, e, "b")
	require.NotContains(t, acl, "basalith_x_b=c/a")
	require.Contains(t, acl, "basalith_x_b=c/b")
	require.Contains(t, acl, "a=c*/b", "the rights of role a are not touched")
}

// After RESET ROLE, the explorer role can set its parameters and
// change its password; the bootstrap resets everything, and removes the members of the
// role.
func TestBootstrap_ResetsExplorerSettingsAndMembers(t *testing.T) {
	e, ctx, _, _ := twoPlainProjects(t)
	xa := ExplorerRole("a")
	exec(t, ctx, asExplorer(t, ctx, e, "a"),
		`ALTER ROLE basalith_x_a SET work_mem = '1MB'`,
		`ALTER ROLE basalith_x_a IN DATABASE a SET work_mem = '2MB'`,
		`ALTER ROLE basalith_x_a PASSWORD 'tenant-chose'`,
	)
	exec(t, ctx, e.admin,
		`ALTER ROLE basalith_x_a VALID UNTIL '2000-01-01' CONNECTION LIMIT 0`,
		`GRANT basalith_x_a TO b`,
	)

	require.NoError(t, Bootstrap(ctx, e.admin, secretsOf(e)))
	var settings int
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT count(*) FROM pg_db_role_setting WHERE setrole = (SELECT oid FROM pg_roles WHERE rolname = $1)`, xa).Scan(&settings))
	require.Zero(t, settings)
	var validUntil string
	var connLimit int
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT coalesce(rolvaliduntil::text, 'infinity'), rolconnlimit FROM pg_roles WHERE rolname = $1`, xa).Scan(&validUntil, &connLimit))
	require.Equal(t, "infinity", validUntil)
	require.Equal(t, ExplorerConnLimit, connLimit)
	match, ok, err := scramMatches(storedVerifier(t, ctx, e.admin, xa), e.stack.ExplorerPassword)
	require.NoError(t, err)
	require.True(t, ok && match)
	var members int
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT count(*) FROM pg_auth_members WHERE roleid = (SELECT oid FROM pg_roles WHERE rolname = $1)`, xa).Scan(&members))
	require.Zero(t, members)
	// The explorer works again.
	c, err := e.ConnectProject(ctx, "a", 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, c.Close(ctx))
}

// A project that holds a lock on its database (open transaction) when the
// CONNECT of its explorer needs to be put back does not block the bootstrap: after
// tenantLockTimeout, only its explorer's role is neutralized, with no
// second long wait; the other projects are put back, and the next
// bootstrap restores it.
func TestBootstrap_TenantLockDoesNotBlock(t *testing.T) {
	old := tenantLockTimeout
	tenantLockTimeout = 2 * time.Second
	t.Cleanup(func() { tenantLockTimeout = old })
	e, ctx, a, _ := twoPlainProjects(t)
	exec(t, ctx, e.admin, `GRANT pg_read_all_data TO basalith_x_b`)

	holder := connect(t, ctx, a.DirectURL)
	exec(t, ctx, holder, `REVOKE CONNECT ON DATABASE a FROM basalith_x_a`)
	exec(t, ctx, holder, `BEGIN`, `GRANT CONNECT ON DATABASE a TO a`)

	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- Bootstrap(ctx, e.admin, secretsOf(e)) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(60 * time.Second):
		t.Fatal("bootstrap blocked by a project's lock")
	}
	// One lock wait, then a bounded neutralization.
	require.Less(t, time.Since(start), tenantLockTimeout+neutralizeLockTimeout+3*time.Second)
	require.False(t, canLogin(t, ctx, e, ExplorerRole("a")), "role not put back: neutralized")
	require.Empty(t, memberships(t, ctx, e.admin, ExplorerRole("a")))
	require.Equal(t, []membership{{role: "b", set: true}}, memberships(t, ctx, e.admin, ExplorerRole("b")))
	explorerWorks(t, ctx, e, "b")

	exec(t, ctx, holder, `ROLLBACK`)
	require.NoError(t, Bootstrap(ctx, e.admin, secretsOf(e)))
	explorerWorks(t, ctx, e, "a")
}

// ALTER DATABASE ... SET role, set by the owner, would make every later
// admin connection run as another role.
func TestConnectDB_IgnoresDatabaseRole(t *testing.T) {
	e, ctx, a, _ := twoPlainProjects(t)
	exec(t, ctx, connect(t, ctx, a.DirectURL), `ALTER DATABASE a SET role = 'b'`)
	c, err := e.connectDB(ctx, "a")
	require.NoError(t, err)
	defer c.Close(ctx)
	var cur, sess string
	require.NoError(t, c.QueryRow(ctx, `SELECT current_user, session_user`).Scan(&cur, &sess))
	require.Equal(t, sess, cur)

	x, err := e.ConnectProject(ctx, "a", 5*time.Second)
	require.NoError(t, err)
	defer x.Close(ctx)
	require.NoError(t, x.QueryRow(ctx, `SELECT current_user, session_user`).Scan(&cur, &sess))
	require.Equal(t, []string{"a", ExplorerRole("a")}, []string{cur, sess})
	_, err = x.Exec(ctx, `RESET ROLE`)
	require.NoError(t, err)
	require.NoError(t, x.QueryRow(ctx, `SELECT current_user`).Scan(&cur))
	require.Equal(t, ExplorerRole("a"), cur)
}

// A project that grants rights to the explorer role of a (and to role
// a) in its database blocks their DROP ROLE: Delete still goes all the way.
func TestDelete_ForeignGrantsDoNotStop(t *testing.T) {
	e, ctx, _, b := twoPlainProjects(t)
	exec(t, ctx, connect(t, ctx, b.DirectURL), `CREATE TABLE public.t ()`, `GRANT SELECT ON public.t TO basalith_x_a, a`)

	require.NoError(t, e.Delete(ctx, "a"))
	require.False(t, e.dbExists(t, ctx, "a"))
	for _, r := range []string{"a", ExplorerRole("a")} {
		require.False(t, canLogin(t, ctx, e, r), r)
		require.Empty(t, memberships(t, ctx, e.admin, r), r)
	}
	_, err := e.Create(ctx, "a", CreateOptions{})
	require.ErrorIs(t, err, ErrProjectExists, "role a stays")
}

// Only the explorer role stays: Create takes it over.
func TestDelete_ForeignGrantToExplorerOnly_CreateTakesOver(t *testing.T) {
	e, ctx, _, b := twoPlainProjects(t)
	exec(t, ctx, connect(t, ctx, b.DirectURL), `CREATE TABLE public.t ()`, `GRANT SELECT ON public.t TO basalith_x_a`)
	exec(t, ctx, e.admin, `ALTER ROLE basalith_x_a SET work_mem = '1MB'`)

	require.NoError(t, e.Delete(ctx, "a"))
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "a")
	require.Zero(t, roles+dbs)
	require.False(t, canLogin(t, ctx, e, ExplorerRole("a")))

	_, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	require.True(t, canLogin(t, ctx, e, ExplorerRole("a")))
	require.Equal(t, []membership{{role: "a", set: true}}, memberships(t, ctx, e.admin, ExplorerRole("a")))
	require.Equal(t, []string{"a"}, connectableDBs(t, ctx, e.admin, ExplorerRole("a")))
	var settings int
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT count(*) FROM pg_db_role_setting WHERE setrole = (SELECT oid FROM pg_roles WHERE rolname = 'basalith_x_a')`).Scan(&settings))
	require.Zero(t, settings)
	c, err := e.ConnectProject(ctx, "a", 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, c.Close(ctx))
}

// The cancellation of a creation goes all the way even if another project granted
// a right to the explorer role in the meantime.
func TestCreate_RollbackWithForeignGrant(t *testing.T) {
	fp := &fakePooler{}
	e, ctx := openEngine(t, fp)
	// Third-party database, created by hand (the fake pooler makes every creation fail).
	exec(t, ctx, e.admin, `CREATE ROLE other LOGIN PASSWORD 'other-pw'`, `CREATE DATABASE other OWNER other`)
	otherDSN := directDSN(t, e.stack, "other", "other-pw", "other")
	fp.onAdd = func() {
		c := connect(t, ctx, otherDSN)
		exec(t, ctx, c, `CREATE TABLE IF NOT EXISTS public.t ()`, `GRANT SELECT ON public.t TO basalith_x_app`)
	}
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "incomplete rollback")
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "app")
	require.Zero(t, roles+dbs)
	require.False(t, canLogin(t, ctx, e, ExplorerRole("app")))
}

// A database whose tables cannot be counted does not break the list.
func TestList_ToleratesBrokenProject(t *testing.T) {
	e, ctx, _, _ := twoPlainProjects(t)
	exec(t, ctx, e.admin, `ALTER DATABASE a ALLOW_CONNECTIONS false`)
	list, err := e.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, "a", list[0].Name)
	require.True(t, list[0].TablesUnknown)
	require.False(t, list[1].TablesUnknown)
}

// The explorer role disappeared (race with Delete): no message
// about BASALITH_EXPLORER_PASSWORD.
func TestConnectProject_ExplorerRoleGone(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)

	t.Run("project deleted between the check and the connection", func(t *testing.T) {
		e.beforeExplorerConnect = func() {
			e.beforeExplorerConnect = nil
			require.NoError(t, e.Delete(ctx, "app"))
		}
		_, err := e.ConnectProject(ctx, "app", 5*time.Second)
		require.ErrorIs(t, err, ErrProjectNotFound)
		require.NotContains(t, err.Error(), "BASALITH_EXPLORER_PASSWORD")
	})
	_, err = e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	t.Run("role missing", func(t *testing.T) {
		exec(t, ctx, e.admin, `DROP OWNED BY basalith_x_app`, `DROP ROLE basalith_x_app`)
		_, err := e.ConnectProject(ctx, "app", 5*time.Second)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "BASALITH_EXPLORER_PASSWORD")
		require.Contains(t, err.Error(), "restart the console")
	})
}

// ResetPassword also cuts the sessions of the project's explorer.
func TestResetPassword_TerminatesExplorerSessions(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	c, err := e.ConnectProject(ctx, "app", 5*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	_, err = e.ResetPassword(ctx, "app")
	require.NoError(t, err)
	_, err = c.Exec(ctx, `SELECT 1`)
	require.Error(t, err)
}

func TestTerminateBackend_OnlyExplorerSessions(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	c, err := e.ConnectProject(ctx, "a", 5*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	require.NoError(t, e.TerminateBackend(ctx, "a", int(c.PgConn().PID())))
	_, err = c.Exec(ctx, "SELECT 1")
	require.Error(t, err)

	// A session that is not basalith_x_* is not touched.
	other, err := e.admin.Acquire(ctx)
	require.NoError(t, err)
	defer other.Release()
	var pid int32
	require.NoError(t, other.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
	require.NoError(t, e.TerminateBackend(ctx, "a", int(pid)))
	require.NoError(t, other.QueryRow(ctx, `SELECT 1`).Scan(new(int)))
}

// The explorer role changed its own password: ConnectProject
// restores it and connects.
func TestConnectProject_RepairsChangedPassword(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	c := asExplorer(t, ctx, e, "a")
	exec(t, ctx, c, `ALTER ROLE basalith_x_a PASSWORD 'x'`)
	c2, err := e.ConnectProject(ctx, "a", 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, c2.Close(ctx))
}

// Naming another project does not allow ending a project's session.
func TestTerminateBackend_OnlyNamedProject(t *testing.T) {
	e, ctx := openEngine(t, nil)
	for _, p := range []string{"a", "b"} {
		_, err := e.Create(ctx, p, CreateOptions{})
		require.NoError(t, err)
	}
	c, err := e.ConnectProject(ctx, "a", 5*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	require.NoError(t, e.TerminateBackend(ctx, "b", int(c.PgConn().PID())))
	require.NoError(t, c.QueryRow(ctx, "SELECT 1").Scan(new(int)))
	require.NoError(t, e.TerminateBackend(ctx, "a", int(c.PgConn().PID())))
	_, err = c.Exec(ctx, "SELECT 1")
	require.Error(t, err)
}

// Stats is the first query of List, with no connection to the project databases
// and no table count: the collector calls it every minute, and each
// superuser connection to a project database added queries there.
func TestStats_NoConnectionPerProject(t *testing.T) {
	e, ctx, _, _ := twoPlainProjects(t)
	exec(t, ctx, e.admin, `ALTER DATABASE a ALLOW_CONNECTIONS false`)
	e.beforeCountTables = func(db string) { t.Errorf("connection to database %s", db) }
	var logs bytes.Buffer
	e.log = slog.New(slog.NewTextHandler(&logs, nil))
	var before int64
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT sum(sessions)::bigint FROM pg_stat_database WHERE datname IN ('a', 'b')`).Scan(&before))

	got, err := e.Stats(ctx)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "a", got[0].Name)
	require.Equal(t, "b", got[1].Name)
	for _, p := range got {
		require.Positive(t, p.SizeBytes, p.Name)
	}
	require.Empty(t, logs.String())
	var after int64
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT sum(sessions)::bigint FROM pg_stat_database WHERE datname IN ('a', 'b')`).Scan(&after))
	require.Equal(t, before, after, "no open session in the project databases")
}

// A failing table count logs only the step and the SQLSTATE,
// never the error text (Postgres copies names into it).
func TestList_CountTablesFailureLogsCodeOnly(t *testing.T) {
	e, ctx, _, _ := twoPlainProjects(t)
	exec(t, ctx, e.admin, `ALTER DATABASE a ALLOW_CONNECTIONS false`)
	var logs bytes.Buffer
	e.log = slog.New(slog.NewTextHandler(&logs, nil))
	list, err := e.List(ctx)
	require.NoError(t, err)
	require.True(t, list[0].TablesUnknown)
	out := logs.String()
	require.Contains(t, out, "step=count_tables")
	require.Contains(t, out, "sqlstate=55000")
	require.NotContains(t, out, "accepting connections")
	require.NotContains(t, out, `"a"`)
}
