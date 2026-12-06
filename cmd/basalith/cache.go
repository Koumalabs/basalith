package main

import (
	"context"
	"fmt"
	"time"

	"github.com/basalith/basalith/internal/cacheaccess"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/console"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/store"
)

// cacheStoreTimeout bounds the opening of the date store: Postgres down
// must not hold `basalith cache` (the dates are optional).
const cacheStoreTimeout = 5 * time.Second

// openCacheAccess builds the service of `basalith cache` as the console
// does (console.CacheAccesses).
func openCacheAccess(ctx context.Context) (cli.CacheAccessService, func(), error) {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return nil, nil, err
	}
	return cacheAccessFrom(ctx, cfg, func(ctx context.Context) (cacheaccess.Dates, func(), error) {
		return openCacheDates(ctx, cfg.AdminDSN)
	})
}

// cacheAccessFrom: nil and cacheaccess.ErrOff when the module is off. A
// date store that does not open gives noDates: the service tolerates it.
func cacheAccessFrom(ctx context.Context, cfg config.Config, openDates func(context.Context) (cacheaccess.Dates, func(), error)) (cli.CacheAccessService, func(), error) {
	if !cfg.Modules.On(modules.Cache) {
		return nil, nil, cacheaccess.ErrOff
	}
	dates, closeDates, err := openDates(ctx)
	if err != nil {
		dates, closeDates = noDates{err: err}, func() {}
	}
	svc, closeCache := console.CacheAccesses(cfg, dates, console.CertPEM(cfg, nil), nil)
	return svc, func() { closeCache(); closeDates() }, nil
}

// openCacheDates opens the store of the creation dates, within
// cacheStoreTimeout.
func openCacheDates(ctx context.Context, adminDSN string) (cacheaccess.Dates, func(), error) {
	octx, cancel := context.WithTimeout(ctx, cacheStoreTimeout)
	defer cancel()
	st, err := store.Open(octx, adminDSN)
	if err != nil {
		return nil, nil, err
	}
	return st, st.Close, nil
}

// noDates stands for a date store that did not open: every call fails
// at once.
type noDates struct{ err error }

func (d noDates) RecordCacheAccess(context.Context, string) error { return d.wrap() }

func (d noDates) CacheAccessDates(context.Context) (map[string]time.Time, error) {
	return nil, d.wrap()
}

func (d noDates) ForgetCacheAccess(context.Context, string) error { return d.wrap() }

func (d noDates) PruneCacheAccesses(context.Context, []string) error { return d.wrap() }

func (d noDates) wrap() error { return fmt.Errorf("date store unavailable: %w", d.err) }
