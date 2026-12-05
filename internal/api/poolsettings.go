package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
)

const (
	codePoolInvalid = "invalid_request"
	codePoolRefused = "settings_refused"
	codePoolPending = "request_pending"

	// poolPendingFor: a request with no result after this delay was
	// never picked up (root discards a request older than MaxRequestAge),
	// the console accepts a new one.
	poolPendingFor = poolsettings.MaxRequestAge + 15*time.Second

	// The same reasons as root (internal/install/pool.go), checked
	// before the drop.
	msgPoolStale      = "the settings changed since the page was opened, reload it"
	msgPoolNoRestart  = "the Postgres maximum changes: the request must confirm the restart"
	msgPoolNoPostgres = "Postgres is not responding: nothing is changed"
)

var (
	// ErrPoolPending: a request is waiting or being applied (409).
	ErrPoolPending = errors.New("request_pending")
	// ErrPoolInvalid: the request does not have the expected shape (400).
	ErrPoolInvalid = errors.New("invalid_request")
)

// PoolSettingsBounds: the bounds of the four numeric settings.
type PoolSettingsBounds struct {
	PoolSize       poolsettings.Bound `json:"size"`
	Reserve        poolsettings.Bound `json:"reserve"`
	MaxClients     poolsettings.Bound `json:"clients"`
	MaxConnections poolsettings.Bound `json:"maxConnections"`
}

// PoolSettingsView: what GET /api/v1/pool/settings returns. Values and
// Digests are nil if the files cannot be read, Usage if Postgres does not
// answer, Last without a result (or an unreadable result), Pending without a
// pending request from this console.
type PoolSettingsView struct {
	Values  *poolsettings.Values  `json:"values"`
	Bounds  PoolSettingsBounds    `json:"bounds"`
	Modes   []string              `json:"modes"`
	Nofile  int                   `json:"nofile"`
	Digests *poolsettings.Digests `json:"digests"`
	Usage   *poolsettings.Usage   `json:"usage"`
	Host    string                `json:"host"`
	Last    *poolsettings.Result  `json:"last"`
	Pending *string               `json:"pending"`
}

// PoolSettingsInput: the body of POST /api/v1/pool/settings.
type PoolSettingsInput struct {
	Values  poolsettings.Values  `json:"values"`
	Digests poolsettings.Digests `json:"digests"`
	Restart bool                 `json:"restart"`
}

// PoolSettingsService: reading the pool settings and dropping a
// request. Submit returns the id of the dropped request, or
// ErrPoolPending, ErrPoolInvalid, a *poolsettings.Refusal, or an internal
// error.
type PoolSettingsService interface {
	Settings(ctx context.Context) (PoolSettingsView, error)
	Submit(ctx context.Context, in PoolSettingsInput) (string, error)
}

// PoolSettingsSource: the settings and result files (read as
// basalith), Postgres for the budget, the state of the service that handles
// requests, and the drop in poolsettings.TempDir then SpoolDir. The console
// writes nowhere else.
type PoolSettingsSource struct {
	Files system.Files
	Now   func() time.Time
	// Usage: engine.PoolUsage en production.
	Usage func(ctx context.Context) (poolsettings.Usage, error)
	// ServiceActive: the request service is active (or its state is
	// unknown). Called only for a "running" result from the
	// console; nil: active.
	ServiceActive func(ctx context.Context) bool
	// Host: the public host name, to type to confirm a restart.
	Host string
	Log  *slog.Logger

	mu sync.Mutex
	// The request dropped by this console that is waiting for its result. In
	// memory only: the console cannot list the requests
	// folder.
	pendingID string
	pendingAt time.Time
}

var _ PoolSettingsService = (*PoolSettingsSource)(nil)

func (s *PoolSettingsSource) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// usageFailed logs the step and the SQLSTATE only: Postgres
// copies values into the text of its errors.
func (s *PoolSettingsSource) usageFailed(err error) {
	s.log().Warn("pool settings: Postgres usage unreadable", append([]any{"step", "pool_settings_usage"}, sqlstate(err)...)...)
}

// readResult: the last result, nil if there is none or if it is
// unreadable (cause in the log, never the content).
func (s *PoolSettingsSource) readResult() *poolsettings.Result {
	res, ok, err := poolsettings.ReadResult(s.Files)
	if err != nil {
		s.log().Error("pool settings: result unreadable", "step", "pool_settings_result", "cause", fileCause(err))
		return nil
	}
	if !ok {
		return nil
	}
	return &res
}

// status returns the result to show ("interrupted" if it will never finish),
// forgets the pending request if it is finished or was never picked up, and says whether
// a request is waiting or being applied. Call under mu. systemctl is
// only queried for a console "running" still within its 7
// minutes.
func (s *PoolSettingsSource) status(ctx context.Context, res *poolsettings.Result, now time.Time) (*poolsettings.Result, bool) {
	var shown *poolsettings.Result
	if res != nil {
		r := *res
		if r.State == poolsettings.StateRunning {
			active := true
			if r.Source == poolsettings.SourceConsole && !r.Interrupted(now, true) && s.ServiceActive != nil {
				active = s.ServiceActive(ctx)
			}
			if r.Interrupted(now, active) {
				r.State = poolsettings.StateInterrupted
			}
		}
		shown = &r
	}
	if s.pendingID != "" {
		if shown != nil && shown.ID == s.pendingID {
			if shown.State != poolsettings.StateRunning {
				s.pendingID, s.pendingAt = "", time.Time{}
			}
		} else if now.Sub(s.pendingAt) >= poolPendingFor {
			s.pendingID, s.pendingAt = "", time.Time{}
		}
	}
	busy := s.pendingID != "" || (shown != nil && shown.State == poolsettings.StateRunning)
	return shown, busy
}

