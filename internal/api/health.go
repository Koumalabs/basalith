package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/store"
)

// healthRanges: the Health curve is finer than the server's
// (1 min over 1 h, 5 min over 24 h, 1 h over 7 d).
var healthRanges = map[string]rangeSpec{
	"1h":  {time.Hour, time.Minute},
	"24h": {24 * time.Hour, 5 * time.Minute},
	"7d":  {7 * 24 * time.Hour, time.Hour},
}

// causeOf: cause of an error for the log (timeout, cancellation, otherwise nothing);
// the SQLSTATE comes from sqlstate. Never the error text.
func causeOf(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "other"
}

// meanMs: average time of a window, nil without a call.
func meanMs(calls int64, execMs float64) *float64 {
	if calls <= 0 {
		return nil
	}
	m := execMs / float64(calls)
	return &m
}

type verdictBody struct {
	Level        string       `json:"level"`
	Slow         *status.Slow `json:"slow"`
	HistoryShort bool         `json:"historyShort"`
	Likely       string       `json:"likely"`
	MeanMs       *float64     `json:"meanMs"`
	Errors       int          `json:"errors"`
	SampledAt    *time.Time   `json:"sampledAt"`
	// LastSampleAt: without a sample of the database in 15 min, the server's last
	// sample if it is stale (collector stopped); nil otherwise.
	LastSampleAt *time.Time `json:"lastSampleAt"`
}

type seriesPointBody struct {
	Start         time.Time `json:"start"`
	MeanMs        *float64  `json:"meanMs"`
	QueriesPerSec *float64  `json:"queriesPerSec"`
	Connections   *float64  `json:"connections"`
	Partial       bool      `json:"partial"`
}

// queryBody: QueryID as a string (a bigint exceeds 2^53 in JavaScript).
type queryBody struct {
	QueryID  int64    `json:"queryId,string"`
	Database string   `json:"database,omitempty"`
	Query    string   `json:"query"`
	Calls    int64    `json:"calls"`
	MeanMs   float64  `json:"meanMs"`
	TotalMs  float64  `json:"totalMs"`
	Rows     int64    `json:"rows"`
	Share    *float64 `json:"share"`
	CacheHit *float64 `json:"cacheHit"`
	MaxMs    *float64 `json:"maxMs"`
	MinMs    *float64 `json:"minMs"`
}

