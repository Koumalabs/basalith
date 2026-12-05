package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// BaseTime is the query time of a database over one minute: difference in
// pg_stat_statements between two samples.
type BaseTime struct {
	At      time.Time
	Project string
	Calls   int64
	ExecMs  float64
	Partial bool // sample that covers only part of the minute
}

// TopQuery is an expensive query of a database over a 5-minute slice.
type TopQuery struct {
	Start   time.Time
	Project string
	QueryID int64
	Query   string
	Calls   int64
	ExecMs  float64
	Rows    int64
	// Blocks read from the cache (hit) and outside the cache (read) during the slice.
	BlksHit  int64
	BlksRead int64
}

// InsertStatements writes the time per database and the retained queries in a
// single transaction. Replaying the same rows has no effect.
func (s *Store) InsertStatements(ctx context.Context, times []BaseTime, top []TopQuery) error {
	if len(times) == 0 && len(top) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("writing statistics: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	b := &pgx.Batch{}
	for _, t := range times {
		b.Queue(`INSERT INTO base_time (project, at, calls, exec_ms, partial)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT (project, at) DO NOTHING`,
			noNUL(t.Project), t.At, t.Calls, t.ExecMs, t.Partial)
	}
	for _, q := range top {
		b.Queue(`INSERT INTO base_queries (project, start, queryid, query, calls, exec_ms, rows, blks_hit, blks_read)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT (project, start, queryid) DO NOTHING`,
			noNUL(q.Project), q.Start, q.QueryID, noNUL(q.Query), q.Calls, q.ExecMs, q.Rows, q.BlksHit, q.BlksRead)
	}
	if err := drainBatch(tx.SendBatch(ctx, b), b.Len()); err != nil {
		return fmt.Errorf("writing statistics: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("writing statistics: %w", err)
	}
	return nil
}

// hourlyKey identifies a group of errors of the hourly table.
type hourlyKey struct {
	hour                                time.Time
	database, source, sqlstate, message string
}

type hourlyVal struct {
	count       int
	first, last time.Time
}

// queueHourly queues the hourly aggregate of errors: one upsert per
// distinct group, not one per error.
func queueHourly(b *pgx.Batch, errs []LogError) {
	groups := map[hourlyKey]*hourlyVal{}
	var order []hourlyKey
	for _, e := range errs {
		k := hourlyKey{e.At.UTC().Truncate(time.Hour), noNUL(e.Database), noNUL(e.Source), noNUL(e.SQLState), noNUL(e.Message)}
		v := groups[k]
		if v == nil {
			groups[k] = &hourlyVal{1, e.At, e.At}
			order = append(order, k)
			continue
		}
		v.count++
		if e.At.Before(v.first) {
			v.first = e.At
		}
		if e.At.After(v.last) {
			v.last = e.At
		}
	}
	for _, k := range order {
		v := groups[k]
		b.Queue(`INSERT INTO log_errors_hourly (hour, database, source, sqlstate, message, count, first_at, last_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT (hour, database, source, sqlstate, message) DO UPDATE SET
				count = log_errors_hourly.count + EXCLUDED.count,
				first_at = least(log_errors_hourly.first_at, EXCLUDED.first_at),
				last_at = greatest(log_errors_hourly.last_at, EXCLUDED.last_at)`,
			k.hour, k.database, k.source, k.sqlstate, k.message, v.count, v.first, v.last)
	}
}

// BaseWindow adds up the query time of a database over a window.
type BaseWindow struct {
	Calls   int64
	ExecMs  float64
	Partial bool      // at least one partial sample in the window
	Last    time.Time // last sample of the window
}

// BaseWindows sums, per database, the base_time rows with at >= since.
func (s *Store) BaseWindows(ctx context.Context, since time.Time) (map[string]BaseWindow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT project, sum(calls)::bigint, sum(exec_ms), bool_or(partial), max(at)
		FROM base_time WHERE at >= $1 GROUP BY project`, since)
	if err != nil {
		return nil, fmt.Errorf("reading time per database: %w", err)
	}
	defer rows.Close()
	out := map[string]BaseWindow{}
	for rows.Next() {
		var p string
		var w BaseWindow
		if err := rows.Scan(&p, &w.Calls, &w.ExecMs, &w.Partial, &w.Last); err != nil {
			return nil, fmt.Errorf("reading time per database: %w", err)
		}
		out[p] = w
	}
	return out, rows.Err()
}

// Baseline is the usual average time of a database: median of the
// 15 fairly active minutes.
type Baseline struct {
	MedianMs float64   // median of the average time per call, in ms
	Windows  int       // windows kept
	FirstAt  time.Time // first sample of the database, whole table
}

// BaseTimeBetween: query time of a database over the rows with at in
// [from, to).
func (s *Store) BaseTimeBetween(ctx context.Context, project string, from, to time.Time) (float64, error) {
	var ms float64
	if err := s.pool.QueryRow(ctx, `
		SELECT coalesce(sum(exec_ms), 0) FROM base_time WHERE project = $1 AND at >= $2 AND at < $3`,
		project, from, to).Scan(&ms); err != nil {
		return 0, fmt.Errorf("reading the time of a database: %w", err)
	}
	return ms, nil
}

// BaseBaselines computes, for each database with samples in
// [since, until), the median of the average time (Σexec ÷ Σcalls) of the
// 15-minute windows with at least minCalls calls. A database without an active
// enough window is returned with Windows = 0.
func (s *Store) BaseBaselines(ctx context.Context, since, until time.Time, minCalls int64) (map[string]Baseline, error) {
	rows, err := s.pool.Query(ctx, `
		WITH w AS (
			SELECT project, date_bin('15 minutes', at, 'epoch'::timestamptz) AS win,
				sum(calls) AS calls, sum(exec_ms) AS exec_ms
			FROM base_time WHERE at >= $1 AND at < $2 GROUP BY 1, 2
		), m AS (
			SELECT project,
				percentile_cont(0.5) WITHIN GROUP (ORDER BY exec_ms / calls) FILTER (WHERE calls >= $3 AND calls > 0) AS median,
				count(*) FILTER (WHERE calls >= $3 AND calls > 0) AS windows
			FROM w GROUP BY project
		)
		SELECT m.project, coalesce(m.median, 0), m.windows,
			(SELECT min(at) FROM base_time b WHERE b.project = m.project)
		FROM m`, since, until, minCalls)
	if err != nil {
		return nil, fmt.Errorf("reading the baseline per database: %w", err)
	}
	defer rows.Close()
	out := map[string]Baseline{}
	for rows.Next() {
		var p string
		var b Baseline
		if err := rows.Scan(&p, &b.MedianMs, &b.Windows, &b.FirstAt); err != nil {
			return nil, fmt.Errorf("reading the baseline per database: %w", err)
		}
		out[p] = b
	}
	return out, rows.Err()
}

// BaseMinutes returns the rows of a database since since, from the oldest to
// the most recent.
func (s *Store) BaseMinutes(ctx context.Context, project string, since time.Time) ([]BaseTime, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT at, project, calls, exec_ms, partial
		FROM base_time WHERE project = $1 AND at >= $2 ORDER BY at`, project, since)
	if err != nil {
		return nil, fmt.Errorf("reading the minutes of a database: %w", err)
	}
	defer rows.Close()
	var out []BaseTime
	for rows.Next() {
		var t BaseTime
		if err := rows.Scan(&t.At, &t.Project, &t.Calls, &t.ExecMs, &t.Partial); err != nil {
			return nil, fmt.Errorf("reading the minutes of a database: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// BasePoint is a slice of a database's curve.
type BasePoint struct {
	Start         time.Time
	Calls         int64
	ExecMs        float64
	Partial       bool
	QueriesPerSec *float64 // nil without a metrics sample in the slice
	Connections   *float64
}

// BaseSeries cuts into slices of bucket, from since, the query time
// (sum) and the database metrics (average). A slice exists only if
// one of the two tables has a row in it.
func (s *Store) BaseSeries(ctx context.Context, project string, since time.Time, bucket time.Duration) ([]BasePoint, error) {
	rows, err := s.pool.Query(ctx, `
		WITH t AS (
			SELECT date_bin($3::interval, at, 'epoch'::timestamptz) AS b,
				sum(calls)::bigint AS calls, sum(exec_ms) AS exec_ms, bool_or(partial) AS partial
			FROM base_time WHERE project = $1 AND at >= $2 GROUP BY 1
		), m AS (
			SELECT date_bin($3::interval, at, 'epoch'::timestamptz) AS b,
				avg(queries_per_sec) AS qps, avg(connections)::float8 AS conns
			FROM metrics_project WHERE project = $1 AND at >= $2 GROUP BY 1
		)
		SELECT coalesce(t.b, m.b), coalesce(t.calls, 0), coalesce(t.exec_ms, 0), coalesce(t.partial, false),
			m.qps, m.conns
		FROM t FULL JOIN m ON t.b = m.b ORDER BY 1`, project, since, bucket)
	if err != nil {
		return nil, fmt.Errorf("reading the series of a database: %w", err)
	}
	defer rows.Close()
	var out []BasePoint
	for rows.Next() {
		var p BasePoint
		if err := rows.Scan(&p.Start, &p.Calls, &p.ExecMs, &p.Partial, &p.QueriesPerSec, &p.Connections); err != nil {
			return nil, fmt.Errorf("reading the series of a database: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PeriodQuery is an expensive query accumulated over a period.
type PeriodQuery struct {
	Project string
	QueryID int64
	Query   string
	Calls   int64
	ExecMs  float64
	Rows    int64
	// Sum of the period's blocks: the cache rate is computed from it.
	BlksHit  int64
	BlksRead int64
}

// periodQueriesSQL aggregates without the text (one max(start) per group, not an
// array of all the texts of the period), then reads the text of only the
// rows kept by primary key. %s: filter on the database, or nothing.
const periodQueriesSQL = `
	WITH g AS (
		SELECT project, queryid, sum(calls)::bigint AS calls, sum(exec_ms) AS exec_ms,
			sum(rows)::bigint AS rows, sum(blks_hit)::bigint AS blks_hit,
			sum(blks_read)::bigint AS blks_read, max(start) FILTER (WHERE query <> '') AS ts
		FROM base_queries WHERE start >= $1 %s
		GROUP BY project, queryid ORDER BY sum(exec_ms) DESC, project, queryid LIMIT $2
	)
	SELECT g.project, g.queryid, coalesce(q.query, ''), g.calls, g.exec_ms, g.rows, g.blks_hit, g.blks_read
	FROM g LEFT JOIN base_queries q ON q.project = g.project AND q.start = g.ts AND q.queryid = g.queryid
	ORDER BY g.exec_ms DESC, g.project, g.queryid`

// PeriodQueries sums the base_queries slices from start >= since by
// (database, queryid), from the most expensive to the least. The text is that of the
// most recent slice that has one. project "": all databases.
func (s *Store) PeriodQueries(ctx context.Context, project string, since time.Time, limit int) ([]PeriodQuery, error) {
	var rows pgx.Rows
	var err error
	if project == "" {
		rows, err = s.pool.Query(ctx, fmt.Sprintf(periodQueriesSQL, ""), since, limit)
	} else {
		rows, err = s.pool.Query(ctx, fmt.Sprintf(periodQueriesSQL, "AND project = $3"), since, limit, project)
	}
	if err != nil {
		return nil, fmt.Errorf("reading expensive queries: %w", err)
	}
	defer rows.Close()
	var out []PeriodQuery
	for rows.Next() {
		var q PeriodQuery
		if err := rows.Scan(&q.Project, &q.QueryID, &q.Query, &q.Calls, &q.ExecMs, &q.Rows, &q.BlksHit, &q.BlksRead); err != nil {
			return nil, fmt.Errorf("reading expensive queries: %w", err)
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// ErrorSummary groups the errors with the same cause: Count, First and Last over
// the requested period, Hourly over the 24 hours ending at now, whatever
// the period.
type ErrorSummary struct {
	Database, Source, SQLState, Message string
	Count                               int
	First, Last                         time.Time
	Hourly                              [24]int // [23] = hour of now, [0] = 23 h before
}

// errorSummariesSQL keeps in SQL the limit most frequent groups (then
// the most recent) of the period, then reads only the last 24 hours of
// those groups ($3). A group with no hour in those 24 hours still comes out
// (LEFT JOIN, null hour). %s: filter on the database, or nothing.
const errorSummariesSQL = `
	WITH g AS (
		SELECT database, source, sqlstate, message, sum(count)::int AS n,
			min(first_at) AS first, max(last_at) AS last
		FROM log_errors_hourly WHERE hour >= $1 %s
		GROUP BY database, source, sqlstate, message
		ORDER BY sum(count) DESC, max(last_at) DESC, database, source, sqlstate, message LIMIT $2
	)
	SELECT g.database, g.source, g.sqlstate, g.message, g.n, g.first, g.last, h.hour, coalesce(h.count, 0)
	FROM g LEFT JOIN log_errors_hourly h ON h.database = g.database AND h.source = g.source
		AND h.sqlstate = g.sqlstate AND h.message = g.message AND h.hour >= $3
	ORDER BY g.n DESC, g.last DESC, g.database, g.source, g.sqlstate, g.message, h.hour`

// ErrorSummaries groups log_errors_hourly (hour >= since truncated to the hour)
// by (database, source, sqlstate, message), from the most frequent to the most recent, at
// most limit groups. The Hourly bars always cover the 24 hours
// ending at now. database "": all databases.
func (s *Store) ErrorSummaries(ctx context.Context, database string, since, now time.Time, limit int) ([]ErrorSummary, error) {
	from := since.Truncate(time.Hour)
	nowHour := now.Truncate(time.Hour)
	day := nowHour.Add(-23 * time.Hour)
	var rows pgx.Rows
	var err error
	if database == "" {
		rows, err = s.pool.Query(ctx, fmt.Sprintf(errorSummariesSQL, ""), from, limit, day)
	} else {
		rows, err = s.pool.Query(ctx, fmt.Sprintf(errorSummariesSQL, "AND database = $4"), from, limit, day, database)
	}
	if err != nil {
		return nil, fmt.Errorf("reading errors per hour: %w", err)
	}
	defer rows.Close()
	var out []ErrorSummary
	for rows.Next() {
		var e ErrorSummary
		var hour *time.Time
		var n int
		if err := rows.Scan(&e.Database, &e.Source, &e.SQLState, &e.Message, &e.Count, &e.First, &e.Last, &hour, &n); err != nil {
			return nil, fmt.Errorf("reading errors per hour: %w", err)
		}
		// The rows of a group follow each other.
		if k := len(out) - 1; k < 0 || out[k].Database != e.Database || out[k].Source != e.Source ||
			out[k].SQLState != e.SQLState || out[k].Message != e.Message {
			out = append(out, e)
		}
		if hour == nil {
			continue
		}
		if i := 23 - int(nowHour.Sub(hour.Truncate(time.Hour))/time.Hour); i >= 0 && i < 24 {
			out[len(out)-1].Hourly[i] += n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading errors per hour: %w", err)
	}
	return out, nil
}

// ErrorsHourly: total of the database's errors per hour over the 24 hours
// ending at the hour of now ([23] = hour of now, [0] = 23 h before), whatever
// the displayed period.
func (s *Store) ErrorsHourly(ctx context.Context, database string, now time.Time) ([24]int, error) {
	var out [24]int
	nowHour := now.Truncate(time.Hour)
	rows, err := s.pool.Query(ctx, `
		SELECT hour, sum(count)::int FROM log_errors_hourly
		WHERE database = $1 AND hour >= $2 AND hour <= $3 GROUP BY hour`,
		database, nowHour.Add(-23*time.Hour), nowHour)
	if err != nil {
		return out, fmt.Errorf("reading 24 h errors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var hour time.Time
		var n int
		if err := rows.Scan(&hour, &n); err != nil {
			return out, fmt.Errorf("reading 24 h errors: %w", err)
		}
		if i := 23 - int(nowHour.Sub(hour.Truncate(time.Hour))/time.Hour); i >= 0 && i < 24 {
			out[i] += n
		}
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("reading 24 h errors: %w", err)
	}
	return out, nil
}

// TopErrorMessages: for each named database that has any, the most frequent
// source error message since since truncated to the hour (the most
// recent on a tie). One row per database.
func (s *Store) TopErrorMessages(ctx context.Context, source string, since time.Time, databases []string) (map[string]string, error) {
	out := map[string]string{}
	if len(databases) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (database) database, message FROM (
			SELECT database, message, sum(count) AS n, max(last_at) AS last
			FROM log_errors_hourly
			WHERE hour >= $1 AND source = $2 AND database = ANY($3::text[])
			GROUP BY database, sqlstate, message
		) g ORDER BY database, n DESC, last DESC, message`,
		since.Truncate(time.Hour), source, databases)
	if err != nil {
		return nil, fmt.Errorf("reading the most frequent errors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var db, msg string
		if err := rows.Scan(&db, &msg); err != nil {
			return nil, fmt.Errorf("reading the most frequent errors: %w", err)
		}
		out[db] = msg
	}
	return out, rows.Err()
}
