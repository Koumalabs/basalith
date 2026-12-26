package console

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/testenv"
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

// refusingGuard is a Valkey that refuses one login per round.
type refusingGuard struct{ status.CacheGuard }

func (refusingGuard) Ping(context.Context) error { return nil }
func (refusingGuard) Close()                     {}
func (refusingGuard) RefusedLogins(context.Context) ([]string, []cache.RefusedLogin, error) {
	return nil, []cache.RefusedLogin{{User: "default", Client: netip.MustParseAddr("203.0.113.7")}}, nil
}

// The watchdog starts before Postgres and reports nothing until the collector
// is open: opening it is what gives the watchdog the names of the accesses.
func TestOpenCollector_WatchdogReportsRefusals(t *testing.T) {
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	var journal bytes.Buffer
	wd := status.NewCacheWatchdog(func(context.Context) (status.CacheGuard, error) { return refusingGuard{}, nil }, &journal, log)
	wd.Check(ctx)
	wd.Check(ctx)
	require.Empty(t, journal.String())

	cfg := config.Config{
		AdminDSN: s.AdminDSN, PoolerAdminDSN: s.PoolerAdminDSN, PgBouncerProjectsFile: s.ProjectsFile,
		AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword,
		BackendHost: s.BackendHost, BackendPort: s.BackendPort, ICULocale: "en-US",
		Settings: config.Settings{Modules: modules.Defaults()},
	}
	_, closeAll, err := openCollector(ctx, cfg, log, wd)
	require.NoError(t, err)
	defer closeAll()
	wd.Check(ctx)
	assert.Equal(t, guard.CacheRefusalLine(netip.MustParseAddr("203.0.113.7")), journal.String())
}
