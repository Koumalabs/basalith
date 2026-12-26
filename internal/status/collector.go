package status

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostinfo"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/units"
)

const (
	collectEvery  = 60 * time.Second
	passTimeout   = 20 * time.Second
	purgeEvery    = time.Hour
	retention     = 7 * 24 * time.Hour
	maxKeptErrors = 50000
	// maxKeptHourly: rows kept of the hourly error aggregate.
	maxKeptHourly = 20000
)

// Collector queries: only databases marked as a project count (the
// console's and the collector's queries, on "basalith" and "postgres",
// are not project activity), and only non-superuser roles:
// the console works as superuser, including in the project databases.
// Each project database has its row, at 0 without a call: zero activity, not
// unknown.
const (
	callsSQL = `SELECT d.datname::text, coalesce(sum(s.calls) FILTER (WHERE NOT r.rolsuper), 0)::bigint
		FROM pg_database d
		LEFT JOIN pg_stat_statements s ON s.dbid = d.oid
		LEFT JOIN pg_roles r ON r.oid = s.userid
		WHERE shobj_description(d.oid, 'pg_database') = 'basalith:project'
		GROUP BY d.datname`
	xactSQL = `SELECT d.datname::text, (d.xact_commit + d.xact_rollback)::bigint
		FROM pg_stat_database d
		WHERE shobj_description(d.datid, 'pg_database') = 'basalith:project'`
	// Evictions: pg_stat_statements removes the least called queries
	// when its table is full; what is removed is no longer counted.
	deallocSQL = `SELECT dealloc FROM pg_stat_statements_info`
	connSQL    = `SELECT (SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend')::int,
		current_setting('max_connections')::int`
)

// CollectorStore is the part of the store that the collector uses.
type CollectorStore interface {
	Cursors
	InsertSample(ctx context.Context, x store.Sample, projects []store.ProjectSample) error
	SaveIngest(ctx context.Context, errs []store.LogError, cursors map[string]int64) error
	Purge(ctx context.Context, before time.Time, maxErrors, maxHourly int) error
	TryCollectLock(ctx context.Context, fn func(ctx context.Context) error) (bool, error)
	InsertStatements(ctx context.Context, times []store.BaseTime, top []store.TopQuery) error
	InsertCacheSample(ctx context.Context, x store.CacheSample) error
	SeeCacheNames(ctx context.Context, seen map[string]time.Time) error
}

// CacheAdmin is the connection to Valkey as basalith-admin (cache.Admin).
type CacheAdmin interface {
	Info(ctx context.Context) (cache.Info, error)
	Close()
}

// CollectorDeps: the collector's dependencies.
type CollectorDeps struct {
	Store  CollectorStore
	PG     pgxQuerier                                           // base basalith, superuser
	Host   func(ctx context.Context) (hostinfo.Snapshot, error) // the collector's own sampler
	Pooler interface {
		Waiting(context.Context) (int, error)
	}
	Projects func(ctx context.Context) ([]engine.ProjectStat, error)
	// PoolerLog reads the PgBouncer log; nil until it is wired in.
	PoolerLog func(ctx context.Context) (IngestResult, error)
	// Cache dials Valkey through its admin socket; nil: the cache module is
	// off and nothing about the cache is read or logged.
	Cache func(ctx context.Context) (CacheAdmin, error)
	// Watchdog stops the scripts that block Valkey on its own clock; the
	// pass writes what it did with its sample. nil: nothing to write.
	Watchdog *CacheWatchdog
	Now      func() time.Time
	Log      *slog.Logger
}

// Collector samples the server state and writes it to the store.
type Collector struct {
	d CollectorDeps

	// State between two passes (only one pass at a time).
	every     time.Duration
	calls     counters
	dealloc   int64 // last pg_stat_statements_info.dealloc read
	haveDeal  bool
	xact      counters
	lastPurge time.Time
	panics    int

	// pg_stat_statements: last successful read, its reset
	// mark, and the deltas accumulated in the current slice.
	stmts     map[stmtKey]stmtVal
	stmtsAt   time.Time
	resetMark string
	haveStmts bool
	bucket    time.Time
	acc       map[queryKey]stmtVal
	// partialPending: queries may have been evicted since the last
	// time row written (or the starting point).
	partialPending bool

	// readPgLogs reads the Postgres logs (ReadPgLogs; replaced in tests).
	readPgLogs func(ctx context.Context) (IngestResult, error)

	// The cache: the open admin connection (nil: dial on the next pass)
	// and the outage log.
	cacheAdmin  CacheAdmin
	cacheOutage *engine.OutageLog
}

