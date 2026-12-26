package alerts

import (
	"context"
	"fmt"
	"time"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/store"
)

// Cache alert thresholds (cache module).
const (
	// CacheAuthBurst: failed logins on Valkey within CacheAuthWindow above
	// which someone is trying passwords (or an app uses an old one).
	CacheAuthBurst  = 100
	CacheAuthWindow = 10 * time.Minute
	// CacheFullPercent: share of the memory limit above which the cache is
	// full; it must stay full, and keep evicting keys, over CacheFullWindow.
	CacheFullPercent = 95.0
	CacheFullWindow  = 30 * time.Minute
	// cacheFullMinPoints: readings (one per minute) needed over
	// CacheFullWindow, as for memory.
	cacheFullMinPoints = 30
)

// cacheProblems returns the cache alerts from the collector's samples:
// cache-auth, cache-full, and one event per watchdog action
// (cache-script-killed:<time>, cache-restarted:<time>). Unreadable samples
// keep the cache alerts as they are.
func cacheProblems(ctx context.Context, d DetectDeps, now time.Time) []Problem {
	pts, err := d.Cache(ctx, now.Add(-CacheFullWindow-30*time.Second))
	if err != nil {
		return []Problem{{Key: "cache-", Keep: true}}
	}
	var out []Problem
	if n, _ := CacheAuthFailures(pts, now); n > CacheAuthBurst {
		out = append(out, Problem{
			Key: "cache-auth", Title: "Cache", Repeat: RemindEvery,
			Detail: fmt.Sprintf("%d failed logins on the cache in %d minutes (more than %d): someone is trying passwords, or an app uses an old one",
				n, int(CacheAuthWindow/time.Minute), CacheAuthBurst),
			Fix: "Check the REDIS_URL of your apps against the console (a reset password stops the old one at once): a wrong password on an existing access never bans the app's address. " +
				"If no app of yours should be failing, close the cache port at your hosting provider to the addresses that do not need it; " +
				"the passwords are 32 random characters, guessing one is hopeless.",
		})
	}
	if cacheFull(pts) {
		last := pts[len(pts)-1]
		out = append(out, Problem{
			Key: "cache-full", Title: "Cache", Repeat: RemindEvery,
			Detail: fmt.Sprintf("more than %.0f%% of the cache memory used for %d minutes, and keys keep being evicted (last reading: %d MiB of %d MiB)",
				CacheFullPercent, int(CacheFullWindow/time.Minute), last.Used>>20, last.Max>>20),
			Fix: "Rate limiting is only best effort while the cache is full. Raise " + config.KeyCacheMaxMemory + " (in bytes) in " +
				config.DefaultFile + ", then run sudo basalith install again; or find the database that fills it and shorten its keys' lifetime.",
		})
	}
	for _, p := range pts {
		at := p.At.UTC()
		switch p.Event {
		case store.CacheScriptKilled:
			out = append(out, Problem{
				Key: "cache-script-killed:" + at.Format(time.RFC3339), Title: "Cache", Event: true,
				Detail: "a Lua script ran for more than 1 second and blocked the cache for every access; Basalith stopped it (SCRIPT KILL) at " + at.Format("15:04") + " UTC",
				Fix:    cacheScriptFix,
			})
		case store.CacheRestarted:
			out = append(out, Problem{
				Key: "cache-restarted:" + at.Format(time.RFC3339), Title: "Cache", Event: true,
				Detail: "a Lua script that had already written blocked the cache for every access; Basalith restarted Valkey at " + at.Format("15:04") + " UTC and the cache is empty since",
				Fix:    cacheScriptFix,
			})
		}
	}
	return out
}

const cacheScriptFix = "Find the app whose Lua script (EVAL) loops and fix it: each time, Basalith stops such a script within about 2 seconds, " +
	"and restarts Valkey, emptying the cache, when the script already wrote."

// CacheAuthFailures returns the failed logins on Valkey over the window of
// the cache-auth alert (CacheAuthWindow, plus 30 s for a pass), from the
// collector's samples; a counter falling back counts from zero (Valkey
// restarted). false: fewer than two samples in the window, the count is
// unknown.
func CacheAuthFailures(pts []store.CacheSample, now time.Time) (int64, bool) {
	since := now.Add(-CacheAuthWindow - 30*time.Second)
	var recent []store.CacheSample
	for _, p := range pts {
		if !p.At.Before(since) {
			recent = append(recent, p)
		}
	}
	if len(recent) < 2 {
		return 0, false
	}
	return growth(recent, func(p store.CacheSample) int64 { return p.AuthFailures }), true
}

// growth adds the increases of a counter over pts; a decrease is a restart
// of Valkey, the counter starting again from 0.
func growth(pts []store.CacheSample, v func(store.CacheSample) int64) int64 {
	var n int64
	for i := 1; i < len(pts); i++ {
		prev, cur := v(pts[i-1]), v(pts[i])
		if cur >= prev {
			n += cur - prev
		} else {
			n += cur
		}
	}
	return n
}

// cacheFull: at least cacheFullMinPoints readings, all with a known limit and
// at CacheFullPercent or more of it, and keys evicted over the window.
func cacheFull(pts []store.CacheSample) bool {
	if len(pts) < cacheFullMinPoints {
		return false
	}
	for _, p := range pts {
		if p.Max <= 0 || float64(p.Used) < float64(p.Max)*CacheFullPercent/100 {
			return false
		}
	}
	return growth(pts, func(p store.CacheSample) int64 { return p.Evicted }) > 0
}
