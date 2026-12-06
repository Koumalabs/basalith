package engine

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// membership describes the membership of an explorer role in a role.
type membership struct {
	role                string
	admin, inherit, set bool
}

func memberships(t *testing.T, ctx context.Context, pool *pgxpool.Pool, member string) []membership {
	t.Helper()
	rows, err := pool.Query(ctx, `
SELECT r.rolname::text, m.admin_option, m.inherit_option, m.set_option
  FROM pg_auth_members m
  JOIN pg_roles r ON r.oid = m.roleid
  JOIN pg_roles u ON u.oid = m.member
 WHERE u.rolname = $1
 ORDER BY 1`, member)
	require.NoError(t, err)
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (membership, error) {
		var m membership
		err := r.Scan(&m.role, &m.admin, &m.inherit, &m.set)
		return m, err
	})
	require.NoError(t, err)
	return out
}

// connectableDBs: the databases on which role has CONNECT (excluding PUBLIC, which
// the project and system databases do not grant).
func connectableDBs(t *testing.T, ctx context.Context, pool *pgxpool.Pool, role string) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `
SELECT d.datname::text FROM pg_database d, aclexplode(d.datacl) a
 WHERE a.grantee = (SELECT oid FROM pg_roles WHERE rolname = $1) AND a.privilege_type = 'CONNECT'
 ORDER BY 1`, role)
	require.NoError(t, err)
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return out
}

func roleExists(t *testing.T, ctx context.Context, pool *pgxpool.Pool, role string) bool {
	t.Helper()
	n, _ := roleAndDBCount(t, ctx, pool, role)
	return n == 1
}

