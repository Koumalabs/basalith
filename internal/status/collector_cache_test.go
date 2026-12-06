package status

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/store"
)

// fakeCacheAdmin answers like Valkey through the admin socket: infos one per
// call (the last one repeats).
type fakeCacheAdmin struct {
	mu       sync.Mutex
	infos    []infoReply
	kill     error
	shutdown error
	calls    []string
	closed   int
}

type infoReply struct {
	info cache.Info
	err  error
}

func (a *fakeCacheAdmin) Info(context.Context) (cache.Info, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := len(a.callsOf("INFO"))
	a.calls = append(a.calls, "INFO")
	r := a.infos[min(n, len(a.infos)-1)]
	return r.info, r.err
}

func (a *fakeCacheAdmin) callsOf(cmd string) []string {
	var out []string
	for _, c := range a.calls {
		if c == cmd {
			out = append(out, c)
		}
	}
	return out
}

func (a *fakeCacheAdmin) KillScript(context.Context) error {
	a.calls = append(a.calls, "SCRIPT KILL")
	return a.kill
}

func (a *fakeCacheAdmin) ShutdownNoSave(context.Context) error {
	a.calls = append(a.calls, "SHUTDOWN NOSAVE")
	return a.shutdown
}

func (a *fakeCacheAdmin) Close() { a.closed++ }

// withCache turns the cache module on: dials go to admin, or fail with
// dialErr while it is set.
func (e *collEnv) withCache(admin *fakeCacheAdmin) (dials *int, dialErr *error) {
	dials, dialErr = new(int), new(error)
	e.c.d.Cache = func(context.Context) (CacheAdmin, error) {
		*dials++
		if *dialErr != nil {
			return nil, *dialErr
		}
		return admin, nil
	}
	return dials, dialErr
}

var cacheInfo = cache.Info{UsedMemory: 10 << 20, MaxMemory: 64 << 20, EvictedKeys: 7, AuthFailures: 95, Clients: 4, Keys: 12}

func TestCollector_CacheOffReadsNothing(t *testing.T) {
	e := newCollEnv(t)
	e.collect(t)
	require.Len(t, e.st.samples, 1)
	assert.Empty(t, e.st.cache)
	assert.NotContains(t, e.log.String(), "cache")
}

func TestCollector_CacheSample(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{info: cacheInfo}}}
	dials, _ := e.withCache(admin)
	e.collect(t)
	e.at(collectEvery)
	e.collect(t)

	require.Len(t, e.st.cache, 2)
	assert.Equal(t, store.CacheSample{At: e.st.samples[0].At, Used: 10 << 20, Max: 64 << 20, Evicted: 7, AuthFailures: 95, Clients: 4}, e.st.cache[0])
	assert.Equal(t, 1, *dials, "the connection is kept between passes")
	assert.Equal(t, []string{"INFO", "INFO"}, admin.calls, "one INFO per pass")
	assert.Empty(t, e.log.String())
}

func TestCollector_CacheUnreachableLogsOncePerOutage(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{info: cacheInfo}}}
	dials, dialErr := e.withCache(admin)
	*dialErr = errors.New("dial unix /run/basalith/valkey/valkey.sock: connect: no such file or directory")
	for range 3 {
		e.collect(t)
		e.at(collectEvery)
	}
	assert.Equal(t, 3, *dials, "dialed again on each pass")
	require.Len(t, e.st.samples, 3, "the server sample does not depend on the cache")
	assert.Empty(t, e.st.cache)
	assert.Equal(t, 1, strings.Count(e.log.String(), "cache unreachable"), e.log.String())

	*dialErr = nil
	e.collect(t)
	assert.Len(t, e.st.cache, 1)
	assert.Contains(t, e.log.String(), "cache reachable again")

	// A failed read closes the connection; the next pass dials again.
	admin.infos = []infoReply{{err: errors.New("i/o timeout")}}
	e.at(collectEvery)
	e.collect(t)
	assert.Equal(t, 1, admin.closed)
	assert.Equal(t, 2, strings.Count(e.log.String(), "cache unreachable"))
	e.at(collectEvery)
	e.collect(t)
	assert.Equal(t, 5, *dials)
}

func TestCollector_CacheBusyKillsScript(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{err: cache.ErrBusy}, {info: cacheInfo}}}
	e.withCache(admin)
	e.collect(t)

	assert.Equal(t, []string{"INFO", "SCRIPT KILL", "INFO"}, admin.calls)
	require.Len(t, e.st.cache, 1)
	assert.Equal(t, store.CacheScriptKilled, e.st.cache[0].Event)
	assert.Equal(t, int64(10<<20), e.st.cache[0].Used, "read again once the script is stopped")
	assert.Contains(t, e.log.String(), "step=cache_watchdog")
	assert.Contains(t, e.log.String(), "action=script_kill")
	assert.Zero(t, admin.closed)
}

func TestCollector_CacheBusyEndedByItself(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{err: cache.ErrBusy}, {info: cacheInfo}}, kill: cache.ErrNotBusy}
	e.withCache(admin)
	e.collect(t)

	assert.Equal(t, []string{"INFO", "SCRIPT KILL", "INFO"}, admin.calls)
	require.Len(t, e.st.cache, 1)
	assert.Empty(t, e.st.cache[0].Event)
	assert.NotContains(t, e.log.String(), "cache_watchdog")
}

func TestCollector_CacheUnkillableRestarts(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{info: cacheInfo}}}
	dials, _ := e.withCache(admin)
	e.collect(t)

	admin.infos, admin.calls, admin.kill = []infoReply{{err: cache.ErrBusy}}, nil, cache.ErrUnkillable
	e.at(collectEvery)
	e.collect(t)

	assert.Equal(t, []string{"INFO", "SCRIPT KILL", "SHUTDOWN NOSAVE"}, admin.calls)
	require.Len(t, e.st.cache, 2)
	assert.Equal(t, store.CacheSample{At: e.now, Max: 64 << 20, Event: store.CacheRestarted}, e.st.cache[1],
		"the last known limit, the cache starting over empty")
	assert.Contains(t, e.log.String(), "action=shutdown_nosave")
	assert.Equal(t, 1, admin.closed, "the connection went with Valkey")
	assert.NotContains(t, e.log.String(), "cache unreachable", "a restart asked for is not an outage")

	admin.infos = []infoReply{{info: cacheInfo}}
	e.at(collectEvery)
	e.collect(t)
	assert.Equal(t, 2, *dials, "dialed again after the restart")
}

func TestCollector_CacheShutdownRefused(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{err: cache.ErrBusy}}, kill: cache.ErrUnkillable, shutdown: errors.New("ERR Errors trying to SHUTDOWN")}
	e.withCache(admin)
	e.collect(t)
	assert.Empty(t, e.st.cache)
	assert.Contains(t, e.log.String(), "step=cache_watchdog")
	assert.Equal(t, 1, admin.closed)
}
