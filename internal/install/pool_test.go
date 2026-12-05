package install

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
)

const testRequestID = "1a2b3c4d5e6f708192a3b4c5d6e7f809"

// poolFx: an installed machine, pgbouncer.ini and the Postgres basalith.conf
// at the default values, and replacements that note the application calls
// (with the state of the result written at that moment).
type poolFx struct {
	*fixture
	calls []string
	// stateAt: the state of the result file at the time of each call.
	stateAt   []poolsettings.State
	tunings   []pgsetup.Tuning
	settings  []poolersetup.PoolSettings
	dsns      []string
	usage     poolsettings.Usage
	usageErr  error
	maxErr    error
	maxRes    pgsetup.MaxResult
	poolerErr error
	log       bytes.Buffer
}

func newPoolFx(t *testing.T) *poolFx {
	t.Helper()
	fx := newFixture(t)
	fx.installed()
	px := &poolFx{fixture: fx, usage: poolsettings.Usage{Bases: []string{"app1"}, ExplorerLimits: []int{10}, SuperuserReserved: 3}}
	ini := poolersetup.DefaultConfig(6432).Ini()
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, filepath.Dir(poolersetup.IniPath)), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, poolersetup.IniPath), ini, 0o644))
	conf, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err, "step 4 writes the Postgres basalith.conf")
	n, ok := pgsetup.ConfMax(conf)
	require.True(t, ok)
	require.Equal(t, 100, n)

	note := func(name string) {
		px.calls = append(px.calls, name)
		r, ok, err := poolsettings.ReadResult(fx.inst.Files)
		require.NoError(t, err)
		st := poolsettings.State("")
		if ok {
			st = r.State
		}
		px.stateAt = append(px.stateAt, st)
	}
	fx.inst.hooks.poolUsage = func(context.Context, string) (poolsettings.Usage, error) {
		px.calls = append(px.calls, "usage")
		return px.usage, px.usageErr
	}
	fx.inst.hooks.setMax = func(_ context.Context, _ system.Runner, _ system.Files, tu pgsetup.Tuning, pw string, _ pgsetup.Pauser) (pgsetup.MaxResult, error) {
		note("setMax")
		px.tunings = append(px.tunings, tu)
		assert.Equal(t, fx.conf()["BASALITH_POSTGRES_PASSWORD"], pw)
		if px.maxErr == nil {
			p := filepath.Join(fx.root, pgsetup.ConfPath)
			b, err := os.ReadFile(p)
			require.NoError(t, err)
			b, err = pgsetup.SetConnLines(b, tu.MaxConnections, tu.WorkMemMB)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(p, b, 0o644))
		}
		return px.maxRes, px.maxErr
	}
	fx.inst.hooks.applyPooler = func(_ context.Context, _ system.Files, iniPath, dsn string, s poolersetup.PoolSettings) error {
		note("applyPooler")
		assert.Equal(t, poolersetup.IniPath, iniPath)
		px.settings = append(px.settings, s)
		px.dsns = append(px.dsns, dsn)
		if px.poolerErr == nil {
			p := filepath.Join(fx.root, iniPath)
			b, err := os.ReadFile(p)
			require.NoError(t, err)
			b, err = poolersetup.SetPoolLines(b, s)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(p, b, 0o644))
		}
		return px.poolerErr
	}
	return px
}

// change: a console request, with the digests in force.
func (px *poolFx) change(want poolsettings.Values, restart bool) PoolChange {
	px.t.Helper()
	cur, err := poolsettings.ReadCurrent(px.inst.Files)
	require.NoError(px.t, err)
	d := cur.Digests
	return PoolChange{ID: testRequestID, Source: poolsettings.SourceConsole, At: px.inst.now(), Want: want, Digests: &d, Restart: restart, Log: &px.log}
}

func (px *poolFx) written() poolsettings.Result {
	px.t.Helper()
	r, ok, err := poolsettings.ReadResult(px.inst.Files)
	require.NoError(px.t, err)
	require.True(px.t, ok, "result written")
	return r
}

