// Package config reads the Basalith configuration.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/modules"
)

// Config is the configuration: the file written at install, then the
// environment variables, which win key by key.
type Config struct {
	Settings // basalith.conf settings (ports, modules, certificate...)

	AdminDSN              string
	AuthPassword          string
	ExplorerPassword      string // basalith_x_<project> roles, set by the bootstrap
	PoolerAdminDSN        string
	PgBouncerProjectsFile string
	SSLMode               string
	ICULocale             string
	BackendHost           string
	BackendPort           int
	ConsoleListen         []string
	ConsoleHosts          []string
	VercelRegion          string

	PostgresPassword    string
	PoolerAdminPassword string
	BackupDir           string
	// ValkeyAdminPassword: password of the basalith-admin user of the cache,
	// generated once at install, whether or not the cache module is on.
	// ValkeySocket: the Unix socket of Valkey.
	ValkeyAdminPassword string
	ValkeySocket        string
	BackupRetentionDays int
	S3                  S3Config
}

// CertMode returns the mode of the certificate served by the pooler: "none" with
// sslmode=disable, "selfsigned" with the certificate module and an IP address
// as host (no domain), "letsencrypt" with the certificate module, otherwise
// "provided" (set by the administrator).
func (c Config) CertMode() string {
	switch {
	case c.SSLMode == "disable":
		return "none"
	case c.Modules.On(modules.Certificate) && net.ParseIP(strings.Trim(c.PublicHost, "[]")) != nil:
		return "selfsigned"
	case c.Modules.On(modules.Certificate):
		return "letsencrypt"
	}
	return "provided"
}

// S3Config: S3-compatible storage for the backups. Empty if not configured.
type S3Config struct {
	Endpoint  string
	Bucket    string
	AccessKey string
	SecretKey string
	Region    string
	Prefix    string
}

// Enabled says whether sending to S3 is configured.
func (s S3Config) Enabled() bool { return s.Endpoint != "" }

