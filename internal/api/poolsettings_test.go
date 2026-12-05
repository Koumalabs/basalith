package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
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

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
)

const (
	poolSettingsRoute = "/api/v1/pool/settings"
	psHost            = "vps-prod.exemple.fr"

	psIni = `[databases]
[pgbouncer]
listen_port = 6432
pool_mode = transaction
max_client_conn = 1000
default_pool_size = 10
reserve_pool_size = 5
`
	psConf = "listen_addresses = '*'\nmax_connections = 100\nwork_mem = 4MB\n"
)

func psSum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

var (
	psCurrent = poolsettings.Values{PoolSize: 10, Reserve: 5, Mode: "transaction", MaxClients: 1000, MaxConnections: 100}
	psDigests = poolsettings.Digests{Ini: psSum(psIni), Postgres: psSum(psConf)}
	psUsage   = poolsettings.Usage{Bases: []string{"app"}, AccountLimits: []int{}, ExplorerLimits: []int{2}, SuperuserReserved: 3}
)

// psFakes: Postgres usage and the service state, counted.
type psFakes struct {
	mu          sync.Mutex
	usageErr    error
	active      bool
	activeCalls int
}

func (f *psFakes) usage(context.Context) (poolsettings.Usage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.usageErr != nil {
		return poolsettings.Usage{}, f.usageErr
	}
	return psUsage, nil
}

func (f *psFakes) serviceActive(context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activeCalls++
	return f.active
}

func (f *psFakes) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeCalls
}

type psEnv struct {
	*pEnv
	files system.Files
	root  string
	clock *fakeClock
	fakes *psFakes
}

func newPSEnv(t *testing.T) *psEnv {
	t.Helper()
	e := newPEnv(t)
	root := t.TempDir()
	for _, d := range []string{poolsettings.SpoolDir, filepath.Dir(poolsettings.ResultPath)} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	files := system.Files{Root: root}
	clock := &fakeClock{t: time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)}
	fakes := &psFakes{active: true}
	e.srv.d.PoolSettings = &PoolSettingsSource{
		Files: files, Now: clock.now, Usage: fakes.usage, ServiceActive: fakes.serviceActive, Host: psHost, Log: e.srv.log,
	}
	e.h = e.srv.handler()
	pe := &psEnv{pEnv: e, files: files, root: root, clock: clock, fakes: fakes}
	pe.put(t, poolersetup.IniPath, psIni)
	pe.put(t, pgsetup.ConfPath, psConf)
	return pe
}

func (e *psEnv) put(t *testing.T, path, content string) {
	t.Helper()
	p := filepath.Join(e.root, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

func (e *psEnv) writeResult(t *testing.T, r poolsettings.Result) {
	t.Helper()
	require.NoError(t, poolsettings.WriteResult(e.files, r))
}

func (e *psEnv) spool(t *testing.T) (ready, temp []string) {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(e.root, poolsettings.SpoolDir))
	require.NoError(t, err)
	for _, x := range ents {
		ready = append(ready, x.Name())
	}
	ents, err = os.ReadDir(filepath.Join(e.root, poolsettings.TempDir))
	require.NoError(t, err)
	for _, x := range ents {
		if x.Name() != filepath.Base(poolsettings.SpoolDir) {
			temp = append(temp, x.Name())
		}
	}
	return ready, temp
}

type psResp struct {
	Values  *poolsettings.Values  `json:"values"`
	Digests *poolsettings.Digests `json:"digests"`
	Usage   *poolsettings.Usage   `json:"usage"`
	Host    string                `json:"host"`
	Last    *poolsettings.Result  `json:"last"`
	Pending *string               `json:"pending"`
}

func (e *psEnv) get(t *testing.T) psResp {
	t.Helper()
	w := e.call("GET", poolSettingsRoute, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got psResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	return got
}

func psBody(t *testing.T, v poolsettings.Values, d poolsettings.Digests, restart bool) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"values": v, "digests": d, "restart": restart})
	require.NoError(t, err)
	return string(b)
}

// psChange: an accepted change of PgBouncer alone.
func psChange(t *testing.T) string {
	v := psCurrent
	v.PoolSize = 12
	return psBody(t, v, psDigests, false)
}

func (e *psEnv) post(t *testing.T, body string) string {
	t.Helper()
	w := e.call("POST", poolSettingsRoute, body)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var got struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	return got.ID
}

func TestPoolSettings_AbsentWithoutSource(t *testing.T) {
	e := newPEnv(t)
	assert.Equal(t, http.StatusNotFound, e.call("GET", poolSettingsRoute, "").Code)
	assert.Equal(t, http.StatusNotFound, e.call("POST", poolSettingsRoute, "{}").Code)
}

