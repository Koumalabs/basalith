package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
)

const updatesRoute = "/api/v1/server/updates"

func newUpdatesEnv(t *testing.T) (*pEnv, system.Files) {
	t.Helper()
	e := newPEnv(t)
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	files := system.Files{Root: root}
	e.srv.d.Updates = &UpdatesSource{Files: files, Installed: "v1.4.1", Embedded: "18.6", Now: time.Now,
		Settings: func() (UpdatesSettings, error) {
			return UpdatesSettings{ModuleOn: true, Network: true, Hour: "04:00"}, nil
		}}
	e.h = e.srv.handler()
	return e, files
}

func writeUpdatesState(t *testing.T, files system.Files, s updates.State) {
	t.Helper()
	require.NoError(t, updates.WriteState(files, s))
}

type updatesResp struct {
	State    *updates.State `json:"state"`
	Attempts []struct {
		At              time.Time `json:"at"`
		Version         string    `json:"version"`
		Result          string    `json:"result"`
		Reason          string    `json:"reason"`
		DowntimeSeconds int       `json:"downtimeSeconds"`
		Held            bool      `json:"held"`
		Packages        []string  `json:"packages"`
		RebootRefused   bool      `json:"rebootRefused"`
	} `json:"attempts"`
	Auto  bool   `json:"auto"`
	Hour  string `json:"hour"`
	Build string `json:"build"`
}

