package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cacheaccess"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
)

func TestCacheAccessFrom_ModuleOff(t *testing.T) {
	cfg := config.Config{Settings: config.Settings{Modules: modules.Set{modules.Cache: false}}}
	opened := false
	svc, cleanup, err := cacheAccessFrom(context.Background(), cfg, func(context.Context) (cacheaccess.Dates, func(), error) {
		opened = true
		return nil, nil, nil
	})
	assert.ErrorIs(t, err, cacheaccess.ErrOff)
	assert.Nil(t, svc)
	assert.Nil(t, cleanup)
	assert.False(t, opened, "the store is not opened when the module is off")
}

// The date store unreachable does not fail the command: the dates come
// back as errors, which the service tolerates.
func TestCacheAccessFrom_StoreUnreachable(t *testing.T) {
	cfg := config.Config{ValkeySocket: "/nonexistent/valkey.sock", Settings: config.Settings{Modules: modules.Set{modules.Cache: true}}}
	svc, cleanup, err := cacheAccessFrom(context.Background(), cfg, func(context.Context) (cacheaccess.Dates, func(), error) {
		return nil, nil, errors.New("connection refused")
	})
	require.NoError(t, err)
	require.NotNil(t, svc)
	require.NotNil(t, cleanup)
	cleanup()
}

func TestNoDates_ReturnsErrors(t *testing.T) {
	d := noDates{err: errors.New("store unreachable")}
	ctx := context.Background()
	assert.Error(t, d.RecordCacheAccess(ctx, "a"))
	_, err := d.CacheAccessDates(ctx)
	assert.Error(t, err)
	assert.Error(t, d.ForgetCacheAccess(ctx, "a"))
	assert.Error(t, d.PruneCacheAccesses(ctx, nil))
}

// Opening the store is bounded: an unreachable Postgres never holds the
// command longer than a few seconds.
func TestStoreOpenTimeout_Short(t *testing.T) {
	assert.LessOrEqual(t, cacheStoreTimeout, 5*time.Second)
}