func (px *poolFx) apply(ch PoolChange) poolsettings.Result {
	px.t.Helper()
	r := px.inst.ApplyPool(context.Background(), ch)
	assert.Equal(px.t, r, px.written(), "the returned result is the one written")
	return r
}

func with(f func(*poolsettings.Values)) poolsettings.Values {
	v := poolsettings.Defaults()
	f(&v)
	return v
}

// noApplyCall: no application call.
func (px *poolFx) noApplyCall() {
	px.t.Helper()
	for _, c := range px.calls {
		assert.NotContains(px.t, []string{"setMax", "applyPooler"}, c)
	}
}

func TestApplyPool_Refusals(t *testing.T) {
	bigger := with(func(v *poolsettings.Values) { v.PoolSize = 20 })
	cases := map[string]struct {
		prep   func(px *poolFx) PoolChange
		reason string
	}{
		"installation not finished": {
			prep: func(px *poolFx) PoolChange {
				st := px.state()
				delete(st.Done, "8")
				require.NoError(t, st.Save())
				return px.change(bigger, false)
			},
			reason: "the installation is not finished: run sudo basalith install again",
		},
		"basalith.conf edited by hand": {
			prep: func(px *poolFx) PoolChange {
				conf := px.conf()
				conf[config.KeyPoolSize] = "30"
				px.writeConf(conf)
				return px.change(bigger, false)
			},
			reason: "basalith.conf has changes not applied yet: run sudo basalith install first",
		},
		"last change not finished": {
			prep: func(px *poolFx) PoolChange {
				st := px.state()
				st.SettingsDigest = ""
				require.NoError(t, st.Save())
				return px.change(bigger, false)
			},
			reason: "the last module or settings change did not finish: run sudo basalith install first",
		},
		"pgbouncer.ini changed since the page": {
			prep: func(px *poolFx) PoolChange {
				ch := px.change(bigger, false)
				p := filepath.Join(px.root, poolersetup.IniPath)
				b, err := os.ReadFile(p)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(p, append(b, []byte("; touched up\n")...), 0o644))
				return ch
			},
			reason: "the settings changed since the page was opened, reload it",
		},
		"pgbouncer.ini changed since the read of pool set": {
			prep: func(px *poolFx) PoolChange {
				ch := px.change(bigger, false)
				ch.ID, ch.Source = "", poolsettings.SourceCommand
				p := filepath.Join(px.root, poolersetup.IniPath)
				b, err := os.ReadFile(p)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(p, append(b, []byte("; touched up\n")...), 0o644))
				return ch
			},
			reason: "the settings changed since they were read, run sudo basalith pool set again",
		},
		"maximum without confirmation": {
			prep: func(px *poolFx) PoolChange {
				return px.change(with(func(v *poolsettings.Values) { v.MaxConnections = 200 }), false)
			},
			reason: "the Postgres maximum changes: the request must confirm the restart",
		},
		"out of bounds": {
			prep: func(px *poolFx) PoolChange {
				return px.change(with(func(v *poolsettings.Values) { v.PoolSize = 0 }), false)
			},
			reason: "the pool size must be between 1 and 500",
		},
		"nothing to change": {
			prep:   func(px *poolFx) PoolChange { return px.change(poolsettings.Defaults(), false) },
			reason: "nothing to change",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			px := newPoolFx(t)
			ch := c.prep(px)
			before := px.snapshot()
			r := px.apply(ch)
			assert.Equal(t, poolsettings.StateRefused, r.State)
			assert.Equal(t, c.reason, r.Message)
			assert.Equal(t, ch.ID, r.ID)
			assert.Equal(t, ch.Source, r.Source)
			px.noApplyCall()
			after := px.snapshot()
			delete(after, poolsettings.ResultPath)
			assert.Equal(t, before, after, "only the result is written")
			assert.Contains(t, px.log.String(), "result refused")
		})
	}
}

