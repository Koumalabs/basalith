package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/upgrade"
)

// fakePool plays the installer for "basalith pool".
type fakePool struct {
	show    PoolShow
	showErr error
	res     poolsettings.Result
	applied []install.PoolChange
	// locked: is the common lock held? (nil: not tracked)
	locked     *bool
	lockedSeen []bool
	opened     int
	// files: if not nil, Show reads the real files (PoolShowFrom), and
	// Apply refuses like ApplyPool when their fingerprints changed, then
	// writes the result like ApplyPool.
	files *system.Files
	// onApply is called at the start of each Apply.
	onApply func()
}

func (f *fakePool) Show(context.Context) (PoolShow, error) {
	if f.files != nil && f.showErr == nil {
		return PoolShowFrom(*f.files)
	}
	return f.show, f.showErr
}
func (f *fakePool) Apply(_ context.Context, ch install.PoolChange) poolsettings.Result {
	if f.onApply != nil {
		f.onApply()
	}
	if f.files != nil && ch.Digests != nil && f.show.Values == (poolsettings.Values{}) {
		if cur, err := poolsettings.ReadCurrent(*f.files); err == nil && cur.Digests != *ch.Digests {
			return poolsettings.Result{ID: ch.ID, Source: ch.Source, State: poolsettings.StateRefused,
				Message: "the settings changed since the read, run \"sudo basalith pool set\" again"}
		}
	}
	f.applied = append(f.applied, ch)
	if f.locked != nil {
		f.lockedSeen = append(f.lockedSeen, *f.locked)
	}
	if ch.Log != nil {
		fmt.Fprintln(ch.Log, "pool, "+ch.Source+": log line")
	}
	r := f.res
	r.ID, r.Source = ch.ID, ch.Source
	if f.files != nil {
		r.At = time.Date(2026, 11, 17, 10, 0, 1, 0, time.UTC)
		_ = poolsettings.WriteResult(*f.files, r) // a failure shows on the re-read
	}
	return r
}

func poolValues() poolsettings.Values {
	v := poolsettings.Defaults()
	v.MaxConnections = 200
	return v
}

func newFakePool() *fakePool {
	return &fakePool{
		show: PoolShow{Values: poolValues(), FromFile: map[string]bool{config.KeyPGMaxConnections: true}, Digests: poolDigest("f")},
		res:  poolsettings.Result{State: poolsettings.StateApplied, Message: "Settings applied"},
	}
}

func poolDeps(f *fakePool) Deps {
	return Deps{Pool: func() (PoolService, func(), error) {
		f.opened++
		return f, func() {}, nil
	}}
}

func runPool(t *testing.T, deps Deps, stdin string, args ...string) moduleRun {
	t.Helper()
	var out, errOut bytes.Buffer
	deps.Out, deps.Err, deps.In = &out, &errOut, strings.NewReader(stdin)
	if deps.IsRoot == nil {
		deps.IsRoot = func() bool { return true }
	}
	root := NewRootCommand(deps)
	root.SetArgs(append([]string{"pool"}, args...))
	code := Run(context.Background(), root)
	return moduleRun{out: out.String(), err: errOut.String(), code: code}
}

// withPoolLog replaces the system log of "pool set".
func withPoolLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := openPoolJournal
	openPoolJournal = func() io.WriteCloser { return nopCloser{&buf} }
	t.Cleanup(func() { openPoolJournal = old })
	return &buf
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func TestPoolShow(t *testing.T) {
	f := newFakePool()
	r := runPool(t, poolDeps(f), "", "show")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "Pool size: 10 (default)\n"+
		"Reserve: 5 (default)\n"+
		"Mode: transaction (default)\n"+
		"Max clients: 1000 (default)\n"+
		"Postgres maximum: 200 (basalith.conf)\n", r.out)

	r = runPool(t, Deps{IsRoot: func() bool { return false }, Pool: poolDeps(f).Pool}, "", "show")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "run the command with sudo")

	f.showErr = errors.New("/etc/basalith/pgbouncer.ini is missing: run \"sudo basalith install\"")
	r = runPool(t, poolDeps(f), "", "show")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "pgbouncer.ini is missing")
}

