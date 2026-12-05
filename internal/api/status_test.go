package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/store"
)

type fakeStatus struct {
	verdict     status.Verdict
	series      []store.Bucket
	logBytes    int64
	ingest      status.Ingest
	err         error
	gotRange    time.Duration
	gotBucket   time.Duration
	gotOrder    string
	gotLimit    int
	gotSource   string
	slow        []status.SlowQuery
	recent      []store.LogError
	groups      []store.ErrorGroup
	projects    map[string][]store.ProjectPoint
	gotProject  string
	gotDatabase string
	firstSeen   map[string]time.Time
	signals     map[string]status.BaseSignals
	server      status.ServerSignals
	signalsErr  error
	health      status.Health
	gotName     string
	now         status.Now
	nowFound    bool
	nowErr      error
	periodQ     []status.QueryShare
	periodE     []store.ErrorSummary
	// gotFirstSeen: projects requested at the last FirstSeen.
	gotFirstSeen []string
}

func (f *fakeStatus) Overview(_ context.Context, rng, bucket time.Duration) (status.Verdict, []store.Bucket, int64, status.Ingest, error) {
	f.gotRange, f.gotBucket = rng, bucket
	return f.verdict, f.series, f.logBytes, f.ingest, f.err
}
func (f *fakeStatus) SlowQueries(_ context.Context, order string, limit int, database string) ([]status.SlowQuery, error) {
	f.gotOrder, f.gotLimit, f.gotDatabase = order, limit, database
	return f.slow, f.err
}
func (f *fakeStatus) Errors(_ context.Context, source string, limit int, database string) ([]store.LogError, []store.ErrorGroup, error) {
	f.gotSource, f.gotLimit, f.gotDatabase = source, limit, database
	return f.recent, f.groups, f.err
}
func (f *fakeStatus) Projects(_ context.Context, rng, bucket time.Duration, project string) (map[string][]store.ProjectPoint, error) {
	f.gotRange, f.gotBucket, f.gotProject = rng, bucket, project
	return f.projects, f.err
}

func (f *fakeStatus) FirstSeen(_ context.Context, projects []string) (map[string]time.Time, error) {
	f.gotFirstSeen = projects
	return f.firstSeen, f.err
}

func (f *fakeStatus) BaseSignals(_ context.Context, _ []string) (map[string]status.BaseSignals, status.ServerSignals, error) {
	return f.signals, f.server, f.signalsErr
}

func (f *fakeStatus) BaseHealth(_ context.Context, name string, rng, bucket time.Duration) (status.Health, error) {
	f.gotName, f.gotRange, f.gotBucket = name, rng, bucket
	return f.health, f.err
}

func (f *fakeStatus) Now(_ context.Context, database string) (status.Now, bool, error) {
	f.gotName = database
	return f.now, f.nowFound, f.nowErr
}

func (f *fakeStatus) Period(_ context.Context, rng time.Duration) ([]status.QueryShare, []store.ErrorSummary, error) {
	f.gotRange = rng
	return f.periodQ, f.periodE, f.err
}

func newSEnv(t *testing.T) (*pEnv, *fakeStatus) {
	t.Helper()
	e := newPEnv(t)
	f := &fakeStatus{}
	e.srv.d.Status = f
	e.h = e.srv.handler()
	return e, f
}

func getJSON(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var m map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m))
	return m
}

func TestStatus_Ranges(t *testing.T) {
	for rng, want := range map[string][2]time.Duration{
		"1h": {time.Hour, time.Minute}, "24h": {24 * time.Hour, 10 * time.Minute}, "7d": {7 * 24 * time.Hour, time.Hour},
	} {
		e, f := newSEnv(t)
		m := getJSON(t, e.call("GET", "/api/v1/status?range="+rng, ""))
		require.Equal(t, want[0], f.gotRange, rng)
		require.Equal(t, want[1], f.gotBucket, rng)
		require.EqualValues(t, want[1]/time.Second, m["bucketSeconds"], rng)
	}
	e, f := newSEnv(t)
	getJSON(t, e.call("GET", "/api/v1/status", ""))
	require.Equal(t, time.Hour, f.gotRange)
}

func TestStatus_BadRange(t *testing.T) {
	e, _ := newSEnv(t)
	for _, p := range []string{"/api/v1/status?range=2h", "/api/v1/status/projects?range=2h"} {
		w := e.call("GET", p, "")
		require.Equal(t, http.StatusBadRequest, w.Code, p)
		var b apiError
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &b))
		require.Equal(t, "bad_request", b.Error.Code)
	}
}

