package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSettings_Defaults(t *testing.T) {
	s, err := ParseSettings(map[string]string{})
	require.NoError(t, err)
	assert.Equal(t, 5432, s.PostgresPort)
	assert.Equal(t, 6432, s.PoolerPort)
	assert.Equal(t, 7400, s.ConsolePort)
	assert.Equal(t, modules.Defaults(), s.Modules)
	assert.Equal(t, DefaultSettings(), s)
}

func TestParseSettings_RoundTrip(t *testing.T) {
	s := DefaultSettings()
	s.PublicHost = "db.exemple.com"
	s.ACMEEmail = "toi@exemple.com"
	s.AdminEmail = "toi@exemple.com"
	s.Tailscale = true
	s.PoolerPort = 7000
	s.Modules[modules.Backups] = false
	s.Modules[modules.Alerts] = true
	vals := map[string]string{}
	s.Put(vals)
	got, err := ParseSettings(vals)
	require.NoError(t, err)
	assert.Equal(t, s, got)

	vals[KeyExtraPorts] = "8080,443,443"
	got, err = ParseSettings(vals)
	require.NoError(t, err)
	assert.Equal(t, []int{443, 8080}, got.ExtraPorts)
	out := map[string]string{}
	got.Put(out)
	assert.Equal(t, "443,8080", out[KeyExtraPorts])
}

