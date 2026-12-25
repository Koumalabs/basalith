package install

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

// cacheCalls records the calls to the Valkey hooks.
type cacheCalls struct {
	mu       sync.Mutex
	ensure   []cachesetup.Config
	adminPws []string
	removed  int
	reloads  []string // socket|cert|key
}

// fakeCache replaces the Valkey hooks of fx; Valkey "runs" once ensured.
func (fx *fixture) fakeCache() *cacheCalls {
	c := &cacheCalls{}
	fx.inst.hooks.cache = func(_ context.Context, _ system.Runner, _ system.Files, cfg cachesetup.Config, pw string) (cachesetup.Result, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.ensure = append(c.ensure, cfg)
		c.adminPws = append(c.adminPws, pw)
		return cachesetup.Result{Changed: true}, nil
	}
	fx.inst.hooks.removeCache = func(context.Context, system.Runner) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.removed++
		return nil
	}
	fx.inst.hooks.reloadCache = func(_ context.Context, socket, _, cert, key string) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.reloads = append(c.reloads, socket+"|"+cert+"|"+key)
		return nil
	}
	return c
}

// valkeyCommands returns the docker commands run that name the Valkey
// container or image.
func (fx *fixture) valkeyCommands() []string {
	var got []string
	for _, l := range fx.fake.Lines() {
		if strings.HasPrefix(l, "docker ") && (strings.Contains(l, cachesetup.Container) || strings.Contains(l, "valkey/valkey")) {
			got = append(got, l)
		}
	}
	return got
}

func TestStepCache_ModuleOff(t *testing.T) {
	fx := newFixture(t)
	calls := fx.fakeCache()
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)

	assert.Empty(t, calls.ensure, "no Valkey")
	assert.Empty(t, fx.valkeyCommands(), "no docker call on Valkey")
	assert.Equal(t, "skipped: module off", stepDetail(fx.drain(), 9))
	nft := fx.read(firewall.NftPath)
	assert.NotContains(t, nft, "6380")
	assert.NotContains(t, nft, "basalith_cache")
	assert.True(t, fx.state().IsDone(9))
	// The secret exists anyway, for the day the module is enabled.
	assert.Len(t, fx.conf()[keyValkeyPw], 32)
}

func TestStepCache_ModuleOn(t *testing.T) {
	fx := newFixture(t)
	calls := fx.fakeCache()
	in := fx.inputs()
	in.With = []modules.Name{modules.Cache}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)

	require.Len(t, calls.ensure, 1)
	assert.Equal(t, cachesetup.Config{Port: 6380, MaxMemory: config.CacheMaxMemoryFor(int64(testRAM)), MaxClients: 1000,
		CertFile: cachesetup.CertFile, KeyFile: cachesetup.KeyFile}, calls.ensure[0])
	conf := fx.conf()
	assert.Equal(t, "on", conf[modules.Cache.Key()])
	pw := conf[keyValkeyPw]
	require.NotEmpty(t, pw)
	assert.Equal(t, pw, calls.adminPws[0])
	assert.NotContains(t, fx.log.String(), pw, "the admin password is never logged")
	assert.Contains(t, stepDetail(fx.drain(), 9), "Valkey on port 6380")

	nft := fx.read(firewall.NftPath)
	assert.Contains(t, nft, "tcp dport 6380 ct state new meter basalith_cache4")
	assert.Contains(t, nft, "tcp dport { 80, 6380, 6432 } accept")
	var spec firewall.Spec
	require.NoError(t, json.Unmarshal([]byte(fx.read(firewall.SpecPath)), &spec))
	assert.Equal(t, 6380, spec.CachePort)
}

func TestStepCache_MemorySetting(t *testing.T) {
	fx := newFixture(t)
	calls := fx.fakeCache()
	fx.writeConf(confWith(fx.settings(), map[string]string{
		modules.Cache.Key(): "on", config.KeyCacheMaxMemory: "134217728", config.KeyCacheMaxClients: "50",
	}))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	require.Len(t, calls.ensure, 1)
	assert.Equal(t, int64(134217728), calls.ensure[0].MaxMemory)
	assert.Equal(t, 50, calls.ensure[0].MaxClients)
}

func TestLoadConf_ValkeyPasswordKept(t *testing.T) {
	fx := newFixture(t)
	fx.writeConf(confWith(fx.settings(), map[string]string{keyValkeyPw: "EEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEE"}))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, "EEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEE", fx.conf()[keyValkeyPw])
}

// legacyState writes a state as Basalith v0.1.0 (8 steps, no "steps" key)
// leaves it.
func (fx *fixture) legacyState(done ...int) {
	fx.t.Helper()
	fx.markDone(done...)
	raw, err := os.ReadFile(filepath.Join(fx.root, StatePath))
	require.NoError(fx.t, err)
	require.NotContains(fx.t, string(raw), `"steps"`)
}

func TestStepCount(t *testing.T) {
	assert.Equal(t, len(steps), stepCount)
	assert.Equal(t, "Cache", steps[cacheStep-1].title)
	assert.Equal(t, legacySteps+1, cacheStep, "a new step goes last")
}

func TestLoad_LegacyFinishedStateHasCacheStep(t *testing.T) {
	fx := newFixture(t)
	fx.legacyState(1, 2, 3, 4, 5, 6, 7, 8)
	st := fx.state()
	assert.True(t, st.IsDone(9), "the cache step counts as done: the module is off on such a server")
	assert.Equal(t, len(steps), st.Steps)
}

func TestLoad_LegacyHalfStateUnchanged(t *testing.T) {
	fx := newFixture(t)
	fx.legacyState(1, 2, 3)
	st := fx.state()
	assert.Equal(t, 3, st.DoneCount())
	assert.False(t, st.IsDone(9))
}

