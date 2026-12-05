package pgsetup_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const (
	isReady = "docker exec basalith-postgres pg_isready"
	showMax = "docker exec basalith-postgres psql"
)

var (
	oldTuning = pgsetup.Tune(2<<30, 100)
	newTuning = pgsetup.Tune(2<<30, 200)
)

func TestSetConnLines(t *testing.T) {
	conf := oldTuning.Conf()
	out, err := pgsetup.SetConnLines(conf, 200, 8)
	require.NoError(t, err)
	want := strings.Replace(string(conf), "max_connections = 100\n", "max_connections = 200\n", 1)
	want = strings.Replace(want, "work_mem = "+strconv.Itoa(oldTuning.WorkMemMB)+"MB\n", "work_mem = 8MB\n", 1)
	require.NotEqual(t, string(conf), want)
	assert.Equal(t, want, string(out))
	// The Tune file with the new value is exactly this one.
	out, err = pgsetup.SetConnLines(conf, newTuning.MaxConnections, newTuning.WorkMemMB)
	require.NoError(t, err)
	assert.Equal(t, string(newTuning.Conf()), string(out))

	// maintenance_work_mem does not count as work_mem, neither does a comment.
	assert.Contains(t, string(conf), "maintenance_work_mem")
	commented := string(conf) + "# max_connections = 5\n"
	out, err = pgsetup.SetConnLines([]byte(commented), 200, 8)
	require.NoError(t, err)
	assert.Contains(t, string(out), "# max_connections = 5\n")

	for name, bad := range map[string]string{
		"max absent":      strings.Replace(string(conf), "max_connections = 100\n", "", 1),
		"work_mem absent": strings.Replace(string(conf), "\nwork_mem = ", "\n#work_mem = ", 1),
		"duplicate max":   string(conf) + "max_connections = 300\n",
		"work_mem double": string(conf) + "work_mem=4MB\n",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := pgsetup.SetConnLines([]byte(bad), 200, 8)
			require.Error(t, err)
			assert.Nil(t, out)
		})
	}
}

// maxFixture prepares a basalith.conf at 100 and a Fake of a healthy container.
func maxFixture(t *testing.T) (system.Files, *systemtest.Fake) {
	t.Helper()
	t.Cleanup(pgsetup.SetReadyTiming(time.Minute, time.Millisecond))
	t.Cleanup(pgsetup.SetMaxReadyTimeout(50 * time.Millisecond))
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, oldTuning.Conf(), 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On(envInspect, ok("POSTGRES_PASSWORD="+pw+"\nPGPORT=5432\n"), nil).
		On("docker restart", ok(""), nil).
		On(isReady, ok("accepting"), nil).
		On(showMax, ok("200\n"), nil).
		On("docker logs", system.Result{Stderr: []byte("2026-11-17 10:00:00 UTC [1] FATAL:  boom from the log\n")}, nil).
		On("docker exec basalith-postgres sh", ok(""), nil)
	return f, fk
}

func readConf(t *testing.T, f system.Files) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.Root, pgsetup.ConfPath))
	require.NoError(t, err)
	return string(b)
}

func TestMaxReadyTimeout_Default(t *testing.T) {
	assert.Equal(t, 60*time.Second, pgsetup.MaxReadyTimeout())
}

func TestSetMaxConnections_Applies(t *testing.T) {
	f, fk := maxFixture(t)
	res, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	require.NoError(t, err)
	assert.Positive(t, res.Downtime)
	assert.Equal(t, string(newTuning.Conf()), readConf(t, f))
	assert.Equal(t, 1, countPrefix(fk.Lines(), "docker restart basalith-postgres"))
	assert.Equal(t, 1, countPrefix(fk.Lines(), "docker exec basalith-postgres psql -U postgres -tAc SHOW max_connections"))
	for _, l := range fk.Lines() {
		assert.NotContains(t, l, pw)
		assert.False(t, strings.HasPrefix(l, "docker run") || strings.HasPrefix(l, "docker rm") || strings.HasPrefix(l, "docker stop"), l)
	}
	st, err := os.Stat(filepath.Join(f.Root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), st.Mode().Perm())
}

