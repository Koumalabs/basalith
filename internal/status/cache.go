package status

import (
	"context"
	"errors"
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
// socket, the connection kept between passes. When INFO gets BUSY (a project
// script ran past busy-reply-threshold), the watchdog (unblockCache) runs
// first. false: nothing to write (module off, Valkey unreachable).
func (c *Collector) readCache(ctx context.Context, now time.Time) (store.CacheSample, bool) {
	if c.d.Cache == nil {
		return store.CacheSample{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	if c.cacheAdmin == nil {
		a, err := c.d.Cache(ctx)
		if err != nil {
			c.cacheReachable(false, err)
			return store.CacheSample{}, false
		}
		c.cacheAdmin = a
	}
	info, err := c.cacheAdmin.Info(ctx)
	var event string
	if cache.IsBusy(err) {
		if event, err = c.unblockCache(ctx); err == nil && event != store.CacheRestarted {
			info, err = c.cacheAdmin.Info(ctx)
		}
	}
	if event == store.CacheRestarted {
		// Valkey went down as asked and Docker starts it again: dial anew
		// on the next pass. Not an outage.
		c.closeCache()
		return store.CacheSample{At: now, Max: c.cacheMax, Event: event}, true
	}
	if err != nil {
		c.closeCache()
		c.cacheReachable(false, err)
		return store.CacheSample{}, false
	}
	c.cacheReachable(true, nil)
	c.cacheMax = info.MaxMemory
	return store.CacheSample{
		At: now, Used: info.UsedMemory, Max: info.MaxMemory, Evicted: info.EvictedKeys,
		AuthFailures: info.AuthFailures, Clients: info.Clients, Event: event,
	}, true
}

// unblockCache stops the script that blocks Valkey: SCRIPT KILL, or SHUTDOWN
// NOSAVE when the script already wrote (Docker starts Valkey again, empty).
// It returns what was done ("" when the script had ended by itself).
func (c *Collector) unblockCache(ctx context.Context) (string, error) {
	err := c.cacheAdmin.KillScript(ctx)
	switch {
	case err == nil:
		c.d.Log.Warn("collector: a cache script blocked Valkey past 1 s, stopped", "step", "cache_watchdog", "action", "script_kill")
		return store.CacheScriptKilled, nil
	case errors.Is(err, cache.ErrNotBusy):
		return "", nil
	case !errors.Is(err, cache.ErrUnkillable):
		c.d.Log.Warn("collector: step failed", "step", "cache_watchdog", "action", "script_kill", "cause", cause(err))
		return "", err
	}
	if err := c.cacheAdmin.ShutdownNoSave(ctx); err != nil {
		c.d.Log.Error("collector: step failed", "step", "cache_watchdog", "action", "shutdown_nosave", "cause", cause(err))
		return "", err
	}
	c.d.Log.Warn("collector: a cache script that had written blocked Valkey past 1 s, Valkey restarted empty",
		"step", "cache_watchdog", "action", "shutdown_nosave")
	return store.CacheRestarted, nil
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
