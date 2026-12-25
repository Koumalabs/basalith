package status

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostinfo"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/testenv"
)

// fakePG answers the collector's queries; any other query (list of the
// logs) returns zero rows.
type fakePG struct {
	mu      sync.Mutex
	calls   map[string]int64
	xact    map[string]int64
	boom    bool             // true: every query panics
	fail    map[string]error // query substring -> error
	dealloc int64            // pg_stat_statements_info.dealloc

	stmts     map[stmtKey]stmtVal // pg_stat_statements(showtext := false)
	resetMark string              // reset mark
	texts     map[int64]string    // queryid -> text
}

type memRows struct {
	data [][]any
	i    int
}

func (r *memRows) Close()                                       {}
func (r *memRows) Err() error                                   { return nil }
func (r *memRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *memRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *memRows) Next() bool                                   { r.i++; return r.i <= len(r.data) }
func (r *memRows) Values() ([]any, error)                       { return r.data[r.i-1], nil }
func (r *memRows) RawValues() [][]byte                          { return nil }
func (r *memRows) TypeMap() *pgtype.Map                         { return nil }
func (r *memRows) Conn() *pgx.Conn                              { return nil }
func (r *memRows) Scan(dest ...any) error                       { return scanInto(r.data[r.i-1], dest) }

func scanInto(src []any, dest []any) error {
	for i, d := range dest {
		switch p := d.(type) {
		case *int64:
			*p = src[i].(int64)
		case *int:
			*p = src[i].(int)
		case *string:
			*p = src[i].(string)
		case *uint32:
			*p = src[i].(uint32)
		case *bool:
			*p = src[i].(bool)
		case *float64:
			*p = src[i].(float64)
		default:
			return errors.New("unhandled type")
		}
	}
	return nil
}

type memRow struct {
	vals []any
	err  error
}

func (r memRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return scanInto(r.vals, dest)
}

func (f *fakePG) failing(sql string) error {
	for k, e := range f.fail {
		if strings.Contains(sql, k) {
			return e
		}
	}
	return nil
}

func (f *fakePG) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.failing(sql); err != nil {
		return nil, err
	}
	if f.boom {
		panic("log content SECRET_VALUE")
	}
	switch {
	case strings.Contains(sql, "showtext"):
		var data [][]any
		for k, v := range f.stmts {
			data = append(data, []any{k.DB, k.UserID, k.QueryID, k.TopLevel, v.Calls, v.ExecMs, v.Rows, v.BlksHit, v.BlksRead})
		}
		return &memRows{data: data}, nil
	case strings.Contains(sql, "ANY($1)"):
		var data [][]any
		seen := map[queryKey]bool{}
		for _, id := range args[0].([]int64) {
			for k := range f.stmts {
				qk := queryKey{k.DB, k.QueryID}
				if txt, ok := f.texts[id]; ok && k.QueryID == id && !seen[qk] {
					seen[qk] = true
					data = append(data, []any{k.DB, id, txt})
				}
			}
		}
		return &memRows{data: data}, nil
	}
	src := map[string]int64(nil)
	switch {
	case strings.Contains(sql, "pg_stat_database"):
		src = f.xact
	case strings.Contains(sql, "pg_stat_statements"):
		src = f.calls
	}
	if src != nil || strings.Contains(sql, "pg_stat_") {
		var data [][]any
		for n, v := range src {
			data = append(data, []any{n, v})
		}
		return &memRows{data: data}, nil
	}
	return &memRows{}, nil
}

func (f *fakePG) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.failing(sql); err != nil {
		return memRow{err: err}
	}
	switch {
	case strings.Contains(sql, "max_connections"):
		return memRow{vals: []any{7, 100}}
	case strings.Contains(sql, "stats_reset"):
		return memRow{vals: []any{f.resetMark}}
	case strings.Contains(sql, "pg_stat_statements_info"):
		return memRow{vals: []any{f.dealloc}}
	}
	return memRow{err: errors.New("unexpected query")}
}

type fakeStore struct {
	mu       sync.Mutex
	locked   bool // true: another one holds the lock
	samples  []store.Sample
	projects [][]store.ProjectSample
	purges   []time.Time
	maxErrs  []int
	maxHour  []int
	times    [][]store.BaseTime
	top      [][]store.TopQuery
	cache    []store.CacheSample
	cacheErr error

	cacheNames    []map[string]time.Time
	cacheNamesErr error
}

func (s *fakeStore) SeeCacheNames(_ context.Context, seen map[string]time.Time) error {
	if s.cacheNamesErr != nil {
		return s.cacheNamesErr
	}
	s.cacheNames = append(s.cacheNames, seen)
	return nil
}