// A file whose only the rest differs from Tune keeps that rest: only the
// two lines change.
func TestSetMaxConnections_KeepsOtherLines(t *testing.T) {
	f, fk := maxFixture(t)
	old := strings.Replace(string(oldTuning.Conf()), "shared_buffers = 512MB", "shared_buffers = 256MB", 1)
	require.NoError(t, f.Write(pgsetup.ConfPath, []byte(old), 0o644, "root", "root"))
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	require.NoError(t, err)
	got := readConf(t, f)
	assert.Contains(t, got, "shared_buffers = 256MB\n")
	assert.Contains(t, got, "max_connections = 200\n")
}

func TestSetMaxConnections_RefusesUntouched(t *testing.T) {
	const mismatch = "The Postgres container does not match what Basalith installed."
	const edited = "The Postgres configuration file was edited by hand."
	cases := []struct {
		name  string
		setup func(f system.Files, fk *systemtest.Fake)
		cause string
	}{
		{"stopped", func(_ system.Files, fk *systemtest.Fake) {
			fk.On("docker inspect -f {{.State.Status}}", ok("exited\n"), nil)
		}, mismatch},
		{"absent", func(_ system.Files, fk *systemtest.Fake) {
			fk.On("docker inspect -f {{.State.Status}}", system.Result{ExitCode: 1}, exit1())
		}, mismatch},
		{"other image", func(_ system.Files, fk *systemtest.Fake) { fk.On(imageInspect, ok("postgres:18.5@sha256:0000\n"), nil) }, mismatch},
		{"other port", func(_ system.Files, fk *systemtest.Fake) { fk.On(envInspect, ok("PGPORT=6543\n"), nil) }, mismatch},
		{"no max_connections line", func(f system.Files, _ *systemtest.Fake) {
			b := strings.Replace(string(oldTuning.Conf()), "max_connections = 100\n", "", 1)
			require.NoError(t, f.Write(pgsetup.ConfPath, []byte(b), 0o644, "root", "root"))
		}, edited},
		{"file missing", func(f system.Files, _ *systemtest.Fake) { require.NoError(t, f.Remove(pgsetup.ConfPath)) }, edited},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, fk := maxFixture(t)
			c.setup(f, fk)
			before, _ := os.ReadFile(filepath.Join(f.Root, pgsetup.ConfPath))
			_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
			var me *pgsetup.MaxError
			require.ErrorAs(t, err, &me)
			assert.Equal(t, pgsetup.MaxUntouched, me.State)
			assert.Equal(t, c.cause, me.Cause)
			assert.Equal(t, "Run sudo basalith install first.", me.Fix)
			assert.Zero(t, me.Downtime)
			assert.False(t, hasLine(fk.Lines(), "docker restart"))
			after, _ := os.ReadFile(filepath.Join(f.Root, pgsetup.ConfPath))
			assert.Equal(t, before, after)
		})
	}
}

