package pgsetup_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
)

// TestConf_AcceptedByPostgres starts postgres:18.7 with the file generated
// for 2 GiB. Only the file is tested: the network stays that of
// testcontainers (no --network host), and the queries go through the
// container's Unix socket, because listen_addresses is 127.0.0.1.
func TestConf_AcceptedByPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: pgsetup.Image,
			Env:   map[string]string{"POSTGRES_PASSWORD": "integration-test-password"},
			Cmd:   []string{"-c", "config_file=/etc/postgresql/basalith.conf"},
			Files: []testcontainers.ContainerFile{{
				Reader:            bytes.NewReader(pgsetup.Tune(2<<30, 100).Conf()),
				ContainerFilePath: "/etc/postgresql/basalith.conf",
				FileMode:          0o644,
			}},
			WaitingFor: wait.ForExec([]string{"pg_isready", "-h", "127.0.0.1"}).
				WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })

	psql := func(sql string) string {
		t.Helper()
		code, r, err := ctr.Exec(ctx, []string{"psql", "-U", "postgres", "-tAc", sql}, exec.Multiplexed())
		require.NoError(t, err)
		out, _ := io.ReadAll(r)
		require.Equal(t, 0, code, string(out))
		return strings.TrimSpace(string(out))
	}
	assert.Equal(t, "512MB", psql("SHOW shared_buffers"))
	assert.Equal(t, "pg_stat_statements", psql("SHOW shared_preload_libraries"))
	psql("CREATE EXTENSION pg_stat_statements")
	assert.Equal(t, "127.0.0.1", psql("SHOW listen_addresses"))
}

// TestInitdb_NoTrustOnTCP starts postgres:18.7 with exactly the
// environment file that Ensure writes, and checks that 127.0.0.1 requires a
// password (with --network host, a local user could otherwise
// connect as superuser).
func TestInitdb_NoTrustOnTCP(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()
	const password = "integration-test-password"
	env := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(pgsetup.InitdbEnv(password, "fr-FR"))), "\n") {
		k, v, _ := strings.Cut(l, "=")
		env[k] = v
	}
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: pgsetup.Image,
			Env:   env,
			Cmd:   []string{"-c", "config_file=/etc/postgresql/basalith.conf"},
			Files: []testcontainers.ContainerFile{{
				Reader:            bytes.NewReader(pgsetup.Tune(2<<30, 100).Conf()),
				ContainerFilePath: "/etc/postgresql/basalith.conf",
				FileMode:          0o644,
			}},
			WaitingFor: wait.ForExec([]string{"pg_isready", "-h", "127.0.0.1"}).
				WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })

	run := func(pass string, cmd ...string) (int, string) {
		t.Helper()
		opts := []exec.ProcessOption{exec.Multiplexed()}
		if pass != "" {
			opts = append(opts, exec.WithEnv([]string{"PGPASSWORD=" + pass}))
		}
		code, r, err := ctr.Exec(ctx, cmd, opts...)
		require.NoError(t, err)
		out, _ := io.ReadAll(r)
		return code, strings.TrimSpace(string(out))
	}
	tcp := []string{"psql", "-h", "127.0.0.1", "-U", "postgres", "-tAc", "SELECT 1"}

	code, out := run("wrong", tcp...)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, out, "password authentication failed")
	code, out = run("", tcp...)
	assert.NotEqual(t, 0, code, "without a password: %s", out)
	code, out = run(password, tcp...)
	assert.Equal(t, 0, code, out)

	code, out = run("", "psql", "-U", "postgres", "-tAc",
		"SELECT datlocprovider FROM pg_database WHERE datname='postgres'")
	require.Equal(t, 0, code, out)
	assert.Equal(t, "i", out)

	_, hba := run("", "cat", "/var/lib/postgresql/18/docker/pg_hba.conf")
	for _, l := range strings.Split(hba, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "#") {
			continue
		}
		if strings.HasPrefix(l, "host") {
			assert.NotContains(t, l, "trust", l)
		}
	}
}

// renameRunner runs the real commands, replacing basalith-postgres
// with the test container.
type renameRunner struct {
	inner system.Runner
	name  string
}

func (r renameRunner) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	args := make([]string, len(c.Args))
	for i, a := range c.Args {
		if a == pgsetup.Container {
			a = r.name
		}
		args[i] = a
	}
	c.Args = args
	return r.inner.Run(ctx, c)
}

