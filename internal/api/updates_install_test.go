package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
)

const (
	updatesInstallRoute = "/api/v1/server/updates/install"
	installBody         = `{"version":"v1.4.3"}`
	runID               = "0123456789abcdef0123456789abcdef"
)

var installedComponents = release.Components{
	release.ComponentPostgres:  {Version: "18.6", Image: "sha256:a"},
	release.ComponentPgBouncer: {Version: "1.24.1", Image: "pgb-1"},
	release.ComponentValkey:    {Version: "9.2.1", Image: "sha256:v"},
}

// installEnv: v1.4.1 in place, v1.4.3 available.
type installEnv struct {
	*pEnv
	t      *testing.T
	files  system.Files
	clock  *fakeClock
	set    UpdatesSettings
	active bool
	// onActive runs when the state of the service is read.
	onActive func()
}

func newInstallEnv(t *testing.T) *installEnv {
	t.Helper()
	pe, files := newUpdatesEnv(t)
	e := &installEnv{pEnv: pe, t: t, files: files, active: true, clock: &fakeClock{t: time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)},
		set: UpdatesSettings{ModuleOn: true, Network: true, CacheOn: true, Hour: "04:00"}}
	require.NoError(t, os.MkdirAll(filepath.Join(files.Root, updates.RequestDir), 0o755))
	src := e.srv.d.Updates
	src.Components, src.Now = installedComponents, e.clock.now
	src.Settings = func() (UpdatesSettings, error) { return e.set, nil }
	src.ServiceActive = func(context.Context) bool {
		if e.onActive != nil {
			e.onActive()
		}
		return e.active
	}
	e.srv.d.PoolMode = func() string { return "transaction" }
	e.srv.d.InventoryPath = filepath.Join(files.Root, "inventory.json")
	e.latest("v1.4.3", release.Components{
		release.ComponentPostgres:  {Version: "18.7", Image: "sha256:b"},
		release.ComponentPgBouncer: {Version: "1.24.1", Image: "pgb-1"},
		release.ComponentValkey:    {Version: "9.2.1", Image: "sha256:w"},
	})
	return e
}

func (e *installEnv) latest(v string, c release.Components) {
	writeUpdatesState(e.t, e.files, updates.State{CheckedAt: e.clock.now(),
		Basalith: updates.BasalithCheck{Status: updates.StatusOK, Installed: "v1.4.1", Latest: v, Components: c}})
}

func (e *installEnv) inventory(phase string, age time.Duration) {
	e.t.Helper()
	s := inventory.Snapshot{At: e.clock.now().Add(-age)}
	if phase != "" {
		s.Upgrade = &inventory.Upgrade{Phase: phase}
	}
	raw, err := json.Marshal(s)
	require.NoError(e.t, err)
	require.NoError(e.t, os.WriteFile(e.srv.d.InventoryPath, raw, 0o644))
}

func (e *installEnv) run(state string, change ...func(*updates.Run)) {
	e.t.Helper()
	r := updates.Run{ID: runID, From: "v1.4.1", Version: "v1.4.3", State: state,
		Step: "backup", Started: e.clock.now().Add(-90 * time.Second), At: e.clock.now()}
	for _, f := range change {
		f(&r)
	}
	require.NoError(e.t, updates.WriteRun(e.files, r))
}

// cut is an update whose service stopped without a result.
func (e *installEnv) cut() {
	e.t.Helper()
	e.run(updates.RunRunning)
	e.active = false
}

type installView struct {
	Components []updates.Change `json:"components"`
	PoolMode   string           `json:"poolMode"`
	Install    updatesOffer     `json:"install"`
	Run        *updatesRun      `json:"run"`
	Pending    *string          `json:"pending"`
}

func (e *installEnv) get() installView {
	e.t.Helper()
	w := e.call("GET", updatesRoute, "")
	require.Equal(e.t, http.StatusOK, w.Code, w.Body.String())
	var v installView
	require.NoError(e.t, json.Unmarshal(w.Body.Bytes(), &v))
	return v
}

func (e *installEnv) dropped() []string {
	e.t.Helper()
	names, err := e.files.ReadDir(updates.RequestDir)
	require.NoError(e.t, err)
	return names
}

func TestUpdatesInstall_View(t *testing.T) {
	e := newInstallEnv(t)
	v := e.get()
	assert.Equal(t, updatesOffer{Ready: true}, v.Install)
	assert.Equal(t, "transaction", v.PoolMode)
	assert.Equal(t, []updates.Change{
		{Name: "postgres", Installed: "18.6", Latest: "18.7", Kind: updates.ChangeNew},
		{Name: "pgbouncer", Installed: "1.24.1", Latest: "1.24.1", Kind: updates.ChangeNone},
		{Name: "valkey", Installed: "9.2.1", Latest: "9.2.1", Kind: updates.ChangeRebuilt},
	}, v.Components)
	assert.Nil(t, v.Run)
	assert.Nil(t, v.Pending)

	e.set.CacheOn = false
	assert.Len(t, e.get().Components, 2, "no cache on this server")
}