func (s *fakeStore) InsertCacheSample(_ context.Context, x store.CacheSample) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cacheErr != nil {
		return s.cacheErr
	}
	s.cache = append(s.cache, x)
	return nil
}

func (s *fakeStore) InsertStatements(_ context.Context, times []store.BaseTime, top []store.TopQuery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.times = append(s.times, times)
	s.top = append(s.top, top)
	return nil
}

func (s *fakeStore) LogCursors(context.Context, string) (map[string]int64, error) {
	return map[string]int64{}, nil
}
func (s *fakeStore) InsertSample(_ context.Context, x store.Sample, p []store.ProjectSample) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.samples = append(s.samples, x)
	s.projects = append(s.projects, p)
	return nil
}
func (s *fakeStore) SaveIngest(context.Context, []store.LogError, map[string]int64) error {
	return nil
}
func (s *fakeStore) Purge(_ context.Context, before time.Time, maxErrors, maxHourly int) error {
	s.maxHour = append(s.maxHour, maxHourly)
	s.purges = append(s.purges, before)
	s.maxErrs = append(s.maxErrs, maxErrors)
	return nil
}
func (s *fakeStore) TryCollectLock(ctx context.Context, fn func(context.Context) error) (bool, error) {
	if s.locked {
		return false, nil
	}
	return true, fn(ctx)
}

type fakeWaiting struct {
	n   int
	err error
}

func (w fakeWaiting) Waiting(context.Context) (int, error) { return w.n, w.err }

type collEnv struct {
	c   *Collector
	pg  *fakePG
	st  *fakeStore
	now time.Time
	log *strings.Builder
}

func newCollEnv(t *testing.T) *collEnv {
	t.Helper()
	e := &collEnv{
		pg:  &fakePG{calls: map[string]int64{}, xact: map[string]int64{}, fail: map[string]error{}},
		st:  &fakeStore{},
		now: time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC),
		log: &strings.Builder{},
	}
	cpu := 12.5
	e.c = NewCollector(CollectorDeps{
		Store: e.st,
		PG:    e.pg,
		Host: func(context.Context) (hostinfo.Snapshot, error) {
			return hostinfo.Snapshot{CPUPercent: &cpu, MemPercent: 40, DiskPercent: 50}, nil
		},
		Pooler: fakeWaiting{n: 3},
		Projects: func(context.Context) ([]engine.ProjectStat, error) {
			return []engine.ProjectStat{{Name: "a", SizeBytes: 10, Connections: 2}, {Name: "b", SizeBytes: 20}}, nil
		},
		Now: func() time.Time { return e.now },
		Log: slog.New(slog.NewTextHandler(e.log, nil)),
	})
	return e
}

func (e *collEnv) collect(t *testing.T) {
	t.Helper()
	require.NoError(t, e.c.Collect(context.Background()))
}

func TestCollector_Rates(t *testing.T) {
	e := newCollEnv(t)
	e.pg.calls, e.pg.xact = map[string]int64{"a": 600, "b": 400}, map[string]int64{"a": 60, "b": 40}
	e.collect(t)
	first := e.st.samples[0]
	require.Nil(t, first.QueriesPerSec)
	require.Nil(t, first.TransactionsPerSec)
	require.Equal(t, 7, first.Connections)
	require.Equal(t, 100, first.MaxConnections)
	require.Equal(t, 3, first.PoolerWaiting)
	require.NotNil(t, first.CPUPercent)

	e.now = e.now.Add(60 * time.Second)
	e.pg.calls, e.pg.xact = map[string]int64{"a": 2400, "b": 1600}, map[string]int64{"a": 360, "b": 340}
	e.collect(t)
	second := e.st.samples[1]
	require.InDelta(t, 50, *second.QueriesPerSec, 1e-9)
	require.InDelta(t, 10, *second.TransactionsPerSec, 1e-9)
	byName := map[string]store.ProjectSample{}
	for _, p := range e.st.projects[1] {
		byName[p.Project] = p
	}
	// A project's activity: its calls/s (pg_stat_statements, non-superuser
	// roles), not its transactions: (2400 - 600) / 60 s.
	require.InDelta(t, 30, *byName["a"].QueriesPerSec, 1e-9)
	require.InDelta(t, 20, *byName["b"].QueriesPerSec, 1e-9)
	require.Equal(t, 2, byName["a"].Connections)
	require.Equal(t, int64(20), byName["b"].SizeBytes)
	// First sample: no project has a rate.
	for _, p := range e.st.projects[0] {
		require.Nil(t, p.QueriesPerSec)
	}
}

