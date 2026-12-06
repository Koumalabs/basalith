package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/testenv"
)

// realPoolFx: an installed machine (fake runner) whose basalith.conf
// points to a real Postgres and a real PgBouncer, with two projects. The budget
// is read from this Postgres (engine.PoolUsageAt), and PgBouncer is the real one
// (poolersetup.ApplySettings); setMax must never be called.
func realPoolFx(t *testing.T) (*poolFx, *testenv.Stack, context.Context) {
	t.Helper()
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	e, err := engine.Open(ctx, s.AdminDSN, engine.Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword},
		engine.NewPgBouncerPooler(s.ProjectsFile, s.PoolerAdminDSN, s.BackendHost, s.BackendPort),
		engine.Settings{PublicHost: s.PoolerHost, PoolerPort: s.PoolerPort, SSLMode: "disable", ICULocale: "en-US",
			BackendHost: s.BackendHost, BackendPort: s.BackendPort})
	require.NoError(t, err)
	t.Cleanup(e.Close)
	for _, n := range []string{"app1", "app2"} {
		_, err := e.Create(ctx, n, engine.CreateOptions{})
		require.NoError(t, err)
	}

	px := newPoolFx(t)
	px.inst.hooks.poolUsage, px.inst.hooks.applyPooler = nil, nil
	px.inst.hooks.setMax = func(context.Context, system.Runner, system.Files, pgsetup.Tuning, string, pgsetup.Pauser) (pgsetup.MaxResult, error) {
		t.Error("setMax called")
		return pgsetup.MaxResult{}, nil
	}
	conf := px.conf()
	conf["BASALITH_ADMIN_DSN"] = s.AdminDSN
	conf["BASALITH_POOLER_ADMIN_DSN"] = s.PoolerAdminDSN
	px.writeConf(conf)
	return px, s, ctx
}

func TestApplyPool_BudgetRefused(t *testing.T) {
	px, _, ctx := realPoolFx(t)
	u, err := engine.PoolUsageAt(ctx, px.conf()["BASALITH_ADMIN_DSN"])
	require.NoError(t, err)
	require.Equal(t, []string{"app1", "app2"}, u.Bases)

	ini := filepath.Join(px.root, poolersetup.IniPath)
	before, err := os.ReadFile(ini)
	require.NoError(t, err)
	r := px.inst.ApplyPool(ctx, px.change(with(func(v *poolsettings.Values) { v.PoolSize = 60 }), false))
	assert.Equal(t, poolsettings.StateRefused, r.State)
	assert.True(t, strings.HasPrefix(r.Message, "the pools could open"), r.Message)
	assert.Contains(t, r.Message, "Postgres accepts 97")
	after, err := os.ReadFile(ini)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestApplyPool_StaleDigest(t *testing.T) {
	px, s, ctx := realPoolFx(t)
	live, err := poolersetup.ShowConfig(ctx, s.PoolerAdminDSN)
	require.NoError(t, err)

	ch := px.change(with(func(v *poolsettings.Values) { v.PoolSize = 20 }), false)
	ini := filepath.Join(px.root, poolersetup.IniPath)
	edited, err := os.ReadFile(ini)
	require.NoError(t, err)
	edited = append(edited, []byte("; edited by hand\n")...)
	require.NoError(t, os.WriteFile(ini, edited, 0o644))

	r := px.inst.ApplyPool(ctx, ch)
	assert.Equal(t, poolsettings.StateRefused, r.State)
	assert.Equal(t, "the settings changed since the page was opened, reload it", r.Message)
	got, err := os.ReadFile(ini)
	require.NoError(t, err)
	assert.Equal(t, edited, got, "pgbouncer.ini not rewritten")
	still, err := poolersetup.ShowConfig(ctx, s.PoolerAdminDSN)
	require.NoError(t, err)
	assert.Equal(t, live["default_pool_size"], still["default_pool_size"], "PgBouncer read nothing")
}