func TestApplyPool_UsageFails(t *testing.T) {
	px := newPoolFx(t)
	px.usageErr = errors.New("connection refused")
	before := px.snapshot()
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.PoolSize = 20 }), false))
	assert.Equal(t, poolsettings.StateFailed, r.State)
	assert.Equal(t, "Postgres is not responding: nothing is changed", r.Message)
	px.noApplyCall()
	after := px.snapshot()
	delete(after, poolsettings.ResultPath)
	assert.Equal(t, before, after)
}

// The usage reading is bounded: a Postgres that does not answer does not
// make the request wait beyond poolUsageTimeout; nothing is applied.
func TestApplyPool_UsageTimeout(t *testing.T) {
	px := newPoolFx(t)
	old := poolUsageTimeout
	poolUsageTimeout = 50 * time.Millisecond
	t.Cleanup(func() { poolUsageTimeout = old })
	var deadline time.Duration
	px.inst.hooks.poolUsage = func(ctx context.Context, _ string) (poolsettings.Usage, error) {
		d, ok := ctx.Deadline()
		require.True(t, ok, "the reading has a timeout")
		deadline = time.Until(d)
		<-ctx.Done()
		return poolsettings.Usage{}, ctx.Err()
	}
	before := px.snapshot()
	start := time.Now()
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.PoolSize = 20 }), false))
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.LessOrEqual(t, deadline, 50*time.Millisecond)
	assert.Equal(t, poolsettings.StateFailed, r.State)
	assert.Equal(t, "Postgres is not responding: nothing is changed", r.Message)
	px.noApplyCall()
	after := px.snapshot()
	delete(after, poolsettings.ResultPath)
	assert.Equal(t, before, after)
}

func TestApplyPool_UsageTimeoutIs15s(t *testing.T) {
	assert.Equal(t, 15*time.Second, poolUsageTimeout)
}

// A console request that became older than MaxRequestAge before
// "running" (here: a slow reading) is refused without doing anything: the
// page, which says "nothing was done" after poolPendingFor, stays right.
func TestApplyPool_StaleRequestRefusedBeforeRunning(t *testing.T) {
	px := newPoolFx(t)
	clock := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	px.inst.Now = func() time.Time { return clock }
	ch := px.change(with(func(v *poolsettings.Values) { v.MaxConnections = 200 }), true)
	usage := px.inst.hooks.poolUsage
	px.inst.hooks.poolUsage = func(ctx context.Context, dsn string) (poolsettings.Usage, error) {
		clock = clock.Add(poolsettings.MaxRequestAge + time.Second)
		return usage(ctx, dsn)
	}
	before := px.snapshot()
	r := px.apply(ch)
	assert.Equal(t, poolsettings.StateRefused, r.State)
	assert.Equal(t, "request too old, nothing was done: send it again", r.Message)
	px.noApplyCall()
	assert.NotContains(t, px.stateAt, poolsettings.StateRunning)
	after := px.snapshot()
	delete(after, poolsettings.ResultPath)
	assert.Equal(t, before, after)
}

// Just under MaxRequestAge, or without a date ("pool set"), the request goes through.
func TestApplyPool_RequestAgeLimits(t *testing.T) {
	for name, at := range map[string]func(time.Time) time.Time{
		"limit":        func(now time.Time) time.Time { return now.Add(-poolsettings.MaxRequestAge) },
		"without date": func(time.Time) time.Time { return time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			px := newPoolFx(t)
			clock := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
			px.inst.Now = func() time.Time { return clock }
			ch := px.change(with(func(v *poolsettings.Values) { v.PoolSize = 20 }), false)
			ch.At = at(clock)
			r := px.apply(ch)
			assert.Equal(t, poolsettings.StateApplied, r.State, r.Message)
		})
	}
}

