package status

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/basalith/basalith/internal/store"
)

// ServiceStore: store reads that the service needs.
type ServiceStore interface {
	Series(ctx context.Context, since time.Time, bucket time.Duration) ([]store.Bucket, error)
	ProjectSeries(ctx context.Context, since time.Time, bucket time.Duration, project string) (map[string][]store.ProjectPoint, error)
	LatestSample(ctx context.Context) (store.Sample, bool, error)
	RecentErrors(ctx context.Context, source string, limit int, database string) ([]store.LogError, error)
	ProjectsFirstSeen(ctx context.Context, projects []string) (map[string]time.Time, error)
	ErrorCountsByDatabase(ctx context.Context, source string, since time.Time) (map[string]int, error)
	ErrorGroups(ctx context.Context, since time.Time, source string, limit int, database string) ([]store.ErrorGroup, error)
	BaseWindows(ctx context.Context, since time.Time) (map[string]store.BaseWindow, error)
	BaseBaselines(ctx context.Context, since, until time.Time, minCalls int64) (map[string]store.Baseline, error)
	BaseMinutes(ctx context.Context, project string, since time.Time) ([]store.BaseTime, error)
	BaseSeries(ctx context.Context, project string, since time.Time, bucket time.Duration) ([]store.BasePoint, error)
	PeriodQueries(ctx context.Context, project string, since time.Time, limit int) ([]store.PeriodQuery, error)
	ErrorSummaries(ctx context.Context, database string, since, now time.Time, limit int) ([]store.ErrorSummary, error)
	ErrorsHourly(ctx context.Context, database string, now time.Time) ([24]int, error)
	TopErrorMessages(ctx context.Context, source string, since time.Time, databases []string) (map[string]string, error)
	BaseTimeBetween(ctx context.Context, project string, from, to time.Time) (float64, error)
}

// signalsTTL: lifetime of the in-memory database signals (BaseSignals) and
// of the last sample read by Overview (serverSignals).
const signalsTTL = 15 * time.Second

// Service answers the /api/v1/status routes: read-only.
type Service struct {
	store ServiceStore
	pg    pgxQuerier // base basalith, superuser
	now   func() time.Time
	log   *slog.Logger // nil: slog.Default()

	// Cache of the present moment, shared by all callers (see Now).
	nowMu     sync.Mutex
	nowAt     time.Time
	nowBy     map[string]Now
	nowFlight *nowFlight

	// Baseline of the databases cached for baselineTTL (see BaseSignals). baseMu
	// is held during the read: only one read at a time.
	baseMu    sync.Mutex
	baseAt    time.Time
	baselines map[string]store.Baseline

	// Database signals cached for signalsTTL, by sorted list of names (see
	// BaseSignals). sigMu is held during the read.
	sigMu  sync.Mutex
	sigAt  time.Time
	sigKey string
	sigBy  map[string]BaseSignals
	sigSrv ServerSignals

	// Last sample and last 15 minutes read by Overview, reused by
	// serverSignals during signalsTTL: /status reads both.
	srvMu     sync.Mutex
	srvAt     time.Time
	srvLast   store.Sample
	srvOK     bool
	srvRecent []store.Bucket
}

// fresh: at is recent (less than signalsTTL before now, not in the future).
func fresh(at, now time.Time) bool {
	return !at.IsZero() && !now.Before(at) && now.Sub(at) < signalsTTL
}

// NewService: pg is the pool of the basalith database.
func NewService(st ServiceStore, pg pgxQuerier) *Service {
	return &Service{store: st, pg: pg, now: time.Now}
}

// Ingest: what reading the logs and pg_stat_statements could not
// capture. The numbers cover the displayed period; LagSeconds is the age
// of the oldest unread line at the last sample.
type Ingest struct {
	LostBytes         int64 `json:"lostBytes"`
	SkippedLines      int   `json:"skippedLines"`
	LagSeconds        int   `json:"lagSeconds"`
	StatementsEvicted int64 `json:"statementsEvicted"`
}

