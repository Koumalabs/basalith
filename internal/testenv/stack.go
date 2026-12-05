// Package testenv starts a disposable Postgres and PgBouncer for the
// integration tests.
package testenv

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
)

// Postgres image: exact tag requested (18.6), verified published.
const postgresImage = "postgres:18.7"

const (
	superPassword = "postgres-test-password"
	adminPassword = "pooler-admin-test-password"
	authPassword  = "pooler-auth-test-password"
	// explorerPassword: password of the basalith_x_<project> roles, set by the bootstrap.
	explorerPassword = "explorer-test-password"
)

// Stack describes a running Postgres and PgBouncer.
type Stack struct {
	// AdminDSN: postgres superuser, from the host (mapped port).
	AdminDSN string
	// PoolerHost, PoolerPort: PgBouncer address from the host.
	PoolerHost string
	PoolerPort int
	// PoolerAdminDSN: PgBouncer administration console (pgbouncer database).
	PoolerAdminDSN string
	// ProjectsFile: host path of projects.ini, in a folder mounted at /etc/pgbouncer/aliases.
	ProjectsFile string
	// AuthPassword: pgbouncer_auth password known to PgBouncer; the
	// bootstrap must set it on the Postgres role.
	AuthPassword string
	// ExplorerPassword: password that the bootstrap sets on the basalith_x_<project> roles.
	ExplorerPassword string
	// BackendHost, BackendPort: Postgres address from PgBouncer.
	BackendHost string
	BackendPort int
	// PostgresContainer: name of the Postgres container, for `docker exec`.
	PostgresContainer string
	// Filled in with Options.TLSDir only.
	// PoolerContainerID: PgBouncer container, to make it share its network.
	PoolerContainerID string
	// PoolerInternalPort: PgBouncer listening port inside its container.
	PoolerInternalPort int
	// PoolerConfDir: host folder mounted on /etc/pgbouncer (pgbouncer.ini,
	// hba.conf, userlist.txt). A test rewrites it with
	// system.Files{Root: PoolerConfDir} and the path "/pgbouncer.ini".
	PoolerConfDir string
}

// Options configures StartStackWith.
type Options struct {
	// TLSDir, if not empty, is a host folder containing
	// fullchain.pem and privkey.pem. PgBouncer then runs as in
	// production: image built by poolersetup.BuildImage from
	// the embedded files, poolersetup configuration (ini, hba, userlist) mounted
	// read-only on /etc/pgbouncer, TLS mounted on /etc/basalith/tls,
	// --entrypoint pgbouncer, --user and --ulimit.
	//
	// Differences from RunArgs, which testcontainers or Docker Desktop impose:
	// bridge network shared with Postgres (not --network host) and therefore
	// "* = host=postgres" instead of 127.0.0.1; published port; no
	// --log-driver journald or --restart; uid:gid 1001:1001 (the test files
	// are readable by all, not root:basalith-pgbouncer).
	TLSDir string
}

// StartStack starts Postgres and PgBouncer, and stops them at the end of the test.
func StartStack(t *testing.T) *Stack {
	t.Helper()
	return StartStackWith(t, Options{})
}