func TestApplyPool_BudgetRefusedFakeUsage(t *testing.T) {
	px := newPoolFx(t)
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.PoolSize = 90 }), false))
	assert.Equal(t, poolsettings.StateRefused, r.State)
	assert.True(t, strings.HasPrefix(r.Message, "the pools could open"), r.Message)
	px.noApplyCall()
}

func TestApplyPool_Order(t *testing.T) {
	cases := map[string]struct {
		want  poolsettings.Values
		calls []string
	}{
		"maximum going up": {
			want:  with(func(v *poolsettings.Values) { v.MaxConnections = 200; v.PoolSize = 20 }),
			calls: []string{"setMax", "applyPooler"},
		},
		"maximum going down": {
			want:  with(func(v *poolsettings.Values) { v.MaxConnections = 60; v.PoolSize = 8 }),
			calls: []string{"applyPooler", "setMax"},
		},
		"only PgBouncer": {
			want:  with(func(v *poolsettings.Values) { v.Mode = "session" }),
			calls: []string{"applyPooler"},
		},
		"only the maximum": {
			want:  with(func(v *poolsettings.Values) { v.MaxConnections = 150 }),
			calls: []string{"setMax"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			px := newPoolFx(t)
			r := px.apply(px.change(c.want, c.want.MaxConnections != 100))
			require.Equal(t, poolsettings.StateApplied, r.State, r.Message)
			var applied []string
			for _, x := range px.calls {
				if x != "usage" {
					applied = append(applied, x)
				}
			}
			assert.Equal(t, c.calls, applied)
			for _, st := range px.stateAt {
				assert.Equal(t, poolsettings.StateRunning, st, "running written before any application call")
			}
		})
	}
}

func TestApplyPool_RunningWrittenFirst(t *testing.T) {
	px := newPoolFx(t)
	want := with(func(v *poolsettings.Values) { v.MaxConnections = 200 })
	var running poolsettings.Result
	px.inst.hooks.setMax = func(context.Context, system.Runner, system.Files, pgsetup.Tuning, string, pgsetup.Pauser) (pgsetup.MaxResult, error) {
		running = px.written()
		return pgsetup.MaxResult{Downtime: time.Second}, nil
	}
	px.apply(px.change(want, true))
	assert.Equal(t, poolsettings.StateRunning, running.State)
	assert.True(t, running.Restart)
	assert.False(t, running.Started.IsZero())
	require.NotNil(t, running.Before)
	assert.Equal(t, poolsettings.Defaults(), *running.Before)
	assert.Nil(t, running.After)
	assert.Equal(t, testRequestID, running.ID)
}