func TestSetMaxConnections_TimeoutRollsBack(t *testing.T) {
	f, fk := maxFixture(t)
	restarts := 0
	var confAtSecond string
	runner := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		line := strings.Join(append([]string{c.Name}, c.Args...), " ")
		if strings.HasPrefix(line, "docker restart") {
			restarts++
			if restarts == 2 {
				confAtSecond = readConf(t, f)
			}
		}
		if strings.HasPrefix(line, isReady) && restarts < 2 {
			_, _ = fk.Run(ctx, c)
			return system.Result{ExitCode: 2}, &system.ExitError{Code: 2}
		}
		if strings.HasPrefix(line, showMax) && restarts == 2 {
			_, _ = fk.Run(ctx, c)
			return ok("100\n"), nil // old file reread by Postgres
		}
		return fk.Run(ctx, c)
	})
	_, err := pgsetup.SetMaxConnections(context.Background(), runner, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.Equal(t, "Postgres did not come back within 60 s with max_connections = 200", me.Cause)
	assert.True(t, strings.HasPrefix(me.Fix, "Postgres runs with the old value (100). "), me.Fix)
	assert.Contains(t, me.Fix, "sudo docker logs basalith-postgres")
	assert.Contains(t, me.Fix, "FATAL: boom from the log")
	assert.Positive(t, me.Downtime)
	assert.Equal(t, 2, restarts)
	assert.Equal(t, string(oldTuning.Conf()), confAtSecond, "old file put back before the second restart")
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

func TestSetMaxConnections_OtherValue(t *testing.T) {
	f, fk := maxFixture(t)
	fk.On(showMax, ok("100\n"), nil)
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.Equal(t, "Postgres came back with max_connections = 100 instead of 200", me.Cause)
	assert.True(t, strings.HasPrefix(me.Fix, "Postgres runs with the old value (100). "), me.Fix)
	assert.Equal(t, 2, countPrefix(fk.Lines(), "docker restart"))
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

func TestSetMaxConnections_RestartFailsRollsBack(t *testing.T) {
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
	_, err := pgsetup.SetMaxConnections(context.Background(), runner, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.Equal(t, 2, n)
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

func TestSetMaxConnections_RollbackFails(t *testing.T) {
	f, fk := maxFixture(t)
	fk.On(isReady, system.Result{ExitCode: 2}, &system.ExitError{Code: 2})
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxDown, me.State)
	assert.True(t, strings.HasPrefix(me.Cause, "Postgres does not restart: "), me.Cause)
	assert.Contains(t, me.Fix, "sudo docker logs basalith-postgres")
	assert.Contains(t, me.Fix, "sudo basalith doctor")
	assert.Contains(t, me.Fix, "FATAL: boom from the log")
	assert.Positive(t, me.Downtime)
	assert.Equal(t, 2, countPrefix(fk.Lines(), "docker restart"))
	// Even when stopped, Postgres restarts on the old file.
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

// A context canceled during the wait does not leave the new file in place.
func TestSetMaxConnections_CanceledStillRollsBack(t *testing.T) {
	f, fk := maxFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	runner := runnerFunc(func(c2 context.Context, c system.Cmd) (system.Result, error) {
		line := strings.Join(append([]string{c.Name}, c.Args...), " ")
		if strings.HasPrefix(line, "docker restart") && countPrefix(fk.Lines(), "docker restart") == 0 {
			cancel()
		}
		// Like exec.CommandContext: a command under a canceled context fails.
		if c2.Err() != nil {
			return system.Result{}, c2.Err()
		}
		return fk.Run(c2, c)
	})
	_, err := pgsetup.SetMaxConnections(ctx, runner, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.Equal(t, "The change to max_connections = 200 was interrupted during the Postgres restart", me.Cause)
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

// Canceled during the wait: distinct cause, rollback anyway.
func TestSetMaxConnections_CanceledDuringWait(t *testing.T) {
	f, fk := maxFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	runner := runnerFunc(func(c2 context.Context, c system.Cmd) (system.Result, error) {
		line := strings.Join(append([]string{c.Name}, c.Args...), " ")
		if strings.HasPrefix(line, isReady) && countPrefix(fk.Lines(), "docker restart") == 1 {
			cancel()
		}
		if c2.Err() != nil {
			return system.Result{}, c2.Err()
		}
		return fk.Run(c2, c)
	})
	_, err := pgsetup.SetMaxConnections(ctx, runner, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.Equal(t, "The change to max_connections = 200 was interrupted during the wait for Postgres", me.Cause)
	assert.Equal(t, 2, countPrefix(fk.Lines(), "docker restart"))
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

// 1: the final state announces the value reread from Postgres, not the one in the file.
func TestSetMaxConnections_RollbackReportsShownValue(t *testing.T) {
	f, fk := maxFixture(t)
	restarts := 0
	runner := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		line := strings.Join(append([]string{c.Name}, c.Args...), " ")
		if strings.HasPrefix(line, "docker restart") {
			restarts++
		}
		if strings.HasPrefix(line, showMax) && restarts == 2 {
			// ALTER SYSTEM in postgresql.auto.conf: neither 200 nor 100.
			_, _ = fk.Run(ctx, c)
			return ok("300\n"), nil
		}
		return fk.Run(ctx, c)
	})
	fk.On(showMax, ok("300\n"), nil)
	_, err := pgsetup.SetMaxConnections(context.Background(), runner, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.True(t, strings.HasPrefix(me.Fix, "Postgres runs with max_connections = 300. "), me.Fix)
	assert.Equal(t, 2, countPrefix(fk.Lines(), showMax))

	f, fk = maxFixture(t)
	restarts = 0
	runner = runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		line := strings.Join(append([]string{c.Name}, c.Args...), " ")
		if strings.HasPrefix(line, "docker restart") {
			restarts++
		}
		if strings.HasPrefix(line, showMax) {
			_, _ = fk.Run(ctx, c)
			if restarts == 1 {
				return ok("100\n"), nil
			}
			return system.Result{ExitCode: 2}, &system.ExitError{Code: 2}
		}
		return fk.Run(ctx, c)
	})
	_, err = pgsetup.SetMaxConnections(context.Background(), runner, f, newTuning, pw, nil)
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.True(t, strings.HasPrefix(me.Fix, "Postgres runs, max_connections could not be reread. "), me.Fix)
}

// 2: a max_connections line that Basalith does not write is refused.
func TestSetMaxConnections_RefusesUnreadableMax(t *testing.T) {
	f, fk := maxFixture(t)
	b := strings.Replace(string(oldTuning.Conf()), "max_connections = 100\n", "max_connections = 100 # x\n", 1)
	require.NoError(t, f.Write(pgsetup.ConfPath, []byte(b), 0o644, "root", "root"))
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxUntouched, me.State)
	assert.Equal(t, "The Postgres configuration file was edited by hand.", me.Cause)
	assert.False(t, hasLine(fk.Lines(), "docker restart"))
	assert.Equal(t, b, readConf(t, f))
}

// 4: Docker is not responding.
func TestSetMaxConnections_DockerDown(t *testing.T) {
	f, fk := maxFixture(t)
	fk.On("docker inspect -f {{.State.Status}}", system.Result{ExitCode: 1},
		&system.ExitError{Code: 1, Stderr: "Cannot connect to the Docker daemon"})
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxUntouched, me.State)
	assert.True(t, strings.HasPrefix(me.Cause, "Docker is not responding"), me.Cause)
	assert.Equal(t, "Run sudo basalith doctor.", me.Fix)
	assert.False(t, hasLine(fk.Lines(), "docker restart"))
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

// 4: rereading failed after the restart: rollback.
func TestSetMaxConnections_ShowFails(t *testing.T) {
	f, fk := maxFixture(t)
	fk.On(showMax, system.Result{ExitCode: 2}, &system.ExitError{Code: 2})
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.Equal(t, "Postgres came back, but max_connections could not be reread", me.Cause)
	assert.Equal(t, 2, countPrefix(fk.Lines(), "docker restart"))
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

// 4: nothing to change: no write and no restart.
func TestSetMaxConnections_NothingToChange(t *testing.T) {
	f, fk := maxFixture(t)
	require.NoError(t, f.Write(pgsetup.ConfPath, newTuning.Conf(), 0o644, "root", "root"))
	full := filepath.Join(f.Root, pgsetup.ConfPath)
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(full, past, past))
	before, err := os.Stat(full)
	require.NoError(t, err)
	res, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	require.NoError(t, err)
	assert.Zero(t, res.Downtime)
	assert.False(t, hasLine(fk.Lines(), "docker restart"))
	after, err := os.Stat(full)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "same file, no rename")
	assert.Equal(t, past, after.ModTime())
}

// 4: the container stops during the wait (errStopped).
func TestSetMaxConnections_ContainerStops(t *testing.T) {
	f, fk := maxFixture(t)
	t.Cleanup(pgsetup.SetMaxReadyTimeout(time.Minute))
	restarts := 0
	runner := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		line := strings.Join(append([]string{c.Name}, c.Args...), " ")
		if strings.HasPrefix(line, "docker restart") {
			restarts++
		}
		if restarts == 1 {
			if strings.HasPrefix(line, isReady) {
				_, _ = fk.Run(ctx, c)
				return system.Result{ExitCode: 2}, &system.ExitError{Code: 2}
			}
			if line == "docker inspect -f {{.State.Status}} basalith-postgres" {
				_, _ = fk.Run(ctx, c)
				return ok("exited\n"), nil
			}
		}
		return fk.Run(ctx, c)
	})
	start := time.Now()
	_, err := pgsetup.SetMaxConnections(context.Background(), runner, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Less(t, time.Since(start), 10*time.Second, "no wait until the timeout")
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.Equal(t, "Postgres does not start with max_connections = 200", me.Cause)
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

// readOnlyAt makes ConfDir non-writable when the command of prefix p
// arrives for the n-th time; the permissions are restored at the end of the test.
func readOnlyAt(t *testing.T, f system.Files, inner system.Runner, p string, n int) system.Runner {
	t.Helper()
	dir := filepath.Join(f.Root, pgsetup.ConfDir)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	seen := 0
	return runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		if strings.HasPrefix(strings.Join(append([]string{c.Name}, c.Args...), " "), p) {
			seen++
			if seen == n {
				require.NoError(t, os.Chmod(dir, 0o555))
			}
		}
		return inner.Run(ctx, c)
	})
}

// 6: the old file cannot be put back, Postgres runs with the
// new one: the cause says so.
func TestSetMaxConnections_RestoreFailsWhileRunning(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the folder permissions")
	}
	f, fk := maxFixture(t)
	fk.On(showMax, ok("150\n"), nil)
	r := readOnlyAt(t, f, fk, showMax, 1)
	_, err := pgsetup.SetMaxConnections(context.Background(), r, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxDown, me.State)
	assert.True(t, strings.HasPrefix(me.Cause, "The old basalith.conf could not be put back"), me.Cause)
	assert.Contains(t, me.Cause, "Postgres runs with the new file (max_connections = 150)")
	assert.NotContains(t, me.Cause, "does not restart")
	assert.Equal(t, 1, countPrefix(fk.Lines(), "docker restart"), "no restart on a file that was not put back")
}

