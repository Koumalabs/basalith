package api

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/store"
)

// ramingSignals: a database that has been slow for 20 minutes.
func ramingSignals(now time.Time) status.BaseSignals {
	since := now.Add(-20 * time.Minute)
	share := 0.8
	return status.BaseSignals{
		Window:       store.BaseWindow{Calls: 300, ExecMs: 300 * 310, Last: now},
		Baseline:     store.Baseline{MedianMs: 40, Windows: 100, FirstAt: now.Add(-72 * time.Hour)},
		HaveBaseline: true, Since: &since, TopShare: &share, TopQuery: "SELECT 1", SampledAt: &now,
	}
}

func TestHealth_Body(t *testing.T) {
	e, f := newSEnv(t)
	now := time.Now()
	e.p.projects = []engine.ProjectInfo{{Name: "app", Connections: 4}}
	f.signals = map[string]status.BaseSignals{"app": ramingSignals(now)}
	other := 0.1
	share := 0.8
	f.health = status.Health{
		Series: []store.BasePoint{{Start: now, Calls: 10, ExecMs: 250}, {Start: now.Add(time.Minute)}},
		Queries: []status.QueryShare{{
			PeriodQuery: store.PeriodQuery{Project: "app", QueryID: 7, Query: "SELECT 1", Calls: 5, ExecMs: 50, Rows: 9},
			MeanMs:      10, Share: &share,
		}},
		Others: &other,
	}
	m := getJSON(t, e.call("GET", "/api/v1/status/bases/app", ""))
	v := m["verdict"].(map[string]any)
	assert.Equal(t, "warning", v["level"])
	assert.NotEmpty(t, v["slow"].(map[string]any)["since"])
	assert.InDelta(t, 310, v["meanMs"], 1e-9)
	assert.Equal(t, true, m["causes"].([]any)[0].(map[string]any)["main"])
	series := m["series"].([]any)
	assert.InDelta(t, 25, series[0].(map[string]any)["meanMs"], 1e-9)
	assert.Nil(t, series[1].(map[string]any)["meanMs"])
	q := m["queries"].(map[string]any)
	assert.InDelta(t, 0.1, q["others"], 1e-9)
	assert.Len(t, q["items"], 1)
	assert.EqualValues(t, 100, m["maxConnections"])
	assert.EqualValues(t, 60, m["bucketSeconds"])
	// No array is null.
	assert.Equal(t, []any{}, m["errors"])
	assert.Equal(t, []any{}, m["recent"])
}

func TestHealth_CacheAndExtremesFields(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	hit, mx := 0.75, 900.0
	since := time.Date(2026, 11, 17, 8, 0, 0, 0, time.UTC)
	f.health = status.Health{StatsSince: &since, Queries: []status.QueryShare{
		{PeriodQuery: store.PeriodQuery{QueryID: 1}, CacheHit: &hit, MaxMs: &mx},
		{PeriodQuery: store.PeriodQuery{QueryID: 2}},
	}}
	m := getJSON(t, e.call("GET", "/api/v1/status/bases/app", ""))
	q := m["queries"].(map[string]any)
	assert.Equal(t, "2026-11-17T08:00:00Z", q["statsSince"])
	items := q["items"].([]any)
	a, b := items[0].(map[string]any), items[1].(map[string]any)
	assert.InDelta(t, 0.75, a["cacheHit"], 1e-9)
	assert.InDelta(t, 900, a["maxMs"], 1e-9)
	assert.Nil(t, a["minMs"])
	for _, k := range []string{"cacheHit", "maxMs", "minMs"} {
		v, ok := b[k]
		assert.True(t, ok, k)
		assert.Nil(t, v)
	}
}

