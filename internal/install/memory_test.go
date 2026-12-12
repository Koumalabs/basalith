package install

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolsettings"
)

// busy makes the machine 8 GiB in all, with only avail left free.
func (fx *fixture) busy(avail uint64) {
	fx.inst.Host.Resources = func() (int, uint64, uint64, string, error) {
		return 4, 8 << 30, 76 << 30, "amd64", nil
	}
	fx.inst.Host.MemAvailable = func() (uint64, error) { return avail, nil }
}

func doneState(steps ...int) State {
	st := State{Done: map[string]string{}}
	for _, n := range steps {
		st.Done[strconv.Itoa(n)] = time.Now().UTC().Format(time.RFC3339)
	}
	return st
}

func TestMemoryBase(t *testing.T) {
	recorded := func(base uint64, steps ...int) State {
		st := doneState(steps...)
		st.Installed = &Installed{MemoryBase: base}
		return st
	}
	withDocker := doneState(1, 2, 3)
	withDocker.Installed = &Installed{DockerPackages: []string{"docker-ce"}}
	set2G := config.DefaultSettings()
	set2G.PostgresMemory = 2 << 30
	def := config.DefaultSettings()
	set20G := config.DefaultSettings()
	set20G.PostgresMemory = 20 << 30

	for _, c := range []struct {
		name  string
		avail uint64
		st    State
		set   config.Settings
		want  uint64
	}{
		{"existing server, no record: total RAM", 2 << 30, doneState(1, 2, 3, 4, 5, 6, 7, 8), def, 8 << 30},
		{"existing server with a Docker record but no base: total RAM", 2 << 30, func() State {
			s := doneState(1, 2, 3, 4, 5, 6, 7, 8)
			s.Installed = &Installed{DockerPackages: []string{"docker-ce"}}
			return s
		}(), def, 8 << 30},
		{"first install, busy: what is free", 2 << 30, State{}, def, 2 << 30},
		{"first install after the Docker record (step 1 done): what is free", 2 << 30, withDocker, def, 2 << 30},
		{"first install, almost empty: total RAM", 7 << 30, State{}, def, 8 << 30},
		{"first install, at 80 %: total RAM", 8 << 30 / 10 * 8, State{}, def, 8 << 30},
		{"first install, almost nothing free: the floor", 300 << 20, State{}, def, 512 << 20},
		{"recorded base", 7 << 30, recorded(3<<30, 1, 2, 3, 4), def, 3 << 30},
		{"setting", 7 << 30, recorded(3<<30, 1, 2, 3, 4), set2G, 2 << 30},
		{"setting on an existing server", 7 << 30, doneState(1, 2, 3, 4), set2G, 2 << 30},
		{"setting beyond the RAM: the RAM", 7 << 30, doneState(1, 2, 3, 4), set20G, 8 << 30},
	} {
		t.Run(c.name, func(t *testing.T) {
			fx := newFixture(t)
			fx.busy(c.avail)
			got, err := fx.inst.memoryBase(c.st, c.set)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

// A first install on a busy server: the base is what is free, recorded once;
// Postgres and the cache are sized from it.
func TestRun_BusyServerSizesFromFreeMemory(t *testing.T) {
	fx := newFixture(t)
	fx.busy(2 << 30)
	calls := fx.fakeCache()
	in := fx.inputs()
	in.With = []modules.Name{modules.Cache}
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)

	st := fx.state()
	require.NotNil(t, st.Installed)
	assert.Equal(t, uint64(2<<30), st.Installed.MemoryBase)
	raw, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "shared_buffers = 512MB\n")
	require.Len(t, calls.ensure, 1)
	assert.Equal(t, int64(2<<30)/10, calls.ensure[0].MaxMemory)
	assert.Equal(t, "Postgres memory: 512 MB (shared buffers), cache: 205 MB", sum.Memory)

	// Later, more memory free: the recorded base stays.
	fx.inst.Host.MemAvailable = func() (uint64, error) { return 8 << 30, nil }
	got, err := fx.inst.memoryBase(fx.state(), fx.settings())
	require.NoError(t, err)
	assert.Equal(t, uint64(2<<30), got)
}

// The Docker record made by step 1 does not hide a first install: the base
// is still measured and added to the record.
func TestRun_BaseAddedToDockerRecord(t *testing.T) {
	fx := newFixture(t)
	fx.busy(2 << 30)
	fx.writeState(map[string]any{
		"version":   1,
		"done":      map[string]any{},
		"installed": map[string]any{"dockerPackages": []string{"docker.io"}},
	})
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	st := fx.state()
	require.NotNil(t, st.Installed)
	assert.Equal(t, []string{"docker.io"}, st.Installed.DockerPackages)
	assert.Equal(t, uint64(2<<30), st.Installed.MemoryBase)
}

// A dedicated machine: total RAM, and nothing recorded (it follows the RAM
// as before).
func TestRun_DedicatedServerTotalRAM(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	st := fx.state()
	require.NotNil(t, st.Installed)
	assert.Zero(t, st.Installed.MemoryBase)
	raw, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "shared_buffers = "+strconv.Itoa(pgsetup.Tune(testRAM, 100).SharedBuffersMB)+"MB\n")
}

// A server installed by v0.2.0 (no record) that updates on a busy machine:
// Postgres is tuned from the total RAM as before, nothing recorded, the
// settings digest unchanged.
func TestReconcile_ExistingServerKeepsTotalRAM(t *testing.T) {
	fx := reconcileFixture(t)
	fx.busy(2 << 30)
	fx.inst.Host.Resources = func() (int, uint64, uint64, string, error) {
		return 4, testRAM, 76 << 30, "amd64", nil
	}
	fx.writePgConf(func(s string) string { return s })
	digest := fx.state().SettingsDigest
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	raw, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Equal(t, string(pgsetup.Tune(testRAM, 100).Conf()), string(raw))
	assert.Nil(t, fx.state().Installed)
	assert.Equal(t, digest, fx.state().SettingsDigest)
}

// The setting wins; it is never written into the state, where the first
// install still records its own measure (used if the setting goes).
func TestRun_PostgresMemorySetting(t *testing.T) {
	fx := newFixture(t)
	fx.busy(3 << 30)
	fx.writeConf(confWith(fx.settings(), map[string]string{config.KeyPostgresMemory: "2G"}))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	raw, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "shared_buffers = 512MB\n")
	assert.Equal(t, "2G", fx.conf()[config.KeyPostgresMemory])
	in := fx.state().Installed
	require.NotNil(t, in)
	assert.Equal(t, uint64(3<<30), in.MemoryBase, "the measure, not the setting")
}

