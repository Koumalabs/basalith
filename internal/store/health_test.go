package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var t0 = time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)

func count(t *testing.T, st *Store, q string) int {
	t.Helper()
	var n int
	require.NoError(t, st.pool.QueryRow(t.Context(), q).Scan(&n))
	return n
}

func TestInsertStatements_RoundTrip(t *testing.T) {
	st, _, ctx := openStore(t)
	bt := BaseTime{t0, "app", 120, 600, true}
	tq := TopQuery{t0, "app", -9223372036854775807, "SELECT 1", 5, 12.5, 5, 0, 0}
	require.NoError(t, st.InsertStatements(ctx, []BaseTime{bt}, []TopQuery{tq}))

	var got BaseTime
	require.NoError(t, st.pool.QueryRow(ctx, `SELECT at, project, calls, exec_ms, partial FROM base_time`).
		Scan(&got.At, &got.Project, &got.Calls, &got.ExecMs, &got.Partial))
	got.At = got.At.UTC()
	require.Equal(t, bt, got)

	var gq TopQuery
	require.NoError(t, st.pool.QueryRow(ctx, `SELECT start, project, queryid, query, calls, exec_ms, rows FROM base_queries`).
		Scan(&gq.Start, &gq.Project, &gq.QueryID, &gq.Query, &gq.Calls, &gq.ExecMs, &gq.Rows))
	gq.Start = gq.Start.UTC()
	require.Equal(t, tq, gq)
}

func TestInsertStatements_Idempotent(t *testing.T) {
	st, _, ctx := openStore(t)
	bt := []BaseTime{{t0, "app", 1, 2, false}}
	tq := []TopQuery{{t0, "app", 7, "SELECT 1", 1, 2, 1, 0, 0}}
	require.NoError(t, st.InsertStatements(ctx, bt, tq))
	require.NoError(t, st.InsertStatements(ctx, bt, tq))
	require.Equal(t, 1, count(t, st, `SELECT count(*) FROM base_time`))
	require.Equal(t, 1, count(t, st, `SELECT count(*) FROM base_queries`))
}

func TestInsertStatements_StripsNUL(t *testing.T) {
	st, _, ctx := openStore(t)
	require.NoError(t, st.InsertStatements(ctx, nil, []TopQuery{{t0, "app", 1, "SELECT\x00 1", 1, 1, 1, 0, 0}}))
	var q string
	require.NoError(t, st.pool.QueryRow(ctx, `SELECT query FROM base_queries`).Scan(&q))
	require.Equal(t, "SELECT 1", q)
}

type hourlyRow struct {
	Hour, First, Last time.Time
	Count             int
}