func TestCollector_NewProjectAndDecreaseAreNil(t *testing.T) {
	e := newCollEnv(t)
	e.pg.calls = map[string]int64{"a": 100}
	e.collect(t)
	e.now = e.now.Add(60 * time.Second)
	e.pg.calls = map[string]int64{"a": 50, "b": 500} // a goes down, b is new
	e.collect(t)
	for _, p := range e.st.projects[1] {
		require.Nil(t, p.QueriesPerSec, p.Project)
	}
}

func TestCollector_CounterReset(t *testing.T) {
	e := newCollEnv(t)
	e.pg.calls = map[string]int64{"a": 4000}
	e.collect(t)
	e.now = e.now.Add(60 * time.Second)
	e.pg.calls = map[string]int64{"a": 10}
	e.collect(t)
	require.Nil(t, e.st.samples[1].QueriesPerSec)
	// The next pass starts again from the new value.
	e.now = e.now.Add(60 * time.Second)
	e.pg.calls = map[string]int64{"a": 70}
	e.collect(t)
	require.InDelta(t, 1, *e.st.samples[2].QueriesPerSec, 1e-9)
}

func TestCollector_PartialFailure(t *testing.T) {
	e := newCollEnv(t)
	pgErr := &pgconn.PgError{Code: "42501", Message: "permission denied for table SECRET_VALUE"}
	e.pg.fail["pg_stat_statements"] = pgErr
	e.c.d.Pooler = fakeWaiting{err: errors.New("boom SECRET_VALUE")}
	e.c.d.Host = func(context.Context) (hostinfo.Snapshot, error) {
		return hostinfo.Snapshot{}, errors.New("host SECRET_VALUE")
	}
	e.collect(t)
	require.Len(t, e.st.samples, 1)
	s := e.st.samples[0]
	require.Nil(t, s.CPUPercent)
	require.Nil(t, s.MemPercent)
	require.Nil(t, s.QueriesPerSec)
	require.Zero(t, s.PoolerWaiting)
	require.Equal(t, 100, s.MaxConnections)
	out := e.log.String()
	for _, step := range []string{"step=host", "step=calls", "step=pooler_waiting", "sqlstate 42501"} {
		require.Contains(t, out, step)
	}
	require.NotContains(t, out, "SECRET_VALUE")
	require.NotContains(t, out, "permission denied")
}

func TestCollector_LockedElsewhere(t *testing.T) {
	e := newCollEnv(t)
	e.st.locked = true
	e.collect(t)
	require.Empty(t, e.st.samples)
	require.Empty(t, e.st.purges)
}

func TestCollector_PurgeHourly(t *testing.T) {
	e := newCollEnv(t)
	start := e.now
	e.collect(t)
	require.Len(t, e.st.purges, 1)
	require.Equal(t, start.Add(-7*24*time.Hour), e.st.purges[0])
	require.Equal(t, 50000, e.st.maxErrs[0])
	require.Equal(t, 20000, e.st.maxHour[0])
	e.now = start.Add(59 * time.Minute)
	e.collect(t)
	require.Len(t, e.st.purges, 1)
	e.now = start.Add(61 * time.Minute)
	e.collect(t)
	require.Len(t, e.st.purges, 2)
	require.Equal(t, e.now.Add(-7*24*time.Hour), e.st.purges[1])
}

// countingPG and countingStore count the queries of a pass.
type countingPG struct {
	pgxQuerier
	n int
}

func (c *countingPG) Query(ctx context.Context, sql string, a ...any) (pgx.Rows, error) {
	c.n++
	return c.pgxQuerier.Query(ctx, sql, a...)
}
func (c *countingPG) QueryRow(ctx context.Context, sql string, a ...any) pgx.Row {
	c.n++
	return c.pgxQuerier.QueryRow(ctx, sql, a...)
}

