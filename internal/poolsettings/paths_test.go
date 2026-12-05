package poolsettings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/basalith/basalith/internal/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The English paths of the spec ("Files and folders of the server").
func TestPaths_English(t *testing.T) {
	assert.Equal(t, "/run/basalith/pool", TempDir)
	assert.Equal(t, "/run/basalith/pool/requests", SpoolDir)
	assert.Equal(t, "/var/lib/basalith/pool-result.json", ResultPath)
}

// The old pool-resultat.json is ignored: only pool-result.json is read.
func TestReadResult_IgnoresFrenchFile(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	require.NoError(t, WriteResult(f, Result{ID: testID, Source: SourceConsole, State: StateApplied}))
	require.NoError(t, os.Rename(filepath.Join(root, ResultPath), filepath.Join(root, "/var/lib/basalith/pool-resultat.json")))
	_, ok, err := ReadResult(f)
	require.NoError(t, err)
	assert.False(t, ok)
}

// TestReaders_AcceptOldFrenchText: a result message written in French by an
// older binary is plain text, read unchanged.
func TestReaders_AcceptOldFrenchText(t *testing.T) {
	t.Run("pool-result.json message", func(t *testing.T) {
		const fr = "Réglages appliqués : PgBouncer a redémarré en 2 s."
		root := t.TempDir()
		f := system.Files{Root: root}
		require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
		require.NoError(t, WriteResult(f, Result{ID: testID, Source: SourceConsole, State: StateApplied, Message: fr}))
		got, ok, err := ReadResult(f)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, fr, got.Message)
	})
}

// English fields and values of the spec ("API and console / root exchanges").
func TestJSON_English(t *testing.T) {
	assert.Equal(t, State("applied"), StateApplied)
	assert.Equal(t, State("refused"), StateRefused)
	assert.Equal(t, State("failed"), StateFailed)
	assert.Equal(t, State("running"), StateRunning)
	assert.Equal(t, State("interrupted"), StateInterrupted)
	assert.Equal(t, "command", SourceCommand)

	b, err := json.Marshal(Defaults())
	require.NoError(t, err)
	assert.JSONEq(t, `{"size":10,"reserve":5,"mode":"transaction","clients":1000,"maxConnections":100}`, string(b))

	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	v := Defaults()
	b, err = json.Marshal(Result{ID: testID, Source: SourceConsole, State: StateApplied, Before: &v, After: &v,
		DowntimeSeconds: 2, Started: at, At: at})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	for _, k := range []string{"before", "after", "downtimeSeconds", "startedAt"} {
		assert.Contains(t, m, k)
	}

	b, err = json.Marshal(Request{ID: testID, At: at, Want: v})
	require.NoError(t, err)
	m = nil
	require.NoError(t, json.Unmarshal(b, &m))
	assert.Contains(t, m, "values")
	assert.Contains(t, m, "digests")
}

// A result left in its French form (written by an older binary) reads
// as missing: neither success nor error.
func TestReadResult_FrenchFormIsNone(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	for _, state := range []string{"applique", "refuse", "echoue", "en-cours", ""} {
		old := `{"id":"` + testID + `","source":"commande","state":"` + state + `","message":"m","avant":{"taille":1},"debut":"2026-11-17T09:00:00Z"}`
		require.NoError(t, os.WriteFile(filepath.Join(root, ResultPath), []byte(old), 0o640))
		_, ok, err := ReadResult(f)
		require.NoError(t, err, state)
		assert.False(t, ok, state)
	}
}
