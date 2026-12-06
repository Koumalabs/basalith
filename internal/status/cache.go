package status

import (
	"context"
	"time"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/store"
)

const (
	// cacheTimeout bounds the cache reads of a pass: a stuck Valkey does not
	// eat the pass budget.
	cacheTimeout = 5 * time.Second
	// cacheOutageEvery: while Valkey stays unreachable, one more log line
	// per day at most.
	cacheOutageEvery = 24 * time.Hour
)

// readCache reads the cache sample of the pass: one INFO through the admin
// socket, the connection kept between passes. What the watchdog did since
// the last sample written goes with it. false: nothing to write (module off,
// Valkey unreachable or blocked by a script, which the watchdog stops).
func (c *Collector) readCache(ctx context.Context, now time.Time) (store.CacheSample, bool) {
	if c.d.Cache == nil {
		return store.CacheSample{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	var event string
	if c.d.Watchdog != nil {
		event = c.d.Watchdog.Event()
	}
	if event == store.CacheRestarted {
		// The connection went with Valkey: dial anew.
		c.closeCache()
	}
	if c.cacheAdmin == nil {
		a, err := c.d.Cache(ctx)
		if err != nil {
			c.cacheReachable(false, err)
			return store.CacheSample{}, false
		}
		c.cacheAdmin = a
	}
	info, err := c.cacheAdmin.Info(ctx)
	if cache.IsBusy(err) {
		// Valkey answered: not an outage. The watchdog stops the script
		// within 2 seconds; the next pass reads again.
		return store.CacheSample{}, false
	}
	if err != nil {
		c.closeCache()
		c.cacheReachable(false, err)
		return store.CacheSample{}, false
	}
	c.cacheReachable(true, nil)
	return store.CacheSample{
		At: now, Used: info.UsedMemory, Max: info.MaxMemory, Evicted: info.EvictedKeys,
		AuthFailures: info.AuthFailures, Clients: info.Clients, Event: event,
	}, true
}

func (c *Collector) closeCache() {
	if c.cacheAdmin != nil {
		c.cacheAdmin.Close()
		c.cacheAdmin = nil
	}
}

// cacheReachable logs the outages of Valkey: one line when it becomes
// unreachable, one when it answers again (engine.OutageLog).
func (c *Collector) cacheReachable(ok bool, err error) {
	switch c.cacheOutage.Observe(ok) {
	case engine.OutageDown:
		c.d.Log.Warn("collector: cache unreachable", "step", "cache", "cause", cause(err))
	case engine.OutageStill:
		c.d.Log.Warn("collector: cache still unreachable", "step", "cache", "cause", cause(err))
	case engine.OutageUp:
		c.d.Log.Info("collector: cache reachable again", "step", "cache")
	}
}
