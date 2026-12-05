package alerts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The English paths of the spec ("Files and folders of the server").
func TestPaths_English(t *testing.T) {
	assert.Equal(t, "/etc/basalith/alerts.conf", ConfPath)
	assert.Equal(t, "/var/lib/basalith/alerts-state.json", StatePath)
	assert.Equal(t, "/var/lib/basalith/alerts-state.lock", StateLockPath)
	assert.Equal(t, "/var/lib/basalith/alerts-result.json", ResultPath)
	assert.Equal(t, "/run/basalith/alerts", TempDir)
	assert.Equal(t, "/run/basalith/alerts/requests", SpoolDir)
}

func putFile(t *testing.T, root, p, data string, mode os.FileMode) {
	t.Helper()
	full := filepath.Join(root, p)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(data), mode))
	require.NoError(t, os.Chmod(full, mode))
}

// The readers read the English files only: the old French files are
// ignored.
func TestReaders_IgnoreFrenchFiles(t *testing.T) {
	f := testFiles(t)
	putFile(t, f.Root, "/etc/basalith/alertes.conf",
		"BASALITH_TELEGRAM_BOT_TOKEN=\"123456:ABC-def\"\nBASALITH_TELEGRAM_CHAT_ID=\"-100\"\n", 0o600)
	putFile(t, f.Root, "/var/lib/basalith/alertes-resultat.json", `{"last":{"id":"abc","action":"test","ok":true,"message":"m"}}`, 0o640)
	putFile(t, f.Root, "/var/lib/basalith/alertes-etat.json", `{"Version":3,"Entries":{"disque":{}}}`, 0o600)

	c, err := LoadChannels(f)
	require.NoError(t, err)
	assert.Equal(t, Channels{}, c)
	assert.Empty(t, ConfSecrets(f))

	r, err := ReadResult(f)
	require.NoError(t, err)
	assert.Nil(t, r.Last)

	st, err := LoadState(f)
	require.NoError(t, err)
	assert.Empty(t, st.Entries)
}

// The old French key of the API address, left in alerts.conf, is not read.
func TestChannels_FrenchAPIKeyIgnored(t *testing.T) {
	f := testFiles(t)
	putFile(t, f.Root, ConfPath, "BASALITH_ALERTES_API_URL=\"http://127.0.0.1:1\"\n", 0o600)
	c, err := LoadChannels(f)
	require.NoError(t, err)
	assert.Empty(t, c.APIURL)
}

// TestReaders_AcceptOldFrenchText: display-only text written in French by an
// older binary (a result message, an alert title) is read as plain text,
// unchanged and without error.
func TestReaders_AcceptOldFrenchText(t *testing.T) {
	const fr = "Message envoyé sur Discord : vérifie le salon « alertes »."
	t.Run("alerts-result.json message", func(t *testing.T) {
		f := testFiles(t)
		putFile(t, f.Root, ResultPath, `{"last":{"id":"abc","action":"test","channel":"discord","ok":true,"message":"`+fr+`"}}`, 0o640)
		r, err := ReadResult(f)
		require.NoError(t, err)
		require.NotNil(t, r.Last)
		assert.Equal(t, fr, r.Last.Message)
	})
	t.Run("alerts-state.json title", func(t *testing.T) {
		f := testFiles(t)
		putFile(t, f.Root, StatePath, `{"Version":3,"Entries":{"disk":{"Key":"disk","Title":"`+fr+`","Since":"2026-11-13T10:00:00Z"}}}`, 0o600)
		st, err := LoadState(f)
		require.NoError(t, err)
		require.Contains(t, st.Entries, "disk")
		assert.Equal(t, fr, st.Entries["disk"].Title)
	})
}

// English actions of the spec; the watch field is "watch".
func TestActions_English(t *testing.T) {
	assert.Equal(t, Action("configure"), ActConfigure)
	assert.Equal(t, Action("remove"), ActRemove)
	assert.Equal(t, Action("test"), ActTest)
	assert.Equal(t, Action("watch"), ActWatch)
	on := true
	b, err := json.Marshal(Request{ID: "a", Action: ActWatch, Watch: &on})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"watch":true`)
	assert.NotContains(t, string(b), "surveillance")
}

// A result written by an older binary (French actions) reads as
// missing, no error.
func TestReadResult_FrenchFormIsNone(t *testing.T) {
	f := testFiles(t)
	for _, old := range []string{
		`{"last":{"id":"abc","action":"configurer","channel":"discord","ok":true,"message":"m"}}`,
		`{"last":{"id":"abc","action":"test","ok":true,"message":"m"},"tests":{"discord":{"id":"abd","action":"tester","ok":true,"message":"m"}}}`,
	} {
		putFile(t, f.Root, ResultPath, old, 0o640)
		r, err := ReadResult(f)
		require.NoError(t, err)
		assert.Nil(t, r.Last, old)
		assert.Empty(t, r.Tests, old)
	}
}
