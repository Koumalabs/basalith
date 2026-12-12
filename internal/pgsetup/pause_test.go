package pgsetup_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

// fakePauser notes when it is called, as the number of docker commands
// already run, so that the order against them can be checked.
type fakePauser struct {
	fk *systemtest.Fake
	// delay: how long Pause takes (the transactions in progress finish).
	delay     time.Duration
	err       error
	resumeErr error
	noop      bool
	pausedAt  []int
	resumedAt []int
	resumeCtx []error
}

func (p *fakePauser) Pause(context.Context) (func(context.Context) error, error) {
	p.pausedAt = append(p.pausedAt, len(p.fk.Lines()))
	time.Sleep(p.delay)
	if p.err != nil || p.noop {
		return nil, p.err
	}
	return func(ctx context.Context) error {
		p.resumedAt = append(p.resumedAt, len(p.fk.Lines()))
		p.resumeCtx = append(p.resumeCtx, ctx.Err())
		return p.resumeErr
	}, nil
}

func index(lines []string, prefix string) int {
	for i, l := range lines {
		if len(l) >= len(prefix) && l[:len(prefix)] == prefix {
			return i
		}
	}
	return -1
}

// restartFixture: basalith.conf changed, the container runs on the right image.
func restartFixture(t *testing.T) (*systemtest.Fake, system.Files, []byte) {
	t.Helper()
	fast(t)
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	old := pgsetup.Tune(1<<30, 100).Conf()
	require.NoError(t, f.Write(pgsetup.ConfPath, old, 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker restart", ok(""), nil).
		On("docker exec", ok("accepting"), nil)
	return fk, f, old
}

func recreateFixture(t *testing.T) *systemtest.Fake {
	t.Helper()
	fast(t)
	return systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok("postgres:18.6@sha256:0000\n"), nil).
		On("docker image inspect", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "No such image"}). // former pins: absent
		On("docker image inspect "+pgsetup.ImageDigest, ok("[]"), nil).
		On("docker stop", ok(""), nil).
		On("docker rm", ok(""), nil).
		On("docker run", ok("id"), nil).
		On("docker exec", ok("accepting"), nil)
}

func TestEnsure_PausesBeforeRestart(t *testing.T) {
	fk, f, _ := restartFixture(t)
	p := &fakePauser{fk: fk}
	res, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, "fr-FR", p)
	require.NoError(t, err)
	lines := fk.Lines()
	restart := index(lines, "docker restart basalith-postgres")
	require.Len(t, p.pausedAt, 1)
	require.Len(t, p.resumedAt, 1)
	assert.LessOrEqual(t, p.pausedAt[0], restart, "pause before the restart: %v", lines)
	assert.Equal(t, len(lines), p.resumedAt[0], "resume once Postgres answers: %v", lines)
	assert.True(t, res.Restarted)
	assert.True(t, res.Paused)
}

func TestEnsure_PausesBeforeRecreate(t *testing.T) {
	fk := recreateFixture(t)
	p := &fakePauser{fk: fk}
	res, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", p)
	require.NoError(t, err)
	lines := fk.Lines()
	require.Len(t, p.pausedAt, 1)
	require.Len(t, p.resumedAt, 1)
	assert.LessOrEqual(t, p.pausedAt[0], index(lines, "docker stop"), "%v", lines)
	// Resumed once Postgres answers; the former images are pruned only after.
	prune := index(lines, "docker image inspect "+pgsetup.Pins[0])
	require.Positive(t, prune, "%v", lines)
	assert.Equal(t, prune, p.resumedAt[0], "%v", lines)
	assert.True(t, res.Recreated)
	assert.True(t, res.Paused)
}

func TestEnsure_NoRestartNoPause(t *testing.T) {
	fast(t)
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, tuning.Conf(), 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker exec", ok("accepting"), nil)
	p := &fakePauser{fk: fk}
	res, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, "fr-FR", p)
	require.NoError(t, err)
	assert.Empty(t, p.pausedAt)
	assert.False(t, res.Paused)
}

// The pause did not complete (a transaction kept running): Postgres is not
// touched and the old basalith.conf is back.
func TestEnsure_PauseBlockedTouchesNothing(t *testing.T) {
	fk, f, old := restartFixture(t)
	p := &fakePauser{fk: fk, err: fmt.Errorf("busy connections: app@duckar from 10.0.0.5%w", silent{pgsetup.ErrPauseBlocked})}
	_, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, "fr-FR", p)
	var se *pgsetup.StartError
	require.True(t, errors.As(err, &se), "%v", err)
	assert.Equal(t, "Postgres was not restarted: transactions through PgBouncer did not finish within 30 s.", se.Cause)
	assert.Contains(t, se.Fix, "busy connections: app@duckar from 10.0.0.5")
	assert.Contains(t, se.Fix, "Let them finish or end them, then run the update again.")
	for _, verb := range []string{"docker restart", "docker stop", "docker rm", "docker run"} {
		assert.False(t, hasLine(fk.Lines(), verb), verb)
	}
	got, rerr := f.Read(pgsetup.ConfPath)
	require.NoError(t, rerr)
	assert.Equal(t, string(old), string(got), "old basalith.conf put back")
	assert.Empty(t, p.resumedAt)
}

func TestEnsure_ResumesOnFailure(t *testing.T) {
	fk := recreateFixture(t).On("docker run", system.Result{}, &system.ExitError{Cmd: "docker run", Code: 125, Stderr: "x"}).
		On("docker logs", system.Result{}, nil)
	p := &fakePauser{fk: fk}
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", p)
	require.Error(t, err)
	assert.Len(t, p.resumedAt, 1, "PgBouncer resumes even though Postgres did not come back")
}

