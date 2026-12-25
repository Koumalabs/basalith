package modules_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaults_AllOnExceptAlertsAndCache(t *testing.T) {
	d := modules.Defaults()
	for _, n := range modules.All() {
		assert.Equal(t, n != modules.Alerts && n != modules.Cache, d.On(n), string(n))
	}
	assert.Equal(t, []modules.Name{modules.Cache, modules.Alerts}, d.Off())
}

// The updates module is active by default (the owner's choice).
func TestDefaults_UpdatesOn(t *testing.T) {
	assert.True(t, modules.Defaults().On(modules.Updates))
	assert.Equal(t, "BASALITH_MODULE_UPDATES", modules.Updates.Key())
	assert.Equal(t, "04:00", modules.DefaultUpdatesHour)
}

func TestDescribeAt_Updates(t *testing.T) {
	i := modules.DescribeAt(modules.Updates, "05:30")
	assert.Equal(t, "Automatic security updates", i.Title)
	assert.Equal(t, "installs Basalith security updates by itself every night at 05:30; never restarts the server unless you allow it", i.WhenOn)
	assert.Equal(t, "only notifies you", i.WhenOff)
	assert.Equal(t, modules.Describe(modules.Updates), modules.DescribeAt(modules.Updates, ""), "without a time: the default one")
	assert.Equal(t, modules.Describe(modules.Console), modules.DescribeAt(modules.Console, "05:30"))
}

func TestParse_Unknown(t *testing.T) {
	_, err := modules.Parse("x")
	require.EqualError(t, err, "unknown module: x (modules: certificate, firewall, protection, backups, cache, console, alerts, updates)")
}

func TestKey_EnglishName(t *testing.T) {
	assert.Equal(t, "BASALITH_MODULE_FIREWALL", modules.Firewall.Key())
	assert.Equal(t, "BASALITH_MODULE_CERTIFICATE", modules.Certificate.Key())
	assert.Equal(t, "BASALITH_MODULE_BACKUPS", modules.Backups.Key())
}

func TestDescribe_Texts(t *testing.T) {
	on := map[modules.Name]string{
		modules.Certificate: "Let's Encrypt on port 80, renewed twice a day",
		modules.Firewall:    "Basalith rules: SSH, the pooler, Tailscale, and the ports of the list",
		modules.Protection:  "fail2ban on the pooler and the cache",
		modules.Backups:     "every night around 3:00",
		modules.Cache:       "a shared Valkey cache, one user per database, over TLS",
		modules.Console:     "web interface, locally or over Tailscale",
		modules.Alerts:      "Telegram or Discord",
		modules.Updates:     "installs Basalith security updates by itself every night at 04:00; never restarts the server unless you allow it",
	}
	must := map[modules.Name]string{
		modules.Certificate: "get and renew the domain's certificate yourself (for example with certbot), and add basalith cert reload to its renewal",
		modules.Firewall:    "open the pooler port and SSH yourself in your firewall or your hosting provider's",
		modules.Backups:     "back up your databases yourself, if you want to",
		modules.Protection:  "nothing",
		modules.Cache:       "nothing",
		modules.Console:     "nothing",
		modules.Alerts:      "nothing",
		modules.Updates:     "run sudo basalith upgrade when Basalith reports it",
	}
	for _, n := range modules.All() {
		i := modules.Describe(n)
		assert.Equal(t, n, i.Name)
		assert.Equal(t, on[n], i.WhenOn, string(n))
		assert.Equal(t, must[n], i.UserMustDo, string(n))
		assert.NotEmpty(t, i.Title)
		assert.NotEmpty(t, i.WhenOff)
	}
}

func TestView_RoundTrip(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	v := modules.View{
		Modules:       map[modules.Name]bool{modules.Certificate: false, modules.Alerts: true},
		Expect:        map[modules.Name]string{modules.Certificate: "do it"},
		AlertChannels: []string{"telegram"},
		UpdatesTime:   "05:30",
	}
	require.NoError(t, modules.WriteView(f, v))
	got, err := modules.ReadView(f)
	require.NoError(t, err)
	assert.Equal(t, v, got)
}