func TestCollector_Integration(t *testing.T) {
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	st, err := store.Open(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	cfg, err := pgxpool.ParseConfig(s.AdminDSN)
	require.NoError(t, err)
	cfg.ConnConfig.Database = "basalith"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	pg := &countingPG{pgxQuerier: pool}
	smp := hostinfo.NewSampler("/")
	c := NewCollector(CollectorDeps{
		Store:    st,
		PG:       pg,
		Host:     smp.Snapshot,
		Pooler:   fakeWaiting{},
		Projects: func(context.Context) ([]engine.ProjectStat, error) { return nil, nil },
	})
	require.NoError(t, c.Collect(ctx))
	require.NoError(t, c.Collect(ctx))
	t.Logf("collector Postgres queries per pass (steady state): %d", pg.n/2)
	got, ok, err := st.LatestSample(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 100, got.MaxConnections)
	require.Greater(t, got.LogBytes, int64(0))
	require.Greater(t, got.Connections, 0)
}

func (e *collEnv) at(d time.Duration) { e.now = e.now.Add(d) }

func TestCollector_RateUsesRealElapsed(t *testing.T) {
	e := newCollEnv(t)
	e.pg.calls = map[string]int64{"a": 1000}
	e.collect(t)
	e.at(120 * time.Second)
	e.pg.calls = map[string]int64{"a": 7000}
	e.collect(t)
	require.InDelta(t, 50, *e.st.samples[1].QueriesPerSec, 1e-9)
}

func TestCollector_RateAfterFailedRead(t *testing.T) {
	e := newCollEnv(t)
	e.pg.calls = map[string]int64{"a": 1000}
	e.collect(t)
	e.at(60 * time.Second)
	e.pg.calls = map[string]int64{"a": 4000}
	e.pg.fail["pg_stat_statements"] = errors.New("x")
	e.collect(t)
	require.Nil(t, e.st.samples[1].QueriesPerSec)
	delete(e.pg.fail, "pg_stat_statements")
	e.at(60 * time.Second)
	e.pg.calls = map[string]int64{"a": 7000} // 6000 in 120 s
	e.collect(t)
	require.InDelta(t, 50, *e.st.samples[2].QueriesPerSec, 1e-9)
}

func TestCollector_RateAfterSkippedPass(t *testing.T) {
	e := newCollEnv(t)
	e.pg.calls = map[string]int64{"a": 1000}
	e.collect(t)
	e.at(60 * time.Second)
	e.st.locked = true
	e.collect(t)
	e.st.locked = false
	e.at(60 * time.Second)
	e.pg.calls = map[string]int64{"a": 7000}
	e.collect(t)
	require.Len(t, e.st.samples, 2)
	require.InDelta(t, 50, *e.st.samples[1].QueriesPerSec, 1e-9)
}

func TestCollector_NewProjectDoesNotSpike(t *testing.T) {
	e := newCollEnv(t)
	e.pg.calls = map[string]int64{"a": 1000}
	e.pg.xact = map[string]int64{"a": 100}
	e.collect(t)
	e.at(60 * time.Second)
	e.pg.calls = map[string]int64{"a": 4000, "b": 9_000_000}
	e.pg.xact = map[string]int64{"a": 700, "b": 9_000_000}
	e.collect(t)
	s := e.st.samples[1]
	require.InDelta(t, 50, *s.QueriesPerSec, 1e-9)
	require.InDelta(t, 10, *s.TransactionsPerSec, 1e-9)
}

func TestCollector_DroppedProjectDoesNotNil(t *testing.T) {
	e := newCollEnv(t)
	e.pg.calls = map[string]int64{"a": 1000, "b": 5000}
	e.pg.xact = map[string]int64{"a": 100, "b": 5000}
	e.collect(t)
	e.at(60 * time.Second)
	e.pg.calls = map[string]int64{"a": 4000}
	e.pg.xact = map[string]int64{"a": 700}
	e.collect(t)
	s := e.st.samples[1]
	require.InDelta(t, 50, *s.QueriesPerSec, 1e-9)
	require.InDelta(t, 10, *s.TransactionsPerSec, 1e-9)
}

func TestCollector_EvictionOfOneDBContributesNothing(t *testing.T) {
	e := newCollEnv(t)
	e.pg.calls = map[string]int64{"a": 1000, "b": 5000}
	e.collect(t)
	e.at(60 * time.Second)
	e.pg.calls = map[string]int64{"a": 4000, "b": 20} // b evicted
	e.collect(t)
	require.InDelta(t, 50, *e.st.samples[0+1].QueriesPerSec, 1e-9)
}

func TestCollector_PanicIsContained(t *testing.T) {
	e := newCollEnv(t)
	e.pg.boom = true
	var err error
	require.NotPanics(t, func() { err = e.c.Collect(context.Background()) })
	require.Error(t, err)
	require.Equal(t, 1, e.c.Panics())
	out := e.log.String()
	require.Contains(t, out, "step=panic")
	require.NotContains(t, out, "SECRET_VALUE")
	require.NotContains(t, err.Error(), "SECRET_VALUE")
}

func TestCollector_RunSurvivesPanic(t *testing.T) {
	e := newCollEnv(t)
	e.c.every = 10 * time.Millisecond
	e.pg.boom = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.c.Run(ctx); close(done) }()
	require.Eventually(t, func() bool { e.pg.mu.Lock(); defer e.pg.mu.Unlock(); return true }, time.Second, 10*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	e.pg.mu.Lock()
	e.pg.boom = false
	e.pg.mu.Unlock()
	require.Eventually(t, func() bool { e.st.mu.Lock(); defer e.st.mu.Unlock(); return len(e.st.samples) > 0 }, 2*time.Second, 10*time.Millisecond)
	cancel()
	<-done
	require.GreaterOrEqual(t, e.c.Panics(), 1)
}

func TestCollector_PgLogFailureLogsNoText(t *testing.T) {
	e := newCollEnv(t)
	e.pg.fail["pg_ls_logdir"] = &pgconn.PgError{Code: "42501", Message: "SECRET_VALUE"}
	e.collect(t)
	require.Len(t, e.st.samples, 1)
	require.Contains(t, e.log.String(), "step=pg_log")
	require.NotContains(t, e.log.String(), "SECRET_VALUE")
}

type saveFailStore struct{ *fakeStore }

func (saveFailStore) SaveIngest(context.Context, []store.LogError, map[string]int64) error {
	return errors.New("SECRET_VALUE")
}

func TestCollector_SaveIngestFailureLogsNoText(t *testing.T) {
	e := newCollEnv(t)
	e.c.d.Store = saveFailStore{e.st}
	e.c.d.PoolerLog = func(context.Context) (IngestResult, error) {
		return IngestResult{Cursors: map[string]int64{"pooler:x": 1}}, nil
	}
	e.collect(t)
	require.Len(t, e.st.samples, 1)
	require.Contains(t, e.log.String(), "step=save_ingest")
	require.NotContains(t, e.log.String(), "SECRET_VALUE")
}

func TestCollector_PoolerLog(t *testing.T) {
	e := newCollEnv(t)
	e.c.d.PoolerLog = func(context.Context) (IngestResult, error) {
		return IngestResult{
			Errors:  []store.LogError{{Source: "pooler"}, {Source: "pooler"}},
			Cursors: map[string]int64{"pooler": 42},
		}, nil
	}
	e.collect(t)
	require.Len(t, e.st.samples, 1)
	require.Equal(t, 2, e.st.samples[0].PoolerErrors)
	require.NotContains(t, e.log.String(), "pooler_log")
}

func TestCollector_PoolerLogAbsentIsSilent(t *testing.T) {
	e := newCollEnv(t)
	e.c.d.PoolerLog = func(context.Context) (IngestResult, error) {
		return IngestResult{}, fmt.Errorf("read: %w", ErrNoPoolerLog)
	}
	e.collect(t)
	require.Len(t, e.st.samples, 1)
	require.Zero(t, e.st.samples[0].PoolerErrors)
	require.NotContains(t, e.log.String(), "pooler_log")
}

func TestCollector_PoolerLogFailureLogsCodeOnly(t *testing.T) {
	e := newCollEnv(t)
	e.c.d.PoolerLog = func(context.Context) (IngestResult, error) {
		return IngestResult{}, errors.New("SECRET_VALUE")
	}
	e.collect(t)
	require.Len(t, e.st.samples, 1)
	require.Zero(t, e.st.samples[0].PoolerErrors)
	require.Contains(t, e.log.String(), "step=pooler_log")
	require.NotContains(t, e.log.String(), "SECRET_VALUE")
}

func TestCollector_PoolerLogLostBytesCounter(t *testing.T) {
	e := newCollEnv(t)
	e.c.d.PoolerLog = func(context.Context) (IngestResult, error) {
		return IngestResult{LostBytes: 123456, Cursors: map[string]int64{"pooler": 0}}, nil
	}
	e.collect(t)
	require.Contains(t, e.log.String(), "lost_bytes=123456")
}

// The error rate compares the errors to the projects' calls: only the
// ERROR of the projects' databases enter PgErrors. FATAL (refused
// connection) and errors of the other databases stay in the error log.
func TestCollector_PgErrorsCountsProjectErrorsOnly(t *testing.T) {
	e := newCollEnv(t)
	var saved []store.LogError
	e.c.d.Store = recordStore{fakeStore: e.st, saved: &saved}
	e.c.readPgLogs = func(context.Context) (IngestResult, error) {
		return IngestResult{Errors: []store.LogError{
			{Source: "postgres", Severity: "ERROR", Database: "a"},
			{Source: "postgres", Severity: "ERROR", Database: "b"},
			{Source: "postgres", Severity: "FATAL", Database: "a"},
			{Source: "postgres", Severity: "PANIC", Database: "a"},
			{Source: "postgres", Severity: "ERROR", Database: "basalith"},
			{Source: "postgres", Severity: "ERROR", Database: "postgres"},
			{Source: "postgres", Severity: "ERROR", Database: ""},
		}}, nil
	}
	e.collect(t)
	require.Equal(t, 2, e.st.samples[0].PgErrors)
	require.Len(t, saved, 7, "all the errors stay in log_errors")
}

type recordStore struct {
	*fakeStore
	saved *[]store.LogError
}

func (s recordStore) SaveIngest(_ context.Context, errs []store.LogError, _ map[string]int64) error {
	*s.saved = append(*s.saved, errs...)
	return nil
}

// A fault in reading a log (content written by the projects)
// only takes down that read: the sample is still written, and only a step
// code is logged.
func TestCollector_LogReaderPanicKeepsSample(t *testing.T) {
	e := newCollEnv(t)
	e.c.readPgLogs = func(context.Context) (IngestResult, error) { panic("line SECRET_VALUE") }
	e.c.d.PoolerLog = func(context.Context) (IngestResult, error) { panic("line SECRET_VALUE") }
	var err error
	require.NotPanics(t, func() { err = e.c.Collect(context.Background()) })
	require.NoError(t, err)
	require.Len(t, e.st.samples, 1, "the sample is still written")
	require.NotNil(t, e.st.samples[0].CPUPercent)
	out := e.log.String()
	require.Contains(t, out, "step=pg_log_panic")
	require.Contains(t, out, "step=pooler_log_panic")
	require.NotContains(t, out, "SECRET_VALUE")
	require.Equal(t, 2, e.c.Panics())
}

// M7: the rise of pg_stat_statements_info.dealloc between two samples is
// recorded; the first sample has no starting point, a reset
// counts what was evicted since.
func TestCollector_RecordsDealloc(t *testing.T) {
	e := newCollEnv(t)
	e.pg.dealloc = 10
	e.collect(t)
	require.Zero(t, e.st.samples[0].StatementsEvicted)

	e.at(time.Minute)
	e.pg.dealloc = 14
	e.collect(t)
	require.Equal(t, int64(4), e.st.samples[1].StatementsEvicted)

	e.at(time.Minute)
	e.collect(t)
	require.Zero(t, e.st.samples[2].StatementsEvicted)

	e.at(time.Minute)
	e.pg.dealloc = 2 // pg_stat_statements_reset() or restart
	e.collect(t)
	require.Equal(t, int64(2), e.st.samples[3].StatementsEvicted)
}

// M4: lost bytes and skipped lines of the two logs are recorded per sample.
func TestCollector_RecordsLostAndSkipped(t *testing.T) {
	e := newCollEnv(t)
	e.c.readPgLogs = func(context.Context) (IngestResult, error) {
		return IngestResult{Skipped: 2, LostBytes: 1000}, nil // LostBytes: Task 8, file shrunk
	}
	e.c.d.PoolerLog = func(context.Context) (IngestResult, error) {
		return IngestResult{Skipped: 3, LostBytes: 500}, nil
	}
	e.collect(t)
	s := e.st.samples[0]
	require.Equal(t, 5, s.SkippedLines)
	require.Equal(t, int64(1500), s.LostBytes)
}

// M2: the lag is the largest of the two logs.
func TestCollector_RecordsLag(t *testing.T) {
	e := newCollEnv(t)
	e.c.readPgLogs = func(context.Context) (IngestResult, error) { return IngestResult{LagSeconds: 40}, nil }
	e.c.d.PoolerLog = func(context.Context) (IngestResult, error) { return IngestResult{LagSeconds: 700}, nil }
	e.collect(t)
	require.Equal(t, 700, e.st.samples[0].LagSeconds)
}

func (s *fakeStore) allTimes() []store.BaseTime {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.BaseTime
	for _, t := range s.times {
		out = append(out, t...)
	}
	return out
}

func (s *fakeStore) allTop() []store.TopQuery {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.TopQuery
	for _, t := range s.top {
		out = append(out, t...)
	}
	return out
}

var stmtA = stmtKey{DB: "a", UserID: 10, QueryID: 1, TopLevel: true}

func TestCollector_FirstPassWritesNothing(t *testing.T) {
	e := newCollEnv(t)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {10, 100, 1, 0, 0}}
	e.collect(t)
	require.Empty(t, e.st.allTimes())
	require.Empty(t, e.st.allTop())
}

