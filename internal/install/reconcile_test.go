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

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// reconcileFixture is a machine from an earlier version: the 8
// steps are done, basalith.conf has its secrets, Postgres runs on the
// right image.
func reconcileFixture(t *testing.T) *fixture {
	t.Helper()
	fx := newFixture(t)
	fx.markDone(1, 2, 3, 4, 5, 6, 7, 8)
	// The basalith.conf of an earlier version: the secrets, the domain and
	// the pooler port, without the other settings.
	old := map[string]string{"BASALITH_PUBLIC_HOST": testDomain, "BASALITH_POOLER_PORT": "6432"}
	for k, v := range knownSecrets {
		old[k] = v
	}
	fx.writeConf(old)
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-postgres", out("running\n"), nil)
	fx.fake.On("docker inspect -f {{.Config.Image}} basalith-postgres", out(pgsetup.ImageDigest+"\n"), nil)
	fx.fake.On("docker restart basalith-postgres", out(""), nil)
	fx.fake.On("docker exec basalith-postgres psql", out(""), nil)
	return fx
}

// writePgConf writes the Postgres basalith.conf, modified by edit.
func (fx *fixture) writePgConf(edit func(string) string) {
	fx.t.Helper()
	conf := string(pgsetup.Tune(testRAM, 100).Conf())
	require.NoError(fx.t, os.MkdirAll(filepath.Join(fx.root, pgsetup.ConfDir), 0o755))
	require.NoError(fx.t, os.WriteFile(filepath.Join(fx.root, pgsetup.ConfPath), []byte(edit(conf)), 0o644))
}

func countPrefix(lines []string, prefix string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func indexOf(lines []string, prefix string) int {
	for i, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return i
		}
	}
	return -1
}

func TestReconcile_RefusesUnfinishedInstall(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3)
	_, err := fx.inst.Reconcile(context.Background())
	require.EqualError(t, err, "the installation is not finished: run sudo basalith install again")
	assert.Empty(t, fx.fake.Calls())

	// No installation started.
	fx = newFixture(t)
	_, err = fx.inst.Reconcile(context.Background())
	require.ErrorContains(t, err, "the installation is not finished")
}

// checkedRunner calls onCall before each command.
type checkedRunner struct {
	system.Runner
	onCall func(line string)
}

func (c checkedRunner) Run(ctx context.Context, cmd system.Cmd) (system.Result, error) {
	c.onCall(strings.Join(append([]string{cmd.Name}, cmd.Args...), " "))
	return c.Runner.Run(ctx, cmd)
}

func TestReconcile_OrderUsersLayoutBeforeUnits(t *testing.T) {
	fx := reconcileFixture(t)
	// v2: the basalith-logs account does not exist yet.
	fx.fake.On("id -u basalith-logs", system.Result{}, exitErr(1, ""))
	fx.fake.On("useradd", out(""), nil)

	logFile := filepath.Join(fx.root, units.PoolerLogPath)
	unitFile := filepath.Join(fx.root, units.UnitDir, units.PoolerLogService)
	require.NoFileExists(t, logFile)
	require.NoFileExists(t, unitFile)

	type snap struct {
		line      string
		log, unit bool
	}
	var snaps []snap
	fx.inst.Runner = checkedRunner{Runner: fx.fake, onCall: func(line string) {
		_, e1 := os.Stat(logFile)
		_, e2 := os.Stat(unitFile)
		snaps = append(snaps, snap{line, e1 == nil, e2 == nil})
	}}

	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)

	useradd, firstUnit, enable := -1, -1, -1
	for i, sn := range snaps {
		switch {
		case strings.HasPrefix(sn.line, "useradd") && strings.HasSuffix(sn.line, "basalith-logs") && useradd < 0:
			useradd = i
		case sn.unit && firstUnit < 0:
			firstUnit = i
		}
		if strings.HasPrefix(sn.line, "systemctl enable --now basalith-pooler-log.service") {
			enable = i
		}
	}
	require.GreaterOrEqual(t, useradd, 0)
	require.GreaterOrEqual(t, firstUnit, 0, "the unit is written")
	require.Greater(t, enable, firstUnit, "then enabled with enable --now")
	assert.Less(t, useradd, firstUnit, "the account is created before the unit is written")
	assert.False(t, snaps[useradd].unit, "the unit does not exist yet when the account is created")
	assert.True(t, snaps[firstUnit].log, "the log exists as soon as the unit is written")
	assert.FileExists(t, logFile)
}

