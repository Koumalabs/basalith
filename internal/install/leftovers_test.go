package install

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
)

func TestFrenchLeftovers_None(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	got := FrenchLeftovers(f, func(string) bool { return false },
		map[string]string{"BASALITH_UPDATES_TIME": "03:00", "BASALITH_POOL_SIZE": "20"})
	assert.Empty(t, got)
}

func TestFrenchLeftovers_FileKeyUnit(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "/var/lib/basalith/inventaire.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(old), 0o755))
	require.NoError(t, os.WriteFile(old, []byte("{}"), 0o600))
	f := system.Files{Root: root}

	got := FrenchLeftovers(f,
		func(n string) bool { return n == "basalith-maj-auto.timer" },
		map[string]string{"BASALITH_MAJ_HEURE": "03:00", "BASALITH_POOL_SIZE": "20"})
	assert.Equal(t, []string{"/var/lib/basalith/inventaire.json", "BASALITH_MAJ_HEURE", "basalith-maj-auto.timer"}, got)
	assert.Equal(t, "This server still uses the French names of an older Basalith. Install the step-3 release first (see CHANGELOG.md), then this one. Found: /var/lib/basalith/inventaire.json, BASALITH_MAJ_HEURE, basalith-maj-auto.timer.",
		FrenchLeftoversMessage(got))
}

func TestHostFrenchLeftovers_ReadsRawKeysAndUnitFiles(t *testing.T) {
	root := t.TempDir()
	for p, c := range map[string]string{
		"/etc/basalith/basalith.conf":                    "BASALITH_POOL_TAILLE=20\n",
		"/etc/systemd/system/basalith-pool-demande.path": "x",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, p), []byte(c), 0o600))
	}
	assert.Equal(t, []string{"BASALITH_POOL_TAILLE", "basalith-pool-demande.path"}, HostFrenchLeftovers(system.Files{Root: root}))
	assert.Empty(t, HostFrenchLeftovers(system.Files{Root: t.TempDir()}))
}

// A malformed line must not hide a French key: the keys are scanned
// leniently, independent of the parser's strictness.
func TestHostFrenchLeftovers_InvalidConfStillReportsKeys(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "/etc/basalith/basalith.conf")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("# note\n BASALITH_MAJ_HEURE = 03:00\nBASALITH_POOL_SIZE='20'\nnot a pair\n; x=1\n"), 0o600))
	assert.Equal(t, []string{"BASALITH_MAJ_HEURE"}, HostFrenchLeftovers(system.Files{Root: root}))
}

// The old console request folders live on /run (tmpfs): they hold no state
// to convert and vanish at reboot, so a step-3 server that still has one,
// even with a request in it, passes the gate.
func TestHostFrenchLeftovers_IgnoresOldRequestFolders(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"/run/basalith/pool/demandes", "/run/basalith/alertes/demandes"} {
		p := filepath.Join(root, d, "req-1")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("{}"), 0o600))
	}
	assert.Empty(t, HostFrenchLeftovers(system.Files{Root: root}))
}

// writeHostFile writes content at the host path p under root.
func writeHostFile(t *testing.T, root, p, content string) {
	t.Helper()
	full := filepath.Join(root, p)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o711))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
}

// The copy kept by "uninstall --keep-data" is read by install only when
// basalith.conf is missing and Postgres data exist: only then is a French key
// in it reported (scanned leniently like basalith.conf). Otherwise install
// never reads it, so it does not block.
func TestHostFrenchLeftovers_ReportsKeysOfConfKeptOnlyWhenInstallReadsIt(t *testing.T) {
	root := t.TempDir()
	writeHostFile(t, root, ConfKeptPath, "BASALITH_POSTGRES_PASSWORD=x\nBASALITH_POOL_TAILLE=20\nnot a pair\n")

	// No Postgres data: install ignores the copy.
	assert.Empty(t, HostFrenchLeftovers(system.Files{Root: root}))

	// basalith.conf missing, Postgres data present: install would restore it.
	writeHostFile(t, root, "/var/lib/basalith/postgres/PG_VERSION", "16")
	assert.Equal(t, []string{"BASALITH_POOL_TAILLE"}, HostFrenchLeftovers(system.Files{Root: root}))

	// basalith.conf present: install reads it, not the copy.
	writeHostFile(t, root, "/etc/basalith/basalith.conf", "BASALITH_POOL_SIZE=20\n")
	assert.Empty(t, HostFrenchLeftovers(system.Files{Root: root}))
}
