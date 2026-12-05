package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func fp(v float64) *float64 { return &v }

func TestSeries_Buckets(t *testing.T) {
	st, _, ctx := openStore(t)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	mk := func(i int, cpu float64, conns int, qps *float64, errs int) Sample {
		return Sample{At: t0.Add(time.Duration(i) * time.Minute), CPUPercent: fp(cpu),
			Connections: conns, MaxConnections: 100, QueriesPerSec: qps,
			PgErrors: errs, PoolerErrors: 1, PoolerWaiting: i}
	}
	require.NoError(t, st.InsertSample(ctx, mk(0, 10, 5, nil, 1), nil))
	require.NoError(t, st.InsertSample(ctx, mk(1, 20, 9, fp(10), 2), nil))
	require.NoError(t, st.InsertSample(ctx, mk(2, 30, 7, fp(30), 3), nil))

	got, err := st.Series(ctx, t0.Add(-time.Hour), 10*time.Minute)
	require.NoError(t, err)
	require.Len(t, got, 1)
	b := got[0]
	require.True(t, b.Start.Equal(t0))
	require.InDelta(t, 20, *b.CPUPercent, 1e-9)
	require.Nil(t, b.MemPercent)
	require.Equal(t, 9, *b.Connections)
	require.Equal(t, 100, *b.MaxConnections)
	require.InDelta(t, 20, *b.QueriesPerSec, 1e-9)
	require.Nil(t, b.TransactionsPerSec)
	require.Equal(t, 6, b.PgErrors)
	require.Equal(t, 3, b.PoolerErrors)
	require.Equal(t, 2, *b.PoolerWaiting)
	// The sample without throughput (nil) counts in neither the numerator nor the denominator:
	// 5 errors / (5 errors + 10 x 60 + 30 x 60 successful calls).
	require.InDelta(t, 5.0/(5+10*60+30*60), *b.ErrorRate, 1e-12)

	// A slice with no sample does not appear.
	require.NoError(t, st.InsertSample(ctx, mk(35, 50, 1, nil, 0), nil))
	got, err = st.Series(ctx, t0.Add(-time.Hour), 10*time.Minute)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.True(t, got[1].Start.Equal(t0.Add(30*time.Minute)))
	require.Nil(t, got[1].ErrorRate)
}

// Real sample from the VM: 20 errors for 11 successful calls. A failed
// statement does not enter pg_stat_statements: rate = errors ÷ (errors +
// successful calls) = 64.5%, never more than 100%.
func TestSeries_ErrorRateAtMost100(t *testing.T) {
	st, _, ctx := openStore(t)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	require.NoError(t, st.InsertSample(ctx, Sample{At: t0, QueriesPerSec: fp(11.0 / 60), PgErrors: 20}, nil))
	require.NoError(t, st.InsertSample(ctx, Sample{At: t0.Add(time.Minute), QueriesPerSec: fp(0), PgErrors: 7}, nil))
	require.NoError(t, st.InsertSample(ctx, Sample{At: t0.Add(2 * time.Minute), QueriesPerSec: nil, PgErrors: 9}, nil))
	got, err := st.Series(ctx, t0.Add(-time.Hour), time.Minute)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.InDelta(t, 20.0/31, *got[0].ErrorRate, 1e-9)
	require.Equal(t, "64.5", fmt.Sprintf("%.1f", *got[0].ErrorRate*100))
	require.InDelta(t, 1, *got[1].ErrorRate, 1e-12, "no successful call: 100%")
	require.Nil(t, got[2].ErrorRate, "unknown throughput: no rate")
	require.Equal(t, 9, got[2].PgErrors, "errors stay in the chart")
}

