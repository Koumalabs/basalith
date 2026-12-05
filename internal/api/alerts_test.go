package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

const (
	alertsRoute    = "/api/v1/server/alerts"
	requestsRoute  = "/api/v1/server/alerts/requests"
	alertsMarker   = "https://discord.com/api/webhooks/1/MARKER"
	discordRequest = `{"action":"configure","channel":"discord","values":["` + alertsMarker + `"],"watch":true}`
)

// fakeClock: a clock the test advances.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type alertsEnv struct {
	*pEnv
	files system.Files
	root  string
	clock *fakeClock
}

func newAlertsEnv(t *testing.T) *alertsEnv {
	t.Helper()
	e := newPEnv(t)
	root := t.TempDir()
	for _, d := range []string{"/etc/basalith", alerts.SpoolDir, "/var/lib/basalith"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	files := system.Files{Root: root}
	clock := &fakeClock{t: time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)}
	e.srv.d.Alerts = &AlertsSource{Files: files, Now: clock.now}
	e.h = e.srv.handler()
	return &alertsEnv{pEnv: e, files: files, root: root, clock: clock}
}

func (e *alertsEnv) writeView(t *testing.T, v modules.View) {
	t.Helper()
	require.NoError(t, modules.WriteView(e.files, v))
}

func (e *alertsEnv) writeResult(t *testing.T, r alerts.Result) {
	t.Helper()
	require.NoError(t, alerts.WriteResult(e.files, r))
}

// spool returns the file names of the requests folder and of the
// temp folder (the test, for its part, can list them).
func (e *alertsEnv) spool(t *testing.T) (ready, temp []string) {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(e.root, alerts.SpoolDir))
	require.NoError(t, err)
	for _, x := range ents {
		ready = append(ready, x.Name())
	}
	ents, err = os.ReadDir(filepath.Join(e.root, alerts.TempDir))
	require.NoError(t, err)
	for _, x := range ents {
		if x.Name() != filepath.Base(alerts.SpoolDir) {
			temp = append(temp, x.Name())
		}
	}
	return ready, temp
}

type alertsResp struct {
	Watch          bool                      `json:"watch"`
	Channels       []string                  `json:"channels"`
	Last           *alerts.Outcome           `json:"last"`
	Tests          map[string]alerts.Outcome `json:"tests"`
	Pending        *string                   `json:"pending"`
	ViewUnreadable bool                      `json:"viewUnreadable"`
}

