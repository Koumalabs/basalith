package console

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/poolersetup"
)

func TestPoolConfigFrom(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pgbouncer.ini")
	require.NoError(t, os.WriteFile(p, poolersetup.DefaultConfig(6543).Ini(), 0o644))
	c, err := poolConfigFrom(p)
	require.NoError(t, err)
	assert.Equal(t, engine.PoolConfig{Read: true, Mode: "transaction", PoolSize: 10, ReservePoolSize: 5, ReserveTimeoutSeconds: 5, MaxClientConn: 1000, ServerIdleTimeoutSeconds: 60}, c)
	c, err = poolConfigFrom(filepath.Join(t.TempDir(), "absent.ini"))
	require.Error(t, err)
	assert.Equal(t, engine.PoolConfig{}, c)
}

func TestPoolService_LogsUnreadableIniSpaced(t *testing.T) {
	var buf bytes.Buffer
	now := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	p := newPoolService(nil, filepath.Join(dir, "pgbouncer.ini"), slog.New(slog.NewTextHandler(&buf, nil)), func() time.Time { return now })
	for range 6 {
		assert.False(t, p.config().Read)
		now = now.Add(10 * time.Second)
	}
	assert.Equal(t, 1, strings.Count(buf.String(), "unreadable"), buf.String())
	now = now.Add(5 * time.Minute)
	p.config()
	assert.Equal(t, 2, strings.Count(buf.String(), "unreadable"), buf.String())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pgbouncer.ini"), poolersetup.DefaultConfig(6543).Ini(), 0o644))
	assert.True(t, p.config().Read)
	assert.Contains(t, buf.String(), "readable again")
}
