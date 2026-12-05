package status

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/store"
)

// A lock provoked between two sessions on a real database.
func TestReadNow_Integration(t *testing.T) {
	e := setupPg(t)
	ctx := e.ctx
	_, err := e.pool.Exec(ctx, `COMMENT ON DATABASE project_app IS 'basalith:project'`)
	require.NoError(t, err)
	_, err = e.pool.Exec(ctx, `CREATE DATABASE non_project`)
	require.NoError(t, err)

	open := func(db string) (*pgx.Conn, int32) {
		c := e.appCfg.Copy()
		c.Database = db
		conn, err := pgx.ConnectConfig(ctx, c)
		require.NoError(t, err)
		t.Cleanup(func() {
			cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = conn.Close(cctx)
		})
		var pid int32
		require.NoError(t, conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
		return conn, pid
	}

	a, pidA := open("project_app")
	_, err = a.Exec(ctx, `CREATE TABLE t(id int PRIMARY KEY)`)
	require.NoError(t, err)
	_, err = a.Exec(ctx, `INSERT INTO t VALUES (1)`)
	require.NoError(t, err)
	_, err = a.Exec(ctx, `BEGIN`)
	require.NoError(t, err)
	_, err = a.Exec(ctx, `UPDATE t SET id = id WHERE id = 1`)
	require.NoError(t, err)

	b, pidB := open("project_app")
	c, pidC := open("project_app")
	o, pidO := open("non_project")

	// The sessions that block or sleep leave in a goroutine; a
	// context cancellation unblocks them at the end of the test.
	bctx, bcancel := context.WithTimeout(ctx, 60*time.Second)
	var wg sync.WaitGroup
	// Run before the connections close (reverse order of Cleanup):
	// a pgx connection does not serve two goroutines at once.
	t.Cleanup(func() { bcancel(); wg.Wait() })
	for _, s := range []struct {
		conn *pgx.Conn
		sql  string
	}{
		{b, `UPDATE t SET id = id WHERE id = 1`},
		{c, `SELECT pg_sleep(8)`},
		{o, `SELECT pg_sleep(8)`},
	} {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = s.conn.Exec(bctx, s.sql) }()
	}

	pcfg, err := pgxpool.ParseConfig(e.appCfg.ConnString())
	require.NoError(t, err)
	pcfg.ConnConfig.Database = store.DBName
	pool, err := pgxpool.NewWithConfig(ctx, pcfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	var got map[string]Now
	require.Eventually(t, func() bool {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		m, err := ReadNow(rctx, pool, time.Now())
		if err != nil {
			return false
		}
		got = m
		n := m["project_app"]
		var runC bool
		for _, s := range n.Running {
			runC = runC || s.Pid == pidC
		}
		return len(n.Blocked) == 1 && runC
	}, 30*time.Second, 300*time.Millisecond)

	require.NotContains(t, got, "non_project")
	require.NotContains(t, got, "postgres")
	n := got["project_app"]
	require.Equal(t, pidB, n.Blocked[0].Waiting.Pid)
	require.Equal(t, pidA, n.Blocked[0].Blocker.Pid)
	require.Equal(t, "idle in transaction", n.Blocked[0].Blocker.State)
	require.Contains(t, n.Blocked[0].Waiting.Query, "UPDATE t")
	for _, s := range n.Running {
		require.NotEqual(t, pidB, s.Pid, "B waits for a lock")
		require.NotEqual(t, pidO, s.Pid)
		require.Contains(t, s.Query, "pg_sleep")
	}
}