func readHourly(t *testing.T, st *Store) []hourlyRow {
	t.Helper()
	rows, err := st.pool.Query(t.Context(), `SELECT hour, count, first_at, last_at FROM log_errors_hourly ORDER BY hour`)
	require.NoError(t, err)
	defer rows.Close()
	var out []hourlyRow
	for rows.Next() {
		var r hourlyRow
		require.NoError(t, rows.Scan(&r.Hour, &r.Count, &r.First, &r.Last))
		r.Hour, r.First, r.Last = r.Hour.UTC(), r.First.UTC(), r.Last.UTC()
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func deadlock(at time.Time) LogError {
	return LogError{At: at, Source: "postgres", SQLState: "40P01", Database: "app", Message: "deadlock detected"}
}

func TestSaveIngest_HourlyAggregate(t *testing.T) {
	st, _, ctx := openStore(t)
	m := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	require.NoError(t, st.SaveIngest(ctx, []LogError{deadlock(m(5)), deadlock(m(20)), deadlock(m(61))}, nil))
	require.Equal(t, []hourlyRow{
		{t0, m(5), m(20), 2},
		{t0.Add(time.Hour), m(61), m(61), 1},
	}, readHourly(t, st))

	require.NoError(t, st.SaveIngest(ctx, []LogError{deadlock(m(40))}, nil))
	require.Equal(t, hourlyRow{t0, m(5), m(40), 3}, readHourly(t, st)[0])
}

func TestPurge_KeepsHourlyBeyondMaxErrors(t *testing.T) {
	st, _, ctx := openStore(t)
	at := t0.Add(time.Hour)
	var errs []LogError
	for i := 0; i < 5; i++ {
		errs = append(errs, deadlock(at.Add(time.Duration(i)*time.Second)))
	}
	require.NoError(t, st.SaveIngest(ctx, errs, nil))
	require.NoError(t, st.Purge(ctx, t0, 1, 100))
	require.Equal(t, 1, count(t, st, `SELECT count(*) FROM log_errors`))
	require.Equal(t, 5, count(t, st, `SELECT count FROM log_errors_hourly`))
}

func TestPurge_HealthTables(t *testing.T) {
	st, _, ctx := openStore(t)
	old, fresh := t0.Add(-time.Minute), t0.Add(time.Minute)
	require.NoError(t, st.InsertStatements(ctx,
		[]BaseTime{{old, "app", 1, 1, false}, {fresh, "app", 1, 1, false}},
		[]TopQuery{{old, "app", 1, "a", 1, 1, 1, 0, 0}, {fresh, "app", 2, "b", 1, 1, 1, 0, 0}}))
	require.NoError(t, st.SaveIngest(ctx, []LogError{deadlock(old), deadlock(fresh)}, nil))
	require.NoError(t, st.Purge(ctx, t0, 100, 100))
	require.Equal(t, 1, count(t, st, `SELECT count(*) FROM base_time WHERE at = '`+fresh.Format(time.RFC3339)+`'`))
	require.Equal(t, 1, count(t, st, `SELECT count(*) FROM base_time`))
	require.Equal(t, 1, count(t, st, `SELECT count(*) FROM base_queries`))
	require.Equal(t, 1, count(t, st, `SELECT count(*) FROM log_errors_hourly`))
}

func putTimes(t *testing.T, st *Store, rows ...BaseTime) {
	t.Helper()
	require.NoError(t, st.InsertStatements(t.Context(), rows, nil))
}

func TestBaseWindows(t *testing.T) {
	st, _, ctx := openStore(t)
	now := t0
	putTimes(t, st,
		BaseTime{now.Add(-20 * time.Minute), "app", 100, 1000, false},
		BaseTime{now.Add(-10 * time.Minute), "app", 100, 2000, true},
		BaseTime{now.Add(-time.Minute), "app", 50, 500, false})
	got, err := st.BaseWindows(ctx, now.Add(-15*time.Minute))
	require.NoError(t, err)
	w := got["app"]
	require.Equal(t, int64(150), w.Calls)
	require.Equal(t, 2500.0, w.ExecMs)
	require.True(t, w.Partial)
	require.True(t, now.Add(-time.Minute).Equal(w.Last))
}

func TestBaseBaselines(t *testing.T) {
	st, _, ctx := openStore(t)
	var rows []BaseTime
	for i := 0; i < 30; i++ {
		rows = append(rows, BaseTime{t0.Add(time.Duration(i) * 15 * time.Minute), "app", 100, float64(100 * (i%3 + 1)), false})
	}
	until := t0.Add(31 * 15 * time.Minute)
	rows = append(rows,
		BaseTime{t0.Add(30 * 15 * time.Minute), "app", 99, 900, false},
		BaseTime{until, "app", 100, 99999, false})
	putTimes(t, st, rows...)
	got, err := st.BaseBaselines(ctx, t0, until, 100)
	require.NoError(t, err)
	b := got["app"]
	require.Equal(t, 30, b.Windows)
	require.Equal(t, 2.0, b.MedianMs)
	require.True(t, t0.Equal(b.FirstAt))
}

func TestBaseMinutes(t *testing.T) {
	st, _, ctx := openStore(t)
	putTimes(t, st,
		BaseTime{t0.Add(2 * time.Minute), "app", 3, 3, false},
		BaseTime{t0, "app", 1, 1, false},
		BaseTime{t0.Add(time.Minute), "app", 2, 2, true},
		BaseTime{t0.Add(time.Minute), "other", 9, 9, false})
	got, err := st.BaseMinutes(ctx, "app", t0.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, int64(2), got[0].Calls)
	require.Equal(t, int64(3), got[1].Calls)
	require.True(t, got[0].Partial)
}

func TestBaseSeries(t *testing.T) {
	st, _, ctx := openStore(t)
	var rows []BaseTime
	for i := 0; i < 6; i++ {
		at := t0.Add(time.Duration(i) * time.Minute)
		rows = append(rows, BaseTime{at, "app", 10, 100, i == 5})
		_, err := st.pool.Exec(ctx, `INSERT INTO metrics_project (at, project, connections, queries_per_sec) VALUES ($1,'app',$2,$3)`,
			at, i+1, float64(i))
		require.NoError(t, err)
	}
	putTimes(t, st, rows...)
	// Minute with metrics only, in a third slice.
	_, err := st.pool.Exec(ctx, `INSERT INTO metrics_project (at, project, connections) VALUES ($1,'app',4)`, t0.Add(10*time.Minute))
	require.NoError(t, err)

	got, err := st.BaseSeries(ctx, "app", t0, 5*time.Minute)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.True(t, t0.Equal(got[0].Start))
	require.Equal(t, int64(50), got[0].Calls)
	require.Equal(t, 500.0, got[0].ExecMs)
	require.False(t, got[0].Partial)
	require.InDelta(t, 3.0, *got[0].Connections, 1e-9)
	require.Equal(t, int64(10), got[1].Calls)
	require.True(t, got[1].Partial)
	require.Equal(t, int64(0), got[2].Calls)
	require.InDelta(t, 4.0, *got[2].Connections, 1e-9)
	require.Nil(t, got[2].QueriesPerSec)
}

func TestPeriodQueries(t *testing.T) {
	st, _, ctx := openStore(t)
	require.NoError(t, st.InsertStatements(ctx, nil, []TopQuery{
		{t0, "app", 1, "old", 5, 100, 5, 0, 0},
		{t0.Add(5 * time.Minute), "app", 1, "recent", 3, 50, 3, 0, 0},
		{t0, "app", 2, "other query", 1, 10, 1, 0, 0},
		{t0, "other", 3, "elsewhere", 1, 500, 1, 0, 0},
	}))
	got, err := st.PeriodQueries(ctx, "app", t0, 10)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, PeriodQuery{"app", 1, "recent", 8, 150, 8, 0, 0}, got[0])
	got, err = st.PeriodQueries(ctx, "app", t0, 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	got, err = st.PeriodQueries(ctx, "", t0, 10)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, "other", got[0].Project)
}

func TestErrorSummaries(t *testing.T) {
	st, _, ctx := openStore(t)
	now := t0.Add(30 * time.Minute)
	put := func(h time.Duration, db, msg string, n int) {
		at := t0.Add(h)
		_, err := st.pool.Exec(ctx, `INSERT INTO log_errors_hourly (hour, database, source, sqlstate, message, count, first_at, last_at)
			VALUES ($1,$2,'pg','40P01',$3,$4,$1,$1)`, at.Truncate(time.Hour), db, msg, n)
		require.NoError(t, err)
	}
	put(-30*time.Hour, "app", "older", 9)
	put(-23*time.Hour, "app", "deadlock", 2)
	put(-time.Hour, "app", "deadlock", 3)
	put(0, "app", "deadlock", 4)
	put(0, "app", "rare", 1)
	put(0, "other", "elsewhere", 20)

	got, err := st.ErrorSummaries(ctx, "app", now.Add(-24*time.Hour), now, 10)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "deadlock", got[0].Message)
	require.Equal(t, 9, got[0].Count)
	require.Equal(t, 2, got[0].Hourly[0])
	require.Equal(t, 3, got[0].Hourly[22])
	require.Equal(t, 4, got[0].Hourly[23])
	require.Equal(t, "rare", got[1].Message)

	all, err := st.ErrorSummaries(ctx, "", now.Add(-24*time.Hour), now, 10)
	require.NoError(t, err)
	require.Len(t, all, 3)
	require.Equal(t, "elsewhere", all[0].Message)
}