// A server installed by v0.1.0 (8 steps done): upgrade (Reconcile), module
// and the finished-install check accept it, and nothing touches Valkey.
func TestReconcile_LegacyStateNoValkey(t *testing.T) {
	fx := newFixture(t)
	calls := fx.fakeCache()
	fx.writeConf(confWith(fx.settings(), nil))
	fx.legacyState(1, 2, 3, 4, 5, 6, 7, 8)
	fx.asInstalled()

	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Empty(t, calls.ensure)
	assert.Empty(t, calls.removed)
	assert.Empty(t, fx.valkeyCommands(), "no docker call on Valkey")
	assert.Equal(t, "skipped: module off", stepDetail(fx.drain(), 9))
	assert.Equal(t, "off", onOff(fx.confSettings().Modules.On(modules.Cache)), "upgrade never turns the cache on")

	_, _, err = fx.inst.moduleBase()
	assert.NoError(t, err, "module commands accept the state")
}

// A v0.1.0 installation stopped halfway resumes: the missing steps, the
// cache one last.
func TestRun_LegacyHalfStateResumes(t *testing.T) {
	fx := newFixture(t)
	fx.fakeCache()
	fx.legacyState(1, 2, 3)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	st := fx.state()
	for n := 1; n <= len(steps); n++ {
		assert.True(t, st.IsDone(n), "step %d", n)
	}
	raw, err := os.ReadFile(filepath.Join(fx.root, StatePath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"steps": 9`)
}

// installedWithCache installs with the cache module on, Valkey holding users
// (its ACL file exists), and the machine answering as installed.
func (fx *fixture) installedWithCache() *cacheCalls {
	fx.t.Helper()
	calls := fx.fakeCache()
	in := fx.inputs()
	in.With = []modules.Name{modules.Cache}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(fx.t, err)
	fx.drain()
	fx.asInstalled()
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-pgbouncer", out("running\n"), nil)
	fx.inst.hooks.reload = func(context.Context, string) error { return nil }
	require.NoError(fx.t, fx.inst.Files.MkdirAll(cachesetup.ACLDir, 0o700, "", ""))
	require.NoError(fx.t, fx.inst.Files.Write(cachesetup.ACLFile, []byte("user myapp on\n"), 0o600, "", ""))
	return calls
}

// Turning the cache off through install or upgrade is refused: Valkey and
// its users would stay, unconfirmed.
func TestPrepare_CacheOnToOffRefused(t *testing.T) {
	fx := newFixture(t)
	fx.installedWithCache()
	before := fx.snapshot()

	in := fx.inputs()
	in.Without = []modules.Name{modules.Cache}
	_, err := fx.inst.Run(context.Background(), in)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, MsgCacheOffRefused, se.Cause)
	assert.Contains(t, se.Fix, "sudo basalith module disable cache")
	assert.Equal(t, before, fx.snapshot(), "nothing written")

	// Edited by hand, then upgrade.
	vals := fx.conf()
	delete(vals, modules.Cache.Key())
	fx.writeConf(vals)
	_, err = fx.inst.Reconcile(context.Background())
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Fix, "sudo basalith upgrade")
	require.ErrorAs(t, fx.inst.FirewallOffCheck(context.Background()), &se, "the upgrade preflight refuses too")

	// Without the ACL file (cache already removed), the change goes through.
	require.NoError(t, os.RemoveAll(filepath.Join(fx.root, cachesetup.ACLDir)))
	_, err = fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
}

func TestReadConf_ValkeyPasswordLost(t *testing.T) {
	fx := newFixture(t)
	fx.installedWithCache()
	vals := fx.conf()
	delete(vals, keyValkeyPw)
	fx.writeConf(vals)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, MsgValkeyPasswordLost, se.Cause)
	assert.Contains(t, se.Fix, cachesetup.ACLFile)
	_, ok := fx.conf()[keyValkeyPw]
	assert.False(t, ok, "never regenerated silently")
}

func TestStepCache_RAMUnreadable(t *testing.T) {
	fx := newFixture(t)
	calls := fx.fakeCache()
	fx.inst.Host.Resources = func() (int, uint64, uint64, string, error) {
		return 0, 0, 0, "", errors.New("no /proc/meminfo")
	}
	s := fx.settings()
	s.Modules[modules.Cache] = true
	r := &run{i: fx.inst, h: fx.inst.hooks.withDefaults(), ctx: context.Background(), settings: s}
	_, err := stepCache(context.Background(), r)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "The RAM could not be measured")
	assert.Contains(t, se.Fix, config.KeyCacheMaxMemory)
	assert.Contains(t, se.Fix, LogPath)
	assert.Empty(t, calls.ensure)
}

// Off only because of --without cache (basalith.conf still says on): the
// refusal says to drop the option, not to put back a line never removed.
// Edited by hand, it keeps saying to put the line back.
func TestOffCacheCheck_FromFlag(t *testing.T) {
	fx := newFixture(t)
	fx.installedWithCache()
	require.Equal(t, "on", fx.conf()[modules.Cache.Key()])

	in := fx.inputs()
	in.Without = []modules.Name{modules.Cache}
	_, err := fx.inst.Run(context.Background(), in)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, MsgCacheOffRefused, se.Cause)
	assert.Equal(t, "Run the command again without --without cache (or with the cache box checked). To remove the cache, run sudo basalith module disable cache, which asks for confirmation.", se.Fix)

	vals := fx.conf()
	vals[modules.Cache.Key()] = "off"
	fx.writeConf(vals)
	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.ErrorAs(t, err, &se)
	assert.True(t, strings.HasPrefix(se.Fix, "Put "+modules.Cache.Key()+"=\"on\" back in "), se.Fix)
}
