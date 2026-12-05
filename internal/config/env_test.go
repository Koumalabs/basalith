package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolsettings"
)

var required = []string{
	"BASALITH_ADMIN_DSN", "BASALITH_AUTH_PASSWORD",
	"BASALITH_POOLER_ADMIN_DSN", "BASALITH_PUBLIC_HOST",
}

func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range append([]string{
		"BASALITH_PGBOUNCER_PROJECTS_FILE", "BASALITH_POOLER_PORT", "BASALITH_SSLMODE",
		"BASALITH_ICU_LOCALE", "BASALITH_CONSOLE_LISTEN", "BASALITH_CONSOLE_HOSTS", "BASALITH_VERCEL_REGION", "BASALITH_BACKEND_HOST", "BASALITH_BACKEND_PORT",
		"BASALITH_POSTGRES_PASSWORD", "BASALITH_POOLER_ADMIN_PASSWORD", "BASALITH_BACKUP_DIR", "BASALITH_BACKUP_RETENTION_DAYS",
		"BASALITH_S3_ENDPOINT", "BASALITH_S3_BUCKET", "BASALITH_S3_ACCESS_KEY", "BASALITH_S3_SECRET_KEY", "BASALITH_S3_REGION", "BASALITH_S3_PREFIX",
		"BASALITH_EXPLORER_PASSWORD", "BASALITH_POSTGRES_PORT", "BASALITH_CONSOLE_PORT", "BASALITH_TLS_CERT_FILE", "BASALITH_TLS_KEY_FILE", "BASALITH_FIREWALL_EXTRA_PORTS",
		"BASALITH_ACME_EMAIL", "BASALITH_ADMIN_EMAIL", "BASALITH_CONSOLE_TAILSCALE", "BASALITH_MODULE_CERTIFICATE", "BASALITH_MODULE_FIREWALL", "BASALITH_MODULE_PROTECTION", "BASALITH_MODULE_BACKUPS", "BASALITH_MODULE_CONSOLE", "BASALITH_MODULE_ALERTS",
		"BASALITH_MODULE_UPDATES", "BASALITH_UPDATES_TIME", "BASALITH_UPDATES_NETWORK",
		"BASALITH_POOL_SIZE", "BASALITH_POOL_RESERVE", "BASALITH_POOL_MODE", "BASALITH_POOL_CLIENTS", "BASALITH_PG_MAX_CONNECTIONS",
	}, required...) {
		t.Setenv(k, "")
	}
}

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("BASALITH_ADMIN_DSN", "postgres://admin:s3cret-admin@db/postgres")
	t.Setenv("BASALITH_AUTH_PASSWORD", "s3cret-auth")
	t.Setenv("BASALITH_EXPLORER_PASSWORD", "s3cret-explorer")
	t.Setenv("BASALITH_POOLER_ADMIN_DSN", "postgres://pb:s3cret-pb@pooler/pgbouncer")
	t.Setenv("BASALITH_PUBLIC_HOST", "db.example.com")
}

func TestFromEnv_Defaults(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	c, err := FromEnv()
	require.NoError(t, err)
	assert.Equal(t, "/etc/basalith/pgbouncer/aliases/projects.ini", c.PgBouncerProjectsFile)
	assert.Equal(t, 6432, c.PoolerPort)
	assert.Equal(t, "verify-full", c.SSLMode)
	assert.Equal(t, "en-US", c.ICULocale)
	assert.Equal(t, "postgres", c.BackendHost)
	assert.Equal(t, 5432, c.BackendPort)
	assert.Equal(t, "db.example.com", c.PublicHost)
	assert.Equal(t, "s3cret-explorer", c.ExplorerPassword)
}

// The explorer key is optional at load: backup run and cert
// renew do without it. RequireExplorer requires it, with the steps to follow.
func TestFromEnv_ExplorerPasswordOptional(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	t.Setenv("BASALITH_EXPLORER_PASSWORD", "")
	c, err := FromEnv()
	require.NoError(t, err)
	assert.Empty(t, c.ExplorerPassword)
	err = c.RequireExplorer()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_EXPLORER_PASSWORD")
	assert.Contains(t, err.Error(), "basalith install")

	t.Setenv("BASALITH_EXPLORER_PASSWORD", "s3cret-explorer")
	c, err = FromEnv()
	require.NoError(t, err)
	require.NoError(t, c.RequireExplorer())
}

func TestFromEnv_MissingNamesAll(t *testing.T) {
	clearEnv(t)
	_, err := FromEnv()
	require.Error(t, err)
	for _, k := range required {
		assert.Contains(t, err.Error(), k)
	}
}

func TestFromEnv_Overrides(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	t.Setenv("BASALITH_POOLER_PORT", "7000")
	t.Setenv("BASALITH_SSLMODE", "require")
	c, err := FromEnv()
	require.NoError(t, err)
	assert.Equal(t, 7000, c.PoolerPort)
	assert.Equal(t, "require", c.SSLMode)
}