// WindowTotal: errors + successful calls of the 15 min ending with the
// slice (the verdict rule), samples from before the period included.
func TestSeries_WindowTotal(t *testing.T) {
	st, _, ctx := openStore(t)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	// 10:00: outside the window of the 10:15 slice (window [10:01, 10:16)).
	require.NoError(t, st.InsertSample(ctx, Sample{At: at(0), QueriesPerSec: fp(100), PgErrors: 0}, nil))
	// 10:05: 60 successful; 10:10: unknown throughput, does not count.
	require.NoError(t, st.InsertSample(ctx, Sample{At: at(5), QueriesPerSec: fp(1), PgErrors: 0}, nil))
	require.NoError(t, st.InsertSample(ctx, Sample{At: at(10), QueriesPerSec: nil, PgErrors: 50}, nil))
	// 10:15: burst of 20 errors at rest (1 successful call).
	require.NoError(t, st.InsertSample(ctx, Sample{At: at(15), QueriesPerSec: fp(1.0 / 60), PgErrors: 20}, nil))
	got, err := st.Series(ctx, at(12), time.Minute)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.True(t, got[0].Start.Equal(at(15)))
	require.InDelta(t, 20.0/21, *got[0].ErrorRate, 1e-9, "the slice's rate does not change")
	require.InDelta(t, 20+1+60, *got[0].WindowTotal, 1e-9)

	// 10-min slice (10:10-10:20): window [10:05, 10:20).
	got, err = st.Series(ctx, at(10), 10*time.Minute)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.InDelta(t, 81, *got[0].WindowTotal, 1e-9)

	// 10:10 slice (unknown throughput): window [09:56, 10:11), 10:00 and
	// 10:05 count; its 50 errors do not.
	got, err = st.Series(ctx, at(10), time.Minute)
	require.NoError(t, err)
	require.Nil(t, got[0].ErrorRate)
	require.InDelta(t, 6000+60, *got[0].WindowTotal, 1e-9)
}

// A project's activity is its call throughput (pg_stat_statements, non-superuser
// roles), not its transactions: pg_stat_database cannot be filtered by
// role and counts the console's.
func TestProjectSeries(t *testing.T) {
	st, _, ctx := openStore(t)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	require.NoError(t, st.InsertSample(ctx, Sample{At: t0, MaxConnections: 100},
		[]ProjectSample{{At: t0, Project: "a", QueriesPerSec: fp(4), SizeBytes: 1}}))
	require.NoError(t, st.InsertSample(ctx, Sample{At: t0.Add(15 * time.Minute), MaxConnections: 100},
		[]ProjectSample{{At: t0.Add(15 * time.Minute), Project: "b", QueriesPerSec: fp(2)}}))
	m, err := st.ProjectSeries(ctx, t0.Add(-time.Hour), 10*time.Minute, "")
	require.NoError(t, err)
	require.Len(t, m["a"], 2)
	require.Equal(t, fp(4), m["a"][0].QueriesPerSec)
	require.Equal(t, ProjectPoint{}, m["a"][1])
	require.Equal(t, ProjectPoint{}, m["b"][0])
	require.Equal(t, fp(2), m["b"][1].QueriesPerSec)
}

// A slice groups several samples: throughput and connections as an average,
// size = last value.
func TestProjectSeries_AllColumns(t *testing.T) {
	st, _, ctx := openStore(t)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	for i, p := range []ProjectSample{
		{Connections: 2, SizeBytes: 100, QueriesPerSec: fp(1)},
		{Connections: 4, SizeBytes: 150, QueriesPerSec: fp(3)},
	} {
		at := t0.Add(time.Duration(i) * time.Minute)
		p.At, p.Project = at, "blog"
		require.NoError(t, st.InsertSample(ctx, Sample{At: at, MaxConnections: 100}, []ProjectSample{p}))
	}
	m, err := st.ProjectSeries(ctx, t0.Add(-time.Hour), 10*time.Minute, "")
	require.NoError(t, err)
	require.Len(t, m["blog"], 1)
	pt := m["blog"][0]
	require.InDelta(t, 2, *pt.QueriesPerSec, 1e-9)
	require.InDelta(t, 3, *pt.Connections, 1e-9)
	require.Equal(t, int64(150), *pt.SizeBytes)
}

func TestProjectSeries_FilterProject(t *testing.T) {
	st, _, ctx := openStore(t)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	require.NoError(t, st.InsertSample(ctx, Sample{At: t0, MaxConnections: 100}, []ProjectSample{
		{At: t0, Project: "blog", QueriesPerSec: fp(1)}, {At: t0, Project: "shop", QueriesPerSec: fp(2)}}))
	m, err := st.ProjectSeries(ctx, t0.Add(-time.Hour), 10*time.Minute, "blog")
	require.NoError(t, err)
	require.Len(t, m, 1)
	require.Contains(t, m, "blog")
}