func TestPoolShowFrom(t *testing.T) {
	files := system.Files{Root: t.TempDir()}
	put := func(path, content string) {
		p := filepath.Join(files.Root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	put(config.DefaultFile, config.KeyPoolSize+"=20\n"+config.KeyPoolMode+"=session\n")
	_, err := PoolShowFrom(files)
	require.Error(t, err, "pgbouncer.ini absent")
	assert.Contains(t, err.Error(), "pgbouncer.ini")

	put(poolersetup.IniPath, "[databases]\n[pgbouncer]\npool_mode = session\nmax_client_conn = 1000\ndefault_pool_size = 20\nreserve_pool_size = 5\n")
	put(pgsetup.ConfPath, "max_connections = 100\n")
	got, err := PoolShowFrom(files)
	require.NoError(t, err)
	assert.Equal(t, poolsettings.Values{PoolSize: 20, Reserve: 5, Mode: "session", MaxClients: 1000, MaxConnections: 100}, got.Values)
	assert.Equal(t, map[string]bool{config.KeyPoolSize: true, config.KeyPoolReserve: false, config.KeyPoolMode: true,
		config.KeyPoolClients: false, config.KeyPGMaxConnections: false}, got.FromFile)

	// Old French key: ignored, the value comes from the defaults.
	put(config.DefaultFile, "BASALITH_PG_MAX_CONNEXIONS=100\n")
	got, err = PoolShowFrom(files)
	require.NoError(t, err)
	assert.False(t, got.FromFile[config.KeyPGMaxConnections])

	// basalith.conf missing: everything comes from the defaults.
	require.NoError(t, os.Remove(filepath.Join(files.Root, config.DefaultFile)))
	got, err = PoolShowFrom(files)
	require.NoError(t, err)
	for _, k := range config.PoolKeys() {
		assert.False(t, got.FromFile[k], k)
	}

	// basalith.conf unreadable: refusal, without guessing the source.
	put(config.DefaultFile, "not a setting line\n")
	_, err = PoolShowFrom(files)
	require.Error(t, err)
}

const testPoolIni = "[databases]\n[pgbouncer]\npool_mode = transaction\nmax_client_conn = 1000\ndefault_pool_size = 10\nreserve_pool_size = 5\n"

// realPoolFiles writes pgbouncer.ini and the Postgres basalith.conf.
func realPoolFiles(t *testing.T, files system.Files) {
	t.Helper()
	for path, content := range map[string]string{poolersetup.IniPath: testPoolIni, pgsetup.ConfPath: "max_connections = 200\n"} {
		p := filepath.Join(files.Root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
}

// The fingerprints read by Show go to Apply: a change made in the meantime
// (by the console) is not silently overwritten.
func TestPoolSet_PassesDigests(t *testing.T) {
	withPoolLog(t)
	files := system.Files{Root: t.TempDir()}
	realPoolFiles(t, files)
	cur, err := poolsettings.ReadCurrent(files)
	require.NoError(t, err)
	f := &fakePool{files: &files, res: poolsettings.Result{State: poolsettings.StateApplied, Message: "Settings applied"}}
	r := runPool(t, poolDeps(f), "", "set", "--size", "20", "--yes")
	require.Equal(t, 0, r.code, r.err)
	require.Len(t, f.applied, 1)
	require.NotNil(t, f.applied[0].Digests)
	assert.Equal(t, cur.Digests, *f.applied[0].Digests)

	// pgbouncer.ini changes between Show and Apply: refusal, nothing applied.
	f = &fakePool{files: &files, res: poolsettings.Result{State: poolsettings.StateApplied}}
	f.onApply = func() {
		require.NoError(t, os.WriteFile(filepath.Join(files.Root, poolersetup.IniPath),
			[]byte(strings.Replace(testPoolIni, "default_pool_size = 10", "default_pool_size = 30", 1)), 0o600))
	}
	r = runPool(t, poolDeps(f), "", "set", "--size", "20", "--yes")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "the settings changed since the read, run \"sudo basalith pool set\" again")
	assert.Empty(t, f.applied)
}

// Interrupted by a signal during Apply: code 130.
func TestPoolSet_Interrupted(t *testing.T) {
	withPoolLog(t)
	f := newFakePool()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.onApply = cancel
	f.res = poolsettings.Result{State: poolsettings.StateFailed, Message: "Postgres is not answering: nothing is changed"}
	var out, errOut bytes.Buffer
	deps := poolDeps(f)
	deps.Out, deps.Err, deps.In, deps.IsRoot = &out, &errOut, strings.NewReader(""), func() bool { return true }
	root := NewRootCommand(deps)
	root.SetArgs([]string{"pool", "set", "--size", "20", "--yes"})
	assert.Equal(t, 130, Run(ctx, root))
	assert.Contains(t, errOut.String(), "Interrupted")
}

func TestPoolSet_RequiresRootAndOption(t *testing.T) {
	f := newFakePool()
	deps := poolDeps(f)
	deps.IsRoot = func() bool { return false }
	r := runPool(t, deps, "", "set", "--size", "20")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "run the command with sudo")
	assert.Zero(t, f.opened)

	r = runPool(t, poolDeps(f), "", "set")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "nothing to change: give at least one option (--size, --reserve, --mode, --clients, --max-connections)")
	assert.Empty(t, f.applied)
}

func TestPoolSet_ConfirmsThenApplies(t *testing.T) {
	logBuf := withPoolLog(t)
	f := newFakePool()
	locked := false
	f.locked = &locked
	deps := poolDeps(f)
	var waits []time.Duration
	deps.Lock = func(_ context.Context, wait time.Duration) (func(), error) {
		waits = append(waits, wait)
		locked = true
		return func() { locked = false }, nil
	}
	r := runPool(t, deps, "y\n", "set", "--size", "20", "--mode", "session")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "Before")
	assert.Contains(t, r.out, "After")
	assert.Regexp(t, `Pool size\s+10\s+20`, r.out)
	assert.Regexp(t, `Mode\s+transaction\s+session`, r.out)
	assert.Regexp(t, `Postgres maximum\s+200\s+200`, r.out)
	assert.Contains(t, r.out, "Continue? [y/N]")
	assert.NotContains(t, r.out, "Postgres will restart")
	assert.Less(t, strings.Index(r.out, "Pool size"), strings.Index(r.out, "Continue"))
	assert.Contains(t, r.out, "Settings applied")
	require.Len(t, f.applied, 1)
	want := poolValues()
	want.PoolSize, want.Mode = 20, "session"
	ch := f.applied[0]
	assert.Equal(t, poolsettings.SourceCommand, ch.Source)
	assert.Equal(t, "command", ch.Source)
	assert.Equal(t, want, ch.Want)
	assert.False(t, ch.Restart)
	require.NotNil(t, ch.Digests, "the fingerprints shown go to Apply")
	assert.Equal(t, f.show.Digests, *ch.Digests)
	assert.Equal(t, []bool{true}, f.lockedSeen, "applied under the lock")
	assert.Equal(t, []time.Duration{0}, waits)
	assert.False(t, locked, "lock released")
	assert.Contains(t, logBuf.String(), "pool, command")
}

