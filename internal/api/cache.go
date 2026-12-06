package api

import (
	"context"
	"time"

	"github.com/basalith/basalith/internal/store"
)

// cacheStale: a cache sample older than this (three collector passes) says
// nothing about Valkey now.
const cacheStale = 3 * time.Minute

// CacheSource: the shared Valkey cache (cache module). GET /api/v1/server
// and GET /api/v1/cache read its stored samples, never Valkey itself.
type CacheSource struct {
	// Host and Port: the address apps reach Valkey at.
	Host string
	Port int
	// Latest is Store.LatestCacheSample.
	Latest func(ctx context.Context) (store.CacheSample, bool, error)
	// Since is Store.CacheSince (the failed logins of the last minutes);
	// nil: unknown.
	Since func(ctx context.Context, since time.Time) ([]store.CacheSample, error)
	// Accesses can be nil: no /cache routes (the cache section is off).
	Accesses CacheAccessService
	Now      func() time.Time
}

func (c *CacheSource) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// cacheBody: the cache in GET /api/v1/server; null when the module is off.
// The numbers are null without a recent sample (Valkey unreachable, store
// unreadable). evictedKeys counts from Valkey's last start.
type cacheBody struct {
	Enabled     bool   `json:"enabled"`
	Port        int    `json:"port"`
	UsedBytes   *int64 `json:"usedBytes"`
	MaxBytes    *int64 `json:"maxBytes"`
	EvictedKeys *int64 `json:"evictedKeys"`
	Clients     *int   `json:"clients"`
}

func (s *server) cacheView(ctx context.Context) *cacheBody {
	c := s.d.Cache
	if c == nil {
		return nil
	}
	b := &cacheBody{Enabled: true, Port: c.Port}
	if x, ok := s.latestCacheSample(ctx); ok {
		b.UsedBytes, b.MaxBytes, b.EvictedKeys, b.Clients = &x.Used, &x.Max, &x.Evicted, &x.Clients
	}
	return b
}
