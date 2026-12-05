package install

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
)

func writeCertDir(t *testing.T, root, name, cert, key string) string {
	t.Helper()
	dir := filepath.Join(root, ACMEDir, name)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fullchain.pem"), []byte(cert), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "privkey.pem"), []byte(key), 0o600))
	return dir
}

func TestMoveCertCopy_OldOnlyIsMoved(t *testing.T) {
	root := t.TempDir()
	old := writeCertDir(t, root, oldCertCopyDir, "CERT", "KEY")
	require.NoError(t, moveCertCopy(system.Files{Root: root}))

	assert.NoDirExists(t, old)
	dir := filepath.Join(root, ACMEDir, "last")
	got, err := os.ReadFile(filepath.Join(dir, "fullchain.pem"))
	require.NoError(t, err)
	assert.Equal(t, "CERT", string(got))
	got, err = os.ReadFile(filepath.Join(dir, "privkey.pem"))
	require.NoError(t, err)
	assert.Equal(t, "KEY", string(got))
	fi, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), fi.Mode().Perm())
	fi, err = os.Stat(filepath.Join(dir, "privkey.pem"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
}

func TestMoveCertCopy_BothRemovesOld(t *testing.T) {
	root := t.TempDir()
	old := writeCertDir(t, root, oldCertCopyDir, "OLD", "OLDKEY")
	writeCertDir(t, root, "last", "NEW", "NEWKEY")
	require.NoError(t, moveCertCopy(system.Files{Root: root}))

	assert.NoDirExists(t, old)
	got, err := os.ReadFile(filepath.Join(root, ACMEDir, "last", "fullchain.pem"))
	require.NoError(t, err)
	assert.Equal(t, "NEW", string(got))
}

func TestMoveCertCopy_NeitherDoesNothing(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, moveCertCopy(system.Files{Root: root}))
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestMoveCertCopy_ErrorIsReturned(t *testing.T) {
	root := t.TempDir()
	// ACMEDir is a file: the folders cannot be examined.
	p := filepath.Join(root, ACMEDir)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
	assert.Error(t, moveCertCopy(system.Files{Root: root}))
}

func TestLogCertCopyMove_FailureIsLogged(t *testing.T) {
	fx := newFixture(t)
	p := filepath.Join(fx.root, ACMEDir)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
	logCertCopyMove(fx.inst)
	assert.Contains(t, fx.log.String(), "cannot move the certificate copy")
}

func TestLastObtained_ReadsLastOnly(t *testing.T) {
	root := t.TempDir()
	writeCertDir(t, root, oldCertCopyDir, "CERT", "KEY")
	_, _, _, ok := lastObtained(system.Files{Root: root}, "db.example.com", time.Now())
	assert.False(t, ok)
	assert.Equal(t, ACMEDir+"/last/fullchain.pem", lastCertFile)
	assert.Equal(t, ACMEDir+"/last/privkey.pem", lastCertKey)
}