func TestPoolSet_MaxConnectionsWarnsAndRestarts(t *testing.T) {
	withPoolLog(t)
	f := newFakePool()
	r := runPool(t, poolDeps(f), "yes\n", "set", "--max-connections", "300")
	require.Equal(t, 0, r.code, r.err)
	warn := strings.Index(r.out, "Postgres will restart: requests through PgBouncer wait a few seconds, none is refused.")
	require.GreaterOrEqual(t, warn, 0, r.out)
	assert.Less(t, warn, strings.Index(r.out, "Continue? [y/N]"))
	require.Len(t, f.applied, 1)
	assert.True(t, f.applied[0].Restart)
	assert.Equal(t, 300, f.applied[0].Want.MaxConnections)
}

func TestPoolSet_EmptyAnswerCancels(t *testing.T) {
	withPoolLog(t)
	for _, in := range []string{"", "\n", "n\n"} {
		f := newFakePool()
		r := runPool(t, poolDeps(f), in, "set", "--size", "20")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Canceled: nothing was changed.")
		assert.Empty(t, f.applied, "nothing applied for %q", in)
	}
}

// o and oui (French) are no longer answers: they cancel, like n.
func TestPoolSet_FrenchAnswersCancel(t *testing.T) {
	withPoolLog(t)
	for _, in := range []string{"o\n", "oui\n", "O\n"} {
		f := newFakePool()
		r := runPool(t, poolDeps(f), in, "set", "--size", "20")
		assert.Equal(t, 1, r.code, "answer %q", in)
		assert.Contains(t, r.err, "Canceled: nothing was changed.")
		assert.Empty(t, f.applied, "nothing applied for %q", in)
	}
}

