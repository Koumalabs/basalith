package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

const (
	codeAlertsInvalid = "invalid_request"
	codeAlertsPending = "request_pending"

	// alertsPendingFor: beyond it, a request without a result is no longer
	// in progress (the page then says "no answer from the server"). Root ignores
	// a request older than 45 s: after that delay, nothing was done.
	alertsPendingFor = 60 * time.Second
)

// AlertsSource: where the console reads the alerts state (modules view,
// result written by root) and drops its requests (alerts.TempDir then
// alerts.SpoolDir). system.Files{} and time.Now in production.
type AlertsSource struct {
	Files system.Files
	Now   func() time.Time
}

// alertsPending: the request dropped by this console that is waiting for its
// result. In memory only: the console cannot list the requests
// folder.
type alertsPending struct {
	mu sync.Mutex
	id string
	at time.Time
}

// refresh forgets the pending request if res carries its result or if it is
// more than 60 s old. Call under mu.
func (p *alertsPending) refresh(res alerts.Result, now time.Time) {
	if p.id == "" {
		return
	}
	if (res.Last != nil && res.Last.ID == p.id) || now.Sub(p.at) >= alertsPendingFor {
		p.id, p.at = "", time.Time{}
	}
}

type alertsBody struct {
	Watch    bool                      `json:"watch"`
	Channels []string                  `json:"channels"`
	Last     *alerts.Outcome           `json:"last"`
	Tests    map[string]alerts.Outcome `json:"tests"`
	Pending  *string                   `json:"pending"`
	// ViewUnreadable: modules.json unreadable; watch and channels are
	// then false and empty, not a real state.
	ViewUnreadable bool `json:"viewUnreadable"`
}

// alertsRequestBody: what the page sends. The id and the date are
// added by the console. Carries secrets: never logged.
type alertsRequestBody struct {
	Action  alerts.Action `json:"action"`
	Channel string        `json:"channel,omitempty"`
	Values  []string      `json:"values,omitempty"`
	Watch   *bool         `json:"watch,omitempty"`
}

func (s *server) registerAlerts(mux *http.ServeMux) {
	if s.d.Alerts == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/server/alerts", s.getAlerts)
	mux.HandleFunc("POST /api/v1/server/alerts/requests", s.postAlertsRequest)
}

// getAlerts returns the monitoring and the channels (modules.json, never a
// value), the result of the last request and of the last attempts, and the
// pending request. View unreadable: viewUnreadable, cause in the log;
// result unreadable: 500, cause in the log, never the content.
func (s *server) getAlerts(w http.ResponseWriter, r *http.Request) {
	src := s.d.Alerts
	body := alertsBody{Channels: []string{}, Tests: map[string]alerts.Outcome{}}
	if v, err := modules.ReadView(src.Files); err != nil {
		s.alertsLog(r, "alerts_view_read", err)
		body.ViewUnreadable = true
	} else {
		body.Watch = v.Set()[modules.Alerts]
		if v.AlertChannels != nil {
			body.Channels = v.AlertChannels
		}
	}

	res, err := alerts.ReadResult(src.Files)
	if err != nil {
		s.alertsLog(r, "alerts_result_read", err)
		writeError(w, http.StatusInternalServerError, codeInternal, msgInternal)
		return
	}
	body.Last = res.Last
	for k, o := range res.Tests {
		body.Tests[k] = o
	}

	p := &s.alertsPending
	p.mu.Lock()
	p.refresh(res, src.Now())
	if p.id != "" {
		id := p.id
		body.Pending = &id
	}
	p.mu.Unlock()
	writeJSON(w, http.StatusOK, body)
}

// postAlertsRequest drops a request for root: strict body (4 KB at
// most, unknown fields refused), shape only, the validation of the
// values stays with root. One request at a time (409). Errors only
// return their code; the body is never logged.
func (s *server) postAlertsRequest(w http.ResponseWriter, r *http.Request) {
	src := s.d.Alerts
	r.Body = http.MaxBytesReader(w, r.Body, alerts.MaxRequestSize)
	var in alertsRequestBody
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		alertsInvalid(w)
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		alertsInvalid(w)
		return
	}

	p := &s.alertsPending
	p.mu.Lock()
	defer p.mu.Unlock()
	now := src.Now().UTC()
	if p.id != "" {
		// Result unreadable: the request stays pending until the 60 s.
		res, _ := alerts.ReadResult(src.Files)
		p.refresh(res, now)
		if p.id != "" {
			writeError(w, http.StatusConflict, codeAlertsPending, "A request is already in progress: wait for its result.")
			return
		}
	}

	id, err := newRequestID()
	if err != nil {
		s.alertsLog(r, "alerts_request_id", err)
		writeError(w, http.StatusInternalServerError, codeInternal, msgInternal)
		return
	}
	data, err := json.Marshal(alerts.Request{
		ID: id, At: now, Action: in.Action, Channel: in.Channel, Values: in.Values, Watch: in.Watch,
	})
	if err != nil {
		alertsInvalid(w)
		return
	}
	// The same read as root: what it refuses would never be processed.
	if _, err := alerts.ParseRequest(data, now); err != nil {
		alertsInvalid(w)
		return
	}
	if err := depositRequest(src.Files, alerts.TempDir, alerts.SpoolDir, id, data); err != nil {
		s.alertsLog(r, "alerts_request_write", err)
		writeError(w, http.StatusInternalServerError, codeInternal, msgInternal)
		return
	}
	p.id, p.at = id, now
	writeJSON(w, http.StatusAccepted, map[string]string{"id": id})
}

func alertsInvalid(w http.ResponseWriter) {
	writeError(w, http.StatusBadRequest, codeAlertsInvalid, "Invalid request.")
}

// alertsLog logs the step and the access cause, never file
// content or the request body.
func (s *server) alertsLog(r *http.Request, step string, err error) {
	s.log.Error("internal error", "method", r.Method, "path", r.URL.Path,
		"step", step, "cause", fileCause(err))
}

// fileCause: the operation and the system error of a file access,
// without content.
func fileCause(err error) string {
	cause := updatesCause(err)
	var le *os.LinkError
	if errors.As(err, &le) {
		cause = le.Op + ": " + le.Err.Error()
	}
	return cause
}
