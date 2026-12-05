package status

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/store"
)

type fakeSvcStore struct {
	last   *store.Sample
	groups []store.ErrorGroup
	spans  []time.Duration
	series []store.Bucket
	calls  int

	gotProjects []string
	gotSource   string
	gotSince    time.Time

	// Reads for a database's health.
	windows      map[string]store.BaseWindow
	baselines    map[string]store.Baseline
	minutes      map[string][]store.BaseTime
	basePoints   []store.BasePoint
	periodQ      []store.PeriodQuery
	baselineN    int
	minutesFor   []string
	gotBucket    time.Duration
	gotPeriodLim int

	// Failed reads.
	errWindows, errBaselines, errLatest, errCounts, errHourly error

	// Errors per hour over 24 h.
	hourly       [24]int
	gotHourlyDB  string
	gotHourlyNow time.Time

	// Read counts.
	windowsN, latestN, countsN, topErrN, betweenN int
	topErrs                                       map[string]string
	gotTopErrDBs                                  []string
	betweenFrom, betweenTo                        time.Time
	between                                       float64
}

func (f *fakeSvcStore) TopErrorMessages(_ context.Context, _ string, _ time.Time, dbs []string) (map[string]string, error) {
	f.topErrN++
	f.gotTopErrDBs = dbs
	if f.topErrs == nil {
		return map[string]string{}, nil
	}
	return f.topErrs, nil
}
func (f *fakeSvcStore) BaseTimeBetween(_ context.Context, _ string, from, to time.Time) (float64, error) {
	f.betweenN++
	f.betweenFrom, f.betweenTo = from, to
	return f.between, nil
}

// reads: store reads done by BaseSignals.
func (f *fakeSvcStore) reads() int {
	return f.windowsN + f.baselineN + f.latestN + f.calls + f.countsN + f.topErrN + len(f.minutesFor)
}

func (f *fakeSvcStore) BaseWindows(context.Context, time.Time) (map[string]store.BaseWindow, error) {
	f.windowsN++
	if f.errWindows != nil {
		return nil, f.errWindows
	}
	return f.windows, nil
}
func (f *fakeSvcStore) BaseBaselines(context.Context, time.Time, time.Time, int64) (map[string]store.Baseline, error) {
	f.baselineN++
	if f.errBaselines != nil {
		return nil, f.errBaselines
	}
	return f.baselines, nil
}
func (f *fakeSvcStore) BaseMinutes(_ context.Context, project string, _ time.Time) ([]store.BaseTime, error) {
	f.minutesFor = append(f.minutesFor, project)
	return f.minutes[project], nil
}
func (f *fakeSvcStore) BaseSeries(_ context.Context, _ string, _ time.Time, bucket time.Duration) ([]store.BasePoint, error) {
	f.gotBucket = bucket
	return f.basePoints, nil
}
func (f *fakeSvcStore) PeriodQueries(_ context.Context, _ string, _ time.Time, limit int) ([]store.PeriodQuery, error) {
	f.gotPeriodLim = limit
	if len(f.periodQ) > limit {
		return f.periodQ[:limit], nil
	}
	return f.periodQ, nil
}
func (f *fakeSvcStore) ErrorSummaries(context.Context, string, time.Time, time.Time, int) ([]store.ErrorSummary, error) {
	return nil, nil
}
func (f *fakeSvcStore) ErrorsHourly(_ context.Context, database string, now time.Time) ([24]int, error) {
	f.gotHourlyDB, f.gotHourlyNow = database, now
	if f.errHourly != nil {
		return [24]int{}, f.errHourly
	}
	return f.hourly, nil
}

