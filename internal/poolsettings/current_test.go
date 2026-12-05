package poolsettings

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testIni = `[databases]
[pgbouncer]
listen_port = 6432
pool_mode = session
max_client_conn = 250
default_pool_size = 12
reserve_pool_size = 3
`

const testConf = "listen_addresses = '*'\nmax_connections = 150\nwork_mem = 4MB\n"

func put(t *testing.T, root, path, content string) {
	t.Helper()
	p := filepath.Join(root, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func TestReadCurrent(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	put(t, root, poolersetup.IniPath, testIni)
	put(t, root, pgsetup.ConfPath, testConf)

	c, err := ReadCurrent(f)
	require.NoError(t, err)
	assert.Equal(t, Values{PoolSize: 12, Reserve: 3, Mode: "session", MaxClients: 250, MaxConnections: 150}, c.Values)
	assert.Equal(t, Digests{Ini: sum(testIni), Postgres: sum(testConf)}, c.Digests)

	put(t, root, poolersetup.IniPath, strings.Replace(testIni, "= 12", "= 13", 1))
	c2, err := ReadCurrent(f)
	require.NoError(t, err)
	assert.NotEqual(t, c.Digests.Ini, c2.Digests.Ini, "a changed byte changes the digest")
	assert.Equal(t, c.Digests.Postgres, c2.Digests.Postgres)
}

func TestReadCurrent_Errors(t *testing.T) {
	const fix = "run sudo basalith install again"
	t.Run("ini missing", func(t *testing.T) {
		root := t.TempDir()
		put(t, root, pgsetup.ConfPath, testConf)
		_, err := ReadCurrent(system.Files{Root: root})
		assert.ErrorContains(t, err, fix)
	})
	t.Run("conf missing", func(t *testing.T) {
		root := t.TempDir()
		put(t, root, poolersetup.IniPath, testIni)
		_, err := ReadCurrent(system.Files{Root: root})
		assert.ErrorContains(t, err, fix)
	})
	t.Run("max_connections missing", func(t *testing.T) {
		root := t.TempDir()
		put(t, root, poolersetup.IniPath, testIni)
		put(t, root, pgsetup.ConfPath, "work_mem = 4MB\n")
		_, err := ReadCurrent(system.Files{Root: root})
		assert.ErrorContains(t, err, "max_connections")
	})
	t.Run("ini too big", func(t *testing.T) {
		root := t.TempDir()
		put(t, root, poolersetup.IniPath, strings.Repeat("#", 64<<10+1))
		put(t, root, pgsetup.ConfPath, testConf)
		_, err := ReadCurrent(system.Files{Root: root})
		assert.ErrorContains(t, err, "64 KiB")
	})
	t.Run("ini symbolic link", func(t *testing.T) {
		root := t.TempDir()
		put(t, root, pgsetup.ConfPath, testConf)
		p := filepath.Join(root, poolersetup.IniPath)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.Symlink("/etc/hostname", p))
		_, err := ReadCurrent(system.Files{Root: root})
		assert.ErrorContains(t, err, "not a regular file")
	})
}
