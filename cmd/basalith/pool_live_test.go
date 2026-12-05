package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/system"
)

func TestPoolValues(t *testing.T) {
	v, err := poolValues(map[string]string{
		"default_pool_size": "20", "reserve_pool_size": "5", "max_client_conn": "1000", "pool_mode": "transaction", "listen_port": "6432",
	})
	require.NoError(t, err)
	assert.Equal(t, 20, v.PoolSize)
	assert.Equal(t, 5, v.Reserve)
	assert.Equal(t, 1000, v.MaxClients)
	assert.Equal(t, "transaction", v.Mode)
	assert.Zero(t, v.MaxConnections)

	_, err = poolValues(map[string]string{"default_pool_size": "x"})
	assert.ErrorContains(t, err, "default_pool_size unreadable")
	_, err = poolValues(map[string]string{"default_pool_size": "1", "reserve_pool_size": "1", "max_client_conn": "1"})
	assert.ErrorContains(t, err, "pool_mode unreadable")
}

// Only doctor reads the pool settings: the inventory (once a minute),
// status and upgrade share healthDeps and must not open a
// connection to PgBouncer or run docker exec.
func TestPoolLive_OnlyForDoctor(t *testing.T) {
	deps := healthDeps(config.Config{}, system.Files{Root: t.TempDir()})
	assert.Nil(t, deps.PoolLive)

	svc := healthService{deps: deps}
	assert.Nil(t, svc.deps.PoolLive)
	withPool, ok := svc.WithPool().(healthService)
	require.True(t, ok)
	assert.NotNil(t, withPool.deps.PoolLive)
	assert.Nil(t, svc.deps.PoolLive, "doctor's copy does not change the original")
}
