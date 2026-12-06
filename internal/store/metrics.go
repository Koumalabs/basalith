package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// collectLockKey: lock of the collector pass, held by one console at a time.
const collectLockKey int64 = 7022857783

// sampleSeconds: duration of a sample, for the error rate.
const sampleSeconds = 60.0

// Sample is a server sample.
type Sample struct {
	At                                  time.Time
	CPUPercent, MemPercent, DiskPercent *float64
	Connections, MaxConnections         int
	QueriesPerSec, TransactionsPerSec   *float64 // nil: empty slice (reset)
	PgErrors, PoolerErrors              int
	PoolerWaiting                       int
	LogBytes                            int64 // size of the Postgres log folder
	// What reading could not capture during this sample (see schema.sql).
	LostBytes         int64
	SkippedLines      int
	LagSeconds        int
	StatementsEvicted int64
}

// ProjectSample is the sample of a project.
type ProjectSample struct {
	At            time.Time
	Project       string
	Connections   int
	QueriesPerSec *float64 // calls/s of non-superuser roles; nil: not measurable
	SizeBytes     int64
}

// LogError is an error retained from a log.
type LogError struct {
	At                                          time.Time
	Source                                      string // "postgres" | "pooler"
	Severity, SQLState, Database, User, Message string
}

// Bucket is the aggregate of a time slice.
type Bucket struct {
	Start                               time.Time
	CPUPercent, MemPercent, DiskPercent *float64 // moyenne
	Connections, MaxConnections         *int     // maximum
	QueriesPerSec, TransactionsPerSec   *float64 // average of the non-null samples
	PgErrors, PoolerErrors              int      // sum
	ErrorRate                           *float64 // errors / (errors + successful calls) of the samples with known throughput; nil otherwise
	WindowTotal                         *float64 // errors + successful calls of the RateWindow ending with the slice (samples with known throughput); nil otherwise
	PoolerWaiting                       *int     // maximum
	LostBytes                           int64    // sum
	SkippedLines                        int      // sum
	LagSeconds                          int      // maximum
	StatementsEvicted                   int64    // sum
}

// ErrorGroup groups identical errors.
type ErrorGroup struct {
	Source, SQLState, Message string
	Count                     int
	Last                      time.Time
}