// 7: writing fails; the file reread is the old one: nothing is touched.
func TestSetMaxConnections_WriteFailsUntouched(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the folder permissions")
	}
	f, fk := maxFixture(t)
	r := readOnlyAt(t, f, fk, envInspect, 1)
	_, err := pgsetup.SetMaxConnections(context.Background(), r, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Equal(t, pgsetup.MaxUntouched, me.State)
	assert.True(t, strings.HasPrefix(me.Cause, "Writing basalith.conf failed"), me.Cause)
	assert.False(t, hasLine(fk.Lines(), "docker restart"))
	assert.Equal(t, string(oldTuning.Conf()), readConf(t, f))
}

func TestShowMaxConnections(t *testing.T) {
	fk := systemtest.New(t).On(showMax, ok(" 150\n"), nil)
	n, err := pgsetup.ShowMaxConnections(context.Background(), fk)
	require.NoError(t, err)
	assert.Equal(t, 150, n)
	assert.Equal(t, []string{"docker exec basalith-postgres psql -U postgres -tAc SHOW max_connections"}, fk.Lines())

	fk = systemtest.New(t).On(showMax, ok("abc\n"), nil)
	_, err = pgsetup.ShowMaxConnections(context.Background(), fk)
	require.Error(t, err)
}

func TestEnsure_RestoresWhenNotReady(t *testing.T) {
	fast(t)
	f := system.Files{Root: t.TempDir()}
	old := pgsetup.Tune(1<<30, 100).Conf()
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, old, 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker restart", ok(""), nil).
		On(isReady, system.Result{ExitCode: 2}, &system.ExitError{Code: 2}).
		On("docker exec basalith-postgres sh", ok(""), nil).
		On("docker logs", system.Result{}, nil)
	_, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, 2, countPrefix(fk.Lines(), "docker restart basalith-postgres"))
	assert.Equal(t, string(old), readConf(t, f))
	assert.True(t, strings.HasSuffix(se.Fix, " The old basalith.conf is back and Postgres restarted."), se.Fix)
}