func getUpdates(t *testing.T, e *pEnv) (updatesResp, *http.Response) {
	t.Helper()
	w := e.call("GET", updatesRoute, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got updatesResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	return got, w.Result()
}

func TestGetUpdates_RequiresSession(t *testing.T) {
	e, _ := newUpdatesEnv(t)
	w := e.do(newReq("GET", updatesRoute, ""))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestGetUpdates_AbsentWithoutSource(t *testing.T) {
	e := newPEnv(t)
	w := e.call("GET", updatesRoute, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "Unknown route")
}

// Not checked yet: 200 with state null, not 404.
func TestGetUpdates_NoFile(t *testing.T) {
	e, _ := newUpdatesEnv(t)
	w := e.call("GET", updatesRoute, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.JSONEq(t, `{"state":null,"attempts":[],"attemptsUnreadable":false,"auto":true,"network":true,"autoReboot":false,"hour":"04:00","settingsUnreadable":false,"components":[{"name":"postgres","installed":"","kind":"unknown"},{"name":"pgbouncer","installed":"","kind":"unknown"}],"install":{"ready":false,"why":"none"},"run":null,"pending":null}`, w.Body.String())
}

func TestGetUpdates_Content(t *testing.T) {
	e, files := newUpdatesEnv(t)
	checked := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	writeUpdatesState(t, files, updates.State{CheckedAt: checked,
		Basalith: updates.BasalithCheck{Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "v1.4.3",
			SecuritySince: "v1.4.2", Postgres: "18.7", Summary: "Postgres 18.7: fixes a flaw", Security: true},
		Postgres: updates.PostgresCheck{Status: updates.StatusOK, Embedded: "18.6", Upstream: "18.6"},
		Reboot:   updates.RebootCheck{Required: true, Since: checked.Add(-72 * time.Hour), Packages: []string{"libc6"}},
		Ubuntu:   updates.UbuntuCheck{Status: updates.StatusOK, Unattended: true},
	})
	var as []updates.Attempt
	for i := range 30 {
		as = append(as, updates.Attempt{At: checked.Add(time.Duration(i-40) * time.Hour), Version: "v1.4.3", Result: updates.ResultBlocked, Reason: fmt.Sprintf("attempt %d", i)})
	}
	as = append(as, updates.Attempt{At: checked.Add(-2 * time.Minute), Version: "v1.4.3", Result: updates.ResultInstalled, DowntimeSeconds: 6, Held: true, Consumed: true})
	as = append(as, updates.Attempt{At: checked.Add(-time.Minute), Result: updates.ResultBlocked, Reason: "the restart did not help: libc6", Packages: []string{"libc6"}})
	require.NoError(t, updates.WriteAttempts(files, as))

	got, res := getUpdates(t, e)
	assert.Equal(t, "no-store", res.Header.Get("Cache-Control"))
	require.NotNil(t, got.State)
	assert.Equal(t, checked, got.State.CheckedAt)
	assert.True(t, got.State.Basalith.Security)
	assert.Equal(t, "v1.4.3", got.State.Basalith.Latest)
	assert.Equal(t, "Postgres 18.7: fixes a flaw", got.State.Basalith.Summary)
	assert.True(t, got.State.Reboot.Required)
	assert.True(t, got.Auto)
	assert.Equal(t, "04:00", got.Hour)
	// The last 20, the most recent first.
	require.Len(t, got.Attempts, 20)
	assert.True(t, got.Attempts[0].RebootRefused)
	assert.Equal(t, []string{"libc6"}, got.Attempts[0].Packages)
	// The requests waited during the update: held is passed on.
	assert.Equal(t, 6, got.Attempts[1].DowntimeSeconds)
	assert.True(t, got.Attempts[1].Held)
	assert.Equal(t, "attempt 29", got.Attempts[2].Reason)
	assert.Equal(t, "attempt 12", got.Attempts[19].Reason)
	assert.False(t, got.Attempts[1].RebootRefused)
}

// Right after "sudo basalith upgrade", the file still carries the old
// version: the console reviews it for the binary in place (no stale
// banner).
func TestGetUpdates_ForBinary(t *testing.T) {
	e, files := newUpdatesEnv(t)
	e.srv.d.Updates.Installed = "v1.4.3"
	e.srv.d.Updates.Embedded = "18.7"
	writeUpdatesState(t, files, updates.State{CheckedAt: time.Now().UTC(),
		Basalith: updates.BasalithCheck{Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "v1.4.3",
			SecuritySince: "v1.4.2", Postgres: "18.7", Security: true},
		Postgres: updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7",
			EOL: time.Now().AddDate(4, 0, 0).UTC(), Detail: "Postgres 18.7 is out"},
	})
	got, _ := getUpdates(t, e)
	require.NotNil(t, got.State)
	assert.False(t, got.State.Basalith.Security)
	assert.Equal(t, updates.StatusOK, got.State.Basalith.Status)
	assert.Equal(t, "v1.4.3", got.State.Basalith.Installed)
	assert.Equal(t, updates.StatusOK, got.State.Postgres.Status)
	assert.Equal(t, "18.7", got.State.Postgres.Embedded)
}

// A binary built from a commit is not a published version: the state
// keeps no installed version (nothing to compare), and the console gets
// the commit to show instead of "unknown". Anything else is not shown.
func TestGetUpdates_DevBuild(t *testing.T) {
	for _, tc := range []struct{ installed, build, stateInstalled string }{
		{"9d28bb9-dirty", "9d28bb9-dirty", ""},
		{"9d28bb9", "9d28bb9", ""},
		{"v1.4.3", "", "v1.4.3"},
		{"<script>", "", ""},
		{"9D28BB9", "", ""},
		{"9d28", "", ""},
	} {
		t.Run(tc.installed, func(t *testing.T) {
			e, files := newUpdatesEnv(t)
			e.srv.d.Updates.Installed = tc.installed
			writeUpdatesState(t, files, updates.State{CheckedAt: time.Now().UTC(),
				Basalith: updates.BasalithCheck{Status: updates.StatusNotConfigured, Installed: tc.installed}})
			got, _ := getUpdates(t, e)
			require.NotNil(t, got.State)
			assert.Equal(t, tc.build, got.Build)
			assert.Equal(t, tc.stateInstalled, got.State.Basalith.Installed)
		})
	}
}

// A hand-edited file: invalid fields emptied, texts cleaned.
func TestGetUpdates_Sanitized(t *testing.T) {
	e, files := newUpdatesEnv(t)
	writeUpdatesState(t, files, updates.State{CheckedAt: time.Now().UTC(),
		Basalith: updates.BasalithCheck{Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "<script>",
			Security: true, Summary: "a\x1b[31mb"},
	})
	w := e.call("GET", updatesRoute, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "script>")
	assert.NotContains(t, w.Body.String(), `\u001b`)
	var got updatesResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.False(t, got.State.Basalith.Security)
}

func TestGetUpdates_Corrupt(t *testing.T) {
	e, files := newUpdatesEnv(t)
	writeUpdatesState(t, files, updates.State{CheckedAt: time.Now().UTC()})
	require.NoError(t, os.WriteFile(filepath.Join(files.Root, updates.StatePath), []byte(`{"x":"SECRET-CONTENT-42", oops`), 0o640))
	w := e.call("GET", updatesRoute, "")
	expectError(t, w, http.StatusInternalServerError, "internal")
	assert.NotContains(t, w.Body.String(), "SECRET-CONTENT-42")
	assert.Contains(t, e.log.String(), "step=updates_read")
	assert.NotContains(t, e.log.String(), "SECRET-CONTENT-42")
}

// Unreadable history: the state is still returned (the security banner does not
// disappear), attempts empty and attemptsUnreadable; cause in the log.
func TestGetUpdates_AttemptsUnreadable(t *testing.T) {
	e, files := newUpdatesEnv(t)
	writeUpdatesState(t, files, updates.State{CheckedAt: time.Now().UTC(),
		Basalith: updates.BasalithCheck{Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "v1.4.3", SecuritySince: "v1.4.2", Security: true}})
	require.NoError(t, os.WriteFile(filepath.Join(files.Root, updates.AttemptsPath), []byte(`{"x":"SECRET-CONTENT-42", oops`), 0o640))
	w := e.call("GET", updatesRoute, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "SECRET-CONTENT-42")
	var got struct {
		State              *updates.State  `json:"state"`
		Attempts           json.RawMessage `json:"attempts"`
		AttemptsUnreadable bool            `json:"attemptsUnreadable"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.State)
	assert.True(t, got.State.Basalith.Security)
	assert.JSONEq(t, `[]`, string(got.Attempts))
	assert.True(t, got.AttemptsUnreadable)
	assert.Contains(t, e.log.String(), "step=updates_attempts_read")
	assert.NotContains(t, e.log.String(), "SECRET-CONTENT-42")
}

// A real access error (file unreadable for the console): 500, cause
// in the log.
func TestGetUpdates_Unreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	e, files := newUpdatesEnv(t)
	writeUpdatesState(t, files, updates.State{CheckedAt: time.Now().UTC()})
	require.NoError(t, os.Chmod(filepath.Join(files.Root, updates.StatePath), 0o000))
	expectError(t, e.call("GET", updatesRoute, ""), http.StatusInternalServerError, "internal")
	assert.Contains(t, e.log.String(), "permission denied")
}

// The settings are reread on every request: "module disable
// updates" does not restart the console.
func TestGetUpdates_SettingsReadEachRequest(t *testing.T) {
	e, _ := newUpdatesEnv(t)
	cur := UpdatesSettings{ModuleOn: true, Network: true, Hour: "04:00"}
	e.srv.d.Updates.Settings = func() (UpdatesSettings, error) { return cur, nil }
	type flags struct {
		Auto    bool   `json:"auto"`
		Network bool   `json:"network"`
		Hour    string `json:"hour"`
		Reboot  bool   `json:"autoReboot"`
	}
	get := func() flags {
		w := e.call("GET", updatesRoute, "")
		require.Equal(t, http.StatusOK, w.Code)
		var f flags
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &f))
		return f
	}
	assert.Equal(t, flags{true, true, "04:00", false}, get())
	cur = UpdatesSettings{ModuleOn: false, Network: true, Hour: "05:30"}
	assert.Equal(t, flags{false, true, "05:30", false}, get())
	cur = UpdatesSettings{ModuleOn: true, Network: false, Hour: "05:30"}
	assert.Equal(t, flags{false, false, "05:30", false}, get())
	cur = UpdatesSettings{ModuleOn: true, Network: true, Hour: "04:00", AutoReboot: true}
	assert.Equal(t, flags{true, true, "04:00", true}, get())
}

// Unreadable settings: auto false, said by settingsUnreadable; cause in the
// log; the state is still returned.
func TestGetUpdates_SettingsUnreadable(t *testing.T) {
	e, files := newUpdatesEnv(t)
	writeUpdatesState(t, files, updates.State{CheckedAt: time.Now().UTC()})
	e.srv.d.Updates.Settings = func() (UpdatesSettings, error) {
		return UpdatesSettings{}, errors.New("basalith.conf: line 3: expected KEY=value")
	}
	w := e.call("GET", updatesRoute, "")
	require.Equal(t, http.StatusOK, w.Code)
	var got struct {
		State              *updates.State `json:"state"`
		Auto               bool           `json:"auto"`
		SettingsUnreadable bool           `json:"settingsUnreadable"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.NotNil(t, got.State)
	assert.False(t, got.Auto)
	assert.True(t, got.SettingsUnreadable)
	assert.Contains(t, e.log.String(), "step=updates_settings_read")
}
