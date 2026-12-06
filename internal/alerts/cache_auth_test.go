package alerts

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/store"
)

func TestCacheAuthFailures(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration, n int64) store.CacheSample {
		return store.CacheSample{At: now.Add(-d), AuthFailures: n}
	}

	// Older than the window: left out. A counter falling back: Valkey
	// restarted, it counts from zero.
	n, ok := CacheAuthFailures([]store.CacheSample{
		at(20*time.Minute, 1000), at(9*time.Minute, 90), at(5*time.Minute, 100), at(40*time.Second, 6),
	}, now)
	assert.True(t, ok)
	assert.Equal(t, int64(16), n)

	// The window edge (CacheAuthWindow + 30 s) is inside.
	n, ok = CacheAuthFailures([]store.CacheSample{at(CacheAuthWindow+30*time.Second, 10), at(time.Minute, 15)}, now)
	assert.True(t, ok)
	assert.Equal(t, int64(5), n)

	// Fewer than two samples in the window: unknown.
	_, ok = CacheAuthFailures([]store.CacheSample{at(20*time.Minute, 1), at(time.Minute, 3)}, now)
	assert.False(t, ok)
	_, ok = CacheAuthFailures(nil, now)
	assert.False(t, ok)
}