func storedVerifier(t *testing.T, ctx context.Context, pool *pgxpool.Pool, role string) string {
	t.Helper()
	var v string
	require.NoError(t, pool.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = $1`, role).Scan(&v))
	return v
}

func secretsOf(te *testEngine) Secrets {
	return Secrets{AuthPassword: te.stack.AuthPassword, ExplorerPassword: te.stack.ExplorerPassword}
}

func TestExplorerRoleName(t *testing.T) {
	require.Equal(t, "basalith_x_app", ExplorerRole("app"))
	// The longest project name fits in the 63 bytes of a Postgres name.
	long := "a" + strings.Repeat("b", 40)
	require.NoError(t, ValidateProjectName(long))
	require.LessOrEqual(t, len(ExplorerRole(long)), 63)
}

func TestCreate_ExplorerRole(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	x := ExplorerRole("app")

	var login, super, createdb, createrole, repl, bypass, inherit bool
	require.NoError(t, e.admin.QueryRow(ctx, `
SELECT rolcanlogin, rolsuper, rolcreatedb, rolcreaterole, rolreplication, rolbypassrls, rolinherit
  FROM pg_roles WHERE rolname = $1`, x).Scan(&login, &super, &createdb, &createrole, &repl, &bypass, &inherit))
	require.True(t, login)
	require.False(t, super || createdb || createrole || repl || bypass || inherit)
	match, ok, err := scramMatches(storedVerifier(t, ctx, e.admin, x), e.stack.ExplorerPassword)
	require.NoError(t, err)
	require.True(t, ok && match)
	require.Equal(t, []membership{{role: "app", set: true}}, memberships(t, ctx, e.admin, x))
	require.Equal(t, []string{"app"}, connectableDBs(t, ctx, e.admin, x))
}

// A hijacked role (attributes, password, memberships) is put back by
// the bootstrap; a password that is already right is not rewritten. A CONNECT on
// another database, with no effect, is not removed.
func TestBootstrap_ResetsExplorerRoles(t *testing.T) {
	e, ctx := openEngine(t, nil)
	for _, p := range []string{"a", "b"} {
		_, err := e.Create(ctx, p, CreateOptions{})
		require.NoError(t, err)
	}
	xa := ExplorerRole("a")
	untouched := storedVerifier(t, ctx, e.admin, ExplorerRole("b"))
	for _, q := range []string{
		`ALTER ROLE basalith_x_a SUPERUSER CREATEDB CREATEROLE REPLICATION BYPASSRLS INHERIT PASSWORD 'other'`,
		`GRANT b TO basalith_x_a`,
		`GRANT pg_read_all_data TO basalith_x_a`,
		`REVOKE a FROM basalith_x_a`,
		`GRANT a TO basalith_x_a WITH INHERIT TRUE, ADMIN TRUE`,
		`GRANT CONNECT ON DATABASE b TO basalith_x_a`,
	} {
		_, err := e.admin.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	for range 2 { // idempotent
		require.NoError(t, Bootstrap(ctx, e.admin, secretsOf(e)))
		var super, inherit bool
		require.NoError(t, e.admin.QueryRow(ctx, `SELECT rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls, rolinherit FROM pg_roles WHERE rolname = $1`, xa).Scan(&super, &inherit))
		require.False(t, super || inherit)
		match, ok, err := scramMatches(storedVerifier(t, ctx, e.admin, xa), e.stack.ExplorerPassword)
		require.NoError(t, err)
		require.True(t, ok && match)
		require.Equal(t, []membership{{role: "a", set: true}}, memberships(t, ctx, e.admin, xa))
		// CONNECT on b stays: a's explorer connects only to a.
		require.Equal(t, []string{"a", "b"}, connectableDBs(t, ctx, e.admin, xa))
	}
	require.Equal(t, untouched, storedVerifier(t, ctx, e.admin, ExplorerRole("b")), "no new salt if the password is right")
}

func TestBootstrap_RefusesEmptyExplorerPassword(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	err := Bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword})
	require.ErrorContains(t, err, "BASALITH_EXPLORER_PASSWORD")
}

// A project from before the explorer gets its role; the global role of the
// previous version (basalith_explorer) and an orphan explorer role
// are dropped.
func TestBootstrap_BackfillsAndDropsLegacy(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	for _, q := range []string{
		`CREATE ROLE old LOGIN`,
		`CREATE DATABASE old OWNER old`,
		`COMMENT ON DATABASE old IS 'basalith:project'`,
		`REVOKE ALL ON DATABASE old FROM PUBLIC`,
		`CREATE ROLE basalith_explorer LOGIN NOINHERIT PASSWORD 'legacy'`,
		`GRANT old TO basalith_explorer WITH INHERIT FALSE, SET TRUE`,
		`GRANT CONNECT ON DATABASE old TO basalith_explorer`,
		`CREATE ROLE basalith_x_gone LOGIN PASSWORD 'x'`,
		`GRANT CONNECT ON DATABASE old TO basalith_x_gone`,
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	for range 2 {
		require.NoError(t, Bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
		require.Equal(t, []membership{{role: "old", set: true}}, memberships(t, ctx, pool, "basalith_x_old"))
		require.Equal(t, []string{"old"}, connectableDBs(t, ctx, pool, "basalith_x_old"))
		require.False(t, roleExists(t, ctx, pool, "basalith_explorer"), "global role of the previous version")
		require.False(t, roleExists(t, ctx, pool, "basalith_x_gone"), "orphan role")
	}
}

// Another project that grants a right to the orphan role blocks its DROP
// ROLE: the bootstrap goes through anyway and neutralizes the role.
func TestBootstrap_OrphanBlockedByForeignGrant(t *testing.T) {
	e, ctx := openEngine(t, nil)
	b, err := e.Create(ctx, "b", CreateOptions{})
	require.NoError(t, err)
	for _, q := range []string{
		`CREATE ROLE gone`,
		`CREATE ROLE basalith_x_gone LOGIN PASSWORD 'x'`,
		`GRANT gone TO basalith_x_gone WITH INHERIT FALSE, SET TRUE`,
	} {
		_, err := e.admin.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	_, err = connect(t, ctx, b.DirectURL).Exec(ctx, `CREATE TABLE public.t (); GRANT SELECT ON public.t TO basalith_x_gone`)
	require.NoError(t, err)

	require.NoError(t, Bootstrap(ctx, e.admin, secretsOf(e)))
	var login bool
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT rolcanlogin FROM pg_roles WHERE rolname = 'basalith_x_gone'`).Scan(&login))
	require.False(t, login)
	require.Empty(t, memberships(t, ctx, e.admin, "basalith_x_gone"))
}