func TestEnsure_RestoreReportsFailures(t *testing.T) {
	setup := func(t *testing.T) (system.Files, *systemtest.Fake) {
		fast(t)
		f := system.Files{Root: t.TempDir()}
		require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
		require.NoError(t, f.Write(pgsetup.ConfPath, pgsetup.Tune(1<<30, 100).Conf(), 0o644, "root", "root"))
		fk := systemtest.New(t).
			On("docker inspect", ok("running\n"), nil).
			On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
			On("docker restart", ok(""), nil).
			On(isReady, system.Result{ExitCode: 2}, &system.ExitError{Code: 2}).
			On("docker exec basalith-postgres sh", ok(""), nil).
			On("docker logs", system.Result{}, nil)
		return f, fk
	}
	t.Run("restart", func(t *testing.T) {
		f, fk := setup(t)
		n := 0
		r := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
			if c.Name == "docker" && c.Args[0] == "restart" {
				n++
				if n == 2 {
					_, _ = fk.Run(ctx, c)
					return system.Result{ExitCode: 1}, &system.ExitError{Cmd: "docker restart basalith-postgres", Code: 1, Stderr: "daemon unreachable"}
				}
			}
			return fk.Run(ctx, c)
		})
		_, err := pgsetup.Ensure(context.Background(), r, f, tuning, pw, "fr-FR", nil)
		var se *pgsetup.StartError
		require.ErrorAs(t, err, &se)
		// The cause of the second missed restart is stated.
		assert.True(t, strings.HasSuffix(se.Fix, " The old basalith.conf is back, but the Postgres restart failed "+
			"(the command \"docker restart basalith-postgres\" failed (code 1): daemon unreachable)."), se.Fix)
	})
	t.Run("rollback", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores the folder permissions")
		}
		f, fk := setup(t)
		r := readOnlyAt(t, f, fk, "docker restart", 1)
		_, err := pgsetup.Ensure(context.Background(), r, f, tuning, pw, "fr-FR", nil)
		var se *pgsetup.StartError
		require.ErrorAs(t, err, &se)
		assert.Contains(t, se.Fix, " The old basalith.conf could not be put back: ")
		assert.Equal(t, 1, countPrefix(fk.Lines(), "docker restart"), "no restart without the old file")
	})
}