func TestHealth_EmptyArraysNotNull(t *testing.T) {
	e, _ := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	w := e.call("GET", "/api/v1/status/bases/app", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"series":[]`)
	assert.Contains(t, w.Body.String(), `"items":[]`)
	assert.Contains(t, w.Body.String(), `"errors":[]`)
	assert.Contains(t, w.Body.String(), `"recent":[]`)
}

// Errors per hour over 24 h: 24 integers, or null if not read.
func TestHealth_ErrorsHourly(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	var hourly [24]int
	hourly[17], hourly[23] = 5, 1
	f.health = status.Health{ErrorsHourly: &hourly}
	m := getJSON(t, e.call("GET", "/api/v1/status/bases/app?range=1h", ""))
	got := m["errorsHourly"].([]any)
	require.Len(t, got, 24)
	assert.EqualValues(t, 5, got[17])
	assert.EqualValues(t, 1, got[23])
	assert.EqualValues(t, 0, got[0])

	f.health = status.Health{}
	m = getJSON(t, e.call("GET", "/api/v1/status/bases/app", ""))
	v, ok := m["errorsHourly"]
	assert.True(t, ok)
	assert.Nil(t, v)
}

func TestHealth_QueryIDIsString(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	f.health = status.Health{Queries: []status.QueryShare{{PeriodQuery: store.PeriodQuery{QueryID: -9223372036854775807}}}}
	w := e.call("GET", "/api/v1/status/bases/app", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"queryId":"-9223372036854775807"`)
}

func TestHealth_Ranges(t *testing.T) {
	for rng, want := range map[string]time.Duration{"1h": time.Minute, "24h": 5 * time.Minute, "7d": time.Hour} {
		e, f := newSEnv(t)
		e.p.projects = []engine.ProjectInfo{{Name: "app"}}
		getJSON(t, e.call("GET", "/api/v1/status/bases/app?range="+rng, ""))
		assert.Equal(t, want, f.gotBucket, rng)
	}
	e, _ := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	got := expectError(t, e.call("GET", "/api/v1/status/bases/app?range=1an", ""), 400, "bad_request")
	assert.Equal(t, msgBadRange, got.Error.Message)
}

func TestHealth_UnknownProject(t *testing.T) {
	e, _ := newSEnv(t)
	expectError(t, e.call("GET", "/api/v1/status/bases/app", ""), 404, "project_not_found")
}

func TestHealth_BadName(t *testing.T) {
	e, _ := newSEnv(t)
	expectError(t, e.call("GET", "/api/v1/status/bases/Pas%20Bon", ""), 400, "invalid_name")
}

func TestHealth_AbsentWithoutStatus(t *testing.T) {
	e := newPEnv(t)
	for _, p := range []string{"/api/v1/status/bases/app", "/api/v1/status/bases/app/now", "/api/v1/status/period"} {
		expectError(t, e.call("GET", p, ""), 404, "bad_request")
	}
}

