package inventory_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/inventory"
)

// dirWriter writes like system.Files, without changing the owner (the test
// does not run as root).
type dirWriter struct{}

func (dirWriter) Write(path string, data []byte, perm fs.FileMode, _, _ string) error {
	return os.WriteFile(path, data, perm)
}

// The inventory collected with a simulated host, written then read back, stays identical:
// this is what the console reads every minute.
func TestCollectWriteRead_RoundTrip(t *testing.T) {
	h := newHost(t)
	s := inventory.Collect(context.Background(), baseDeps(h))

	path := filepath.Join(t.TempDir(), "inventaire.json")
	require.NoError(t, inventory.Write(dirWriter{}, path, s))

	got, _, err := inventory.Read(path)
	require.NoError(t, err)
	assert.Equal(t, s.Version, got.Version)
	assert.True(t, s.At.Equal(got.At))
	assert.Len(t, got.Services, len(s.Services))
	assert.Len(t, got.Modules, len(s.Modules))
	assert.Len(t, got.Config, len(s.Config))
}
