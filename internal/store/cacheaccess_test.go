package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCacheAccessDates(t *testing.T) {
	st, _, ctx := openStore(t)
	require.NoError(t, st.RecordCacheAccess(ctx, "a"))
	require.NoError(t, st.RecordCacheAccess(ctx, "b"))
	require.NoError(t, st.RecordCacheAccess(ctx, "a"), "recording twice keeps one row")

	d, err := st.CacheAccessDates(ctx)
	require.NoError(t, err)
	assert.Len(t, d, 2)
	assert.Contains(t, d, "a")
	assert.Contains(t, d, "b")

	require.NoError(t, st.ForgetCacheAccess(ctx, "b"))
	d, err = st.CacheAccessDates(ctx)
	require.NoError(t, err)
	assert.Len(t, d, 1)
	assert.Contains(t, d, "a")

	require.NoError(t, st.RecordCacheAccess(ctx, "c"))
	require.NoError(t, st.PruneCacheAccesses(ctx, []string{"c"}))
	d, err = st.CacheAccessDates(ctx)
	require.NoError(t, err)
	assert.Len(t, d, 1)
	assert.Contains(t, d, "c")

	require.NoError(t, st.PruneCacheAccesses(ctx, nil))
	d, err = st.CacheAccessDates(ctx)
	require.NoError(t, err)
	assert.Empty(t, d)
}

// The names outlive the accesses: a login refused on an access deleted
// lately is an app left with an old URL, not someone guessing names.
func TestCacheNames(t *testing.T) {
	st, _, ctx := openStore(t)
	now := time.Now()
	day := 24 * time.Hour
	require.NoError(t, st.SeeCacheNames(ctx, map[string]time.Time{
		"now": now, "month": now.Add(-29 * day), "old": now.Add(-31 * day),
	}))
	names, _, err := st.RecentCacheNames(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"now", "month"}, names)
	var rows int
	require.NoError(t, st.pool.QueryRow(ctx, `SELECT count(*) FROM cache_names`).Scan(&rows))
	assert.Equal(t, 2, rows, "the names past 30 days are removed")

	// An older date never replaces a newer one.
	require.NoError(t, st.SeeCacheNames(ctx, map[string]time.Time{"now": now.Add(-40 * day), "month": now}))
	names, _, err = st.RecentCacheNames(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"now", "month"}, names)

	// Deleting every access keeps the names.
	require.NoError(t, st.PruneCacheAccesses(ctx, nil))
	require.NoError(t, st.SeeCacheNames(ctx, nil))
	names, _, err = st.RecentCacheNames(ctx)
	require.NoError(t, err)
	assert.Len(t, names, 2)
}

// A name that aged in the table without a write since is not recent.
func TestCacheNames_AgedRow(t *testing.T) {
	st, _, ctx := openStore(t)
	_, err := st.pool.Exec(ctx, `INSERT INTO cache_names (name, seen_at) VALUES ('old', now() - interval '31 days')`)
	require.NoError(t, err)
	names, _, err := st.RecentCacheNames(ctx)
	require.NoError(t, err)
	assert.Empty(t, names)
}

// On a server that already ran, the accesses deleted before this table came
// are unknown: the memory is complete only 30 days later.
func TestCacheNames_Complete(t *testing.T) {
	st, s, ctx := openStore(t)
	complete := func() bool {
		t.Helper()
		_, ok, err := st.RecentCacheNames(ctx)
		require.NoError(t, err)
		return ok
	}
	assert.True(t, complete(), "new server: no access to have forgotten")

	// The schema of an older version, in use, then the update.
	_, err := st.pool.Exec(ctx, `DROP TABLE cache_names, cache_names_since`)
	require.NoError(t, err)
	require.NoError(t, st.InsertSample(ctx, Sample{At: time.Now()}, nil))
	for range 2 {
		again, err := Open(ctx, s.AdminDSN)
		require.NoError(t, err)
		again.Close()
		assert.False(t, complete())
	}
	_, err = st.pool.Exec(ctx, `UPDATE cache_names_since SET since = now() - interval '31 days'`)
	require.NoError(t, err)
	assert.True(t, complete())
}
