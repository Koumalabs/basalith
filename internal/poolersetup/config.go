// Package poolersetup installs PgBouncer on the server: configuration over
// TLS, image built from deploy/pgbouncer, container.
package poolersetup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"github.com/basalith/basalith/deploy"
)

const (
	// Container is the name of the PgBouncer container.
	Container = "basalith-pgbouncer"

	// ConfDir is mounted read-only on /etc/pgbouncer.
	ConfDir = "/etc/basalith/pgbouncer"
	// AliasDir belongs to the engine, which replaces projects.ini by renaming.
	AliasDir     = ConfDir + "/aliases"
	IniPath      = ConfDir + "/pgbouncer.ini"
	HBAPath      = ConfDir + "/hba.conf"
	UserlistPath = ConfDir + "/userlist.txt"
	ProjectsPath = AliasDir + "/projects.ini"

	// TLSDir is mounted at the same path, read-only. The certificate and the
	// key are written there by acme.Install.
	TLSDir   = "/etc/basalith/tls"
	CertFile = TLSDir + "/fullchain.pem"
	KeyFile  = TLSDir + "/privkey.pem"

	// System users and groups (created by the installer).
	// Group is the PgBouncer system group. Files are assigned to it
	// by its name: Ensure must receive the gid of this same group.
	Group      = "basalith-pgbouncer"
	engineUser = "basalith"

	// Paths seen from inside the container.
	iniInContainer = "/etc/pgbouncer/pgbouncer.ini"

	authRole  = "pgbouncer_auth"
	adminRole = "pgbouncer_admin"
)

// Config gathers the PgBouncer settings.
type Config struct {
	Port int
	// BackendPort is the Postgres port, reached on 127.0.0.1.
	BackendPort     int
	CertFile        string
	KeyFile         string
	MaxClientConn   int
	DefaultPoolSize int
	ReservePoolSize int
	// Mode: pool_mode of PgBouncer, transaction or session.
	Mode string
}

// DefaultConfig returns the production values for the given port, with
// Postgres on its default port.
func DefaultConfig(port int) Config {
	return Config{
		Port: port, BackendPort: 5432, CertFile: CertFile, KeyFile: KeyFile,
		MaxClientConn: 1000, DefaultPoolSize: 10, ReservePoolSize: 5, Mode: "transaction",
	}
}

// Modes: the accepted pool modes, single source (poolsettings.Modes
// takes it over).
var Modes = []string{"transaction", "session"}

func (c Config) validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("invalid pooler port %d", c.Port)
	}
	if c.BackendPort < 1 || c.BackendPort > 65535 {
		return fmt.Errorf("invalid Postgres port %d", c.BackendPort)
	}
	if c.MaxClientConn < 1 || c.DefaultPoolSize < 1 || c.ReservePoolSize < 0 {
		return errors.New("invalid pool settings")
	}
	if !slices.Contains(Modes, c.Mode) {
		return errors.New("invalid pool mode")
	}
	for _, p := range []string{c.CertFile, c.KeyFile} {
		if p == "" || strings.ContainsAny(p, "\r\n\x00") {
			return errors.New("invalid TLS certificate or key path")
		}
	}
	return nil
}

// Ini returns pgbouncer.ini.
func (c Config) Ini() []byte {
	var b strings.Builder
	line := func(k, v string) { b.WriteString(k + " = " + v + "\n") }
	b.WriteString("[databases]\n")
	b.WriteString("%include /etc/pgbouncer/aliases/projects.ini\n")
	b.WriteString("* = host=127.0.0.1 port=" + strconv.Itoa(c.BackendPort) + "\n\n")
	b.WriteString("[pgbouncer]\n")
	line("listen_addr", "*")
	line("listen_port", strconv.Itoa(c.Port))
	line("auth_type", "hba")
	line("auth_hba_file", "/etc/pgbouncer/hba.conf")
	line("auth_file", "/etc/pgbouncer/userlist.txt")
	line("auth_user", authRole)
	line("auth_dbname", "postgres")
	line("auth_query", "SELECT usename, passwd FROM pgbouncer.get_auth($1)")
	line("pool_mode", c.Mode)
	line("max_prepared_statements", "200")
	line("admin_users", adminRole)
	line("client_tls_sslmode", "allow")
	line("client_tls_cert_file", c.CertFile)
	line("client_tls_key_file", c.KeyFile)
	line("client_tls_protocols", "tlsv1.2,tlsv1.3")
	line("max_client_conn", strconv.Itoa(c.MaxClientConn))
	line("default_pool_size", strconv.Itoa(c.DefaultPoolSize))
	line("reserve_pool_size", strconv.Itoa(c.ReservePoolSize))
	line("server_idle_timeout", "60")
	return []byte(b.String())
}