func TestApplyPool_Success(t *testing.T) {
	px := newPoolFx(t)
	px.maxRes = pgsetup.MaxResult{Downtime: 4200 * time.Millisecond}
	want := poolsettings.Values{PoolSize: 20, Reserve: 5, Mode: "session", MaxClients: 1000, MaxConnections: 200}
	r := px.apply(px.change(want, true))

	assert.Equal(t, poolsettings.StateApplied, r.State)
	assert.Equal(t, "Settings applied; Postgres cut off for 4.2 s", r.Message)
	assert.InDelta(t, 4.2, r.DowntimeSeconds, 0.001)
	assert.True(t, r.Restart)
	require.NotNil(t, r.After)
	assert.Equal(t, want, *r.After)
	require.NotNil(t, r.Before)
	assert.Equal(t, poolsettings.Defaults(), *r.Before)

	// Tune with the new maximum, the machine RAM and the Postgres port.
	require.Len(t, px.tunings, 1)
	tu := pgsetup.Tune(testRAM, 200)
	tu.Port = 5432
	assert.Equal(t, tu, px.tunings[0])
	require.Len(t, px.settings, 1)
	assert.Equal(t, poolersetup.PoolSettings{Mode: "session", MaxClientConn: 1000, DefaultPoolSize: 20, ReservePoolSize: 5}, px.settings[0])
	assert.Contains(t, px.dsns[0], "pgbouncer_admin")

	// basalith.conf: only the keys outside the default, in 0640 root:basalith.
	conf := px.conf()
	assert.Equal(t, "20", conf[config.KeyPoolSize])
	assert.Equal(t, "session", conf[config.KeyPoolMode])
	assert.Equal(t, "200", conf[config.KeyPGMaxConnections])
	for _, k := range []string{config.KeyPoolReserve, config.KeyPoolClients} {
		_, ok := conf[k]
		assert.False(t, ok, k+" at its default value: not written")
	}
	fi, err := os.Stat(filepath.Join(px.root, config.DefaultFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), fi.Mode().Perm())

	// The digest follows: a module change is not refused.
	s := px.fixture.settings()
	s.Pool = want
	assert.Equal(t, s.Digest(), px.state().SettingsDigest)
	_, err = px.inst.PlanModule(context.Background(), modules.Protection, false, ModuleOptions{})
	require.NoError(t, err)

	assert.Equal(t, "pool, console, request 1a2b3c4d: before size=10 reserve=5 mode=transaction clients=1000 max_connections=100; "+
		"after size=20 reserve=5 mode=session clients=1000 max_connections=200; result applied\n", px.log.String())
	for _, k := range []string{keyPostgresPw, keyAuthPw, keyAdminPw, keyExplorerPw} {
		require.NotEmpty(t, conf[k])
		assert.NotContains(t, px.log.String(), conf[k])
	}

	// A second change, without a restart: no downtime announced.
	px.calls = nil
	r = px.apply(px.change(with(func(v *poolsettings.Values) {
		v.PoolSize = 20
		v.Mode = "session"
		v.MaxConnections = 200
		v.Reserve = 2
	}), false))
	assert.Equal(t, poolsettings.StateApplied, r.State, r.Message)
	assert.Equal(t, "Settings applied", r.Message)
	assert.Zero(t, r.DowntimeSeconds)
	assert.False(t, r.Restart)
}

func TestApplyPool_CommandLog(t *testing.T) {
	px := newPoolFx(t)
	r := px.inst.ApplyPool(context.Background(), PoolChange{Source: poolsettings.SourceCommand,
		Want: with(func(v *poolsettings.Values) { v.PoolSize = 20 }), Log: &px.log})
	assert.Equal(t, poolsettings.StateApplied, r.State, r.Message)
	assert.Equal(t, poolsettings.SourceCommand, r.Source)
	assert.Equal(t, "pool, command: before size=10 reserve=5 mode=transaction clients=1000 max_connections=100; "+
		"after size=20 reserve=5 mode=transaction clients=1000 max_connections=100; result applied\n", px.log.String())
}

func TestApplyPool_MaxRolledBack(t *testing.T) {
	px := newPoolFx(t)
	px.maxErr = &pgsetup.MaxError{Cause: "Postgres does not start with max_connections = 200",
		Fix: "Postgres is running with the old value (100).", State: pgsetup.MaxRolledBack, Downtime: 30 * time.Second}
	confBefore := px.conf()
	digest := px.state().SettingsDigest
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.MaxConnections = 200; v.PoolSize = 20 }), true))
	assert.Equal(t, poolsettings.StateFailed, r.State)
	assert.Contains(t, r.Message, "Postgres does not start with max_connections = 200")
	assert.Contains(t, r.Message, "Postgres is running with the old value (100).")
	assert.Contains(t, r.Message, "PgBouncer and basalith.conf did not change")
	assert.InDelta(t, 30, r.DowntimeSeconds, 0.001)
	assert.Equal(t, []string{"setMax"}, px.calls[len(px.calls)-1:], "PgBouncer is not touched")
	assert.NotContains(t, px.calls, "applyPooler")
	assert.Equal(t, confBefore, px.conf())
	assert.Equal(t, digest, px.state().SettingsDigest)
	assert.Contains(t, px.log.String(), "result failed: Postgres does not start")
}