// Settings reads the settings, the budget and the last result. A read
// that fails leaves its field null, cause in the log.
func (s *PoolSettingsSource) Settings(ctx context.Context) (PoolSettingsView, error) {
	b := poolsettings.Bounds
	v := PoolSettingsView{
		Bounds: PoolSettingsBounds{PoolSize: b.PoolSize, Reserve: b.Reserve, MaxClients: b.MaxClients, MaxConnections: b.MaxConnections},
		Modes:  poolsettings.Modes,
		Nofile: poolsettings.PoolerNofile,
		Host:   s.Host,
	}
	if cur, err := poolsettings.ReadCurrent(s.Files); err != nil {
		// The message only cites paths (files without a secret).
		s.log().Warn("pool settings: files unreadable", "step", "pool_settings_read", "err", err)
	} else {
		v.Values, v.Digests = &cur.Values, &cur.Digests
	}
	if u, err := s.Usage(ctx); err != nil {
		s.usageFailed(err)
	} else {
		v.Usage = &u
	}
	res := s.readResult()

	s.mu.Lock()
	defer s.mu.Unlock()
	v.Last, _ = s.status(ctx, res, s.Now())
	if s.pendingID != "" {
		id := s.pendingID
		v.Pending = &id
	}
	return v, nil
}

// Submit validates the request as root will (shape, digests,
// confirmed restart, bounds and budget) then drops it. Only one at a
// time.
func (s *PoolSettingsSource) Submit(ctx context.Context, in PoolSettingsInput) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now().UTC()
	if _, busy := s.status(ctx, s.readResult(), now); busy {
		return "", ErrPoolPending
	}

	id, err := newRequestID()
	if err != nil {
		s.log().Error("pool settings: id", "step", "pool_settings_id", "cause", err.Error())
		return "", err
	}
	data, err := json.Marshal(poolsettings.Request{ID: id, At: now, Want: in.Values, Digests: in.Digests, Restart: in.Restart})
	if err != nil {
		return "", ErrPoolInvalid
	}
	// The same read as root: what it refuses would never be processed.
	if _, err := poolsettings.ParseRequest(data, now); err != nil {
		return "", ErrPoolInvalid
	}

	cur, err := poolsettings.ReadCurrent(s.Files)
	if err != nil {
		return "", &poolsettings.Refusal{Reason: err.Error()}
	}
	if in.Digests != cur.Digests {
		return "", &poolsettings.Refusal{Reason: msgPoolStale}
	}
	if in.Values.MaxDiffers(cur.Values) && !in.Restart {
		return "", &poolsettings.Refusal{Reason: msgPoolNoRestart}
	}
	usage, err := s.Usage(ctx)
	if err != nil {
		s.usageFailed(err)
		return "", &poolsettings.Refusal{Reason: msgPoolNoPostgres}
	}
	if err := poolsettings.Validate(cur.Values, in.Values, usage); err != nil {
		return "", err
	}

	if err := depositRequest(s.Files, poolsettings.TempDir, poolsettings.SpoolDir, id, data); err != nil {
		s.log().Error("pool settings: drop failed", "step", "pool_settings_write", "cause", fileCause(err))
		return "", err
	}
	s.pendingID, s.pendingAt = id, now
	return id, nil
}

func (s *server) registerPoolSettings(mux *http.ServeMux) {
	if s.d.PoolSettings == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/pool/settings", s.getPoolSettings)
	mux.HandleFunc("POST /api/v1/pool/settings", s.postPoolSettings)
}

func (s *server) getPoolSettings(w http.ResponseWriter, r *http.Request) {
	v, err := s.d.PoolSettings.Settings(r.Context())
	if err != nil {
		writeInternal(w, r, s.log, "pool_settings", err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// postPoolSettings: strict body (4 KB at most, unknown fields
// refused), then the validation of Submit. 202 with the id.
func (s *server) postPoolSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, poolsettings.MaxRequestSize)
	var in PoolSettingsInput
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		poolInvalid(w)
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		poolInvalid(w)
		return
	}
	id, err := s.d.PoolSettings.Submit(r.Context(), in)
	var refusal *poolsettings.Refusal
	switch {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]string{"id": id})
	case errors.As(err, &refusal):
		writeError(w, http.StatusBadRequest, codePoolRefused, refusal.Reason)
	case errors.Is(err, ErrPoolPending):
		writeError(w, http.StatusConflict, codePoolPending, "A request is already in progress: wait for its result.")
	case errors.Is(err, ErrPoolInvalid):
		poolInvalid(w)
	default:
		writeError(w, http.StatusInternalServerError, codeInternal, msgInternal)
	}
}

func poolInvalid(w http.ResponseWriter) {
	writeError(w, http.StatusBadRequest, codePoolInvalid, "Invalid request.")
}
