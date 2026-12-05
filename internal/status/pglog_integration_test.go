package status

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/testenv"
)

type pgEnv struct {
	st     *store.Store
	pool   *pgxpool.Pool
	appDB  string
	appCfg *pgx.ConnConfig
	ctx    context.Context
}

func setupPg(t *testing.T) pgEnv {
	t.Helper()
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	st, err := store.Open(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	pool, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = pool.Exec(ctx, `CREATE DATABASE project_app`)
	require.NoError(t, err)
	cfg, err := pgxpool.ParseConfig(s.AdminDSN)
	require.NoError(t, err)
	cfg.ConnConfig.Database = "project_app"
	return pgEnv{st: st, pool: pool, appDB: "project_app", appCfg: cfg.ConnConfig, ctx: ctx}
}

// failN sends n top-level statements that fail, in one batch.
func (e pgEnv) failN(t *testing.T, n int, sql string) {
	t.Helper()
	conn, err := pgx.ConnectConfig(e.ctx, e.appCfg)
	require.NoError(t, err)
	defer conn.Close(e.ctx)
	// One sync per statement: each fails alone, and each
	// failure is logged (in a Batch, the first failure cancels the rest).
	p := conn.PgConn().StartPipeline(e.ctx)
	for i := 0; i < n; i++ {
		p.SendQueryParams(sql, nil, nil, nil, nil)
		p.SendPipelineSync()
	}
	require.NoError(t, p.Flush())
	for done := 0; done < n; {
		r, err := p.GetResults()
		var pe *pgconn.PgError
		if err != nil {
			require.ErrorAs(t, err, &pe, "only the intended failure is tolerated")
			continue
		}
		if _, ok := r.(*pgconn.PipelineSync); ok {
			done++
		}
	}
	require.NoError(t, p.Close())
}

// pass reads a pass and saves it, like the collector will.
func (e pgEnv) pass(t *testing.T) IngestResult {
	t.Helper()
	res, err := ReadPgLogs(e.ctx, e.pool, e.st)
	require.NoError(t, err)
	require.NoError(t, e.st.SaveIngest(e.ctx, res.Errors, res.Cursors))
	return res
}

// waitErrors rereads until it finds at least n errors (the log
// collector writes with a delay).
func (e pgEnv) waitErrors(t *testing.T, n int) []store.LogError {
	t.Helper()
	var got []store.LogError
	require.Eventually(t, func() bool {
		got = append(got, e.pass(t).Errors...)
		return len(got) >= n
	}, 20*time.Second, 200*time.Millisecond)
	return got
}

func TestPgLog_ReadsNewErrors(t *testing.T) {
	e := setupPg(t)
	e.pass(t) // first view: initial positions
	e.failN(t, 1, `SELECT 1/0`)
	got := e.waitErrors(t, 1)
	require.Len(t, got, 1)
	require.Equal(t, "22012", got[0].SQLState)
	require.Equal(t, "project_app", got[0].Database)
	require.Equal(t, "ERROR", got[0].Severity)
	time.Sleep(time.Second)
	require.Empty(t, e.pass(t).Errors)
}

func (e pgEnv) jsonSizes(t *testing.T) map[string]int64 {
	t.Helper()
	m := map[string]int64{}
	rows, err := e.pool.Query(e.ctx, `SELECT name, size FROM pg_ls_logdir() WHERE name LIKE '%.json'`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var n string
		var s int64
		require.NoError(t, rows.Scan(&n, &s))
		m["pg:"+n] = s
	}
	return m
}

func TestPgLog_FirstSightNoBackfill(t *testing.T) {
	e := setupPg(t)
	e.failN(t, 5, `SELECT 1/0`)
	time.Sleep(2 * time.Second)
	before := e.jsonSizes(t)
	res := e.pass(t)
	after := e.jsonSizes(t)
	require.Empty(t, res.Errors)
	require.NotEmpty(t, before)
	for k, lo := range before {
		require.GreaterOrEqual(t, res.Cursors[k], lo, k)
		require.LessOrEqual(t, res.Cursors[k], after[k], k)
		require.Positive(t, res.Cursors[k], "start at the size, not at 0: "+k)
	}
	require.Positive(t, res.LogBytes)
}

func TestPgLog_TruncatedFileRestarts(t *testing.T) {
	e := setupPg(t)
	e.failN(t, 3, `SELECT 1/0`)
	var name string
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT name FROM pg_ls_logdir() WHERE name LIKE '%.json' ORDER BY modification DESC LIMIT 1`).Scan(&name))
	var n int
	require.Eventually(t, func() bool {
		// memorized position much larger than the file: reread from 0
		require.NoError(t, e.st.SetLogCursor(e.ctx, "pg:"+name, 1_000_000))
		res, err := ReadPgLogs(e.ctx, e.pool, e.st)
		require.NoError(t, err)
		n = 0
		for _, x := range res.Errors {
			if x.SQLState == "22012" {
				n++
			}
		}
		return n >= 3
	}, 20*time.Second, 300*time.Millisecond, "reread from 0")
}

func TestPgLog_HugeLineAndFlood(t *testing.T) {
	e := setupPg(t)
	e.pass(t)
	e.failN(t, 20000, `SELECT 1/0`)
	e.failN(t, 1, `DO $$ BEGIN RAISE EXCEPTION '%', repeat('x', 1000000); END $$`)
	time.Sleep(2 * time.Second)

	total, skipped := 0, 0
	for i := 0; i < 10; i++ {
		before := map[string]int64{}
		for k := range e.lastCursors(t) {
			before[k], _, _ = e.st.LogCursor(e.ctx, k)
		}
		start := time.Now()
		res, err := ReadPgLogs(e.ctx, e.pool, e.st)
		require.NoError(t, err)
		require.Less(t, time.Since(start), 5*time.Second)
		var advanced int64
		for k, v := range res.Cursors {
			if strings.Contains(k, "#") {
				continue // fingerprints
			}
			advanced += v - before[k]
		}
		require.LessOrEqual(t, advanced, int64(8<<20), "at most 8 MiB per pass")
		require.NoError(t, e.st.SaveIngest(e.ctx, res.Errors, res.Cursors))
		total += len(res.Errors)
		skipped += res.Skipped
	}
	require.GreaterOrEqual(t, total, 20000)
	require.GreaterOrEqual(t, skipped, 1, "the huge line is skipped")
}

// lastCursors returns the file keys known to the server.
func (e pgEnv) lastCursors(t *testing.T) map[string]int64 {
	t.Helper()
	m := map[string]int64{}
	rows, err := e.pool.Query(e.ctx, `SELECT name FROM pg_ls_logdir() WHERE name LIKE '%.json'`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		m["pg:"+n] = 0
	}
	return m
}