// Overview returns the verdict, the series of the last rng hours in slices of
// bucket, the size of the log folder at the last sample, and what could not
// be captured.
func (s *Service) Overview(ctx context.Context, rng, bucket time.Duration) (Verdict, []store.Bucket, int64, Ingest, error) {
	now := s.now()
	last, ok, err := s.store.LatestSample(ctx)
	if err != nil {
		return Verdict{}, nil, 0, Ingest{}, err
	}
	var recent, series []store.Bucket
	if rng == time.Hour && bucket == time.Minute {
		// The 1 h series in 1-minute slices already contains the last 15 minutes.
		if series, err = s.store.Series(ctx, now.Add(-rng), bucket); err != nil {
			return Verdict{}, nil, 0, Ingest{}, err
		}
		cut := now.Add(-15 * time.Minute)
		for _, b := range series {
			if !b.Start.Before(cut.Truncate(time.Minute)) {
				recent = append(recent, b)
			}
		}
	} else {
		if recent, err = s.store.Series(ctx, now.Add(-15*time.Minute), time.Minute); err != nil {
			return Verdict{}, nil, 0, Ingest{}, err
		}
		if series, err = s.store.Series(ctx, now.Add(-rng), bucket); err != nil {
			return Verdict{}, nil, 0, Ingest{}, err
		}
	}
	// A slice only has a rate if the 15 min ending with it
	// count minRateTotal queries, the verdict rule: the page shows
	// the number of errors otherwise (recent keeps its copies).
	for i := range series {
		if t := series[i].WindowTotal; t == nil || *t < minRateTotal {
			series[i].ErrorRate = nil
		}
	}
	s.srvMu.Lock()
	s.srvAt, s.srvLast, s.srvOK, s.srvRecent = now, last, ok, append([]store.Bucket{}, recent...)
	s.srvMu.Unlock()
	var ing Ingest
	for _, b := range series {
		ing.LostBytes += b.LostBytes
		ing.SkippedLines += b.SkippedLines
		ing.StatementsEvicted += b.StatementsEvicted
	}
	if !ok {
		return Judge(now, nil, recent), series, 0, ing, nil
	}
	ing.LagSeconds = last.LagSeconds
	return Judge(now, &last, recent), series, last.LogBytes, ing, nil
}

// SlowQueries: see SlowQueries.
func (s *Service) SlowQueries(ctx context.Context, order string, limit int, database string) ([]SlowQuery, error) {
	return SlowQueries(ctx, s.pg, order, limit, database)
}

// Errors returns the recent errors and the groups of the last 24 hours
// (source "": all; database "": all databases).
func (s *Service) Errors(ctx context.Context, source string, limit int, database string) ([]store.LogError, []store.ErrorGroup, error) {
	recent, err := s.store.RecentErrors(ctx, source, limit, database)
	if err != nil {
		return nil, nil, err
	}
	groups, err := s.store.ErrorGroups(ctx, s.now().Add(-24*time.Hour), source, 50, database)
	if err != nil {
		return nil, nil, err
	}
	return recent, groups, nil
}

// Projects: series per project (calls/s of non-superuser roles, connections,
// size), aligned on the Overview slices. empty project: all.
func (s *Service) Projects(ctx context.Context, rng, bucket time.Duration, project string) (map[string][]store.ProjectPoint, error) {
	return s.store.ProjectSeries(ctx, s.now().Add(-rng), bucket, project)
}

// FirstSeen: first known sample of each of the named projects (absent if it
// has no sample).
func (s *Service) FirstSeen(ctx context.Context, projects []string) (map[string]time.Time, error) {
	return s.store.ProjectsFirstSeen(ctx, projects)
}

// ErrorCounts: number of source errors per database since since (errors
// without a database are ignored).
func (s *Service) ErrorCounts(ctx context.Context, source string, since time.Time) (map[string]int, error) {
	return s.store.ErrorCountsByDatabase(ctx, source, since)
}

// baselinesAt returns the baseline of the databases, read at most once per
// baselineTTL: 7 days up to the start of the judged window.
func (s *Service) baselinesAt(ctx context.Context, now time.Time) (map[string]store.Baseline, error) {
	s.baseMu.Lock()
	defer s.baseMu.Unlock()
	if s.baselines != nil && !now.Before(s.baseAt) && now.Sub(s.baseAt) < baselineTTL {
		return s.baselines, nil
	}
	b, err := s.store.BaseBaselines(ctx, now.Add(-baselineSpan), now.Add(-speedWindow), minWindowCalls)
	if err != nil {
		return nil, err
	}
	if b == nil {
		b = map[string]store.Baseline{} // nil: no cache
	}
	s.baselines, s.baseAt = b, now
	return b, nil
}

