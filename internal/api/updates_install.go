package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/updates"
)

const (
	codeUpdatePending     = "request_pending"
	codeUpdateUnavailable = "update_unavailable"

	// updatesPendingFor: a request without a result after this delay was never
	// picked up (root refuses a request older than MaxRequestAge).
	updatesPendingFor = updates.MaxRequestAge + 15*time.Second
	// inventoryFresh: the inventory is taken every minute. An older one says
	// nothing about an update in progress.
	inventoryFresh = 3 * time.Minute
	// cutSeen: how long after its last step an update that was cut may still be
	// the one an inventory shows as running. Later, it is another command.
	cutSeen = 30 * time.Minute
)

// Why no update can be started from the page (updatesOffer.Why).
const (
	whyNone        = "none"        // nothing newer
	whyUnpublished = "unpublished" // the binary in place is not a published version
	whySettings    = "settings"    // the settings are unreadable
	whyNetwork     = "network"     // BASALITH_UPDATES_NETWORK=off
	whyRunning     = "running"     // another command changes the server
	whyInterrupted = "interrupted" // an update was cut, or its state is unreadable
)

// updatesOffer: Ready, or Why not.
type updatesOffer struct {
	Ready bool   `json:"ready"`
	Why   string `json:"why,omitempty"`
}

type updatesRun struct {
	updates.Run
	ElapsedSeconds int64 `json:"elapsedSeconds"`
}

// installView fills what the page needs to offer an update and to follow it.
func (s *server) installView(r *http.Request, body *updatesBody, set UpdatesSettings) {
	src := s.d.Updates
	src.mu.Lock()
	defer src.mu.Unlock()
	var check updates.BasalithCheck
	if body.State != nil {
		check = body.State.Basalith
	}
	latest := src.Components
	if check.Available() {
		latest = check.Components
	}
	body.Components = updates.Changes(src.Components, latest, set.CacheOn)
	if s.d.PoolMode != nil {
		body.PoolMode = s.d.PoolMode()
	}
	now := src.Now()
	run, busy := s.updatesRun(r, now)
	if run != nil {
		end := run.At
		if run.State == updates.RunRunning {
			end = now
		}
		body.Run = &updatesRun{Run: *run, ElapsedSeconds: max(0, int64(end.Sub(run.Started)/time.Second))}
	}
	if src.pendingID != "" {
		id := src.pendingID
		body.Pending = &id
	}
	body.Install.Why = s.whyNot(r, check, set, body.SettingsUnreadable, run, busy, now)
	body.Install.Ready = body.Install.Why == ""
}

func (s *server) whyNot(r *http.Request, check updates.BasalithCheck, set UpdatesSettings, unreadable bool, run *updates.Run, busy bool, now time.Time) string {
	switch {
	case !release.Published(s.d.Updates.Installed):
		return whyUnpublished
	case unreadable:
		return whySettings
	case busy:
		return whyRunning
	}
	up, at := s.upgradeSeen(r)
	switch {
	case leftBetween(run) && (up == whyInterrupted || !at.After(run.At) || up == whyRunning && at.Sub(run.At) < cutSeen):
		// Until an inventory taken since finds the server in order: the last one
		// may date from before the cut, and show the update itself.
		return whyInterrupted
	case up != "" && now.Sub(at) <= inventoryFresh && (run == nil || at.After(run.At)):
		// An inventory older than the end of the last update still shows it.
		return up
	}
	switch {
	case !check.Available():
		return whyNone
	case !set.Network:
		return whyNetwork
	}
	return ""
}

// leftBetween: the update stopped without its end, or could not even be undone.
func leftBetween(run *updates.Run) bool {
	return run != nil && (run.State == updates.RunInterrupted || run.Inconsistent)
}

// upgradeSeen: what root saw in its last inventory, and when. Without one,
// nothing is held back: root checks again before it does anything.
func (s *server) upgradeSeen(r *http.Request) (why string, at time.Time) {
	if s.d.InventoryPath == "" {
		return "", at
	}
	snap, _, err := inventory.Read(s.d.InventoryPath)
	switch {
	case err != nil: // GET /api/v1/server/inventory logs it
		return "", at
	case snap.Upgrade == nil:
		return "", snap.At
	case snap.Upgrade.Phase == inventory.UpgradeRunning:
		return whyRunning, snap.At
	}
	return whyInterrupted, snap.At
}