func (f *fakeSvcStore) Series(_ context.Context, since time.Time, b time.Duration) ([]store.Bucket, error) {
	f.calls++
	f.spans = append(f.spans, t0.Sub(since))
	return f.series, nil
}
func (f *fakeSvcStore) ProjectSeries(context.Context, time.Time, time.Duration, string) (map[string][]store.ProjectPoint, error) {
	return nil, nil
}
func (f *fakeSvcStore) ProjectsFirstSeen(_ context.Context, projects []string) (map[string]time.Time, error) {
	f.gotProjects = projects
	return map[string]time.Time{"a": t0}, nil
}
func (f *fakeSvcStore) ErrorCountsByDatabase(_ context.Context, source string, since time.Time) (map[string]int, error) {
	f.countsN++
	f.gotSource, f.gotSince = source, since
	if f.errCounts != nil {
		return nil, f.errCounts
	}
	return map[string]int{"a": 2}, nil
}
func (f *fakeSvcStore) LatestSample(context.Context) (store.Sample, bool, error) {
	f.latestN++
	if f.errLatest != nil {
		return store.Sample{}, false, f.errLatest
	}
	if f.last == nil {
		return store.Sample{}, false, nil
	}
	return *f.last, true, nil
}
func (f *fakeSvcStore) RecentErrors(context.Context, string, int, string) ([]store.LogError, error) {
	return nil, nil
}