// A database created before this change (transactions_per_sec column) moves to
// queries_per_sec on open.
func TestOpen_MigratesProjectActivityColumn(t *testing.T) {
	st, stack, ctx := openStore(t)
	_, err := st.pool.Exec(ctx, `ALTER TABLE metrics_project DROP COLUMN IF EXISTS queries_per_sec;
		ALTER TABLE metrics_project ADD COLUMN IF NOT EXISTS transactions_per_sec double precision`)
	require.NoError(t, err)
	st2, err := Open(ctx, stack.AdminDSN)
	require.NoError(t, err)
	defer st2.Close()
	var cols []string
	rows, err := st2.pool.Query(ctx, `SELECT column_name::text FROM information_schema.columns
		WHERE table_name = 'metrics_project' AND column_name LIKE '%_per_sec' ORDER BY 1`)
	require.NoError(t, err)
	for rows.Next() {
		var c string
		require.NoError(t, rows.Scan(&c))
		cols = append(cols, c)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{"queries_per_sec"}, cols)
}

func TestSampleRoundTrip(t *testing.T) {
	st, _, ctx := openStore(t)
	_, ok, err := st.LatestSample(ctx)
	require.NoError(t, err)
	require.False(t, ok)
	at := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	require.NoError(t, st.InsertSample(ctx, Sample{At: at, CPUPercent: fp(1.5), Connections: 3,
		MaxConnections: 100, PoolerWaiting: 2, LogBytes: 42}, nil))
	x, ok, err := st.LatestSample(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, x.At.Equal(at))
	require.Equal(t, 1.5, *x.CPUPercent)
	require.Nil(t, x.QueriesPerSec)
	require.Equal(t, int64(42), x.LogBytes)
	require.Equal(t, 3, x.Connections)
}

func insertDBErrors(t *testing.T, st *Store, ctx context.Context, now time.Time) {
	t.Helper()
	require.NoError(t, st.InsertErrors(ctx, []LogError{
		{At: now.Add(-3 * time.Second), Source: "postgres", Severity: "ERROR", SQLState: "23505", Database: "blog", Message: "a"},
		{At: now.Add(-2 * time.Second), Source: "postgres", Severity: "ERROR", SQLState: "42P01", Database: "shop", Message: "b"},
		{At: now.Add(-1 * time.Second), Source: "pooler", Severity: "ERROR", Message: "c"},
	}))
}

func TestRecentErrors_Database(t *testing.T) {
	st, _, ctx := openStore(t)
	insertDBErrors(t, st, ctx, time.Now().UTC().Truncate(time.Second))
	got, err := st.RecentErrors(ctx, "", 10, "blog")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "a", got[0].Message)
	// the limit applies to the database: the blog error comes out even with limit 1
	got, err = st.RecentErrors(ctx, "", 1, "blog")
	require.NoError(t, err)
	require.Len(t, got, 1)
	all, err := st.RecentErrors(ctx, "", 10, "")
	require.NoError(t, err)
	require.Len(t, all, 3)
}

func TestErrorGroups_Database(t *testing.T) {
	st, _, ctx := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	insertDBErrors(t, st, ctx, now)
	g, err := st.ErrorGroups(ctx, now.Add(-time.Hour), "", 1, "blog")
	require.NoError(t, err)
	require.Len(t, g, 1)
	require.Equal(t, "a", g[0].Message)
	g, err = st.ErrorGroups(ctx, now.Add(-time.Hour), "", 10, "")
	require.NoError(t, err)
	require.Len(t, g, 3)
}

func TestErrorsAndCursors(t *testing.T) {
	st, _, ctx := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, st.InsertErrors(ctx, []LogError{
		{At: now.Add(-3 * time.Second), Source: "postgres", Severity: "ERROR", SQLState: "23505", Message: "a"},
		{At: now.Add(-2 * time.Second), Source: "postgres", Severity: "ERROR", SQLState: "23505", Message: "a"},
		{At: now.Add(-1 * time.Second), Source: "pooler", Severity: "ERROR", Message: "b"},
	}))
	all, err := st.RecentErrors(ctx, "", 10, "")
	require.NoError(t, err)
	require.Len(t, all, 3)
	require.Equal(t, "b", all[0].Message) // most recent first
	pg, err := st.RecentErrors(ctx, "postgres", 1, "")
	require.NoError(t, err)
	require.Len(t, pg, 1)
	g, err := st.ErrorGroups(ctx, now.Add(-time.Hour), "", 10, "")
	require.NoError(t, err)
	require.Len(t, g, 2)
	require.Equal(t, 2, g[0].Count)
	require.Equal(t, "23505", g[0].SQLState)
	// the source filter applies before the limit: the pooler group comes out even with limit 1
	g, err = st.ErrorGroups(ctx, now.Add(-time.Hour), "pooler", 1, "")
	require.NoError(t, err)
	require.Len(t, g, 1)
	require.Equal(t, "pooler", g[0].Source)

	_, ok, err := st.LogCursor(ctx, "pg")
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, st.SetLogCursor(ctx, "pg", 10))
	require.NoError(t, st.SetLogCursor(ctx, "pg", 20))
	off, ok, err := st.LogCursor(ctx, "pg")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(20), off)
}

