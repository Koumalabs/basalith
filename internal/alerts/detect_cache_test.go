package alerts

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/store"
)

// cacheDeps: the base deps with the cache module on, reading pts.
func cacheDeps(pts []store.CacheSample) (DetectDeps, *time.Time) {
	d := baseDeps(t0)
	d.Modules = modules.Defaults()
	d.Modules[modules.Cache] = true
	since := new(time.Time)
	d.Cache = func(_ context.Context, s time.Time) ([]store.CacheSample, error) {
		*since = s
		return pts, nil
	}
	return d, since
}

// authPoints: one sample per minute ending at t0, with these failure counts.
func authPoints(vals ...int64) []store.CacheSample {
	var out []store.CacheSample
	for i, v := range vals {
		out = append(out, store.CacheSample{At: t0.Add(-time.Duration(len(vals)-1-i) * time.Minute), Max: 64 << 20, AuthFailures: v})
	}
	return out
}

func TestDetect_CacheAuthBurst(t *testing.T) {
	d, since := cacheDeps(authPoints(95, 120, 160, 210))
	p := find(t, Detect(context.Background(), d), "cache-auth")
	assert.Equal(t, t0.Add(-CacheFullWindow-30*time.Second), *since, "one read covers every cache alert")
	assert.Equal(t, "Cache", p.Title)
	assert.Contains(t, p.Detail, "115 failed logins")
	assert.Equal(t, RemindEvery, p.Repeat)
	assert.NotEmpty(t, p.Fix)

	d, _ = cacheDeps(authPoints(95, 120, 150))
	assert.NotContains(t, keys(Detect(context.Background(), d)), "cache-auth", "55 failures: below the threshold")

	// Older than 10 minutes: not counted.
	old := append([]store.CacheSample{{At: t0.Add(-20 * time.Minute), AuthFailures: 0}}, authPoints(95, 150)...)
	d, _ = cacheDeps(old)
	assert.NotContains(t, keys(Detect(context.Background(), d)), "cache-auth")

	// Valkey restarted (counter back to 0): what follows counts from 0.
	d, _ = cacheDeps(authPoints(95, 150, 0, 60))
	assert.Contains(t, keys(Detect(context.Background(), d)), "cache-auth", "55 + 60 failures")
}

// fullPoints: n samples one minute apart ending at t0, used at pct % of
// 64 MiB, evictions growing by grow per minute.
func fullPoints(n int, pct float64, grow int64) []store.CacheSample {
	var out []store.CacheSample
	max := int64(64 << 20)
	for i := range n {
		out = append(out, store.CacheSample{At: t0.Add(-time.Duration(n-1-i) * time.Minute),
			Used: int64(float64(max) * pct / 100), Max: max, Evicted: 1000 + int64(i)*grow})
	}
	return out
}

func TestDetect_CacheFull(t *testing.T) {
	d, _ := cacheDeps(fullPoints(31, 97, 5))
	p := find(t, Detect(context.Background(), d), "cache-full")
	assert.Equal(t, "Cache", p.Title)
	assert.Contains(t, p.Detail, "30 minutes")
	assert.Contains(t, p.Fix, "BASALITH_CACHE_MAXMEMORY")
	assert.Equal(t, RemindEvery, p.Repeat)

	for name, pts := range map[string][]store.CacheSample{
		"full but no eviction":  fullPoints(31, 97, 0),
		"evicting below 95 %":   fullPoints(31, 80, 5),
		"full for 20 minutes":   fullPoints(21, 97, 5),
		"one reading below 95%": func() []store.CacheSample { p := fullPoints(31, 97, 5); p[10].Used = 0; return p }(),
		"limit unknown":         func() []store.CacheSample { p := fullPoints(31, 97, 5); p[3].Max = 0; return p }(),
	} {
		d, _ := cacheDeps(pts)
		assert.NotContains(t, keys(Detect(context.Background(), d)), "cache-full", name)
	}
}

func TestDetect_CacheWatchdogEvents(t *testing.T) {
	pts := authPoints(0, 0, 0)
	pts[0].Event = store.CacheScriptKilled
	pts[2] = store.CacheSample{At: pts[2].At, Max: 64 << 20, Event: store.CacheRestarted}
	d, _ := cacheDeps(pts)
	got := Detect(context.Background(), d)

	k := find(t, got, "cache-script-killed:"+pts[0].At.UTC().Format(time.RFC3339))
	assert.True(t, k.Event)
	assert.Contains(t, k.Detail, "stopped it")
	r := find(t, got, "cache-restarted:"+pts[2].At.UTC().Format(time.RFC3339))
	assert.True(t, r.Event)
	assert.Contains(t, r.Detail, "restarted Valkey")
	assert.NotEmpty(t, r.Fix)
}

func TestDetect_CacheModuleOff(t *testing.T) {
	d, _ := cacheDeps(authPoints(0, 500))
	read := false
	d.Cache = func(context.Context, time.Time) ([]store.CacheSample, error) {
		read = true
		return authPoints(0, 500), nil
	}
	d.Modules = modules.Defaults()
	got := keys(Detect(context.Background(), d))
	assert.False(t, read, "module off: the cache samples are not read")
	for _, k := range got {
		assert.NotContains(t, k, "cache")
	}
}

func TestDetect_CacheUnreadableKeeps(t *testing.T) {
	d, _ := cacheDeps(nil)
	d.Cache = func(context.Context, time.Time) ([]store.CacheSample, error) { return nil, errors.New("unreachable") }
	got := Detect(context.Background(), d)
	var keep []string
	for _, p := range got {
		if p.Keep {
			keep = append(keep, p.Key)
		}
	}
	require.Equal(t, []string{"cache-"}, keep, "the cache alerts stay as they are, without a resolved")
}