func TestFromEnv_Invalid(t *testing.T) {
	for _, tc := range []struct{ k, v string }{
		{"BASALITH_SSLMODE", "nope"},
		{"BASALITH_POOLER_PORT", "0"},
		{"BASALITH_POOLER_PORT", "65536"},
		{"BASALITH_BACKEND_PORT", "abc"},
	} {
		t.Run(tc.k+"="+tc.v, func(t *testing.T) {
			clearEnv(t)
			setRequired(t)
			t.Setenv(tc.k, tc.v)
			_, err := FromEnv()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.k)
		})
	}
}

func TestFromEnv_NoSecretsInErrors(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	t.Setenv("BASALITH_SSLMODE", "nope")
	t.Setenv("BASALITH_POOLER_PORT", "x")
	_, err := FromEnv()
	require.Error(t, err)
	for _, s := range []string{"s3cret-admin", "s3cret-auth", "s3cret-explorer", "s3cret-pb"} {
		assert.NotContains(t, err.Error(), s)
	}
}

func TestFromEnv_Console(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	c, err := FromEnv()
	require.NoError(t, err)
	assert.Equal(t, []string{"127.0.0.1:7400"}, c.ConsoleListen)
	assert.Empty(t, c.ConsoleHosts)
	assert.Empty(t, c.VercelRegion)

	t.Setenv("BASALITH_CONSOLE_LISTEN", "127.0.0.1:7400, 100.64.0.10:7400")
	t.Setenv("BASALITH_CONSOLE_HOSTS", "console.tail.ts.net")
	t.Setenv("BASALITH_VERCEL_REGION", "cdg1")
	c, err = FromEnv()
	require.NoError(t, err)
	assert.Equal(t, []string{"127.0.0.1:7400", "100.64.0.10:7400"}, c.ConsoleListen)
	assert.Equal(t, []string{"console.tail.ts.net"}, c.ConsoleHosts)
	assert.Equal(t, "cdg1", c.VercelRegion)

	t.Setenv("BASALITH_VERCEL_REGION", "mars1")
	_, err = FromEnv()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_VERCEL_REGION")
	assert.Len(t, VercelRegions, 20)
}

func TestLoad_DefaultsFromSettings(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "basalith.conf")
	require.NoError(t, os.WriteFile(p, []byte(
		"BASALITH_ADMIN_DSN=\"postgres://admin:s3cret-admin@db/postgres\"\n"+
			"BASALITH_AUTH_PASSWORD=\"s3cret-auth\"\n"+
			"BASALITH_POOLER_ADMIN_DSN=\"postgres://pb:s3cret-pb@pooler/pgbouncer\"\n"+
			"BASALITH_PUBLIC_HOST=\"db.exemple.com\"\n"), 0o600))
	c, err := Load(p)
	require.NoError(t, err)
	d := DefaultSettings()
	assert.Equal(t, 5432, d.PostgresPort)
	assert.Equal(t, d.PostgresPort, c.BackendPort)
	assert.Equal(t, []string{"127.0.0.1:7400"}, c.ConsoleListen)

	// The defaults follow the file settings.
	require.NoError(t, os.WriteFile(p, []byte(
		"BASALITH_ADMIN_DSN=\"postgres://admin:s3cret-admin@db/postgres\"\n"+
			"BASALITH_AUTH_PASSWORD=\"s3cret-auth\"\n"+
			"BASALITH_POOLER_ADMIN_DSN=\"postgres://pb:s3cret-pb@pooler/pgbouncer\"\n"+
			"BASALITH_PUBLIC_HOST=\"db.exemple.com\"\n"+
			"BASALITH_POSTGRES_PORT=\"5433\"\nBASALITH_CONSOLE_PORT=\"7500\"\n"), 0o600))
	c, err = Load(p)
	require.NoError(t, err)
	assert.Equal(t, 5433, c.BackendPort)
	assert.Equal(t, []string{"127.0.0.1:7500"}, c.ConsoleListen)
}

// The certificate mode, as the console and the inventory display it.
func TestConfig_CertMode(t *testing.T) {
	c := Config{SSLMode: "verify-full"}
	c.Modules = modules.Set{modules.Certificate: true}
	assert.Equal(t, "letsencrypt", c.CertMode())
	c.Modules = modules.Set{modules.Certificate: false}
	assert.Equal(t, "provided", c.CertMode())
	c.SSLMode = "disable"
	assert.Equal(t, "none", c.CertMode())
}

func TestCertMode_SelfSigned(t *testing.T) {
	c := Config{SSLMode: "require"}
	c.PublicHost = "203.0.113.5"
	c.Modules = modules.Set{modules.Certificate: true}
	assert.Equal(t, "selfsigned", c.CertMode())
	c.PublicHost = "2001:db8::10"
	assert.Equal(t, "selfsigned", c.CertMode())
	c.PublicHost = "vps-prod.exemple.fr"
	c.SSLMode = "verify-full"
	assert.Equal(t, "letsencrypt", c.CertMode())
	c.PublicHost = "203.0.113.5"
	c.Modules = modules.Set{modules.Certificate: false}
	assert.Equal(t, "provided", c.CertMode(), "IP with the module off: provided certificate")
}

