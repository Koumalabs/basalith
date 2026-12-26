package cachesetup

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/poolersetup"
)

// Names and paths of the cache, on the server and in the container (the
// folders are mounted at the same path).
const (
	// Container is the name of the Valkey container.
	Container = "basalith-valkey"
	// ConfDir holds valkey.conf, 0755 root, mounted read-only.
	ConfDir  = "/etc/basalith/valkey"
	ConfPath = ConfDir + "/valkey.conf"
	// ACLDir holds the ACL file, 0700 basalith-valkey, mounted read-write as a
	// folder: Valkey saves the file by writing a temporary file next to it,
	// then renaming it.
	ACLDir  = "/var/lib/basalith/valkey-acl"
	ACLFile = ACLDir + "/users.acl"
	// SocketDir holds the Unix socket, 0750 basalith-valkey:basalith (tmpfiles).
	SocketDir = "/run/basalith/valkey"
	// TLSDir is the pooler's: the same certificate serves both ports.
	TLSDir   = poolersetup.TLSDir
	CertFile = poolersetup.CertFile
	KeyFile  = poolersetup.KeyFile

	// User is the system account the container runs as; its group is the one
	// of the console (basalith), so that the socket, created with the group of
	// the process, is reachable by the console.
	User = "basalith-valkey"
	// busyReplyThreshold (ms): after that long in a script, Valkey answers BUSY
	// to the other clients instead of freezing every database in silence.
	busyReplyThreshold = 1000
)

// Config is what valkey.conf depends on.
type Config struct {
	// Port is the TLS port (BASALITH_CACHE_PORT).
	Port int
	// MaxMemory in bytes (BASALITH_CACHE_MAXMEMORY).
	MaxMemory int64
	// MaxClients (BASALITH_CACHE_MAXCLIENTS).
	MaxClients int
	// CertFile and KeyFile: the certificate chain and key, readable in the
	// container through the group of the key.
	CertFile, KeyFile string
}

// safePath: a path that cannot add a directive to valkey.conf.
var safePath = regexp.MustCompile(`^/[A-Za-z0-9._/+-]+$`)

// Validate refuses a Config that would write an invalid valkey.conf.
func (c Config) Validate() error {
	switch {
	case c.Port < 1 || c.Port > 65535:
		return fmt.Errorf("the cache port must be between 1 and 65535 (got %d)", c.Port)
	case c.MaxMemory < 1:
		return errors.New("the cache maxmemory must be positive")
	case c.MaxClients < 1:
		return errors.New("the cache maxclients must be positive")
	}
	for _, p := range []string{c.CertFile, c.KeyFile} {
		if !safePath.MatchString(p) {
			return fmt.Errorf("the TLS path %q must be an absolute path without spaces or special characters", p)
		}
	}
	return nil
}

// Conf returns valkey.conf. TLS only (port 0), the one database, no
// persistence (except the copy of KeysFile), an LRU cache bounded by maxmemory. No user line: users live in
// the ACL file, and Valkey refuses both together.
func (c Config) Conf() []byte {
	var b strings.Builder
	for _, l := range []string{
		"port 0",
		"tls-port " + strconv.Itoa(c.Port),
		"bind * -::*",
		"tls-cert-file " + c.CertFile,
		"tls-key-file " + c.KeyFile,
		"tls-auth-clients no",
		`tls-protocols "TLSv1.2 TLSv1.3"`,
		"unixsocket " + Socket,
		"unixsocketperm 770",
		"aclfile " + ACLFile,
		"databases 1",
		`save ""`,
		// Read at the start only, and only there while Basalith replaces or
		// restarts Valkey (KeysFile).
		"dir " + ACLDir,
		"dbfilename " + keysName,
		"appendonly no",
		"maxmemory " + strconv.FormatInt(c.MaxMemory, 10),
		"maxmemory-policy allkeys-lru",
		"maxclients " + strconv.Itoa(c.MaxClients),
		"busy-reply-threshold " + strconv.Itoa(busyReplyThreshold),
		"protected-mode yes",
	} {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// InitialACL returns the first ACL file: the default user off and
// basalith-admin, whose password is only there hashed.
func InitialACL(adminPassword string) []byte {
	admin := cache.AdminRule(cache.HashPassword(adminPassword))[1:] // without "reset"
	return []byte("user default off\nuser " + cache.AdminUser + " " + strings.Join(admin, " ") + "\n")
}
