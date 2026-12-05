package engine

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestOpen_DefaultConnectTimeout(t *testing.T) {
	e, _ := openEngine(t, nil)
	require.Equal(t, 10*time.Second, e.connCfg.ConnectTimeout)
	require.Equal(t, 10*time.Second, e.pool.Config().ConnConfig.ConnectTimeout)
}

func TestPooler_DefaultConnectTimeout(t *testing.T) {
	p := NewPgBouncerPooler("/x", "postgres://a:b@localhost:6432/pgbouncer", "postgres", 5432)
	cfg, err := p.adminConfig()
	require.NoError(t, err)
	require.Equal(t, 10*time.Second, cfg.ConnectTimeout)

	// An explicit DSN value is respected.
	p = NewPgBouncerPooler("/x", "postgres://a:b@localhost:6432/pgbouncer?connect_timeout=3", "postgres", 5432)
	cfg, err = p.adminConfig()
	require.NoError(t, err)
	require.Equal(t, 3*time.Second, cfg.ConnectTimeout)
}

func TestWithConnectTimeout(t *testing.T) {
	cfg, err := pgx.ParseConfig("postgres://a@localhost/x")
	require.NoError(t, err)
	withConnectTimeout(&cfg.Config)
	require.Equal(t, 10*time.Second, cfg.ConnectTimeout)
	cfg.ConnectTimeout = 2 * time.Second
	withConnectTimeout(&cfg.Config)
	require.Equal(t, 2*time.Second, cfg.ConnectTimeout)
}
