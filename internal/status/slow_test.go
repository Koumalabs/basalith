package status

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/store"
)

func TestTruncUTF8(t *testing.T) {
	require.Equal(t, "abc", truncUTF8("abc", 2000))
	s := strings.Repeat("é", 1500) // 3000 bytes
	got := truncUTF8(s, 2000)
	require.True(t, utf8.ValidString(got))
	require.Len(t, got, 2000)
	got = truncUTF8("a"+strings.Repeat("é", 1500), 2000) // cuts in the middle of an é
	require.True(t, utf8.ValidString(got))
	require.Len(t, got, 1999)
}

func TestSlowQueries(t *testing.T) {
	e := setupPg(t)
	ctx := e.ctx
	_, err := e.pool.Exec(ctx, `COMMENT ON DATABASE project_app IS 'basalith:project'`)
	require.NoError(t, err)

	run := func(cfg *pgx.ConnConfig, db string, sqls ...string) {
		c := cfg.Copy()
		c.Database = db
		conn, err := pgx.ConnectConfig(ctx, c)
		require.NoError(t, err)
		defer conn.Close(ctx)
		for _, q := range sqls {
			_, err := conn.Exec(ctx, q)
			require.NoError(t, err)
		}
	}
	long := "SELECT /* " + strings.Repeat("é", 1500) + " */ length(version())"
	app := tenantCfg(t, e)
	run(app, "project_app", "SELECT pg_sleep(0.2)", "SELECT pg_sleep(0.2)", "SELECT pg_sleep(0.2)", "SELECT 1", long)
	// slower, but in databases that are not projects
	run(e.appCfg, "postgres", "SELECT pg_sleep(0.6)")
	run(e.appCfg, store.DBName, "SELECT pg_sleep(0.6)")
	// slower, in the project database, but run by a superuser (the
	// console, the collector): not a project query
	run(e.appCfg, "project_app", "SELECT pg_sleep(0.6), 'console'")

	pcfg, err := pgxpool.ParseConfig(e.appCfg.ConnString())
	require.NoError(t, err)
	pcfg.ConnConfig.Database = store.DBName
	pool, err := pgxpool.NewWithConfig(ctx, pcfg)
	require.NoError(t, err)
	defer pool.Close()

	got, err := SlowQueries(ctx, pool, "mean", 20, "")
	require.NoError(t, err)
	require.NotEmpty(t, got)
	require.Equal(t, "project_app", got[0].Database)
	require.Contains(t, got[0].Query, "pg_sleep")
	require.EqualValues(t, 3, got[0].Calls)
	require.InDelta(t, 200, got[0].MeanMs, 80)
	require.InDelta(t, 600, got[0].TotalMs, 240)
	for _, q := range got {
		require.Equal(t, "project_app", q.Database)
		require.NotContains(t, q.Query, "console", "superuser query")
		require.LessOrEqual(t, len(q.Query), 2000)
		require.True(t, utf8.ValidString(q.Query))
	}

	byTotal, err := SlowQueries(ctx, pool, "total", 1, "")
	require.NoError(t, err)
	require.Len(t, byTotal, 1)
	require.Equal(t, "project_app", byTotal[0].Database)

	_, err = SlowQueries(ctx, pool, "mean; DROP TABLE x", 5, "")
	require.Error(t, err)

	// filter by database: a requested database only keeps its rows
	only, err := SlowQueries(ctx, pool, "mean", 20, "project_app")
	require.NoError(t, err)
	require.NotEmpty(t, only)
	for _, q := range only {
		require.Equal(t, "project_app", q.Database)
	}
	none, err := SlowQueries(ctx, pool, "mean", 20, "other")
	require.NoError(t, err)
	require.Empty(t, none)

	// the long query is indeed present, cut
	var found bool
	for _, q := range got {
		if strings.HasPrefix(q.Query, "SELECT /* é") {
			found = true
			require.Len(t, q.Query, 2000)
		}
	}
	require.True(t, found)
}

// tenantCfg creates the project's NOSUPERUSER role project_app (like the engine) and
// returns its connection config.
func tenantCfg(t *testing.T, e pgEnv) *pgx.ConnConfig {
	t.Helper()
	for _, q := range []string{
		`CREATE ROLE project_app LOGIN NOSUPERUSER PASSWORD 'test-password'`,
		`GRANT CONNECT ON DATABASE project_app TO project_app`,
	} {
		_, err := e.pool.Exec(e.ctx, q)
		require.NoError(t, err)
	}
	c := e.appCfg.Copy()
	c.User, c.Password = "project_app", "test-password"
	return c
}

// The superusers' calls (console, collector, explorer outside the
// dedicated role) are not project activity: callsSQL does not count them.
func TestCallsSQL_ExcludesSuperusers(t *testing.T) {
	e := setupPg(t)
	ctx := e.ctx
	_, err := e.pool.Exec(ctx, `COMMENT ON DATABASE project_app IS 'basalith:project'`)
	require.NoError(t, err)
	app := tenantCfg(t, e)
	pcfg, err := pgxpool.ParseConfig(e.appCfg.ConnString())
	require.NoError(t, err)
	pcfg.ConnConfig.Database = store.DBName // pg_stat_statements is installed there
	pool, err := pgxpool.NewWithConfig(ctx, pcfg)
	require.NoError(t, err)
	defer pool.Close()
	read := func() map[string]int64 {
		rows, err := pool.Query(ctx, callsSQL)
		require.NoError(t, err)
		defer rows.Close()
		m := map[string]int64{}
		for rows.Next() {
			var db string
			var c int64
			require.NoError(t, rows.Scan(&db, &c))
			m[db] = c
		}
		require.NoError(t, rows.Err())
		return m
	}
	calls := func() int64 { return read()["project_app"] }

	// A project with no call from a non-superuser role has its row, at 0:
	// its activity is zero, not unknown.
	for _, q := range []string{`CREATE DATABASE empty_project`, `COMMENT ON DATABASE empty_project IS 'basalith:project'`} {
		_, err := e.pool.Exec(ctx, q)
		require.NoError(t, err)
	}
	empty := e.appCfg.Copy()
	empty.Database = "empty_project"
	conn, err := pgx.ConnectConfig(ctx, empty)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "SELECT 1") // superuser: does not count
	require.NoError(t, err)
	require.NoError(t, conn.Close(ctx))
	got, ok := read()["empty_project"]
	require.True(t, ok, "project without a call absent")
	require.Zero(t, got)

	exec := func(cfg *pgx.ConnConfig, n int) {
		conn, err := pgx.ConnectConfig(ctx, cfg)
		require.NoError(t, err)
		defer conn.Close(ctx)
		for i := 0; i < n; i++ {
			_, err := conn.Exec(ctx, "SELECT 1")
			require.NoError(t, err)
		}
	}
	before := calls()
	exec(e.appCfg, 50) // superuser, in the project database
	require.Equal(t, before, calls(), "superuser calls counted")
	exec(app, 7)
	require.GreaterOrEqual(t, calls()-before, int64(7))
	require.Less(t, calls()-before, int64(50))
}