func TestPoolSettings_GetView(t *testing.T) {
	e := newPSEnv(t)
	w := e.call("GET", poolSettingsRoute, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{
		"values": {"size":10,"reserve":5,"mode":"transaction","clients":1000,"maxConnections":100},
		"bounds": {"size":{"min":1,"max":500},"reserve":{"min":0,"max":100},"clients":{"min":10,"max":3000},"maxConnections":{"min":20,"max":1000}},
		"modes": ["transaction","session"],
		"nofile": 4096,
		"digests": {"pgbouncer":"`+psDigests.Ini+`","postgres":"`+psDigests.Postgres+`"},
		"usage": {"bases":["app"],"accountLimits":[],"explorerLimits":[2],"superuserReserved":3,"reserved":0},
		"host": "vps-prod.exemple.fr",
		"last": null,
		"pending": null
	}`, w.Body.String())
	assert.Zero(t, e.fakes.calls(), "no systemctl without a pending result")
}

func TestPoolSettings_GetFilesUnreadable(t *testing.T) {
	e := newPSEnv(t)
	require.NoError(t, os.Remove(filepath.Join(e.root, poolersetup.IniPath)))
	got := e.get(t)
	assert.Nil(t, got.Values)
	assert.Nil(t, got.Digests)
	assert.NotNil(t, got.Usage)
	assert.Equal(t, psHost, got.Host)
	assert.Contains(t, e.log.String(), "pool_settings_read")
}

func TestPoolSettings_GetPostgresDown(t *testing.T) {
	e := newPSEnv(t)
	e.fakes.usageErr = errors.New("connection refused")
	got := e.get(t)
	assert.Nil(t, got.Usage)
	require.NotNil(t, got.Values)
	assert.Equal(t, psCurrent, *got.Values)
	assert.Contains(t, e.log.String(), "pool_settings_usage")
}

func TestPoolSettings_GetResultUnreadable(t *testing.T) {
	e := newPSEnv(t)
	require.NoError(t, os.WriteFile(filepath.Join(e.root, poolsettings.ResultPath), []byte("{not json"), 0o640))
	got := e.get(t)
	assert.Nil(t, got.Last)
	assert.Contains(t, e.log.String(), "pool_settings_result")
	assert.NotContains(t, e.log.String(), "not json")
}

func psRunning(source string, started time.Time) poolsettings.Result {
	return poolsettings.Result{ID: strings.Repeat("c", 32), Source: source, State: poolsettings.StateRunning,
		Message: "Postgres is restarting", Started: started, At: started}
}

func TestPoolSettings_GetRunningConsole(t *testing.T) {
	e := newPSEnv(t)
	e.writeResult(t, psRunning(poolsettings.SourceConsole, e.clock.now().Add(-time.Minute)))

	got := e.get(t)
	require.NotNil(t, got.Last)
	assert.Equal(t, poolsettings.StateRunning, got.Last.State)
	assert.Equal(t, 1, e.fakes.calls())

	e.fakes.active = false
	got = e.get(t)
	assert.Equal(t, poolsettings.StateInterrupted, got.Last.State)
	assert.Equal(t, "Postgres is restarting", got.Last.Message)
}

func TestPoolSettings_GetRunningCommand(t *testing.T) {
	e := newPSEnv(t)
	e.fakes.active = false
	e.writeResult(t, psRunning(poolsettings.SourceCommand, e.clock.now().Add(-time.Minute)))
	got := e.get(t)
	assert.Equal(t, poolsettings.StateRunning, got.Last.State)
	assert.Zero(t, e.fakes.calls(), "the service does not count for the command")

	e.clock.advance(7 * time.Minute)
	assert.Equal(t, poolsettings.StateInterrupted, e.get(t).Last.State)
}

func TestPoolSettings_GetFinalNoSystemctl(t *testing.T) {
	e := newPSEnv(t)
	r := psRunning(poolsettings.SourceConsole, e.clock.now())
	r.State = poolsettings.StateApplied
	e.writeResult(t, r)
	assert.Equal(t, poolsettings.StateApplied, e.get(t).Last.State)
	assert.Zero(t, e.fakes.calls())
}

func TestPoolSettings_PostWritesRequest(t *testing.T) {
	e := newPSEnv(t)
	v := psCurrent
	v.MaxConnections = 150
	id := e.post(t, psBody(t, v, psDigests, true))
	assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{32}$`), id)

	ready, temp := e.spool(t)
	assert.Equal(t, []string{id + ".json"}, ready)
	assert.Empty(t, temp, "no temporary file remains")

	full := filepath.Join(e.root, poolsettings.SpoolDir, id+".json")
	fi, err := os.Lstat(full)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	assert.True(t, fi.Mode().IsRegular())

	data, err := os.ReadFile(full)
	require.NoError(t, err)
	req, err := poolsettings.ParseRequest(data, e.clock.now())
	require.NoError(t, err, "the request must be accepted by root")
	assert.Equal(t, id, req.ID)
	assert.True(t, req.At.Equal(e.clock.now()))
	assert.Equal(t, time.UTC, req.At.Location())
	assert.Equal(t, v, req.Want)
	assert.Equal(t, psDigests, req.Digests)
	assert.True(t, req.Restart)

	assert.Equal(t, id, *e.get(t).Pending)
}