// HBA returns hba.conf: the administration console is reachable only
// from 127.0.0.1; any other remote connection must use TLS, and the
// internal roles (pgbouncer_auth, pgbouncer_admin, basalith_explorer) never
// connect remotely, even over TLS. basalith_explorer is the global
// role of a previous version, which the bootstrap deletes. The roles of the
// per-project explorer (basalith_x_<project>) are only ruled out by
// pgbouncer.get_auth (prefix basalith_): the hba.conf of PgBouncer 1.24 does not
// know regular expressions (measured: "/^basalith_" is a
// literal name there).
func HBA() []byte {
	return []byte(`host    pgbouncer  pgbouncer_admin  127.0.0.1/32  scram-sha-256
host    pgbouncer  all              0.0.0.0/0     reject
host    pgbouncer  all              ::/0          reject
hostssl all        pgbouncer_auth   0.0.0.0/0     reject
hostssl all        pgbouncer_auth   ::/0          reject
hostssl all        pgbouncer_admin  0.0.0.0/0     reject
hostssl all        pgbouncer_admin  ::/0          reject
hostssl all        basalith_explorer 0.0.0.0/0    reject
hostssl all        basalith_explorer ::/0         reject
hostssl all        all              0.0.0.0/0     scram-sha-256
hostssl all        all              ::/0          scram-sha-256
`)
}

// Userlist returns userlist.txt, in the format of deploy/pgbouncer/entrypoint.sh.
// Passwords are written in clear: auth_user needs it to
// connect to Postgres. A password that is empty or contains `"`, a carriage
// return, a line feed or a null byte is refused; the error does not quote it.
func Userlist(authPassword, adminPassword string) ([]byte, error) {
	for name, pw := range map[string]string{authRole: authPassword, adminRole: adminPassword} {
		if pw == "" || strings.ContainsAny(pw, "\"\r\n\x00") {
			return nil, fmt.Errorf("password of %s is empty or contains a forbidden character (quote, line break or null byte)", name)
		}
	}
	return []byte(`"` + authRole + `" "` + authPassword + `"` + "\n" +
		`"` + adminRole + `" "` + adminPassword + `"` + "\n"), nil
}

// ImageTag returns the tag of the image built on the server: a digest of the
// files of deploy/pgbouncer, so that a Basalith version that does not change
// them keeps the running container (no refused connection at the update).
func ImageTag() string { return ImageRepo + ":" + imageDigest }

var imageDigest = contentDigest()

// contentDigest hashes each embedded file (path, length, bytes) in the order
// of fs.WalkDir: stable, and different as soon as one file changes.
func contentDigest() string {
	h := sha256.New()
	err := fs.WalkDir(deploy.PgBouncer, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(deploy.PgBouncer, p)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", p, len(b))
		h.Write(b)
		return nil
	})
	if err != nil {
		panic("embedded deploy/pgbouncer is unreadable: " + err.Error())
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// ImageRepo is the name (without tag) of the PgBouncer image built on the server.
const ImageRepo = "basalith/pgbouncer"

// stopTimeout: how many seconds a stop waits for the transactions in progress
// (STOPSIGNAL in the Dockerfile). Short, because PgBouncer waits as long for a
// connection left open through DIRECT_URL, even idle, and every application is
// cut meanwhile.
const stopTimeout = "3"

// RunArgs returns the "docker run" arguments of the container. The network is
// the host's and no port is published: only the host firewall
// counts. The aliases/ folder is in confDir.
func RunArgs(tag string, uid, gid int, confDir, tlsDir string) []string {
	return []string{
		"run", "-d", "--name", Container, "--restart", "unless-stopped",
		"--network", "host",
		"--log-driver", "journald",
		"--ulimit", "nofile=4096:4096",
		"--stop-timeout", stopTimeout,
		"--user", strconv.Itoa(uid) + ":" + strconv.Itoa(gid),
		"--entrypoint", "pgbouncer",
		"-v", confDir + ":/etc/pgbouncer:ro",
		"-v", tlsDir + ":" + TLSDir + ":ro",
		tag, iniInContainer,
	}
}
