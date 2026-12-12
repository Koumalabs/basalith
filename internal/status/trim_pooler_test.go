package status

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// poolerLines builds about n bytes of numbered log lines.
func poolerLines(n int) []byte {
	var b bytes.Buffer
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "2026-12-12 10:00:00.000 UTC [1] LOG line %09d padding padding padding\n", i)
	}
	return b.Bytes()
}

func TestTrimPoolerLog_KeepsTheLast50MiBAtALineBoundary(t *testing.T) {
	assert.EqualValues(t, 50<<20, MaxPoolerLogBytes)
	root := t.TempDir()
	full := filepath.Join(root, units.PoolerLogPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
	data := poolerLines(60 << 20)
	require.NoError(t, os.WriteFile(full, data, 0o660))

	// basalith-pooler-log.service appends (StandardOutput=append:): the
	// writer keeps its descriptor and must go on at the new end.
	w, err := os.OpenFile(full, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	defer w.Close()
	before, err := os.Stat(full)
	require.NoError(t, err)

	dropped, err := TrimPoolerLog(system.Files{Root: root}, units.PoolerLogPath, MaxPoolerLogBytes)
	require.NoError(t, err)

	got, err := os.ReadFile(full)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(got), MaxPoolerLogBytes)
	assert.Greater(t, len(got), MaxPoolerLogBytes-200, "only the partial first line is dropped")
	assert.True(t, bytes.HasSuffix(data, got), "the end of the file is kept as it was")
	assert.True(t, got[0] == '2' && data[len(data)-len(got)-1] == '\n', "cut at a line boundary")
	assert.EqualValues(t, len(data)-len(got), dropped)

	after, err := os.Stat(full)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "same inode: the writer is not left on a deleted file")
	_, err = w.WriteString("next\n")
	require.NoError(t, err)
	got, err = os.ReadFile(full)
	require.NoError(t, err)
	assert.True(t, bytes.HasSuffix(got, []byte("padding\nnext\n")), "the writer goes on right after the kept tail")
}

func TestTrimPoolerLog_LeavesASmallFileAlone(t *testing.T) {
	root := t.TempDir()
	full := filepath.Join(root, units.PoolerLogPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
	data := poolerLines(1000)
	require.NoError(t, os.WriteFile(full, data, 0o660))
	dropped, err := TrimPoolerLog(system.Files{Root: root}, units.PoolerLogPath, int64(len(data))) // exactly at the cap: kept
	require.NoError(t, err)
	assert.Zero(t, dropped)
	st, err := os.Stat(full)
	require.NoError(t, err)
	assert.EqualValues(t, len(data), st.Size())
}

func TestTrimPoolerLog_MissingOrLinkIsIgnored(t *testing.T) {
	root := t.TempDir()
	dropped, err := TrimPoolerLog(system.Files{Root: root}, units.PoolerLogPath, 10)
	require.NoError(t, err)
	assert.Zero(t, dropped)

	full := filepath.Join(root, units.PoolerLogPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
	target := filepath.Join(root, "secret")
	require.NoError(t, os.WriteFile(target, poolerLines(500), 0o600))
	require.NoError(t, os.Symlink(target, full))
	dropped, err = TrimPoolerLog(system.Files{Root: root}, units.PoolerLogPath, 10)
	require.NoError(t, err)
	assert.Zero(t, dropped)
	st, err := os.Stat(target)
	require.NoError(t, err)
	assert.EqualValues(t, len(poolerLines(500)), st.Size(), "the link target is not touched")
}
