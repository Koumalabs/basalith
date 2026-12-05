package console

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const showPoolRequest = "systemctl show -p ActiveState --value basalith-pool-request.service"

func TestPoolSettings_ServiceActive(t *testing.T) {
	for out, want := range map[string]bool{
		"active\n":       true,
		"activating\n":   true,
		"deactivating\n": true,
		"inactive\n":     false,
		"failed\n":       false,
		"":               false,
	} {
		r := systemtest.New(t).On(showPoolRequest, system.Result{Stdout: []byte(out)}, nil)
		assert.Equal(t, want, poolRequestActive(r)(context.Background()), "%q", out)
		assert.Equal(t, []string{showPoolRequest}, r.Lines())
	}
}

// systemctl failing: treated as active, only the 7-minute rule applies.
func TestPoolSettings_ServiceActiveError(t *testing.T) {
	r := systemtest.New(t).On(showPoolRequest, system.Result{ExitCode: 1}, &system.ExitError{Cmd: "systemctl", Code: 1})
	assert.True(t, poolRequestActive(r)(context.Background()))
	r = systemtest.New(t).On(showPoolRequest, system.Result{}, errors.New("not found"))
	assert.True(t, poolRequestActive(r)(context.Background()))
}

func TestPoolSettings_Source(t *testing.T) {
	r := systemtest.New(t)
	src := newPoolSettingsSource(nil, "vps-prod.exemple.fr", r, nil)
	assert.Equal(t, "vps-prod.exemple.fr", src.Host)
	assert.Equal(t, system.Files{}, src.Files, "the real files")
	assert.NotNil(t, src.Now)
	assert.NotNil(t, src.Usage)
	assert.NotNil(t, src.ServiceActive)
	assert.Empty(t, r.Lines(), "no systemctl at construction")
}

// The pool mode is read from pgbouncer.ini at each call; missing file: unknown.
func TestPoolMode_ReadsIni(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	mode := poolMode(f)
	assert.Equal(t, "", mode())
	p := filepath.Join(root, poolersetup.IniPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("[databases]\n[pgbouncer]\npool_mode = transaction\n"), 0o644))
	assert.Equal(t, "transaction", mode())
	require.NoError(t, os.WriteFile(p, []byte("[databases]\n[pgbouncer]\npool_mode = session\n"), 0o644))
	assert.Equal(t, "session", mode())
}