func TestPurge(t *testing.T) {
	st, _, ctx := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-8 * 24 * time.Hour)
	require.NoError(t, st.InsertSample(ctx, Sample{At: old, MaxConnections: 1},
		[]ProjectSample{{At: old, Project: "a"}}))
	require.NoError(t, st.InsertSample(ctx, Sample{At: now, MaxConnections: 1},
		[]ProjectSample{{At: now, Project: "a"}}))
	var errs []LogError
	errs = append(errs, LogError{At: old, Source: "postgres", Message: "stale"})
	for i := 0; i < 5; i++ {
		errs = append(errs, LogError{At: now.Add(-time.Duration(5-i) * time.Minute), Source: "postgres", Message: string(rune('a' + i))})
	}
	require.NoError(t, st.InsertErrors(ctx, errs))

	require.NoError(t, st.Purge(ctx, now.Add(-7*24*time.Hour), 3, 100))

	var n, np, ne int
	require.NoError(t, st.pool.QueryRow(ctx, `SELECT count(*) FROM metrics`).Scan(&n))
	require.NoError(t, st.pool.QueryRow(ctx, `SELECT count(*) FROM metrics_project`).Scan(&np))
	require.NoError(t, st.pool.QueryRow(ctx, `SELECT count(*) FROM log_errors`).Scan(&ne))
	require.Equal(t, 1, n)
	require.Equal(t, 1, np)
	require.Equal(t, 3, ne)
	left, err := st.RecentErrors(ctx, "", 10, "")
	require.NoError(t, err)
	require.Equal(t, []string{"e", "d", "c"}, []string{left[0].Message, left[1].Message, left[2].Message})
}

func TestTryCollectLock(t *testing.T) {
	st, _, ctx := openStore(t)
	inside := make(chan struct{})
	release := make(chan struct{})
	type result struct {
		ran bool
		err error
	}
	first := make(chan result, 1)
	go func() {
		ran, err := st.TryCollectLock(ctx, func(context.Context) error {
			close(inside)
			<-release
			return nil
		})
		first <- result{ran, err}
	}()
	<-inside
	start := time.Now()
	ran, err := st.TryCollectLock(ctx, func(context.Context) error {
		t.Error("must not run")
		return nil
	})
	require.NoError(t, err)
	require.False(t, ran)
	require.Less(t, time.Since(start), 2*time.Second)
	close(release)
	r := <-first
	require.NoError(t, r.err)
	require.True(t, r.ran)

	ran, err = st.TryCollectLock(ctx, func(context.Context) error { return nil })
	require.NoError(t, err)
	require.True(t, ran)
}

func TestSaveIngest(t *testing.T) {
	st, _, ctx := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, st.SetLogCursor(ctx, "pg", 5))

	// A NUL in a text is removed instead of failing the batch.
	require.NoError(t, st.SaveIngest(ctx,
		[]LogError{{At: now, Source: "postgres", Severity: "ER\x00ROR", Message: "a\x00b"}},
		map[string]int64{"pg": 10, "pool": 3}))
	got, err := st.RecentErrors(ctx, "", 10, "")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "ab", got[0].Message)
	require.Equal(t, "ERROR", got[0].Severity)
	off, _, _ := st.LogCursor(ctx, "pg")
	require.Equal(t, int64(10), off)
	off, ok, _ := st.LogCursor(ctx, "pool")
	require.True(t, ok)
	require.Equal(t, int64(3), off)

	// A failed insert (NULL source is not allowed: we force a value
	// refused by the database) moves no position.
	_, err = st.pool.Exec(ctx, `ALTER TABLE log_errors ADD CONSTRAINT test_no_boom CHECK (message <> 'boom')`)
	require.NoError(t, err)
	err = st.SaveIngest(ctx,
		[]LogError{{At: now, Source: "postgres", Message: "ok"}, {At: now, Source: "postgres", Message: "boom"}},
		map[string]int64{"pg": 99})
	require.Error(t, err)
	off, _, _ = st.LogCursor(ctx, "pg")
	require.Equal(t, int64(10), off)
	got, _ = st.RecentErrors(ctx, "", 10, "")
	require.Len(t, got, 1)
}