// A MaxError returned while the old file could not be put back: the
// message takes up its Cause, which says the real state (not a text taken from State).
func TestApplyPool_MaxDownUsesCause(t *testing.T) {
	px := newPoolFx(t)
	cause := "The old basalith.conf could not be put back (disk full) after the failure: x. Postgres is running with the new file (max_connections = 200)."
	px.maxErr = &pgsetup.MaxError{Cause: cause, Fix: "Run sudo basalith install to rewrite the file, then sudo basalith doctor.", State: pgsetup.MaxDown}
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.MaxConnections = 200 }), true))
	assert.Equal(t, poolsettings.StateFailed, r.State)
	assert.Contains(t, r.Message, cause)
	assert.NotContains(t, r.Message, "stopped")
}

func TestApplyPool_SecondHalfFails(t *testing.T) {
	px := newPoolFx(t)
	px.maxRes = pgsetup.MaxResult{Downtime: 3 * time.Second}
	px.poolerErr = errors.New("RELOAD failed: connection refused; PgBouncer is running with the old settings")
	confBefore := px.conf()
	digest := px.state().SettingsDigest
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.MaxConnections = 200; v.PoolSize = 20 }), true))
	assert.Equal(t, poolsettings.StateFailed, r.State)
	assert.Equal(t, "Postgres restarted with max_connections = 200; PgBouncer did not take the new settings: "+
		"RELOAD failed: connection refused; PgBouncer is running with the old settings. "+
		"basalith.conf keeps the old values: the next sudo basalith install will put back 100.", r.Message)
	assert.InDelta(t, 3, r.DowntimeSeconds, 0.001)
	assert.Equal(t, 1, strings.Count(strings.Join(px.calls, ","), "setMax"), "no second restart")
	assert.Equal(t, confBefore, px.conf())
	assert.Equal(t, digest, px.state().SettingsDigest)
}

// The maximum goes down: PgBouncer first; if Postgres then fails, the
// message says that PgBouncer has the new settings.
func TestApplyPool_DownThenMaxFails(t *testing.T) {
	px := newPoolFx(t)
	px.maxErr = &pgsetup.MaxError{Cause: "Postgres did not come back in 60 s with max_connections = 60",
		Fix: "Postgres is running with the old value (100).", State: pgsetup.MaxRolledBack}
	confBefore := px.conf()
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.MaxConnections = 60; v.PoolSize = 8 }), true))
	assert.Equal(t, poolsettings.StateFailed, r.State)
	assert.Contains(t, r.Message, "PgBouncer took the new settings")
	assert.Contains(t, r.Message, "Postgres did not come back in 60 s with max_connections = 60")
	assert.Contains(t, r.Message, "basalith.conf keeps the old values")
	assert.Equal(t, confBefore, px.conf())
}

// The maximum goes down, PgBouncer took the settings, Postgres fails: the
// prefix follows the returned state, so as not to say "did not change" when
// Postgres may be running with the new file.
func TestApplyPool_DownThenMaxFailsPrefixByState(t *testing.T) {
	cases := map[pgsetup.MaxState]string{
		pgsetup.MaxUntouched:  "PgBouncer took the new settings, but the Postgres maximum did not change: ",
		pgsetup.MaxRolledBack: "PgBouncer took the new settings, but the Postgres maximum did not change: ",
		pgsetup.MaxDown:       "PgBouncer took the new settings, but the change of the Postgres maximum failed: ",
	}
	for st, prefix := range cases {
		t.Run(string(st), func(t *testing.T) {
			px := newPoolFx(t)
			cause := "Postgres is running with the new file (max_connections = 60)"
			px.maxErr = &pgsetup.MaxError{Cause: cause, Fix: "Run sudo basalith doctor.", State: st}
			r := px.apply(px.change(with(func(v *poolsettings.Values) { v.MaxConnections = 60; v.PoolSize = 8 }), true))
			assert.Equal(t, poolsettings.StateFailed, r.State)
			assert.True(t, strings.HasPrefix(r.Message, prefix+cause+"."), r.Message)
		})
	}
}

