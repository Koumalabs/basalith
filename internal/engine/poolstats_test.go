package engine

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPoolStatsFrom(t *testing.T) {
	cols := []string{"database", "user", "cl_active", "cl_waiting", "sv_active", "sv_idle", "sv_used", "sv_tested", "sv_login", "maxwait", "pool_mode"}
	got, err := poolStatsFrom(cols, [][]any{
		{"app1", "app1", int64(4), "2", int32(3), "1", int64(1), int64(0), int64(0), int64(7), "transaction"},
	})
	require.NoError(t, err)
	assert.Equal(t, []PoolStat{{Database: "app1", User: "app1", ClActive: 4, ClWaiting: 2, SvActive: 3, SvIdle: 1, SvUsed: 1, MaxWait: 7}}, got)

	_, err = poolStatsFrom([]string{"user", "cl_active"}, nil)
	assert.Error(t, err, "without a database column")
	_, err = poolStatsFrom([]string{"database", "user", "cl_active"}, nil)
	assert.Error(t, err, "without a cl_waiting column")
	_, err = poolStatsFrom(cols, [][]any{{"app1"}})
	assert.Error(t, err, "incomplete row")
}

func TestPools_Unreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	p := NewPgBouncerPooler(t.TempDir()+"/projects.ini", fmt.Sprintf("postgres://admin:pw@127.0.0.1:%d/pgbouncer", port), "postgres", 5432)
	_, err = p.Pools(context.Background())
	require.ErrorIs(t, err, ErrPoolerUnreachable)
}

func TestPools_RealPgBouncer(t *testing.T) {
	e, ctx := openEngine(t, nil)
	cr, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	c := connect(t, ctx, cr.DatabaseURL)
	tx, err := c.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	_, err = tx.Exec(ctx, "SELECT 1")
	require.NoError(t, err)

	p := e.pooler.(*PgBouncerPooler)
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stats, err := p.Pools(rctx)
	require.NoError(t, err)
	var found *PoolStat
	for i := range stats {
		if stats[i].Database == "app1" && stats[i].User == "app1" {
			found = &stats[i]
		}
	}
	require.NotNil(t, found, "pool app1/app1 missing: %+v", stats)
	assert.GreaterOrEqual(t, found.ClActive, 1)
	assert.GreaterOrEqual(t, found.SvActive, 1)
}
