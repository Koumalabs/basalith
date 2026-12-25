package status

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/store"
)

// fakeCacheAdmin answers like Valkey through the admin socket: infos one per
// call (the last one repeats).
type fakeCacheAdmin struct {
	mu     sync.Mutex
	infos  []infoReply
	calls  []string
	closed int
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

// BUSY on the pass's INFO: the watchdog deals with the script; the pass
// writes nothing, keeps its connection and logs no outage.
func TestCollector_CacheBusyIsNotAnOutage(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{err: cache.ErrBusy}, {info: cacheInfo}}}
	dials, _ := e.withCache(admin)
	e.collect(t)

	assert.Equal(t, []string{"INFO"}, admin.calls, "the pass never stops a script itself")
	assert.Empty(t, e.st.cache)
	assert.Zero(t, admin.closed)
	assert.NotContains(t, e.log.String(), "cache unreachable")
	e.at(collectEvery)
	e.collect(t)
	assert.Len(t, e.st.cache, 1)
	assert.Equal(t, 1, *dials)
}

// withWatchdog gives the collector a watchdog that has just done event.
func (e *collEnv) withWatchdog(t *testing.T, event string) *CacheWatchdog {
	t.Helper()
	g := &fakeGuard{pings: []error{cache.ErrBusy}}
	if event == store.CacheRestarted {
		g.kill = cache.ErrUnkillable
	}
	w := NewCacheWatchdog(func(context.Context) (CacheGuard, error) { return g, nil }, io.Discard, nil)
	w.Check(context.Background())
	require.Equal(t, event, w.Event())
	e.c.d.Watchdog = w
	return w
}

func TestCollector_CacheWritesWatchdogEvent(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{info: cacheInfo}}}
	e.withCache(admin)
	w := e.withWatchdog(t, store.CacheScriptKilled)
	e.collect(t)

	require.Len(t, e.st.cache, 1)
	assert.Equal(t, store.CacheSample{At: e.now, Used: 10 << 20, Max: 64 << 20, Evicted: 7, AuthFailures: 95, Clients: 4, Event: store.CacheScriptKilled},
		e.st.cache[0], "the event goes with the real counters")
	assert.Empty(t, w.Event(), "written once")
	e.at(collectEvery)
	e.collect(t)
	assert.Empty(t, e.st.cache[1].Event)
}

// After a restart the pass dials anew instead of reading on the connection
// that went with Valkey, and logs no outage.
func TestCollector_CacheRestartDialsAgain(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{info: cacheInfo}}}
	dials, _ := e.withCache(admin)
	e.collect(t)
	w := e.withWatchdog(t, store.CacheRestarted)
	e.at(collectEvery)
	e.collect(t)

	assert.Equal(t, 1, admin.closed)
	assert.Equal(t, 2, *dials)
	require.Len(t, e.st.cache, 2)
	assert.Equal(t, store.CacheRestarted, e.st.cache[1].Event)
	assert.Empty(t, w.Event())
	assert.NotContains(t, e.log.String(), "cache unreachable")
}

// An event the pass could not write waits for the next pass.
func TestCollector_CacheEventKeptUntilWritten(t *testing.T) {
	e := newCollEnv(t)
	admin := &fakeCacheAdmin{infos: []infoReply{{err: errors.New("i/o timeout")}, {info: cacheInfo}}}
	e.withCache(admin)
	w := e.withWatchdog(t, store.CacheScriptKilled)
	e.collect(t)
	assert.Equal(t, store.CacheScriptKilled, w.Event(), "INFO failed: nothing written")

	e.st.cacheErr = errors.New("database down")
	e.at(collectEvery)
	e.collect(t)
	assert.Equal(t, store.CacheScriptKilled, w.Event(), "the write failed")

	e.st.cacheErr = nil
	e.at(collectEvery)
	e.collect(t)
	require.Len(t, e.st.cache, 1)
	assert.Equal(t, store.CacheScriptKilled, e.st.cache[0].Event)
	assert.Empty(t, w.Event())
}

// The pass writes the names of the accesses the watchdog saw, module on or
// just turned off: a login refused on one of them later is an app left with
// an old URL.
func TestCollector_CacheNames(t *testing.T) {
	e := newCollEnv(t)
	e.withCache(&fakeCacheAdmin{infos: []infoReply{{info: cacheInfo}}})
	g := &fakeGuard{accesses: []string{"myapp"}}
	w := NewCacheWatchdog(func(context.Context) (CacheGuard, error) { return g, nil }, io.Discard, nil)
	e.c.d.Watchdog = w
	e.collect(t)
	assert.Empty(t, e.st.cacheNames, "no access seen: nothing written")

	w.Check(context.Background())
	g.accesses = nil // deleted before the pass
	w.Check(context.Background())
	e.st.cacheNamesErr = errors.New("database down")
	e.at(collectEvery)
	e.collect(t)
	assert.Contains(t, e.log.String(), "step=cache_names")

	e.st.cacheNamesErr = nil
	e.at(collectEvery)
	e.collect(t)
	require.Len(t, e.st.cacheNames, 1, "written again by the next pass")
	assert.WithinDuration(t, time.Now(), e.st.cacheNames[0]["myapp"], time.Minute)
}
