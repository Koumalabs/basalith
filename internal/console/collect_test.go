package console

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/units"
)

func TestRunWithRetry_RetriesUntilOpen(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	var waits []time.Duration
	sleep := func(_ context.Context, d time.Duration) bool { waits = append(waits, d); return true }
	calls, ran, closed := 0, false, false
	open := func(context.Context) (func(context.Context), func(), error) {
		calls++
		if calls <= 7 {
			return nil, nil, errors.New("connection postgres://u:s3cret@127.0.0.1/db refused")
		}
		return func(context.Context) { ran = true }, func() { closed = true }, nil
	}
	err := runWithRetry(context.Background(), log, []string{"s3cret"}, time.Second, 30*time.Second, sleep, open)
	require.NoError(t, err)
	assert.Equal(t, 8, calls)
	assert.True(t, ran)
	assert.True(t, closed)
	s := time.Second
	assert.Equal(t, []time.Duration{s, 2 * s, 4 * s, 8 * s, 16 * s, 30 * s, 30 * s}, waits)
	assert.Equal(t, 7, bytes.Count(buf.Bytes(), []byte("\n")), "one line per failure")
	assert.NotContains(t, buf.String(), "s3cret")
}

func TestRunWithRetry_CancelledDuringWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	sleep := func(ctx context.Context, _ time.Duration) bool { cancel(); <-ctx.Done(); return false }
	open := func(context.Context) (func(context.Context), func(), error) {
		calls++
		return nil, nil, errors.New("not ready")
	}
	err := runWithRetry(ctx, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), nil, time.Second, 30*time.Second, sleep, open)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
}

func TestCacheDialer_OnlyWithModule(t *testing.T) {
	cfg := config.Config{Settings: config.Settings{Modules: modules.Defaults()}}
	assert.Nil(t, cacheDialer(cfg), "cache module off by default: the collector never dials Valkey")
	cfg.Modules = modules.Defaults()
	cfg.Modules[modules.Cache] = true
	cfg.ValkeySocket = filepath.Join(t.TempDir(), "absent.sock")
	dial := cacheDialer(cfg)
	require.NotNil(t, dial)
	a, err := dial(context.Background())
	require.Error(t, err)
	assert.Nil(t, a, "a failed dial gives a nil interface")
}

// The watchdog runs only with the cache module on; Valkey absent is a quiet
// round, dialed again on the next one.
func TestCacheWatchdog_OnlyWithModule(t *testing.T) {
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	cfg := config.Config{Settings: config.Settings{Modules: modules.Defaults()}}
	assert.Nil(t, cacheWatchdog(cfg, log), "cache module off by default: no watchdog")
	cfg.Modules = modules.Defaults()
	cfg.Modules[modules.Cache] = true
	cfg.ValkeySocket = filepath.Join(t.TempDir(), "absent.sock")
	w := cacheWatchdog(cfg, log)
	require.NotNil(t, w)
	w.Check(context.Background())
	assert.Empty(t, w.Event())
}

// The engine gets its cache handle only with the module on; Valkey absent
// does not stop the engine from opening: the handle dials on demand.
func TestWithCache(t *testing.T) {
	cfg := config.Config{Settings: config.Settings{Modules: modules.Defaults()}}
	var s engine.Settings
	closeCache := WithCache(cfg, &s)
	closeCache()
	assert.Nil(t, s.Cache, "module off: no cache")
	assert.Empty(t, s.CachePendingDir)

	cfg.Modules = modules.Defaults()
	cfg.Modules[modules.Cache] = true
	cfg.ValkeySocket = filepath.Join(t.TempDir(), "absent.sock")
	closeCache = WithCache(cfg, &s)
	defer closeCache()
	require.NotNil(t, s.Cache)
	assert.Equal(t, 6380, s.CachePort)
	assert.Equal(t, units.CachePendingDeleteDir, s.CachePendingDir)
	_, err := s.Cache.Users(context.Background())
	require.Error(t, err, "Valkey absent: an error of the call, not of the startup")
}