func TestInsertErrors_StripsNUL(t *testing.T) {
	st, _, ctx := openStore(t)
	require.NoError(t, st.InsertErrors(ctx, []LogError{
		{At: time.Now(), Source: "pooler", Message: "x\x00y", Database: "d\x00b", User: "u\x00", SQLState: "\x0053300"}}))
	got, err := st.RecentErrors(ctx, "", 1, "")
	require.NoError(t, err)
	require.Equal(t, "xy", got[0].Message)
	require.Equal(t, "db", got[0].Database)
	require.Equal(t, "u", got[0].User)
	require.Equal(t, "53300", got[0].SQLState)
}

func TestStore_PgStatStatements(t *testing.T) {
	st, _, ctx := openStore(t)
	var n int
	require.NoError(t, st.pool.QueryRow(ctx,
		`SELECT count(*) FROM pg_extension WHERE extname='pg_stat_statements'`).Scan(&n))
	require.Equal(t, 1, n)
}

func TestLogCursors_Prefix(t *testing.T) {
	st, _, ctx := openStore(t)
	require.NoError(t, st.SetLogCursor(ctx, "pg:a.json", 10))
	require.NoError(t, st.SetLogCursor(ctx, "pg:a.json#head", -5))
	require.NoError(t, st.SetLogCursor(ctx, "pgx:other", 3))
	require.NoError(t, st.SetLogCursor(ctx, "pool", 7))
	got, err := st.LogCursors(ctx, "pg:")
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"pg:a.json": 10, "pg:a.json#head": -5}, got)
	none, err := st.LogCursors(ctx, "nothing:")
	require.NoError(t, err)
	require.Empty(t, none)
}

// A second open runs no ALTER TABLE: it would ask for an
// ACCESS EXCLUSIVE lock, which a read on another connection (ACCESS SHARE) blocks.
func TestOpen_NoAlterWhenColumnAbsent(t *testing.T) {
	st, stack, ctx := openStore(t)
	tx, err := st.pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(context.WithoutCancel(ctx))
	_, err = tx.Exec(ctx, `LOCK TABLE metrics, metrics_project IN ACCESS SHARE MODE`)
	require.NoError(t, err)

	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st2, err := Open(short, stack.AdminDSN)
	require.NoError(t, err, "opening must not wait for the lock")
	st2.Close()
}

// A metrics table created before the ingest columns gets them on open.
func TestOpen_AddsIngestColumns(t *testing.T) {
	st, stack, ctx := openStore(t)
	_, err := st.pool.Exec(ctx, `ALTER TABLE metrics DROP COLUMN lost_bytes, DROP COLUMN skipped_lines,
		DROP COLUMN lag_seconds, DROP COLUMN statements_evicted`)
	require.NoError(t, err)
	st2, err := Open(ctx, stack.AdminDSN)
	require.NoError(t, err)
	defer st2.Close()
	var n int
	require.NoError(t, st2.pool.QueryRow(ctx, `SELECT count(*)::int FROM information_schema.columns
		WHERE table_name = 'metrics' AND column_name IN ('lost_bytes','skipped_lines','lag_seconds','statements_evicted')`).Scan(&n))
	require.Equal(t, 4, n)
}

func TestIngestColumnsRoundTripAndSeries(t *testing.T) {
	st, _, ctx := openStore(t)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	for i, s := range []Sample{
		{LostBytes: 100, SkippedLines: 1, LagSeconds: 30, StatementsEvicted: 2},
		{LostBytes: 50, SkippedLines: 2, LagSeconds: 90, StatementsEvicted: 0},
		{LostBytes: 0, SkippedLines: 0, LagSeconds: 10, StatementsEvicted: 1},
	} {
		s.At = t0.Add(time.Duration(i) * time.Minute)
		require.NoError(t, st.InsertSample(ctx, s, nil))
	}
	last, ok, err := st.LatestSample(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 10, last.LagSeconds)
	require.Equal(t, int64(1), last.StatementsEvicted)
	got, err := st.Series(ctx, t0.Add(-time.Hour), 10*time.Minute)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, int64(150), got[0].LostBytes)
	require.Equal(t, 3, got[0].SkippedLines)
	require.Equal(t, 90, got[0].LagSeconds, "the largest lag of the slice")
	require.Equal(t, int64(3), got[0].StatementsEvicted)
}