// startMaxContainer starts ImageDigest with PGPORT=5432 and the basalith.conf of
// Tune(1 GiB, 100), mounted from a temporary host folder as
// RunArgs does: the file alone, read-only.
//
// Except under Docker Desktop: its macOS file sharing loses a single mounted
// file once replaced by a rename and the container stopped (measured:
// "No such file or directory" at each following restart). Under Linux, the
// same sequence rereads the new file at each restart (measured
// in a docker:dind daemon). Under Docker Desktop, the folder is therefore mounted,
// and config_file points into it.
func startMaxContainer(t *testing.T) (system.Files, system.Runner) {
	t.Helper()
	ctx := context.Background()
	runner := system.NewExecRunner(io.Discard)
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, f.MkdirAll(pgsetup.ConfDir, 0o755, "root", "root"))
	require.NoError(t, f.Write(pgsetup.ConfPath, pgsetup.Tune(1<<30, 100).Conf(), 0o644, "root", "root"))

	bind := filepath.Join(root, pgsetup.ConfPath) + ":/etc/postgresql/basalith.conf:ro"
	confFile := "/etc/postgresql/basalith.conf"
	info, err := runner.Run(ctx, system.Cmd{Name: "docker", Args: []string{"info", "--format", "{{.OperatingSystem}}"}})
	require.NoError(t, err)
	if strings.Contains(string(info.Stdout), "Docker Desktop") {
		bind = filepath.Join(root, pgsetup.ConfDir) + ":/etc/postgresql/basalith-dir:ro"
		confFile = "/etc/postgresql/basalith-dir/basalith.conf"
		t.Log("Docker Desktop: folder mounted instead of the single file")
	}

	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: pgsetup.ImageDigest,
			Env:   map[string]string{"POSTGRES_PASSWORD": "integration-test-password", "PGPORT": "5432"},
			Cmd:   []string{"-c", "config_file=" + confFile},
			HostConfigModifier: func(hc *container.HostConfig) {
				hc.Binds = append(hc.Binds, bind)
			},
			WaitingFor: wait.ForExec([]string{"pg_isready", "-h", "127.0.0.1"}).
				WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })
	return f, renameRunner{inner: runner, name: ctr.GetContainerID()}
}

func TestSetMaxConnections_Restart(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()
	f, r := startMaxContainer(t)
	n, err := pgsetup.ShowMaxConnections(ctx, r)
	require.NoError(t, err)
	require.Equal(t, 100, n)

	want := pgsetup.Tune(1<<30, 150)
	res, err := pgsetup.SetMaxConnections(ctx, r, f, want, "integration-test-password", nil)
	require.NoError(t, err)
	assert.Positive(t, res.Downtime)
	n, err = pgsetup.ShowMaxConnections(ctx, r)
	require.NoError(t, err)
	assert.Equal(t, 150, n)
	b, err := f.Read(pgsetup.ConfPath)
	require.NoError(t, err)
	assert.Contains(t, string(b), fmt.Sprintf("work_mem = %dMB\n", want.WorkMemMB))
	assert.Equal(t, string(want.Conf()), string(b))
	t.Logf("outage: %s", res.Downtime)
}

func TestSetMaxConnections_FailsThenRollsBack(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()
	f, r := startMaxContainer(t)
	before, err := f.Read(pgsetup.ConfPath)
	require.NoError(t, err)

	bad := pgsetup.Tune(1<<30, 100)
	bad.MaxConnections = 2 // below superuser_reserved_connections: Postgres refuses to start
	_, err = pgsetup.SetMaxConnections(ctx, r, f, bad, "integration-test-password", nil)
	var me *pgsetup.MaxError
	require.ErrorAs(t, err, &me)
	t.Logf("cause: %s\nfix: %s\noutage: %s", me.Cause, me.Fix, me.Downtime)
	assert.Equal(t, pgsetup.MaxRolledBack, me.State)
	assert.Contains(t, me.Fix, "max_connections")
	n, err := pgsetup.ShowMaxConnections(ctx, r)
	require.NoError(t, err)
	assert.Equal(t, 100, n)
	after, err := f.Read(pgsetup.ConfPath)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}