// VercelRegions: Vercel region code → city.
var VercelRegions = map[string]string{
	"arn1": "Stockholm", "bom1": "Mumbai", "cdg1": "Paris", "cle1": "Cleveland",
	"cpt1": "Cape Town", "dub1": "Dublin", "dxb1": "Dubai", "fra1": "Frankfurt",
	"gru1": "São Paulo", "hkg1": "Hong Kong", "hnd1": "Tokyo", "iad1": "Washington",
	"icn1": "Seoul", "kix1": "Osaka", "lhr1": "London", "pdx1": "Portland",
	"sfo1": "San Francisco", "sin1": "Singapore", "syd1": "Sydney", "yul1": "Montreal",
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var sslModes = map[string]bool{"disable": true, "require": true, "verify-ca": true, "verify-full": true}

// RequireExplorer requires BASALITH_EXPLORER_PASSWORD, which the bootstrap
// of the explorer roles (any command that opens the engine) and the
// console use. The key is missing after a binary update without running
// install, which generates it.
func (c Config) RequireExplorer() error {
	if c.ExplorerPassword == "" {
		return errors.New("invalid configuration: BASALITH_EXPLORER_PASSWORD is missing, while the console explorer needs it; run sudo basalith install again, which generates it without touching the rest")
	}
	return nil
}

// FromEnv reads the BASALITH_* variables without a file. Error messages
// never contain a secret value.
func FromEnv() (Config, error) { return Load("") }

// Load reads the file path if it exists (empty path: no file), then the
// non-empty environment variables win key by key. Error messages
// never contain a secret value.
func Load(path string) (Config, error) {
	var c Config
	var missing, problems []string

	var file map[string]string
	if path != "" {
		f, err := os.Open(path)
		switch {
		case err == nil:
			defer f.Close()
			if file, err = ParseFile(f); err != nil {
				return Config{}, fmt.Errorf("%s: %w", path, err)
			}
		case errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, fs.ErrPermission):
			return Config{}, fmt.Errorf("reading %s denied: run the command with sudo, or add your user to the basalith group.", path)
		default:
			return Config{}, fmt.Errorf("reading %s failed: %w", path, err)
		}
	}
	// Environment variables, then the file.
	get := func(key string) string {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
		// No TrimSpace: ParseFile already trimmed the unquoted values,
		// and a quoted value keeps its intended spaces.
		return file[key]
	}

	req := func(key string) string {
		v := get(key)
		if v == "" {
			missing = append(missing, key)
		}
		return v
	}
	opt := func(key, def string) string {
		if v := get(key); v != "" {
			return v
		}
		return def
	}
	port := func(key string, def int) int {
		v := get(key)
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			problems = append(problems, key+" must be an integer between 1 and 65535")
			return def
		}
		return n
	}

	c.AdminDSN = req("BASALITH_ADMIN_DSN")
	c.AuthPassword = req("BASALITH_AUTH_PASSWORD")
	// Optional here: only the commands that open the engine (bootstrap
	// of the explorer roles) and the console require it (RequireExplorer).
	c.ExplorerPassword = get("BASALITH_EXPLORER_PASSWORD")
	c.PoolerAdminDSN = req("BASALITH_POOLER_ADMIN_DSN")
	req(KeyPublicHost)
	c.PgBouncerProjectsFile = opt("BASALITH_PGBOUNCER_PROJECTS_FILE", "/etc/basalith/pgbouncer/aliases/projects.ini")
	vals := map[string]string{}
	for _, k := range []string{KeyPublicHost, KeyACMEEmail, KeyAdminEmail, KeyTailscale, KeyPostgresPort, KeyPoolerPort,
		KeyConsolePort, KeyTLSCertFile, KeyTLSKeyFile, KeyExtraPorts, KeyUpdatesTime, KeyUpdatesNetwork,
		KeyUpdatesReboot,
		KeyCachePort, KeyCacheMaxMemory, KeyCacheMaxClients, KeyPostgresMemory} {
		vals[k] = get(k)
	}
	for _, k := range PoolKeys() {
		vals[k] = get(k)
	}
	for _, n := range modules.All() {
		vals[n.Key()] = get(n.Key())
	}
	// An unknown BASALITH_MODULE_* key, in the file or the environment,
	// must be refused rather than ignored.
	for k := range file {
		if strings.HasPrefix(k, moduleKeyPrefix) {
			vals[k] = get(k)
		}
	}
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, moduleKeyPrefix) {
			vals[k] = get(k)
		}
	}
	settings, err := ParseSettings(vals)
	if err != nil {
		problems = append(problems, err.Error())
	}
	c.Settings = settings
	c.SSLMode = opt("BASALITH_SSLMODE", "verify-full")
	if !sslModes[c.SSLMode] {
		problems = append(problems, "BASALITH_SSLMODE must be disable, require, verify-ca or verify-full")
	}
	c.ICULocale = opt("BASALITH_ICU_LOCALE", "en-US")
	c.BackendHost = opt("BASALITH_BACKEND_HOST", "postgres")
	// Missing derived values follow the settings; an unreadable
	// port (already reported) leaves that of DefaultSettings.
	derived := c.Settings.WithDefaultPorts()
	c.BackendPort = port("BASALITH_BACKEND_PORT", derived.PostgresPort)
	c.ConsoleListen = splitList(opt("BASALITH_CONSOLE_LISTEN", "127.0.0.1:"+strconv.Itoa(derived.ConsolePort)))
	if len(c.ConsoleListen) == 0 {
		problems = append(problems, "BASALITH_CONSOLE_LISTEN must contain at least one address")
	}
	c.ConsoleHosts = splitList(get("BASALITH_CONSOLE_HOSTS"))
	c.VercelRegion = get("BASALITH_VERCEL_REGION")
	if _, ok := VercelRegions[c.VercelRegion]; c.VercelRegion != "" && !ok {
		problems = append(problems, "BASALITH_VERCEL_REGION must be a known Vercel region (for example cdg1)")
	}

	c.PostgresPassword = get("BASALITH_POSTGRES_PASSWORD")
	c.PoolerAdminPassword = get("BASALITH_POOLER_ADMIN_PASSWORD")
	c.ValkeyAdminPassword = get("BASALITH_VALKEY_ADMIN_PASSWORD")
	c.ValkeySocket = opt("BASALITH_VALKEY_SOCKET", "/run/basalith/valkey/valkey.sock")
	c.BackupDir = opt("BASALITH_BACKUP_DIR", "/var/lib/basalith/backups")
	c.BackupRetentionDays = 14
	if v := get("BASALITH_BACKUP_RETENTION_DAYS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			problems = append(problems, "BASALITH_BACKUP_RETENTION_DAYS must be an integer of at least 1")
		} else {
			c.BackupRetentionDays = n
		}
	}
	c.S3 = S3Config{
		Endpoint:  get("BASALITH_S3_ENDPOINT"),
		Bucket:    get("BASALITH_S3_BUCKET"),
		AccessKey: get("BASALITH_S3_ACCESS_KEY"),
		SecretKey: get("BASALITH_S3_SECRET_KEY"),
		Region:    get("BASALITH_S3_REGION"),
		Prefix:    get("BASALITH_S3_PREFIX"),
	}
	if c.S3 != (S3Config{}) {
		var absent []string
		for _, k := range []struct{ key, v string }{
			{"BASALITH_S3_ENDPOINT", c.S3.Endpoint}, {"BASALITH_S3_BUCKET", c.S3.Bucket},
			{"BASALITH_S3_ACCESS_KEY", c.S3.AccessKey}, {"BASALITH_S3_SECRET_KEY", c.S3.SecretKey},
		} {
			if k.v == "" {
				absent = append(absent, k.key)
			}
		}
		if len(absent) > 0 {
			problems = append(problems, "incomplete S3 configuration, missing: "+strings.Join(absent, ", "))
		}
	}

	var msgs []string
	if len(missing) > 0 {
		msgs = append(msgs, "required variables missing: "+strings.Join(missing, ", "))
	}
	msgs = append(msgs, problems...)
	if len(msgs) > 0 {
		return Config{}, errors.New("invalid configuration: " + strings.Join(msgs, "; "))
	}
	return c, nil
}