func (e *alertsEnv) get(t *testing.T) alertsResp {
	t.Helper()
	w := e.call("GET", alertsRoute, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got alertsResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	return got
}

func (e *alertsEnv) post(t *testing.T, body string) string {
	t.Helper()
	w := e.call("POST", requestsRoute, body)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var got struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	return got.ID
}

func TestAlerts_GetRequiresSession(t *testing.T) {
	e := newAlertsEnv(t)
	w := e.do(newReq("GET", alertsRoute, ""))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestAlerts_AbsentWithoutSource(t *testing.T) {
	e := newPEnv(t)
	assert.Equal(t, http.StatusNotFound, e.call("GET", alertsRoute, "").Code)
	assert.Equal(t, http.StatusNotFound, e.call("POST", requestsRoute, discordRequest).Code)
}

// Channels read from the view even with the module off; no result: last null.
func TestAlerts_GetViewWithoutResult(t *testing.T) {
	e := newAlertsEnv(t)
	e.writeView(t, modules.View{Modules: map[modules.Name]bool{modules.Alerts: false}, AlertChannels: []string{"discord"}})
	w := e.call("GET", alertsRoute, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"watch":false,"channels":["discord"],"last":null,"tests":{},"pending":null,"viewUnreadable":false}`, w.Body.String())

	e.writeView(t, modules.View{Modules: map[modules.Name]bool{modules.Alerts: true}, AlertChannels: []string{"telegram", "discord"}})
	got := e.get(t)
	assert.True(t, got.Watch)
	assert.Equal(t, []string{"telegram", "discord"}, got.Channels)
}

func TestAlerts_GetResult(t *testing.T) {
	e := newAlertsEnv(t)
	e.writeView(t, modules.View{Modules: map[modules.Name]bool{modules.Alerts: true}, AlertChannels: []string{"discord"}})
	at := e.clock.now().Add(-time.Minute)
	last := alerts.Outcome{ID: strings.Repeat("a", 32), Action: alerts.ActTest, Channel: "discord", OK: true, Message: "Message received.", At: at}
	e.writeResult(t, alerts.Result{Last: &last, Tests: map[string]alerts.Outcome{"discord": last}})
	got := e.get(t)
	require.NotNil(t, got.Last)
	assert.Equal(t, last.ID, got.Last.ID)
	assert.True(t, got.Last.OK)
	assert.Equal(t, "Message received.", got.Last.Message)
	assert.True(t, got.Last.At.Equal(at))
	assert.Equal(t, last.ID, got.Tests["discord"].ID)
	assert.Nil(t, got.Pending)
}

func TestAlerts_GetViewUnreadable(t *testing.T) {
	e := newAlertsEnv(t)
	got := e.get(t)
	assert.True(t, got.ViewUnreadable)
	assert.False(t, got.Watch)
	assert.Equal(t, []string{}, got.Channels)
	assert.Contains(t, e.log.String(), "alerts_view_read")
}

func TestAlerts_GetResultUnreadable(t *testing.T) {
	e := newAlertsEnv(t)
	e.writeView(t, modules.View{})
	require.NoError(t, os.WriteFile(filepath.Join(e.root, alerts.ResultPath), []byte("{not json"), 0o640))
	w := e.call("GET", alertsRoute, "")
	expectError(t, w, http.StatusInternalServerError, codeInternal)
	assert.Contains(t, e.log.String(), "alerts_result_read")
	assert.NotContains(t, e.log.String(), "not json")
}

func TestAlerts_PostWritesRequest(t *testing.T) {
	e := newAlertsEnv(t)
	id := e.post(t, discordRequest)
	assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{32}$`), id)

	ready, temp := e.spool(t)
	assert.Equal(t, []string{id + ".json"}, ready)
	assert.Empty(t, temp, "no temporary file remains")

	full := filepath.Join(e.root, alerts.SpoolDir, id+".json")
	fi, err := os.Lstat(full)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	assert.True(t, fi.Mode().IsRegular())

	data, err := os.ReadFile(full)
	require.NoError(t, err)
	req, err := alerts.ParseRequest(data, e.clock.now())
	require.NoError(t, err, "the request must be accepted by root")
	assert.Equal(t, id, req.ID)
	assert.True(t, req.At.Equal(e.clock.now()))
	assert.Equal(t, time.UTC, req.At.Location())
	assert.Equal(t, alerts.ActConfigure, req.Action)
	assert.Equal(t, "discord", req.Channel)
	assert.Equal(t, []string{alertsMarker}, req.Values)
	require.NotNil(t, req.Watch)
	assert.True(t, *req.Watch)

	assert.Equal(t, id, *e.get(t).Pending)
}

func TestAlerts_PostEachAction(t *testing.T) {
	for _, body := range []string{
		`{"action":"remove","channel":"telegram","watch":false}`,
		`{"action":"test","channel":"discord"}`,
		`{"action":"watch","watch":true}`,
		`{"action":"configure","channel":"telegram","values":["1:a","-1"]}`,
	} {
		e := newAlertsEnv(t)
		id := e.post(t, body)
		data, err := os.ReadFile(filepath.Join(e.root, alerts.SpoolDir, id+".json"))
		require.NoError(t, err)
		_, err = alerts.ParseRequest(data, e.clock.now())
		require.NoError(t, err, body)
	}
}

func TestAlerts_PostRequiresSessionAndCSRF(t *testing.T) {
	e := newAlertsEnv(t)
	w := e.do(newReq("POST", requestsRoute, discordRequest))
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	r := newReq("POST", requestsRoute, discordRequest)
	r.AddCookie(e.cookie)
	w = e.do(r)
	expectError(t, w, http.StatusForbidden, codeCSRF)

	ready, temp := e.spool(t)
	assert.Empty(t, ready)
	assert.Empty(t, temp)
}

