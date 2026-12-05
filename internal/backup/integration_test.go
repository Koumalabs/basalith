package backup_test

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/system"
)

// TestDump_Restorable backs up a real database through "docker exec" on a test
// postgres:18.7 container, with the real executor, then checks that
// pg_restore can read the dump.
func TestDump_Restorable(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: "postgres:18.7",
			Env:   map[string]string{"POSTGRES_PASSWORD": "integration-test-password"},
			WaitingFor: wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })

	psql := func(db, sql string) {
		t.Helper()
		code, r, err := ctr.Exec(ctx, []string{"psql", "-U", "postgres", "-d", db, "-v", "ON_ERROR_STOP=1", "-c", sql}, exec.Multiplexed())
		require.NoError(t, err)
		out, _ := io.ReadAll(r)
		require.Equal(t, 0, code, string(out))
	}
	psql("postgres", "CREATE DATABASE app_test")
	psql("app_test", "CREATE TABLE notes (id int PRIMARY KEY, body text)")
	psql("app_test", "INSERT INTO notes VALUES (1, 'hello')")

	name, err := ctr.Name(ctx)
	require.NoError(t, err)
	dir := t.TempDir()
	d := backup.Dumper{Container: strings.TrimPrefix(name, "/")}
	got, err := d.Run(ctx, system.NewExecRunner(io.Discard), dir, []string{"app_test"}, time.Now())
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Greater(t, got[0].Size, int64(0))

	require.NoError(t, ctr.CopyFileToContainer(ctx, got[0].Path, "/tmp/test.dump", 0o644))
	code, r, err := ctr.Exec(ctx, []string{"pg_restore", "--list", "/tmp/test.dump"}, exec.Multiplexed())
	require.NoError(t, err)
	out, _ := io.ReadAll(r)
	require.Equal(t, 0, code, string(out))
	assert.Contains(t, string(out), "TABLE DATA public notes")
}

// A database's owner can set ALTER DATABASE ... SET role there: without
// a contrary setting, pg_dump (connected as postgres) would run under that role,
// with no right on the tables, and the backup would fail.
func TestDump_IgnoresDatabaseRole(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: "postgres:18.7",
			Env:   map[string]string{"POSTGRES_PASSWORD": "integration-test-password"},
			WaitingFor: wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })
	psql := func(db, sql string) {
		t.Helper()
		code, r, err := ctr.Exec(ctx, []string{"psql", "-U", "postgres", "-d", db, "-v", "ON_ERROR_STOP=1", "-c", sql}, exec.Multiplexed())
		require.NoError(t, err)
		out, _ := io.ReadAll(r)
		require.Equal(t, 0, code, string(out))
	}
	psql("postgres", "CREATE ROLE a LOGIN")
	psql("postgres", "CREATE ROLE b LOGIN")
	psql("postgres", "CREATE DATABASE a OWNER a")
	psql("a", "SET ROLE a; CREATE TABLE notes (id int); INSERT INTO notes VALUES (1); ALTER DATABASE a SET role = 'b'")

	name, err := ctr.Name(ctx)
	require.NoError(t, err)
	d := backup.Dumper{Container: strings.TrimPrefix(name, "/")}
	got, err := d.Run(ctx, system.NewExecRunner(io.Discard), t.TempDir(), []string{"a"}, time.Now())
	require.NoError(t, err)
	require.Len(t, got, 1)
}

// s3Image is a compatible S3 image, pinned. minio/minio is no longer
// published on Docker Hub (nor on quay.io without an account): see the report of
// task 10. rustfs/rustfs:1.0.3 dates from 2026-10-17.
const s3Image = "rustfs/rustfs:1.0.3"

func TestS3_Upload(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()
	const access, secret = "basalithtest", "basalithtest-secret-key"
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        s3Image,
			ExposedPorts: []string{"9000/tcp"},
			Env:          map[string]string{"RUSTFS_ACCESS_KEY": access, "RUSTFS_SECRET_KEY": secret},
			WaitingFor:   wait.ForListeningPort("9000/tcp").WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })
	host, err := ctr.Host(ctx)
	require.NoError(t, err)
	port, err := ctr.MappedPort(ctx, "9000/tcp")
	require.NoError(t, err)

	cfg := config.Config{S3: config.S3Config{
		Endpoint: "http://" + host + ":" + port.Port(), Bucket: "backups",
		AccessKey: access, SecretKey: secret, Prefix: "night",
	}}
	host2, secure, err := backup.ParseEndpoint(cfg.S3.Endpoint)
	require.NoError(t, err)
	cl, err := minio.New(host2, &minio.Options{Creds: credentials.NewStaticV4(access, secret, ""), Secure: secure})
	require.NoError(t, err)
	require.NoError(t, cl.MakeBucket(ctx, "backups", minio.MakeBucketOptions{}))

	u, err := backup.NewS3(cfg)
	require.NoError(t, err)
	b := writeDump(t, "PGDMP-integration-content")
	require.NoError(t, u.Upload(ctx, b, strings.NewReader("PGDMP-integration-content"), 25))

	obj, err := cl.GetObject(ctx, "backups", "night/a/a-20261102T150405Z.dump", minio.GetObjectOptions{})
	require.NoError(t, err)
	defer obj.Close()
	data, err := io.ReadAll(obj)
	require.NoError(t, err)
	assert.Equal(t, "PGDMP-integration-content", string(data))
	_ = os.Remove(b.Path)
}

