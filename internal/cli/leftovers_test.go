package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/upgrade"
)

const frenchRefusal = "This server still uses the French names of an older Basalith. Install the step-3 release first (see CHANGELOG.md), then this one. Found: /var/lib/basalith/inventaire.json, BASALITH_MAJ_HEURE, basalith-maj-auto.timer.\n"

func frenchHost() []string {
	return []string{"/var/lib/basalith/inventaire.json", "BASALITH_MAJ_HEURE", "basalith-maj-auto.timer"}
}

func TestInstall_RefusesFrenchLeftovers(t *testing.T) {
	var out, errb bytes.Buffer
	built := false
	cmd := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader("solid-password\n"),
		IsRoot:          func() bool { return true },
		FrenchLeftovers: frenchHost,
		Install: func(chan<- install.Event) (InstallService, func(), error) {
			built = true
			return &fakeInstall{}, nil, nil
		},
		Lock: func(context.Context, time.Duration) (func(), error) { built = true; return func() {}, nil },
	})
	cmd.SetArgs([]string{"install", "--domain", "db.example.com", "--email", "you@example.com", "--yes"})
	code := Run(context.Background(), cmd)
	assert.Equal(t, 1, code)
	assert.Equal(t, frenchRefusal, errb.String())
	assert.Empty(t, out.String())
	assert.False(t, built, "no lock, no installer: nothing was touched")
}

func TestUpgradeApply_RefusesFrenchLeftovers(t *testing.T) {
	var out, errb bytes.Buffer
	built := false
	cmd := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader(""),
		IsRoot:          func() bool { return true },
		FrenchLeftovers: frenchHost,
		UpgradeApply: func(chan<- install.Event) (upgrade.ApplyDeps, func(), error) {
			built = true
			return upgrade.ApplyDeps{}, nil, nil
		},
		Health: func() (HealthService, error) { built = true; return nil, io.EOF },
	})
	cmd.SetArgs([]string{"upgrade", "apply"})
	code := Run(context.Background(), cmd)
	require.Equal(t, 1, code)
	assert.Equal(t, frenchRefusal, errb.String())
	assert.False(t, built, "no reconcile, no health check")
}

// Only the copy kept by "uninstall --keep-data" is left (no basalith.conf),
// next to Postgres data, with a French key: install would restore it, so it
// is refused before anything is touched.
func TestInstall_RefusesFrenchKeyOfConfKept(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, install.ConfKeptPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o711))
	require.NoError(t, os.WriteFile(p, []byte("BASALITH_POSTGRES_PASSWORD=x\nBASALITH_POOL_TAILLE=20\n"), 0o600))
	pg := filepath.Join(root, "/var/lib/basalith/postgres/PG_VERSION")
	require.NoError(t, os.MkdirAll(filepath.Dir(pg), 0o700))
	require.NoError(t, os.WriteFile(pg, []byte("16"), 0o600))
	var out, errb bytes.Buffer
	built := false
	cmd := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader("solid-password\n"),
		IsRoot:          func() bool { return true },
		FrenchLeftovers: func() []string { return install.HostFrenchLeftovers(system.Files{Root: root}) },
		Install: func(chan<- install.Event) (InstallService, func(), error) {
			built = true
			return &fakeInstall{}, nil, nil
		},
		Lock: func(context.Context, time.Duration) (func(), error) { built = true; return func() {}, nil },
	})
	cmd.SetArgs([]string{"install", "--domain", "db.example.com", "--email", "you@example.com", "--yes"})
	code := Run(context.Background(), cmd)
	assert.Equal(t, 1, code)
	assert.Equal(t, "This server still uses the French names of an older Basalith. Install the step-3 release first (see CHANGELOG.md), then this one. Found: BASALITH_POOL_TAILLE.\n", errb.String())
	assert.Empty(t, out.String())
	assert.False(t, built, "no lock, no installer: nothing was touched")
}
