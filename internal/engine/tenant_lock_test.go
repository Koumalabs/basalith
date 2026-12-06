package engine

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// waitForLockWait waits for a session other than the test's to wait for a
// lock (pg_locks), or for done to receive a result (test failure).
func waitForLockWait(t *testing.T, ctx context.Context, e *testEngine, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var waiting bool
		require.NoError(t, e.admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pid <> pg_backend_pid())`).Scan(&waiting))
		if waiting {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("finished without waiting for a lock: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatal("no lock wait observed")
}

func explorerWorks(t *testing.T, ctx context.Context, e *testEngine, project string) {
	t.Helper()
	require.True(t, canLogin(t, ctx, e, ExplorerRole(project)), project)
	c, err := e.ConnectProject(ctx, project, 5*time.Second)
	require.NoError(t, err, project)
	require.NoError(t, c.Close(ctx))
}

// Project a updates its database row in pg_database and commits
// while the bootstrap waits to write that same row: the server
// returns "tuple concurrently updated" (XX000). This is not an
// infrastructure error: the bootstrap succeeds, and retries putting the project back.
func TestBootstrap_TenantConcurrentUpdate(t *testing.T) {
	e, ctx, a, _ := twoPlainProjects(t)
	tenant := connect(t, ctx, a.DirectURL)
	// CONNECT removed: the bootstrap will have to write a's row.
	exec(t, ctx, tenant, `REVOKE CONNECT ON DATABASE a FROM basalith_x_a`)
	exec(t, ctx, tenant, `BEGIN`, `GRANT CONNECT ON DATABASE a TO a`)

	done := make(chan error, 1)
	go func() { done <- Bootstrap(ctx, e.admin, secretsOf(e)) }()
	waitForLockWait(t, ctx, e, done)
	exec(t, ctx, tenant, `COMMIT`)

	require.NoError(t, <-done)
	require.Equal(t, []string{"a"}, connectableDBs(t, ctx, e.admin, ExplorerRole("a")))
	explorerWorks(t, ctx, e, "a")
	explorerWorks(t, ctx, e, "b")
}

// Project a grants CONNECT on its database to the explorers of b and c, then
// holds a lock on its database row. These rights have no effect (an
// explorer connects only to its project's database): the bootstrap does not
// touch them, does not wait, and the explorers of b and c stay open.
func TestBootstrap_ForeignTenantLockDoesNotHurtOthers(t *testing.T) {
	e, ctx := openEngine(t, nil)
	a, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	for _, p := range []string{"b", "c"} {
		_, err := e.Create(ctx, p, CreateOptions{})
		require.NoError(t, err)
	}
	tenant := connect(t, ctx, a.DirectURL)
	exec(t, ctx, tenant, `GRANT CONNECT ON DATABASE a TO basalith_x_b, basalith_x_c`)
	exec(t, ctx, tenant, `BEGIN`, `GRANT CONNECT ON DATABASE a TO basalith_x_b, basalith_x_c`)
	t.Cleanup(func() { _, _ = tenant.Exec(context.Background(), `ROLLBACK`) })

	start := time.Now()
	require.NoError(t, Bootstrap(ctx, e.admin, secretsOf(e)))
	require.Less(t, time.Since(start), 5*time.Second)
	for _, p := range []string{"a", "b", "c"} {
		explorerWorks(t, ctx, e, p)
	}
}

func shortLockTimeout(t *testing.T) {
	t.Helper()
	old := tenantLockTimeout
	tenantLockTimeout = time.Second
	t.Cleanup(func() { tenantLockTimeout = old })
}

// Project b keeps open a transaction that grants a right to role a:
// DROP ROLE a waits for its lock. Delete fails after tenantLockTimeout,
// with a clear message, and a new deletion finishes the job.
func TestDelete_LockedRoleThenRetry(t *testing.T) {
	shortLockTimeout(t)
	e, ctx, _, b := twoPlainProjects(t)
	holder := connect(t, ctx, b.DirectURL)
	exec(t, ctx, holder, `BEGIN`, `GRANT CONNECT ON DATABASE b TO a`)

	start := time.Now()
	err := e.Delete(ctx, "a")
	require.Error(t, err)
	require.Less(t, time.Since(start), 15*time.Second)
	require.Contains(t, err.Error(), "run the operation again")
	require.Contains(t, err.Error(), "lock timeout")
	require.False(t, e.dbExists(t, ctx, "a"))
	require.False(t, canLogin(t, ctx, e, "a"), "remaining role neutralized")

	exec(t, ctx, holder, `ROLLBACK`)
	require.NoError(t, e.Delete(ctx, "a"))
	for _, r := range []string{"a", ExplorerRole("a")} {
		require.False(t, roleExists(t, ctx, e.admin, r), r)
	}
	_, err = e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	explorerWorks(t, ctx, e, "a")
}

// The cancellation of a creation removes each role in its own transaction: the
// explorer role, locked by another project, is only
// neutralized, and the project's role is deleted all the same.
func TestCreate_RollbackRolesIndependently(t *testing.T) {
	shortLockTimeout(t)
	fp := &fakePooler{}
	e, ctx := openEngine(t, fp)
	exec(t, ctx, e.admin, `CREATE ROLE other LOGIN PASSWORD 'other-pw'`, `CREATE DATABASE other OWNER other`)
	holder := connect(t, ctx, directDSN(t, e.stack, "other", "other-pw", "other"))
	fp.onAdd = func() { exec(t, ctx, holder, `BEGIN`, `GRANT CONNECT ON DATABASE other TO basalith_x_app`) }

	_, err := e.Create(ctx, "app", CreateOptions{})
	require.ErrorContains(t, err, "incomplete rollback")
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "app")
	require.Zero(t, roles+dbs, "project role deleted despite the failure on the explorer")
	require.False(t, canLogin(t, ctx, e, ExplorerRole("app")))

	exec(t, ctx, holder, `ROLLBACK`)
	require.NoError(t, Bootstrap(ctx, e.admin, secretsOf(e)))
	require.False(t, roleExists(t, ctx, e.admin, ExplorerRole("app")), "orphan deleted")
}

// Taking over an orphan explorer role has a lock_timeout: a
// transaction of the role itself does not make Create wait until opTimeout.
func TestCreate_TakeoverLockTimeout(t *testing.T) {
	shortLockTimeout(t)
	e, ctx := openEngine(t, nil)
	exec(t, ctx, e.admin, `CREATE ROLE other LOGIN PASSWORD 'other-pw'`, `CREATE DATABASE other OWNER other`,
		`CREATE ROLE basalith_x_app LOGIN PASSWORD 'orphan-pw'`, `GRANT CONNECT ON DATABASE other TO basalith_x_app`)
	orphan := connect(t, ctx, directDSN(t, e.stack, "basalith_x_app", "orphan-pw", "other"))
	exec(t, ctx, orphan, `BEGIN`, `ALTER ROLE basalith_x_app PASSWORD 'tenant-pw'`)

	start := time.Now()
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.ErrorContains(t, err, "lock timeout")
	require.Less(t, time.Since(start), 30*time.Second)
	_, dbs := roleAndDBCount(t, ctx, e.admin, "app")
	require.Zero(t, dbs)
}

// The admin connection to a project database must run as
// the configured user.
func TestCheckSessionUser_ComparesConfiguredUser(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app", CreateOptions{})
	require.NoError(t, err)
	c, err := e.connectDB(ctx, "app")
	require.NoError(t, err)
	defer c.Close(ctx)
	require.NoError(t, checkSessionUser(ctx, c, e.connCfg.User))
	require.Error(t, checkSessionUser(ctx, c, ""))
	require.Error(t, checkSessionUser(ctx, c, "app"))
}

// Project b keeps open an ALTER ROLE b IN DATABASE a SET ... transaction:
// it holds a lock on database a, which DROP DATABASE ... WITH (FORCE) does not
// cut (b is connected to its own database). Delete of a fails after
// tenantLockTimeout, without holding the global lock until opTimeout, and a
// new deletion finishes the job.
func TestDelete_ForeignLockOnDatabaseThenRetry(t *testing.T) {
	shortLockTimeout(t)
	e, ctx, _, b := twoPlainProjects(t)
	holder := connect(t, ctx, b.DirectURL)
	exec(t, ctx, holder, `BEGIN`, `ALTER ROLE b IN DATABASE a SET work_mem = '2MB'`)

	start := time.Now()
	err := e.Delete(ctx, "a")
	require.Error(t, err)
	require.Less(t, time.Since(start), 15*time.Second)
	require.Contains(t, err.Error(), "run the deletion again")
	require.True(t, e.dbExists(t, ctx, "a"), "database still there")

	exec(t, ctx, holder, `ROLLBACK`)
	require.NoError(t, e.Delete(ctx, "a"))
	require.False(t, e.dbExists(t, ctx, "a"))
}