// Many distinct messages: the read returns at most limit groups,
// the most frequent, with their hourly bars.
func TestErrorSummaries_LimitedInSQL(t *testing.T) {
	st, _, ctx := openStore(t)
	now := t0.Add(30 * time.Minute)
	// 300 messages seen once each, in two hours.
	_, err := st.pool.Exec(ctx, `INSERT INTO log_errors_hourly (hour, database, source, sqlstate, message, count, first_at, last_at)
		SELECT $1::timestamptz - (i % 2) * interval '1 hour', 'app', 'postgres', '42P01', 'm' || i, 1, $1, $1
		FROM generate_series(1, 300) i`, t0)
	require.NoError(t, err)
	_, err = st.pool.Exec(ctx, `INSERT INTO log_errors_hourly (hour, database, source, sqlstate, message, count, first_at, last_at)
		VALUES ($1,'app','postgres','40P01','frequent',7,$1,$1), ($1 - interval '1 hour','app','postgres','40P01','frequent',2,$1,$1)`, t0)
	require.NoError(t, err)

	got, err := st.ErrorSummaries(ctx, "app", now.Add(-24*time.Hour), now, 5)
	require.NoError(t, err)
	require.Len(t, got, 5)
	require.Equal(t, "frequent", got[0].Message)
	require.Equal(t, 9, got[0].Count)
	require.Equal(t, 7, got[0].Hourly[23])
	require.Equal(t, 2, got[0].Hourly[22])
	for _, g := range got[1:] {
		require.Equal(t, 1, g.Count)
	}
	all, err := st.ErrorSummaries(ctx, "", now.Add(-24*time.Hour), now, 50)
	require.NoError(t, err)
	require.Len(t, all, 50)
}