// ErrorGroups imitates the database: filter then limit.
func (f *fakeSvcStore) ErrorGroups(_ context.Context, _ time.Time, source string, limit int, _ string) ([]store.ErrorGroup, error) {
	var out []store.ErrorGroup
	for _, g := range f.groups {
		if source == "" || g.Source == source {
			out = append(out, g)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func TestService_Overview(t *testing.T) {
	fs := &fakeSvcStore{}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	v, _, _, _, err := s.Overview(context.Background(), 24*time.Hour, 10*time.Minute)
	require.NoError(t, err)
	require.Equal(t, "stale", v.Reasons[0].Code)
	require.Equal(t, []time.Duration{15 * time.Minute, 24 * time.Hour}, fs.spans)

	fs.last = freshSample()
	fs.last.LogBytes = 42
	v, _, logBytes, _, err := s.Overview(context.Background(), time.Hour, time.Minute)
	require.NoError(t, err)
	require.Equal(t, LevelOK, v.Level)
	require.EqualValues(t, 42, logBytes)
}

// Losses and evictions are sums over the displayed period; the lag is
// that of the last sample.
func TestService_OverviewIngest(t *testing.T) {
	fs := &fakeSvcStore{last: freshSample(), series: []store.Bucket{
		{Start: t0.Add(-2 * time.Minute), LostBytes: 100, SkippedLines: 1, LagSeconds: 500, StatementsEvicted: 2},
		{Start: t0.Add(-time.Minute), LostBytes: 20, SkippedLines: 2, LagSeconds: 40, StatementsEvicted: 1},
	}}
	fs.last.LagSeconds = 12
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	_, _, _, ing, err := s.Overview(context.Background(), time.Hour, time.Minute)
	require.NoError(t, err)
	require.Equal(t, Ingest{LostBytes: 120, SkippedLines: 3, LagSeconds: 12, StatementsEvicted: 3}, ing)
}

func TestService_ErrorsFilterGroups(t *testing.T) {
	fs := &fakeSvcStore{groups: []store.ErrorGroup{{Source: "postgres", Count: 3}, {Source: "pooler", Count: 2}}}
	s := NewService(fs, nil)
	_, g, err := s.Errors(context.Background(), "pooler", 10, "")
	require.NoError(t, err)
	require.Len(t, g, 1)
	require.Equal(t, "pooler", g[0].Source)
	_, g, _ = s.Errors(context.Background(), "", 10, "")
	require.Len(t, g, 2)
}

func TestService_ErrorsSourceBeforeLimit(t *testing.T) {
	fs := &fakeSvcStore{}
	for i := 0; i < 300; i++ {
		fs.groups = append(fs.groups, store.ErrorGroup{Source: "postgres", Count: 1000 - i})
	}
	fs.groups = append(fs.groups, store.ErrorGroup{Source: "pooler", Count: 2}, store.ErrorGroup{Source: "pooler", Count: 1})
	s := NewService(fs, nil)
	_, g, err := s.Errors(context.Background(), "pooler", 10, "")
	require.NoError(t, err)
	require.Len(t, g, 2)
}

func TestService_Overview1hOneSeriesRead(t *testing.T) {
	fs := &fakeSvcStore{last: freshSample()}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	_, _, _, _, err := s.Overview(context.Background(), time.Hour, time.Minute)
	require.NoError(t, err)
	require.Equal(t, 1, fs.calls)
}

// A slice only has a rate if the 15 min ending with it count
// at least 200 queries (errors + successful), the verdict rule: the page
// shows the number of errors otherwise. Measured on a VM: 20 × "1/0" at rest
// in the same minute gave "95%" under a "too few" verdict.
func TestService_OverviewRateNeeds200In15Min(t *testing.T) {
	r := func(v float64) *float64 { return &v }
	fs := &fakeSvcStore{last: freshSample(), series: []store.Bucket{
		{Start: t0.Add(-3 * time.Minute), PgErrors: 20, ErrorRate: r(20.0 / 21), WindowTotal: r(21)},
		{Start: t0.Add(-2 * time.Minute), PgErrors: 5, ErrorRate: r(5.0 / 60), WindowTotal: r(199)},
		{Start: t0.Add(-time.Minute), PgErrors: 5, ErrorRate: r(5.0 / 60), WindowTotal: r(200)},
		{Start: t0, PgErrors: 9, ErrorRate: nil, WindowTotal: nil},
	}}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	for _, c := range []struct{ rng, bucket time.Duration }{{time.Hour, time.Minute}, {24 * time.Hour, 10 * time.Minute}} {
		_, series, _, _, err := s.Overview(context.Background(), c.rng, c.bucket)
		require.NoError(t, err)
		require.Nil(t, series[0].ErrorRate, "burst of 20 errors at rest: no rate")
		require.Equal(t, 20, series[0].PgErrors, "the number of errors stays")
		require.Nil(t, series[1].ErrorRate)
		require.NotNil(t, series[2].ErrorRate)
		require.Nil(t, series[3].ErrorRate)
	}
}

func TestService_FirstSeen(t *testing.T) {
	fs := &fakeSvcStore{}
	svc := NewService(fs, nil)
	got, err := svc.FirstSeen(context.Background(), []string{"a", "b"})
	require.NoError(t, err)
	require.Equal(t, map[string]time.Time{"a": t0}, got)
	require.Equal(t, []string{"a", "b"}, fs.gotProjects)
}

func TestService_ErrorCounts(t *testing.T) {
	fs := &fakeSvcStore{}
	svc := NewService(fs, nil)
	since := t0.Add(-time.Hour)
	got, err := svc.ErrorCounts(context.Background(), "postgres", since)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"a": 2}, got)
	require.Equal(t, "postgres", fs.gotSource)
	require.True(t, fs.gotSince.Equal(since))
}

// The 7-day baseline is only reread after baselineTTL.
func TestService_BaselineCached(t *testing.T) {
	fs := &fakeSvcStore{}
	s := NewService(fs, nil)
	now := t0
	s.now = func() time.Time { return now }
	ctx := context.Background()
	_, _, err := s.BaseSignals(ctx, []string{"app"})
	require.NoError(t, err)
	now = t0.Add(5 * time.Minute)
	_, _, err = s.BaseSignals(ctx, []string{"app"})
	require.NoError(t, err)
	require.Equal(t, 1, fs.baselineN)
	now = t0.Add(10*time.Minute + time.Second)
	_, _, err = s.BaseSignals(ctx, []string{"app"})
	require.NoError(t, err)
	require.Equal(t, 2, fs.baselineN)
}

// Minutes and queries are only read for the database that is slow.
func TestService_SlowdownOnlyWhenSlow(t *testing.T) {
	hist := store.Baseline{MedianMs: 4, Windows: 600, FirstAt: t0.Add(-72 * time.Hour)}
	m := func(d time.Duration, ms float64) store.BaseTime {
		return store.BaseTime{At: t0.Add(d), Project: "slow", Calls: 100, ExecMs: 100 * ms}
	}
	fs := &fakeSvcStore{
		windows: map[string]store.BaseWindow{
			"slow": {Calls: 300, ExecMs: 300 * 310, Last: t0},
			"fast": {Calls: 300, ExecMs: 300 * 4, Last: t0},
		},
		baselines: map[string]store.Baseline{"slow": hist, "fast": hist},
		minutes: map[string][]store.BaseTime{"slow": {
			m(-23*time.Minute, 5), m(-22*time.Minute, 300), m(-21*time.Minute, 310), m(-20*time.Minute, 320),
		}},
		periodQ: []store.PeriodQuery{{Project: "slow", QueryID: 1, Query: "SELECT 1", Calls: 10, ExecMs: 20000}},
	}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	sig, _, err := s.BaseSignals(context.Background(), []string{"slow", "fast"})
	require.NoError(t, err)
	require.Equal(t, []string{"slow"}, fs.minutesFor)
	require.Equal(t, 1, fs.gotPeriodLim)
	slow := sig["slow"]
	require.NotNil(t, slow.Since)
	require.Equal(t, t0.Add(-23*time.Minute), *slow.Since)
	require.Equal(t, "SELECT 1", slow.TopQuery)
	require.NotNil(t, slow.TopShare)
	require.InDelta(t, 20000.0/93500, *slow.TopShare, 1e-9)
	require.Nil(t, sig["fast"].Since)
	require.False(t, slow.LocksKnown, "without the present moment")
	require.Equal(t, t0, *slow.SampledAt)
}

func TestService_BaseHealthShares(t *testing.T) {
	fs := &fakeSvcStore{
		basePoints: []store.BasePoint{{Start: t0, Calls: 10, ExecMs: 60}, {Start: t0.Add(time.Minute), Calls: 5, ExecMs: 40, Partial: true}},
		periodQ: []store.PeriodQuery{
			{Project: "app", QueryID: 1, Calls: 4, ExecMs: 82},
			{Project: "app", QueryID: 2, Calls: 3, ExecMs: 9},
		},
		between: 100,
	}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	h, err := s.BaseHealth(context.Background(), "app", time.Hour, time.Minute)
	require.NoError(t, err)
	require.Len(t, h.Queries, 2)
	require.InDelta(t, 0.82, *h.Queries[0].Share, 1e-9)
	require.InDelta(t, 0.09, *h.Queries[1].Share, 1e-9)
	require.InDelta(t, 20.5, h.Queries[0].MeanMs, 1e-9)
	require.InDelta(t, 0.09, *h.Others, 1e-9)
	require.True(t, h.Partial)
	require.Equal(t, topPerBucket, fs.gotPeriodLim)
	require.NotNil(t, h.Errors)
	require.NotNil(t, h.Recent)

	fs.basePoints, fs.between = []store.BasePoint{{Start: t0}}, 0
	h, err = s.BaseHealth(context.Background(), "app", time.Hour, time.Minute)
	require.NoError(t, err)
	require.Nil(t, h.Queries[0].Share)
	require.Nil(t, h.Others)
	require.False(t, h.Partial)

	// Nothing at all: empty lists, not nil (the API returns [] and not null).
	fs.basePoints, fs.periodQ = nil, nil
	h, err = s.BaseHealth(context.Background(), "app", time.Hour, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, h.Series)
	require.NotNil(t, h.Queries)
}

// Errors per hour cover 24 h whatever the period; a failed
// read is logged and leaves the field empty, without making
// the health fail.
func TestService_BaseHealthErrorsHourly(t *testing.T) {
	fs := &fakeSvcStore{}
	fs.hourly[17] = 5
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	h, err := s.BaseHealth(context.Background(), "app", time.Hour, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, h.ErrorsHourly)
	require.Equal(t, 5, h.ErrorsHourly[17])
	require.Equal(t, "app", fs.gotHourlyDB)
	require.Equal(t, t0, fs.gotHourlyNow)

	var buf bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&buf, nil))
	fs.errHourly = errors.New("secret")
	h, err = s.BaseHealth(context.Background(), "app", time.Hour, time.Minute)
	require.NoError(t, err)
	require.Nil(t, h.ErrorsHourly)
	require.Contains(t, buf.String(), "step=errors_hourly")
	require.NotContains(t, buf.String(), "secret")
}

