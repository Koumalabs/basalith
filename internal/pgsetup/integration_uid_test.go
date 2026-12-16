package pgsetup_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/pgsetup"
)

// TestRunArgs_OtherUIDStartsPostgres runs the image with exactly the
// arguments of RunArgs for uid 998 (uid 999 held by another account), on a
// data folder prepared as ensureDataDir does: mount point 0711 root, 18
// 0711 root, 18/docker 0700 owned by the uid. Postgres must initialize and
// start without root, and its files must belong to 998, never to 999.
// A named volume stands for /var/lib/basalith/postgres (Docker Desktop does
// not keep the owners of a shared macOS folder).
func TestRunArgs_OtherUIDStartsPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is not installed")
	}
	docker := func(args ...string) (string, error) {
		out, err := exec.Command("docker", args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	vol, name := "basalith-uid-test-"+suffix, "basalith-uid-test-"+suffix
	_, err := docker("volume", "create", vol)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = docker("rm", "-f", name)
		_, _ = docker("volume", "rm", "-f", vol)
	})
	out, err := docker("run", "--rm", "-v", vol+":/v", "--entrypoint", "sh", pgsetup.ImageDigest, "-c",
		"chmod 0711 /v && mkdir -m 0711 /v/18 && mkdir -m 0700 /v/18/docker && chown 998:998 /v/18/docker")
	require.NoError(t, err, out)

	dir := t.TempDir()
	conf, env := filepath.Join(dir, "basalith.conf"), filepath.Join(dir, "initdb.env")
	// Not 5432: the host network of Docker Desktop is shared.
	const port = 54329
	tu := pgsetup.Tune(1<<30, 100)
	tu.Port = port
	require.NoError(t, os.WriteFile(conf, tu.Conf(), 0o644))
	require.NoError(t, os.WriteFile(env, pgsetup.InitdbEnv("integration-test-password", "fr-FR"), 0o644))
	args := pgsetup.RunArgs(conf, vol, env, 64, port, 998, 998)
	args[slices.Index(args, pgsetup.Container)] = name
	out, err = docker(args...)
	require.NoError(t, err, out)

	deadline := time.Now().Add(90 * time.Second)
	for {
		// The command of waitReady, without -U: it needs PGUSER.
		ready, err := docker("exec", name, "pg_isready", "-h", "127.0.0.1")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			logs, _ := docker("exec", name, "sh", "-c", "tail -n 8 /var/lib/postgresql/18/docker/log/*.json")
			t.Fatalf("Postgres did not start as 998 (%s):\n%s", ready, logs)
		}
		time.Sleep(500 * time.Millisecond)
	}
	got, err := docker("exec", name, "id", "-u")
	require.NoError(t, err, got)
	assert.Equal(t, "998", got)
	got, err = docker("exec", name, "stat", "-c", "%u:%g", "/var/lib/postgresql/18/docker/PG_VERSION", "/var/lib/postgresql/18/docker")
	require.NoError(t, err, got)
	assert.Equal(t, "998:998\n998:998", got)
	got, err = docker("exec", name, "psql", "-U", "postgres", "-tAc", "SHOW max_connections")
	require.NoError(t, err, got)
	assert.Equal(t, "100", got)
	got, err = docker("exec", name, "pg_isready")
	require.NoError(t, err, "socket, no user given: %s", got)
	got, err = docker("exec", name, "sh", "-c", `f=$(ls -t /var/lib/postgresql/18/docker/log/*.json 2>/dev/null | head -n 1); [ -n "$f" ] && tail -c 100 "$f"`)
	require.NoError(t, err, "logTail reads the log as the same uid: %s", got)
	got, err = docker("exec", name, "pg_dump", "-U", "postgres", "-s", "-d", "postgres")
	require.NoError(t, err, got)
}