// One-hour period: the count covers the period, the bars the
// 24 hours; 7-day period: the count covers 7 days, the bars
// always 24 hours.
func TestErrorSummaries_HourlyAlways24h(t *testing.T) {
	st, _, ctx := openStore(t)
	now := t0.Add(30 * time.Minute)
	put := func(h time.Duration, n int) {
		at := t0.Add(h)
		_, err := st.pool.Exec(ctx, `INSERT INTO log_errors_hourly (hour, database, source, sqlstate, message, count, first_at, last_at)
			VALUES ($1,'app','pg','40P01','deadlock',$2,$1,$1)`, at, n)
		require.NoError(t, err)
	}
	put(-3*24*time.Hour, 50)
	put(-6*time.Hour, 5)
	put(0, 1)

	h1, err := st.ErrorSummaries(ctx, "app", now.Add(-time.Hour), now, 10)
	require.NoError(t, err)
	require.Len(t, h1, 1)
	require.Equal(t, 1, h1[0].Count)
	require.Equal(t, 5, h1[0].Hourly[17])
	require.Equal(t, 1, h1[0].Hourly[23])

	d7, err := st.ErrorSummaries(ctx, "app", now.Add(-7*24*time.Hour), now, 10)
	require.NoError(t, err)
	require.Len(t, d7, 1)
	require.Equal(t, 56, d7[0].Count)
	sum := 0
	for _, n := range d7[0].Hourly {
		sum += n
	}
	require.Equal(t, 6, sum)

	// A group with no error in the 24 hours comes out, empty bars.
	old, err := st.ErrorSummaries(ctx, "app", now.Add(-7*24*time.Hour), now.Add(48*time.Hour), 10)
	require.NoError(t, err)
	require.Len(t, old, 1)
	require.Equal(t, [24]int{}, old[0].Hourly)
}

