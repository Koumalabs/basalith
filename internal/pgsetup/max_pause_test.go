package pgsetup_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
)

// Changing max_connections from the Pool page restarts Postgres: PgBouncer
// is paused before the restart and resumed once the new value is read back.
func TestSetMaxConnections_PausesAroundRestart(t *testing.T) {
	f, fk := maxFixture(t)
	p := &fakePauser{fk: fk}
	res, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, p)
	require.NoError(t, err)
	lines := fk.Lines()
	require.Len(t, p.pausedAt, 1)
	require.Len(t, p.resumedAt, 1)
	assert.LessOrEqual(t, p.pausedAt[0], index(lines, "docker restart basalith-postgres"), "%v", lines)
	assert.Greater(t, p.resumedAt[0], index(lines, "docker exec basalith-postgres psql -U postgres -tAc SHOW max_connections"), "%v", lines)
	assert.True(t, res.Paused)
}

// Nothing to change: no restart, no pause.
func TestSetMaxConnections_NothingToChangeNoPause(t *testing.T) {
	f, fk := maxFixture(t)
	require.NoError(t, f.Write(pgsetup.ConfPath, newTuning.Conf(), 0o644, "root", "root"))
	p := &fakePauser{fk: fk}
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, p)
	require.NoError(t, err)
	assert.Empty(t, p.pausedAt)
}

// The pause is blocked by busy clients: the old file is back, Postgres is
// not restarted, nothing changed.
func TestSetMaxConnections_PauseBlockedUntouched(t *testing.T) {
	f, fk := maxFixture(t)
	p := &fakePauser{fk: fk, err: errors.Join(errors.New("busy connections: app@duckar from 10.0.0.5"), pgsetup.ErrPauseBlocked)}
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, p)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxUntouched, me.State)
	assert.Contains(t, me.Cause, "did not finish within 30 s")
	assert.Contains(t, me.Fix, "app@duckar from 10.0.0.5")
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
	assert.False(t, hasLine(fk.Lines(), "docker restart"))
}

// A failed restart rolls back, and PgBouncer resumes after the rollback.
func TestSetMaxConnections_ResumesAfterRollback(t *testing.T) {
	f, fk := maxFixture(t)
	n := 0
	runner := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		if c.Name == "docker" && c.Args[0] == "restart" {
			n++
			if n == 1 {
				_, _ = fk.Run(ctx, c)
				return system.Result{ExitCode: 1}, &system.ExitError{Code: 1, Stderr: "boom"}
			}
		}
		return fk.Run(ctx, c)
	})
	p := &fakePauser{fk: fk}
	_, err := pgsetup.SetMaxConnections(context.Background(), runner, f, newTuning, pw, p)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	require.Len(t, p.resumedAt, 1)
	assert.Equal(t, len(fk.Lines()), p.resumedAt[0], "after the second restart")
}

// Interrupted: PgBouncer still resumes, on a live context.
func TestSetMaxConnections_ResumesOnCancel(t *testing.T) {
	f, fk := maxFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	runner := runnerFunc(func(c context.Context, cmd system.Cmd) (system.Result, error) {
		if cmd.Name == "docker" && cmd.Args[0] == "restart" && countPrefix(fk.Lines(), "docker restart") == 0 {
			cancel()
		}
		// Like exec.CommandContext: a command under a canceled context fails.
		if c.Err() != nil {
			return system.Result{}, c.Err()
		}
		return fk.Run(c, cmd)
	})
	p := &fakePauser{fk: fk}
	_, err := pgsetup.SetMaxConnections(ctx, runner, f, newTuning, pw, p)
	require.Error(t, err)
	require.Len(t, p.resumedAt, 1)
	assert.NoError(t, p.resumeCtx[0])
}

// The change went through but PgBouncer could not be resumed: it says so
// and how to free it.
func TestSetMaxConnections_ResumeFailure(t *testing.T) {
	f, fk := maxFixture(t)
	p := &fakePauser{fk: fk, resumeErr: errors.New("PgBouncer is still paused: RESUME: boom")}
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, p)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxPoolerPaused, me.State)
	assert.Contains(t, me.Cause, "max_connections = 200")
	assert.Contains(t, me.Cause, "PgBouncer is still paused")
	assert.Contains(t, me.Fix, "sudo docker restart basalith-pgbouncer")
}
