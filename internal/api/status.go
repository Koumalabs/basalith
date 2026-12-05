package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/store"
)

// StatusService: reads of the server state (internal/status).
type StatusService interface {
	Overview(ctx context.Context, rng, bucket time.Duration) (status.Verdict, []store.Bucket, int64, status.Ingest, error)
	SlowQueries(ctx context.Context, order string, limit int, database string) ([]status.SlowQuery, error)
	Errors(ctx context.Context, source string, limit int, database string) ([]store.LogError, []store.ErrorGroup, error)
	Projects(ctx context.Context, rng, bucket time.Duration, project string) (map[string][]store.ProjectPoint, error)
	FirstSeen(ctx context.Context, projects []string) (map[string]time.Time, error)
	BaseSignals(ctx context.Context, names []string) (map[string]status.BaseSignals, status.ServerSignals, error)
	BaseHealth(ctx context.Context, name string, rng, bucket time.Duration) (status.Health, error)
	Now(ctx context.Context, database string) (status.Now, bool, error)
	Period(ctx context.Context, rng time.Duration) ([]status.QueryShare, []store.ErrorSummary, error)
}

var _ StatusService = (*status.Service)(nil)

const (
	msgBadRange  = "Unknown period: choose 1h, 24h or 7d."
	msgBadLimit  = "Invalid limit: give a whole number in the allowed range."
	msgBadOrder  = "Unknown sort: choose mean or total."
	msgBadSource = "Unknown source: choose postgres or pooler, or leave it out."
)

// rangeSpec: displayed duration and size of the slices.
type rangeSpec struct{ span, bucket time.Duration }

var statusRanges = map[string]rangeSpec{
	"1h":  {time.Hour, time.Minute},
	"24h": {24 * time.Hour, 10 * time.Minute},
	"7d":  {7 * 24 * time.Hour, time.Hour},
}

type bucketBody struct {
	Start              time.Time `json:"start"`
	CPUPercent         *float64  `json:"cpuPercent"`
	MemPercent         *float64  `json:"memPercent"`
	DiskPercent        *float64  `json:"diskPercent"`
	Connections        *int      `json:"connections"`
	MaxConnections     *int      `json:"maxConnections"`
	QueriesPerSec      *float64  `json:"queriesPerSec"`
	TransactionsPerSec *float64  `json:"transactionsPerSec"`
	PgErrors           int       `json:"pgErrors"`
	PoolerErrors       int       `json:"poolerErrors"`
	ErrorRate          *float64  `json:"errorRate"`
	PoolerWaiting      *int      `json:"poolerWaiting"`
}

type logErrorBody struct {
	At       time.Time `json:"at"`
	Source   string    `json:"source"`
	Severity string    `json:"severity"`
	SQLState string    `json:"sqlState"`
	Database string    `json:"database"`
	User     string    `json:"user"`
	Message  string    `json:"message"`
}

type errorGroupBody struct {
	Source   string    `json:"source"`
	SQLState string    `json:"sqlState"`
	Message  string    `json:"message"`
	Count    int       `json:"count"`
	Last     time.Time `json:"last"`
}

// statusFail answers a read failure. Client gone or timeout exceeded: nothing
// is logged as an internal error. Otherwise only a step code
// and the SQLSTATE are logged, never the error text.
func (s *server) statusFail(w http.ResponseWriter, r *http.Request, step string, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		writeError(w, statusClientClosed, codeBadRequest, msgClientClosed)
		return
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, codeTimeout, "The read took too long: try again in a moment.")
		return
	}
	attrs := append([]any{"method", r.Method, "path", r.URL.Path, "step", step}, sqlstate(err)...)
	s.log.Error("internal error", attrs...)
	writeError(w, http.StatusInternalServerError, codeInternal, msgInternal)
}

func (s *server) registerStatus(mux *http.ServeMux) {
	if s.d.Status == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/status", s.getStatus)
	mux.HandleFunc("GET /api/v1/status/slow-queries", s.getSlowQueries)
	mux.HandleFunc("GET /api/v1/status/errors", s.getStatusErrors)
	mux.HandleFunc("GET /api/v1/status/projects", s.getStatusProjects)
	mux.HandleFunc("GET /api/v1/status/bases/{name}", s.getBaseHealth)
	mux.HandleFunc("GET /api/v1/status/bases/{name}/now", s.getBaseNow)
	mux.HandleFunc("GET /api/v1/status/period", s.getPeriod)
}

// projectRanges: the per-project grid is coarser (at most one slice per hour over 24 h).
var projectRanges = map[string]rangeSpec{
	"1h":  {time.Hour, time.Minute},
	"24h": {24 * time.Hour, time.Hour},
	"7d":  {7 * 24 * time.Hour, time.Hour},
}

func parseRange(w http.ResponseWriter, r *http.Request, def string, ranges map[string]rangeSpec) (rangeSpec, bool) {
	v := r.URL.Query().Get("range")
	if v == "" {
		v = def
	}
	spec, ok := ranges[v]
	if !ok {
		writeError(w, http.StatusBadRequest, codeBadRequest, msgBadRange)
	}
	return spec, ok
}

// parseLimit reads ?limit= (def if absent); outside [1, max], answers 400.
func parseLimit(w http.ResponseWriter, r *http.Request, def, max int) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > max {
		writeError(w, http.StatusBadRequest, codeBadRequest, msgBadLimit)
		return 0, false
	}
	return n, true
}