func TestNow_Body(t *testing.T) {
	e, f := newSEnv(t)
	f.nowFound = true
	f.now = status.Now{ReadAt: time.Now()}
	w := e.call("GET", "/api/v1/status/bases/app/now", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"running":[]`)
	assert.Contains(t, w.Body.String(), `"blocked":[]`)
	assert.Equal(t, "app", f.gotName)
}

func TestNow_NotProject(t *testing.T) {
	e, _ := newSEnv(t)
	expectError(t, e.call("GET", "/api/v1/status/bases/app/now", ""), 404, "project_not_found")
}

func TestNow_FailureLogsNoText(t *testing.T) {
	e, f := newSEnv(t)
	f.nowErr = errors.New("failure: SELECT secret_value FROM t")
	got := expectError(t, e.call("GET", "/api/v1/status/bases/app/now", ""), 500, "internal")
	assert.Equal(t, msgInternal, got.Error.Message)
	assert.NotContains(t, e.log.String(), "secret_value")
}

func TestStatus_BasesRanked(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "a"}, {Name: "b"}, {Name: "c", Connections: 90}}
	f.signals = map[string]status.BaseSignals{"b": {Errors: 1}}
	m := getJSON(t, e.call("GET", "/api/v1/status", ""))
	var names []string
	for _, b := range m["bases"].([]any) {
		names = append(names, b.(map[string]any)["name"].(string))
	}
	assert.Equal(t, []string{"c", "b", "a"}, names)
}

func TestPeriod_Body(t *testing.T) {
	e, f := newSEnv(t)
	f.periodQ = []status.QueryShare{{PeriodQuery: store.PeriodQuery{Project: "app", QueryID: 1, Query: "SELECT 1"}}}
	f.periodE = []store.ErrorSummary{{Database: "app", Source: "postgres", SQLState: "23505", Message: "m", Count: 2}}
	w := e.call("GET", "/api/v1/status/period?range=24h", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Equal(t, 2, strings.Count(body, `"database":"app"`), body)
	assert.Equal(t, 24*time.Hour, f.gotRange)
	assert.Contains(t, body, `"hourly":[0,`)
}

// Collector stopped: the verdict gives the date of the server's last sample,
// and the server cause says so.
func TestHealth_StaleSample(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	at := time.Now().Add(-40 * time.Minute).UTC().Truncate(time.Second)
	f.signals = map[string]status.BaseSignals{"app": {
		Baseline: store.Baseline{MedianMs: 4, Windows: 100, FirstAt: at.Add(-72 * time.Hour)}, HaveBaseline: true,
	}}
	f.server = status.ServerSignals{StaleSince: &at,
		Reasons: []status.Reason{{Code: "stale", Level: status.LevelAttention, Message: "Measurement stopped 40 min ago."}}}
	m := getJSON(t, e.call("GET", "/api/v1/status/bases/app", ""))
	v := m["verdict"].(map[string]any)
	assert.Equal(t, "warning", v["level"])
	assert.Nil(t, v["sampledAt"])
	assert.Equal(t, at.Format(time.RFC3339), v["lastSampleAt"])
	var srv map[string]any
	for _, c := range m["causes"].([]any) {
		if c.(map[string]any)["code"] == "server" {
			srv = c.(map[string]any)
		}
	}
	require.NotNil(t, srv)
	assert.Equal(t, "Measurement stopped 40 min ago.", srv["evidence"])

	// Up-to-date sample: no last sample date.
	f.server = status.ServerSignals{}
	m = getJSON(t, e.call("GET", "/api/v1/status/bases/app", ""))
	assert.Nil(t, m["verdict"].(map[string]any)["lastSampleAt"])
}

// The slowness cause carries its query's identifier, as a string.
func TestHealth_CauseQueryID(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	sig := ramingSignals(time.Now())
	sig.TopQueryID = -9223372036854775807
	f.signals = map[string]status.BaseSignals{"app": sig}
	w := e.call("GET", "/api/v1/status/bases/app", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"queryId":"-9223372036854775807"`)
}

// Collector stopped, database with no sample of its own (created after the stop, or
// never sampled): no "last sample", the server's date is not
// its own.
func TestHealth_StaleSampleBaseNeverSampled(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "fresh"}}
	at := time.Now().Add(-40 * time.Minute).UTC().Truncate(time.Second)
	f.signals = map[string]status.BaseSignals{"fresh": {}}
	f.server = status.ServerSignals{StaleSince: &at,
		Reasons: []status.Reason{{Code: "stale", Level: status.LevelAttention, Message: "Measurement stopped 40 min ago."}}}
	w := e.call("GET", "/api/v1/status/bases/fresh", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"lastSampleAt":null`)

	// A first known sample: even without a baseline, the server's date applies.
	f.firstSeen = map[string]time.Time{"fresh": at.Add(-time.Hour)}
	v := getJSON(t, e.call("GET", "/api/v1/status/bases/fresh", ""))["verdict"].(map[string]any)
	assert.Equal(t, at.Format(time.RFC3339), v["lastSampleAt"])
}
