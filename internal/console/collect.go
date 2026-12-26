package console

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostinfo"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
)

// RunCollector collects the server metrics (Postgres, PgBouncer, the
// machine, the pooler log) and writes them to the basalith database, until
// ctx is canceled. It runs in basalith-collector.service, a core unit:
// state and alerts continue with the console off, and the console no longer
// starts one. An advisory lock in the database (store) prevents two
// collectors from writing at the same time.
//
// At startup, Postgres or the pooler may not be ready (machine
// boot, recovery after a hard stop): opening is retried with
// a wait that doubles from 1 s to 30 s, one log line per failure, until
// success or cancellation of ctx (clean exit). Without that, the five
// starts allowed by the unit would be used up quickly.
//
// The collector has its own connection to the basalith database and its own
// sampler: the CPU is computed against the previous call, not one
// another process would skew its own.
func RunCollector(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	if err := cfg.RequireExplorer(); err != nil {
		return err
	}
	secrets := []string{cfg.AdminDSN, cfg.PoolerAdminDSN, cfg.AuthPassword, cfg.ExplorerPassword, cfg.ValkeyAdminPassword}
	// The cache watchdog starts first and on its own: Postgres down, or the
	// collector waiting for it, must not leave a looping script running.
	wd := cacheWatchdog(cfg, log)
	if wd != nil {
		go wd.Run(ctx)
	}
	return runWithRetry(ctx, log, secrets, time.Second, 30*time.Second, sleepCtx,
		func(ctx context.Context) (func(context.Context), func(), error) {
			return openCollector(ctx, cfg, log, wd)
		})
}

// sleepCtx waits for d; false if ctx is canceled before.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// runWithRetry opens with open (which returns the collection loop and the closing
// of the resources), retrying with a wait doubled from base to max, then
// runs the loop until ctx is canceled. Each failure makes one log
// line, secrets masked. Cancellation returns nil.
func runWithRetry(ctx context.Context, log *slog.Logger, secrets []string, base, max time.Duration, sleep func(context.Context, time.Duration) bool, open func(context.Context) (func(context.Context), func(), error)) error {
	wait := base
	for {
		run, closeAll, err := open(ctx)
		if err == nil {
			defer closeAll()
			run(ctx)
			return nil
		}
		if ctx.Err() != nil {
			return nil
		}
		log.Error("collector: open failed, retrying", "error", system.Redact(err.Error(), secrets), "wait", wait.String())
		if !sleep(ctx, wait) {
			return nil
		}
		if wait *= 2; wait > max {
			wait = max
		}
	}
}

// openCollector opens the engine, the store and the pool, and returns the collection
// loop with the closing of everything it opened.
func openCollector(ctx context.Context, cfg config.Config, log *slog.Logger, wd *status.CacheWatchdog) (func(context.Context), func(), error) {
	pooler := engine.NewPgBouncerPooler(cfg.PgBouncerProjectsFile, cfg.PoolerAdminDSN, cfg.BackendHost, cfg.BackendPort)
	e, err := engine.Open(ctx, cfg.AdminDSN, engine.Secrets{AuthPassword: cfg.AuthPassword, ExplorerPassword: cfg.ExplorerPassword}, pooler, engine.Settings{
		PublicHost:  cfg.PublicHost,
		PoolerPort:  cfg.PoolerPort,
		SSLMode:     cfg.SSLMode,
		ICULocale:   cfg.ICULocale,
		BackendHost: cfg.BackendHost,
		BackendPort: cfg.BackendPort,
		Logger:      log,
	})
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(ctx, cfg.AdminDSN)
	if err != nil {
		e.Close()
		return nil, nil, err
	}
	if wd != nil {
		wd.UseNames(st)
	}
	pool, err := openMetricsPool(ctx, cfg)
	if err != nil {
		st.Close()
		e.Close()
		return nil, nil, err
	}
	diskPath := "/"
	if _, err := os.Stat("/var/lib/basalith"); err == nil {
		diskPath = "/var/lib/basalith"
	}
	smp := hostinfo.NewSampler(diskPath)
	c := status.NewCollector(status.CollectorDeps{
		Cache:    cacheDialer(cfg),
		Watchdog: wd,
		Store:    st,
		PG:       pool,
		Host:     smp.Snapshot,
		Pooler:   pooler,
		Projects: e.Stats,
		PoolerLog: func(ctx context.Context) (status.IngestResult, error) {
			return status.ReadPoolerLog(ctx, status.PoolerLogPath, st, 16<<20)
		},
		Log: log,
	})
	return c.Run, func() { pool.Close(); st.Close(); e.Close() }, nil
}

// cacheDialer connects the collector to Valkey through the admin socket; nil
// when the cache module is off: the collector then never touches it.
func cacheDialer(cfg config.Config) func(ctx context.Context) (status.CacheAdmin, error) {
	if !cfg.Modules.On(modules.Cache) {
		return nil
	}
	return func(ctx context.Context) (status.CacheAdmin, error) {
		a, err := cache.Dial(ctx, cfg.ValkeySocket, cfg.ValkeyAdminPassword)
		if err != nil {
			return nil, err // never a nil *cache.Admin inside the interface
		}
		return a, nil
	}
}

// cacheWatchdog returns the watchdog that stops the scripts blocking Valkey
// and reports the refused logins, on its own admin connection; nil when the
// cache module is off. The lines for fail2ban go to stderr, the journal of
// the collector's unit, whether the protection module is on or not: only the
// jail depends on it.
func cacheWatchdog(cfg config.Config, log *slog.Logger) *status.CacheWatchdog {
	if !cfg.Modules.On(modules.Cache) {
		return nil
	}
	return status.NewCacheWatchdog(func(ctx context.Context) (status.CacheGuard, error) {
		a, err := cache.DialGuard(ctx, cfg.ValkeySocket, cfg.ValkeyAdminPassword)
		if err != nil {
			return nil, err // never a nil *cache.Admin inside the interface
		}
		return a, nil
	}, os.Stderr, log)
}