// Total per hour of a database over 24 hours, without the other databases or the
// older hours.
func TestErrorsHourly(t *testing.T) {
	st, _, ctx := openStore(t)
	now := t0.Add(30 * time.Minute)
	put := func(h time.Duration, db, msg string, n int) {
		at := t0.Add(h)
		_, err := st.pool.Exec(ctx, `INSERT INTO log_errors_hourly (hour, database, source, sqlstate, message, count, first_at, last_at)
			VALUES ($1,$2,'pg','40P01',$3,$4,$1,$1)`, at, db, msg, n)
		require.NoError(t, err)
	}
	put(-24*time.Hour, "app", "older", 9)
	put(-23*time.Hour, "app", "a", 2)
	put(-6*time.Hour, "app", "a", 3)
	put(-6*time.Hour, "app", "b", 4)
	put(0, "app", "a", 1)
	put(0, "other", "a", 20)

	got, err := st.ErrorsHourly(ctx, "app", now)
	require.NoError(t, err)
	var want [24]int
	want[0], want[17], want[23] = 2, 7, 1
	require.Equal(t, want, got)

	none, err := st.ErrorsHourly(ctx, "empty", now)
	require.NoError(t, err)
	require.Equal(t, [24]int{}, none)
}

// Most frequent message of each named database, one row per database.
func TestTopErrorMessages(t *testing.T) {
	st, _, ctx := openStore(t)
	put := func(hour time.Time, db, source, msg string, n int, last time.Time) {
		_, err := st.pool.Exec(ctx, `INSERT INTO log_errors_hourly (hour, database, source, sqlstate, message, count, first_at, last_at)
			VALUES ($1,$2,$3,'',$4,$5,$1,$6)`, hour, db, source, msg, n, last)
		require.NoError(t, err)
	}
	put(t0, "app", "postgres", "rare", 1, t0)
	put(t0, "app", "postgres", "frequent", 3, t0)
	put(t0.Add(-time.Hour), "app", "postgres", "rare", 3, t0) // 4 in total...
	put(t0.Add(-3*time.Hour), "app", "postgres", "old", 50, t0)
	put(t0, "other", "postgres", "tie-old", 2, t0)
	put(t0, "other", "postgres", "tie-recent", 2, t0.Add(time.Minute))
	put(t0, "other", "pooler", "pooler", 90, t0)
	put(t0, "ignored", "postgres", "x", 9, t0)

	got, err := st.TopErrorMessages(ctx, "postgres", t0.Add(-time.Hour), []string{"app", "other", "empty"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"app": "rare", "other": "tie-recent"}, got)

	got, err = st.TopErrorMessages(ctx, "postgres", t0, nil)
	require.NoError(t, err)
	require.Empty(t, got)
}

// The hourly aggregate has its ceiling: the most recent hours stay.
func TestPurge_CapsHourly(t *testing.T) {
	st, _, ctx := openStore(t)
	for i := 0; i < 5; i++ {
		at := t0.Add(time.Duration(i) * time.Hour)
		require.NoError(t, st.SaveIngest(ctx, []LogError{deadlock(at)}, nil))
	}
	require.NoError(t, st.Purge(ctx, t0.Add(-time.Hour), 100, 3))
	rows := readHourly(t, st)
	require.Len(t, rows, 3)
	require.Equal(t, t0.Add(2*time.Hour), rows[0].Hour)
}