type errorSummaryBody struct {
	Database string    `json:"database,omitempty"`
	Source   string    `json:"source"`
	SQLState string    `json:"sqlState"`
	Message  string    `json:"message"`
	Count    int       `json:"count"`
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`
	Hourly   []int     `json:"hourly"`
}

func queryBodies(qs []status.QueryShare, withDatabase bool) []queryBody {
	out := make([]queryBody, 0, len(qs))
	for _, q := range qs {
		b := queryBody{QueryID: q.QueryID, Query: q.Query, Calls: q.Calls, MeanMs: q.MeanMs,
			TotalMs: q.ExecMs, Rows: q.Rows, Share: q.Share,
			CacheHit: q.CacheHit, MaxMs: q.MaxMs, MinMs: q.MinMs}
		if withDatabase {
			b.Database = q.Project
		}
		out = append(out, b)
	}
	return out
}

func errorBodies(es []store.ErrorSummary, withDatabase bool) []errorSummaryBody {
	out := make([]errorSummaryBody, 0, len(es))
	for _, e := range es {
		b := errorSummaryBody{Source: e.Source, SQLState: e.SQLState, Message: e.Message, Count: e.Count,
			First: e.First, Last: e.Last, Hourly: append([]int{}, e.Hourly[:]...)}
		if withDatabase {
			b.Database = e.Database
		}
		out = append(out, b)
	}
	return out
}

func logErrorBodies(es []store.LogError) []logErrorBody {
	out := make([]logErrorBody, 0, len(es))
	for _, e := range es {
		out = append(out, logErrorBody{At: e.At, Source: e.Source, Severity: e.Severity, SQLState: e.SQLState,
			Database: e.Database, User: e.User, Message: e.Message})
	}
	return out
}

// knownProject: does the project exist? Otherwise the error response is written.
func (s *server) knownProject(w http.ResponseWriter, r *http.Request, name string) (engine.ProjectInfo, bool) {
	list, err := s.d.Projects.List(r.Context())
	if err != nil {
		s.writeEngineError(w, r, err, name)
		return engine.ProjectInfo{}, false
	}
	for _, p := range list {
		if p.Name == name {
			return p, true
		}
	}
	s.writeEngineError(w, r, engine.ErrProjectNotFound, name)
	return engine.ProjectInfo{}, false
}

// getBaseHealth: verdict, causes, curves, queries and errors of a database.
func (s *server) getBaseHealth(w http.ResponseWriter, r *http.Request) {
	name, ok := s.pathName(w, r)
	if !ok {
		return
	}
	spec, ok := parseRange(w, r, "1h", healthRanges)
	if !ok {
		return
	}
	info, ok := s.knownProject(w, r, name)
	if !ok {
		return
	}
	srv, err := s.d.Server.Server(r.Context())
	if err != nil {
		writeInternal(w, r, s.log, "server", err)
		return
	}
	j := s.judge(r.Context(), []engine.ProjectInfo{info}, srv.MaxConnections)[name]
	h, err := s.d.Status.BaseHealth(r.Context(), name, spec.span, spec.bucket)
	if err != nil {
		s.statusFail(w, r, "base_health", err)
		return
	}
	series := make([]seriesPointBody, 0, len(h.Series))
	for _, p := range h.Series {
		series = append(series, seriesPointBody{Start: p.Start, MeanMs: meanMs(p.Calls, p.ExecMs),
			QueriesPerSec: p.QueriesPerSec, Connections: p.Connections, Partial: p.Partial})
	}
	// Without a recent sample of the database, the server's last sample is
	// its own, if it was sampled at least once (first sample or
	// baseline); otherwise it has no last sample.
	var lastSample *time.Time
	if j.signals.SampledAt == nil && (j.firstSeen != nil || j.signals.HaveBaseline) {
		lastSample = j.server.StaleSince
	}
	causes := j.verdict.Causes
	if causes == nil {
		causes = []status.Cause{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"verdict": verdictBody{
			Level: string(j.verdict.Level), Slow: j.verdict.Slow, HistoryShort: j.verdict.HistoryShort,
			Likely: j.verdict.Likely, MeanMs: meanMs(j.signals.Window.Calls, j.signals.Window.ExecMs),
			Errors: j.signals.Errors, SampledAt: j.signals.SampledAt, LastSampleAt: lastSample,
		},
		"causes": causes, "connections": info.Connections, "maxConnections": srv.MaxConnections,
		"bucketSeconds": int(spec.bucket / time.Second), "series": series,
		"queries": map[string]any{"items": queryBodies(h.Queries, false), "others": h.Others, "partial": h.Partial,
			"statsSince": h.StatsSince},
		"errors": errorBodies(h.Errors, false),
		// 24 hours ending at the current hour, whatever the
		// period; null if not read (the console shows no curve).
		"errorsHourly": h.ErrorsHourly,
		"recent":       logErrorBodies(h.Recent),
	})
}

// getBaseNow: running queries and locks of a database, right now.
func (s *server) getBaseNow(w http.ResponseWriter, r *http.Request) {
	name, ok := s.pathName(w, r)
	if !ok {
		return
	}
	n, found, err := s.d.Status.Now(r.Context(), name)
	if err != nil {
		s.statusFail(w, r, "now", err)
		return
	}
	if !found {
		s.writeEngineError(w, r, engine.ErrProjectNotFound, name)
		return
	}
	if n.Running == nil {
		n.Running = []status.Session{}
	}
	if n.Blocked == nil {
		n.Blocked = []status.BlockedPair{}
	}
	writeJSON(w, http.StatusOK, n)
}

// getPeriod: queries and errors of the whole server over the period.
func (s *server) getPeriod(w http.ResponseWriter, r *http.Request) {
	spec, ok := parseRange(w, r, "1h", statusRanges)
	if !ok {
		return
	}
	qs, errs, err := s.d.Status.Period(r.Context(), spec.span)
	if err != nil {
		s.statusFail(w, r, "period", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"queries": map[string]any{"items": queryBodies(qs, true)},
		"errors":  errorBodies(errs, true),
	})
}

type baseRowBody struct {
	Name           string       `json:"name"`
	Level          string       `json:"level"`
	Slow           *status.Slow `json:"slow"`
	Reason         string       `json:"reason"`
	MeanMs         *float64     `json:"meanMs"`
	Connections    int          `json:"connections"`
	MaxConnections int          `json:"maxConnections"`
}

var levelRank = map[status.Level]int{status.LevelOK: 0, status.LevelAttention: 1, status.LevelAlert: 2}

// rankedBases: the judged databases, the most worrying first. An unreadable list or
// server leaves the list empty: /status still answers.
func (s *server) rankedBases(ctx context.Context) []baseRowBody {
	out := []baseRowBody{}
	infos, err := s.d.Projects.List(ctx)
	if err != nil {
		s.log.Warn("databases unreadable", append([]any{"step", "list_projects", "cause", causeOf(err)}, sqlstate(err)...)...)
		return out
	}
	srv, err := s.d.Server.Server(ctx)
	if err != nil {
		s.log.Warn("server unreadable", append([]any{"step", "server", "cause", causeOf(err)}, sqlstate(err)...)...)
		return out
	}
	j := s.judge(ctx, infos, srv.MaxConnections)
	for _, p := range infos {
		x := j[p.Name]
		out = append(out, baseRowBody{Name: p.Name, Level: string(x.verdict.Level), Slow: x.verdict.Slow,
			Reason: x.verdict.Reason, MeanMs: meanMs(x.signals.Window.Calls, x.signals.Window.ExecMs),
			Connections: p.Connections, MaxConnections: srv.MaxConnections})
	}
	sort.SliceStable(out, func(i, k int) bool {
		if ri, rk := levelRank[status.Level(out[i].Level)], levelRank[status.Level(out[k].Level)]; ri != rk {
			return ri > rk
		}
		return out[i].Name < out[k].Name
	})
	return out
}