func TestView_FileMode(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, modules.WriteView(system.Files{Root: root}, modules.View{}))
	st, err := os.Stat(filepath.Join(root, modules.ViewPath))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), st.Mode().Perm())
}

func TestView_SetDefaultsMissing(t *testing.T) {
	v := modules.View{Modules: map[modules.Name]bool{modules.Certificate: false, modules.Alerts: true}}
	s := v.Set()
	assert.False(t, s.On(modules.Certificate))
	assert.True(t, s.On(modules.Alerts))
	assert.True(t, s.On(modules.Updates), "missing: default value")
	assert.Equal(t, []modules.Name{modules.Certificate, modules.Cache}, s.Off())
}

// English names on the command line; the old French names are unknown
// modules, refused like any other.
func TestParse_EnglishOnly(t *testing.T) {
	for _, n := range modules.All() {
		got, err := modules.Parse(string(n))
		require.NoError(t, err, n)
		assert.Equal(t, n, got)
	}
	for _, old := range []string{"certificat", "pare-feu", "sauvegardes", "alertes", "mises-a-jour"} {
		_, err := modules.Parse(old)
		require.EqualError(t, err, "unknown module: "+old+" (modules: certificate, firewall, protection, backups, cache, console, alerts, updates)")
	}
}

// The basalith.conf keys follow the English name of the module.
func TestKey_EnglishConfKeys(t *testing.T) {
	want := map[modules.Name]string{
		modules.Certificate: "BASALITH_MODULE_CERTIFICATE",
		modules.Firewall:    "BASALITH_MODULE_FIREWALL",
		modules.Protection:  "BASALITH_MODULE_PROTECTION",
		modules.Backups:     "BASALITH_MODULE_BACKUPS",
		modules.Cache:       "BASALITH_MODULE_CACHE",
		modules.Console:     "BASALITH_MODULE_CONSOLE",
		modules.Alerts:      "BASALITH_MODULE_ALERTS",
		modules.Updates:     "BASALITH_MODULE_UPDATES",
	}
	for _, n := range modules.All() {
		assert.Equal(t, want[n], n.Key(), string(n))
	}
}

// A view with the old French module names: they are not read, the modules
// take their default value; the old slot key is not read either.
func TestReadView_FrenchNamesIgnored(t *testing.T) {
	root := t.TempDir()
	files := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "etc/basalith"), 0o755))
	old := `{"modules":{"alertes":true,"certificat":false,"console":true,"mises-a-jour":false},"alertChannels":["discord"],"majHour":"05:00"}`
	require.NoError(t, os.WriteFile(filepath.Join(root, "etc/basalith/modules.json"), []byte(old), 0o644))
	v, err := modules.ReadView(files)
	require.NoError(t, err)
	s := v.Set()
	def := modules.Defaults()
	for _, n := range modules.All() {
		assert.Equal(t, def.On(n), s.On(n), n)
	}
	assert.Empty(t, v.UpdatesTime)
}

// The slot is written under updatesTime, never under majHour.
func TestWriteView_UpdatesTimeKey(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, modules.WriteView(system.Files{Root: root}, modules.View{UpdatesTime: "05:30"}))
	data, err := os.ReadFile(filepath.Join(root, modules.ViewPath))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"updatesTime": "05:30"`)
	assert.NotContains(t, string(data), "majHour")
}

// Only updatesTime is read.
func TestReadView_UpdatesTimeOnly(t *testing.T) {
	cases := map[string]string{
		`{"updatesTime":"05:30","majHour":"04:00"}`: "05:30",
		`{"majHour":"04:00"}`:                       "",
		`{"updatesTime":"05:30"}`:                   "05:30",
		`{}`:                                        "",
	}
	for raw, want := range cases {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "etc/basalith"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "etc/basalith/modules.json"), []byte(raw), 0o644))
		v, err := modules.ReadView(system.Files{Root: root})
		require.NoError(t, err)
		assert.Equal(t, want, v.UpdatesTime, raw)
	}
}

func TestDefaults_CacheOff(t *testing.T) {
	assert.False(t, modules.Defaults().On(modules.Cache))
	assert.Equal(t, "BASALITH_MODULE_CACHE", modules.Cache.Key())
	assert.Contains(t, modules.Defaults().Off(), modules.Cache)
}