// Nothing newer, or a version that does not list its images: the versions in
// place are there all the same.
func TestUpdatesInstall_Components(t *testing.T) {
	e := newInstallEnv(t)
	e.latest("v1.4.3", nil)
	v := e.get()
	assert.True(t, v.Install.Ready)
	assert.Equal(t, updates.Change{Name: "postgres", Installed: "18.6", Kind: updates.ChangeUnknown}, v.Components[0])

	e.latest("v1.4.1", nil)
	assert.Equal(t, updates.Change{Name: "postgres", Installed: "18.6", Latest: "18.6", Kind: updates.ChangeNone}, e.get().Components[0])
	require.NoError(t, os.Remove(filepath.Join(e.files.Root, updates.StatePath)))
	assert.Len(t, e.get().Components, 3, "never checked")
}

func TestUpdatesInstall_WhyNot(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(e *installEnv)
		why    string
		status int // of a POST
	}{
		"ready":             {func(*installEnv) {}, "", http.StatusAccepted},
		"nothing newer":     {func(e *installEnv) { e.latest("v1.4.1", nil) }, "none", http.StatusConflict},
		"development build": {func(e *installEnv) { e.srv.d.Updates.Installed = "968a6b80" }, "unpublished", http.StatusConflict},
		"network off":       {func(e *installEnv) { e.set.Network = false }, "network", http.StatusConflict},
		"settings unreadable": {func(e *installEnv) {
			e.srv.d.Updates.Settings = func() (UpdatesSettings, error) { return UpdatesSettings{}, fs.ErrPermission }
		}, "settings", http.StatusConflict},
		"another command":          {func(e *installEnv) { e.inventory("running", 0) }, "running", http.StatusConflict},
		"update cut":               {func(e *installEnv) { e.inventory("interrupted", 0) }, "interrupted", http.StatusConflict},
		"state unreadable":         {func(e *installEnv) { e.inventory("unknown", 0) }, "interrupted", http.StatusConflict},
		"nothing in the inventory": {func(e *installEnv) { e.inventory("", 0) }, "", http.StatusAccepted},
		"inventory too old":        {func(e *installEnv) { e.inventory("running", 10*time.Minute) }, "", http.StatusAccepted},
		"inventory older than the end of the last update": {func(e *installEnv) { e.inventory("running", time.Minute); e.run(updates.RunFailed) }, "", http.StatusAccepted},
		"running":    {func(e *installEnv) { e.run(updates.RunRunning) }, "running", http.StatusConflict},
		"module off": {func(e *installEnv) { e.set.ModuleOn = false }, "", http.StatusAccepted},
		// Cut short: the inventories taken during the update say "running", the
		// last ones before a power cut are old, and the binary in place may
		// already be the new one. Only an inventory taken since can clear it.
		"run was cut":                               {func(e *installEnv) { e.cut() }, "interrupted", http.StatusConflict},
		"run was cut, seen running":                 {func(e *installEnv) { e.cut(); e.inventory("running", 0) }, "interrupted", http.StatusConflict},
		"run was cut, old inventory":                {func(e *installEnv) { e.cut(); e.clock.advance(10 * time.Minute); e.inventory("running", 9*time.Minute) }, "interrupted", http.StatusConflict},
		"run was cut, inventory before it":          {func(e *installEnv) { e.cut(); e.inventory("", time.Minute) }, "interrupted", http.StatusConflict},
		"run was cut, nothing newer":                {func(e *installEnv) { e.cut(); e.inventory("running", 0); e.latest("v1.4.1", nil) }, "interrupted", http.StatusConflict},
		"run was cut, back in order":                {func(e *installEnv) { e.cut(); e.clock.advance(time.Minute); e.inventory("", 0) }, "", http.StatusAccepted},
		"run was cut long ago, another command now": {func(e *installEnv) { e.cut(); e.clock.advance(24 * time.Hour); e.inventory("running", 0) }, "running", http.StatusConflict},
		"rollback failed too": {func(e *installEnv) {
			e.run(updates.RunFailed, func(r *updates.Run) { r.Inconsistent = true })
			e.inventory("running", 0)
		}, "interrupted", http.StatusConflict},
		"last refused": {func(e *installEnv) { e.run(updates.RunRefused) }, "", http.StatusAccepted},
	} {
		t.Run(name, func(t *testing.T) {
			e := newInstallEnv(t)
			c.set(e)
			assert.Equal(t, updatesOffer{Ready: c.why == "", Why: c.why}, e.get().Install)
			w := e.call("POST", updatesInstallRoute, installBody)
			assert.Equal(t, c.status, w.Code, w.Body.String())
			if c.status != http.StatusAccepted {
				assert.Empty(t, e.dropped())
			}
		})
	}
}