func TestPoolSet_YesSkipsQuestion(t *testing.T) {
	withPoolLog(t)
	f := newFakePool()
	r := runPool(t, poolDeps(f), "", "set", "--clients", "2000", "--reserve", "8", "--yes")
	require.Equal(t, 0, r.code, r.err)
	assert.NotContains(t, r.out, "Continue")
	require.Len(t, f.applied, 1)
	assert.Equal(t, 2000, f.applied[0].Want.MaxClients)
	assert.Equal(t, 8, f.applied[0].Want.Reserve)
}

func TestPoolSet_RefusedOrFailed(t *testing.T) {
	withPoolLog(t)
	for _, st := range []poolsettings.State{poolsettings.StateRefused, poolsettings.StateFailed} {
		f := newFakePool()
		f.res = poolsettings.Result{State: st, Message: "the pools could open 300 connections, Postgres accepts 197"}
		r := runPool(t, poolDeps(f), "", "set", "--size", "200", "--yes")
		assert.Equal(t, 1, r.code, st)
		assert.Contains(t, r.err, "the pools could open 300 connections", st)
	}
}

// The bounds and "nothing to change" show before the question.
func TestPoolSet_BoundsBeforeQuestion(t *testing.T) {
	withPoolLog(t)
	f := newFakePool()
	r := runPool(t, poolDeps(f), "y\n", "set", "--size", "0")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "the pool size must be between 1 and 500")
	assert.NotContains(t, r.out, "Continue")
	assert.Empty(t, f.applied)

	r = runPool(t, poolDeps(f), "y\n", "set", "--size", "10")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "nothing to change")
	assert.Empty(t, f.applied)
}

func TestPoolSet_LockBusy(t *testing.T) {
	withPoolLog(t)
	f := newFakePool()
	deps := poolDeps(f)
	deps.Lock = func(context.Context, time.Duration) (func(), error) { return nil, upgrade.ErrBusy }
	r := runPool(t, deps, "", "set", "--size", "20", "--yes")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, upgrade.ErrBusy.Error())
	assert.Empty(t, f.applied)
}

// ----- pool request -----

type poolRequestEnv struct {
	t       *testing.T
	files   system.Files
	now     time.Time
	pool    *fakePool
	owner   uint32
	locked  bool
	lockErr error
	waits   []time.Duration
	seq     int
}

func newPoolRequestEnv(t *testing.T) *poolRequestEnv {
	t.Helper()
	e := &poolRequestEnv{t: t, files: system.Files{Root: t.TempDir()}, now: time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC),
		owner: uint32(os.Getuid()), pool: newFakePool()}
	e.pool.locked = &e.locked
	e.pool.files = &e.files
	for _, d := range []struct {
		p    string
		mode os.FileMode
	}{{filepath.Dir(poolsettings.TempDir), 0o755}, {poolsettings.TempDir, 0o730 | os.ModeSticky}, {poolsettings.SpoolDir, 0o730 | os.ModeSticky}} {
		require.NoError(t, os.MkdirAll(e.path(d.p), 0o755))
		require.NoError(t, os.Chown(e.path(d.p), -1, os.Getegid()))
		require.NoError(t, os.Chmod(e.path(d.p), d.mode))
	}
	require.NoError(t, os.MkdirAll(e.path(filepath.Dir(poolsettings.ResultPath)), 0o755))
	return e
}

func (e *poolRequestEnv) path(p string) string { return filepath.Join(e.files.Root, p) }

func (e *poolRequestEnv) deps() Deps {
	d := poolDeps(e.pool)
	d.Now = func() time.Time { return e.now }
	d.PoolRequests = func() (PoolRequests, error) { return PoolRequests{Files: e.files, Owner: e.owner}, nil }
	d.Lock = func(_ context.Context, wait time.Duration) (func(), error) {
		e.waits = append(e.waits, wait)
		if e.lockErr != nil {
			return nil, e.lockErr
		}
		e.locked = true
		return func() { e.locked = false }, nil
	}
	return d
}

