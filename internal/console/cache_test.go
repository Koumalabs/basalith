package console

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
)

func TestCacheSource_ModuleOff(t *testing.T) {
	cfg := config.Config{Settings: config.Settings{Modules: modules.Set{modules.Cache: false}}}
	src, closeCache := cacheSource(cfg, nil, nil, nil)
	assert.Nil(t, src)
	closeCache()
}

func TestCacheSource_ModuleOn(t *testing.T) {
	cfg := config.Config{ValkeySocket: "/nonexistent/valkey.sock", Settings: config.Settings{Modules: modules.Set{modules.Cache: true}}}
	cfg.PublicHost = "db.example.com"
	src, closeCache := cacheSource(cfg, nil, func(context.Context) []byte { return nil }, nil)
	defer closeCache()
	require.NotNil(t, src)
	assert.Equal(t, "db.example.com", src.Host)
	assert.Equal(t, cfg.Settings.WithDefaultPorts().CachePort, src.Port)
	assert.NotNil(t, src.Latest)
	assert.NotNil(t, src.Since)
	assert.NotNil(t, src.Accesses)
}

// The command line builds the same service (basalith cache).
func TestCacheAccesses_SharedConstructor(t *testing.T) {
	off := config.Config{Settings: config.Settings{Modules: modules.Set{modules.Cache: false}}}
	svc, closeCache := CacheAccesses(off, nil, nil, nil)
	assert.Nil(t, svc)
	closeCache()

	on := config.Config{ValkeySocket: "/nonexistent/valkey.sock", Settings: config.Settings{Modules: modules.Set{modules.Cache: true}}}
	svc, closeCache = CacheAccesses(on, nil, nil, nil)
	defer closeCache()
	assert.NotNil(t, svc)
}

func TestCertPEM_NotSelfSigned(t *testing.T) {
	assert.Nil(t, CertPEM(config.Config{}, nil)(context.Background()))
}