func TestParseSettings_UnknownModule(t *testing.T) {
	_, err := ParseSettings(map[string]string{"BASALITH_MODULE_X": "on"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown module: BASALITH_MODULE_X (modules: certificate, firewall, protection, backups, cache, console, alerts, updates)")
}

func TestParseSettings_BadModuleValue(t *testing.T) {
	_, err := ParseSettings(map[string]string{"BASALITH_MODULE_CERTIFICATE": "maybe"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_MODULE_CERTIFICATE must be on or off")
	assert.NotContains(t, err.Error(), "maybe")
}

func TestParseSettings_SamePort(t *testing.T) {
	_, err := ParseSettings(map[string]string{KeyConsolePort: "6432"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_CONSOLE_PORT and BASALITH_POOLER_PORT are both 6432: each component needs its own port")
}

func TestParseSettings_Port80WithCertificate(t *testing.T) {
	_, err := ParseSettings(map[string]string{KeyConsolePort: "80"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_CONSOLE_PORT is 80, which the certificate module uses for Let's Encrypt: choose another port or disable the certificate module")

	_, err = ParseSettings(map[string]string{
		KeyConsolePort:            "80",
		modules.Certificate.Key(): "off",
		KeyTLSCertFile:            "/etc/ssl/c.pem",
		KeyTLSKeyFile:             "/etc/ssl/k.pem",
	})
	require.NoError(t, err)
}

func TestParseSettings_PoolerOn443(t *testing.T) {
	_, err := ParseSettings(map[string]string{KeyPoolerPort: "443"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_POOLER_PORT is 443, reserved: choose another port")
}

func TestParseSettings_PortOutOfRange(t *testing.T) {
	_, err := ParseSettings(map[string]string{KeyConsolePort: "70000"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_CONSOLE_PORT must be an integer between 1 and 65535")
}

func TestParseSettings_CertificateOffNeedsPaths(t *testing.T) {
	off := map[string]string{modules.Certificate.Key(): "off"}
	_, err := ParseSettings(off)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the certificate module is disabled: BASALITH_TLS_CERT_FILE and BASALITH_TLS_KEY_FILE must give the full certificate (chain included) and its key")

	off[KeyTLSCertFile] = "relative/c.pem"
	off[KeyTLSKeyFile] = "/etc/ssl/k.pem"
	_, err = ParseSettings(off)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_TLS_CERT_FILE must be an absolute path")
	assert.NotContains(t, err.Error(), "relative")

	off[KeyTLSCertFile] = "/etc/ssl/c.pem"
	s, err := ParseSettings(off)
	require.NoError(t, err)
	assert.False(t, s.Modules.On(modules.Certificate))
}

func TestParseSettings_ExtraPortsRefusePostgresAndConsole(t *testing.T) {
	_, err := ParseSettings(map[string]string{KeyExtraPorts: "443,5432"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_FIREWALL_EXTRA_PORTS contains 5432, the Postgres port: Postgres is never opened to the Internet")

	_, err = ParseSettings(map[string]string{KeyExtraPorts: "7400"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_FIREWALL_EXTRA_PORTS contains 7400, the console port: the console is never opened to the Internet")

	_, err = ParseSettings(map[string]string{KeyExtraPorts: "0,abc-secret"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), KeyExtraPorts)
	assert.NotContains(t, err.Error(), "abc-secret")
}

func TestParseSettings_ErrorsNeverQuoteValues(t *testing.T) {
	_, err := ParseSettings(map[string]string{KeyPostgresPort: "s3cr3t-x"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_POSTGRES_PORT")
	assert.NotContains(t, err.Error(), "s3cr3t-x")
}

func TestParseSettings_JoinsAllErrors(t *testing.T) {
	_, err := ParseSettings(map[string]string{KeyPostgresPort: "x", KeyConsolePort: "y", "BASALITH_MODULE_Z": "on"})
	require.Error(t, err)
	for _, k := range []string{KeyPostgresPort, KeyConsolePort, "BASALITH_MODULE_Z"} {
		assert.Contains(t, err.Error(), k)
	}
}

// Several problems: joined with "; ", each said once (Validate runs
// again inside ParseSettings).
func TestParseSettings_JoinsErrorsWithSemicolon(t *testing.T) {
	_, err := ParseSettings(map[string]string{KeyPoolerPort: "443", KeyTailscale: "maybe"})
	require.Error(t, err)
	assert.Equal(t, KeyTailscale+" must be on or off; "+KeyPoolerPort+" is 443, reserved: choose another port", err.Error())
}

func TestSettingsExpect_Firewall(t *testing.T) {
	s := DefaultSettings()
	s.PoolerPort = 7000
	assert.Equal(t,
		"open the pooler port (7000) and SSH (22) yourself in your firewall or your hosting provider's",
		s.Expect(modules.Firewall, []int{22}))
	assert.Equal(t,
		"open the pooler port (7000) and SSH yourself in your firewall or your hosting provider's",
		s.Expect(modules.Firewall, nil))
}

func TestView_FromSettings(t *testing.T) {
	s := DefaultSettings()
	s.Modules[modules.Firewall] = false
	v := s.View([]string{"telegram"})
	assert.Equal(t, s.Modules, modules.Set(v.Modules))
	assert.Equal(t, []string{"telegram"}, v.AlertChannels)
	assert.Equal(t, "open the pooler port (6432) and SSH yourself in your firewall or your hosting provider's", v.Expect[modules.Firewall])
	assert.NotContains(t, v.Expect, modules.Console)
}

func TestDigest_ChangesWithModule(t *testing.T) {
	a := DefaultSettings()
	b := DefaultSettings()
	assert.Equal(t, a.Digest(), b.Digest())
	b.Modules[modules.Console] = false
	assert.NotEqual(t, a.Digest(), b.Digest())
}

func TestDigest_IgnoresSecrets(t *testing.T) {
	vals := map[string]string{"BASALITH_POSTGRES_PASSWORD": "one"}
	a, err := ParseSettings(vals)
	require.NoError(t, err)
	vals["BASALITH_POSTGRES_PASSWORD"] = "two"
	b, err := ParseSettings(vals)
	require.NoError(t, err)
	assert.Equal(t, a.Digest(), b.Digest())
}

func TestLoad_InvalidSettingsRefused(t *testing.T) {
	clearEnv(t)
	p := filepath.Join(t.TempDir(), "basalith.conf")
	conf := "BASALITH_ADMIN_DSN=postgres://a@db/postgres\nBASALITH_AUTH_PASSWORD=x\nBASALITH_POOLER_ADMIN_DSN=postgres://p@db/pgbouncer\nBASALITH_PUBLIC_HOST=db.exemple.com\nBASALITH_CONSOLE_PORT=6432\n"
	require.NoError(t, os.WriteFile(p, []byte(conf), 0o600))
	_, err := Load(p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_CONSOLE_PORT")
	assert.Contains(t, err.Error(), "BASALITH_POOLER_PORT")
}

func TestSettings_WithDefaultPorts(t *testing.T) {
	d := DefaultSettings()
	got := Settings{}.WithDefaultPorts()
	assert.Equal(t, d.PostgresPort, got.PostgresPort)
	assert.Equal(t, d.PoolerPort, got.PoolerPort)
	assert.Equal(t, d.ConsolePort, got.ConsolePort)

	got = Settings{PostgresPort: 5433, PoolerPort: 70000, ConsolePort: -1, PublicHost: "db.exemple.com"}.WithDefaultPorts()
	assert.Equal(t, 5433, got.PostgresPort, "a given port is kept")
	assert.Equal(t, d.PoolerPort, got.PoolerPort, "out of bounds: default")
	assert.Equal(t, d.ConsolePort, got.ConsolePort)
	assert.Equal(t, "db.exemple.com", got.PublicHost, "the rest is kept")
}

// An old binary refuses any unknown key: the updates module and its
// slot are only written if they differ from their default value, so
// that a rollback can still reread the configuration.
func TestPut_OmitsDefaultUpdatesKeys(t *testing.T) {
	vals := map[string]string{KeyUpdatesTime: "05:00", KeyUpdatesNetwork: "off", modules.Updates.Key(): "on"}
	DefaultSettings().Put(vals)
	for _, k := range []string{modules.Updates.Key(), KeyUpdatesTime, KeyUpdatesNetwork} {
		assert.NotContains(t, vals, k)
	}
	assert.Equal(t, "on", vals[modules.Console.Key()], "the other modules stay written")

	s := DefaultSettings()
	s.Modules[modules.Updates] = false
	s.UpdatesHour = "23:15"
	s.UpdatesNetwork = false
	vals = map[string]string{}
	s.Put(vals)
	assert.Equal(t, "off", vals[modules.Updates.Key()])
	assert.Equal(t, "23:15", vals[KeyUpdatesTime])
	assert.Equal(t, "off", vals[KeyUpdatesNetwork])
	got, err := ParseSettings(vals)
	require.NoError(t, err)
	assert.Equal(t, s, got)
}

func TestParseSettings_UpdatesDefaults(t *testing.T) {
	s, err := ParseSettings(map[string]string{})
	require.NoError(t, err)
	assert.Equal(t, "04:00", s.UpdatesHour)
	assert.True(t, s.UpdatesNetwork)
	assert.True(t, s.Modules.On(modules.Updates))

	_, err = ParseSettings(map[string]string{KeyUpdatesNetwork: "maybe"})
	require.EqualError(t, err, "BASALITH_UPDATES_NETWORK must be on or off")
}

func TestValidate_UpdatesHour(t *testing.T) {
	for _, h := range []string{"03:00", "03:59", "03:30"} {
		s := DefaultSettings()
		s.UpdatesHour = h
		require.EqualError(t, s.Validate(), "BASALITH_UPDATES_TIME falls during the nightly backup (03:00 to 03:59): choose another time, for example 04:00", h)
	}
	for _, h := range []string{"4h", "24:00", "4:00", "04:60", "", " 04:00", "04:00:00"} {
		s := DefaultSettings()
		s.UpdatesHour = h
		require.EqualError(t, s.Validate(), "BASALITH_UPDATES_TIME must be a time HH:MM on a 24 h clock, for example 04:00", h)
	}
	for _, h := range []string{"04:00", "23:15", "00:00", "02:59"} {
		s := DefaultSettings()
		s.UpdatesHour = h
		require.NoError(t, s.Validate(), h)
	}
	_, err := ParseSettings(map[string]string{KeyUpdatesTime: "4h"})
	require.EqualError(t, err, "BASALITH_UPDATES_TIME must be a time HH:MM on a 24 h clock, for example 04:00")
}

func TestView_UpdatesHour(t *testing.T) {
	s := DefaultSettings()
	s.UpdatesHour = "05:30"
	assert.Equal(t, "05:30", s.View(nil).UpdatesTime)
}

func TestDigest_ChangesWithUpdatesHour(t *testing.T) {
	a := DefaultSettings()
	b := DefaultSettings()
	b.UpdatesHour = "05:00"
	assert.NotEqual(t, a.Digest(), b.Digest())
}

// The keys and the fingerprint of the default settings are frozen: a changed
// fingerprint makes existing servers redo every step at their
// next install. It changed only once, at the switch to the English
// keys (step 1 of "Basalith in English", wanted by the spec); before:
// d1db8fbe038f7b49e1806dd1185c700cd491efe0253748c5c8b417e56e05a08c.
func TestPut_DefaultDigestPinned(t *testing.T) {
	s := DefaultSettings()
	s.PublicHost = "db.exemple.com"
	s.ACMEEmail = "toi@exemple.com"
	s.AdminEmail = "toi@exemple.com"
	vals := map[string]string{}
	s.Put(vals)
	assert.Equal(t, map[string]string{
		"BASALITH_ACME_EMAIL":         "toi@exemple.com",
		"BASALITH_ADMIN_EMAIL":        "toi@exemple.com",
		"BASALITH_CONSOLE_PORT":       "7400",
		"BASALITH_CONSOLE_TAILSCALE":  "off",
		"BASALITH_MODULE_ALERTS":      "off",
		"BASALITH_MODULE_CERTIFICATE": "on",
		"BASALITH_MODULE_CONSOLE":     "on",
		"BASALITH_MODULE_FIREWALL":    "on",
		"BASALITH_MODULE_PROTECTION":  "on",
		"BASALITH_MODULE_BACKUPS":     "on",
		"BASALITH_POOLER_PORT":        "6432",
		"BASALITH_POSTGRES_PORT":      "5432",
		"BASALITH_PUBLIC_HOST":        "db.exemple.com",
		"BASALITH_TLS_CERT_FILE":      "",
		"BASALITH_TLS_KEY_FILE":       "",
	}, vals)
	assert.Equal(t, "aef2b1b2c3741eac837b6f77aa3d083cb25eddd48d4a058b96968d694be07abb", s.Digest())
}

func TestParseSettings_Pool(t *testing.T) {
	s, err := ParseSettings(map[string]string{
		KeyPoolSize: "20", KeyPoolReserve: "7", KeyPoolMode: "session", KeyPoolClients: "500", KeyPGMaxConnections: "200",
	})
	require.NoError(t, err)
	assert.Equal(t, poolsettings.Values{PoolSize: 20, Reserve: 7, Mode: "session", MaxClients: 500, MaxConnections: 200}, s.Pool)

	s, err = ParseSettings(map[string]string{})
	require.NoError(t, err)
	assert.Equal(t, poolsettings.Defaults(), s.Pool)

	for _, c := range []struct{ key, val, want string }{
		{KeyPoolSize, "abc", "BASALITH_POOL_SIZE is \"abc\": it must be an integer between 1 and 500"},
		{KeyPoolSize, "0", "BASALITH_POOL_SIZE is \"0\": it must be an integer between 1 and 500"},
		{KeyPoolSize, "501", "BASALITH_POOL_SIZE is \"501\": it must be an integer between 1 and 500"},
		{KeyPoolReserve, "-1", "BASALITH_POOL_RESERVE is \"-1\": it must be an integer between 0 and 100"},
		{KeyPoolClients, "9", "BASALITH_POOL_CLIENTS is \"9\": it must be an integer between 10 and 3000"},
		{KeyPGMaxConnections, "1001", "BASALITH_PG_MAX_CONNECTIONS is \"1001\": it must be an integer between 20 and 1000"},
		{KeyPoolMode, "statement", "BASALITH_POOL_MODE is \"statement\": it must be transaction or session"},
		{KeyPoolSize, "123456789012345678901234567890", "BASALITH_POOL_SIZE is \"12345678901234567890\": it must be an integer between 1 and 500"},
	} {
		_, err := ParseSettings(map[string]string{c.key: c.val})
		require.EqualError(t, err, c.want, c.key+"="+c.val)
	}
}

func TestValidate_PoolOutOfBounds(t *testing.T) {
	s := DefaultSettings()
	s.Pool.PoolSize = 0
	s.Pool.Mode = "statement"
	err := s.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), KeyPoolSize)
	assert.Contains(t, err.Error(), KeyPoolMode)
	assert.NotContains(t, err.Error(), "statement", "Validate does not quote a value")
}

func TestPut_PoolOnlyOffDefault(t *testing.T) {
	vals := map[string]string{}
	for _, k := range PoolKeys() {
		vals[k] = "42"
	}
	DefaultSettings().Put(vals)
	for _, k := range PoolKeys() {
		assert.NotContains(t, vals, k)
	}

	s := DefaultSettings()
	s.Pool = poolsettings.Values{PoolSize: 20, Reserve: 0, Mode: "session", MaxClients: 50, MaxConnections: 200}
	vals = map[string]string{}
	s.Put(vals)
	assert.Equal(t, "20", vals[KeyPoolSize])
	assert.Equal(t, "0", vals[KeyPoolReserve])
	assert.Equal(t, "session", vals[KeyPoolMode])
	assert.Equal(t, "50", vals[KeyPoolClients])
	assert.Equal(t, "200", vals[KeyPGMaxConnections])
	got, err := ParseSettings(vals)
	require.NoError(t, err)
	assert.Equal(t, s.Pool, got.Pool)

	// A single value off the default: a single key.
	s = DefaultSettings()
	s.Pool.PoolSize = 11
	vals = map[string]string{}
	s.Put(vals)
	assert.Equal(t, "11", vals[KeyPoolSize])
	assert.NotContains(t, vals, KeyPoolMode)
}

// An existing install has no pool key: its fingerprint stays
// the previous one, otherwise the update would see a difference.
func TestDigest_UnchangedAtDefaults(t *testing.T) {
	without := func() Settings {
		s, err := ParseSettings(map[string]string{})
		require.NoError(t, err)
		return s
	}()
	assert.Equal(t, without.Digest(), DefaultSettings().Digest())
	vals := map[string]string{}
	DefaultSettings().Put(vals)
	for _, k := range PoolKeys() {
		assert.NotContains(t, vals, k)
	}
	s := DefaultSettings()
	s.Pool.PoolSize = 11
	assert.NotEqual(t, DefaultSettings().Digest(), s.Digest())
}

// The English keys are read, and Put only writes English keys.
func TestParseSettings_EnglishKeys(t *testing.T) {
	s, err := ParseSettings(map[string]string{
		"BASALITH_POOL_SIZE": "12", "BASALITH_PG_MAX_CONNECTIONS": "120",
		"BASALITH_UPDATES_TIME": "05:00", "BASALITH_MODULE_BACKUPS": "off",
	})
	require.NoError(t, err)
	assert.Equal(t, 12, s.Pool.PoolSize)
	assert.Equal(t, 120, s.Pool.MaxConnections)
	assert.Equal(t, "05:00", s.UpdatesHour)
	assert.False(t, s.Modules.On(modules.Backups))

	s.UpdatesNetwork = false
	s.Modules[modules.Updates] = false
	s.Modules[modules.Alerts] = true
	vals := map[string]string{}
	s.Put(vals)
	for _, k := range []string{"BASALITH_POOL_SIZE", "BASALITH_PG_MAX_CONNECTIONS", "BASALITH_UPDATES_TIME", "BASALITH_UPDATES_NETWORK",
		"BASALITH_MODULE_BACKUPS", "BASALITH_MODULE_UPDATES", "BASALITH_MODULE_ALERTS", "BASALITH_MODULE_CERTIFICATE", "BASALITH_MODULE_FIREWALL"} {
		assert.Contains(t, vals, k)
	}
}

// The old French keys are not read any more: a French setting key is
// ignored (the default value applies) and a French module key is refused
// like any unknown module.
func TestParseSettings_FrenchKeysIgnored(t *testing.T) {
	vals := map[string]string{
		"BASALITH_POOL_TAILLE": "12", "BASALITH_PG_MAX_CONNEXIONS": "120",
		"BASALITH_MAJ_HEURE": "05:00",
	}
	s, err := ParseSettings(vals)
	require.NoError(t, err)
	def := DefaultSettings()
	assert.Equal(t, def.Pool.PoolSize, s.Pool.PoolSize)
	assert.Equal(t, def.Pool.MaxConnections, s.Pool.MaxConnections)
	assert.Equal(t, def.UpdatesHour, s.UpdatesHour)

	_, err = ParseSettings(map[string]string{"BASALITH_MODULE_SAUVEGARDES": "off"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_MODULE_SAUVEGARDES")
}

func TestParseSettings_CacheDefaults(t *testing.T) {
	s, err := ParseSettings(map[string]string{})
	require.NoError(t, err)
	assert.Equal(t, 6380, s.CachePort)
	assert.Equal(t, 1000, s.CacheMaxClients)
	assert.Equal(t, int64(0), s.CacheMaxMemory)
	assert.False(t, s.Modules.On(modules.Cache))
}

func TestValidate_CachePortCollides(t *testing.T) {
	for _, p := range []int{6432, 5432, 7400, 80, 443, 9000} {
		s := DefaultSettings()
		s.PublicHost = "db.exemple.com"
		s.Modules[modules.Cache] = true
		s.CachePort = p
		s.ExtraPorts = []int{9000}
		err := s.Validate()
		require.Error(t, err, p)
		assert.Contains(t, err.Error(), KeyCachePort, p)
	}
}

// A server from before the cache may already use 6380: without the cache
// module, the cache port collides with nothing.
func TestValidate_CachePortOnlyWithModule(t *testing.T) {
	s := DefaultSettings()
	s.PublicHost = "db.exemple.com"
	s.ExtraPorts = []int{6380}
	require.NoError(t, s.Validate())
	s.PoolerPort = 6380
	s.ExtraPorts = nil
	require.NoError(t, s.Validate())

	s = DefaultSettings()
	s.PublicHost = "db.exemple.com"
	s.ExtraPorts = []int{6380}
	s.Modules[modules.Cache] = true
	err := s.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), KeyCachePort)
}

func TestParseSettings_CacheBadValues(t *testing.T) {
	for k, v := range map[string]string{KeyCacheMaxMemory: "1000", KeyCacheMaxClients: "0", KeyCachePort: "x"} {
		_, err := ParseSettings(map[string]string{k: v})
		require.Error(t, err, k)
		assert.Contains(t, err.Error(), k)
	}
	s, err := ParseSettings(map[string]string{KeyCacheMaxMemory: "134217728", KeyCacheMaxClients: "50", KeyCachePort: "6400", "BASALITH_MODULE_CACHE": "on"})
	require.NoError(t, err)
	assert.Equal(t, int64(134217728), s.CacheMaxMemory)
	assert.Equal(t, 50, s.CacheMaxClients)
	assert.Equal(t, 6400, s.CachePort)
	assert.True(t, s.Modules.On(modules.Cache))
}

func TestCacheMaxMemoryFor(t *testing.T) {
	assert.Equal(t, int64(107374182), CacheMaxMemoryFor(1<<30))
	assert.Equal(t, int64(67108864), CacheMaxMemoryFor(256<<20))
}

func TestPut_CacheDefaultsNotWritten(t *testing.T) {
	s := DefaultSettings()
	vals := map[string]string{}
	s.Put(vals)
	for k := range vals {
		assert.NotContains(t, k, "BASALITH_CACHE_")
	}
	assert.NotContains(t, vals, "BASALITH_MODULE_CACHE")
	d := s.Digest()
	s.CachePort = 6400
	assert.NotEqual(t, d, s.Digest())
	s = DefaultSettings()
	s.CacheMaxMemory = 1 << 30
	assert.NotEqual(t, d, s.Digest())
	s = DefaultSettings()
	s.CacheMaxClients = 10
	assert.NotEqual(t, d, s.Digest())
	s = DefaultSettings()
	s.Modules[modules.Cache] = true
	vals = map[string]string{}
	s.Put(vals)
	assert.Equal(t, "on", vals["BASALITH_MODULE_CACHE"])
}

func TestSettings_UpdatesReboot(t *testing.T) {
	s, err := ParseSettings(map[string]string{})
	require.NoError(t, err)
	assert.False(t, s.UpdatesReboot, "key absent: off")

	s, err = ParseSettings(map[string]string{KeyUpdatesReboot: "on"})
	require.NoError(t, err)
	assert.True(t, s.UpdatesReboot)

	s, err = ParseSettings(map[string]string{KeyUpdatesReboot: "off"})
	require.NoError(t, err)
	assert.False(t, s.UpdatesReboot)

	_, err = ParseSettings(map[string]string{KeyUpdatesReboot: "yes"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_UPDATES_REBOOT must be on or off")

	on := DefaultSettings()
	on.UpdatesReboot = true
	vals := map[string]string{}
	on.Put(vals)
	assert.Equal(t, "on", vals["BASALITH_UPDATES_REBOOT"])
	assert.NotEqual(t, DefaultSettings().Digest(), on.Digest())

	vals = map[string]string{KeyUpdatesReboot: "on"}
	DefaultSettings().Put(vals)
	assert.NotContains(t, vals, "BASALITH_UPDATES_REBOOT")
}

func TestParseSettings_ExtraPortsUDP(t *testing.T) {
	s, err := ParseSettings(map[string]string{KeyExtraPorts: "443,51820/udp,8080/tcp"})
	require.NoError(t, err)
	assert.Equal(t, []int{443, 8080}, s.ExtraPorts)
	assert.Equal(t, []int{51820}, s.ExtraUDPPorts)
	vals := map[string]string{}
	s.Put(vals)
	assert.Equal(t, "443,8080,51820/udp", vals[KeyExtraPorts])

	// UDP only, unsorted, duplicated.
	s, err = ParseSettings(map[string]string{KeyExtraPorts: "53/udp, 51820/udp,53/udp"})
	require.NoError(t, err)
	assert.Nil(t, s.ExtraPorts)
	assert.Equal(t, []int{53, 51820}, s.ExtraUDPPorts)
	vals = map[string]string{}
	s.Put(vals)
	assert.Equal(t, "53/udp,51820/udp", vals[KeyExtraPorts])

	// Basalith listens only in TCP: no UDP port is reserved.
	s, err = ParseSettings(map[string]string{KeyExtraPorts: "5432/udp,7400/udp,6380/udp,6432/udp"})
	require.NoError(t, err)
	assert.Equal(t, []int{5432, 6380, 6432, 7400}, s.ExtraUDPPorts)

	_, err = ParseSettings(map[string]string{KeyExtraPorts: "5432"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "contains 5432, the Postgres port")

	for _, v := range []string{"1/xyz", "0/udp", "65536/udp", "443/", "/udp", "x-secret/udp"} {
		_, err = ParseSettings(map[string]string{KeyExtraPorts: v})
		require.Error(t, err, v)
		assert.Contains(t, err.Error(), KeyExtraPorts, v)
		assert.NotContains(t, err.Error(), "secret", v)
	}
}

func TestPut_ExtraPortsAbsentWhenEmpty(t *testing.T) {
	vals := map[string]string{KeyExtraPorts: "8080"}
	DefaultSettings().Put(vals)
	assert.NotContains(t, vals, KeyExtraPorts)

	s := DefaultSettings()
	s.ExtraUDPPorts = []int{0}
	assert.Error(t, s.Validate())
}
