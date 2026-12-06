package store

import (
	"testing"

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