// basalith.conf unreadable for config.Load (a derived key is missing): a
// failure, not a refusal; nothing is applied.
func TestApplyPool_ConfigLoadFails(t *testing.T) {
	px := newPoolFx(t)
	conf := px.conf()
	delete(conf, "BASALITH_ADMIN_DSN")
	px.writeConf(conf)
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.PoolSize = 20 }), false))
	assert.Equal(t, poolsettings.StateFailed, r.State)
	assert.Contains(t, r.Message, "nothing is changed")
	px.noApplyCall()
}

// wrapPooler makes the fake application of PgBouncer be followed by after.
func (px *poolFx) wrapPooler(after func()) {
	inner := px.inst.hooks.applyPooler
	px.inst.hooks.applyPooler = func(ctx context.Context, f system.Files, iniPath, dsn string, s poolersetup.PoolSettings) error {
		err := inner(ctx, f, iniPath, dsn, s)
		after()
		return err
	}
}

// basalith.conf cannot be written once PgBouncer has changed: the
// message says the exact state and how to keep the new values.
func TestApplyPool_ConfNotWritten(t *testing.T) {
	px := newPoolFx(t)
	dir := filepath.Join(px.root, filepath.Dir(config.DefaultFile))
	px.wrapPooler(func() { require.NoError(t, os.Chmod(dir, 0o555)) })
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	confBefore := px.conf()
	digest := px.state().SettingsDigest
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.PoolSize = 20 }), false))
	require.NoError(t, os.Chmod(dir, 0o755))

	assert.Equal(t, poolsettings.StateFailed, r.State)
	assert.Contains(t, r.Message, "PgBouncer and Postgres are running with the new values")
	assert.Contains(t, r.Message, "basalith.conf could not be written")
	assert.Contains(t, r.Message, "it keeps the old values: the next sudo basalith install will put them back")
	assert.Contains(t, r.Message, "BASALITH_POOL_SIZE=20")
	assert.Contains(t, r.Message, "then run sudo basalith install")
	assert.NotContains(t, r.Message, "pool set")
	assert.Equal(t, confBefore, px.conf())
	assert.Equal(t, digest, px.state().SettingsDigest)
}

// basalith.conf written, but the state (the digest) not recorded.
func TestApplyPool_StateNotSaved(t *testing.T) {
	px := newPoolFx(t)
	state := filepath.Join(px.root, StatePath)
	px.wrapPooler(func() {
		require.NoError(t, os.Remove(state))
		require.NoError(t, os.MkdirAll(filepath.Join(state, "blocked"), 0o755))
	})
	r := px.apply(px.change(with(func(v *poolsettings.Values) { v.PoolSize = 20 }), false))

	assert.Equal(t, poolsettings.StateFailed, r.State)
	assert.Contains(t, r.Message, "written to basalith.conf")
	assert.Contains(t, r.Message, "the install state could not be saved")
	assert.Contains(t, r.Message, "run sudo basalith install, which will apply the new values")
	assert.Contains(t, r.Message, "sudo basalith pool set and sudo basalith module enable will refuse")
	assert.Equal(t, "20", px.conf()[config.KeyPoolSize])
}

// PgBouncer held the requests during the restart: the result says they
// waited, not that Postgres was cut off.
func TestApplyPool_SuccessHeld(t *testing.T) {
	px := newPoolFx(t)
	px.maxRes = pgsetup.MaxResult{Downtime: 4200 * time.Millisecond, Paused: true}
	want := poolsettings.Values{PoolSize: 20, Reserve: 5, Mode: "transaction", MaxClients: 1000, MaxConnections: 200}
	r := px.apply(px.change(want, true))

	assert.Equal(t, poolsettings.StateApplied, r.State)
	assert.Equal(t, "Settings applied; requests through PgBouncer waited 4.2 s, none refused", r.Message)
	assert.InDelta(t, 4.2, r.DowntimeSeconds, 0.001)
	assert.True(t, r.Held)
}
