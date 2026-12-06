package engine

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testPoolConf = PoolConfig{Read: true, Mode: "transaction", PoolSize: 10, ReservePoolSize: 5, ReserveTimeoutSeconds: 5, MaxClientConn: 1000}

func TestBudgetOf(t *testing.T) {
	b := budgetOf(testPoolConf, PostgresLive{Max: 100, SuperuserReserved: 3}, []string{"blog", "boutique"}, []int{5, 2}, []int{10, 10})
	assert.Equal(t, PoolBudget{
		Available:  97,
		Bases:      []BudgetBase{{Name: "blog", Size: 15}, {Name: "boutique", Size: 15}},
		Migrations: 16, Accounts: 7, Explorer: 20, Total: 73, Margin: 24,
	}, b)

	// An account without a ceiling (-1) counts all that its pools can open.
	b = budgetOf(testPoolConf, PostgresLive{Max: 50, SuperuserReserved: 3, Reserved: 2}, []string{"a"}, []int{-1}, nil)
	assert.Equal(t, 23, b.Accounts)
	assert.Equal(t, 45, b.Available)
	assert.Equal(t, 15+8+23, b.Total)
	assert.Equal(t, 45-46, b.Margin, "negative margin allowed")
}

// closedPooler: a pooler whose console does not answer (closed port).
func closedPooler(t *testing.T) *PgBouncerPooler {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return NewPgBouncerPooler(t.TempDir()+"/projects.ini", fmt.Sprintf("postgres://admin:pw@127.0.0.1:%d/pgbouncer", port), "postgres", 5432)
}

// mutePooler: the console accepts the TCP connection and never answers.
func mutePooler(t *testing.T) *PgBouncerPooler {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	return NewPgBouncerPooler(t.TempDir()+"/projects.ini", fmt.Sprintf("postgres://admin:pw@127.0.0.1:%d/pgbouncer", port), "postgres", 5432)
}

