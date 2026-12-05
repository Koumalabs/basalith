package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/firewall"
)

// A resume skips step 2, which installs the binary: a fixed binary,
// rerun after a failure, must still replace the old one (M1 of the final
// review), otherwise the console, backups, renewal and firewall at
// startup keep the old one.
func TestInstall_ResumeRefreshesBinary(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3)
	bin := filepath.Join(fx.root, firewall.BinaryPath)
	require.NoError(t, os.WriteFile(bin, []byte("#!old binary\n"), 0o700))

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)

	got, err := os.ReadFile(bin)
	require.NoError(t, err)
	assert.Equal(t, "#!test binary\n", string(got))
	st, err := os.Stat(bin)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), st.Mode().Perm())
	assert.Equal(t, 1, strings.Count(fx.log.String(), "binary updated"))
}

func TestInstall_SameBinaryNotRewritten(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3)
	bin := filepath.Join(fx.root, firewall.BinaryPath)
	require.NoError(t, os.WriteFile(bin, []byte("#!test binary\n"), 0o755))
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(bin, old, old))

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)

	st, err := os.Stat(bin)
	require.NoError(t, err)
	assert.True(t, st.ModTime().Equal(old), "same content: no write")
	assert.NotContains(t, fx.log.String(), "binary updated")
}