func TestPoolSettings_PostRequiresSessionAndCSRF(t *testing.T) {
	e := newPSEnv(t)
	assert.Equal(t, http.StatusUnauthorized, e.do(newReq("GET", poolSettingsRoute, "")).Code)
	w := e.do(newReq("POST", poolSettingsRoute, psChange(t)))
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	r := newReq("POST", poolSettingsRoute, psChange(t))
	r.AddCookie(e.cookie)
	expectError(t, e.do(r), http.StatusForbidden, codeCSRF)

	ready, temp := e.spool(t)
	assert.Empty(t, ready)
	assert.Empty(t, temp)
}

func TestPoolSettings_PostInvalid(t *testing.T) {
	ok := psChange(t)
	bad := psDigests
	bad.Ini = "zz"
	noMode := psCurrent
	noMode.Mode = ""
	for name, body := range map[string]string{
		"too big":            ok[:len(ok)-1] + strings.Repeat(" ", poolsettings.MaxRequestSize) + "}",
		"unknown field":      `{"values":{},"digests":{},"restart":false,"id":"` + strings.Repeat("a", 32) + `"}`,
		"unknown field 2":    strings.Replace(ok, `"size"`, `"tail"`, 1),
		"text after":         ok + ` {}`,
		"not json":           `size=12`,
		"empty":              ``,
		"digest":             psBody(t, psCurrent, bad, false),
		"mode absent":        psBody(t, noMode, psDigests, false),
		"value not a number": strings.Replace(ok, `"size":12`, `"size":"12"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			e := newPSEnv(t)
			expectError(t, e.call("POST", poolSettingsRoute, body), http.StatusBadRequest, codePoolInvalid)
			ready, temp := e.spool(t)
			assert.Empty(t, ready)
			assert.Empty(t, temp)
			assert.Nil(t, e.get(t).Pending)
		})
	}
}

func TestPoolSettings_PostRefused(t *testing.T) {
	stale := psDigests
	stale.Ini = strings.Repeat("a", 64)
	zero := psCurrent
	zero.PoolSize = 0
	bigMax := psCurrent
	bigMax.MaxConnections = 150
	for name, c := range map[string]struct {
		body, reason string
	}{
		"bornes":  {psBody(t, zero, psDigests, false), "the pool size must be between 1 and 500"},
		"nothing": {psBody(t, psCurrent, psDigests, false), "nothing to change"},
		"stale":   {psBody(t, psCurrent, stale, false), "the settings changed since the page was opened, reload it"},
		"without restart": {psBody(t, bigMax, psDigests, false),
			"the Postgres maximum changes: the request must confirm the restart"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newPSEnv(t)
			er := expectError(t, e.call("POST", poolSettingsRoute, c.body), http.StatusBadRequest, codePoolRefused)
			assert.Equal(t, c.reason, er.Error.Message)
			ready, temp := e.spool(t)
			assert.Empty(t, ready)
			assert.Empty(t, temp)
			assert.Nil(t, e.get(t).Pending)
		})
	}
}

// The reason returned is exactly that of Validate.
func TestPoolSettings_PostRefusedSameAsValidate(t *testing.T) {
	e := newPSEnv(t)
	want := psCurrent
	want.Reserve, want.Mode = 101, "statement"
	verr := poolsettings.Validate(psCurrent, want, psUsage)
	require.Error(t, verr)
	er := expectError(t, e.call("POST", poolSettingsRoute, psBody(t, want, psDigests, false)), http.StatusBadRequest, codePoolRefused)
	assert.Equal(t, verr.Error(), er.Error.Message)
}

func TestPoolSettings_PostPostgresDown(t *testing.T) {
	e := newPSEnv(t)
	e.fakes.usageErr = errors.New("connection refused")
	er := expectError(t, e.call("POST", poolSettingsRoute, psChange(t)), http.StatusBadRequest, codePoolRefused)
	assert.Equal(t, "Postgres is not responding: nothing is changed", er.Error.Message)
	ready, _ := e.spool(t)
	assert.Empty(t, ready)
}

func TestPoolSettings_PostFilesUnreadable(t *testing.T) {
	e := newPSEnv(t)
	require.NoError(t, os.Remove(filepath.Join(e.root, pgsetup.ConfPath)))
	er := expectError(t, e.call("POST", poolSettingsRoute, psChange(t)), http.StatusBadRequest, codePoolRefused)
	assert.Contains(t, er.Error.Message, "run sudo basalith install again")
}

func TestPoolSettings_OneAtATime(t *testing.T) {
	e := newPSEnv(t)
	id := e.post(t, psChange(t))
	expectError(t, e.call("POST", poolSettingsRoute, psChange(t)), http.StatusConflict, codePoolPending)

	// A final result that does not carry this id frees nothing.
	other := psRunning(poolsettings.SourceCommand, e.clock.now())
	other.ID, other.State = "", poolsettings.StateApplied
	e.writeResult(t, other)
	expectError(t, e.call("POST", poolSettingsRoute, psChange(t)), http.StatusConflict, codePoolPending)

	// In progress for this id: still in progress, even beyond
	// 2 min 15 s.
	run := psRunning(poolsettings.SourceConsole, e.clock.now())
	run.ID = id
	e.writeResult(t, run)
	e.clock.advance(3 * time.Minute)
	expectError(t, e.call("POST", poolSettingsRoute, psChange(t)), http.StatusConflict, codePoolPending)
	assert.Equal(t, id, *e.get(t).Pending)

	// The request's final result frees it.
	run.State = poolsettings.StateApplied
	e.writeResult(t, run)
	assert.Nil(t, e.get(t).Pending)
	id2 := e.post(t, psChange(t))
	assert.NotEqual(t, id, id2)
}

func TestPoolSettings_NeverTaken(t *testing.T) {
	e := newPSEnv(t)
	id := e.post(t, psChange(t))
	e.clock.advance(2*time.Minute + 14*time.Second)
	expectError(t, e.call("POST", poolSettingsRoute, psChange(t)), http.StatusConflict, codePoolPending)
	e.clock.advance(time.Second)
	assert.Nil(t, e.get(t).Pending, "without any result after 2 min 15 s: never picked up")
	id2 := e.post(t, psChange(t))
	assert.NotEqual(t, id, id2)
}

func TestPoolSettings_InterruptedFrees(t *testing.T) {
	e := newPSEnv(t)
	id := e.post(t, psChange(t))
	run := psRunning(poolsettings.SourceConsole, e.clock.now())
	run.ID = id
	e.writeResult(t, run)
	expectError(t, e.call("POST", poolSettingsRoute, psChange(t)), http.StatusConflict, codePoolPending)

	e.fakes.active = false
	got := e.get(t)
	assert.Equal(t, poolsettings.StateInterrupted, got.Last.State)
	assert.Nil(t, got.Pending)
	e.post(t, psChange(t))
}

// An "in progress" from the command blocks the console, whatever the state of the
// service, until the 7 minutes.
func TestPoolSettings_CommandRunningBlocks(t *testing.T) {
	e := newPSEnv(t)
	e.fakes.active = false
	e.writeResult(t, psRunning(poolsettings.SourceCommand, e.clock.now()))
	expectError(t, e.call("POST", poolSettingsRoute, psChange(t)), http.StatusConflict, codePoolPending)
	ready, _ := e.spool(t)
	assert.Empty(t, ready)

	e.clock.advance(7*time.Minute + time.Second)
	e.post(t, psChange(t))
}

func TestPoolSettings_PostWriteFailure(t *testing.T) {
	e := newPSEnv(t)
	require.NoError(t, os.Remove(filepath.Join(e.root, poolsettings.SpoolDir)))
	expectError(t, e.call("POST", poolSettingsRoute, psChange(t)), http.StatusInternalServerError, codeInternal)
	assert.Contains(t, e.log.String(), "pool_settings_write")
	ents, err := os.ReadDir(filepath.Join(e.root, poolsettings.TempDir))
	require.NoError(t, err)
	assert.Empty(t, ents, "the temporary file is removed")
	assert.Nil(t, e.get(t).Pending)
}

// depositRequest first writes ".<id>.tmp" in tempDir, without overwriting:
// a file already there makes the drop fail and stays intact.
func TestDepositRequest_TempName(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/t/s"), 0o755))
	id := strings.Repeat("d", 32)
	tmp := filepath.Join(root, "/t/."+id+".tmp")
	require.NoError(t, os.WriteFile(tmp, []byte("before"), 0o600))

	err := depositRequest(f, "/t", "/t/s", id, []byte("{}"))
	require.ErrorIs(t, err, fs.ErrExist)
	b, err := os.ReadFile(tmp)
	require.NoError(t, err)
	assert.Equal(t, "before", string(b))

	require.NoError(t, os.Remove(tmp))
	require.NoError(t, depositRequest(f, "/t", "/t/s", id, []byte("{}")))
	b, err = os.ReadFile(filepath.Join(root, "/t/s/"+id+".json"))
	require.NoError(t, err)
	assert.Equal(t, "{}", string(b))
	_, err = os.Lstat(tmp)
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