func TestReconcile_RestartsConsoleAndPoolerLog(t *testing.T) {
	fx := reconcileFixture(t)
	sum, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)

	lines := fx.fake.Lines()
	enable := indexOf(lines, "systemctl enable --now basalith-console.service")
	console := indexOf(lines, "systemctl restart basalith-console.service")
	poolerLog := indexOf(lines, "systemctl restart basalith-pooler-log.service")
	require.GreaterOrEqual(t, enable, 0)
	// The log copy is restarted at step 5, before the console (step 8).
	assert.Greater(t, console, enable)
	assert.Greater(t, console, poolerLog)
	assert.Equal(t, 1, countPrefix(lines, "systemctl restart basalith-console.service"))
	assert.Equal(t, []string{"basalith-pooler-log.service", "basalith-collector.service", "basalith-console.service"}, sum.Restarted)
}

// The timer of the automatic updates is only restarted if its file
// changed (slot): otherwise an update would restart it for nothing.
func TestReconcile_UpdatesAutoTimerRestartedOnlyWhenChanged(t *testing.T) {
	fx := reconcileFixture(t)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Zero(t, countPrefix(fx.fake.Lines(), "systemctl restart basalith-updates-auto.timer"))
	assert.Contains(t, fx.fake.Lines(), "systemctl enable --now basalith-updates-auto.timer")
	_, err = os.Stat(filepath.Join(fx.root, UpdatesNoticePath))
	assert.True(t, os.IsNotExist(err), "the reconcile does not mark the announcement: upgrade does it once the announcement is written")

	// Slot changed by hand: rewritten and restarted, once.
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, units.UnitDir, units.UpdatesAutoTimer), []byte("old"), 0o644))
	n := len(fx.fake.Lines())
	_, err = fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, countPrefix(fx.since(n), "systemctl restart basalith-updates-auto.timer"))
}

func TestReconcile_RestartsCollector(t *testing.T) {
	fx := reconcileFixture(t)
	sum, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)

	lines := fx.fake.Lines()
	enable := indexOf(lines, "systemctl enable --now basalith-collector.service")
	collector := indexOf(lines, "systemctl restart basalith-collector.service")
	require.GreaterOrEqual(t, enable, 0)
	assert.Greater(t, collector, enable)
	assert.Equal(t, 1, countPrefix(lines, "systemctl restart basalith-collector.service"))
	assert.Contains(t, sum.Restarted, "basalith-collector.service")
}

// The inventory and update check timers are
// enabled with the core ones, at installation as at update (which
// rewrites the units).
func TestReconcile_EnablesInventoryTimer(t *testing.T) {
	fx := reconcileFixture(t)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Contains(t, fx.fake.Lines(), "systemctl enable --now basalith-collector.service basalith-log-trim.timer basalith-inventory.timer basalith-updates-check.timer basalith-alerts-request.path")
}

func TestReconcile_GeneratesMissingExplorerPassword(t *testing.T) {
	fx := reconcileFixture(t)
	old := map[string]string{}
	for k, v := range knownSecrets {
		if k != "BASALITH_EXPLORER_PASSWORD" {
			old[k] = v
		}
	}
	fx.writeConf(old)

	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	conf := fx.conf()
	assert.Len(t, conf["BASALITH_EXPLORER_PASSWORD"], 32)
	for k, v := range old {
		assert.Equal(t, v, conf[k], k)
	}
	// The explorer role receives this password.
	require.Len(t, fx.bootstraps, 1)
	assert.Equal(t, conf["BASALITH_EXPLORER_PASSWORD"], fx.bootstraps[0].ExplorerPassword)
}

func resets(lines []string) int { return countPrefix(lines, "docker exec basalith-postgres psql") }

func TestReconcile_ResetsStatementsOnceThenRemembers(t *testing.T) {
	fx := reconcileFixture(t)
	fx.writePgConf(func(c string) string { return c })
	require.False(t, fx.state().StatementsPurged)

	// First run: the reset fails, the marker stays false.
	fx.fake.On("docker exec basalith-postgres psql", system.Result{}, exitErr(2, "psql: boom"))
	_, err := fx.inst.Reconcile(context.Background())
	require.Error(t, err)
	assert.Equal(t, 1, resets(fx.fake.Lines()))
	assert.False(t, fx.state().StatementsPurged)

	// Second run, even without configuration drift: it is redone,
	// in the console database, and the marker is set.
	fx.fake.On("docker exec basalith-postgres psql", out(""), nil)
	sum, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, resets(fx.fake.Lines()))
	assert.True(t, sum.StatementsReset)
	assert.True(t, fx.state().StatementsPurged)
	joined := strings.Join(fx.fake.Lines(), "\n")
	assert.Contains(t, joined, "-d basalith ")
	assert.Contains(t, joined, "SELECT pg_stat_statements_reset()")

	// Third run: nothing.
	sum, err = fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, resets(fx.fake.Lines()))
	assert.False(t, sum.StatementsReset)
}

