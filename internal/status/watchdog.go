package status

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/store"
)

// watchdogEvery: a script that blocks Valkey (BUSY past busy-reply-threshold,
// 1 s) is stopped within about this long after it.
const watchdogEvery = 2 * time.Second

// CacheGuard is the watchdog's connection to Valkey as basalith-admin
// (cache.Admin dialed with cache.DialGuard: it works while Valkey is BUSY).
type CacheGuard interface {
	Ping(ctx context.Context) error
	KillScript(ctx context.Context) error
	ShutdownNoSave(ctx context.Context) error
	// RefusedLogins returns the accesses and the logins refused since the
	// last call.
	RefusedLogins(ctx context.Context) (accesses []string, refused []cache.RefusedLogin, err error)
	Close()
}

// CacheWatchdog stops the project scripts that block Valkey. Valkey runs one
// script at a time: past busy-reply-threshold every other command gets BUSY,
// for every database. Every 2 seconds the watchdog sends PING on its own
// admin connection; on BUSY it sends SCRIPT KILL, and SHUTDOWN NOSAVE when the
// script already wrote (UNKILLABLE: Docker starts Valkey again, empty). When
// Valkey answers, the round also reports the refused logins to fail2ban
// (logins.go).
//
// It runs in the collector's process, on its own clock: neither the minute
// pass, its Postgres lock nor Postgres itself delay it. What it did waits in
// Event until the pass writes it with its cache sample.
type CacheWatchdog struct {
	dial  func(ctx context.Context) (CacheGuard, error)
	log   *slog.Logger
	every time.Duration

	conn    CacheGuard
	failing bool // an action failed: logged once until one succeeds

	refusals     io.Writer // read by fail2ban: one line per refused login
	fresh        bool      // the refused logins were not read yet on conn
	loginsFailed string    // the step of checkLogins that failed: logged once until it succeeds

	mu    sync.Mutex
	event string               // not yet written by the pass; the restart outranks
	names CacheNames           // nil until Postgres is open
	seen  map[string]time.Time // accesses seen by this process, and when last
}

// NewCacheWatchdog returns a watchdog that connects with dial and writes to
// refusals the lines fail2ban reads (the journal of the collector).
func NewCacheWatchdog(dial func(ctx context.Context) (CacheGuard, error), refusals io.Writer, log *slog.Logger) *CacheWatchdog {
	if log == nil {
		log = slog.Default()
	}
	return &CacheWatchdog{dial: dial, refusals: refusals, log: log, every: watchdogEvery}
}

// Run checks Valkey right away, then every 2 seconds, until ctx.Done().
func (w *CacheWatchdog) Run(ctx context.Context) {
	t := time.NewTicker(w.every)
	defer t.Stop()
	defer w.close()
	for {
		w.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Check does one round: PING, then the refused logins, or on BUSY stops the
// script. An unreachable
// Valkey is not logged here (the collector's pass logs the outages): the
// next round dials again.
func (w *CacheWatchdog) Check(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, w.every)
	defer cancel()
	if w.conn == nil {
		g, err := w.dial(ctx)
		if err != nil {
			return
		}
		w.conn, w.fresh = g, true
	}
	err := w.conn.Ping(ctx)
	if err == nil {
		w.checkLogins(ctx)
		return
	}
	if !cache.IsBusy(err) {
		w.close()
		return
	}
	event, err := w.unblock(ctx)
	if err != nil {
		if !w.failing {
			w.failing = true
			w.log.Error("collector: step failed", "step", "cache_watchdog", "action", event, "cause", cause(err))
		}
		w.close()
		return
	}
	w.failing = false
	switch event {
	case store.CacheScriptKilled:
		w.log.Warn("collector: a cache script blocked Valkey past 1 s, stopped", "step", "cache_watchdog", "action", "script_kill")
	case store.CacheRestarted:
		w.log.Warn("collector: a cache script that had written blocked Valkey past 1 s, Valkey restarted empty",
			"step", "cache_watchdog", "action", "shutdown_nosave")
		// The connection went with Valkey: dial anew on the next round.
		w.close()
	}
	w.record(event)
}

// unblock stops the script that blocks Valkey. It returns what was done
// ("" when the script had ended by itself) or, on failure, the action that
// failed.
func (w *CacheWatchdog) unblock(ctx context.Context) (string, error) {
	err := w.conn.KillScript(ctx)
	switch {
	case err == nil:
		return store.CacheScriptKilled, nil
	case errors.Is(err, cache.ErrNotBusy):
		return "", nil
	case !errors.Is(err, cache.ErrUnkillable):
		return "script_kill", err
	}
	if err := w.conn.ShutdownNoSave(ctx); err != nil {
		return "shutdown_nosave", err
	}
	return store.CacheRestarted, nil
}

func (w *CacheWatchdog) close() {
	if w.conn != nil {
		w.conn.Close()
		w.conn = nil
	}
}

func (w *CacheWatchdog) record(event string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if event != "" && w.event != store.CacheRestarted {
		w.event = event
	}
}

// Event returns what the watchdog did since the pass last wrote it: "",
// store.CacheScriptKilled or store.CacheRestarted (which outranks).
func (w *CacheWatchdog) Event() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.event
}

// Recorded tells the watchdog the pass wrote event; a more serious one that
// came meanwhile is kept.
func (w *CacheWatchdog) Recorded(event string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.event == event {
		w.event = ""
	}
}