func poolDigest(c string) poolsettings.Digests {
	return poolsettings.Digests{Ini: strings.Repeat(c, 64), Postgres: strings.Repeat("e", 64)}
}

// drop leaves a request; it returns its identifier.
func (e *poolRequestEnv) drop(want poolsettings.Values, restart bool, age time.Duration) string {
	e.t.Helper()
	e.seq++
	id := fmt.Sprintf("%08x%024x", e.seq, 0)
	raw, err := json.Marshal(poolsettings.Request{ID: id, At: e.now.Add(-age), Want: want, Digests: poolDigest("a"), Restart: restart})
	require.NoError(e.t, err)
	e.dropRaw(id+".json", raw)
	return id
}

func (e *poolRequestEnv) dropRaw(name string, raw []byte) {
	e.t.Helper()
	require.NoError(e.t, os.WriteFile(filepath.Join(e.path(poolsettings.SpoolDir), name), raw, 0o600))
}

func (e *poolRequestEnv) run() moduleRun {
	e.t.Helper()
	return runPool(e.t, e.deps(), "", "request")
}

func (e *poolRequestEnv) spool() []string {
	e.t.Helper()
	names, err := e.files.ReadDir(poolsettings.SpoolDir)
	require.NoError(e.t, err)
	return names
}

func (e *poolRequestEnv) result() (poolsettings.Result, bool) {
	e.t.Helper()
	r, ok, err := poolsettings.ReadResult(e.files)
	require.NoError(e.t, err)
	return r, ok
}

func TestPoolRequest_Applies(t *testing.T) {
	e := newPoolRequestEnv(t)
	want := poolValues()
	want.MaxConnections = 300
	id := e.drop(want, true, time.Second)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	require.Len(t, e.pool.applied, 1)
	ch := e.pool.applied[0]
	assert.Equal(t, poolsettings.SourceConsole, ch.Source)
	assert.Equal(t, id, ch.ID)
	assert.Equal(t, want, ch.Want)
	require.NotNil(t, ch.Digests)
	assert.Equal(t, poolDigest("a"), *ch.Digests)
	assert.True(t, ch.Restart)
	assert.Equal(t, []bool{true}, e.pool.lockedSeen, "under the lock")
	assert.Equal(t, []time.Duration{10 * time.Second}, e.waits)
	assert.Empty(t, e.spool(), "request removed")
	assert.Contains(t, r.err, "pool, console", "the unit's log")
}

func TestPoolRequest_Expired(t *testing.T) {
	e := newPoolRequestEnv(t)
	e.drop(poolValues(), false, 2*time.Minute+time.Second)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.pool.applied)
	assert.Empty(t, e.waits, "lock not even requested")
	assert.Empty(t, e.spool())
	_, ok := e.result()
	assert.False(t, ok, "no result written")
	assert.Contains(t, r.err, "too old")
}

func TestPoolRequest_InvalidWithID(t *testing.T) {
	e := newPoolRequestEnv(t)
	id := strings.Repeat("c", 32)
	e.dropRaw("a.json", []byte(`{"id":"`+id+`","at":"`+e.now.Format(time.RFC3339)+`","unknown":1}`))
	e.dropRaw("b.json", []byte(`not json`))
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.pool.applied)
	assert.Empty(t, e.spool())
	res, ok := e.result()
	require.True(t, ok)
	assert.Equal(t, id, res.ID)
	assert.Equal(t, poolsettings.SourceConsole, res.Source)
	assert.Equal(t, poolsettings.StateRefused, res.State)
	assert.Contains(t, res.Message, "unknown field")
	assert.Equal(t, e.now, res.At)
}

func TestPoolRequest_LockBusy(t *testing.T) {
	e := newPoolRequestEnv(t)
	e.lockErr = fmt.Errorf("lock %s: %w", upgrade.LockPath, upgrade.ErrBusy)
	id := e.drop(poolValues(), false, 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.pool.applied, "nothing applied")
	assert.Zero(t, e.pool.opened, "the installer is not even prepared")
	assert.Equal(t, []time.Duration{10 * time.Second}, e.waits)
	res, ok := e.result()
	require.True(t, ok)
	assert.Equal(t, id, res.ID)
	assert.Equal(t, poolsettings.StateRefused, res.State)
	assert.Equal(t, "busy: another Basalith operation (install, update or setting) is running, try again in a few minutes", res.Message)
	assert.Contains(t, r.err, upgrade.LockPath, "the detail goes to the log")
}

