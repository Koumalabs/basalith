package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostinfo"
	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/store"
)

type fakeProjects struct {
	mu       sync.Mutex
	calls    []string
	projects []engine.ProjectInfo
	create   func(string) (engine.Credentials, error)
	reset    func(string) (engine.Credentials, error)
	del      func(string) error
	listErr  error
	// cache operations; nil: success
	addCache    func(string) (engine.CacheCredentials, error)
	removeCache func(string) error
	resetCache  func(string) (engine.CacheCredentials, error)
}

func (f *fakeProjects) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeProjects) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeProjects) Create(_ context.Context, name string, opts engine.CreateOptions) (engine.Credentials, error) {
	if opts.Cache {
		f.record("create " + name + " with cache")
	} else {
		f.record("create " + name)
	}
	if f.create != nil {
		return f.create(name)
	}
	f.projects = append(f.projects, engine.ProjectInfo{Name: name, Cache: opts.Cache})
	c := fakeCreds(name, "S3cret")
	if opts.Cache {
		cc := fakeCacheCreds(name, "C4chePw")
		c.Cache = &cc
	}
	return c, nil
}

func (f *fakeProjects) AddCache(_ context.Context, name string) (engine.CacheCredentials, error) {
	f.record("add-cache " + name)
	if f.addCache != nil {
		return f.addCache(name)
	}
	return fakeCacheCreds(name, "C4chePw"), nil
}

func (f *fakeProjects) RemoveCache(_ context.Context, name string) error {
	f.record("remove-cache " + name)
	if f.removeCache != nil {
		return f.removeCache(name)
	}
	return nil
}

func (f *fakeProjects) ResetCachePassword(_ context.Context, name string) (engine.CacheCredentials, error) {
	f.record("reset-cache " + name)
	if f.resetCache != nil {
		return f.resetCache(name)
	}
	return fakeCacheCreds(name, "N3wC4che"), nil
}

func fakeCacheCreds(name, pw string) engine.CacheCredentials {
	return engine.BuildCacheCredentials(engine.CacheSettings{PublicHost: "db.example.com", Port: 6380}, name, pw)
}

func (f *fakeProjects) List(context.Context) ([]engine.ProjectInfo, error) {
	f.record("list")
	return f.projects, f.listErr
}

func (f *fakeProjects) ResetPassword(_ context.Context, name string) (engine.Credentials, error) {
	f.record("reset " + name)
	if f.reset != nil {
		return f.reset(name)
	}
	return fakeCreds(name, "N3w"), nil
}

func (f *fakeProjects) Delete(_ context.Context, name string) error {
	f.record("delete " + name)
	if f.del != nil {
		return f.del(name)
	}
	return nil
}

func fakeCreds(name, pw string) engine.Credentials {
	return engine.BuildCredentials(engine.Settings{PublicHost: "db.example.com", PoolerPort: 6432, SSLMode: "require"}, name, pw)
}

type fakeServer struct {
	info    engine.ServerInfo
	err     error
	hostErr error
	noCPU   bool   // first sample: CPU not measured yet
	sslMode string // empty: require
}

func (f *fakeServer) Server(context.Context) (engine.ServerInfo, error) { return f.info, f.err }
func (f *fakeServer) Settings() engine.Settings {
	mode := f.sslMode
	if mode == "" {
		mode = "require"
	}
	return engine.Settings{PublicHost: "db.example.com", PoolerPort: 6432, SSLMode: mode}
}
func (f *fakeServer) Host(context.Context) (hostinfo.Snapshot, error) {
	cpu := 12.5
	snap := hostinfo.Snapshot{CPUPercent: &cpu, MemPercent: 40, DiskPercent: 70}
	if f.noCPU {
		snap.CPUPercent = nil
	}
	return snap, f.hostErr
}

type pEnv struct {
	*testEnv
	p      *fakeProjects
	s      *fakeServer
	cookie *http.Cookie
	csrf   string
}