func TestCollector_BaseTimeRows(t *testing.T) {
	e := newCollEnv(t)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {10, 100, 0, 0, 0}}
	e.collect(t)
	e.at(time.Minute)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {40, 1300, 0, 0, 0}}
	e.collect(t)
	at := e.now
	require.Equal(t, []store.BaseTime{
		{At: at, Project: "a", Calls: 30, ExecMs: 1200},
		{At: at, Project: "b"}, // project without a call: 0, not absent
	}, e.st.allTimes())
}

func TestCollector_ResetGivesEmptyBucket(t *testing.T) {
	e := newCollEnv(t)
	e.pg.resetMark = "m1"
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {10, 100, 0, 0, 0}}
	e.collect(t)
	e.at(time.Minute)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {20, 200, 0, 0, 0}}
	e.collect(t)
	require.Len(t, e.st.allTimes(), 2)

	// pg_stat_statements_reset(): the mark changes, no row.
	e.at(time.Minute)
	e.pg.resetMark = "m2"
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {500, 5000, 0, 0, 0}}
	e.collect(t)
	require.Len(t, e.st.allTimes(), 2)

	e.at(time.Minute)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {505, 5050, 0, 0, 0}}
	e.collect(t)
	got := e.st.allTimes()
	require.Len(t, got, 4)
	require.Equal(t, store.BaseTime{At: e.now, Project: "a", Calls: 5, ExecMs: 50}, got[2])
}