// counters: last successful read of one counter per database.
type counters struct {
	at   time.Time
	vals map[string]int64
	have bool
}

func NewCollector(d CollectorDeps) *Collector {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	c := &Collector{d: d, every: collectEvery, cacheOutage: engine.NewOutageLog(cacheOutageEvery, d.Now)}
	c.readPgLogs = func(ctx context.Context) (IngestResult, error) {
		res, err := ReadPgLogs(ctx, c.d.PG, c.d.Store)
		if err != nil {
			return res, err
		}
		c.addTrimLoss(ctx, &res)
		return res, nil
	}
	return c
}

// Run does one pass right away, then one per minute, until ctx.Done().
func (c *Collector) Run(ctx context.Context) {
	t := time.NewTicker(c.every)
	defer t.Stop()
	for {
		if err := c.Collect(ctx); err != nil && ctx.Err() == nil {
			c.d.Log.Warn("collector: pass failed", "step", "collect", "cause", cause(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// cause reduces an error to a loggable code: SQLSTATE, timeout or "other".
func cause(err error) string {
	var pe *pgconn.PgError
	switch {
	case errors.As(err, &pe):
		return "sqlstate " + pe.Code
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "other"
}

// Panics returns the number of passes interrupted by an internal fault.
func (c *Collector) Panics() int { return c.panics }

func (c *Collector) fail(step string, err error) {
	c.d.Log.Warn("collector: step failed", "step", step, "cause", cause(err))
}

// Collect does one pass, bounded to 20 s.
func (c *Collector) Collect(ctx context.Context) (err error) {
	// The collector reads content written by the projects: a read fault
	// must not take down the console. Neither the value nor the stack is
	// logged (they can echo log content).
	defer func() {
		if recover() != nil {
			c.panics++
			c.d.Log.Error("collector: step failed", "step", "panic")
			err = errors.New("collector: internal fault during the pass")
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, passTimeout)
	defer cancel()
	_, err = c.d.Store.TryCollectLock(ctx, c.pass)
	return err
}

func rate(prev, cur int64, secs float64) *float64 {
	if cur < prev || secs <= 0 {
		return nil
	}
	v := float64(cur-prev) / secs
	return &v
}

func (c *Collector) pass(ctx context.Context) error {
	now := c.d.Now()
	s := store.Sample{At: now}
	cs, haveCache := c.readCache(ctx, now)

	if c.d.Host != nil {
		if h, err := c.d.Host(ctx); err != nil {
			c.fail("host", err)
		} else {
			s.CPUPercent = h.CPUPercent
			mem, disk := h.MemPercent, h.DiskPercent
			s.MemPercent, s.DiskPercent = &mem, &disk
		}
	}

	if err := c.d.PG.QueryRow(ctx, connSQL).Scan(&s.Connections, &s.MaxConnections); err != nil {
		c.fail("connections", err)
	}

	// The activity of each project is its call throughput: pg_stat_database
	// (transactions) cannot be filtered by role and counts the console.
	rates := map[string]*float64{}
	if cur, ok := c.readCounters(ctx, callsSQL, "calls"); ok {
		if c.calls.have {
			s.QueriesPerSec, rates = c.calls.rates(cur, now)
		}
		c.calls = counters{at: now, vals: cur, have: true}
	}

	evicted, ok := c.evicted(ctx)
	s.StatementsEvicted = evicted
	// Evictions or dealloc read failed: the next delta may not
	// cover everything.
	if evicted > 0 || !ok {
		c.partialPending = true
	}

	if cur, ok := c.readCounters(ctx, xactSQL, "xact"); ok {
		if c.xact.have {
			s.TransactionsPerSec, _ = c.xact.rates(cur, now)
		}
		c.xact = counters{at: now, vals: cur, have: true}
	}

	if c.d.Pooler != nil {
		if n, err := c.d.Pooler.Waiting(ctx); err != nil {
			c.fail("pooler_waiting", err)
		} else {
			s.PoolerWaiting = n
		}
	}

	projects := c.projects(ctx, now, rates)

	var errs []store.LogError
	cursors := map[string]int64{}
	if res, err := guarded(ctx, c, "pg_log_panic", c.readPgLogs); err != nil {
		c.fail("pg_log", err)
	} else {
		errs = append(errs, res.Errors...)
		for k, v := range res.Cursors {
			cursors[k] = v
		}
		s.PgErrors = c.projectErrors(res.Errors, projects)
		s.LogBytes = res.LogBytes
		addIngest(&s, res)
	}
	if c.d.PoolerLog != nil {
		if res, err := guarded(ctx, c, "pooler_log_panic", c.d.PoolerLog); err != nil {
			// File absent: the service is not installed yet, this
			// is not a fault.
			if !errors.Is(err, ErrNoPoolerLog) {
				c.fail("pooler_log", err)
			}
		} else {
			errs = append(errs, res.Errors...)
			for k, v := range res.Cursors {
				cursors[k] = v
			}
			s.PoolerErrors = len(res.Errors)
			addIngest(&s, res)
			if res.LostBytes > 0 {
				c.d.Log.Warn("collector: pooler log emptied without being read", "step", "pooler_log", "lost_bytes", res.LostBytes)
			}
		}
	}
	if len(errs) > 0 || len(cursors) > 0 {
		if err := c.d.Store.SaveIngest(ctx, errs, cursors); err != nil {
			c.fail("save_ingest", err)
			s.PgErrors, s.PoolerErrors = 0, 0
			s.SkippedLines = 0 // replayed on the next pass
		}
	}

	if err := c.d.Store.InsertSample(ctx, s, projects); err != nil {
		return err
	}
	if haveCache {
		if err := c.d.Store.InsertCacheSample(ctx, cs); err != nil {
			c.fail("cache_save", err)
		} else if cs.Event != "" {
			c.d.Watchdog.Recorded(cs.Event)
		}
	}
	if c.d.Watchdog != nil {
		if seen := c.d.Watchdog.SeenNames(); len(seen) > 0 {
			if err := c.d.Store.SeeCacheNames(ctx, seen); err != nil {
				c.fail("cache_names", err)
			}
		}
	}

	// Time per database and queries per slice, after the main sample:
	// their failure does not prevent it.
	c.statements(ctx, now, projects)

	if c.lastPurge.IsZero() || now.Sub(c.lastPurge) >= purgeEvery {
		c.lastPurge = now
		if err := c.d.Store.Purge(ctx, now.Add(-retention), maxKeptErrors, maxKeptHourly); err != nil {
			c.fail("purge", err)
		}
	}
	return nil
}

// addTrimLoss counts, only once, the bytes that "logs trim" emptied
// since the last pass. A missing record or a read that fails does not
// get in the way of reading the logs.
func (c *Collector) addTrimLoss(ctx context.Context, res *IngestResult) {
	data, err := os.ReadFile(units.LogTrimRecordPath)
	if err != nil {
		return
	}
	entries := ParseTrimRecord(data)
	if len(entries) == 0 {
		return
	}
	saved, err := c.d.Store.LogCursors(ctx, trimCursorKey)
	if err != nil {
		return
	}
	cur, have := saved[trimCursorKey]
	lost, next := trimLoss(entries, cur, have)
	if next != cur || !have {
		res.Cursors[trimCursorKey] = next
	}
	if lost > 0 {
		res.LostBytes += lost
		c.d.Log.Warn("collector: Postgres log emptied by the size cap", "step", "pg_log", "lost_bytes", lost)
	}
}

// addIngest adds to the sample what a log read could not capture.
// A read that loses more bytes (file shrunk) returns them in
// IngestResult.LostBytes, like the pooler.
func addIngest(s *store.Sample, res IngestResult) {
	s.LostBytes += res.LostBytes
	s.SkippedLines += res.Skipped
	s.LagSeconds = max(s.LagSeconds, res.LagSeconds)
}

// evicted returns the number of queries evicted from pg_stat_statements since the
// previous sample. Without a previous sample there is no starting point: 0.
// ok is false if the read failed.
// A counter going down (pg_stat_statements_reset, restart) starts again from 0:
// what it carries was evicted since.
func (c *Collector) evicted(ctx context.Context) (int64, bool) {
	var cur int64
	if err := c.d.PG.QueryRow(ctx, deallocSQL).Scan(&cur); err != nil {
		c.fail("dealloc", err)
		return 0, false
	}
	prev, had := c.dealloc, c.haveDeal
	c.dealloc, c.haveDeal = cur, true
	switch {
	case !had:
		return 0, true
	case cur < prev:
		return cur, true
	}
	return cur - prev, true
}

// errReaderPanic: reading a log stopped on an internal fault.
var errReaderPanic = errors.New("collector: internal fault while reading a log")

// guarded runs the reading of a log while containing an internal fault: the
// log read is written by the projects, a booby-trapped line must only deprive
// that read, not the sample. Neither the value nor the stack is logged.
// The returned error is logged by the caller only through its step
// code (cause "other").
func guarded(ctx context.Context, c *Collector, step string, read func(context.Context) (IngestResult, error)) (res IngestResult, err error) {
	defer func() {
		if recover() != nil {
			c.panics++
			c.d.Log.Error("collector: step failed", "step", step)
			res, err = IngestResult{}, errReaderPanic
		}
	}()
	return read(ctx)
}

// projectErrors counts the errors that enter the error rate: severity
// ERROR, on a project database (those of callsSQL). FATAL ones (refused
// connection, before any query) and errors of the other databases stay in
// log_errors, but have no call opposite them in pg_stat_statements.
func (c *Collector) projectErrors(errs []store.LogError, projects []store.ProjectSample) int {
	names := map[string]bool{}
	for _, p := range projects {
		names[p.Project] = true
	}
	for n := range c.calls.vals {
		names[n] = true
	}
	n := 0
	for _, e := range errs {
		if e.Severity == "ERROR" && names[e.Database] {
			n++
		}
	}
	return n
}

// readCounters reads (database, counter) pairs; ok is false on failure,
// and the previous state is then kept.
func (c *Collector) readCounters(ctx context.Context, sql, step string) (map[string]int64, bool) {
	rows, err := c.d.PG.Query(ctx, sql)
	if err != nil {
		c.fail(step, err)
		return nil, false
	}
	defer rows.Close()
	cur := map[string]int64{}
	for rows.Next() {
		var name string
		var n int64
		if err := rows.Scan(&name, &n); err != nil {
			c.fail(step, err)
			return nil, false
		}
		cur[name] = n
	}
	if err := rows.Err(); err != nil {
		c.fail(step, err)
		return nil, false
	}
	return cur, true
}

// rates returns the global rate (sum of the rates of the databases present at both
// samples; nil if none is measurable) and the rate of each database
// (nil: absent from the previous sample, or counter going down). A database created,
// deleted or reset thus does not skew the global rate.
func (p counters) rates(cur map[string]int64, now time.Time) (*float64, map[string]*float64) {
	secs := now.Sub(p.at).Seconds()
	per := map[string]*float64{}
	var sum float64
	any := false
	for name, n := range cur {
		prev, ok := p.vals[name]
		if !ok {
			continue
		}
		r := rate(prev, n, secs)
		per[name] = r
		if r != nil {
			sum += *r
			any = true
		}
	}
	if !any {
		return nil, per
	}
	return &sum, per
}

func (c *Collector) projects(ctx context.Context, now time.Time, rates map[string]*float64) []store.ProjectSample {
	if c.d.Projects == nil {
		return nil
	}
	list, err := c.d.Projects(ctx)
	if err != nil {
		c.fail("projects", err)
		return nil
	}
	out := make([]store.ProjectSample, 0, len(list))
	for _, p := range list {
		out = append(out, store.ProjectSample{
			At: now, Project: p.Name, Connections: p.Connections,
			QueriesPerSec: rates[p.Name], SizeBytes: p.SizeBytes,
		})
	}
	return out
}