func TestService_BaseHealthResolution(t *testing.T) {
	fs := &fakeSvcStore{}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	for _, b := range []time.Duration{time.Minute, 5 * time.Minute, time.Hour} {
		_, err := s.BaseHealth(context.Background(), "app", 24*time.Hour, b)
		require.NoError(t, err)
		require.Equal(t, b, fs.gotBucket)
	}
}

// The shares of the whole server: each query over the time of its database.
func TestService_PeriodShares(t *testing.T) {
	fs := &fakeSvcStore{
		windows: map[string]store.BaseWindow{"app": {ExecMs: 200}},
		periodQ: []store.PeriodQuery{{Project: "app", ExecMs: 50}, {Project: "check10", ExecMs: 10}},
	}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	qs, errs, err := s.Period(context.Background(), time.Hour)
	require.NoError(t, err)
	require.InDelta(t, 0.25, *qs[0].Share, 1e-9)
	require.Nil(t, qs[1].Share)
	require.NotNil(t, errs)
}

// A query waiting behind two blockers counts once.
func TestService_BaseSignalsLocks(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"app"}, act: []actRow{
		{db: "app", s: Session{Pid: 1, State: "idle in transaction", Seconds: 40}},
		{db: "app", s: Session{Pid: 2, State: "active", Seconds: 30}, wait: "Lock", blockers: []int32{1, 99}},
		{db: "app", s: Session{Pid: 3, State: "active", Seconds: 4}, wait: "Lock", blockers: []int32{1}},
	}}
	s := NewService(&fakeSvcStore{}, pg)
	s.now = func() time.Time { return t0 }
	sig, _, err := s.BaseSignals(context.Background(), []string{"app", "unknown"})
	require.NoError(t, err)
	app := sig["app"]
	require.True(t, app.LocksKnown)
	require.Equal(t, 2, app.Blocked)
	require.Equal(t, 1, app.BlockedOver10s)
	require.EqualValues(t, 30, app.OldestBlockedSeconds)
	require.False(t, sig["unknown"].LocksKnown)
}