// serverReads: the last sample and the 1-minute slices of the last 15
// minutes, reused from Overview if it read them less than signalsTTL ago.
func (s *Service) serverReads(ctx context.Context, now time.Time) (store.Sample, bool, []store.Bucket, error) {
	s.srvMu.Lock()
	if fresh(s.srvAt, now) {
		last, ok, recent := s.srvLast, s.srvOK, s.srvRecent
		s.srvMu.Unlock()
		return last, ok, recent, nil
	}
	s.srvMu.Unlock()
	last, ok, err := s.store.LatestSample(ctx)
	if err != nil || !ok || now.Sub(last.At) > staleAfter {
		return last, ok, nil, err
	}
	recent, err := s.store.Series(ctx, now.Add(-15*time.Minute), time.Minute)
	if err != nil {
		return last, ok, nil, err
	}
	return last, ok, recent, nil
}

// serverSignals: cpu, memory and disk reasons of the server verdict, load
// and clients waiting at the pooler. Stale sample: only the stale reason
// (attention: the database is not at fault), with the date of the sample; no
// sample: NoSample.
func (s *Service) serverSignals(ctx context.Context, now time.Time) (ServerSignals, error) {
	out := ServerSignals{Reasons: []Reason{}}
	last, ok, recent, err := s.serverReads(ctx, now)
	if err != nil {
		return out, err
	}
	if !ok {
		out.NoSample = true
		return out, nil
	}
	if age := now.Sub(last.At); age > staleAfter {
		at := last.At
		out.StaleSince = &at
		out.Reasons = append(out.Reasons, Reason{Code: "stale", Level: LevelAttention,
			Message: fmt.Sprintf("Measurement stopped %s ago.", staleFor(age))})
		return out, nil
	}
	for _, r := range Judge(now, &last, recent).Reasons {
		switch r.Code {
		case "cpu", "memory", "disk":
			out.Reasons = append(out.Reasons, r)
		}
	}
	// CPU: average over 15 min, like the server verdict.
	var sum float64
	var n int
	for _, b := range recent {
		if b.CPUPercent != nil {
			sum += *b.CPUPercent
			n++
		}
	}
	if n > 0 {
		avg := sum / float64(n)
		out.Load.CPU = &avg
	}
	out.Load.Mem, out.Load.Disk = last.MemPercent, last.DiskPercent
	out.PoolerWaiting = last.PoolerWaiting
	return out, nil
}

// BaseSignals reads the signals of each of the named databases and the
// server's part. The result is kept signalsTTL for the same list of names (the
// project list, /status and the Health page ask for it at the same time),
// unless a read failed; each call gets a copy.
func (s *Service) BaseSignals(ctx context.Context, names []string) (map[string]BaseSignals, ServerSignals, error) {
	key := slices.Clone(names)
	slices.Sort(key)
	k := strings.Join(key, "\x00")
	s.sigMu.Lock()
	defer s.sigMu.Unlock()
	now := s.now()
	if s.sigBy != nil && s.sigKey == k && fresh(s.sigAt, now) {
		by, srv := cloneSignals(s.sigBy, s.sigSrv)
		return by, srv, nil
	}
	by, srv, clean, err := s.readSignals(ctx, names, now)
	if err != nil {
		return nil, ServerSignals{}, err
	}
	if clean {
		s.sigAt, s.sigKey = now, k
		s.sigBy, s.sigSrv = cloneSignals(by, srv)
	} else {
		s.sigBy = nil
	}
	return by, srv, nil
}