// updatesRun returns the last update started from the console, as it must be
// shown, forgets the pending request once it has its result or was never picked
// up, and says whether one is waiting or running. Call under mu.
func (s *server) updatesRun(r *http.Request, now time.Time) (*updates.Run, bool) {
	src := s.d.Updates
	run := s.readRun(r)
	if run != nil && run.State == updates.RunRunning && src.ServiceActive != nil && !src.ServiceActive(r.Context()) {
		// The service may have written its result and stopped since the read.
		if run = s.readRun(r); run != nil {
			seen := run.Seen(false)
			run = &seen
		}
	}
	running := run != nil && run.State == updates.RunRunning
	if src.pendingID != "" {
		answered := run != nil && run.ID == src.pendingID && !running
		lost := (run == nil || run.ID != src.pendingID) && now.Sub(src.pendingAt) >= updatesPendingFor
		if answered || lost {
			src.pendingID, src.pendingAt = "", time.Time{}
		}
	}
	return run, running || src.pendingID != ""
}

func (s *server) readRun(r *http.Request) *updates.Run {
	run, ok, err := updates.ReadRun(s.d.Updates.Files)
	if err != nil {
		s.log.Error("internal error", "method", r.Method, "path", r.URL.Path,
			"step", "updates_run_read", "cause", updatesCause(err))
	}
	if err != nil || !ok {
		return nil
	}
	return &run
}

// postUpdatesInstall drops the request for the version the page showed. Root
// checks everything again: this only answers at once what it would refuse.
func (s *server) postUpdatesInstall(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, updates.MaxRequestSize)
	var in struct {
		Version string `json:"version"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(&in)
	if err == nil {
		if _, terr := dec.Token(); !errors.Is(terr, io.EOF) {
			err = errors.New("extra text")
		}
	}
	if err != nil || !release.Published(in.Version) {
		writeError(w, http.StatusBadRequest, codePoolInvalid, "Invalid request.")
		return
	}

	src := s.d.Updates
	set, serr := src.Settings()
	st, _ := updates.ReadState(src.Files) // none: no version is known, refused below
	src.mu.Lock()
	defer src.mu.Unlock()
	now := src.Now().UTC().Round(0)
	run, busy := s.updatesRun(r, now)
	check := st.Sanitized().Basalith.WithInstalled(src.Installed)
	switch why := s.whyNot(r, check, set, serr != nil, run, busy, now); {
	case busy:
		writeError(w, http.StatusConflict, codeUpdatePending, "An update is already in progress.")
		return
	case why == whyRunning:
		writeError(w, http.StatusConflict, codeUpdateUnavailable, "Another Basalith command is changing the server: try again in a minute.")
		return
	case why == whyInterrupted:
		writeError(w, http.StatusConflict, codeUpdateUnavailable, "An earlier update was interrupted: run sudo basalith status on the server.")
		return
	case why != "" || in.Version != check.Latest:
		writeError(w, http.StatusConflict, codeUpdateUnavailable, "This version is no longer the one to install: reload the page.")
		return
	}
	id, err := newRequestID()
	if err != nil {
		writeInternal(w, r, s.log, "updates_install_id", err)
		return
	}
	data, err := json.Marshal(updates.InstallRequest{ID: id, At: now, Version: in.Version})
	if err == nil {
		err = depositRequest(src.Files, updates.RequestTempDir, updates.RequestDir, id, data)
	}
	if err != nil {
		s.log.Error("internal error", "method", r.Method, "path", r.URL.Path,
			"step", "updates_install_write", "cause", fileCause(err))
		writeError(w, http.StatusInternalServerError, codeInternal, msgInternal)
		return
	}
	src.pendingID, src.pendingAt = id, now
	writeJSON(w, http.StatusAccepted, map[string]string{"id": id})
}
