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
// reads its latest stored sample, never Valkey itself.
type CacheSource struct {
	Port int
	// Latest is Store.LatestCacheSample.
	Latest func(ctx context.Context) (store.CacheSample, bool, error)
	Now    func() time.Time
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
	x, ok, err := c.Latest(ctx)
	if err != nil {
		s.log.Warn("cache sample unavailable", "err", redact(err.Error()))
		return b
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	if !ok || now().Sub(x.At) > cacheStale {
		return b
	}
	b.UsedBytes, b.MaxBytes, b.EvictedKeys, b.Clients = &x.Used, &x.Max, &x.Evicted, &x.Clients
	return b
}