func TestCollector_PartialOnDealloc(t *testing.T) {
	e := newCollEnv(t)
	e.pg.dealloc = 5
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {10, 100, 0, 0, 0}}
	e.collect(t)
	e.at(time.Minute)
	e.pg.dealloc = 7
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {11, 110, 0, 0, 0}}
	e.collect(t)
	got := e.st.allTimes()
	require.NotEmpty(t, got)
	for _, bt := range got {
		require.True(t, bt.Partial, bt.Project)
	}
}

func TestCollector_TopQueriesAtBucketEnd(t *testing.T) {
	e := newCollEnv(t)
	start := e.now // 10:00
	e.pg.texts = map[int64]string{1: "SELECT SECRET_VALUE FROM t"}
	for i := 0; i <= 5; i++ {
		e.pg.stmts = map[stmtKey]stmtVal{stmtA: {int64(10 + 10*i), float64(100 + 100*i), int64(i), int64(7 * i), int64(3 * i)}}
		e.collect(t)
		if i < 5 {
			require.Empty(t, e.st.allTop(), "passe %d", i)
			e.at(time.Minute)
		}
	}
	require.Equal(t, []store.TopQuery{{
		Start: start, Project: "a", QueryID: 1, Query: "SELECT SECRET_VALUE FROM t",
		Calls: 50, ExecMs: 500, Rows: 5, BlksHit: 35, BlksRead: 15,
	}}, e.st.allTop())
	require.NotContains(t, e.log.String(), "SECRET_VALUE")
}