func TestStatus_BadLimit(t *testing.T) {
	e, _ := newSEnv(t)
	for _, p := range []string{
		"/api/v1/status/slow-queries?limit=0", "/api/v1/status/slow-queries?limit=101", "/api/v1/status/slow-queries?limit=x",
		"/api/v1/status/errors?limit=0", "/api/v1/status/errors?limit=501", "/api/v1/status/slow-queries?order=name",
		"/api/v1/status/errors?source=other",
	} {
		require.Equal(t, http.StatusBadRequest, e.call("GET", p, "").Code, p)
	}
}

func TestStatus_EmptyIsNotNull(t *testing.T) {
	e, _ := newSEnv(t)
	m := getJSON(t, e.call("GET", "/api/v1/status", ""))
	require.Equal(t, []any{}, m["series"])
	require.Equal(t, []any{}, m["verdict"].(map[string]any)["reasons"])
	require.Contains(t, e.call("GET", "/api/v1/status", "").Body.String(), `"series":[]`)

	m = getJSON(t, e.call("GET", "/api/v1/status/errors", ""))
	require.Equal(t, []any{}, m["recent"])
	require.Equal(t, []any{}, m["groups"])
	m = getJSON(t, e.call("GET", "/api/v1/status/slow-queries", ""))
	require.Equal(t, []any{}, m["queries"])
	m = getJSON(t, e.call("GET", "/api/v1/status/projects", ""))
	require.Equal(t, map[string]any{}, m["projects"])
	require.NotContains(t, m, "series")
	require.EqualValues(t, 3600, m["bucketSeconds"])
}

func TestStatus_Body(t *testing.T) {
	e, f := newSEnv(t)
	at := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	cpu := 12.5
	f.verdict = status.Verdict{Level: status.LevelOK, SampledAt: &at}
	f.series = []store.Bucket{{Start: at, CPUPercent: &cpu, PgErrors: 2}}
	f.logBytes = 1234
	body := e.call("GET", "/api/v1/status", "").Body.String()
	for _, want := range []string{`"cpuPercent":12.5`, `"pgErrors":2`, `"logBytes":1234`, `"sampledAt":"2026-11-12T10:00:00Z"`, `"memPercent":null`} {
		require.Contains(t, body, want)
	}

	f.recent = []store.LogError{{At: at, Source: "postgres", SQLState: "23505", Message: "m"}}
	f.groups = []store.ErrorGroup{{Source: "postgres", SQLState: "23505", Message: "m", Count: 3, Last: at}}
	body = e.call("GET", "/api/v1/status/errors?source=postgres&limit=5", "").Body.String()
	require.Equal(t, "postgres", f.gotSource)
	require.Equal(t, 5, f.gotLimit)
	require.Contains(t, body, `"sqlState":"23505"`)
	require.Contains(t, body, `"count":3`)

	f.slow = []status.SlowQuery{{Database: "app", Query: "SELECT 1", Calls: 2, MeanMs: 1.5}}
	body = e.call("GET", "/api/v1/status/slow-queries?order=total&limit=7", "").Body.String()
	require.Equal(t, "total", f.gotOrder)
	require.Equal(t, 7, f.gotLimit)
	require.Contains(t, body, `"meanMs":1.5`)

	v := 3.0
	f.projects = map[string][]store.ProjectPoint{"app": {{QueriesPerSec: &v}, {}}}
	body = e.call("GET", "/api/v1/status/projects?range=24h", "").Body.String()
	require.Contains(t, body, `"app":[3,null]`)
	// Without ?project=: the calls/s of each database are enough (list, cards),
	// not the full series.
	require.NotContains(t, body, `"series"`)
}

func TestStatus_InternalErrorHidesDetail(t *testing.T) {
	e, f := newSEnv(t)
	f.err = errors.New("ERROR: relation secret_table does not exist (SQLSTATE 42P01)")
	for _, p := range []string{"/api/v1/status", "/api/v1/status/slow-queries", "/api/v1/status/errors", "/api/v1/status/projects"} {
		w := e.call("GET", p, "")
		require.Equal(t, http.StatusInternalServerError, w.Code, p)
		require.NotContains(t, w.Body.String(), "secret_table")
	}
}

func TestStatus_RequiresSession(t *testing.T) {
	e, _ := newSEnv(t)
	for _, p := range []string{"/api/v1/status", "/api/v1/status/slow-queries", "/api/v1/status/errors", "/api/v1/status/projects"} {
		w := e.do(newReq("GET", p, ""))
		require.Equal(t, http.StatusUnauthorized, w.Code, p)
	}
}

