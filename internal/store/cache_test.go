package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCacheSamples(t *testing.T) {
	st, _, ctx := openStore(t)
	_, ok, err := st.LatestCacheSample(ctx)
	require.NoError(t, err)
	assert.False(t, ok, "no sample yet")

	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	a := CacheSample{At: t0, Used: 10 << 20, Max: 64 << 20, Evicted: 3, AuthFailures: 95, Clients: 4}
	b := CacheSample{At: t0.Add(time.Minute), Max: 64 << 20, Event: CacheRestarted}
	require.NoError(t, st.InsertCacheSample(ctx, a))
	require.NoError(t, st.InsertCacheSample(ctx, b))
	require.NoError(t, st.InsertCacheSample(ctx, b), "a second write of the same minute is ignored")

	got, ok, err := st.LatestCacheSample(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, got.At.Equal(b.At))
	assert.Equal(t, CacheRestarted, got.Event)

	all, err := st.CacheSince(ctx, t0)
	require.NoError(t, err)
	require.Len(t, all, 2)
	all[0].At = all[0].At.UTC()
	assert.Equal(t, a, all[0])
	after, err := st.CacheSince(ctx, t0.Add(30*time.Second))
	require.NoError(t, err)
	assert.Len(t, after, 1)

	require.NoError(t, st.Purge(ctx, t0.Add(30*time.Second), 100, 100))
	all, err = st.CacheSince(ctx, t0.Add(-time.Hour))
	require.NoError(t, err)
	assert.Len(t, all, 1, "the purge removes old cache samples too")
}
