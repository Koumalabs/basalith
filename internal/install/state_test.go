package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
)

func TestState_MissingFileIsEmpty(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	s, err := Load(f, StatePath)
	require.NoError(t, err)
	assert.Equal(t, 1, s.Version)
	assert.Equal(t, 0, s.DoneCount())
	assert.False(t, s.IsDone(1))
}

func TestState_MarkDoneWritesExactFormat(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))

	s, err := Load(f, StatePath)
	require.NoError(t, err)
	// Inputs: copy for earlier versions, always written.
	s.Inputs = &StateInputs{Domain: "db.exemple.com", Email: "toi@exemple.com", AdminEmail: "toi@exemple.com", PoolerPort: 6432, UseTailscale: true}
	s.SettingsDigest = "abc123"
	at := time.Date(2026, 11, 11, 10, 0, 0, 0, time.FixedZone("CET", 3600))
	require.NoError(t, s.MarkDone(1, at))
	require.NoError(t, s.MarkDone(2, at.Add(time.Minute)))

	raw, err := os.ReadFile(filepath.Join(root, StatePath))
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, map[string]any{
		"version":        float64(1),
		"steps":          float64(9),
		"settingsDigest": "abc123",
		"inputs": map[string]any{
			"domain": "db.exemple.com", "email": "toi@exemple.com", "adminEmail": "toi@exemple.com",
			"poolerPort": float64(6432), "useTailscale": true,
		},
		"done": map[string]any{"1": "2026-11-11T09:00:00Z", "2": "2026-11-11T09:01:00Z"},
	}, got)

	st, err := os.Stat(filepath.Join(root, StatePath))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	again, err := Load(f, StatePath)
	require.NoError(t, err)
	assert.True(t, again.IsDone(1))
	assert.True(t, again.IsDone(2))
	assert.False(t, again.IsDone(3))
	assert.Equal(t, 2, again.DoneCount())
	assert.Equal(t, s.Inputs, again.Inputs)
	assert.Equal(t, "abc123", again.SettingsDigest)
}

func TestState_ReadsLegacyInputs(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, StatePath), []byte(`{"version":1,"inputs":{"domain":"db.exemple.com","email":"toi@exemple.com","adminEmail":"toi@exemple.com","poolerPort":7000,"useTailscale":true},"done":{"1":"2026-11-11T09:00:00Z"}}`), 0o600))
	s, err := Load(f, StatePath)
	require.NoError(t, err)
	require.NotNil(t, s.Inputs)
	assert.Equal(t, StateInputs{Domain: "db.exemple.com", Email: "toi@exemple.com", AdminEmail: "toi@exemple.com", PoolerPort: 7000, UseTailscale: true}, *s.Inputs)
	assert.Empty(t, s.SettingsDigest)

	require.NoError(t, s.Save())
	raw, err := os.ReadFile(filepath.Join(root, StatePath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"poolerPort": 7000`, "an earlier version reads it back")
}

func TestState_RejectsUnknownVersionAndGarbage(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	p := filepath.Join(root, StatePath)

	require.NoError(t, os.WriteFile(p, []byte(`{"version":2,"done":{}}`), 0o600))
	_, err := Load(f, StatePath)
	assert.Error(t, err)

	require.NoError(t, os.WriteFile(p, []byte(`not json`), 0o600))
	_, err = Load(f, StatePath)
	assert.Error(t, err)
}

// Installed: absent from earlier states (nil: unknown), written with stable
// keys once known.
func TestState_InstalledJSON(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	s, err := Load(f, StatePath)
	require.NoError(t, err)
	require.NoError(t, s.Save())
	raw, err := os.ReadFile(filepath.Join(root, StatePath))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "installed")

	s.Installed = &Installed{DockerPackages: []string{"docker.io"}, DockerSource: true, DockerKey: true, Packages: []string{"fail2ban"}, MemoryBase: 1 << 30}
	require.NoError(t, s.Save())
	raw, err = os.ReadFile(filepath.Join(root, StatePath))
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, map[string]any{
		"dockerPackages": []any{"docker.io"}, "dockerSource": true, "dockerKey": true,
		"packages": []any{"fail2ban"}, "memoryBase": float64(1 << 30),
	}, got["installed"])
	again, err := Load(f, StatePath)
	require.NoError(t, err)
	assert.Equal(t, s.Installed, again.Installed)
}