// Ctrl-C while Postgres restarts: PgBouncer still resumes, on a context
// that is not canceled.
func TestEnsure_ResumesOnCancel(t *testing.T) {
	fk, f, _ := restartFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	runner := runnerFunc(func(c context.Context, cmd system.Cmd) (system.Result, error) {
		if cmd.Args[0] == "exec" {
			cancel()
			return system.Result{}, c.Err()
		}
		return fk.Run(c, cmd)
	})
	p := &fakePauser{fk: fk}
	_, err := pgsetup.Ensure(ctx, runner, f, tuning, pw, "fr-FR", p)
	require.Error(t, err)
	require.Len(t, p.resumedAt, 1)
	assert.NoError(t, p.resumeCtx[0], "resume gets a live context")
}

func TestEnsure_ResumeFailureIsError(t *testing.T) {
	fk, f, _ := restartFixture(t)
	p := &fakePauser{fk: fk, resumeErr: errors.New("PgBouncer is still paused: RESUME: boom")}
	_, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, "fr-FR", p)
	var se *pgsetup.StartError
	require.True(t, errors.As(err, &se), "%v", err)
	assert.Contains(t, se.Cause, "PgBouncer is still paused")
	assert.Contains(t, se.Fix, "sudo docker restart basalith-pgbouncer")
}

func TestEnsure_NoopPauserRestartsAsBefore(t *testing.T) {
	for _, c := range []struct {
		name string
		noop bool
	}{{"nil", false}, {"no pooler", true}} {
		t.Run(c.name, func(t *testing.T) {
			fk, f, _ := restartFixture(t)
			var p pgsetup.Pauser
			if c.noop {
				p = &fakePauser{fk: fk, noop: true}
			}
			res, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, "fr-FR", p)
			require.NoError(t, err)
			assert.True(t, res.Restarted)
			assert.False(t, res.Paused)
			assert.Equal(t, 1, countPrefix(fk.Lines(), "docker restart basalith-postgres"))
		})
	}
}

// silent wraps an error without adding to the message.
type silent struct{ error }

func (silent) Error() string   { return "" }
func (s silent) Unwrap() error { return s.error }

// A pause that failed for another reason than busy transactions, and could
// not be released: the error says PgBouncer is still paused and how to free
// it, even when the update was interrupted.
func TestEnsure_PauseStillPausedSaysHowToFree(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprint("cancelled=", cancelled), func(t *testing.T) {
			fk, f, _ := restartFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if cancelled {
				cancel()
			}
			p := &fakePauser{fk: fk, err: fmt.Errorf("PAUSE failed (x), then %w", fmt.Errorf("PgBouncer is still paused: boom%w", silent{pgsetup.ErrStillPaused}))}
			_, err := pgsetup.Ensure(ctx, fk, f, tuning, pw, "fr-FR", p)
			var se *pgsetup.StartError
			require.True(t, errors.As(err, &se), "%v", err)
			assert.Contains(t, se.Cause, "PgBouncer is still paused")
			assert.Contains(t, se.Fix, "sudo docker restart basalith-pgbouncer")
			assert.False(t, hasLine(fk.Lines(), "docker restart basalith-postgres"))
		})
	}
}

// Any other pause failure is not reported as busy transactions.
func TestEnsure_PauseOtherFailureIsNotBusy(t *testing.T) {
	fk, f, _ := restartFixture(t)
	p := &fakePauser{fk: fk, err: errors.New("PAUSE: unexpected answer")}
	_, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, "fr-FR", p)
	var se *pgsetup.StartError
	require.True(t, errors.As(err, &se), "%v", err)
	assert.NotContains(t, se.Cause, "did not finish")
	assert.Equal(t, "Postgres was not restarted: PgBouncer could not be paused.", se.Cause)
	assert.Contains(t, se.Fix, "PAUSE: unexpected answer")
}

// The new image is downloaded before the pause: the applications only wait
// for the stop and the start, not for the download.
func TestEnsure_PullsImageBeforePause(t *testing.T) {
	fk := recreateFixture(t).
		On("docker image inspect "+pgsetup.ImageDigest, system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "No such image"}).
		On("docker pull "+pgsetup.ImageDigest, ok(""), nil)
	p := &fakePauser{fk: fk}
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", p)
	require.NoError(t, err)
	lines := fk.Lines()
	pull := index(lines, "docker pull")
	require.GreaterOrEqual(t, pull, 0, "%v", lines)
	require.Len(t, p.pausedAt, 1)
	assert.Less(t, pull, p.pausedAt[0], "pull before the pause: %v", lines)
}

func TestEnsure_PullFailureTouchesNothing(t *testing.T) {
	fk := recreateFixture(t).
		On("docker image inspect "+pgsetup.ImageDigest, system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "No such image"}).
		On("docker pull "+pgsetup.ImageDigest, system.Result{}, &system.ExitError{Cmd: "docker pull", Code: 1, Stderr: "registry down"})
	p := &fakePauser{fk: fk}
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", p)
	require.Error(t, err)
	assert.Empty(t, p.pausedAt)
	assert.False(t, hasLine(fk.Lines(), "docker stop"))
}

// The requests wait from the PAUSE on (the transactions in progress finish
// first): the measured wait includes it.
func TestEnsure_DowntimeIncludesPause(t *testing.T) {
	fk, f, _ := restartFixture(t)
	p := &fakePauser{fk: fk, delay: 80 * time.Millisecond}
	res, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, "fr-FR", p)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Downtime, 80*time.Millisecond)
}

func TestSetMaxConnections_DowntimeIncludesPause(t *testing.T) {
	f, fk := maxFixture(t)
	p := &fakePauser{fk: fk, delay: 80 * time.Millisecond}
	res, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, p)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Downtime, 80*time.Millisecond)
}