// The text comes from the most recent slice that has one, and only the requested
// database counts.
func TestPeriodQueries_TextFromLatestBucket(t *testing.T) {
	st, _, ctx := openStore(t)
	require.NoError(t, st.InsertStatements(ctx, nil, []TopQuery{
		{t0, "app", 1, "old", 1, 10, 1, 0, 0},
		{t0.Add(5 * time.Minute), "app", 1, "recent", 1, 10, 1, 0, 0},
		{t0.Add(10 * time.Minute), "app", 1, "", 1, 10, 1, 0, 0},
		{t0.Add(-5 * time.Minute), "app", 1, "out of period", 1, 10, 1, 0, 0},
		{t0.Add(15 * time.Minute), "other", 1, "other database", 1, 1, 1, 0, 0},
		{t0, "app", 2, "", 1, 1, 1, 0, 0},
	}))
	got, err := st.PeriodQueries(ctx, "app", t0, 10)
	require.NoError(t, err)
	require.Equal(t, []PeriodQuery{{"app", 1, "recent", 3, 30, 3, 0, 0}, {"app", 2, "", 1, 1, 1, 0, 0}}, got)
	all, err := st.PeriodQueries(ctx, "", t0, 10)
	require.NoError(t, err)
	require.Equal(t, []PeriodQuery{{"app", 1, "recent", 3, 30, 3, 0, 0}, {"app", 2, "", 1, 1, 1, 0, 0}, {"other", 1, "other database", 1, 1, 1, 0, 0}}, all)
}

func TestPeriodQueries_Blocks(t *testing.T) {
	st, _, ctx := openStore(t)
	require.NoError(t, st.InsertStatements(ctx, nil, []TopQuery{
		{Start: t0, Project: "app", QueryID: 1, Query: "a", Calls: 1, BlksHit: 100, BlksRead: 0},
		{Start: t0.Add(5 * time.Minute), Project: "app", QueryID: 1, Query: "a", Calls: 1, BlksHit: 50, BlksRead: 50},
		{Start: t0, Project: "app", QueryID: 2, Query: "b", Calls: 1},
	}))
	got, err := st.PeriodQueries(ctx, "app", t0, 10)
	require.NoError(t, err)
	byID := map[int64]PeriodQuery{}
	for _, q := range got {
		byID[q.QueryID] = q
	}
	require.Equal(t, int64(150), byID[1].BlksHit)
	require.Equal(t, int64(50), byID[1].BlksRead)
	require.Equal(t, int64(0), byID[2].BlksHit)
	require.Equal(t, int64(0), byID[2].BlksRead)
}

// Migration of a base_queries table created before the block columns: the
// columns arrive, the old row is 0/0, replaying the schema changes nothing.
func TestSchema_BaseQueriesBlocksMigration(t *testing.T) {
	st, _, ctx := openStore(t)
	for _, q := range []string{
		`DROP TABLE base_queries`,
		`CREATE TABLE base_queries (
			project text NOT NULL, start timestamptz NOT NULL, queryid bigint NOT NULL,
			query text NOT NULL DEFAULT '', calls bigint NOT NULL DEFAULT 0,
			exec_ms double precision NOT NULL DEFAULT 0, rows bigint NOT NULL DEFAULT 0,
			PRIMARY KEY (project, start, queryid))`,
		`INSERT INTO base_queries (project, start, queryid, query, calls) VALUES ('app', now(), 1, 'old', 4)`,
	} {
		_, err := st.pool.Exec(ctx, q)
		require.NoError(t, err)
	}
	for i := 0; i < 2; i++ {
		require.NoError(t, applySchema(ctx, st.pool), "passe %d", i)
		var n int
		require.NoError(t, st.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'base_queries' AND column_name IN ('blks_hit','blks_read')`).Scan(&n))
		require.Equal(t, 2, n)
		var calls, hit, read int64
		require.NoError(t, st.pool.QueryRow(ctx, `SELECT calls, blks_hit, blks_read FROM base_queries`).Scan(&calls, &hit, &read))
		require.Equal(t, [3]int64{4, 0, 0}, [3]int64{calls, hit, read})
	}
}