// extensionFirstRunner makes the reset fail as long as the extension has not
// been created earlier (in the same command or a previous one): the
// console database of a v2 does not have it yet.
type extensionFirstRunner struct {
	system.Runner
	created bool
}

func (e *extensionFirstRunner) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	if c.Name == "docker" && strings.Contains(strings.Join(c.Args, " "), "psql") {
		for _, a := range c.Args {
			switch {
			case strings.Contains(a, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"):
				e.created = true
			case strings.Contains(a, "pg_stat_statements_reset()") && !e.created:
				_, _ = e.Runner.Run(ctx, c)
				return system.Result{}, exitErr(1, "ERROR: function pg_stat_statements_reset() does not exist")
			}
		}
	}
	return e.Runner.Run(ctx, c)
}

func TestReconcile_ResetCreatesExtensionFirst(t *testing.T) {
	fx := reconcileFixture(t)
	fx.writePgConf(func(c string) string { return c })
	fx.inst.Runner = &extensionFirstRunner{Runner: fx.fake}

	sum, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err, "console database of a v2: without the extension, the reset would fail")
	assert.True(t, sum.StatementsReset)
	assert.True(t, fx.state().StatementsPurged)
	joined := strings.Join(fx.fake.Lines(), "\n")
	assert.Contains(t, joined, "-d basalith ")
	assert.Less(t, strings.Index(joined, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"), strings.Index(joined, "pg_stat_statements_reset()"))
}

func TestReconcile_ResetsAfterTrackUtilityChange(t *testing.T) {
	fx := reconcileFixture(t)
	fx.writePgConf(func(c string) string {
		require.Contains(t, c, "pg_stat_statements.track_utility = off")
		return strings.Replace(c, "pg_stat_statements.track_utility = off", "pg_stat_statements.track_utility = on", 1)
	})
	sum, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	lines := fx.fake.Lines()
	restart := indexOf(lines, "docker restart basalith-postgres")
	reset := indexOf(lines, "docker exec basalith-postgres psql")
	require.GreaterOrEqual(t, restart, 0)
	assert.Greater(t, reset, restart, "the reset follows the restart")
	assert.True(t, sum.StatementsReset)
	assert.True(t, sum.PostgresRestarted)
}

func TestInstall_FreshRunDoesNotResetStatements(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Zero(t, resets(fx.fake.Lines()), "the console database does not exist yet: no reset")
	assert.False(t, fx.state().StatementsPurged, "only a successful reset sets the marker")
}

func TestReconcile_NoResetWhenAlreadyPurged(t *testing.T) {
	fx := reconcileFixture(t)
	fx.writePgConf(func(c string) string { return c })
	s := fx.state()
	s.StatementsPurged = true
	require.NoError(t, s.Save())
	sum, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Zero(t, resets(fx.fake.Lines()))
	assert.False(t, sum.StatementsReset)
}

func TestReconcile_PoolerRecreatedIsReported(t *testing.T) {
	fx := reconcileFixture(t)
	fx.poolerResult = poolersetup.Result{Recreated: true, Downtime: 4 * time.Second}
	sum, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.True(t, sum.PoolerRecreated)
	// Postgres (fake runner) adds a few microseconds at most.
	assert.InDelta(t, 4*time.Second, sum.Downtime, float64(time.Second), "the downtime measured by the pooler is taken over")

	fx = reconcileFixture(t)
	sum, err = fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.False(t, sum.PoolerRecreated)
}

func TestReconcile_FinishedSaysUpdated(t *testing.T) {
	fx := reconcileFixture(t)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	fin := ofKind(fx.drain(), Finished)
	require.Len(t, fin, 1)
	assert.Equal(t, "Basalith is up to date.", fin[0].Title)
	assert.Contains(t, fx.log.String(), "Update finished")
	assert.NotContains(t, fx.log.String(), "Installation finished")
}

func TestReconcile_KeepsAdminAccount(t *testing.T) {
	fx := reconcileFixture(t)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Empty(t, fx.adminCreated)
	evs := fx.drain()
	assert.Len(t, ofKind(evs, StepDone), 9, "all the steps are redone, none \"already done\"")
	for _, e := range ofKind(evs, StepDone) {
		assert.NotEqual(t, DetailAlreadyDone, e.Detail)
	}
	assert.Len(t, ofKind(evs, Finished), 1)
}

func TestReconcile_SecondRunChangesNothing(t *testing.T) {
	fx := reconcileFixture(t)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	conf := fx.conf()
	fx.drain()
	before := len(fx.fake.Calls())

	sum, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	var lines []string
	for _, c := range fx.fake.Calls()[before:] {
		lines = append(lines, c.Line)
	}
	for _, p := range []string{"docker restart", "docker rm", "docker run", "docker stop"} {
		assert.Zero(t, countPrefix(lines, p), p)
	}
	assert.False(t, sum.PostgresRestarted)
	assert.False(t, sum.PostgresRecreated)
	assert.False(t, sum.StatementsReset)
	assert.Equal(t, conf, fx.conf(), "the secrets do not change")

	byStep := map[int]string{}
	for _, e := range ofKind(fx.drain(), StepDone) {
		byStep[e.Step] = e.Detail
	}
	assert.Equal(t, "unchanged", byStep[3], "certificate kept")
	assert.Equal(t, "unchanged", byStep[4], "Postgres already tuned")
}

func TestReconcile_ReadsConfNotState(t *testing.T) {
	fx := reconcileFixture(t)
	// The state still keeps the old port (6432); basalith.conf says 7000.
	s := fx.settings()
	s.PoolerPort = 7000
	fx.writeConf(confWith(s, nil))

	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	require.Len(t, fx.poolerCalls, 1)
	assert.Equal(t, 7000, fx.poolerCalls[0].port)
	assert.Contains(t, fx.conf()["BASALITH_POOLER_ADMIN_DSN"], "127.0.0.1:7000")
	assert.Equal(t, s.Digest(), fx.state().SettingsDigest, "the digest is written after the last step")
	assert.Empty(t, fx.adminCreated)
}

func TestReconcile_InvalidConfChangesNothing(t *testing.T) {
	fx := reconcileFixture(t)
	fx.writeConf(confWith(fx.settings(), map[string]string{"BASALITH_MODULE_X": "on"}))
	_, err := fx.inst.Reconcile(context.Background())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "unknown module: BASALITH_MODULE_X")
	assert.Empty(t, fx.fake.Calls())
}