// InsertSample writes a sample and those of the projects in a single transaction.
func (s *Store) InsertSample(ctx context.Context, x Sample, projects []ProjectSample) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("writing the sample: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if _, err := tx.Exec(ctx, `
		INSERT INTO metrics (at, cpu_percent, mem_percent, disk_percent, connections, max_connections,
			queries_per_sec, transactions_per_sec, pg_errors, pooler_errors, pooler_waiting, log_bytes,
			lost_bytes, skipped_lines, lag_seconds, statements_evicted)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		ON CONFLICT (at) DO NOTHING`,
		x.At, x.CPUPercent, x.MemPercent, x.DiskPercent, x.Connections, x.MaxConnections,
		x.QueriesPerSec, x.TransactionsPerSec, x.PgErrors, x.PoolerErrors, x.PoolerWaiting, x.LogBytes,
		x.LostBytes, x.SkippedLines, x.LagSeconds, x.StatementsEvicted); err != nil {
		return fmt.Errorf("writing the sample: %w", err)
	}
	if len(projects) > 0 {
		b := &pgx.Batch{}
		for _, p := range projects {
			b.Queue(`INSERT INTO metrics_project (at, project, connections, queries_per_sec, size_bytes)
				VALUES ($1,$2,$3,$4,$5) ON CONFLICT (project, at) DO NOTHING`,
				p.At, p.Project, p.Connections, p.QueriesPerSec, p.SizeBytes)
		}
		if err := drainBatch(tx.SendBatch(ctx, b), len(projects)); err != nil {
			return fmt.Errorf("writing the project sample: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("writing the sample: %w", err)
	}
	return nil
}

func drainBatch(br pgx.BatchResults, n int) error {
	for i := 0; i < n; i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return err
		}
	}
	return br.Close()
}

// noNUL removes U+0000, which the Postgres text type refuses.
func noNUL(s string) string { return strings.ReplaceAll(s, "\x00", "") }

const insertErrorSQL = `INSERT INTO log_errors (at, source, severity, sqlstate, database, username, message)
	VALUES ($1,$2,$3,$4,$5,$6,$7)`

func queueErrors(b *pgx.Batch, errs []LogError) {
	for _, e := range errs {
		b.Queue(insertErrorSQL, e.At, noNUL(e.Source), noNUL(e.Severity), noNUL(e.SQLState),
			noNUL(e.Database), noNUL(e.User), noNUL(e.Message))
	}
}

// InsertErrors adds log errors.
func (s *Store) InsertErrors(ctx context.Context, errs []LogError) error {
	if len(errs) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	queueErrors(b, errs)
	if err := drainBatch(s.pool.SendBatch(ctx, b), len(errs)); err != nil {
		return fmt.Errorf("writing errors: %w", err)
	}
	return nil
}

// SaveIngest adds the errors and advances the read positions in a
// single transaction: a stop midway replays nothing.
func (s *Store) SaveIngest(ctx context.Context, errs []LogError, cursors map[string]int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("writing the log ingest: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	b := &pgx.Batch{}
	queueErrors(b, errs)
	queueHourly(b, errs)
	for name, off := range cursors {
		b.Queue(`INSERT INTO log_cursors (name, "offset") VALUES ($1, $2)
			ON CONFLICT (name) DO UPDATE SET "offset" = EXCLUDED."offset"`, name, off)
	}
	if b.Len() > 0 {
		if err := drainBatch(tx.SendBatch(ctx, b), b.Len()); err != nil {
			return fmt.Errorf("writing the log ingest: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("writing the log ingest: %w", err)
	}
	return nil
}

// RateWindow: the window of the WindowTotal volume, the one of the verdict.
const RateWindow = 15 * time.Minute

// Series aggregates the samples since since in slices of bucket. A slice
// with no sample does not appear.
func (s *Store) Series(ctx context.Context, since time.Time, bucket time.Duration) ([]Bucket, error) {
	rows, err := s.pool.Query(ctx, `
		WITH b AS (
			SELECT date_bin($2::interval, at, 'epoch'::timestamptz) AS start,
				avg(cpu_percent) AS cpu, avg(mem_percent) AS mem, avg(disk_percent) AS disk,
				max(connections) AS conns, max(max_connections) AS max_conns,
				avg(queries_per_sec) AS qps, avg(transactions_per_sec) AS tps,
				sum(pg_errors)::int AS pg_errs, sum(pooler_errors)::int AS pooler_errs,
				-- A failed statement does not enter pg_stat_statements:
				-- rate = errors ÷ (errors + successful calls), at most 1. Only the
				-- samples whose throughput is known count, on both sides.
				sum(pg_errors) FILTER (WHERE queries_per_sec IS NOT NULL)::float8
					/ NULLIF(sum(pg_errors) FILTER (WHERE queries_per_sec IS NOT NULL) + sum(queries_per_sec) * $3, 0) AS rate,
				max(pooler_waiting) AS waiting,
				sum(lost_bytes)::bigint AS lost, sum(skipped_lines)::int AS skipped,
				max(lag_seconds) AS lag, sum(statements_evicted)::bigint AS evicted
			FROM metrics WHERE at >= $1
			GROUP BY 1)
		SELECT start, cpu, mem, disk, conns, max_conns, qps, tps, pg_errs, pooler_errs,
			rate, waiting, lost, skipped, lag, evicted,
			-- Volume of the 15 min ending with the slice (verdict rule),
			-- including samples from before since.
			(SELECT (sum(m.pg_errors) FILTER (WHERE m.queries_per_sec IS NOT NULL) + sum(m.queries_per_sec) * $3)::float8
				FROM metrics m
				WHERE m.at >= b.start + $2::interval - $4::interval AND m.at < b.start + $2::interval)
		FROM b ORDER BY start`, since, bucket, sampleSeconds, RateWindow)
	if err != nil {
		return nil, fmt.Errorf("reading the series: %w", err)
	}
	defer rows.Close()
	var out []Bucket
	for rows.Next() {
		var b Bucket
		if err := rows.Scan(&b.Start, &b.CPUPercent, &b.MemPercent, &b.DiskPercent,
			&b.Connections, &b.MaxConnections, &b.QueriesPerSec, &b.TransactionsPerSec,
			&b.PgErrors, &b.PoolerErrors, &b.ErrorRate, &b.PoolerWaiting,
			&b.LostBytes, &b.SkippedLines, &b.LagSeconds, &b.StatementsEvicted, &b.WindowTotal); err != nil {
			return nil, fmt.Errorf("reading the series: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ProjectPoint is the value of a database over a slice; nil: no sample.
type ProjectPoint struct {
	QueriesPerSec *float64
	Connections   *float64 // average over the slice
	SizeBytes     *int64   // last value of the slice
}

// ProjectSeries returns, per project, the points per slice, aligned on the
// slices of Series. empty project: all projects.
func (s *Store) ProjectSeries(ctx context.Context, since time.Time, bucket time.Duration, project string) (map[string][]ProjectPoint, error) {
	starts, err := s.pool.Query(ctx, `
		SELECT DISTINCT date_bin($2::interval, at, 'epoch'::timestamptz) FROM metrics WHERE at >= $1 ORDER BY 1`,
		since, bucket)
	if err != nil {
		return nil, fmt.Errorf("reading the project series: %w", err)
	}
	idx := map[time.Time]int{}
	for starts.Next() {
		var t time.Time
		if err := starts.Scan(&t); err != nil {
			starts.Close()
			return nil, fmt.Errorf("reading the project series: %w", err)
		}
		idx[t.UTC()] = len(idx)
	}
	starts.Close()
	if err := starts.Err(); err != nil {
		return nil, fmt.Errorf("reading the project series: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT project, date_bin($2::interval, at, 'epoch'::timestamptz), avg(queries_per_sec),
			avg(connections)::float8, (array_agg(size_bytes ORDER BY at DESC))[1]
		FROM metrics_project WHERE at >= $1 AND ($3 = '' OR project = $3) GROUP BY 1, 2`, since, bucket, project)
	if err != nil {
		return nil, fmt.Errorf("reading the project series: %w", err)
	}
	defer rows.Close()
	out := map[string][]ProjectPoint{}
	for rows.Next() {
		var p string
		var t time.Time
		var pt ProjectPoint
		if err := rows.Scan(&p, &t, &pt.QueriesPerSec, &pt.Connections, &pt.SizeBytes); err != nil {
			return nil, fmt.Errorf("reading the project series: %w", err)
		}
		i, ok := idx[t.UTC()]
		if !ok { // project slice with no global sample: ignored
			continue
		}
		if out[p] == nil {
			out[p] = make([]ProjectPoint, len(idx))
		}
		out[p][i] = pt
	}
	return out, rows.Err()
}