// TestRestore_IntoPreparedDatabase restores a real dump into a database prepared
// the way engine.Create does (owner role, pg_stat_statements already
// installed): without filtering the list, COMMENT ON EXTENSION fails under
// --role; without --no-privileges, the original role would keep its rights.
func TestRestore_IntoPreparedDatabase(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: "postgres:18.7",
			Env:   map[string]string{"POSTGRES_PASSWORD": "integration-test-password"},
			WaitingFor: wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(ctr) })

	psqlAs := func(user, db, sql string) string {
		t.Helper()
		code, r, err := ctr.Exec(ctx, []string{"psql", "-U", user, "-d", db, "-v", "ON_ERROR_STOP=1", "-At", "-c", sql}, exec.Multiplexed())
		require.NoError(t, err)
		out, _ := io.ReadAll(r)
		require.Equal(t, 0, code, string(out))
		return strings.TrimSpace(string(out))
	}
	psql := func(db, sql string) string { return psqlAs("postgres", db, sql) }
	psql("postgres", "CREATE ROLE app LOGIN PASSWORD 'x'")
	psql("postgres", "CREATE DATABASE app OWNER app TEMPLATE template0")
	psql("app", "CREATE EXTENSION pg_stat_statements")
	psql("app", "CREATE TABLE notes (id int PRIMARY KEY, body text)")
	psql("app", "INSERT INTO notes VALUES (1, 'hello')")
	psql("app", "ALTER TABLE notes OWNER TO app")
	psql("app", "GRANT SELECT ON notes TO app")
	// A database function, called during the restore by the
	// build of an expression index (code from the dump). It fails if the
	// session is superuser: the restore must run with the project's role only,
	// with no possible way back to postgres (RESET ROLE).
	psql("app", `CREATE FUNCTION guard(i int) RETURNS int IMMUTABLE LANGUAGE plpgsql AS $$
BEGIN
  IF (SELECT rolsuper FROM pg_roles WHERE rolname = session_user) THEN
    RAISE EXCEPTION 'restored with superuser rights';
  END IF;
  RETURN i;
END $$`)
	psql("app", "ALTER FUNCTION guard(int) OWNER TO app")
	// The index is built by the project's role, as pg_restore will do.
	psqlAs("app", "app", "CREATE INDEX notes_guard ON notes (guard(id))")

	name, err := ctr.Name(ctx)
	require.NoError(t, err)
	container := strings.TrimPrefix(name, "/")
	dir := t.TempDir()
	run := system.NewExecRunner(io.Discard)
	_, err = backup.Dumper{Container: container}.Run(ctx, run, dir, []string{"app"}, time.Now())
	require.NoError(t, err)
	b, err := backup.OpenBackup(dir, "app", "")
	require.NoError(t, err)
	defer b.Close()

	psql("postgres", "CREATE ROLE app_restore_x LOGIN PASSWORD 'x'")
	psql("postgres", "CREATE DATABASE app_restore_x OWNER app_restore_x TEMPLATE template0")
	psql("postgres", "REVOKE ALL ON DATABASE app_restore_x FROM PUBLIC")
	psql("app_restore_x", "CREATE EXTENSION IF NOT EXISTS pg_stat_statements")

	require.NoError(t, backup.Restorer{Container: container}.Restore(ctx, run, b, "app_restore_x", "app_restore_x"))

	assert.Equal(t, "hello", psql("app_restore_x", "SELECT body FROM notes WHERE id = 1"))
	assert.Equal(t, "app_restore_x", psql("app_restore_x", "SELECT tableowner FROM pg_tables WHERE tablename = 'notes'"))
	assert.Equal(t, "app_restore_x", psql("app_restore_x", "SELECT proowner::regrole FROM pg_proc WHERE proname = 'guard'"))
	assert.Equal(t, "app_restore_x", psql("app_restore_x", "SELECT tableowner FROM pg_tables WHERE tablename = 'notes'"))
	assert.Equal(t, "1", psql("app_restore_x", "SELECT count(*) FROM pg_extension WHERE extname = 'pg_stat_statements'"))
	// The original role gets nothing in the new database.
	assert.Equal(t, "f", psql("app_restore_x", "SELECT has_table_privilege('app', 'notes', 'SELECT')"))
}