// TestReconcile_KeepsModuleState: the reconcile of "upgrade
// apply" keeps a disabled module as it is: no certificate asked of
// Let's Encrypt, no renewal timer, and basalith.conf still says
// "off".
func TestReconcile_KeepsModuleState(t *testing.T) {
	fx := reconcileFixture(t)
	fx.providedOff()
	provide(t, fx.root, testDomain, 80)

	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Zero(t, fx.obtained, "obtain never called")
	for _, l := range fx.fake.Lines() {
		assert.NotContains(t, l, units.CertRenewTimer, "timer never enabled")
	}
	assert.NoFileExists(t, filepath.Join(fx.root, units.UnitDir, units.CertRenewTimer))
	assert.Equal(t, "off", fx.conf()["BASALITH_MODULE_CERTIFICATE"])
}

func TestReconcile_KeepsPoolValues(t *testing.T) {
	fx := reconcileFixture(t)
	conf := fx.conf()
	conf["BASALITH_POOL_SIZE"] = "20"
	conf["BASALITH_PG_MAX_CONNECTIONS"] = "200"
	fx.writeConf(conf)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, fx.poolerCfgs)
	assert.Contains(t, string(fx.poolerCfgs[0].Ini()), "default_pool_size = 20\n")
	raw, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "max_connections = 200\n")
	assert.Equal(t, "20", fx.conf()["BASALITH_POOL_SIZE"], "the value stays in basalith.conf")
	assert.Equal(t, "200", fx.conf()["BASALITH_PG_MAX_CONNECTIONS"])
}

func TestReconcile_PoolOutOfBoundsWritesNothing(t *testing.T) {
	fx := reconcileFixture(t)
	fx.writePgConf(func(s string) string { return s })
	pgBefore, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	conf := fx.conf()
	conf["BASALITH_PG_MAX_CONNECTIONS"] = "5000"
	fx.writeConf(conf)

	_, err = fx.inst.Reconcile(context.Background())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "BASALITH_PG_MAX_CONNECTIONS is \"5000\": it must be an integer between 20 and 1000")
	assert.Empty(t, fx.poolerCfgs)
	assert.NoFileExists(t, filepath.Join(fx.root, poolersetup.IniPath))
	pgAfter, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Equal(t, pgBefore, pgAfter)
}

type countingPauser struct{ paused, resumed int }

func (p *countingPauser) Pause(context.Context) (func(context.Context) error, error) {
	p.paused++
	return func(context.Context) error { p.resumed++; return nil }, nil
}

// The pauser of the installation reaches the Postgres step, and the summary
// says the restart was held.
func TestReconcile_PassesPauserToPostgres(t *testing.T) {
	fx := reconcileFixture(t)
	p := &countingPauser{}
	fx.pauser = p
	fx.writePgConf(func(c string) string {
		return strings.Replace(c, "pg_stat_statements.track_utility = off", "pg_stat_statements.track_utility = on", 1)
	})
	sum, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.True(t, sum.PostgresRestarted)
	assert.True(t, sum.PostgresPaused)
	assert.Equal(t, 1, p.paused)
	assert.Equal(t, 1, p.resumed)
}