func TestCollector_TopQueriesTextFailureKeepsNumbers(t *testing.T) {
	e := newCollEnv(t)
	e.pg.texts = map[int64]string{1: "SELECT 1"}
	e.pg.fail["ANY($1)"] = &pgconn.PgError{Code: "42501", Message: "SECRET_VALUE"}
	for i := 0; i <= 5; i++ {
		e.pg.stmts = map[stmtKey]stmtVal{stmtA: {int64(10 * i), float64(10 * i), 0, 0, 0}}
		e.collect(t)
		e.at(time.Minute)
	}
	top := e.st.allTop()
	require.Len(t, top, 1)
	require.Empty(t, top[0].Query)
	require.Equal(t, int64(50), top[0].Calls)
	require.Contains(t, e.log.String(), "step=statements_text")
	require.NotContains(t, e.log.String(), "SECRET_VALUE")
}

func TestCollector_StatementsFailureKeepsState(t *testing.T) {
	e := newCollEnv(t)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {10, 100, 0, 0, 0}}
	e.collect(t)
	e.at(time.Minute)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {20, 200, 0, 0, 0}}
	e.pg.fail["showtext"] = &pgconn.PgError{Code: "42501", Message: "SECRET_VALUE"}
	e.collect(t)
	require.Empty(t, e.st.allTimes())
	require.Contains(t, e.log.String(), "step=statements")
	require.NotContains(t, e.log.String(), "SECRET_VALUE")

	delete(e.pg.fail, "showtext")
	e.at(time.Minute)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {30, 300, 0, 0, 0}}
	e.collect(t)
	got := e.st.allTimes()
	require.Equal(t, store.BaseTime{At: e.now, Project: "a", Calls: 20, ExecMs: 200}, got[0])
}

type stmtSaveFailStore struct{ *fakeStore }

func (stmtSaveFailStore) InsertStatements(context.Context, []store.BaseTime, []store.TopQuery) error {
	return errors.New("SECRET_VALUE")
}

func TestCollector_StatementsSaveFailureLogsCodeOnly(t *testing.T) {
	e := newCollEnv(t)
	e.c.d.Store = stmtSaveFailStore{e.st}
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {10, 100, 0, 0, 0}}
	e.collect(t)
	e.at(time.Minute)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {20, 200, 0, 0, 0}}
	e.collect(t)
	require.Len(t, e.st.samples, 2, "the main sample is written")
	require.Contains(t, e.log.String(), "step=statements_save")
	require.NotContains(t, e.log.String(), "SECRET_VALUE")
}