// The present moment is read once per call, even on failure: a Postgres
// that does not answer does not cost one read per database.
func TestService_BaseSignalsNowReadOnce(t *testing.T) {
	pg := &fakeNowPG{dbs: []string{"a", "b", "c"}, err: errors.New("boom")}
	s := NewService(&fakeSvcStore{}, pg)
	s.now = func() time.Time { return t0 }
	sig, _, err := s.BaseSignals(context.Background(), []string{"a", "b", "c"})
	require.NoError(t, err)
	require.Equal(t, 1, pg.count(), "a single attempt")
	for _, n := range []string{"a", "b", "c"} {
		require.False(t, sig[n].LocksKnown, n)
	}
}

// A failed read only removes the rules that depend on it.
func TestService_BaseSignalsPartialFailure(t *testing.T) {
	boom := errors.New("boom")
	fs := &fakeSvcStore{errWindows: boom, last: freshSample()}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	sig, srv, err := s.BaseSignals(context.Background(), []string{"a"})
	require.NoError(t, err)
	a := sig["a"]
	require.True(t, a.SpeedUnknown)
	require.Equal(t, 2, a.Errors, "the errors are still read")
	v := JudgeBase(BaseInput{BaseSignals: a, Server: srv, Now: t0, MaxConnections: 100})
	require.Equal(t, LevelAttention, v.Level, "the errors rule applies")
	require.Equal(t, "Speed not measured.", causeOf(t, v, "slow").Evidence)
	require.False(t, v.HistoryShort)

	fs = &fakeSvcStore{errCounts: boom, last: freshSample()}
	s = NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	sig, srv, err = s.BaseSignals(context.Background(), []string{"a"})
	require.NoError(t, err)
	require.True(t, sig["a"].ErrorsUnknown)
	v = JudgeBase(BaseInput{BaseSignals: sig["a"], Server: srv, Now: t0, MaxConnections: 100})
	c := causeOf(t, v, "errors")
	require.Equal(t, LevelOK, c.Level)
	require.Equal(t, "Could not be read.", c.Evidence)

	// Nothing readable: the error is returned.
	fs = &fakeSvcStore{errWindows: boom, errBaselines: boom, errLatest: boom, errCounts: boom}
	s = NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	_, _, err = s.BaseSignals(context.Background(), []string{"a"})
	require.ErrorIs(t, err, boom)
}