func TestLoad_UpdatesSettings(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "basalith.conf")
	conf := "BASALITH_ADMIN_DSN=postgres://a@db/postgres\nBASALITH_AUTH_PASSWORD=x\nBASALITH_POOLER_ADMIN_DSN=postgres://p@db/pgbouncer\nBASALITH_PUBLIC_HOST=db.exemple.com\n" +
		"BASALITH_MODULE_UPDATES=off\nBASALITH_UPDATES_TIME=05:30\nBASALITH_UPDATES_NETWORK=off\n"
	require.NoError(t, os.WriteFile(p, []byte(conf), 0o600))
	c, err := Load(p)
	require.NoError(t, err)
	assert.False(t, c.Modules.On(modules.Updates))
	assert.Equal(t, "05:30", c.UpdatesHour)
	assert.False(t, c.UpdatesNetwork)
}

func TestLoad_PoolKeys(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "basalith.conf")
	conf := "BASALITH_ADMIN_DSN=postgres://a@db/postgres\nBASALITH_AUTH_PASSWORD=x\nBASALITH_POOLER_ADMIN_DSN=postgres://p@db/pgbouncer\nBASALITH_PUBLIC_HOST=db.exemple.com\n" +
		"BASALITH_POOL_SIZE=20\nBASALITH_POOL_RESERVE=3\nBASALITH_POOL_MODE=session\nBASALITH_POOL_CLIENTS=400\nBASALITH_PG_MAX_CONNECTIONS=200\n"
	require.NoError(t, os.WriteFile(p, []byte(conf), 0o600))
	c, err := Load(p)
	require.NoError(t, err)
	assert.Equal(t, poolsettings.Values{PoolSize: 20, Reserve: 3, Mode: "session", MaxClients: 400, MaxConnections: 200}, c.Pool)

	// The environment variable wins, key by key.
	t.Setenv("BASALITH_POOL_SIZE", "30")
	c, err = Load(p)
	require.NoError(t, err)
	assert.Equal(t, 30, c.Pool.PoolSize)
	assert.Equal(t, 200, c.Pool.MaxConnections)

	// Without a key: the defaults.
	clearEnv(t)
	setRequired(t)
	c, err = FromEnv()
	require.NoError(t, err)
	assert.Equal(t, poolsettings.Defaults(), c.Pool)

	// Out of bounds: refused, the key and the value are named.
	t.Setenv("BASALITH_PG_MAX_CONNECTIONS", "5000")
	_, err = FromEnv()
	require.ErrorContains(t, err, "BASALITH_PG_MAX_CONNECTIONS is \"5000\": it must be an integer between 20 and 1000")
}

// A basalith.conf with the old French keys: they are not read any more.
// A French setting key is ignored (the default value applies), a French
// module key is refused like any unknown module.
func TestLoad_FrenchFileKeysIgnored(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "basalith.conf")
	base := "BASALITH_ADMIN_DSN=postgres://a@db/postgres\nBASALITH_AUTH_PASSWORD=x\nBASALITH_POOLER_ADMIN_DSN=postgres://p@db/pgbouncer\nBASALITH_PUBLIC_HOST=db.exemple.com\n"
	require.NoError(t, os.WriteFile(p, []byte(base+"BASALITH_POOL_TAILLE=12\nBASALITH_MAJ_HEURE=05:00\nBASALITH_MAJ_RESEAU=off\n"), 0o600))
	c, err := Load(p)
	require.NoError(t, err)
	def := DefaultSettings()
	assert.Equal(t, def.Pool.PoolSize, c.Pool.PoolSize)
	assert.Equal(t, def.UpdatesHour, c.UpdatesHour)
	assert.Equal(t, def.UpdatesNetwork, c.UpdatesNetwork)

	require.NoError(t, os.WriteFile(p, []byte(base+"BASALITH_MODULE_SAUVEGARDES=off\n"), 0o600))
	_, err = Load(p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_MODULE_SAUVEGARDES")
}

// Environment variables with the old French names are not read any more: a
// French setting name is ignored, a French module name is refused like any
// unknown module.
func TestLoad_FrenchEnvKeysIgnored(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	t.Setenv("BASALITH_POOL_TAILLE", "30")
	t.Setenv("BASALITH_MAJ_HEURE", "05:30")
	c, err := FromEnv()
	require.NoError(t, err)
	def := DefaultSettings()
	assert.Equal(t, def.Pool.PoolSize, c.Pool.PoolSize)
	assert.Equal(t, def.UpdatesHour, c.UpdatesHour)

	t.Setenv("BASALITH_MODULE_PARE_FEU", "off")
	_, err = FromEnv()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_MODULE_PARE_FEU")
}
