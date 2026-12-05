package system_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
)

// OpenDir refuses a link in place of the folder; RemoveAll deletes a link
// without touching its target and empties a subfolder through its descriptor.
func TestDir_NoFollow(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "d/sub/more"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "target"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "target/keep"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "d/sub/more/f"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "d/file"), []byte("x"), 0o644))
	require.NoError(t, os.Symlink(filepath.Join(root, "target"), filepath.Join(root, "d/link")))
	require.NoError(t, os.Symlink(filepath.Join(root, "target"), filepath.Join(root, "link")))

	_, err := f.OpenDir("/link")
	require.Error(t, err, "a link is never opened as a folder")

	d, err := f.OpenDir("/d")
	require.NoError(t, err)
	defer d.Close()
	names, err := d.Names()
	require.NoError(t, err)
	sort.Strings(names)
	assert.Equal(t, []string{"file", "link", "sub"}, names)
	_, err = d.OpenDir("link")
	require.Error(t, err)
	_, err = d.OpenDir("../target")
	require.Error(t, err)

	for _, n := range names {
		require.NoError(t, d.RemoveAll(n), n)
	}
	names, err = d.Names()
	require.NoError(t, err)
	assert.Empty(t, names, "reread after the deletions")
	assert.FileExists(t, filepath.Join(root, "target/keep"), "the link target is intact")
	require.NoError(t, d.RemoveAll("absent"))

	uid, _, mode, err := d.Stat()
	require.NoError(t, err)
	assert.Equal(t, uint32(os.Geteuid()), uid)
	assert.True(t, mode.IsDir())
	assert.Equal(t, fs.FileMode(0o755), mode.Perm())
}

func TestDir_RemoveAllDepthBound(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "d", strings.Repeat("a/", 40))
	require.NoError(t, os.MkdirAll(deep, 0o755))
	d, err := system.Files{Root: root}.OpenDir("/d")
	require.NoError(t, err)
	defer d.Close()
	require.Error(t, d.RemoveAll("a"))
}
