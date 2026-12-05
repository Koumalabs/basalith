package inventory_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// recFiles records the write instead of touching the disk.
type recFiles struct {
	path         string
	data         []byte
	perm         fs.FileMode
	owner, group string
}

func (r *recFiles) Write(path string, data []byte, perm fs.FileMode, owner, group string) error {
	r.path, r.data, r.perm, r.owner, r.group = path, data, perm, owner, group
	return nil
}

func bigSnapshot() inventory.Snapshot {
	s := inventory.Snapshot{At: now, Version: "1.4.0", Logs: map[string]inventory.Log{}}
	text := strings.Repeat("x", 490)
	for _, id := range []string{"a.service", "b.service", "c.service"} {
		var lines []inventory.LogLine
		for i := 0; i < 2000; i++ {
			lines = append(lines, inventory.LogLine{At: time.Duration(i).String(), Text: text})
		}
		s.Logs[id] = inventory.Log{Lines: lines}
	}
	return s
}

func TestWrite_CapAndMode(t *testing.T) {
	s := bigSnapshot()
	raw, _ := json.Marshal(s)
	require.Greater(t, len(raw), 2_900_000)

	var f recFiles
	require.NoError(t, inventory.Write(&f, units.InventoryPath, s))
	assert.Equal(t, units.InventoryPath, f.path)
	assert.Equal(t, fs.FileMode(0o640), f.perm)
	assert.Equal(t, "root", f.owner)
	assert.Equal(t, "basalith", f.group)
	assert.LessOrEqual(t, len(f.data), 1<<20)

	var got inventory.Snapshot
	require.NoError(t, json.Unmarshal(f.data, &got))
	n := len(got.Logs["a.service"].Lines)
	assert.Greater(t, n, 100)
	for _, id := range []string{"a.service", "b.service", "c.service"} {
		l := got.Logs[id].Lines
		assert.Len(t, l, n, "in equal shares")
		// The oldest are gone: the last one stays.
		assert.Equal(t, time.Duration(1999).String(), l[len(l)-1].At)
		assert.Equal(t, time.Duration(2000-n).String(), l[0].At)
	}
	// The caller's inventory is not modified.
	assert.Len(t, s.Logs["a.service"].Lines, 2000)
}

func TestWrite_SmallUnchanged(t *testing.T) {
	s := inventory.Snapshot{At: now, Logs: map[string]inventory.Log{"a": {Lines: []inventory.LogLine{{At: "t", Text: "x"}}}}}
	var f recFiles
	require.NoError(t, inventory.Write(&f, units.InventoryPath, s))
	var got inventory.Snapshot
	require.NoError(t, json.Unmarshal(f.data, &got))
	assert.Len(t, got.Logs["a"].Lines, 1)
}

func TestWriteRead_RealFiles(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	f := system.Files{Root: root}
	s := inventory.Snapshot{At: now, Version: "1.4.0", Checks: []inventory.Check{{ID: "x", Status: "ok"}}}
	require.NoError(t, inventory.Write(f, units.InventoryPath, s))

	p := filepath.Join(root, units.InventoryPath)
	fi, err := os.Stat(p)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o640), fi.Mode().Perm())

	got, mtime, err := inventory.Read(p)
	require.NoError(t, err)
	assert.Equal(t, "1.4.0", got.Version)
	assert.True(t, now.Equal(got.At))
	assert.Equal(t, fi.ModTime(), mtime)

	_, _, err = inventory.Read(filepath.Join(root, "absent.json"))
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

func TestRead_TooBig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "i.json")
	big := append([]byte(`{"version":"`), bytes.Repeat([]byte("a"), inventory.MaxFileBytes)...)
	require.NoError(t, os.WriteFile(p, append(big, []byte(`"}`)...), 0o600))
	_, _, err := inventory.Read(p)
	assert.ErrorIs(t, err, inventory.ErrTooBig)
}
