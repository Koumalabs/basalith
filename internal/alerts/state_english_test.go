package alerts

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The English keys and stages of the spec ("Data kept on the
// server").
func TestStages_English(t *testing.T) {
	assert.Equal(t, "14d", Stage14Days)
	assert.Equal(t, "3d", Stage3Days)
	assert.Equal(t, "expired", StageExpired)
	assert.Equal(t, "unreadable", StageUnreadable)
	assert.Equal(t, []string{"updates:installed:", "updates:failed:", "updates:blocked", "updates:security", "updates:reboot"}, updatesAttemptKeys)
}

// A state with the old French keys and stages is not converted any more:
// they are read as they are.
func TestLoadState_FrenchKeysNotConverted(t *testing.T) {
	f := testFiles(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, "/var/lib/basalith"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.Root, StatePath), []byte(`{"Version":3,
"Entries":{
  "maj:securite":{"Key":"maj:securite","Since":"2026-11-13T10:00:00Z"},
  "cert":{"Key":"cert","Stage":"14j","Since":"2026-11-13T10:00:00Z"}
},
"History":{"maj:securite":{"telegram":["2026-11-13T10:00:00Z"]}}}`), 0o600))
	st, err := LoadState(f)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"maj:securite", "cert"}, keysOf(st.Entries))
	assert.Equal(t, "maj:securite", st.Entries["maj:securite"].Key)
	assert.Equal(t, "14j", st.Entries["cert"].Stage)
	assert.Equal(t, []string{"maj:securite"}, keysOf(st.History))
}

func keysOf[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