func newPEnv(t *testing.T) *pEnv {
	t.Helper()
	e := newEnv(t)
	p := &fakeProjects{}
	s := &fakeServer{info: engine.ServerInfo{PostgresVersion: "18.6", Connections: 3, MaxConnections: 100}}
	e.srv.d.Projects = p
	e.srv.d.Server = s
	e.srv.d.VercelRegion = "cdg1"
	c, csrf := e.login(t)
	return &pEnv{testEnv: e, p: p, s: s, cookie: c, csrf: csrf}
}

func (e *pEnv) call(method, path, body string) *httptest.ResponseRecorder {
	r := newReq(method, path, body)
	r.AddCookie(e.cookie)
	if method != http.MethodGet {
		r.Header.Set(csrfHeader, e.csrf)
	}
	return e.do(r)
}

func TestCreate_Created(t *testing.T) {
	e := newPEnv(t)
	w := e.call("POST", "/api/v1/projects", `{"name":"app"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var got struct {
		Project    map[string]any `json:"project"`
		Connection struct {
			DatabaseURL   string `json:"databaseUrl"`
			DirectURL     string `json:"directUrl"`
			PasswordShown bool   `json:"passwordShown"`
		} `json:"connection"`
	}
	require.NoError(t, jsonDecode(w, &got))
	assert.True(t, got.Connection.PasswordShown)
	assert.Equal(t, fakeCreds("app", "S3cret").DatabaseURL, got.Connection.DatabaseURL)
	assert.Equal(t, fakeCreds("app", "S3cret").DirectURL, got.Connection.DirectURL)
	assert.Equal(t, "app", got.Project["name"])
	assert.Equal(t, "healthy", got.Project["status"])
}

// F-1: during a pooler port change, creation answers a readable
// cause, not "Internal error".
func TestCreate_PoolerUnreachable(t *testing.T) {
	e := newPEnv(t)
	e.p.create = func(string) (engine.Credentials, error) {
		return engine.Credentials{}, fmt.Errorf("creating project app: adding the PgBouncer alias: %w", engine.ErrPoolerUnreachable)
	}
	w := e.call("POST", "/api/v1/projects", `{"name":"app"}`)
	got := expectError(t, w, http.StatusServiceUnavailable, "pooler_unavailable")
	assert.Equal(t, "The pooler is not answering, maybe because it is changing port: try again in a few seconds. If it lasts, run \"sudo basalith doctor\".", got.Error.Message)
}

func TestCreate_InvalidName(t *testing.T) {
	e := newPEnv(t)
	w := e.call("POST", "/api/v1/projects", `{"name":"Mon-App"}`)
	expectError(t, w, http.StatusBadRequest, "invalid_name")
	assert.Empty(t, e.p.called())
}

func TestInvalidNamePathRoutes(t *testing.T) {
	e := newPEnv(t)
	for _, c := range [][2]string{
		{"GET", "/api/v1/projects/Mon-App"},
		{"GET", "/api/v1/projects/Mon-App/connection"},
		{"POST", "/api/v1/projects/Mon-App/reset-password"},
		{"DELETE", "/api/v1/projects/Mon-App"},
	} {
		body := ""
		if c[0] == "DELETE" {
			body = `{"confirm":"Mon-App"}`
		}
		expectError(t, e.call(c[0], c[1], body), http.StatusBadRequest, "invalid_name")
	}
	assert.Empty(t, e.p.called())
}

func TestErrorsMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
		msg    string
	}{
		{fmt.Errorf("%w: %q", engine.ErrProjectExists, "app"), 409, "project_exists", "Project app already exists."},
		{fmt.Errorf("%w: %q", engine.ErrProjectNotFound, "app"), 404, "project_not_found", "No project app."},
		{fmt.Errorf("%w: %q", engine.ErrNotAProject, "app"), 403, "not_a_project", "app is not a Basalith project."},
		{fmt.Errorf("%w: engine", engine.ErrInvalidName), 400, "invalid_name", "invalid project name: engine"},
	}
	for _, c := range cases {
		e := newPEnv(t)
		e.p.create = func(string) (engine.Credentials, error) { return engine.Credentials{}, c.err }
		w := e.call("POST", "/api/v1/projects", `{"name":"app"}`)
		got := expectError(t, w, c.status, c.code)
		assert.Equal(t, c.msg, got.Error.Message)
	}
}

func TestConnection_NoPassword(t *testing.T) {
	e := newPEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	w := e.call("GET", "/api/v1/projects/app/connection", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct {
		DatabaseURL, DirectURL string
		PasswordShown          bool
	}
	require.NoError(t, jsonDecode(w, &got))
	assert.Contains(t, got.DatabaseURL, ":PASSWORD@")
	assert.Contains(t, got.DirectURL, ":PASSWORD@")
	assert.False(t, got.PasswordShown)

	expectError(t, e.call("GET", "/api/v1/projects/absent/connection", ""), 404, "project_not_found")
}

func TestDelete_ConfirmMismatch(t *testing.T) {
	e := newPEnv(t)
	w := e.call("DELETE", "/api/v1/projects/app", `{"confirm":"other"}`)
	got := expectError(t, w, 400, "confirm_mismatch")
	assert.Equal(t, "The retyped name does not match: nothing was deleted.", got.Error.Message)
	assert.Empty(t, e.p.called())

	w = e.call("DELETE", "/api/v1/projects/app", `{"confirm":"app"}`)
	assert.Equal(t, 204, w.Code)
	assert.Equal(t, []string{"delete app"}, e.p.called())
}

func TestStatus(t *testing.T) {
	for conns, want := range map[int]string{80: "alert", 79: "healthy"} {
		e := newPEnv(t)
		e.p.projects = []engine.ProjectInfo{{Name: "app", Connections: conns}}
		w := e.call("GET", "/api/v1/projects/app", "")
		require.Equal(t, 200, w.Code, w.Body.String())
		var got struct{ Project struct{ Status string } }
		require.NoError(t, jsonDecode(w, &got))
		assert.Equal(t, want, got.Project.Status, "%d connections", conns)
	}
}

func TestGetProject_NotFound(t *testing.T) {
	e := newPEnv(t)
	expectError(t, e.call("GET", "/api/v1/projects/app", ""), 404, "project_not_found")
}

func TestResetPassword_Warning(t *testing.T) {
	e := newPEnv(t)
	e.p.reset = func(string) (engine.Credentials, error) {
		return fakeCreds("app", "N3w"), errors.New("password changed, but: cut failed postgresql://u:secret@h/db")
	}
	w := e.call("POST", "/api/v1/projects/app/reset-password", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct {
		DatabaseURL   string
		PasswordShown bool
		Warning       string
	}
	require.NoError(t, jsonDecode(w, &got))
	assert.True(t, got.PasswordShown)
	assert.Contains(t, got.DatabaseURL, ":N3w@")
	assert.Contains(t, got.Warning, "password changed")
	assert.NotContains(t, got.Warning, "secret")

	e.p.reset = func(string) (engine.Credentials, error) { return engine.Credentials{}, engine.ErrProjectNotFound }
	expectError(t, e.call("POST", "/api/v1/projects/app/reset-password", ""), 404, "project_not_found")
}

// An unknown table count: tables is 0 and tablesUnknown is added;
// the field is absent otherwise (JSON unchanged for existing clients).
func TestList_TablesUnknown(t *testing.T) {
	e := newPEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app", SizeBytes: 5, Connections: 1, TablesUnknown: true}}
	w := e.call("GET", "/api/v1/projects", "")
	require.Equal(t, 200, w.Code)
	assert.JSONEq(t, `{"projects":[{"name":"app","sizeBytes":5,"connections":1,"tables":0,"tablesUnknown":true,"status":"healthy","statusCause":"","statusReason":"","lastBackupAt":null,"cache":false}]}`, w.Body.String())
}

func TestListAndServer(t *testing.T) {
	e := newPEnv(t)
	prev := utcOffsetMinutes
	t.Cleanup(func() { utcOffsetMinutes = prev })
	utcOffsetMinutes = func() int { return 0 }
	e.p.projects = []engine.ProjectInfo{{Name: "app", SizeBytes: 5, Connections: 1, Tables: 2}}
	w := e.call("GET", "/api/v1/projects", "")
	require.Equal(t, 200, w.Code)
	assert.JSONEq(t, `{"projects":[{"name":"app","sizeBytes":5,"connections":1,"tables":2,"status":"healthy","statusCause":"","statusReason":"","lastBackupAt":null,"cache":false}]}`, w.Body.String())

	w = e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code)
	assert.JSONEq(t, `{"publicHost":"db.example.com","poolerPort":6432,"poolerTLS":true,"postgresVersion":"18.6","connections":3,"maxConnections":100,"cpuPercent":12.5,"memPercent":40,"diskPercent":70,"vercelRegion":"cdg1","backupDir":"","backupRetentionDays":0,"backupsEnabled":false,"backupTime":"","utcOffsetMinutes":0,"certificate":{"mode":"","notAfter":null},"cache":null}`, w.Body.String())

	// First sample: CPU unknown (null), the rest measured.
	e.s.noCPU = true
	w = e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), `"cpuPercent":null,"memPercent":40,"diskPercent":70`)
	e.s.noCPU = false

	// SSLMODE=disable: pooler without TLS.
	e.s.sslMode = "disable"
	w = e.call("GET", "/api/v1/server", "")
	assert.Contains(t, w.Body.String(), `"poolerTLS":false`)
	e.s.sslMode = ""

	e.s.hostErr = errors.New("x")
	w = e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), `"cpuPercent":null,"memPercent":null,"diskPercent":null`)
}

// An internal error only logs the step and the SQLSTATE, never its
// text (Postgres copies values into it; a DSN can be in it).
func TestInternalErrorLogsCodeOnly(t *testing.T) {
	e := newPEnv(t)
	e.p.listErr = errors.New("failure postgresql://u:secret@h:5432/db end")
	w := e.call("GET", "/api/v1/projects", "")
	got := expectError(t, w, 500, "internal")
	assert.Equal(t, msgInternal, got.Error.Message)
	assert.NotContains(t, w.Body.String(), "secret")
	logs := e.log.String()
	assert.Contains(t, logs, "internal error")
	assert.Contains(t, logs, "step=list_projects")
	assert.NotContains(t, logs, "secret")
	assert.NotContains(t, logs, "failure")

	e.p.listErr = fmt.Errorf("listing projects: %w", &pgconn.PgError{Code: "53300", Message: "SECRET_VALUE"})
	w = e.call("GET", "/api/v1/projects", "")
	expectError(t, w, 500, "internal")
	assert.Contains(t, e.log.String(), "sqlstate=53300")
	assert.NotContains(t, e.log.String(), "SECRET_VALUE")
}

// The client is gone (tab closed, navigation): 499, without "internal
// error" in the log, like statusFail.
func TestInternalErrorCanceledIs499(t *testing.T) {
	e := newPEnv(t)
	e.p.listErr = fmt.Errorf("listing projects: %w", context.Canceled)
	w := e.call("GET", "/api/v1/projects", "")
	require.Equal(t, statusClientClosed, w.Code)
	assert.NotContains(t, e.log.String(), "internal error")
	assert.NotContains(t, e.log.String(), "canceled")
}

func TestSessionRoutesWithoutSessionContext(t *testing.T) {
	e := newEnv(t)
	// Direct call, without going through requireSession: no session in the context.
	for method, h := range map[string]http.HandlerFunc{"GET": e.srv.getSession, "DELETE": e.srv.logout} {
		w := httptest.NewRecorder()
		h(w, newReq(method, "/api/v1/session", ""))
		expectError(t, w, http.StatusUnauthorized, "unauthorized")
	}
}

func TestProtect_421NoStore(t *testing.T) {
	e := newEnv(t)
	r := newReq("GET", "/api/v1/projects", "")
	r.Host = "evil.example:7400"
	w := e.do(r)
	expectError(t, w, http.StatusMisdirectedRequest, "host_not_allowed")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
}

func jsonDecode(w *httptest.ResponseRecorder, v any) error {
	return json.Unmarshal(w.Body.Bytes(), v)
}

func TestCreate_ListFailsAfterCreate(t *testing.T) {
	e := newPEnv(t)
	e.p.create = func(name string) (engine.Credentials, error) {
		e.p.listErr = errors.New("panne postgresql://u:secret@h/db")
		return fakeCreds(name, "S3cret"), nil
	}
	w := e.call("POST", "/api/v1/projects", `{"name":"app"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "S3cret")
	assert.NotContains(t, e.log.String(), "secret@")
}

// Without a status service: no database age or errors, the rules that
// depend on them are ignored, the list answers.
func TestListProjects_StatusWithoutStatusService(t *testing.T) {
	e := newPEnv(t)
	e.srv.d.BackupsEnabled = true
	e.srv.d.Backups = &fakeBackups{}
	e.p.projects = []engine.ProjectInfo{{Name: "app", Connections: 2}}
	w := e.call("GET", "/api/v1/projects", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct {
		Projects []struct{ Status, StatusReason string }
	}
	require.NoError(t, jsonDecode(w, &got))
	require.Len(t, got.Projects, 1)
	assert.Equal(t, "healthy", got.Projects[0].Status)
	assert.Empty(t, got.Projects[0].StatusReason)
}

func TestListProjects_StatusFromStatusService(t *testing.T) {
	e, f := newSEnv(t)
	now := time.Now()
	e.srv.d.BackupsEnabled = true
	e.srv.d.Backups = &fakeBackups{}
	e.p.projects = []engine.ProjectInfo{{Name: "old"}, {Name: "fresh"}, {Name: "noisy"}}
	f.firstSeen = map[string]time.Time{"old": now.Add(-48 * time.Hour), "fresh": now.Add(-time.Hour), "noisy": now.Add(-time.Hour)}
	f.signals = map[string]status.BaseSignals{"noisy": {Errors: 2}}
	w := e.call("GET", "/api/v1/projects", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct {
		Projects []struct{ Name, Status, StatusReason, StatusCause string }
	}
	require.NoError(t, jsonDecode(w, &got))
	by := map[string][2]string{}
	causes := map[string]string{}
	for _, p := range got.Projects {
		by[p.Name] = [2]string{p.Status, p.StatusReason}
		causes[p.Name] = p.StatusCause
	}
	// Never backed up, seen 48 h ago: the console reads the cause, not the text.
	assert.Equal(t, [2]string{"warning", "No backup for more than 26 h."}, by["old"])
	assert.Equal(t, "backup", causes["old"])
	assert.Equal(t, [2]string{"healthy", ""}, by["fresh"])
	assert.Equal(t, [2]string{"warning", "2 Postgres errors in the past hour."}, by["noisy"])
	assert.ElementsMatch(t, []string{"old", "fresh", "noisy"}, f.gotFirstSeen)
}

// Slowdown signals: "attention" and the judge's reason.
func TestProjects_StatusFromBaseVerdict(t *testing.T) {
	e, f := newSEnv(t)
	now := time.Now()
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	f.signals = map[string]status.BaseSignals{"app": {
		Window:       store.BaseWindow{Calls: 300, ExecMs: 300 * 310, Last: now},
		Baseline:     store.Baseline{MedianMs: 40, Windows: 100, FirstAt: now.Add(-72 * time.Hour)},
		HaveBaseline: true,
	}}
	w := e.call("GET", "/api/v1/projects/app", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct {
		Project struct{ Status, StatusReason string }
	}
	require.NoError(t, jsonDecode(w, &got))
	assert.Equal(t, "warning", got.Project.Status)
	assert.True(t, strings.HasPrefix(got.Project.StatusReason, "Slow for "), got.Project.StatusReason)
}

// Without a status service: connections and backups only, as before.
func TestProjects_WithoutStatusService(t *testing.T) {
	e := newPEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app", Connections: 85}}
	w := e.call("GET", "/api/v1/projects/app", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct {
		Project struct{ Status, StatusReason string }
	}
	require.NoError(t, jsonDecode(w, &got))
	assert.Equal(t, "alert", got.Project.Status)
	assert.Equal(t, "85 connections out of 100: the database is close to the limit.", got.Project.StatusReason)
}

// Failed signals do not remove the databases' status: the
// connection rules are still judged, and nothing of the error text is logged.
func TestProjects_SignalsFailureKeepsStatuses(t *testing.T) {
	e, f := newSEnv(t)
	f.signalsErr = errors.New("panne SELECT secret_value")
	e.p.projects = []engine.ProjectInfo{{Name: "app", Connections: 90}}
	w := e.call("GET", "/api/v1/projects/app", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"status":"alert"`)
	assert.NotContains(t, e.log.String(), "secret_value")
}

// A database's page only judges that database: the first sample is only read
// for it.
func TestGetProject_StatusOnlyForThatBase(t *testing.T) {
	e, f := newSEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}, {Name: "other"}}
	f.signals = map[string]status.BaseSignals{"app": {Errors: 1}, "other": {Errors: 4}}
	w := e.call("GET", "/api/v1/projects/app", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct {
		Project struct{ Name, Status, StatusReason string }
	}
	require.NoError(t, jsonDecode(w, &got))
	assert.Equal(t, "app", got.Project.Name)
	assert.Equal(t, "1 Postgres error in the past hour.", got.Project.StatusReason)
	assert.Equal(t, []string{"app"}, f.gotFirstSeen)
}

// Unreadable backups are not called "absent": the reason is
// distinct.
func TestListProjects_BackupsUnreadable(t *testing.T) {
	e := newPEnv(t)
	e.srv.d.BackupsEnabled = true
	e.srv.d.Backups = &fakeBackups{latestErr: errors.New("permission refused")}
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	w := e.call("GET", "/api/v1/projects", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct {
		Projects []struct {
			Status, StatusReason, StatusCause string
			LastBackupAt                      *string
		}
	}
	require.NoError(t, jsonDecode(w, &got))
	require.Len(t, got.Projects, 1)
	assert.Equal(t, "warning", got.Projects[0].Status)
	assert.Equal(t, "Backups unreadable.", got.Projects[0].StatusReason)
	assert.Equal(t, "backup-unreadable", got.Projects[0].StatusCause)
	assert.Nil(t, got.Projects[0].LastBackupAt)
}

// A failing state read does not break the list.
func TestListProjects_StatusServiceError(t *testing.T) {
	e, f := newSEnv(t)
	f.err = errors.New("panne")
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	w := e.call("GET", "/api/v1/projects", "")
	require.Equal(t, 200, w.Code, w.Body.String())
}

type fakeBackups struct {
	mu        sync.Mutex
	at        time.Time
	has       bool
	latestErr error
	removeErr error
	removed   []string
	marked    []string
	markErr   error
	list      []backup.Backup
	listErr   error
}

func (f *fakeBackups) Latest(string) (time.Time, bool, error) { return f.at, f.has, f.latestErr }
func (f *fakeBackups) List(string) ([]backup.Backup, error)   { return f.list, f.listErr }
func (f *fakeBackups) MarkDeleted(db string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marked = append(f.marked, db)
	return f.markErr
}

func (f *fakeBackups) RemoveAll(db string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, db)
	return f.removeErr
}

func TestProjects_LastBackup(t *testing.T) {
	e := newPEnv(t)
	b := &fakeBackups{}
	e.srv.d.Backups = b
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	get := func() *string {
		w := e.call("GET", "/api/v1/projects/app", "")
		require.Equal(t, 200, w.Code, w.Body.String())
		var got struct {
			Project struct{ LastBackupAt *string }
		}
		require.NoError(t, jsonDecode(w, &got))
		return got.Project.LastBackupAt
	}
	assert.Nil(t, get())
	b.has, b.at = true, time.Date(2026, 11, 11, 3, 12, 0, 0, time.UTC)
	got := get()
	require.NotNil(t, got)
	assert.Equal(t, "2026-11-11T03:12:00Z", *got)

	// A read error does not break the list and leaks nothing.
	b.latestErr = errors.New("read /var/lib/basalith/backups/app: permission denied")
	w := e.call("GET", "/api/v1/projects", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"lastBackupAt":null`)
	assert.NotContains(t, w.Body.String(), "permission")
	assert.NotContains(t, w.Body.String(), "/var/lib")
	// The log gives the step and the cause, not the error text.
	assert.Contains(t, e.log.String(), "step=latest_backup")
	assert.Contains(t, e.log.String(), "cause=other")
	assert.NotContains(t, e.log.String(), "permission")
	assert.NotContains(t, e.log.String(), "/var/lib")
}

func TestServer_BackupSettings(t *testing.T) {
	e := newPEnv(t)
	e.srv.d.BackupDir, e.srv.d.BackupRetentionDays = "/data/b", 7
	w := e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"backupDir":"/data/b"`)
	assert.Contains(t, w.Body.String(), `"backupRetentionDays":7`)
}

func TestServer_BackupsEnabled(t *testing.T) {
	e := newPEnv(t)
	w := e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"backupsEnabled":false`)

	e.srv.d.BackupsEnabled = true
	w = e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"backupsEnabled":true`)
}

func TestDelete_KeepBackupsDefault(t *testing.T) {
	e := newPEnv(t)
	b := &fakeBackups{}
	e.srv.d.Backups = b
	assert.Equal(t, 204, e.call("DELETE", "/api/v1/projects/app", `{"confirm":"app"}`).Code)
	assert.Equal(t, 204, e.call("DELETE", "/api/v1/projects/app", `{"confirm":"app","keepBackups":true}`).Code)
	assert.Empty(t, b.removed)
	assert.Equal(t, []string{"app", "app"}, b.marked, "kept backups are marked for the rotation")

	// A marking failure keeps the deletion a success: the backups stay.
	b.markErr = errors.New("read-only")
	assert.Equal(t, 204, e.call("DELETE", "/api/v1/projects/app", `{"confirm":"app"}`).Code)
}

func TestDelete_RemoveBackups(t *testing.T) {
	e := newPEnv(t)
	b := &fakeBackups{}
	e.srv.d.Backups = b
	assert.Equal(t, 204, e.call("DELETE", "/api/v1/projects/app", `{"confirm":"app","keepBackups":false}`).Code)
	assert.Equal(t, []string{"app"}, b.removed)

	// Deletion refused: the backups are never touched.
	b.removed = nil
	e.p.del = func(string) error { return engine.ErrProjectNotFound }
	w := e.call("DELETE", "/api/v1/projects/app", `{"confirm":"app","keepBackups":false}`)
	assert.Equal(t, 404, w.Code)
	assert.Empty(t, b.removed)
	assert.Empty(t, b.marked, "nothing marked when the deletion fails")
}

func TestDelete_RemoveBackupsFailureIsWarning(t *testing.T) {
	e := newPEnv(t)
	e.srv.d.Backups = &fakeBackups{removeErr: errors.New("refusal /var/lib/basalith/backups/app")}
	w := e.call("DELETE", "/api/v1/projects/app", `{"confirm":"app","keepBackups":false}`)
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct{ Warning string }
	require.NoError(t, jsonDecode(w, &got))
	assert.Contains(t, got.Warning, "backups")
	assert.NotContains(t, w.Body.String(), "/var/lib")
}

func TestProjectBackups_List(t *testing.T) {
	e := newPEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	e.srv.d.BackupRetentionDays, e.srv.d.BackupsEnabled = 7, true
	e.srv.d.Backups = &fakeBackups{list: []backup.Backup{
		{DB: "app", Path: "/var/lib/basalith/backups/app/app-20261112T030412Z.dump", Time: time.Date(2026, 11, 12, 3, 4, 12, 0, time.UTC), Size: 2048},
		{DB: "app", Path: "/var/lib/basalith/backups/app/app-20261111T030201Z.dump", Time: time.Date(2026, 11, 11, 3, 2, 1, 0, time.UTC), Size: 1024},
	}}
	w := e.call("GET", "/api/v1/projects/app/backups", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.JSONEq(t, `{"backups":[
		{"file":"app-20261112T030412Z.dump","at":"2026-11-12T03:04:12Z","sizeBytes":2048},
		{"file":"app-20261111T030201Z.dump","at":"2026-11-11T03:02:01Z","sizeBytes":1024}
	],"retentionDays":7,"enabled":true}`, w.Body.String())
	assert.NotContains(t, w.Body.String(), "/var/lib")
}

// Without a backup service, the list is empty (no error).
func TestProjectBackups_NoService(t *testing.T) {
	e := newPEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	w := e.call("GET", "/api/v1/projects/app/backups", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.JSONEq(t, `{"backups":[],"retentionDays":0,"enabled":false}`, w.Body.String())
}

// A failed read is an internal error that cites no path.
func TestProjectBackups_ListError(t *testing.T) {
	e := newPEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	e.srv.d.Backups = &fakeBackups{listErr: errors.New("read /var/lib/basalith/backups/app: permission denied")}
	w := e.call("GET", "/api/v1/projects/app/backups", "")
	expectError(t, w, 500, codeInternal)
	assert.NotContains(t, w.Body.String(), "/var/lib")
}

func TestProjectBackups_Unknown(t *testing.T) {
	e := newPEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	e.srv.d.Backups = &fakeBackups{}
	expectError(t, e.call("GET", "/api/v1/projects/other/backups", ""), 404, codeProjectNotFound)
	expectError(t, e.call("GET", "/api/v1/projects/Not-Valid/backups", ""), 400, codeInvalidName)
}

// statusCause: the cause code of the state, empty for a healthy database.
func TestProjects_StatusCause(t *testing.T) {
	e := newPEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app", Connections: 85}, {Name: "quiet", Connections: 1}}
	w := e.call("GET", "/api/v1/projects", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got struct {
		Projects []struct{ Name, StatusCause string }
	}
	require.NoError(t, jsonDecode(w, &got))
	by := map[string]string{}
	for _, p := range got.Projects {
		by[p.Name] = p.StatusCause
	}
	assert.Equal(t, map[string]string{"app": "connections", "quiet": ""}, by)
}

// The connection says the mode of the pool behind DATABASE_URL, read at each
// request (it changes from the Pool page); unknown: no mode.
func TestConnection_PoolMode(t *testing.T) {
	e := newPEnv(t)
	e.p.projects = []engine.ProjectInfo{{Name: "app"}}
	mode := "session"
	e.srv.d.PoolMode = func() string { return mode }
	read := func(method, path, body string) string {
		t.Helper()
		w := e.call(method, path, body)
		require.Less(t, w.Code, 300, w.Body.String())
		var got struct {
			Mode       string `json:"mode"`
			Connection *struct {
				Mode string `json:"mode"`
			} `json:"connection"`
		}
		require.NoError(t, jsonDecode(w, &got))
		if got.Connection != nil {
			return got.Connection.Mode
		}
		return got.Mode
	}
	assert.Equal(t, "session", read("GET", "/api/v1/projects/app/connection", ""))
	mode = "transaction"
	assert.Equal(t, "transaction", read("GET", "/api/v1/projects/app/connection", ""))
	assert.Equal(t, "transaction", read("POST", "/api/v1/projects", `{"name":"other"}`))
	assert.Equal(t, "transaction", read("POST", "/api/v1/projects/app/reset-password", ""))
	mode = ""
	w := e.call("GET", "/api/v1/projects/app/connection", "")
	assert.NotContains(t, w.Body.String(), `"mode"`)
	e.srv.d.PoolMode = nil
	assert.Equal(t, "", read("GET", "/api/v1/projects/app/connection", ""))
}