func TestCollector_StatementsIntegration(t *testing.T) {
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
	t.Cleanup(pool.Close)

	logs := &strings.Builder{}
	c := NewCollector(CollectorDeps{
		Store:  e.st,
		PG:     pool,
		Pooler: fakeWaiting{},
		Projects: func(context.Context) ([]engine.ProjectStat, error) {
			return []engine.ProjectStat{{Name: "project_app"}}, nil
		},
		Log: slog.New(slog.NewTextHandler(logs, nil)),
	})
	require.NoError(t, c.Collect(ctx))

	conn, err := pgx.ConnectConfig(ctx, app)
	require.NoError(t, err)
	for i := 0; i < 50; i++ {
		_, err := conn.Exec(ctx, "SELECT 1")
		require.NoError(t, err)
	}
	require.NoError(t, conn.Close(ctx))

	require.NoError(t, c.Collect(ctx))
	require.NotContains(t, logs.String(), "step=statements", logs.String())
	var calls int64
	var execMs float64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT calls, exec_ms FROM base_time WHERE project = 'project_app'`).Scan(&calls, &execMs))
	require.GreaterOrEqual(t, calls, int64(50))
	require.GreaterOrEqual(t, execMs, 0.0)
}

// A long interruption is not written as one minute: new starting
// point, no row on this pass, nor for the slice left unfinished.
func TestCollector_LongGapWritesNothing(t *testing.T) {
	e := newCollEnv(t)
	e.pg.texts = map[int64]string{1: "SELECT 1"}
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {10, 100, 0, 0, 0}}
	e.collect(t)
	e.at(time.Minute)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {20, 200, 0, 0, 0}}
	e.collect(t)
	require.Len(t, e.st.allTimes(), 2)

	e.at(10 * time.Minute) // 10:11
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {5000, 50000, 0, 0, 0}}
	e.collect(t)
	require.Len(t, e.st.allTimes(), 2)
	require.Empty(t, e.st.allTop())

	e.at(time.Minute) // 10:12
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {5003, 50030, 0, 0, 0}}
	e.collect(t)
	got := e.st.allTimes()
	require.Len(t, got, 4)
	require.Equal(t, store.BaseTime{At: e.now, Project: "a", Calls: 3, ExecMs: 30}, got[2])
	require.Empty(t, e.st.allTop())

	// The 10:10 slice closes at 10:15 with only the deltas since 10:11.
	for e.now.Before(time.Date(2026, 11, 12, 10, 15, 0, 0, time.UTC)) {
		e.at(time.Minute)
		e.collect(t)
	}
	top := e.st.allTop()
	require.Len(t, top, 1)
	require.Equal(t, int64(3), top[0].Calls)
	require.Equal(t, time.Date(2026, 11, 12, 10, 10, 0, 0, time.UTC), top[0].Start)
}

// Partial covers the same interval as the delta: an eviction during a
// pass whose read failed marks the next row.
func TestCollector_PartialSurvivesFailedPass(t *testing.T) {
	e := newCollEnv(t)
	e.pg.dealloc = 5
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {10, 100, 0, 0, 0}}
	e.collect(t)

	e.at(time.Minute)
	e.pg.dealloc = 7
	e.pg.fail["showtext"] = errors.New("x")
	e.collect(t)
	require.Empty(t, e.st.allTimes())

	delete(e.pg.fail, "showtext")
	e.at(time.Minute)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {20, 200, 0, 0, 0}}
	e.collect(t)
	got := e.st.allTimes()
	require.NotEmpty(t, got)
	for _, bt := range got {
		require.True(t, bt.Partial, bt.Project)
	}

	e.at(time.Minute)
	e.collect(t)
	for _, bt := range e.st.allTimes()[len(got):] {
		require.False(t, bt.Partial, bt.Project)
	}
}

// Dealloc read failed: we do not know, the row is partial.
func TestCollector_PartialOnDeallocReadFailure(t *testing.T) {
	e := newCollEnv(t)
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {10, 100, 0, 0, 0}}
	e.collect(t)
	e.at(time.Minute)
	e.pg.fail["SELECT dealloc"] = errors.New("x")
	e.pg.stmts = map[stmtKey]stmtVal{stmtA: {20, 200, 0, 0, 0}}
	e.collect(t)
	got := e.st.allTimes()
	require.NotEmpty(t, got)
	require.True(t, got[0].Partial)
}
