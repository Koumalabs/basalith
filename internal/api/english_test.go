package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/poolsettings"
)

// The English routes, codes and fields of the spec ("API and console
// / root exchanges"); the French routes no longer exist.
func TestEnglishAPI_CodesLiteral(t *testing.T) {
	assert.Equal(t, "invalid_request", codeAlertsInvalid)
	assert.Equal(t, "request_pending", codeAlertsPending)
	assert.Equal(t, "invalid_request", codePoolInvalid)
	assert.Equal(t, "settings_refused", codePoolRefused)
	assert.Equal(t, "request_pending", codePoolPending)
	assert.Equal(t, "request_pending", ErrPoolPending.Error())
	assert.Equal(t, "invalid_request", ErrPoolInvalid.Error())
}

func TestEnglishAPI_OldRoutesGone(t *testing.T) {
	e := newAlertsEnv(t)
	assert.Equal(t, http.StatusOK, e.call("GET", "/api/v1/server/alerts", "").Code)
	assert.Equal(t, http.StatusNotFound, e.call("GET", "/api/v1/server/alertes", "").Code)
	assert.Equal(t, http.StatusNotFound, e.call("POST", "/api/v1/server/alertes/demandes", `{"action":"test","channel":"discord"}`).Code)
	assert.Equal(t, http.StatusAccepted, e.call("POST", "/api/v1/server/alerts/requests", `{"action":"test","channel":"discord"}`).Code)

	inv, path := newInvEnv(t)
	writeSnap(t, path, time.Now())
	assert.Equal(t, http.StatusOK, inv.call("GET", "/api/v1/server/inventory", "").Code)
	assert.Equal(t, http.StatusOK, inv.call("GET", "/api/v1/server/inventory/logs/basalith-console.service", "").Code)
	assert.Equal(t, http.StatusNotFound, inv.call("GET", "/api/v1/server/inventaire", "").Code)
	assert.Equal(t, http.StatusNotFound, inv.call("GET", "/api/v1/server/inventaire/journaux/basalith-console.service", "").Code)

	m, _ := newUpdatesEnv(t)
	assert.Equal(t, http.StatusOK, m.call("GET", "/api/v1/server/updates", "").Code)
	assert.Equal(t, http.StatusNotFound, m.call("GET", "/api/v1/server/mises-a-jour", "").Code)
}

// The French actions and the "surveillance" field are refused.
func TestEnglishAPI_AlertsFrenchRefused(t *testing.T) {
	for _, body := range []string{
		`{"action":"tester","channel":"discord"}`,
		`{"action":"watch","surveillance":true}`,
		`{"action":"surveillance","watch":true}`,
	} {
		e := newAlertsEnv(t)
		expectError(t, e.call("POST", "/api/v1/server/alerts/requests", body), http.StatusBadRequest, "invalid_request")
	}
	e := newAlertsEnv(t)
	e.post(t, `{"action":"watch","watch":true}`)
	expectError(t, e.call("POST", "/api/v1/server/alerts/requests", `{"action":"test","channel":"discord"}`), http.StatusConflict, "request_pending")
}

// Pool body: values and digests; valeurs and empreintes are refused.
func TestEnglishAPI_PoolBody(t *testing.T) {
	e := newPSEnv(t)
	v := psCurrent
	v.PoolSize = 12
	fr, err := json.Marshal(map[string]any{
		"valeurs":    map[string]any{"taille": 12, "reserve": 5, "mode": "transaction", "clients": 1000, "maxConnexions": 100},
		"empreintes": psDigests, "restart": false,
	})
	require.NoError(t, err)
	expectError(t, e.call("POST", poolSettingsRoute, string(fr)), http.StatusBadRequest, "invalid_request")

	body := `{"values":{"size":12,"reserve":5,"mode":"transaction","clients":1000,"maxConnections":100},` +
		`"digests":{"pgbouncer":"` + psDigests.Ini + `","postgres":"` + psDigests.Postgres + `"},"restart":false}`
	e.post(t, body)
	expectError(t, e.call("POST", poolSettingsRoute, body), http.StatusConflict, "request_pending")

	big := strings.Replace(body, `"maxConnections":100`, `"maxConnections":101`, 1)
	e2 := newPSEnv(t)
	expectError(t, e2.call("POST", poolSettingsRoute, big), http.StatusBadRequest, "settings_refused")
}