// cloneSignals copies the signals and their pointers: the cache shares
// nothing with the callers.
func cloneSignals(by map[string]BaseSignals, srv ServerSignals) (map[string]BaseSignals, ServerSignals) {
	out := make(map[string]BaseSignals, len(by))
	for n, sig := range by {
		sig.Since, sig.TopShare, sig.SampledAt = clonePtr(sig.Since), clonePtr(sig.TopShare), clonePtr(sig.SampledAt)
		out[n] = sig
	}
	srv.Reasons = append([]Reason{}, srv.Reasons...)
	srv.Load = ServerLoad{CPU: clonePtr(srv.Load.CPU), Mem: clonePtr(srv.Load.Mem), Disk: clonePtr(srv.Load.Disk)}
	srv.StaleSince = clonePtr(srv.StaleSince)
	return out, srv
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// readSignals: the read behind BaseSignals. The baseline is cached
// baselineTTL; the minutes of the last 24 hours and the queries of the
// period are only read for databases whose 15-minute window is slow;
// the present moment is read once for all databases. A failed read
// is logged (step code and SQLSTATE) and only removes the
// rules that depend on it; clean is false. The error is only returned if
// no read succeeded.
func (s *Service) readSignals(ctx context.Context, names []string, now time.Time) (map[string]BaseSignals, ServerSignals, bool, error) {
	var firstErr error
	failed, noted := 0, 0
	note := func(step string, err error) {
		s.readFail(step, err)
		noted++
	}
	fail := func(step string, err error) {
		note(step, err)
		if firstErr == nil {
			firstErr = err
		}
		failed++
	}
	speedKnown := true
	windows, err := s.store.BaseWindows(ctx, now.Add(-speedWindow))
	if err != nil {
		fail("base_windows", err)
		speedKnown = false
	}
	baselines, err := s.baselinesAt(ctx, now)
	if err != nil {
		fail("base_baselines", err)
		speedKnown = false
	}
	srv, err := s.serverSignals(ctx, now)
	if err != nil {
		fail("server_signals", err)
		srv = ServerSignals{Reasons: []Reason{}, Unknown: true}
	}
	errorsKnown := true
	errCounts, err := s.store.ErrorCountsByDatabase(ctx, "postgres", now.Add(-time.Hour))
	if err != nil {
		fail("error_counts", err)
		errorsKnown = false
	}
	if failed == 4 {
		return nil, ServerSignals{}, false, firstErr
	}
	topErr := map[string]string{}
	if errorsKnown {
		if topErr, err = s.topErrors(ctx, names, errCounts, now); err != nil {
			note("top_errors", err)
			topErr = map[string]string{}
		}
	}
	nowBy, nowOK := s.nowOnce(ctx, note)

	out := make(map[string]BaseSignals, len(names))
	for _, name := range names {
		sig := BaseSignals{Window: windows[name], Errors: errCounts[name], TopError: topErr[name],
			SpeedUnknown: !speedKnown, ErrorsUnknown: !errorsKnown}
		if speedKnown {
			sig.Baseline, sig.HaveBaseline = baselines[name]
		}
		if !sig.Window.Last.IsZero() {
			last := sig.Window.Last
			sig.SampledAt = &last
		}
		if speedKnown && judgedSpeed(sig, now) {
			if l, _ := slowLevel(sig.Window, sig.Baseline.MedianMs); l != LevelOK {
				s.slowdown(ctx, name, now, &sig, note)
			}
		}
		if n, found := nowBy[name]; nowOK && found {
			locks(n, &sig)
		}
		out[name] = sig
	}
	return out, srv, noted == 0, nil
}

// readFail logs a failed read: step code and cause
// (SQLSTATE, timeout), never the error text.
func (s *Service) readFail(step string, err error) {
	log := s.log
	if log == nil {
		log = slog.Default()
	}
	log.Warn("database state: read failed", "step", step, "cause", cause(err))
}

// nowOnce reads the present moment of all databases, once: a failed
// read is not redone for each database.
func (s *Service) nowOnce(ctx context.Context, note func(string, error)) (map[string]Now, bool) {
	if s.pg == nil {
		return nil, false
	}
	by, err := s.nowAll(ctx)
	if err != nil {
		note("now", err)
		return nil, false
	}
	return by, true
}

// topErrors: most frequent Postgres error message of the past hour,
// for the named databases that have any: one row per database. Errors per
// hour are read from the start of the hour one hour ago.
func (s *Service) topErrors(ctx context.Context, names []string, counts map[string]int, now time.Time) (map[string]string, error) {
	var with []string
	for _, n := range names {
		if counts[n] > 0 {
			with = append(with, n)
		}
	}
	if len(with) == 0 {
		return map[string]string{}, nil
	}
	return s.store.TopErrorMessages(ctx, "postgres", now.Add(-time.Hour), with)
}

// closedTranches: closed slices that PeriodQueries(since) reads, [from, to):
// from the first slice that starts at or after since up to the
// open slice (the one of now), excluded.
func closedBuckets(since, now time.Time) (from, to time.Time) {
	from = bucketOf(since)
	if from.Before(since) {
		from = from.Add(bucketLen)
	}
	return from, bucketOf(now)
}

// minuteIn: the minute sampled at at (it covers [at − 1 min, at)) is in
// the slices [from, to).
func minuteIn(at, from, to time.Time) bool {
	start := at.Add(-time.Minute)
	return !start.Before(from) && start.Before(to)
}

// slowdown completes the signals of a slow database: start of the
// slowdown and heaviest query since the slice where it starts,
// with its share of the database's time over those slices. A failed read
// leaves these signals empty.
func (s *Service) slowdown(ctx context.Context, name string, now time.Time, sig *BaseSignals, note func(string, error)) {
	minutes, err := s.store.BaseMinutes(ctx, name, now.Add(-24*time.Hour))
	if err != nil {
		note("base_minutes", err)
		return
	}
	from := now.Add(-speedWindow)
	if since, ok := Slowdown(minutes, sig.Baseline.MedianMs); ok {
		sig.Since = &since
		from = since
	}
	// Queries are kept per closed slice: the denominator only counts
	// the minutes of those slices, from the one where from starts.
	from = bucketOf(from)
	top, err := s.store.PeriodQueries(ctx, name, from, 1)
	if err != nil {
		note("period_queries", err)
		return
	}
	if len(top) == 0 {
		return
	}
	first, end := closedBuckets(from, now)
	var total float64
	for _, m := range minutes {
		if minuteIn(m.At, first, end) {
			total += m.ExecMs
		}
	}
	sig.TopQuery, sig.TopQueryID = top[0].Query, top[0].QueryID
	if total > 0 {
		share := math.Min(top[0].ExecMs/total, 1)
		sig.TopShare = &share
	}
}

// locks reports the present-moment locks of a database in its signals.
func locks(n Now, sig *BaseSignals) {
	sig.LocksKnown = true
	// A waiting query has one pair per blocker: we count the waits.
	seen := map[int32]bool{}
	for _, p := range n.Blocked {
		if seen[p.Waiting.Pid] {
			continue
		}
		seen[p.Waiting.Pid] = true
		sig.Blocked++
		if p.WaitSeconds > lockAttentionAfter.Seconds() {
			sig.BlockedOver10s++
		}
		sig.OldestBlockedSeconds = math.Max(sig.OldestBlockedSeconds, p.WaitSeconds)
	}
}

// QueryShare: a query of the period and its share of its database's time.
type QueryShare struct {
	store.PeriodQuery
	MeanMs float64
	Share  *float64 // ÷ total time of its database over the period; nil if 0
	// CacheHit: blocks found in cache ÷ blocks read, over the period; nil without blocks.
	CacheHit *float64
	// MaxMs, MinMs: extremes since statsSince, read live (a database's
	// health only); nil if not read or query absent from pg_stat_statements.
	MaxMs, MinMs *float64
}

// Health: the health of a database over a period.
type Health struct {
	Series  []store.BasePoint
	Queries []QueryShare
	Others  *float64 // 1 − Σ shares, nil if the total time is zero
	Partial bool     // at least one slice is a partial measurement
	Errors  []store.ErrorSummary
	// ErrorsHourly: total of the database's errors per hour over the 24
	// hours ending at now, whatever the period; nil if not read.
	ErrorsHourly *[24]int
	Recent       []store.LogError // last 100 of the database
	// StatsSince: start of the pg_stat_statements counters (max and min
	// apply from then); nil if not read.
	StatsSince *time.Time
}

// extremesTimeout bounds the live read of max and min.
const extremesTimeout = 2 * time.Second

const (
	extremesSQL = `SELECT d.datname::text, s.queryid, max(s.max_exec_time), min(s.min_exec_time)
		FROM pg_stat_statements(showtext := false) s
		JOIN pg_database d ON d.oid = s.dbid JOIN pg_roles r ON r.oid = s.userid
		WHERE s.queryid = ANY($1) AND d.datname = $2 AND NOT r.rolsuper GROUP BY 1, 2`
	statsSinceSQL = `SELECT coalesce(stats_reset, pg_postmaster_start_time()) FROM pg_stat_statements_info`
)

// liveExtremes sets max and min of the displayed queries and returns the start of the
// counters. A failed read is logged and leaves the fields empty.
func (s *Service) liveExtremes(ctx context.Context, name string, qs []QueryShare) *time.Time {
	if s.pg == nil || len(qs) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, extremesTimeout)
	defer cancel()
	var since *time.Time
	var t time.Time
	if err := s.pg.QueryRow(ctx, statsSinceSQL).Scan(&t); err != nil {
		s.readFail("stats_since", err)
	} else {
		since = &t
	}
	ids := make([]int64, len(qs))
	for i, q := range qs {
		ids[i] = q.QueryID
	}
	rows, err := s.pg.Query(ctx, extremesSQL, ids, name)
	if err != nil {
		s.readFail("query_extremes", err)
		return since
	}
	defer rows.Close()
	type ext struct{ max, min float64 }
	got := map[int64]ext{}
	for rows.Next() {
		var db string
		var id int64
		var e ext
		if err := rows.Scan(&db, &id, &e.max, &e.min); err != nil {
			s.readFail("query_extremes", err)
			return since
		}
		got[id] = e
	}
	if err := rows.Err(); err != nil {
		s.readFail("query_extremes", err)
		return since
	}
	for i := range qs {
		if e, ok := got[qs[i].QueryID]; ok {
			mx, mn := e.max, e.min
			qs[i].MaxMs, qs[i].MinMs = &mx, &mn
		}
	}
	return since
}