// StartStackWith is StartStack with options.
func StartStackWith(t *testing.T, opts Options) *Stack {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()

	net, err := network.New(ctx)
	if err != nil {
		t.Fatalf("network: %v", err)
	}
	t.Cleanup(func() { _ = net.Remove(context.Background()) })

	pg, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        postgresImage,
			ExposedPorts: []string{"5432/tcp"},
			Env:          map[string]string{"POSTGRES_PASSWORD": superPassword},
			Cmd: []string{"-c", "shared_preload_libraries=pg_stat_statements",
				"-c", "password_encryption=scram-sha-256",
				"-c", "logging_collector=on",
				"-c", "log_destination=jsonlog",
				"-c", "log_directory=log",
				"-c", "log_filename=postgresql-%a-%H.log",
				"-c", "log_rotation_age=60",
				"-c", "log_rotation_size=0",
				"-c", "log_truncate_on_rotation=on",
				"-c", "log_min_error_statement=panic",
				"-c", "log_timezone=UTC",
				"-c", "pg_stat_statements.track_utility=off",
				"-c", "lc_messages=C"},
			Networks:       []string{net.Name},
			NetworkAliases: map[string][]string{net.Name: {"postgres"}},
			// The published port may appear after the log line (Docker
			// Desktop): MappedPort would otherwise fail ("port 5432/tcp not found").
			WaitingFor: wait.ForAll(
				// The log goes to a file (logging_collector): we
				// probe the server rather than read the container output.
				// During initdb, the temporary server does not listen on TCP.
				wait.ForExec([]string{"pg_isready", "-h", "127.0.0.1"}).
					WithStartupTimeout(90*time.Second),
				wait.ForListeningPort("5432/tcp").WithStartupTimeout(90*time.Second),
			).WithDeadline(90 * time.Second),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, pg)
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}

	// Mounted folder (not the file): an atomic rewrite on the host side
	// (temporary file + rename) stays visible in the container.
	confDir := t.TempDir()
	aliasDir := filepath.Join(confDir, "aliases")
	if err := os.Mkdir(aliasDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(aliasDir, 0o755); err != nil { // contourne l'umask
		t.Fatal(err)
	}
	projects := filepath.Join(aliasDir, "projects.ini")
	if err := os.WriteFile(projects, []byte("; aliases generated by basalith\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pgHost, err := pg.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pgPort, err := pg.MappedPort(ctx, "5432/tcp")
	if err != nil {
		t.Fatal(err)
	}

	req := testcontainers.ContainerRequest{
		ExposedPorts:   []string{"6432/tcp"},
		Networks:       []string{net.Name},
		NetworkAliases: map[string][]string{net.Name: {"pgbouncer"}},
		WaitingFor:     wait.ForListeningPort("6432/tcp").WithStartupTimeout(90 * time.Second),
	}
	// A single image, named after the content of deploy/pgbouncer (a
	// change to the Dockerfile gives a new image), built by
	// BuildImage and never deleted: a
	// FromDockerfile build of testcontainers gives the same ID
	// (cache) and deletes it by ID at the end of the test, which would remove
	// the image from under another package running in parallel.
	tag := poolersetup.ImageTag()
	if err := poolersetup.BuildImage(ctx, system.NewExecRunner(io.Discard), tag); err != nil {
		t.Fatalf("pgbouncer image: %v", err)
	}
	req.Image = tag
	poolerConfDir := ""
	if opts.TLSDir == "" {
		req.Env = map[string]string{
			"PGBOUNCER_AUTH_PASSWORD":  authPassword,
			"PGBOUNCER_ADMIN_PASSWORD": adminPassword,
		}
		req.HostConfigModifier = func(hc *container.HostConfig) {
			hc.Binds = append(hc.Binds, aliasDir+":/etc/pgbouncer/aliases")
		}
	} else {
		writeConf(t, confDir)
		poolerConfDir = confDir
		req.Entrypoint = []string{"pgbouncer"}
		req.Cmd = []string{"/etc/pgbouncer/pgbouncer.ini"}
		req.User = "1001:1001"
		req.HostConfigModifier = func(hc *container.HostConfig) {
			hc.Binds = append(hc.Binds,
				confDir+":/etc/pgbouncer:ro",
				opts.TLSDir+":"+poolersetup.TLSDir+":ro")
			hc.Ulimits = []*container.Ulimit{{Name: "nofile", Soft: 4096, Hard: 4096}}
		}
	}
	pb, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	testcontainers.CleanupContainer(t, pb)
	if err != nil {
		t.Fatalf("pgbouncer: %v", err)
	}

	pbHost, err := pb.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pbPort, err := pb.MappedPort(ctx, "6432/tcp")
	if err != nil {
		t.Fatal(err)
	}

	pgName, err := pg.Name(ctx)
	if err != nil {
		t.Fatal(err)
	}

	return &Stack{
		PostgresContainer:  strings.TrimPrefix(pgName, "/"),
		PoolerContainerID:  pb.GetContainerID(),
		PoolerInternalPort: 6432,
		PoolerConfDir:      poolerConfDir,
		AdminDSN:           fmt.Sprintf("postgres://postgres:%s@%s:%s/postgres?sslmode=disable", superPassword, pgHost, pgPort.Port()),
		PoolerHost:         pbHost,
		PoolerPort:         int(pbPort.Num()),
		PoolerAdminDSN:     fmt.Sprintf("postgres://pgbouncer_admin:%s@%s:%s/pgbouncer?sslmode=disable", adminPassword, pbHost, pbPort.Port()),
		ProjectsFile:       projects,
		AuthPassword:       authPassword,
		ExplorerPassword:   explorerPassword,
		BackendHost:        "postgres",
		BackendPort:        5432,
	}
}

// writeConf writes the poolersetup configuration into confDir. Only the backend
// host differs: Postgres is reached by its alias on the Docker network.
func writeConf(t *testing.T, confDir string) {
	t.Helper()
	c := poolersetup.DefaultConfig(6432)
	backend := "port=" + strconv.Itoa(c.BackendPort)
	ini := strings.Replace(string(c.Ini()), "host=127.0.0.1 "+backend, "host=postgres "+backend, 1)
	userlist, err := poolersetup.Userlist(authPassword, adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"pgbouncer.ini": []byte(ini),
		"hba.conf":      poolersetup.HBA(),
		"userlist.txt":  userlist,
	} {
		p := filepath.Join(confDir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