func TestMemSince(t *testing.T) {
	st, _, ctx := openStore(t)
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	// Inserted out of order: MemSince returns them sorted by date.
	for _, i := range []int{3, 0, 2, 1} {
		s := Sample{At: t0.Add(time.Duration(i) * time.Minute)}
		if i != 2 {
			s.MemPercent = fp(90 + float64(i))
		}
		require.NoError(t, st.InsertSample(ctx, s, nil))
	}
	got, err := st.MemSince(ctx, t0.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, got, 3)
	for i, p := range got {
		require.True(t, p.At.Equal(t0.Add(time.Duration(i+1)*time.Minute)), p.At)
	}
	require.Equal(t, 91.0, *got[0].Percent)
	require.Nil(t, got[1].Percent, "a sample without memory stays nil")
	require.Equal(t, 93.0, *got[2].Percent)

	none, err := st.MemSince(ctx, t0.Add(time.Hour))
	require.NoError(t, err)
	require.Empty(t, none)
}

func TestProjectNames(t *testing.T) {
	st, _, ctx := openStore(t)
	got, err := st.ProjectNames(ctx, "basalith:project")
	require.NoError(t, err)
	require.NotNil(t, got, "empty but known list: not nil")
	require.Empty(t, got)
	for _, q := range []string{
		`CREATE DATABASE zeta`, `COMMENT ON DATABASE zeta IS 'basalith:project'`,
		`CREATE DATABASE alpha`, `COMMENT ON DATABASE alpha IS 'basalith:project'`,
		`CREATE DATABASE other`,
	} {
		_, err := st.pool.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	got, err = st.ProjectNames(ctx, "basalith:project")
	require.NoError(t, err)
	require.Equal(t, []string{"alpha", "zeta"}, got)
}

func TestProjectsFirstSeen(t *testing.T) {
	st, _, ctx := openStore(t)
	got, err := st.ProjectsFirstSeen(ctx, []string{"a", "b"})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Empty(t, got)

	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	for i, at := range []time.Time{t0.Add(5 * time.Minute), t0, t0.Add(10 * time.Minute)} {
		require.NoError(t, st.InsertSample(ctx, Sample{At: at, MaxConnections: 100},
			[]ProjectSample{{At: at, Project: "a", SizeBytes: 1}}))
		if i == 2 {
			require.NoError(t, st.InsertSample(ctx, Sample{At: at.Add(time.Minute), MaxConnections: 100},
				[]ProjectSample{{At: at.Add(time.Minute), Project: "b", SizeBytes: 1}, {At: at.Add(time.Minute), Project: "c", SizeBytes: 1}}))
		}
	}
	got, err = st.ProjectsFirstSeen(ctx, []string{"a", "b", "no-sample"})
	require.NoError(t, err)
	require.Len(t, got, 2) // c is not requested, no-sample has no sample
	require.True(t, got["a"].Equal(t0), got["a"])
	require.True(t, got["b"].Equal(t0.Add(11*time.Minute)), got["b"])

	got, err = st.ProjectsFirstSeen(ctx, []string{"b"})
	require.NoError(t, err)
	require.Len(t, got, 1)

	got, err = st.ProjectsFirstSeen(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Empty(t, got)
}

func TestErrorCountsByDatabase(t *testing.T) {
	st, _, ctx := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, st.InsertErrors(ctx, []LogError{
		{At: now.Add(-10 * time.Minute), Source: "postgres", Database: "blog", Message: "a"},
		{At: now.Add(-20 * time.Minute), Source: "postgres", Database: "blog", Message: "b"},
		{At: now.Add(-2 * time.Hour), Source: "postgres", Database: "blog", Message: "too old"},
		{At: now.Add(-5 * time.Minute), Source: "postgres", Database: "shop", Message: "c"},
		{At: now.Add(-5 * time.Minute), Source: "postgres", Message: "no database"},
		{At: now.Add(-5 * time.Minute), Source: "pooler", Database: "blog", Message: "pooler"},
	}))
	got, err := st.ErrorCountsByDatabase(ctx, "postgres", now.Add(-time.Hour))
	require.NoError(t, err)
	require.Equal(t, map[string]int{"blog": 2, "shop": 1}, got)

	got, err = st.ErrorCountsByDatabase(ctx, "postgres", now)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Empty(t, got)
}