// Two close calls only read the store once; after 15 s, it
// is reread. The outputs are copies.
func TestService_BaseSignalsMemo(t *testing.T) {
	fs := &fakeSvcStore{last: freshSample(), series: []store.Bucket{{Start: t0}}}
	s := NewService(fs, nil)
	now := t0
	s.now = func() time.Time { return now }
	ctx := context.Background()
	sig, srv, err := s.BaseSignals(ctx, []string{"b", "a"})
	require.NoError(t, err)
	first := fs.reads()
	require.Positive(t, first)
	sig["a"] = BaseSignals{Errors: 99}
	srv.Reasons = append(srv.Reasons, Reason{Code: "x"})

	now = t0.Add(10 * time.Second)
	sig, srv, err = s.BaseSignals(ctx, []string{"a", "b"})
	require.NoError(t, err)
	require.Equal(t, first, fs.reads(), "same sorted list: no new read")
	require.Equal(t, 2, sig["a"].Errors, "copy: the caller's change does not stay")
	require.Empty(t, srv.Reasons)

	_, _, err = s.BaseSignals(ctx, []string{"a"})
	require.NoError(t, err)
	require.Greater(t, fs.reads(), first, "other list: reread")
	second := fs.reads()

	now = t0.Add(26 * time.Second)
	_, _, err = s.BaseSignals(ctx, []string{"a"})
	require.NoError(t, err)
	require.Greater(t, fs.reads(), second, "after 15 s: reread")
}

// A failed read is not kept: the next call rereads.
func TestService_BaseSignalsMemoSkipsFailures(t *testing.T) {
	fs := &fakeSvcStore{errCounts: errors.New("boom")}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	ctx := context.Background()
	_, _, err := s.BaseSignals(ctx, []string{"a"})
	require.NoError(t, err)
	_, _, err = s.BaseSignals(ctx, []string{"a"})
	require.NoError(t, err)
	require.Equal(t, 2, fs.countsN)
}

// /status reads Overview then the database signals: the last sample and the
// last 15 minutes are only read once.
func TestService_ServerSignalsReuseOverview(t *testing.T) {
	fs := &fakeSvcStore{last: freshSample()}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	ctx := context.Background()
	_, _, _, _, err := s.Overview(ctx, time.Hour, time.Minute)
	require.NoError(t, err)
	_, srv, err := s.BaseSignals(ctx, []string{"a"})
	require.NoError(t, err)
	require.Equal(t, 1, fs.latestN)
	require.Equal(t, 1, fs.calls)
	require.False(t, srv.Unknown)
}

// The most frequent message is only read for databases that have
// errors, through a bounded read.
func TestService_TopErrorsOnlyForBasesWithErrors(t *testing.T) {
	fs := &fakeSvcStore{topErrs: map[string]string{"a": "deadlock detected"}}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	sig, _, err := s.BaseSignals(context.Background(), []string{"a", "b"})
	require.NoError(t, err)
	require.Equal(t, []string{"a"}, fs.gotTopErrDBs)
	require.Equal(t, "deadlock detected", sig["a"].TopError)
}

