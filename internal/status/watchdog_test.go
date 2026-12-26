package status

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/store"
)

// fakeGuard answers like Valkey to the watchdog: pings one per call (the
// last one repeats).
type fakeGuard struct {
	mu       sync.Mutex
	pings    []error
	n        int
	kill     error
	shutdown error
	calls    []string
	closed   int

	// RefusedLogins: one reply per call, then none.
	accesses []string
	logins   []loginReply
	reads    int
}

type loginReply struct {
	refused []cache.RefusedLogin
	err     error
}

func (g *fakeGuard) RefusedLogins(context.Context) ([]string, []cache.RefusedLogin, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reads++
	if len(g.logins) == 0 {
		return g.accesses, nil, nil
	}
	r := g.logins[0]
	g.logins = g.logins[1:]
	return g.accesses, r.refused, r.err
}

func (g *fakeGuard) Ping(context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, "PING")
	if len(g.pings) == 0 {
		return nil
	}
	err := g.pings[min(g.n, len(g.pings)-1)]
	g.n++
	return err
}

func (g *fakeGuard) KillScript(context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, "SCRIPT KILL")
	return g.kill
}

func (g *fakeGuard) ShutdownNoSave(context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, "SHUTDOWN NOSAVE")
	return g.shutdown
}

func (g *fakeGuard) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed++
}

func (g *fakeGuard) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.calls...)
}

type wdEnv struct {
	w       *CacheWatchdog
	g       *fakeGuard
	dials   int
	dialErr error
	log     *strings.Builder
	lines   *strings.Builder // what fail2ban reads
}

func newWdEnv(g *fakeGuard) *wdEnv {
	e := &wdEnv{g: g, log: &strings.Builder{}, lines: &strings.Builder{}}
	e.w = NewCacheWatchdog(func(context.Context) (CacheGuard, error) {
		e.dials++
		if e.dialErr != nil {
			return nil, e.dialErr
		}
		return e.g, nil
	}, e.lines, slog.New(slog.NewTextHandler(e.log, &slog.HandlerOptions{ReplaceAttr: dropTime})))
	return e
}

func dropTime(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return a
}

func TestWatchdog_Every2Seconds(t *testing.T) {
	assert.Equal(t, 2*time.Second, watchdogEvery, "spec § 5.3: the guard acts within about 2 s after the 1 s threshold")
}

func TestWatchdog_IdleOnlyPings(t *testing.T) {
	e := newWdEnv(&fakeGuard{})
	for range 3 {
		e.w.Check(context.Background())
	}
	assert.Equal(t, 1, e.dials, "the connection is kept")
	assert.Equal(t, []string{"PING", "PING", "PING"}, e.g.seen())
	assert.Empty(t, e.w.Event())
	assert.Empty(t, e.log.String())
}

func TestWatchdog_BusyKillsScript(t *testing.T) {
	e := newWdEnv(&fakeGuard{pings: []error{cache.ErrBusy, nil}})
	e.w.Check(context.Background())
	assert.Equal(t, []string{"PING", "SCRIPT KILL"}, e.g.seen())
	assert.Equal(t, store.CacheScriptKilled, e.w.Event())
	assert.Contains(t, e.log.String(), "step=cache_watchdog")
	assert.Contains(t, e.log.String(), "action=script_kill")
	assert.Zero(t, e.g.closed)
	e.w.Check(context.Background())
	assert.Equal(t, 1, e.dials)
}

func TestWatchdog_BusyEndedByItself(t *testing.T) {
	e := newWdEnv(&fakeGuard{pings: []error{cache.ErrBusy}, kill: cache.ErrNotBusy})
	e.w.Check(context.Background())
	assert.Empty(t, e.w.Event())
	assert.Empty(t, e.log.String())
}

func TestWatchdog_UnkillableRestarts(t *testing.T) {
	e := newWdEnv(&fakeGuard{pings: []error{cache.ErrBusy, nil}, kill: cache.ErrUnkillable})
	e.w.Check(context.Background())
	assert.Equal(t, []string{"PING", "SCRIPT KILL", "SHUTDOWN NOSAVE"}, e.g.seen())
	assert.Equal(t, store.CacheRestarted, e.w.Event())
	assert.Contains(t, e.log.String(), "action=shutdown_nosave")
	assert.Equal(t, 1, e.g.closed, "the connection went with Valkey")
	e.w.Check(context.Background())
	assert.Equal(t, 2, e.dials, "dialed again after the restart")
}

// SHUTDOWN NOSAVE refused, or not confirmed: no restart is recorded, and the
// failure is logged once while it lasts.
func TestWatchdog_ShutdownFailed(t *testing.T) {
	e := newWdEnv(&fakeGuard{pings: []error{cache.ErrBusy}, kill: cache.ErrUnkillable, shutdown: errors.New("ERR Errors trying to SHUTDOWN")})
	for range 3 {
		e.w.Check(context.Background())
	}
	assert.Empty(t, e.w.Event())
	assert.Equal(t, 1, strings.Count(e.log.String(), "step failed"), e.log.String())
	assert.Equal(t, 3, e.g.closed)
}

// Valkey unreachable: the watchdog dials again each round and logs nothing
// (the minute pass logs the outages).
func TestWatchdog_UnreachableIsQuiet(t *testing.T) {
	e := newWdEnv(&fakeGuard{})
	e.dialErr = errors.New("dial unix /run/basalith/valkey/valkey.sock: connect: no such file or directory")
	for range 3 {
		e.w.Check(context.Background())
	}
	assert.Equal(t, 3, e.dials)
	assert.Empty(t, e.log.String())

	// A ping that fails otherwise than BUSY drops the connection.
	e.dialErr = nil
	e.g.pings = []error{errors.New("i/o timeout")}
	e.w.Check(context.Background())
	assert.Equal(t, 1, e.g.closed)
	assert.Empty(t, e.log.String())
}

// A restart outranks a script stopped; Recorded clears only what was written.
func TestWatchdog_Events(t *testing.T) {
	g := &fakeGuard{pings: []error{cache.ErrBusy}}
	e := newWdEnv(g)
	e.w.Check(context.Background())
	require.Equal(t, store.CacheScriptKilled, e.w.Event())
	g.kill = cache.ErrUnkillable
	e.w.Check(context.Background())
	require.Equal(t, store.CacheRestarted, e.w.Event())
	e.w.Recorded(store.CacheScriptKilled)
	assert.Equal(t, store.CacheRestarted, e.w.Event(), "a restart recorded after the read is kept")
	g.kill = nil
	e.w.Check(context.Background())
	assert.Equal(t, store.CacheRestarted, e.w.Event(), "a later SCRIPT KILL does not hide the restart")
	e.w.Recorded(store.CacheRestarted)
	assert.Empty(t, e.w.Event())
}

// Run checks on its own clock, without the collector pass or Postgres.
func TestWatchdog_Run(t *testing.T) {
	e := newWdEnv(&fakeGuard{})
	e.w.every = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.w.Run(ctx); close(done) }()
	require.Eventually(t, func() bool { return len(e.g.seen()) >= 3 }, 2*time.Second, time.Millisecond)
	cancel()
	<-done
	assert.Equal(t, 1, e.g.closed, "the connection is closed on exit")
}