// LatestSample returns the most recent sample; false if there is none.
func (s *Store) LatestSample(ctx context.Context) (Sample, bool, error) {
	var x Sample
	err := s.pool.QueryRow(ctx, `
		SELECT at, cpu_percent, mem_percent, disk_percent, connections, max_connections,
			queries_per_sec, transactions_per_sec, pg_errors, pooler_errors, pooler_waiting, log_bytes,
			lost_bytes, skipped_lines, lag_seconds, statements_evicted
		FROM metrics ORDER BY at DESC LIMIT 1`).Scan(
		&x.At, &x.CPUPercent, &x.MemPercent, &x.DiskPercent, &x.Connections, &x.MaxConnections,
		&x.QueriesPerSec, &x.TransactionsPerSec, &x.PgErrors, &x.PoolerErrors, &x.PoolerWaiting, &x.LogBytes,
		&x.LostBytes, &x.SkippedLines, &x.LagSeconds, &x.StatementsEvicted)
	if err == pgx.ErrNoRows {
		return Sample{}, false, nil
	}
	if err != nil {
		return Sample{}, false, fmt.Errorf("reading the latest sample: %w", err)
	}
	return x, true, nil
}

// RecentErrors returns the most recent errors first; source "": all.
// database "": all databases; otherwise only the errors of that database (those
// without a database, like pooler errors, are excluded) and the limit applies to them.
func (s *Store) RecentErrors(ctx context.Context, source string, limit int, database string) ([]LogError, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT at, source, severity, sqlstate, database, username, message
		FROM log_errors WHERE ($1 = '' OR source = $1) AND ($3 = '' OR database = $3)
		ORDER BY at DESC, id DESC LIMIT $2`, source, limit, database)
	if err != nil {
		return nil, fmt.Errorf("reading errors: %w", err)
	}
	defer rows.Close()
	var out []LogError
	for rows.Next() {
		var e LogError
		if err := rows.Scan(&e.At, &e.Source, &e.Severity, &e.SQLState, &e.Database, &e.User, &e.Message); err != nil {
			return nil, fmt.Errorf("reading errors: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ErrorGroups groups the errors since since, the most frequent first;
// source "": all; database "": all databases. The filters apply
// before the limit.
func (s *Store) ErrorGroups(ctx context.Context, since time.Time, source string, limit int, database string) ([]ErrorGroup, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT source, sqlstate, message, count(*)::int, max(at)
		FROM log_errors WHERE at >= $1 AND ($2 = '' OR source = $2) AND ($4 = '' OR database = $4)
		GROUP BY source, sqlstate, message
		ORDER BY count(*) DESC, max(at) DESC LIMIT $3`, since, source, limit, database)
	if err != nil {
		return nil, fmt.Errorf("grouping errors: %w", err)
	}
	defer rows.Close()
	var out []ErrorGroup
	for rows.Next() {
		var g ErrorGroup
		if err := rows.Scan(&g.Source, &g.SQLState, &g.Message, &g.Count, &g.Last); err != nil {
			return nil, fmt.Errorf("grouping errors: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// LogCursor returns the memorized read position for name.
func (s *Store) LogCursor(ctx context.Context, name string) (int64, bool, error) {
	var off int64
	err := s.pool.QueryRow(ctx, `SELECT "offset" FROM log_cursors WHERE name = $1`, name).Scan(&off)
	if err == pgx.ErrNoRows {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("reading the log position: %w", err)
	}
	return off, true, nil
}

// SetLogCursor memorizes the read position of name.
func (s *Store) SetLogCursor(ctx context.Context, name string, offset int64) error {
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO log_cursors (name, "offset") VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET "offset" = EXCLUDED."offset"`, name, offset); err != nil {
		return fmt.Errorf("writing the log position: %w", err)
	}
	return nil
}

// Purge deletes the samples, errors and statistics from before before, then
// keeps at most maxErrors errors and maxHourly rows of the hourly aggregate
// (the most recent): many distinct messages grow neither
// table without limit.
func (s *Store) Purge(ctx context.Context, before time.Time, maxErrors, maxHourly int) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("purging: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	for _, q := range []string{
		`DELETE FROM metrics WHERE at < $1`,
		`DELETE FROM metrics_project WHERE at < $1`,
		`DELETE FROM log_errors WHERE at < $1`,
		`DELETE FROM base_time WHERE at < $1`,
		`DELETE FROM base_queries WHERE start < $1`,
		`DELETE FROM log_errors_hourly WHERE hour < $1`,
		`DELETE FROM metrics_cache WHERE at < $1`,
	} {
		if _, err := tx.Exec(ctx, q, before); err != nil {
			return fmt.Errorf("purging: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM log_errors WHERE id IN (
			SELECT id FROM log_errors ORDER BY at DESC, id DESC OFFSET $1)`, maxErrors); err != nil {
		return fmt.Errorf("purging: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM log_errors_hourly WHERE ctid IN (
			SELECT ctid FROM log_errors_hourly ORDER BY hour DESC, last_at DESC OFFSET $1)`, maxHourly); err != nil {
		return fmt.Errorf("purging: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("purging: %w", err)
	}
	return nil
}

// TryCollectLock runs fn if the collector lock is free; otherwise
// returns ran == false without waiting. The session lock is taken and released
// on the same connection, dedicated for the duration of the call.
func (s *Store) TryCollectLock(ctx context.Context, fn func(ctx context.Context) error) (bool, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return false, fmt.Errorf("collector lock: %w", err)
	}
	defer conn.Release()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, collectLockKey).Scan(&got); err != nil {
		return false, fmt.Errorf("collector lock: %w", err)
	}
	if !got {
		return false, nil
	}
	defer func() {
		// If unlocking fails, the connection is destroyed: the session
		// lock goes with it.
		if _, err := conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, collectLockKey); err != nil {
			_ = conn.Conn().Close(context.WithoutCancel(ctx))
		}
	}()
	return true, fn(ctx)
}

// LogCursors returns all the positions whose name starts with prefix,
// in one query.
func (s *Store) LogCursors(ctx context.Context, prefix string) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, "offset" FROM log_cursors WHERE starts_with(name, $1)`, prefix)
	if err != nil {
		return nil, fmt.Errorf("reading the log positions: %w", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var n string
		var o int64
		if err := rows.Scan(&n, &o); err != nil {
			return nil, fmt.Errorf("reading the log positions: %w", err)
		}
		out[n] = o
	}
	return out, rows.Err()
}

// MemPoint is the used memory share of a sample (nil: not measured).
type MemPoint struct {
	At      time.Time
	Percent *float64
}

// MemSince returns the memory of the samples since since (inclusive), sorted by date.
// Alerts read the last 10 minutes from it.
func (s *Store) MemSince(ctx context.Context, since time.Time) ([]MemPoint, error) {
	rows, err := s.pool.Query(ctx, `SELECT at, mem_percent FROM metrics WHERE at >= $1 ORDER BY at`, since)
	if err != nil {
		return nil, fmt.Errorf("reading memory: %w", err)
	}
	defer rows.Close()
	var out []MemPoint
	for rows.Next() {
		var p MemPoint
		if err := rows.Scan(&p.At, &p.Percent); err != nil {
			return nil, fmt.Errorf("reading memory: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading memory: %w", err)
	}
	return out, nil
}

// ProjectNames returns the databases marked as a project (COMMENT ON DATABASE
// marker), sorted by name. The list is empty, never nil, without a project: nil
// would mean "unknown list" for the backup checks.
func (s *Store) ProjectNames(ctx context.Context, marker string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT datname FROM pg_database
		WHERE shobj_description(oid, 'pg_database') = $1 ORDER BY datname`, marker)
	if err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("listing projects: %w", err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	return out, nil
}

// ProjectsFirstSeen returns, for each requested project that has a sample, the
// date of its first sample (min(at) of metrics_project). Postgres does not give
// the creation date of a database to a non-superuser role: this is the age
// known to the collector. The table is purged: an old project may appear
// younger than the retention.
//
// One min(at) per named project is read at the start of the primary key
// (project, at): a single index entry per project, instead of a GROUP BY
// over the whole table on every project list.
func (s *Store) ProjectsFirstSeen(ctx context.Context, projects []string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	if len(projects) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT p.name, f.at
		FROM unnest($1::text[]) AS p(name)
		CROSS JOIN LATERAL (SELECT min(at) AS at FROM metrics_project WHERE project = p.name) f
		WHERE f.at IS NOT NULL`, projects)
	if err != nil {
		return nil, fmt.Errorf("reading the first sample of projects: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var t time.Time
		if err := rows.Scan(&p, &t); err != nil {
			return nil, fmt.Errorf("reading the first sample of projects: %w", err)
		}
		out[p] = t.UTC()
	}
	return out, rows.Err()
}

// ErrorCountsByDatabase counts, per database, the source errors recorded
// after since; errors without a database are ignored. The range on at follows
// the log_errors_at_id_idx index.
func (s *Store) ErrorCountsByDatabase(ctx context.Context, source string, since time.Time) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT database, count(*)::int FROM log_errors
		WHERE source = $1 AND at > $2 AND database <> ''
		GROUP BY database`, source, since)
	if err != nil {
		return nil, fmt.Errorf("counting errors per database: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var db string
		var n int
		if err := rows.Scan(&db, &n); err != nil {
			return nil, fmt.Errorf("counting errors per database: %w", err)
		}
		out[db] = n
	}
	return out, rows.Err()
}