// The final result of Apply could not be written: code 1 (the console would
// never see the end).
func TestPoolRequest_ResultWriteFails(t *testing.T) {
	e := newPoolRequestEnv(t)
	e.drop(poolValues(), false, 0)
	require.Equal(t, 0, e.run().code, "result written: code 0")

	e = newPoolRequestEnv(t)
	dir := e.path(filepath.Dir(poolsettings.ResultPath))
	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, os.WriteFile(dir, nil, 0o600))
	e.drop(poolValues(), false, 0)
	r := e.run()
	assert.Equal(t, 1, r.code)
	assert.Len(t, e.pool.applied, 1)
	assert.Empty(t, e.spool())
	assert.Contains(t, r.err, poolsettings.ResultPath)
}

func TestPoolRequest_LockOtherError(t *testing.T) {
	e := newPoolRequestEnv(t)
	e.lockErr = errors.New("lock " + upgrade.LockPath + " refused: it does not belong to root")
	e.drop(poolValues(), false, 0)
	require.Equal(t, 0, e.run().code)
	res, _ := e.result()
	assert.Equal(t, "Basalith's common lock could not be taken, nothing was done: see \"sudo journalctl -u basalith-pool-request\"", res.Message)
}

func TestPoolRequest_UnsafeFilesRemovedUnread(t *testing.T) {
	e := newPoolRequestEnv(t)
	spool := e.path(poolsettings.SpoolDir)
	secret := filepath.Join(e.files.Root, "secret.json")
	valid, err := json.Marshal(poolsettings.Request{ID: strings.Repeat("b", 32), At: e.now, Want: poolValues(), Digests: poolDigest("a")})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(secret, valid, 0o600))
	require.NoError(t, os.Symlink(secret, filepath.Join(spool, "link.json")))
	big := append(append([]byte{}, valid[:len(valid)-1]...), []byte(`,"x":"`+strings.Repeat("y", poolsettings.MaxRequestSize)+`"}`)...)
	e.dropRaw("big.json", big)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.pool.applied, "no file was read")
	assert.Empty(t, e.spool())
	assert.FileExists(t, secret, "the link target is intact")
	_, ok := e.result()
	assert.False(t, ok)
	assert.Equal(t, 2, strings.Count(r.err, "Request ignored"), r.err)
	assert.Contains(t, r.err, "more than 4 KiB")

	e = newPoolRequestEnv(t)
	e.owner++
	e.drop(poolValues(), false, 0)
	r = e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.pool.applied)
	assert.Empty(t, e.spool())
	assert.Contains(t, r.err, "does not belong to basalith")
}

func TestPoolRequest_InOrderOneByOne(t *testing.T) {
	e := newPoolRequestEnv(t)
	a, b := poolValues(), poolValues()
	a.PoolSize, b.PoolSize = 11, 12
	second := e.drop(b, false, time.Second)
	first := e.drop(a, false, 3*time.Second)
	require.Equal(t, 0, e.run().code)
	require.Len(t, e.pool.applied, 2)
	assert.Equal(t, first, e.pool.applied[0].ID)
	assert.Equal(t, second, e.pool.applied[1].ID)
	assert.Equal(t, []time.Duration{10 * time.Second}, e.waits, "a single lock")
	assert.Equal(t, 1, e.pool.opened, "a single installer")
}

// After an Apply that restarted Postgres (or tried to), the directory is not
// read again: the request that arrived in the meantime stays for the next trigger
// of the .path unit, and two restarts do not chain in the same
// run (TimeoutStartSec).
func TestPoolRequest_NoRereadAfterRestart(t *testing.T) {
	e := newPoolRequestEnv(t)
	e.pool.res.Restart = true
	var later string
	e.pool.onApply = func() {
		if later == "" {
			later = e.drop(poolValues(), true, 0)
		}
	}
	e.drop(poolValues(), true, time.Second)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	require.Len(t, e.pool.applied, 1)
	assert.Equal(t, []string{later + ".json"}, e.spool(), "left for the next trigger")
	assert.Contains(t, r.err, "Postgres restarted")
}