func (s *server) getStatus(w http.ResponseWriter, r *http.Request) {
	spec, ok := parseRange(w, r, "1h", statusRanges)
	if !ok {
		return
	}
	verdict, series, logBytes, ingest, err := s.d.Status.Overview(r.Context(), spec.span, spec.bucket)
	if err != nil {
		s.statusFail(w, r, "overview", err)
		return
	}
	if verdict.Reasons == nil {
		verdict.Reasons = []status.Reason{}
	}
	out := make([]bucketBody, 0, len(series))
	for _, b := range series {
		out = append(out, bucketBody{
			Start: b.Start, CPUPercent: b.CPUPercent, MemPercent: b.MemPercent, DiskPercent: b.DiskPercent,
			Connections: b.Connections, MaxConnections: b.MaxConnections, QueriesPerSec: b.QueriesPerSec,
			TransactionsPerSec: b.TransactionsPerSec, PgErrors: b.PgErrors, PoolerErrors: b.PoolerErrors,
			ErrorRate: b.ErrorRate, PoolerWaiting: b.PoolerWaiting,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"verdict": verdict, "bucketSeconds": int(spec.bucket / time.Second), "series": out, "logBytes": logBytes, "ingest": ingest,
		"bases": s.rankedBases(r.Context()),
	})
}

// parseDatabase reads ?database=: absent, it is "" (all databases). An invalid
// name answers 400, a valid name that is not a project answers 404.
func (s *server) parseDatabase(w http.ResponseWriter, r *http.Request) (string, bool) {
	database := r.URL.Query().Get("database")
	if database == "" {
		return "", true
	}
	if err := engine.ValidateProjectName(database); err != nil {
		s.writeEngineError(w, r, err, database)
		return "", false
	}
	list, err := s.d.Projects.List(r.Context())
	if err != nil {
		s.writeEngineError(w, r, err, database)
		return "", false
	}
	for _, p := range list {
		if p.Name == database {
			return database, true
		}
	}
	s.writeEngineError(w, r, engine.ErrProjectNotFound, database)
	return "", false
}

func (s *server) getSlowQueries(w http.ResponseWriter, r *http.Request) {
	order := r.URL.Query().Get("order")
	if order == "" {
		order = "mean"
	}
	if order != "mean" && order != "total" {
		writeError(w, http.StatusBadRequest, codeBadRequest, msgBadOrder)
		return
	}
	limit, ok := parseLimit(w, r, 20, 100)
	if !ok {
		return
	}
	database, ok := s.parseDatabase(w, r)
	if !ok {
		return
	}
	qs, err := s.d.Status.SlowQueries(r.Context(), order, limit, database)
	if err != nil {
		s.statusFail(w, r, "slow", err)
		return
	}
	if qs == nil {
		qs = []status.SlowQuery{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"queries": qs})
}

func (s *server) getStatusErrors(w http.ResponseWriter, r *http.Request) {
	source := r.URL.Query().Get("source")
	if source != "" && source != "postgres" && source != "pooler" {
		writeError(w, http.StatusBadRequest, codeBadRequest, msgBadSource)
		return
	}
	limit, ok := parseLimit(w, r, 100, 500)
	if !ok {
		return
	}
	database, ok := s.parseDatabase(w, r)
	if !ok {
		return
	}
	recent, groups, err := s.d.Status.Errors(r.Context(), source, limit, database)
	if err != nil {
		s.statusFail(w, r, "errors", err)
		return
	}
	rb := make([]logErrorBody, 0, len(recent))
	for _, e := range recent {
		rb = append(rb, logErrorBody{At: e.At, Source: e.Source, Severity: e.Severity, SQLState: e.SQLState,
			Database: e.Database, User: e.User, Message: e.Message})
	}
	gb := make([]errorGroupBody, 0, len(groups))
	for _, g := range groups {
		gb = append(gb, errorGroupBody{Source: g.Source, SQLState: g.SQLState, Message: g.Message, Count: g.Count, Last: g.Last})
	}
	writeJSON(w, http.StatusOK, map[string]any{"recent": rb, "groups": gb})
}

func (s *server) getStatusProjects(w http.ResponseWriter, r *http.Request) {
	spec, ok := parseRange(w, r, "24h", projectRanges)
	if !ok {
		return
	}
	project := r.URL.Query().Get("project")
	if project != "" {
		if err := engine.ValidateProjectName(project); err != nil {
			s.writeEngineError(w, r, err, project)
			return
		}
	}
	m, err := s.d.Status.Projects(r.Context(), spec.span, spec.bucket, project)
	if err != nil {
		s.statusFail(w, r, "projects", err)
		return
	}
	// "projects" (calls/s only) feeds useActivity and the cards; "series"
	// gives all the columns, only for a named database (the database
	// pages): the list, polled, does not need it.
	qps := make(map[string][]*float64, len(m))
	series := make(map[string]projectSeriesBody, len(m))
	for name, pts := range m {
		q := make([]*float64, len(pts))
		c := make([]*float64, len(pts))
		sz := make([]*int64, len(pts))
		for i, p := range pts {
			q[i], c[i], sz[i] = p.QueriesPerSec, p.Connections, p.SizeBytes
		}
		qps[name] = q
		series[name] = projectSeriesBody{QueriesPerSec: q, Connections: c, SizeBytes: sz}
	}
	body := map[string]any{"bucketSeconds": int(spec.bucket / time.Second), "projects": qps}
	if project != "" {
		body["series"] = series
	}
	writeJSON(w, http.StatusOK, body)
}

type projectSeriesBody struct {
	QueriesPerSec []*float64 `json:"queriesPerSec"`
	Connections   []*float64 `json:"connections"`
	SizeBytes     []*int64   `json:"sizeBytes"`
}
