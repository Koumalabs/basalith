package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/poolsettings"
)

// PoolUsage reads what the budget counts besides the settings: the project
// databases, the ceiling of the accounts (except accounts being deleted; with no
// ceiling: -1), that of the explorer roles and the reserved connections
// of Postgres. The budget that comes out is the one of the Pool page.
func TestPoolUsage(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	_, err = e.Create(ctx, "app2", CreateOptions{})
	require.NoError(t, err)
	_, err = e.CreateAccount(ctx, "app1", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 5})
	require.NoError(t, err)
	_, err = e.CreateAccount(ctx, "app2", AccountSpec{Name: "free", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `ALTER ROLE "app2.free" CONNECTION LIMIT -1`)
	require.NoError(t, err)
	_, err = e.CreateAccount(ctx, "app1", AccountSpec{Name: "old", Preset: PresetRead, ConnLimit: 3})
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `COMMENT ON ROLE "app1.old" IS 'basalith-account-deletion:v2:app1'`)
	require.NoError(t, err)

	u, err := e.PoolUsage(ctx)
	require.NoError(t, err)
	assert.Equal(t, poolsettings.Usage{
		Bases:             []string{"app1", "app2"},
		AccountLimits:     []int{5, -1},
		ExplorerLimits:    []int{ExplorerConnLimit, ExplorerConnLimit},
		SuperuserReserved: 3,
		Reserved:          0,
	}, u)

	r, err := e.Pool(ctx, "app1", func() PoolConfig { return testPoolConf })
	require.NoError(t, err)
	require.NotNil(t, r.Budget)
	v := poolsettings.Values{PoolSize: testPoolConf.PoolSize, Reserve: testPoolConf.ReservePoolSize, Mode: testPoolConf.Mode,
		MaxClients: testPoolConf.MaxClientConn, MaxConnections: r.Postgres.Max}
	b := poolsettings.BudgetOf(v, u)
	assert.Equal(t, r.Budget.Total, b.Total)
	assert.Equal(t, r.Budget.Available, b.Available)
	assert.Equal(t, r.Budget.Accounts, b.Accounts)
	assert.Equal(t, r.Budget.Explorer, b.Explorer)
	assert.Equal(t, r.Budget.Migrations, b.Migrations)

	// Same read without an open engine (the root service bootstraps nothing).
	u2, err := PoolUsageAt(ctx, e.stack.AdminDSN)
	require.NoError(t, err)
	assert.Equal(t, u, u2)
}

// More databases or roles than the read takes: an error, not an
// underestimated budget.
func TestPoolUsage_TooMany(t *testing.T) {
	e, ctx := openEngine(t, nil)
	for _, n := range []string{"app1", "app2"} {
		_, err := e.Create(ctx, n, CreateOptions{})
		require.NoError(t, err)
	}
	// Two explorer roles and one account: three roles.
	_, err := e.CreateAccount(ctx, "app1", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 5})
	require.NoError(t, err)
	_, err = readPoolUsageLimit(ctx, e.pool, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more than 1 project databases")
	_, err = readPoolUsageLimit(ctx, e.pool, 2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more than 2 roles")
	_, err = readPoolUsageLimit(ctx, e.pool, 3)
	require.NoError(t, err)
}