// Without a restart, the directory is read again as before.
func TestPoolRequest_RereadWithoutRestart(t *testing.T) {
	e := newPoolRequestEnv(t)
	var later string
	e.pool.onApply = func() {
		if later == "" {
			later = e.drop(poolValues(), false, 0)
		}
	}
	e.drop(poolValues(), false, time.Second)
	require.Equal(t, 0, e.run().code)
	require.Len(t, e.pool.applied, 2)
	assert.Equal(t, later, e.pool.applied[1].ID)
	assert.Empty(t, e.spool())
}

// The date of the request goes to Apply, which refuses a request that is too old
// at the moment of starting.
func TestPoolRequest_PassesRequestDate(t *testing.T) {
	e := newPoolRequestEnv(t)
	e.drop(poolValues(), false, 3*time.Second)
	require.Equal(t, 0, e.run().code)
	require.Len(t, e.pool.applied, 1)
	assert.True(t, e.pool.applied[0].At.Equal(e.now.Add(-3*time.Second)), e.pool.applied[0].At)
}

func TestPoolRequest_SpoolRefused(t *testing.T) {
	e := newPoolRequestEnv(t)
	require.NoError(t, os.Chmod(e.path(poolsettings.SpoolDir), 0o777))
	id := e.drop(poolValues(), false, 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.pool.applied)
	assert.Empty(t, e.waits)
	assert.Equal(t, []string{id + ".json"}, e.spool(), "nothing is read or removed")
	assert.Contains(t, r.err, "Requests directory refused")
}

func TestPoolRequest_StaleTempSwept(t *testing.T) {
	e := newPoolRequestEnv(t)
	tmp := e.path(poolsettings.TempDir)
	fresh, stale := filepath.Join(tmp, ".fresh.tmp"), filepath.Join(tmp, ".old.tmp")
	require.NoError(t, os.WriteFile(fresh, []byte("{}"), 0o600))
	require.NoError(t, os.WriteFile(stale, []byte("{}"), 0o600))
	recent := e.now.Add(-time.Minute)
	require.NoError(t, os.Chtimes(fresh, recent, recent))
	old := e.now.Add(-poolsettings.MaxRequestAge - time.Second)
	require.NoError(t, os.Chtimes(stale, old, old))
	require.Equal(t, 0, e.run().code)
	assert.FileExists(t, fresh)
	assert.NoFileExists(t, stale)
}

func TestPoolRequest_RequiresRoot(t *testing.T) {
	e := newPoolRequestEnv(t)
	e.drop(poolValues(), false, 0)
	deps := e.deps()
	deps.IsRoot = func() bool { return false }
	r := runPool(t, deps, "", "request")
	assert.Equal(t, 1, r.code)
	assert.Len(t, e.spool(), 1)
}

func TestPoolRequest_Hidden(t *testing.T) {
	root := NewRootCommand(Deps{})
	cmd, _, err := root.Find([]string{"pool", "request"})
	require.NoError(t, err)
	assert.True(t, cmd.Hidden)
	r := runPool(t, Deps{}, "", "--help")
	assert.NotContains(t, r.out, "request")
	assert.Contains(t, r.out, "set")
	assert.Contains(t, r.out, "show")
}

func TestRestartWarning(t *testing.T) {
	tx := poolValues() // transaction, maximum 200
	session := poolValues()
	session.Mode = "session"
	up := func(v poolsettings.Values, mode string, max int) poolsettings.Values {
		v.Mode, v.MaxConnections = mode, max
		return v
	}
	// Higher maximum: Postgres restarts first, under the old mode.
	assert.Equal(t, poolRestartHeld, restartWarning(tx, up(tx, "session", 300)))
	assert.Equal(t, poolRestart, restartWarning(session, up(session, "transaction", 300)))
	// Lower maximum: PgBouncer takes the new mode first.
	assert.Equal(t, poolRestart, restartWarning(tx, up(tx, "session", 150)))
	assert.Equal(t, poolRestartHeld, restartWarning(session, up(session, "transaction", 150)))
}
