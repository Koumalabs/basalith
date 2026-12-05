package install

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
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