func TestStatus_AbsentIs404(t *testing.T) {
	e := newPEnv(t)
	require.Equal(t, http.StatusNotFound, e.call("GET", "/api/v1/status", "").Code)
}

func TestStatus_LogsNoErrorText(t *testing.T) {
	e, f := newSEnv(t)
	f.err = fmt.Errorf("reading the series: %w", &pgconn.PgError{Code: "42P01", Message: "SECRET_VALUE"})
	w := e.call("GET", "/api/v1/status", "")
	require.Equal(t, http.StatusInternalServerError, w.Code)
	logs := e.log.String()
	require.NotContains(t, logs, "SECRET_VALUE")
	require.Contains(t, logs, "42P01")

	f.err = fmt.Errorf("SECRET_VALUE other: not a PgError")
	e.call("GET", "/api/v1/status/errors", "")
	require.NotContains(t, e.log.String(), "SECRET_VALUE")
}

func TestStatus_CanceledAndTimeoutNotLoggedAsInternal(t *testing.T) {
	e, f := newSEnv(t)
	f.err = context.Canceled
	w := e.call("GET", "/api/v1/status", "")
	require.Equal(t, statusClientClosed, w.Code)
	f.err = fmt.Errorf("x: %w", context.DeadlineExceeded)
	w = e.call("GET", "/api/v1/status/projects", "")
	require.Equal(t, http.StatusGatewayTimeout, w.Code)
	require.NotContains(t, e.log.String(), "internal error")
}

func TestStatus_IngestBody(t *testing.T) {
	e, f := newSEnv(t)
	f.ingest = status.Ingest{LostBytes: 100, SkippedLines: 2, LagSeconds: 30, StatementsEvicted: 4}
	m := getJSON(t, e.call("GET", "/api/v1/status", ""))
	require.Equal(t, map[string]any{"lostBytes": 100.0, "skippedLines": 2.0, "lagSeconds": 30.0, "statementsEvicted": 4.0}, m["ingest"])
}

func TestStatusProjects_Series(t *testing.T) {
	e, f := newSEnv(t)
	q, c, sz := 2.0, 3.0, int64(150)
	f.projects = map[string][]store.ProjectPoint{"blog": {{QueriesPerSec: &q, Connections: &c, SizeBytes: &sz}, {}}}
	m := getJSON(t, e.call("GET", "/api/v1/status/projects?range=24h&project=blog", ""))
	require.Equal(t, "blog", f.gotProject)
	require.Equal(t, []any{2.0, nil}, m["projects"].(map[string]any)["blog"])
	s := m["series"].(map[string]any)["blog"].(map[string]any)
	require.Equal(t, []any{3.0, nil}, s["connections"])
	require.Equal(t, []any{150.0, nil}, s["sizeBytes"])
	require.Equal(t, []any{2.0, nil}, s["queriesPerSec"])
}

func TestStatusProjects_BadProject(t *testing.T) {
	e, _ := newSEnv(t)
	w := e.call("GET", "/api/v1/status/projects?project=..%2F", "")
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestStatusErrors_UnknownDatabase(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "blog"}}
	for _, p := range []string{"/api/v1/status/errors?database=shop", "/api/v1/status/slow-queries?database=shop"} {
		w := e.call("GET", p, "")
		require.Equal(t, http.StatusNotFound, w.Code, p)
		require.Contains(t, w.Body.String(), "No project shop.", p)
	}
	require.Empty(t, f.gotDatabase)
}

func TestStatusErrors_BadDatabase(t *testing.T) {
	e, _ := newSEnv(t)
	for _, p := range []string{"/api/v1/status/errors?database=..%2F", "/api/v1/status/slow-queries?database=..%2F"} {
		require.Equal(t, http.StatusBadRequest, e.call("GET", p, "").Code, p)
	}
}

func TestStatusErrors_DatabasePassed(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "blog"}}
	getJSON(t, e.call("GET", "/api/v1/status/errors?database=blog", ""))
	require.Equal(t, "blog", f.gotDatabase)
}

func TestSlowQueries_DatabasePassed(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "blog"}}
	getJSON(t, e.call("GET", "/api/v1/status/slow-queries?database=blog", ""))
	require.Equal(t, "blog", f.gotDatabase)
	// without a filter: no read of the project list
	e2, f2 := newSEnv(t)
	getJSON(t, e2.call("GET", "/api/v1/status/slow-queries", ""))
	require.Empty(t, f2.gotDatabase)
	require.Empty(t, e2.p.called())
}