// The last result returned by GET carries the English fields.
func TestEnglishAPI_PoolResultFields(t *testing.T) {
	e := newPSEnv(t)
	at := e.clock.now()
	before, after := psCurrent, psCurrent
	after.PoolSize = 12
	e.writeResult(t, poolsettings.Result{ID: strings.Repeat("a", 32), Source: poolsettings.SourceCommand,
		State: poolsettings.StateApplied, Before: &before, After: &after, DowntimeSeconds: 1.5, Started: at, At: at})
	w := e.call("GET", poolSettingsRoute, "")
	require.Equal(t, http.StatusOK, w.Code)
	var got struct {
		Last map[string]any `json:"last"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, "applied", got.Last["state"])
	assert.Equal(t, "command", got.Last["source"])
	assert.Equal(t, 1.5, got.Last["downtimeSeconds"])
	assert.Contains(t, got.Last, "startedAt")
	assert.Equal(t, float64(12), got.Last["after"].(map[string]any)["size"])
	assert.Equal(t, float64(100), got.Last["before"].(map[string]any)["maxConnections"])
	for _, k := range []string{"avant", "apres", "debut", "coupureSecondes"} {
		assert.NotContains(t, got.Last, k)
	}
}

// A result written by a previous binary (French fields and state) is not
// a result: neither a success shown nor an error.
func TestEnglishAPI_PoolFrenchResultIsNone(t *testing.T) {
	e := newPSEnv(t)
	old := `{"id":"` + strings.Repeat("a", 32) + `","source":"console","state":"applique","message":"ok",` +
		`"avant":{"taille":10},"apres":{"taille":12},"restart":false,"debut":"2026-11-17T08:59:00Z","at":"2026-11-17T08:59:00Z"}`
	require.NoError(t, os.WriteFile(filepath.Join(e.root, poolsettings.ResultPath), []byte(old), 0o640))
	got := e.get(t)
	assert.Nil(t, got.Last)
}

func TestEnglishAPI_AlertsFrenchResultIsNone(t *testing.T) {
	e := newAlertsEnv(t)
	old := `{"last":{"id":"abc","action":"configurer","channel":"discord","ok":true,"message":"Discord enregistré","at":"2026-11-16T08:00:00Z"},` +
		`"tests":{"discord":{"id":"abd","action":"tester","channel":"discord","ok":true,"message":"envoyé","at":"2026-11-16T08:00:00Z"}}}`
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "/var/lib/basalith/alerts-result.json"), []byte(old), 0o640))
	got := e.get(t)
	assert.Nil(t, got.Last)
	assert.Empty(t, got.Tests)
}

// The old French group ids are not special any more: the inventory is
// served as it is (it is regenerated every minute).
func TestEnglishAPI_InventoryFrenchGroupsServed(t *testing.T) {
	e, path := newInvEnv(t)
	s := inventory.Snapshot{At: time.Now(), Version: "v1", Config: []inventory.Group{{ID: "postgres"}, {ID: "serveur"}}}
	b, err := json.Marshal(s)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, b, 0o600))
	assert.Equal(t, http.StatusOK, e.call("GET", "/api/v1/server/inventory", "").Code)
}

// TestReaders_AcceptOldFrenchText: a journal line of the inventory written in
// French is plain text, served unchanged.
func TestReaders_AcceptOldFrenchText(t *testing.T) {
	t.Run("inventory journal line", func(t *testing.T) {
		const fr = "démarré : la console écoute sur 127.0.0.1"
		e, path := newInvEnv(t)
		s := inventory.Snapshot{At: time.Now(), Version: "v1",
			Services: []inventory.Service{{ID: "basalith-console.service", Label: "Console", Kind: "service", Present: true}},
			Logs:     map[string]inventory.Log{"basalith-console.service": {Lines: []inventory.LogLine{{At: "2026-11-14T10:00:00Z", Text: fr}}}}}
		b, err := json.Marshal(s)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, b, 0o600))
		w := e.call("GET", "/api/v1/server/inventory/logs/basalith-console.service", "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var got struct{ Lines []inventory.LogLine }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
		require.Len(t, got.Lines, 1)
		assert.Equal(t, fr, got.Lines[0].Text)
	})
}
