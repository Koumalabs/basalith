package units_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// Table of decision 6, plus the folders that pgsetup and firewall already create
// with the same permissions (/etc/basalith, /etc/basalith/postgres,
// /var/lib/basalith, /var/lib/basalith/postgres).
var wantDirs = map[string]fs.FileMode{
	"/etc/basalith":                   0o755,
	"/etc/basalith/pgbouncer":         0o755,
	"/etc/basalith/pgbouncer/aliases": 0o775 | fs.ModeSetgid,
	"/etc/basalith/postgres":          0o755,
	"/etc/basalith/valkey":            0o755,
	"/etc/basalith/tls":               0o750,
	"/etc/basalith/acme":              0o700,
	"/var/lib/basalith":               0o711,
	"/var/lib/basalith/postgres":      0o711,
	"/var/lib/basalith/backups":       0o770 | fs.ModeSetgid,
	"/var/lib/basalith/valkey-acl":    0o700,
	"/var/log/basalith":               0o700,
	"/var/lib/basalith/logs":          0o750,
}

const poolerLog = "/var/lib/basalith/logs/pgbouncer.log"

func TestEnsureLayout_Perms(t *testing.T) {
	old := syscall.Umask(0o077) // a tight umask must change nothing
	defer syscall.Umask(old)
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, units.EnsureLayout(context.Background(), f))
	for p, want := range wantDirs {
		st, err := os.Stat(filepath.Join(root, p))
		require.NoError(t, err, p)
		assert.True(t, st.IsDir(), p)
		assert.Equal(t, want, st.Mode()&(fs.ModePerm|fs.ModeSetgid|fs.ModeSetuid|fs.ModeSticky), p)
	}
	// Idempotent, and only folders: the only files are the pooler log and
	// the cache lock.
	require.NoError(t, units.EnsureLayout(context.Background(), f))
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		require.NoError(t, err)
		if !d.IsDir() {
			assert.Contains(t, []string{filepath.Join(root, poolerLog), filepath.Join(root, units.CacheLockPath)}, p)
		}
		return nil
	}))
}

func TestEnsureLayout_KeepsExistingContent(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, units.EnsureLayout(context.Background(), f))
	keep := filepath.Join(root, "/var/lib/basalith/backups/x.dump")
	require.NoError(t, os.WriteFile(keep, []byte("d"), 0o640))
	require.NoError(t, units.EnsureLayout(context.Background(), f))
	_, err := os.Stat(keep)
	assert.NoError(t, err)
}

func TestEnsureLayout_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	root := t.TempDir()
	require.ErrorIs(t, units.EnsureLayout(ctx, system.Files{Root: root}), context.Canceled)
	_, err := os.Stat(filepath.Join(root, "/etc/basalith"))
	assert.True(t, os.IsNotExist(err))
}

func TestLayout_Logs(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, units.EnsureLayout(context.Background(), f))
	st, err := os.Stat(filepath.Join(root, poolerLog))
	require.NoError(t, err)
	assert.True(t, st.Mode().IsRegular())
	assert.Equal(t, fs.FileMode(0o660), st.Mode().Perm())
	assert.Zero(t, st.Size())

	// A reinstall neither empties nor rewrites the log, permissions reset.
	require.NoError(t, os.WriteFile(filepath.Join(root, poolerLog), []byte("line\n"), 0o600))
	require.NoError(t, units.EnsureLayout(context.Background(), f))
	b, err := os.ReadFile(filepath.Join(root, poolerLog))
	require.NoError(t, err)
	assert.Equal(t, "line\n", string(b))
	st, _ = os.Stat(filepath.Join(root, poolerLog))
	assert.Equal(t, fs.FileMode(0o660), st.Mode().Perm())
}

// The lock of the cache accesses: a file the console (basalith) and the
// root command line both open, so basalith:basalith 0660. Never emptied, its
// permissions reset on every install.
func TestLayout_CacheLock(t *testing.T) {
	assert.Equal(t, "/var/lib/basalith/cache.lock", units.CacheLockPath)
	owner, group, perm, ok := units.LayoutFile(units.CacheLockPath)
	require.True(t, ok, "the layout creates the cache lock")
	assert.Equal(t, "basalith", owner)
	assert.Equal(t, "basalith", group)
	assert.Equal(t, fs.FileMode(0o660), perm)

	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, units.EnsureLayout(context.Background(), f))
	lock := filepath.Join(root, units.CacheLockPath)
	st, err := os.Stat(lock)
	require.NoError(t, err)
	assert.True(t, st.Mode().IsRegular())
	assert.Equal(t, fs.FileMode(0o660), st.Mode().Perm())

	require.NoError(t, os.Chmod(lock, 0o600))
	require.NoError(t, units.EnsureLayout(context.Background(), f))
	st, err = os.Stat(lock)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o660), st.Mode().Perm())
}

// The pending cache deletes are gone: the layout no longer makes the folder.
func TestLayout_NoCachePendingDeleteDir(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, units.EnsureLayout(context.Background(), system.Files{Root: root}))
	_, err := os.Stat(filepath.Join(root, "/var/lib/basalith/cache-pending-delete"))
	assert.True(t, os.IsNotExist(err))
}