// Measurement stopped: the server part says so, with the date of the last sample.
func TestService_ServerSignalsStale(t *testing.T) {
	old := freshSample()
	old.At = t0.Add(-40 * time.Minute)
	fs := &fakeSvcStore{last: old}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	_, srv, err := s.BaseSignals(context.Background(), []string{"a"})
	require.NoError(t, err)
	require.Equal(t, []Reason{{Code: "stale", Level: LevelAttention, Message: "Measurement stopped 40 min ago."}}, srv.Reasons)
	require.Equal(t, old.At, *srv.StaleSince)
	require.False(t, srv.NoSample)

	s = NewService(&fakeSvcStore{}, nil)
	s.now = func() time.Time { return t0 }
	_, srv, err = s.BaseSignals(context.Background(), []string{"a"})
	require.NoError(t, err)
	require.True(t, srv.NoSample)
	require.Nil(t, srv.StaleSince)
}

// The heaviest query carries its identifier.
func TestService_SlowdownTopQueryID(t *testing.T) {
	hist := store.Baseline{MedianMs: 4, Windows: 600, FirstAt: t0.Add(-72 * time.Hour)}
	fs := &fakeSvcStore{
		windows:   map[string]store.BaseWindow{"slow": {Calls: 300, ExecMs: 300 * 310, Last: t0}},
		baselines: map[string]store.Baseline{"slow": hist},
		minutes: map[string][]store.BaseTime{"slow": {
			{At: t0.Add(-time.Minute), Project: "slow", Calls: 100, ExecMs: 100 * 300},
		}},
		periodQ: []store.PeriodQuery{{Project: "slow", QueryID: -42, Query: "SELECT 1", Calls: 10, ExecMs: 100}},
	}
	s := NewService(fs, nil)
	s.now = func() time.Time { return t0 }
	sig, _, err := s.BaseSignals(context.Background(), []string{"slow"})
	require.NoError(t, err)
	require.EqualValues(t, -42, sig["slow"].TopQueryID)
}

// The share of the heaviest query only counts the minutes of the
// closed slices: the minute of the open slice is not in the denominator.
func TestService_SlowdownShareClosedBuckets(t *testing.T) {
	hist := store.Baseline{MedianMs: 4, Windows: 600, FirstAt: t0.Add(-72 * time.Hour)}
	now := t0.Add(3 * time.Minute) // open slice: [t0, t0+5 min)
	m := func(d time.Duration) store.BaseTime {
		return store.BaseTime{At: t0.Add(d), Project: "slow", Calls: 100, ExecMs: 100 * 300}
	}
	fs := &fakeSvcStore{
		windows:   map[string]store.BaseWindow{"slow": {Calls: 300, ExecMs: 300 * 310, Last: now}},
		baselines: map[string]store.Baseline{"slow": hist},
		// Minutes [t0-3, t0-2), [t0-2, t0-1), [t0-1, t0) closed; [t0, t0+1) open.
		minutes: map[string][]store.BaseTime{"slow": {m(-2 * time.Minute), m(-time.Minute), m(0), m(time.Minute)}},
		periodQ: []store.PeriodQuery{{Project: "slow", QueryID: 1, Query: "SELECT 1", Calls: 10, ExecMs: 45000}},
	}
	s := NewService(fs, nil)
	s.now = func() time.Time { return now }
	sig, _, err := s.BaseSignals(context.Background(), []string{"slow"})
	require.NoError(t, err)
	require.InDelta(t, 0.5, *sig["slow"].TopShare, 1e-9)
}

