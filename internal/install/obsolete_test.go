package install

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// Only the English announcement counts: the old French file is ignored.
func TestUpdatesNoticed_IgnoresFrenchNotice(t *testing.T) {
	assert.Equal(t, "/var/lib/basalith/updates-notice", UpdatesNoticePath)
	root := t.TempDir()
	f := system.Files{Root: root}
	assert.False(t, UpdatesNoticed(f))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "/var/lib/basalith/maj-annonce"), []byte("annoncé\n"), 0o644))
	assert.False(t, UpdatesNoticed(f))
	require.NoError(t, os.WriteFile(filepath.Join(root, UpdatesNoticePath), []byte("announced\n"), 0o644))
	assert.True(t, UpdatesNoticed(f))
}

// The values of tls/source are those of the spec.
func TestCertSource_EnglishValues(t *testing.T) {
	assert.Equal(t, "/etc/basalith/tls/source", CertSourcePath)
	assert.Equal(t, "acme", SourceACME)
	assert.Equal(t, "provided", SourceProvided)
	assert.Equal(t, "provided-reload", SourcePending)
	assert.Equal(t, "acme-reload", SourceACMEPending)
}

// An old French marker is not read under an English name any more: it
// matches none of the English values.
func TestServedSource_FrenchValuesNotConverted(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, f.MkdirAll("/etc/basalith/tls", 0o755, "", ""))
	for _, fr := range []string{"fourni", "fourni-a-recharger", "acme-a-recharger"} {
		require.NoError(t, f.Write(CertSourcePath, []byte(fr+"\n"), 0o644, "", ""))
		assert.Equal(t, fr, servedSource(f), fr)
	}
}

// The pending cache deletes of the database caches are gone: an install (or
// an upgrade, which redoes step 1) removes their folder, markers included,
// and lays down the cache lock instead.
func TestInstall_RemovesPendingDeleteDir(t *testing.T) {
	fx := newFixture(t)
	dir := filepath.Join(fx.root, "/var/lib/basalith/cache-pending-delete")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "myapp"), nil, 0o640))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	_, err = os.Lstat(dir)
	assert.True(t, os.IsNotExist(err), "the folder is removed")
	st, err := os.Stat(filepath.Join(fx.root, units.CacheLockPath))
	require.NoError(t, err)
	assert.True(t, st.Mode().IsRegular())
}

// Nothing to remove: no error, nothing created.
func TestRemoveCachePendingDir_Absent(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, removeCachePendingDir(f))
	_, err := f.Lstat(units.ObsoleteCachePendingDir)
	assert.True(t, os.IsNotExist(err))
}