func TestSetMaxConnections_LogTailIsCleaned(t *testing.T) {
	f, fk := maxFixture(t)
	fk.On(showMax, ok("100\n"), nil).
		On("docker logs", system.Result{Stderr: []byte(
			"2026-11-17 10:00:00 UTC [1] FATAL:  password " + pw + " \x1b[31mred\n" +
				"2026-11-17 10:00:00 UTC [1] DETAIL:  hidden detail\n" +
				"2026-11-17 10:00:00 UTC [1] STATEMENT:  SELECT hidden\n" +
				`postgres: "superuser_reserved_connections" (3) plus "reserved_connections" (0) must be less than "max_connections" (2)` + "\n" +
				"initdb: hint: hidden\n" +
				"2026-11-17 10:00:00 UTC [1] STATEMENT:  SELECT 'ERROR: hidden'\n" +
				"2026-11-17 10:00:00.123 UTC [7] CONTEXT:  ERROR: hidden\n" +
				"some random text ERROR: hidden\n")}, nil)
	_, err := pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	assert.Contains(t, me.Fix, "Last Postgres errors: FATAL: password")
	assert.NotContains(t, me.Fix, pw)
	assert.NotContains(t, me.Fix, "\x1b")
	assert.NotContains(t, me.Fix, "hidden")
	assert.Contains(t, me.Fix, `postgres: "superuser_reserved_connections" (3) plus "reserved_connections" (0) must be less than "max_connections" (2)`)

	// If the jsonlog has errors, the container output is not read.
	f, fk = maxFixture(t)
	fk.On(showMax, ok("100\n"), nil).
		On("docker exec basalith-postgres sh", ok(`{"error_severity":"ERROR","message":"from the jsonlog"}`+"\n"), nil)
	_, err = pgsetup.SetMaxConnections(context.Background(), fk, f, newTuning, pw, nil)
	require.ErrorAs(t, err, &me)
	assert.Contains(t, me.Fix, "ERROR: from the jsonlog")
	assert.NotContains(t, me.Fix, "boom from the log")
}