// Health of a database: the denominator of the shares is the time of the closed
// slices that the queries of the period cover.
func TestService_BaseHealthSharesClosedBuckets(t *testing.T) {
	now := t0.Add(3 * time.Minute)
	fs := &fakeSvcStore{
		basePoints: []store.BasePoint{{Start: t0, Calls: 10, ExecMs: 1000}},
		periodQ:    []store.PeriodQuery{{Project: "app", QueryID: 1, Calls: 4, ExecMs: 50}},
		between:    200,
	}
	s := NewService(fs, nil)
	s.now = func() time.Time { return now }
	h, err := s.BaseHealth(context.Background(), "app", time.Hour, time.Minute)
	require.NoError(t, err)
	require.InDelta(t, 0.25, *h.Queries[0].Share, 1e-9)
	require.InDelta(t, 0.75, *h.Others, 1e-9)
	// First slice: the one that follows since (t0+3 min − 1 h), up to the
	// open slice; a minute At covers [At − 1 min, At).
	require.Equal(t, t0.Add(-55*time.Minute+time.Minute), fs.betweenFrom)
	require.Equal(t, t0.Add(time.Minute), fs.betweenTo)
}

// extremesPG serves the two live reads of a database's health.
type extremesPG struct {
	pgxQuerier
	rows  map[int64][2]float64
	err   error
	since time.Time
}

type extremesRows struct {
	pgx.Rows
	ids []int64
	m   map[int64][2]float64
	i   int
}

func (r *extremesRows) Next() bool { r.i++; return r.i <= len(r.ids) }
func (r *extremesRows) Close()     {}
func (r *extremesRows) Err() error { return nil }
func (r *extremesRows) Scan(d ...any) error {
	id := r.ids[r.i-1]
	*d[0].(*string) = "app"
	*d[1].(*int64) = id
	*d[2].(*float64) = r.m[id][0]
	*d[3].(*float64) = r.m[id][1]
	return nil
}

type sinceRow struct{ t time.Time }

func (r sinceRow) Scan(d ...any) error { *d[0].(*time.Time) = r.t; return nil }

func (f *extremesPG) QueryRow(context.Context, string, ...any) pgx.Row { return sinceRow{f.since} }
func (f *extremesPG) Query(_ context.Context, sql string, a ...any) (pgx.Rows, error) {
	if sql != extremesSQL {
		panic("unexpected query: " + sql)
	}
	if f.err != nil {
		return nil, f.err
	}
	var ids []int64
	for id := range f.rows {
		ids = append(ids, id)
	}
	return &extremesRows{ids: ids, m: f.rows}, nil
}

func TestService_BaseHealthCacheAndExtremes(t *testing.T) {
	fs := &fakeSvcStore{
		basePoints: []store.BasePoint{{Start: t0}},
		periodQ: []store.PeriodQuery{
			{Project: "app", QueryID: 1, Calls: 4, ExecMs: 82, BlksHit: 150, BlksRead: 50},
			{Project: "app", QueryID: 2, Calls: 3, ExecMs: 9},
		},
		between: 100,
	}
	pg := &extremesPG{rows: map[int64][2]float64{1: {900, 0.5}}, since: t0.Add(-time.Hour)}
	s := NewService(fs, pg)
	s.now = func() time.Time { return t0 }
	h, err := s.BaseHealth(context.Background(), "app", time.Hour, time.Minute)
	require.NoError(t, err)
	require.InDelta(t, 0.75, *h.Queries[0].CacheHit, 1e-9)
	require.Nil(t, h.Queries[1].CacheHit, "0 blocks: no rate")
	require.Equal(t, 900.0, *h.Queries[0].MaxMs)
	require.Equal(t, 0.5, *h.Queries[0].MinMs)
	require.Nil(t, h.Queries[1].MaxMs, "queryid absent")
	require.Nil(t, h.Queries[1].MinMs)
	require.True(t, h.StatsSince.Equal(t0.Add(-time.Hour)))

	// Failed read: no error, max and min empty, step logged.
	var buf bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&buf, nil))
	pg.err = errors.New("boom")
	h, err = s.BaseHealth(context.Background(), "app", time.Hour, time.Minute)
	require.NoError(t, err)
	require.Nil(t, h.Queries[0].MaxMs)
	require.Nil(t, h.Queries[0].MinMs)
	require.Contains(t, buf.String(), "query_extremes")
}
