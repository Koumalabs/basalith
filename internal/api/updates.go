package api

import (
	"errors"
	"io/fs"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/updates"
)

// updatesAttemptsShown: attempts returned to the console, the most recent.
const updatesAttemptsShown = 20

// UpdatesSource: where the console reads the updates (files written by
// "updates check" and "updates apply", 0640 root:basalith) and what it
// knows about the binary in place.
type UpdatesSource struct {
	Files updates.Reader // system.Files{} en production
	// Installed: version of the binary in place; Embedded: the Postgres it
	// embeds. The file carries those of the last check.
	Installed, Embedded string
	// Settings rereads the settings on every request: "module disable
	// updates" or another slot do not restart the console.
	Settings func() (UpdatesSettings, error)
}

// UpdatesSettings: updates settings read from basalith.conf.
type UpdatesSettings struct {
	ModuleOn bool   // updates module active
	Network  bool   // BASALITH_UPDATES_NETWORK
	Hour     string // slot HH:MM, server time
	// AutoReboot: BASALITH_UPDATES_REBOOT. Shown only: the console never
	// changes it (sudo basalith updates auto-reboot on|off).
	AutoReboot bool
}

// updatesAttempt: an attempt, as the console shows it (reason already
// cleaned and bounded by updates.ReadAttempts).
type updatesAttempt struct {
	At              time.Time `json:"at"`
	Version         string    `json:"version,omitempty"`
	Result          string    `json:"result"`
	Reason          string    `json:"reason,omitempty"`
	DowntimeSeconds int       `json:"downtimeSeconds,omitempty"`
	// Held: the requests waited during DowntimeSeconds, none was refused.
	Held     bool     `json:"held,omitempty"`
	Packages []string `json:"packages,omitempty"`
	// RebootRefused: automatic reboot refused (updates.Attempt.RebootRefused).
	RebootRefused bool `json:"rebootRefused,omitempty"`
}

type updatesBody struct {
	State    *updates.State   `json:"state"` // nil: not checked yet
	Attempts []updatesAttempt `json:"attempts"`
	// AttemptsUnreadable: history unreadable; the state is still returned (the
	// security banner must not disappear because of it).
	AttemptsUnreadable bool `json:"attemptsUnreadable"`
	// Auto: security updates apply by themselves (module active
	// and network allowed). Network: BASALITH_UPDATES_NETWORK. Settings unreadable
	// (SettingsUnreadable): everything is false.
	Auto               bool   `json:"auto"`
	Network            bool   `json:"network"`
	AutoReboot         bool   `json:"autoReboot"`
	Hour               string `json:"hour"`
	SettingsUnreadable bool   `json:"settingsUnreadable"`
	// Build: the commit of a binary that is not a published version (built
	// from the repository), shown instead of "unknown"; never compared.
	Build string `json:"build,omitempty"`
}

// devBuildRe: a commit as buildinfo.Version gives it for an unpublished
// build (git describe --always --dirty).
var devBuildRe = regexp.MustCompile(`^[0-9a-f]{7,40}(-dirty)?$`)

func (s *server) registerUpdates(mux *http.ServeMux) {
	if s.d.Updates == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/server/updates", s.getUpdates)
}

// getUpdates returns the updates state, reviewed for the binary in place, and the
// last automatic attempts. State file absent: state null; unreadable: 500,
// cause in the log, never the content. History
// unreadable: attempts empty and attemptsUnreadable, cause in the log.
func (s *server) getUpdates(w http.ResponseWriter, r *http.Request) {
	src := s.d.Updates
	body := updatesBody{Attempts: []updatesAttempt{}}
	set, err := src.Settings()
	if err != nil {
		s.log.Error("internal error", "method", r.Method, "path", r.URL.Path,
			"step", "updates_settings_read", "cause", updatesCause(err))
		body.SettingsUnreadable = true
	} else {
		body.Auto, body.Network, body.Hour = set.ModuleOn && set.Network, set.Network, set.Hour
		body.AutoReboot = set.AutoReboot
	}

	st, err := updates.ReadState(src.Files)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		s.updatesError(w, r, err)
		return
	default:
		installed := ""
		if release.Published(src.Installed) {
			installed = src.Installed
		} else if devBuildRe.MatchString(src.Installed) {
			body.Build = src.Installed
		}
		st = st.Sanitized().ForBinary(installed, src.Embedded)
		body.State = &st
	}

	as, err := updates.ReadAttempts(src.Files)
	if err != nil {
		s.log.Error("internal error", "method", r.Method, "path", r.URL.Path,
			"step", "updates_attempts_read", "cause", updatesCause(err))
		body.AttemptsUnreadable = true
		as = nil
	}
	// The file goes from the oldest to the most recent; prune may keep
	// old entries in it: sort by date, the most recent first.
	slices.SortStableFunc(as, func(a, b updates.Attempt) int { return b.At.Compare(a.At) })
	for _, a := range as[:min(len(as), updatesAttemptsShown)] {
		body.Attempts = append(body.Attempts, updatesAttempt{
			At: a.At, Version: a.Version, Result: a.Result, Reason: a.Reason,
			DowntimeSeconds: a.DowntimeSeconds, Held: a.Held, Packages: a.Packages, RebootRefused: a.RebootRefused(),
		})
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *server) updatesError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("internal error", "method", r.Method, "path", r.URL.Path,
		"step", "updates_read", "cause", updatesCause(err))
	writeError(w, http.StatusInternalServerError, codeInternal, msgInternal)
}

// updatesCause names the cause without copying the file's content: only an
// access error (PathError) gives the system's detail.
func updatesCause(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Op + ": " + pe.Err.Error()
	}
	return "unreadable content"
}