func TestAlerts_PostInvalid(t *testing.T) {
	big := `{"action":"configure","channel":"discord","values":["` + strings.Repeat("x", alerts.MaxRequestSize) + `"]}`
	for name, body := range map[string]string{
		"too big":         big,
		"unknown field":   `{"action":"test","channel":"discord","id":"` + strings.Repeat("a", 32) + `"}`,
		"text after":      `{"action":"test","channel":"discord"} {}`,
		"not json":        `action=test`,
		"empty":           ``,
		"unknown action":  `{"action":"erase","channel":"discord"}`,
		"unknown channel": `{"action":"test","channel":"slack"}`,
		"missing channel": `{"action":"test"}`,
		"watch + channel": `{"action":"watch","channel":"discord","watch":true}`,
		"extra values":    `{"action":"test","channel":"discord","values":["a"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newAlertsEnv(t)
			w := e.call("POST", requestsRoute, body)
			expectError(t, w, http.StatusBadRequest, codeAlertsInvalid)
			ready, temp := e.spool(t)
			assert.Empty(t, ready)
			assert.Empty(t, temp)
			assert.Nil(t, e.get(t).Pending, "a refused request is not pending")
		})
	}
}

// Just under 4 KB, once the id and the date are added: refused
// too, root would not accept it.
func TestAlerts_PostTooBigOnceCompleted(t *testing.T) {
	e := newAlertsEnv(t)
	prefix := `{"action":"configure","channel":"discord","values":["`
	body := prefix + strings.Repeat("x", alerts.MaxRequestSize-len(prefix)-3) + `"]}`
	require.Len(t, body, alerts.MaxRequestSize)
	expectError(t, e.call("POST", requestsRoute, body), http.StatusBadRequest, codeAlertsInvalid)
}

func TestAlerts_OneAtATime(t *testing.T) {
	e := newAlertsEnv(t)
	id := e.post(t, discordRequest)

	e.clock.advance(59 * time.Second)
	expectError(t, e.call("POST", requestsRoute, `{"action":"test","channel":"discord"}`), http.StatusConflict, codeAlertsPending)

	// A result that does not carry this id frees nothing.
	other := alerts.Outcome{ID: strings.Repeat("b", 32), Action: alerts.ActTest, Channel: "discord", OK: true, At: e.clock.now()}
	e.writeResult(t, alerts.Result{Last: &other})
	expectError(t, e.call("POST", requestsRoute, `{"action":"test","channel":"discord"}`), http.StatusConflict, codeAlertsPending)

	// The result of the pending request frees it.
	done := alerts.Outcome{ID: id, Action: alerts.ActConfigure, Channel: "discord", OK: true, At: e.clock.now()}
	e.writeResult(t, alerts.Result{Last: &done})
	id2 := e.post(t, `{"action":"test","channel":"discord"}`)
	assert.NotEqual(t, id, id2)
	assert.Equal(t, id2, *e.get(t).Pending)

	// Without a result, 60 s later: accepted.
	e.clock.advance(60 * time.Second)
	assert.Nil(t, e.get(t).Pending)
	id3 := e.post(t, `{"action":"test","channel":"discord"}`)
	assert.NotEqual(t, id2, id3)
}

// The console cannot write to the requests folder: 500 without
// a path, temporary file removed, nothing pending.
func TestAlerts_PostWriteFailure(t *testing.T) {
	e := newAlertsEnv(t)
	require.NoError(t, os.Remove(filepath.Join(e.root, alerts.SpoolDir)))
	w := e.call("POST", requestsRoute, discordRequest)
	er := expectError(t, w, http.StatusInternalServerError, codeInternal)
	assert.NotContains(t, er.Error.Message, "/run")
	assert.NotContains(t, w.Body.String(), "MARKER")
	assert.Contains(t, e.log.String(), "alerts_request_write")
	assert.Contains(t, e.log.String(), "cause=\"rename: ")
	ents, err := os.ReadDir(filepath.Join(e.root, alerts.TempDir))
	require.NoError(t, err)
	assert.Empty(t, ents, "the temporary file is removed")
	assert.Nil(t, e.get(t).Pending)
}

// The body (and the webhook URL) appears in no log or
// response, successful or not.
func TestAlerts_BodyNeverLoggedNorReturned(t *testing.T) {
	e := newAlertsEnv(t)
	e.writeView(t, modules.View{AlertChannels: []string{"discord"}})
	var bodies []string
	call := func(body string) {
		w := e.call("POST", requestsRoute, body)
		bodies = append(bodies, w.Body.String())
	}
	call(`{"action":"configure","channel":"discord","values":["` + alertsMarker + `"],"unknown":1}`)
	call(`{"action":"configure","channel":"slack","values":["` + alertsMarker + `"]}`)
	call(`{"action":"configure","channel":"discord","values":["` + alertsMarker + `"]} "` + alertsMarker + `"`)
	call(`{"action":"configure","channel":"discord","values":["` + alertsMarker + strings.Repeat("x", alerts.MaxRequestSize) + `"]}`)
	call(discordRequest) // accepted
	call(discordRequest) // 409
	bodies = append(bodies, e.call("GET", alertsRoute, "").Body.String())
	require.NoError(t, os.RemoveAll(filepath.Join(e.root, alerts.SpoolDir)))
	e.clock.advance(time.Minute)
	call(discordRequest) // 500

	for i, b := range bodies {
		assert.NotContains(t, b, "MARKER", "response %d", i)
	}
	assert.NotContains(t, e.log.String(), "MARKER")
	assert.NotContains(t, e.log.String(), "discord.com")
}