// shares: shares of their database's time, total per database.
func shares(qs []store.PeriodQuery, total func(project string) float64) []QueryShare {
	out := make([]QueryShare, 0, len(qs))
	for _, q := range qs {
		x := QueryShare{PeriodQuery: q}
		if q.Calls > 0 {
			x.MeanMs = q.ExecMs / float64(q.Calls)
		}
		if n := q.BlksHit + q.BlksRead; n > 0 {
			hit := float64(q.BlksHit) / float64(n)
			x.CacheHit = &hit
		}
		if t := total(q.Project); t > 0 {
			share := math.Min(q.ExecMs/t, 1)
			x.Share = &share
		}
		out = append(out, x)
	}
	return out
}

// BaseHealth: curve of the database in slices of bucket over the last rng
// hours, most expensive queries with their share of the time, grouped
// errors and the last 100.
func (s *Service) BaseHealth(ctx context.Context, name string, rng, bucket time.Duration) (Health, error) {
	now := s.now()
	since := now.Add(-rng)
	series, err := s.store.BaseSeries(ctx, name, since, bucket)
	if err != nil {
		return Health{}, err
	}
	h := Health{Series: append([]store.BasePoint{}, series...)}
	for _, p := range series {
		h.Partial = h.Partial || p.Partial
	}
	qs, err := s.store.PeriodQueries(ctx, name, since, topPerBucket)
	if err != nil {
		return Health{}, err
	}
	// Denominator: the time of the closed slices that the queries cover
	// (a minute sampled at At covers [At − 1 min, At)).
	from, to := closedBuckets(since, now)
	total, err := s.store.BaseTimeBetween(ctx, name, from.Add(time.Minute), to.Add(time.Minute))
	if err != nil {
		return Health{}, err
	}
	h.Queries = shares(qs, func(string) float64 { return total })
	h.StatsSince = s.liveExtremes(ctx, name, h.Queries)
	if total > 0 {
		others := 1.0
		for _, q := range h.Queries {
			if q.Share != nil {
				others -= *q.Share
			}
		}
		others = math.Max(others, 0)
		h.Others = &others
	}
	errs, err := s.store.ErrorSummaries(ctx, name, since, now, 50)
	if err != nil {
		return Health{}, err
	}
	h.Errors = append([]store.ErrorSummary{}, errs...)
	if hourly, err := s.store.ErrorsHourly(ctx, name, now); err != nil {
		s.readFail("errors_hourly", err)
	} else {
		h.ErrorsHourly = &hourly
	}
	recent, err := s.store.RecentErrors(ctx, "", 100, name)
	if err != nil {
		return Health{}, err
	}
	h.Recent = append([]store.LogError{}, recent...)
	return h, nil
}

// Period: the 20 most expensive queries and the 50 error groups of
// the whole server over the last rng hours, each with its database.
func (s *Service) Period(ctx context.Context, rng time.Duration) ([]QueryShare, []store.ErrorSummary, error) {
	now := s.now()
	since := now.Add(-rng)
	qs, err := s.store.PeriodQueries(ctx, "", since, topPerBucket)
	if err != nil {
		return nil, nil, err
	}
	totals := map[string]store.BaseWindow{}
	if len(qs) > 0 {
		if totals, err = s.store.BaseWindows(ctx, since); err != nil {
			return nil, nil, err
		}
	}
	errs, err := s.store.ErrorSummaries(ctx, "", since, now, 50)
	if err != nil {
		return nil, nil, err
	}
	return shares(qs, func(p string) float64 { return totals[p].ExecMs }), append([]store.ErrorSummary{}, errs...), nil
}
