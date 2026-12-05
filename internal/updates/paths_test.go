package updates_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The English paths of the spec ("Files and folders of the server").
func TestPaths_English(t *testing.T) {
	assert.Equal(t, "/var/lib/basalith/updates.json", updates.StatePath)
	assert.Equal(t, "/var/lib/basalith/updates-attempts.json", updates.AttemptsPath)
	assert.Equal(t, ".corrupt", updates.CorruptSuffix)
}

// The readers read the English files only: the old French files are
// ignored.
func TestReaders_IgnoreFrenchFiles(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	at := time.Date(2026, 11, 17, 4, 0, 0, 0, time.UTC)
	require.NoError(t, updates.WriteState(f, updates.State{CheckedAt: at}))
	require.NoError(t, updates.WriteAttempts(f, []updates.Attempt{{At: at, Version: "v1.2.3", Result: updates.ResultInstalled}}))
	require.NoError(t, os.Rename(filepath.Join(root, updates.StatePath), filepath.Join(root, "/var/lib/basalith/mises-a-jour.json")))
	require.NoError(t, os.Rename(filepath.Join(root, updates.AttemptsPath), filepath.Join(root, "/var/lib/basalith/mises-a-jour-tentatives.json")))

	_, err := updates.ReadState(f)
	assert.ErrorIs(t, err, fs.ErrNotExist)
	as, err := updates.ReadAttempts(f)
	require.NoError(t, err)
	assert.Empty(t, as)
}

// The English values of the spec ("Data kept on the server").
func TestValues_English(t *testing.T) {
	assert.Equal(t, updates.Status("warning"), updates.StatusAttention)
	assert.Equal(t, updates.Status("error"), updates.StatusError)
	assert.Equal(t, updates.Status("not-configured"), updates.StatusNotConfigured)
	assert.Equal(t, updates.Status("disabled"), updates.StatusOff)
	assert.Equal(t, "installed", updates.ResultInstalled)
	assert.Equal(t, "failed", updates.ResultFailed)
	assert.Equal(t, "blocked", updates.ResultBlocked)
	assert.Equal(t, "restarted", updates.ResultRebooted)
	assert.Equal(t, "announced", updates.ResultAnnounced)
}

// The old French values are not converted: a French status is read as it
// is, and a French result is unknown (failed if it consumed its version,
// dropped otherwise).
func TestReaders_FrenchValuesNotConverted(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, updates.StatePath), []byte(`{
  "basalith": {"status": "non-configure"},
  "postgres": {"status": "attention"},
  "ubuntu": {"status": "coupe"}
}`), 0o640))
	s, err := updates.ReadState(f)
	require.NoError(t, err)
	assert.Equal(t, updates.Status("non-configure"), s.Basalith.Status)
	assert.Equal(t, updates.Status("attention"), s.Postgres.Status)
	assert.Equal(t, updates.Status("coupe"), s.Ubuntu.Status)

	require.NoError(t, os.WriteFile(filepath.Join(root, updates.AttemptsPath), []byte(`{"attempts": [
  {"at": "2026-11-01T04:00:00Z", "version": "v1.2.3", "result": "installee", "consumed": true},
  {"at": "2026-11-03T04:00:00Z", "result": "bloquee"},
  {"at": "2026-11-04T04:00:00Z", "result": "redemarre"}
]}`), 0o640))
	as, err := updates.ReadAttempts(f)
	require.NoError(t, err)
	require.Len(t, as, 1)
	assert.Equal(t, "v1.2.3", as[0].Version)
	assert.Equal(t, updates.ResultFailed, as[0].Result)
}