func TestPool_RealStack(t *testing.T) {
	e, ctx := openEngine(t, nil)
	app1, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	_, err = e.Create(ctx, "app2", CreateOptions{})
	require.NoError(t, err)
	creds, err := e.CreateAccount(ctx, "app1", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	connect(t, ctx, directDSN(t, e.stack, creds.Role, creds.Password, "app1"))
	connect(t, ctx, directDSN(t, e.stack, creds.Role, creds.Password, "app1"))
	// An account being deleted: outside the budget.
	_, err = e.CreateAccount(ctx, "app1", AccountSpec{Name: "old", Preset: PresetRead, ConnLimit: 3})
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `COMMENT ON ROLE "app1.old" IS 'basalith-account-deletion:v2:app1'`)
	require.NoError(t, err)
	// A migration held by the database role, via <database>_migrate: it
	// counts only in the migrations line.
	mig := connect(t, ctx, app1.DirectURL)
	_, err = mig.Exec(ctx, "SELECT 1")
	require.NoError(t, err)

	r, err := e.Pool(ctx, "app1", func() PoolConfig { return testPoolConf })
	require.NoError(t, err)
	assert.Equal(t, e.stack.PoolerPort, r.Port)
	assert.False(t, r.TLS)
	assert.True(t, r.Pooler.Reachable)
	assert.Equal(t, 100, r.Postgres.Max)
	assert.Equal(t, 3, r.Postgres.SuperuserReserved)
	assert.GreaterOrEqual(t, r.Postgres.Open, 2)

	require.Len(t, r.Accounts, 3)
	assert.Equal(t, "app1", r.Accounts[0].Role)
	assert.Equal(t, "application", r.Accounts[0].Kind)
	assert.Equal(t, 15, r.Accounts[0].Limit)
	assert.Equal(t, "pooler", r.Accounts[0].OpenFrom)
	assert.Equal(t, ptr(0), r.Accounts[0].Open, "no application connection: the migration does not count there")
	assert.False(t, r.Accounts[0].Reached)
	assert.Equal(t, MigratePoolSize, r.MigratePoolSize)
	assert.Equal(t, "app1_migrate", r.Accounts[1].Role)
	assert.Equal(t, "migrations", r.Accounts[1].Kind)
	assert.Equal(t, 8, r.Accounts[1].Limit)
	require.NotNil(t, r.Accounts[1].Open)
	assert.GreaterOrEqual(t, *r.Accounts[1].Open, 1)
	assert.False(t, r.Accounts[1].Reached)
	assert.Equal(t, AccountConns{Role: "app1.reader", Kind: "account", Open: ptr(2), OpenFrom: "postgres", Limit: 2, Reached: true}, r.Accounts[2])

	require.NotNil(t, r.Budget)
	assert.Equal(t, []BudgetBase{{Name: "app1", Size: 15}, {Name: "app2", Size: 15}}, r.Budget.Bases)
	assert.Equal(t, 16, r.Budget.Migrations)
	assert.Equal(t, 2, r.Budget.Accounts)
	assert.Equal(t, 2*ExplorerConnLimit, r.Budget.Explorer)
	assert.Equal(t, 97, r.Budget.Available)

	// Unreadable settings: no budget, the rest is read.
	r, err = e.Pool(ctx, "app1", func() PoolConfig { return PoolConfig{} })
	require.NoError(t, err)
	assert.Nil(t, r.Budget)
	assert.Equal(t, 0, r.Accounts[0].Limit)

	// Unreachable pooler: partial answer; the application read from
	// Postgres, all connections of the role (migration included).
	real := e.pooler
	var logBuf syncBuf
	e.log = slog.New(slog.NewTextHandler(&logBuf, nil))
	clock := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return clock }
	e.pooler = closedPooler(t)
	r, err = e.Pool(ctx, "app1", func() PoolConfig { return testPoolConf })
	require.NoError(t, err)
	assert.False(t, r.Pooler.Reachable)
	assert.Equal(t, "postgres", r.Accounts[0].OpenFrom)
	require.NotNil(t, r.Accounts[0].Open)
	assert.GreaterOrEqual(t, *r.Accounts[0].Open, 1)
	assert.Nil(t, r.Accounts[1].Open)
	for range 5 { // 50 s more: no more lines
		clock = clock.Add(10 * time.Second)
		_, err = e.Pool(ctx, "app1", func() PoolConfig { return testPoolConf })
		require.NoError(t, err)
	}
	assert.Equal(t, 1, strings.Count(logBuf.String(), "unreachable"), logBuf.String())
	clock = clock.Add(5 * time.Minute)
	_, err = e.Pool(ctx, "app1", func() PoolConfig { return testPoolConf })
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(logBuf.String(), "unreachable"), logBuf.String())
	e.pooler = real
	_, err = e.Pool(ctx, "app1", func() PoolConfig { return testPoolConf })
	require.NoError(t, err)
	assert.Contains(t, logBuf.String(), "reachable again")
	e.pooler = closedPooler(t)
	assert.NotNil(t, r.Accounts[2].Open)
	assert.Equal(t, 100, r.Postgres.Max)

	// Mute pooler: bounded by poolerReadTimeout.
	e.pooler = mutePooler(t)
	start := time.Now()
	r, err = e.Pool(ctx, "app1", func() PoolConfig { return testPoolConf })
	require.NoError(t, err)
	assert.False(t, r.Pooler.Reachable)
	assert.Less(t, time.Since(start), 3*time.Second)

	read := false
	_, err = e.Pool(ctx, "absent", func() PoolConfig { read = true; return testPoolConf })
	require.ErrorIs(t, err, ErrProjectNotFound)
	assert.False(t, read, "settings read before the project check")
	_, err = e.Pool(context.Background(), "Bad Name", func() PoolConfig { return testPoolConf })
	require.ErrorIs(t, err, ErrInvalidName)
}

func ptr(n int) *int { return &n }

// syncBuf: a log buffer safe for concurrent use.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }
