package pgsetup_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const pw = "S3cr3t-pa55"

var tuning = pgsetup.Tune(2<<30, 100)

func ok(out string) system.Result { return system.Result{Stdout: []byte(out)} }

func exit1() error {
	return &system.ExitError{Cmd: "docker", Code: 1, Stderr: "Error: No such object: basalith-postgres"}
}

func hasLine(lines []string, prefix string) bool {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

func fast(t *testing.T) {
	t.Cleanup(pgsetup.SetReadyTiming(50*time.Millisecond, time.Millisecond))
}

func TestRunArgs_HostNetworkNoPublish(t *testing.T) {
	args := pgsetup.RunArgs("/c/basalith.conf", "/d", "/e/initdb.env", 256, 5432, 999, 999)
	joined := strings.Join(args, " ")
	assert.Contains(t, joined, "--network host")
	assert.Contains(t, joined, "--shm-size 256m")
	assert.Contains(t, joined, "--restart unless-stopped")
	assert.Contains(t, joined, pgsetup.ImageDigest+" -c config_file=/etc/postgresql/basalith.conf")
	assert.NotContains(t, joined, "latest")
	for _, a := range args {
		assert.False(t, strings.HasPrefix(a, "-p") || strings.HasPrefix(a, "--publish"), a)
		assert.NotContains(t, a, pw)
	}
}

func TestEnsure_CreatesContainer(t *testing.T) {
	fast(t)
	root := t.TempDir()
	fk := systemtest.New(t).
		On("docker inspect", system.Result{ExitCode: 1}, exit1()).
		On("docker run", ok("id"), nil).
		On("docker exec", ok("accepting"), nil)
	var envSeen string
	// The environment file must exist during "docker run".
	runner := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		if c.Name == "docker" && c.Args[0] == "run" {
			b, err := os.ReadFile(filepath.Join(root, "/etc/basalith/postgres/initdb.env"))
			require.NoError(t, err)
			st, err := os.Stat(filepath.Join(root, "/etc/basalith/postgres/initdb.env"))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), st.Mode().Perm(), "env 0600 during docker run")
			envSeen = string(b)
			assert.Equal(t, []string{pw}, c.Secrets)
		}
		return fk.Run(ctx, c)
	})
	f := system.Files{Root: root}
	requireEnsure(t, context.Background(), runner, f, tuning, pw, "fr-FR")

	assert.Equal(t, "POSTGRES_PASSWORD="+pw+"\nPOSTGRES_INITDB_ARGS=--locale-provider=icu --icu-locale=fr-FR --auth-host=scram-sha-256 --auth-local=trust\n", envSeen)
	assert.Equal(t, string(pgsetup.InitdbEnv(pw, "fr-FR")), envSeen)
	_, err := os.Stat(filepath.Join(root, "/etc/basalith/postgres/initdb.env"))
	assert.True(t, os.IsNotExist(err), "env removed")
	conf, err := os.ReadFile(filepath.Join(root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Equal(t, tuning.Conf(), conf)
	assert.NotContains(t, string(conf), pw)
	cst, err := os.Stat(filepath.Join(root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), cst.Mode().Perm())
	st, err := os.Stat(filepath.Join(root, pgsetup.DataDir))
	require.NoError(t, err)
	assert.True(t, st.IsDir())
	assert.Equal(t, os.FileMode(0o711), st.Mode().Perm())
	for _, l := range fk.Lines() {
		assert.NotContains(t, l, pw)
	}
	assert.True(t, hasLine(fk.Lines(), "docker run -d --name basalith-postgres"))
	assert.Contains(t, strings.Join(fk.Lines(), "\n"), "--shm-size 256m")
}

func TestEnsure_EnvRemovedOnFailure(t *testing.T) {
	fast(t)
	root := t.TempDir()
	fk := systemtest.New(t).
		On("docker inspect", system.Result{}, exit1()).
		On("docker run", system.Result{ExitCode: 125}, &system.ExitError{Code: 125, Stderr: "boom"}).
		On("docker logs", system.Result{}, nil)
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: root}, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	_, serr := os.Stat(filepath.Join(root, "/etc/basalith/postgres/initdb.env"))
	assert.True(t, os.IsNotExist(serr))
}

func TestEnsure_SecondRunTouchesNothing(t *testing.T) {
	fast(t)
	root := t.TempDir()
	f := system.Files{Root: root}
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker restart", ok(""), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, f, tuning, pw, "fr-FR")
	requireEnsure(t, context.Background(), fk, f, tuning, pw, "fr-FR")
	lines := fk.Lines()
	// First call: the configuration is new, so a restart. The second: nothing.
	assert.Equal(t, 1, countPrefix(lines, "docker restart"))
	assert.False(t, hasLine(lines, "docker run"))
	assert.False(t, hasLine(lines, "docker start"))
	_, err := os.Stat(filepath.Join(root, "/etc/basalith/postgres/initdb.env"))
	assert.True(t, os.IsNotExist(err))
}

func TestEnsure_RunningUnchangedTouchesNothing(t *testing.T) {
	fast(t)
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, tuning.Conf(), 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, f, tuning, pw, "fr-FR")
	for _, l := range fk.Lines() {
		assert.False(t, strings.HasPrefix(l, "docker run") || strings.HasPrefix(l, "docker restart") || strings.HasPrefix(l, "docker start"), l)
	}
}

func TestEnsure_RestartsWhenConfChanged(t *testing.T) {
	fast(t)
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, pgsetup.Tune(1<<30, 100).Conf(), 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker restart", ok(""), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, f, tuning, pw, "fr-FR")
	assert.Equal(t, 1, countPrefix(fk.Lines(), "docker restart basalith-postgres"))
	assert.False(t, hasLine(fk.Lines(), "docker run"))
}

func TestEnsure_StartsStoppedContainer(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", ok("exited\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker start", ok(""), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR")
	assert.Equal(t, 1, countPrefix(fk.Lines(), "docker start basalith-postgres"))
	assert.False(t, hasLine(fk.Lines(), "docker run"))
}

func TestEnsure_WaitsUntilReady(t *testing.T) {
	t.Cleanup(pgsetup.SetReadyTiming(5*time.Second, time.Millisecond))
	n := 0
	fk := systemtest.New(t).On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).On("docker restart", ok(""), nil)
	runner := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		if len(c.Args) > 0 && c.Args[0] == "exec" {
			n++
			if n < 3 {
				return system.Result{ExitCode: 2}, &system.ExitError{Code: 2}
			}
			return ok("accepting"), nil
		}
		return fk.Run(ctx, c)
	})
	requireEnsure(t, context.Background(), runner, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR")
	assert.Equal(t, 3, n)
}

func TestEnsure_RespectsContext(t *testing.T) {
	t.Cleanup(pgsetup.SetReadyTiming(time.Minute, 10*time.Millisecond))
	ctx, cancel := context.WithCancel(context.Background())
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker restart", ok(""), nil).
		On("docker exec", system.Result{ExitCode: 2}, &system.ExitError{Code: 2})
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := pgsetup.Ensure(ctx, fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestReadyTiming_Defaults(t *testing.T) {
	timeout, interval := pgsetup.ReadyTiming()
	assert.Equal(t, 120*time.Second, timeout)
	assert.Equal(t, time.Second, interval)
}

func TestEnsure_DiskFullExplained(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", system.Result{}, exit1()).
		On("docker run", ok("id"), nil).
		On("docker exec", system.Result{ExitCode: 1}, &system.ExitError{Code: 1}).
		On("docker logs", system.Result{
			Stderr: []byte("initdb: error: could not write: No space left on device\n" + pw),
		}, nil).
		On("df -B1 --output=avail /var/lib/basalith", ok("     Avail\n 322122547\n"), nil)
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The container did not start: the disk is full (0.3 GB free).", se.Cause)
	assert.Equal(t, se.Cause, se.Error())
	assert.Equal(t, "Free at least 5 GB, for example: sudo journalctl --vacuum-size=200M for the whole system journal.", se.Fix)
	assert.NotContains(t, se.Cause+se.Fix, pw)
	assert.True(t, hasLine(fk.Lines(), "docker logs --tail 30 basalith-postgres"))
}

func TestEnsure_DiskFullWithoutDf(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", ok("exited\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker start", ok(""), nil).
		On("docker exec", system.Result{ExitCode: 1}, &system.ExitError{Code: 1}).
		On("docker logs", system.Result{Stdout: []byte("No space left on device")}, nil).
		On("df", system.Result{}, errors.New("df absent"))
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The container did not start: the disk is full.", se.Cause)
}

func TestEnsure_OtherFailure(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", ok("exited\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker start", ok(""), nil).
		On("docker exec", system.Result{ExitCode: 1}, &system.ExitError{Code: 1}).
		On("docker logs", system.Result{Stderr: []byte("FATAL: could not open file " + pw)}, nil)
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The container did not start.", se.Cause)
	assert.Equal(t, "Run \"sudo docker logs basalith-postgres\", then look at \"sudo ls /var/lib/basalith/postgres/18/docker/log\" to see the cause.", se.Fix)
	assert.NotContains(t, se.Cause+se.Fix, pw)
}

func TestEnsure_StartFailureIsStartError(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", ok("exited\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker start", system.Result{ExitCode: 1}, &system.ExitError{Code: 1, Stderr: "no space left on device"}).
		On("docker logs", system.Result{Stderr: []byte("No space left on device")}, nil).
		On("df", ok("Avail\n5368709120\n"), nil)
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "(5.0 GB free)")
}

func TestEnsure_RejectsBadInput(t *testing.T) {
	fk := systemtest.New(t)
	f := system.Files{Root: t.TempDir()}
	for _, loc := range []string{"", "fr_FR", "fr-FR\nX=1", "fr FR", "f", "fr-"} {
		_, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, loc, nil)
		assert.Error(t, err, loc)
	}
	for _, p := range []string{"", "a\nb"} {
		_, err := pgsetup.Ensure(context.Background(), fk, f, tuning, p, "fr-FR", nil)
		assert.Error(t, err)
	}
	assert.Empty(t, fk.Lines())
}

func TestEnsure_DockerMissingIsPlainError(t *testing.T) {
	fk := systemtest.New(t).On("docker inspect", system.Result{}, errors.New("could not run docker"))
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	require.Error(t, err)
	var se *pgsetup.StartError
	assert.False(t, errors.As(err, &se))
	assert.False(t, hasLine(fk.Lines(), "docker run"))
}

type runnerFunc func(context.Context, system.Cmd) (system.Result, error)

func (f runnerFunc) Run(ctx context.Context, c system.Cmd) (system.Result, error) { return f(ctx, c) }

func countPrefix(lines []string, p string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, p) {
			n++
		}
	}
	return n
}

func TestEnsure_DiskFullCaseInsensitiveFromDockerStderr(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", system.Result{}, exit1()).
		On("docker run", system.Result{}, &system.ExitError{Code: 125, Stderr: "write /var/lib: no space left on device"}).
		On("docker logs", system.Result{}, nil).
		On("df", ok("Avail\n5368709120\n"), nil)
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "the disk is full")
}

func TestFSFailure_ENOSPCIsDiskFull(t *testing.T) {
	fk := systemtest.New(t).On("df", ok("Avail\n322122547\n"), nil)
	wrapped := fmt.Errorf("writing /x: %w", &fs.PathError{Op: "write", Path: "/x", Err: syscall.ENOSPC})
	err := pgsetup.FSFailure(context.Background(), fk, wrapped)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The container did not start: the disk is full (0.3 GB free).", se.Cause)
}

func TestEnsure_OtherFilesystemErrorIsWrapped(t *testing.T) {
	fast(t)
	root := t.TempDir()
	// /var/lib/basalith is a file: creating DataDir fails.
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "/var/lib/basalith"), nil, 0o644))
	fk := systemtest.New(t).On("docker inspect", system.Result{}, exit1())
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: root}, tuning, pw, "fr-FR", nil)
	require.Error(t, err)
	var se *pgsetup.StartError
	assert.False(t, errors.As(err, &se))
	assert.Contains(t, err.Error(), "basalith")
	assert.NotContains(t, err.Error(), pw)
	assert.False(t, hasLine(fk.Lines(), "docker run"))
}

func TestEnsure_FailedRestartIsRetried(t *testing.T) {
	fast(t)
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, pgsetup.Tune(1<<30, 100).Conf(), 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker logs", system.Result{}, nil).
		On("docker exec", ok("accepting"), nil).
		On("docker restart", system.Result{ExitCode: 1}, &system.ExitError{Code: 1})
	_, err := pgsetup.Ensure(context.Background(), fk, f, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	fk.On("docker restart", ok(""), nil)
	requireEnsure(t, context.Background(), fk, f, tuning, pw, "fr-FR")
	assert.Equal(t, 2, countPrefix(fk.Lines(), "docker restart"))
}

func TestEnsure_InspectFailureIsNotCreate(t *testing.T) {
	fk := systemtest.New(t).On("docker inspect", system.Result{ExitCode: 1},
		&system.ExitError{Code: 1, Stderr: "Cannot connect to the Docker daemon"})
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Docker is not responding")
	assert.False(t, hasLine(fk.Lines(), "docker run"))
}

func TestEnsure_FailsFastWhenContainerIsDown(t *testing.T) {
	for _, st := range []string{"exited", "dead", "restarting"} {
		t.Run(st, func(t *testing.T) {
			t.Cleanup(pgsetup.SetReadyTiming(time.Minute, time.Millisecond))
			n := 0
			fk := systemtest.New(t).On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
				On("docker restart", ok(""), nil).On("docker logs", system.Result{}, nil)
			runner := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
				if len(c.Args) > 0 && c.Args[0] == "exec" {
					n++
					fk.On("docker inspect", ok(st+"\n"), nil)
					return system.Result{ExitCode: 1}, &system.ExitError{Code: 1}
				}
				return fk.Run(ctx, c)
			})
			start := time.Now()
			_, err := pgsetup.Ensure(context.Background(), runner, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
			var se *pgsetup.StartError
			require.ErrorAs(t, err, &se)
			assert.Equal(t, 1, n)
			assert.Less(t, time.Since(start), 10*time.Second)
		})
	}
}

func TestEnsure_UnpausesPausedContainer(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", ok("paused\n"), nil).On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker unpause", ok(""), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR")
	assert.Equal(t, 1, countPrefix(fk.Lines(), "docker unpause basalith-postgres"))
	assert.False(t, hasLine(fk.Lines(), "docker start"))
}

func TestEnsure_RemovesStaleEnvFile(t *testing.T) {
	fast(t)
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	stale := filepath.Join(root, "/etc/basalith/postgres/initdb.env")
	require.NoError(t, os.WriteFile(stale, []byte("POSTGRES_PASSWORD=old\n"), 0o600))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker restart", ok(""), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, f, tuning, pw, "fr-FR")
	_, err := os.Stat(stale)
	assert.True(t, os.IsNotExist(err))
}

func TestEnsure_ExistingDataDirKeepsOwnerGetsTraversal(t *testing.T) {
	fast(t)
	root := t.TempDir()
	dir := filepath.Join(root, pgsetup.DataDir)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.Chmod(dir, 0o700))
	fk := systemtest.New(t).
		On("docker inspect", system.Result{}, exit1()).
		On("docker run", ok("id"), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, system.Files{Root: root}, tuning, pw, "fr-FR")
	st, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o711), st.Mode().Perm())

	// A folder that is already traversable is not modified.
	require.NoError(t, os.Chmod(dir, 0o755))
	fk2 := systemtest.New(t).
		On("docker inspect", system.Result{}, exit1()).
		On("docker run", ok("id"), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk2, system.Files{Root: root}, tuning, pw, "fr-FR")
	st, _ = os.Stat(dir)
	assert.Equal(t, os.FileMode(0o755), st.Mode().Perm())
}

func TestEnsure_FailureShowsJsonlogTail(t *testing.T) {
	fast(t)
	var jl strings.Builder
	jl.WriteString("truncated {\n")
	jl.WriteString(`{"error_severity":"LOG","message":"ignored"}` + "\n")
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&jl, `{"error_severity":"FATAL","message":"failure no. %d","detail":"SECRET","statement":"SELECT SECRET"}`+"\n", i)
	}
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker exec basalith-postgres pg_isready", system.Result{ExitCode: 1}, &system.ExitError{Code: 1}).
		On("docker exec basalith-postgres sh", ok(jl.String()), nil).
		On("docker restart", ok(""), nil).
		On("docker logs", system.Result{}, nil)
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Fix, "sudo ls /var/lib/basalith/postgres/18/docker/log")
	assert.Contains(t, se.Fix, "FATAL: failure no. 11")
	assert.Contains(t, se.Fix, "failure no. 2;")
	assert.NotContains(t, se.Fix, "failure no. 1;")
	assert.NotContains(t, se.Fix, "ignored")
	assert.NotContains(t, se.Fix, "SECRET")
}

// A log message, which a project can influence, must carry no control
// sequence to the installer's root terminal.
func TestEnsure_JsonlogTailStripsControls(t *testing.T) {
	fast(t)
	line := `{"error_severity":"ERROR","message":"a\u001b[31mred\u009b31m\u0007‮end\r\nx"}` + "\n"
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker exec basalith-postgres pg_isready", system.Result{ExitCode: 1}, &system.ExitError{Code: 1}).
		On("docker exec basalith-postgres sh", ok(line), nil).
		On("docker restart", ok(""), nil).
		On("docker logs", system.Result{}, nil)
	_, err := pgsetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR", nil)
	var se *pgsetup.StartError
	require.ErrorAs(t, err, &se)
	for _, bad := range []string{"\x1b", "\u009b", "\a", "‮", "\r"} {
		assert.NotContains(t, se.Fix, bad)
	}
	assert.Contains(t, se.Fix, "ERROR: a[31mred31mend x")
}

func requireEnsure(t *testing.T, ctx context.Context, r system.Runner, f system.Files, tu pgsetup.Tuning, password, locale string) pgsetup.Result {
	t.Helper()
	res, err := pgsetup.Ensure(ctx, r, f, tu, password, locale, nil)
	require.NoError(t, err)
	return res
}

const imageInspect = "docker inspect -f {{.Config.Image}}"

func TestEnsure_UnchangedConfigNoRestart(t *testing.T) {
	fast(t)
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, tuning.Conf(), 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker exec", ok("accepting"), nil)
	res := requireEnsure(t, context.Background(), fk, f, tuning, pw, "fr-FR")
	assert.Equal(t, pgsetup.Result{}, res)
	assert.False(t, hasLine(fk.Lines(), "docker restart"))
	assert.False(t, hasLine(fk.Lines(), "docker rm"))
}

func TestEnsure_ChangedSettingRestartsOnce(t *testing.T) {
	fast(t)
	root := t.TempDir()
	f := system.Files{Root: root}
	old := strings.Replace(string(tuning.Conf()), "pg_stat_statements.track_utility = off", "pg_stat_statements.track_utility = on", 1)
	require.NotEqual(t, string(tuning.Conf()), old)
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, []byte(old), 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker restart", ok(""), nil).
		On("docker exec", ok("accepting"), nil)
	res := requireEnsure(t, context.Background(), fk, f, tuning, pw, "fr-FR")
	assert.Equal(t, 1, countPrefix(fk.Lines(), "docker restart"))
	assert.True(t, res.Restarted)
	assert.False(t, res.Recreated)
	assert.Positive(t, res.Downtime, "outage measured, from the restart to \"accepting\"")
	assert.Equal(t, []string{"track_utility"}, res.Changed)
}

func TestEnsure_NewImageRecreatesKeepingData(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok("postgres:18.5@sha256:0000\n"), nil).
		On("docker image inspect", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "No such image"}). // former pins: absent
		On("docker image inspect "+pgsetup.ImageDigest, ok("[]"), nil).
		On("docker stop", ok(""), nil).
		On("docker rm", ok(""), nil).
		On("docker run", ok("id"), nil).
		On("docker exec", ok("accepting"), nil)
	res := requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR")
	assert.True(t, res.Recreated)
	assert.False(t, res.Restarted)
	assert.Positive(t, res.Downtime, "outage measured, from the stop to \"accepting\"")
	lines := fk.Lines()
	assert.Equal(t, 1, countPrefix(lines, "docker rm"))
	assert.Equal(t, 1, countPrefix(lines, "docker run"))
	assert.Equal(t, 0, countPrefix(lines, "docker restart"))
	for _, l := range lines {
		if strings.HasPrefix(l, "docker run") {
			assert.Contains(t, l, "-v "+pgsetup.DataDir+":/var/lib/postgresql")
			assert.Contains(t, l, pgsetup.ImageDigest)
		}
	}
}

func TestEnsure_ImageIsPinnedByDigest(t *testing.T) {
	assert.Contains(t, pgsetup.ImageDigest, "@sha256:")
	args := pgsetup.RunArgs("/c", "/d", "/e", 256, 5432, 999, 999)
	found := false
	for _, a := range args {
		if strings.HasPrefix(a, "postgres:") {
			found = true
			assert.Contains(t, a, "@sha256:")
		}
	}
	assert.True(t, found)
}

func TestRunArgs_PGPORT(t *testing.T) {
	args := pgsetup.RunArgs("/c", "/d", "/e", 256, 5433, 999, 999)
	joined := strings.Join(args, " ")
	assert.Contains(t, joined, "--env PGPORT=5433 ")
	img := slices.Index(args, pgsetup.ImageDigest)
	env := slices.Index(args, "PGPORT=5433")
	require.Positive(t, img)
	assert.Less(t, env, img, "the option comes before the image")
}

const envInspect = "docker inspect -f {{range .Config.Env}}{{println .}}{{end}} " + pgsetup.Container

func TestEnsure_PortChangeRecreatesOnce(t *testing.T) {
	fast(t)
	tu := tuning
	tu.Port = 5433
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On(envInspect, ok("POSTGRES_PASSWORD="+pw+"\nPGPORT=5432\nPATH=/usr/bin\n"), nil).
		On("docker stop", ok(""), nil).
		On("docker rm", ok(""), nil).
		On("docker run", ok("id"), nil).
		On("docker exec", ok("accepting"), nil)
	res := requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, tu, pw, "fr-FR")
	assert.True(t, res.Recreated)
	assert.False(t, res.Restarted)
	lines := fk.Lines()
	assert.Equal(t, 1, countPrefix(lines, "docker rm"))
	assert.Equal(t, 1, countPrefix(lines, "docker run"))
	assert.Equal(t, 0, countPrefix(lines, "docker restart"))
	for _, l := range lines {
		if strings.HasPrefix(l, "docker run") {
			assert.Contains(t, l, "-v "+pgsetup.DataDir+":/var/lib/postgresql")
			assert.Contains(t, l, "--env PGPORT=5433")
		}
	}
}

func TestEnsure_SamePortNoRecreate(t *testing.T) {
	fast(t)
	for name, env := range map[string]string{
		"PGPORT identical": "PGPORT=5432\n",
		// A container of a version without PGPORT runs on the image port.
		"PGPORT absent": "PATH=/usr/bin\n",
	} {
		t.Run(name, func(t *testing.T) {
			fk := systemtest.New(t).
				On("docker inspect", ok("running\n"), nil).
				On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
				On(envInspect, ok(env), nil).
				On("docker restart", ok(""), nil).
				On("docker exec", ok("accepting"), nil)
			res := requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR")
			assert.False(t, res.Recreated)
			assert.Zero(t, countPrefix(fk.Lines(), "docker rm"))
			assert.Zero(t, countPrefix(fk.Lines(), "docker run"))
		})
	}
}

// The version is read from Image: no literal here, so the image watch
// (deploy/release/image-watch.sh) does not have to edit this test.
func TestVersion(t *testing.T) {
	assert.Regexp(t, `^18\.[0-9]+$`, pgsetup.Version())
	assert.Equal(t, "postgres:"+pgsetup.Version(), pgsetup.Image)
}

// withFirstLine returns conf with its first line (the header comment) replaced.
func withFirstLine(conf []byte, header string) []byte {
	_, rest, _ := strings.Cut(string(conf), "\n")
	return []byte(header + "\n" + rest)
}

// oldHeader stands for the header written by an earlier version: a comment
// that differs from the current one, with the same settings below it.
const oldHeader = "# Généré par Basalith. Ne pas modifier : ce fichier est réécrit à chaque installation."

func TestEnsure_HeaderOnlyChange_NoRestart(t *testing.T) {
	fast(t)
	root := t.TempDir()
	f := system.Files{Root: root}
	old := withFirstLine(tuning.Conf(), oldHeader)
	require.NotEqual(t, tuning.Conf(), old)
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, old, 0o644, "root", "root"))
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).On("docker inspect -f {{.Config.Image}}", ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker restart", ok(""), nil).
		On("docker exec", ok("accepting"), nil)
	res := requireEnsure(t, context.Background(), fk, f, tuning, pw, "fr-FR")

	conf, err := os.ReadFile(filepath.Join(root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Equal(t, tuning.Conf(), conf, "file rewritten with the new header")
	assert.Equal(t, 0, countPrefix(fk.Lines(), "docker restart"))
	assert.False(t, res.Restarted)
	assert.Empty(t, res.Changed)
}

func TestConfIs_IgnoresComments(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, withFirstLine(tuning.Conf(), oldHeader), 0o644, "root", "root"))
	assert.True(t, pgsetup.ConfIs(f, tuning.Conf()), "only the header differs")
	assert.False(t, pgsetup.ConfIs(f, pgsetup.Tune(1<<30, 100).Conf()), "a setting differs")
}