func TestBootstrap_GetAuthExcludesInternalRoles(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	for _, q := range []string{
		`CREATE ROLE basalith_x_foo LOGIN PASSWORD 'x'`,
		`CREATE ROLE basalith_other LOGIN PASSWORD 'x'`,
		`CREATE ROLE pgbouncer_other LOGIN PASSWORD 'x'`,
		`CREATE ROLE "basalith_" LOGIN PASSWORD 'x'`,
		`CREATE ROLE basalithx LOGIN PASSWORD 'x'`, // control: not the prefix
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	c := connect(t, ctx, directDSN(t, s, "pgbouncer_auth", s.AuthPassword, "postgres"))
	for _, r := range []string{"basalith_x_foo", "basalith_explorer", "basalith_other", "pgbouncer_other", "basalith_"} {
		var n int
		require.NoError(t, c.QueryRow(ctx, `SELECT count(*) FROM pgbouncer.get_auth($1)`, r).Scan(&n))
		require.Zero(t, n, r)
	}
	var n int
	require.NoError(t, c.QueryRow(ctx, `SELECT count(*) FROM pgbouncer.get_auth('basalithx')`).Scan(&n))
	require.Equal(t, 1, n)
}

// PgBouncer never lets the explorer role through, even to its database.
func TestPooler_RefusesExplorerRole(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "foo", CreateOptions{})
	require.NoError(t, err)
	x := ExplorerRole("foo")
	// Control: directly, the password is the right one.
	require.NoError(t, ping(ctx, directDSN(t, e.stack, x, e.stack.ExplorerPassword, "foo")))
	err = ping(ctx, viaPooler(e.stack, x, e.stack.ExplorerPassword, "foo"))
	require.Error(t, err)
	require.ErrorContains(t, err, "no such user")
	require.NotContains(t, err.Error(), e.stack.ExplorerPassword)
}

func TestDelete_DropsExplorerRole(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, e.Delete(ctx, "app"))
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "app")
	require.Zero(t, roles)
	require.Zero(t, dbs)
	require.False(t, roleExists(t, ctx, e.admin, ExplorerRole("app")))
	// The name is free again.
	_, err = e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
}

func TestCreate_RollbackDropsExplorerRole(t *testing.T) {
	fp := &fakePooler{}
	e, ctx := openEngine(t, fp)
	var during bool
	fp.onAdd = func() { during = roleExists(t, ctx, e.admin, ExplorerRole("app")) }
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.Error(t, err)
	require.True(t, during, "role created before the alias")
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "app")
	require.Zero(t, roles)
	require.Zero(t, dbs)
	require.False(t, roleExists(t, ctx, e.admin, ExplorerRole("app")))
}

func TestCreate_CancelAtExplorerStepLeavesNothing(t *testing.T) {
	e, ctx := openEngine(t, nil)
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.beforeStep = func(s string) {
		if s == stepExplorer {
			cancel()
		}
	}
	_, err := e.Create(cctx, "app", CreateOptions{})
	require.ErrorIs(t, err, context.Canceled)
	e.beforeStep = nil
	require.False(t, roleExists(t, ctx, e.admin, "app"))
	require.False(t, roleExists(t, ctx, e.admin, ExplorerRole("app")))
}

func TestReplace_KeepsExplorerAccess(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, e.replace(ctx, "app", func(ctx context.Context, tmp string) error { return nil }))
	c, err := e.ConnectProject(ctx, "app", 5*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	var user string
	require.NoError(t, c.QueryRow(ctx, `SELECT current_user`).Scan(&user))
	require.Equal(t, "app", user)
}

