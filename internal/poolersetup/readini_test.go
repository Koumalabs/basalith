package poolersetup_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/poolersetup"
)

func TestParseIni_DefaultConfig(t *testing.T) {
	got := poolersetup.ParseIni(poolersetup.DefaultConfig(6543).Ini())
	assert.Equal(t, poolersetup.IniSettings{
		ListenPort: 6543, PoolMode: "transaction", MaxClientConn: 1000,
		DefaultPoolSize: 10, ReservePoolSize: 5, ReservePoolTimeout: 5, ServerIdleTimeout: 60,
	}, got)
}

func TestParseIni_DefaultsAndSections(t *testing.T) {
	ini := "[databases]\n" +
		"default_pool_size = 99\n" +
		"x = host=1 pool_size=3\n" +
		"[pgbouncer]\n" +
		"; default_pool_size = 77\n" +
		"# max_client_conn = 5\n" +
		"default_pool_size = abc\n" +
		"reserve_pool_timeout = 2.5\n" +
		"listen_port=7000\n"
	got := poolersetup.ParseIni([]byte(ini))
	assert.Equal(t, poolersetup.IniSettings{
		ListenPort: 7000, PoolMode: "session", MaxClientConn: 100,
		DefaultPoolSize: 20, ReservePoolSize: 0, ReservePoolTimeout: 3, ServerIdleTimeout: 600,
	}, got)
}

func TestReadIni(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "pgbouncer.ini")
	require.NoError(t, os.WriteFile(p, poolersetup.DefaultConfig(6432).Ini(), 0o644))
	got, err := poolersetup.ReadIni(p)
	require.NoError(t, err)
	assert.Equal(t, 6432, got.ListenPort)

	link := filepath.Join(dir, "link.ini")
	require.NoError(t, os.Symlink(p, link))
	_, err = poolersetup.ReadIni(link)
	assert.Error(t, err)

	big := filepath.Join(dir, "gros.ini")
	require.NoError(t, os.WriteFile(big, []byte(strings.Repeat(";\n", 40*1024)), 0o644))
	_, err = poolersetup.ReadIni(big)
	assert.Error(t, err)

	_, err = poolersetup.ReadIni(filepath.Join(dir, "absent.ini"))
	assert.Error(t, err)
}