// A setting beyond the machine's RAM is capped at it, with one line in the log.
func TestRun_PostgresMemoryCappedAtRAM(t *testing.T) {
	fx := newFixture(t)
	fx.busy(7 << 30)
	fx.writeConf(confWith(fx.settings(), map[string]string{config.KeyPostgresMemory: "20G"}))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	raw, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "shared_buffers = 2048MB\n")
	assert.Contains(t, fx.log.String(), "BASALITH_POSTGRES_MEMORY (20 GB) is more than this machine's memory (8.0 GB): Basalith uses 8.0 GB.")
}

func TestRun_PostgresMemoryInvalidRefused(t *testing.T) {
	fx := newFixture(t)
	fx.writeConf(confWith(fx.settings(), map[string]string{config.KeyPostgresMemory: "100M"}))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.Error(t, err)
	assert.Contains(t, err.Error(), config.KeyPostgresMemory)
	assert.Contains(t, err.Error(), "256M")
}

// The pool re-tune uses the recorded base, not the RAM.
func TestApplyPool_UsesMemoryBase(t *testing.T) {
	px := newPoolFx(t)
	st := px.state()
	if st.Installed == nil {
		st.Installed = &Installed{}
	}
	st.Installed.MemoryBase = 2 << 30
	require.NoError(t, st.Save())
	want := with(func(v *poolsettings.Values) { v.MaxConnections = 200 })
	r := px.apply(px.change(want, true))
	require.Len(t, px.tunings, 1, r.Message)
	tu := pgsetup.Tune(2<<30, 200)
	tu.Port = 5432
	assert.Equal(t, tu, px.tunings[0])
}