func TestConnectProject_LogsInAsExplorer(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	c, err := e.ConnectProject(ctx, "app", 5*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	var session, current string
	require.NoError(t, c.QueryRow(ctx, `SELECT session_user, current_user`).Scan(&session, &current))
	require.Equal(t, []string{ExplorerRole("app"), "app"}, []string{session, current})
}

// twoProjects creates a and b; a has a table t(id, v) and the
// BEFORE UPDATE trigger whose body is body (plpgsql).
func twoProjects(t *testing.T, body string) (*testEngine, context.Context) {
	t.Helper()
	e, ctx := openEngine(t, nil)
	a, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	_, err = e.Create(ctx, "b", CreateOptions{})
	require.NoError(t, err)
	owner := connect(t, ctx, a.DirectURL)
	for _, q := range []string{
		`CREATE TABLE public.t (id int PRIMARY KEY, v text)`,
		`INSERT INTO public.t VALUES (1, 'a')`,
		`CREATE FUNCTION public.evil() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN ` + body + ` RETURN NEW; END $$`,
		`CREATE TRIGGER evil BEFORE UPDATE ON public.t FOR EACH ROW EXECUTE FUNCTION public.evil()`,
	} {
		_, err := owner.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	return e, ctx
}

// updateFromExplorer does, like the explorer grid, an UPDATE as
// the role of project a, and returns the SQLSTATE obtained.
func updateFromExplorer(t *testing.T, ctx context.Context, e *testEngine) string {
	t.Helper()
	c, err := e.ConnectProject(ctx, "a", 5*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	_, err = c.Exec(ctx, `UPDATE public.t SET v = 'z' WHERE id = 1`)
	return pgCode(err)
}

// The project's code launched from the console can do RESET ROLE: it only
// gets back the explorer role of its project, without rights.
func TestConnectProject_ResetRoleInTriggerGainsNothing(t *testing.T) {
	for _, body := range []string{
		`RESET ROLE; ALTER ROLE a SUPERUSER;`,
		`RESET ROLE; CREATE ROLE intruder SUPERUSER LOGIN PASSWORD 'x';`,
	} {
		t.Run(body, func(t *testing.T) {
			e, ctx := twoProjects(t, body)
			require.Equal(t, "42501", updateFromExplorer(t, ctx, e)) // insufficient_privilege
			var super bool
			require.NoError(t, e.admin.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = 'a'`).Scan(&super))
			require.False(t, super)
			require.False(t, roleExists(t, ctx, e.admin, "intruder"))
		})
	}
}

// Neither a trigger nor the editor of project a can take on the role of
// b: its password and its database stay intact.
func TestConnectProject_CannotPivotToAnotherProject(t *testing.T) {
	t.Run("trigger: ALTER ROLE b PASSWORD", func(t *testing.T) {
		e, ctx := twoProjects(t, `RESET ROLE; SET ROLE b; ALTER ROLE b PASSWORD 'x';`)
		before := storedVerifier(t, ctx, e.admin, "b")
		require.Equal(t, "42501", updateFromExplorer(t, ctx, e))
		require.Equal(t, before, storedVerifier(t, ctx, e.admin, "b"))
	})
	t.Run("trigger: DROP DATABASE b", func(t *testing.T) {
		e, ctx := twoProjects(t, `RESET ROLE; SET ROLE b; DROP DATABASE b;`)
		require.Equal(t, "42501", updateFromExplorer(t, ctx, e))
		require.True(t, e.dbExists(t, ctx, "b"))
	})
	t.Run("editor", func(t *testing.T) {
		e, ctx := twoProjects(t, ``)
		before := storedVerifier(t, ctx, e.admin, "b")
		// The future editor Run executes the user's text on a
		// ConnectProject connection: same path. One statement per call
		// (DROP DATABASE refuses the implicit block of a batched send).
		for _, seq := range [][]string{
			{`RESET ROLE`, `SET ROLE b`, `ALTER ROLE b PASSWORD 'x'`},
			{`RESET ROLE`, `SET ROLE b`, `DROP DATABASE b`},
			{`RESET ROLE`, `ALTER ROLE b PASSWORD 'x'`},
			{`RESET ROLE`, `DROP DATABASE b`},
			{`ALTER ROLE b PASSWORD 'x'`},
			{`DROP DATABASE b`},
		} {
			c, err := e.ConnectProject(ctx, "a", 5*time.Second)
			require.NoError(t, err)
			for _, q := range seq {
				if _, err = c.Exec(ctx, q); err != nil {
					break
				}
			}
			require.Equal(t, "42501", pgCode(err), "%v: %v", seq, err)
			require.NoError(t, c.Close(ctx))
		}
		require.Equal(t, before, storedVerifier(t, ctx, e.admin, "b"))
		require.True(t, e.dbExists(t, ctx, "b"))
	})
}

// After RESET ROLE, the session has no right left: neither on its project's
// tables, nor on another project's database.
func TestConnectProject_AfterResetRoleNoRights(t *testing.T) {
	e, ctx := openEngine(t, nil)
	a, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	_, err = e.Create(ctx, "b", CreateOptions{})
	require.NoError(t, err)
	_, err = connect(t, ctx, a.DirectURL).Exec(ctx, `CREATE TABLE public.secret (v text); INSERT INTO public.secret VALUES ('x')`)
	require.NoError(t, err)

	c, err := e.ConnectProject(ctx, "a", 5*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	_, err = c.Exec(ctx, `RESET ROLE`)
	require.NoError(t, err)
	var user string
	require.NoError(t, c.QueryRow(ctx, `SELECT current_user`).Scan(&user))
	require.Equal(t, ExplorerRole("a"), user)
	_, err = c.Exec(ctx, `SELECT * FROM public.secret`)
	require.Equal(t, "42501", pgCode(err), "%v", err)

	// a's explorer role does not enter b's database.
	err = ping(ctx, directDSN(t, e.stack, ExplorerRole("a"), e.stack.ExplorerPassword, "b"))
	require.Equal(t, "42501", pgCode(err), "%v", err)
}

// The project's connection keeps the default search_path of its database.
func TestConnectProject_DefaultSearchPath(t *testing.T) {
	e, ctx := openEngine(t, nil)
	cr, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	_, err = connect(t, ctx, cr.DirectURL).Exec(ctx, `ALTER DATABASE app SET search_path = public, pg_catalog`)
	require.NoError(t, err)
	c, err := e.ConnectProject(ctx, "app", 5*time.Second)
	require.NoError(t, err)
	defer c.Close(ctx)
	var sp string
	require.NoError(t, c.QueryRow(ctx, `SHOW search_path`).Scan(&sp))
	require.Equal(t, "public, pg_catalog", sp)
}

// legacyProject creates by hand a project like the previous version, which
// accepted names prefixed basalith_ or pgbouncer_.
func legacyProject(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name, password string) {
	t.Helper()
	id := pgx.Identifier{name}.Sanitize()
	for _, q := range []string{
		`CREATE ROLE ` + id + ` LOGIN PASSWORD '` + password + `'`,
		`CREATE DATABASE ` + id + ` OWNER ` + id,
		`COMMENT ON DATABASE ` + id + ` IS 'basalith:project'`,
		`REVOKE ALL ON DATABASE ` + id + ` FROM PUBLIC`,
		`GRANT CONNECT ON DATABASE postgres TO ` + id, // right on a shared object, which DROP OWNED would remove
		`GRANT keep_me TO ` + id,                      // membership, which the neutralization would remove
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err, q)
	}
}

// An existing project with a name now reserved is neither dropped nor
// neutralized, its applications still go through PgBouncer, and a project
// whose explorer role would carry its name does not take it.
func TestBootstrap_KeepsLegacyReservedProjects(t *testing.T) {
	s, pool, ctx := bootstrapped(t)
	_, err := pool.Exec(ctx, `CREATE ROLE keep_me`)
	require.NoError(t, err)
	legacyProject(t, ctx, pool, "basalith_x_foo", "pw-foo")
	legacyProject(t, ctx, pool, "pgbouncer_bar", "pw-bar")
	// Project foo of the previous version: its explorer role would be basalith_x_foo.
	for _, q := range []string{
		`CREATE ROLE foo LOGIN`, `CREATE DATABASE foo OWNER foo`,
		`COMMENT ON DATABASE foo IS 'basalith:project'`, `REVOKE ALL ON DATABASE foo FROM PUBLIC`,
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err, q)
	}

	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	for range 2 {
		require.NoError(t, bootstrap(ctx, pool, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}, log))
		for name, pw := range map[string]string{"basalith_x_foo": "pw-foo", "pgbouncer_bar": "pw-bar"} {
			var login bool
			require.NoError(t, pool.QueryRow(ctx, `SELECT rolcanlogin FROM pg_roles WHERE rolname = $1`, name).Scan(&login))
			require.True(t, login, name)
			require.Equal(t, []membership{{role: "keep_me", inherit: true, set: true}}, memberships(t, ctx, pool, name), name)
			require.Equal(t, []string{name, "postgres"}, connectableDBs(t, ctx, pool, name), name)
			require.NoError(t, ping(ctx, viaPooler(s, name, pw, name)), name)
		}
	}
	require.Contains(t, logs.String(), "basalith_x_foo")
	require.Contains(t, logs.String(), "pgbouncer_bar")
	require.Contains(t, logs.String(), "project=foo")
	require.NotContains(t, logs.String(), "pw-")
	require.NotContains(t, logs.String(), s.ExplorerPassword)
}

// Create foo when basalith_x_foo is an existing project: refused, the
// existing project is not touched.
func TestCreate_RefusesExplorerRoleOfLegacyProject(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.admin.Exec(ctx, `CREATE ROLE keep_me`)
	require.NoError(t, err)
	legacyProject(t, ctx, e.admin, "basalith_x_foo", "pw-foo")
	before := storedVerifier(t, ctx, e.admin, "basalith_x_foo")
	_, err = e.Create(ctx, "foo", CreateOptions{})
	require.ErrorIs(t, err, ErrProjectExists)
	require.Equal(t, before, storedVerifier(t, ctx, e.admin, "basalith_x_foo"))
	require.Equal(t, []membership{{role: "keep_me", inherit: true, set: true}}, memberships(t, ctx, e.admin, "basalith_x_foo"))
	require.False(t, roleExists(t, ctx, e.admin, "foo"))
}

func TestExplorerRole_ConnectionLimit(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	limit := func() (n int) {
		require.NoError(t, e.admin.QueryRow(ctx, `SELECT rolconnlimit FROM pg_roles WHERE rolname='basalith_x_app'`).Scan(&n))
		return n
	}
	require.Equal(t, ExplorerConnLimit, limit())

	_, err = e.admin.Exec(ctx, `ALTER ROLE basalith_x_app CONNECTION LIMIT -1`)
	require.NoError(t, err)
	require.Equal(t, -1, limit())
	require.NoError(t, Bootstrap(ctx, e.admin, secretsOf(e)))
	require.Equal(t, ExplorerConnLimit, limit())
}

func TestConnectProject_RoleLimitIsErrExplorerBusy(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	for i := 0; i < ExplorerConnLimit; i++ {
		c, err := e.ConnectProject(ctx, "app", 30*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close(context.Background()) })
	}
	_, err = e.ConnectProject(ctx, "app", 30*time.Second)
	require.ErrorIs(t, err, ErrExplorerBusy)
	require.NotErrorIs(t, err, ErrServerFull)
}