func TestUpdatesInstall_Run(t *testing.T) {
	e := newInstallEnv(t)
	e.run(updates.RunRunning)
	e.clock.advance(10 * time.Second)
	v := e.get()
	require.NotNil(t, v.Run)
	assert.Equal(t, updates.RunRunning, v.Run.State)
	assert.Equal(t, "backup", v.Run.Step)
	assert.EqualValues(t, 100, v.Run.ElapsedSeconds, "by the clock of the server")

	e.active = false
	assert.Equal(t, updates.RunInterrupted, e.get().Run.State)
	// The service writes its result, then stops: between the two reads.
	e.onActive = func() { e.run(updates.RunInstalled) }
	v = e.get()
	assert.Equal(t, updates.RunInstalled, v.Run.State)
	assert.EqualValues(t, 90, v.Run.ElapsedSeconds)
}

// The attempt written before the update is only shown once it was cut: while
// the update runs, the page follows it.
func TestUpdatesInstall_AttemptOfTheRunningUpdate(t *testing.T) {
	e := newInstallEnv(t)
	e.run(updates.RunRunning)
	older := updates.Attempt{At: e.clock.now().Add(-time.Hour), Version: "v1.4.3", Result: updates.ResultFailed, Source: updates.SourceConsole, Reason: "older"}
	require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{older,
		{At: e.clock.now().Add(-90 * time.Second), Version: "v1.4.3", Result: updates.ResultFailed, Source: updates.SourceConsole, Reason: "interrupted"}}))
	reasons := func() (out []string) {
		w := e.call("GET", updatesRoute, "")
		var v struct {
			Attempts []updatesAttempt `json:"attempts"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &v))
		for _, a := range v.Attempts {
			out = append(out, a.Reason)
		}
		return out
	}
	assert.Equal(t, []string{"older"}, reasons())
	e.active = false
	assert.Equal(t, []string{"interrupted", "older"}, reasons())
}

func TestUpdatesInstall_Post(t *testing.T) {
	e := newInstallEnv(t)
	w := e.call("POST", updatesInstallRoute, installBody)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var got struct{ ID string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, []string{got.ID + ".json"}, e.dropped())
	p := filepath.Join(e.files.Root, updates.RequestDir, got.ID+".json")
	raw, err := os.ReadFile(p)
	require.NoError(t, err)
	req, err := updates.ParseInstallRequest(raw, e.clock.now())
	require.NoError(t, err)
	assert.Equal(t, updates.InstallRequest{ID: got.ID, At: e.clock.now(), Version: "v1.4.3"}, req)
	fi, err := os.Stat(p)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o600), fi.Mode().Perm())
	require.NotNil(t, e.get().Pending)
	assert.Equal(t, got.ID, *e.get().Pending)

	// One at a time, until its result, or until nobody picked it up.
	expectError(t, e.call("POST", updatesInstallRoute, installBody), http.StatusConflict, codeUpdatePending)
	e.clock.advance(updatesPendingFor - time.Second)
	assert.NotNil(t, e.get().Pending)
	e.clock.advance(time.Second)
	assert.Nil(t, e.get().Pending)
	w = e.call("POST", updatesInstallRoute, installBody)
	require.Equal(t, http.StatusAccepted, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NoError(t, updates.WriteRun(e.files, updates.Run{ID: got.ID, Version: "v1.4.3", State: updates.RunRefused, Started: e.clock.now(), At: e.clock.now()}))
	assert.Nil(t, e.get().Pending)
}

func TestUpdatesInstall_PostRefused(t *testing.T) {
	e := newInstallEnv(t)
	for _, body := range []string{"", "{", `{"version":"latest"}`, `{"version":"v1.4.3","allowDowngrade":true}`, installBody + "{}",
		`{"version":"v1.4.3` + strings.Repeat(" ", 2000) + `"}`} {
		expectError(t, e.call("POST", updatesInstallRoute, body), http.StatusBadRequest, codePoolInvalid)
	}
	for _, v := range []string{"v1.4.4", "v1.4.0", "v1.4.1"} {
		expectError(t, e.call("POST", updatesInstallRoute, `{"version":"`+v+`"}`), http.StatusConflict, codeUpdateUnavailable)
	}
	assert.Empty(t, e.dropped())

	require.NoError(t, os.RemoveAll(filepath.Join(e.files.Root, updates.RequestDir)))
	expectError(t, e.call("POST", updatesInstallRoute, installBody), http.StatusInternalServerError, codeInternal)
	assert.Nil(t, e.get().Pending, "nothing waits: it was not dropped")
}

func TestUpdatesInstall_SessionAndCSRF(t *testing.T) {
	e := newInstallEnv(t)
	assert.Equal(t, http.StatusUnauthorized, e.do(newReq("POST", updatesInstallRoute, installBody)).Code)
	r := newReq("POST", updatesInstallRoute, installBody)
	r.AddCookie(e.cookie)
	expectError(t, e.do(r), http.StatusForbidden, codeCSRF)
	assert.Empty(t, e.dropped())
}
