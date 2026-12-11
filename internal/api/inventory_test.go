package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/inventory"
)

func newInvEnv(t *testing.T) (*pEnv, string) {
	t.Helper()
	e := newPEnv(t)
	path := filepath.Join(t.TempDir(), "inventory.json")
	e.srv.d.InventoryPath = path
	e.h = e.srv.handler()
	return e, path
}

func writeSnap(t *testing.T, path string, at time.Time) {
	t.Helper()
	s := inventory.Snapshot{
		At: at, Version: "v1", DurationMs: 12,
		Checks: []inventory.Check{}, Modules: []inventory.Module{}, Config: []inventory.Group{},
		Services: []inventory.Service{{ID: "basalith-console.service", Label: "Console", Kind: "service", Present: true}},
		Ports: &inventory.Ports{
			Mode: "nftables", Open: []inventory.Port{{Port: 443, Proto: "tcp", Program: "nginx", Origin: "kept open", Command: "sudo basalith firewall close 443/tcp"}},
			Docker: []inventory.Port{}, Blocked: []inventory.Port{},
		},
		Logs: map[string]inventory.Log{
			"basalith-console.service": {Lines: []inventory.LogLine{{At: "2026-11-14T10:00:00Z", Text: "started"}}, Filtered: true},
		},
	}
	b, err := json.Marshal(s)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, b, 0o600))
}

func TestInventory_OK(t *testing.T) {
	e, path := newInvEnv(t)
	writeSnap(t, path, time.Now().Add(-90*time.Second))
	w := e.call("GET", "/api/v1/server/inventory", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.NotContains(t, got, "logs")
	assert.GreaterOrEqual(t, got["ageSeconds"], float64(90))
	assert.Equal(t, "v1", got["version"])
	assert.Equal(t, map[string]any{
		"mode":        "nftables",
		"open":        []any{map[string]any{"port": float64(443), "proto": "tcp", "program": "nginx", "origin": "kept open", "command": "sudo basalith firewall close 443/tcp"}},
		"docker":      []any{},
		"blocked":     []any{},
		"note":        "",
		"noteCommand": "",
	}, got["ports"])
}

// An inventory without ports (failed reading, older binary): "ports" null.
func TestInventory_PortsNull(t *testing.T) {
	e, path := newInvEnv(t)
	require.NoError(t, os.WriteFile(path, []byte(`{"at":"2026-11-14T10:00:00Z","version":"v1"}`), 0o600))
	w := e.call("GET", "/api/v1/server/inventory", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"ports":null`)
}

func TestInventory_AgeNeverNegative(t *testing.T) {
	e, path := newInvEnv(t)
	writeSnap(t, path, time.Now().Add(time.Hour))
	w := e.call("GET", "/api/v1/server/inventory", "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"ageSeconds":0`)
}

func TestInventory_Missing(t *testing.T) {
	e, _ := newInvEnv(t)
	for _, p := range []string{"/api/v1/server/inventory", "/api/v1/server/inventory/logs/basalith-console.service"} {
		got := expectError(t, e.call("GET", p, ""), http.StatusNotFound, "not_found")
		assert.Equal(t, "No inventory yet", got.Error.Message)
	}
}

func TestInventory_Corrupt(t *testing.T) {
	e, path := newInvEnv(t)
	require.NoError(t, os.WriteFile(path, []byte(`{"version":"SECRET-CONTENT-42", oops`), 0o600))
	w := e.call("GET", "/api/v1/server/inventory", "")
	expectError(t, w, http.StatusInternalServerError, "internal")
	assert.NotContains(t, w.Body.String(), "SECRET-CONTENT-42")
	assert.Contains(t, e.log.String(), "step=inventory_read")
	assert.Contains(t, e.log.String(), `cause="unreadable content"`)
	assert.NotContains(t, e.log.String(), "SECRET-CONTENT-42")
}

func TestInventoryLog_OK(t *testing.T) {
	e, path := newInvEnv(t)
	at := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	writeSnap(t, path, at)
	w := e.call("GET", "/api/v1/server/inventory/logs/basalith-console.service", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got struct {
		ID       string
		Lines    []inventory.LogLine
		Filtered bool
		At       time.Time
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, "basalith-console.service", got.ID)
	assert.Equal(t, "started", got.Lines[0].Text)
	assert.True(t, got.Filtered)
	assert.True(t, at.Equal(got.At))
}

func TestInventoryLog_UnknownID(t *testing.T) {
	e, path := newInvEnv(t)
	writeSnap(t, path, time.Now())
	for _, id := range []string{"basalith-x.service", "..%2F..%2Fetc%2Fshadow", "x%00y"} {
		expectError(t, e.call("GET", "/api/v1/server/inventory/logs/"+id, ""), http.StatusNotFound, "not_found")
	}
}

func TestInventory_RequiresSession(t *testing.T) {
	e, path := newInvEnv(t)
	writeSnap(t, path, time.Now())
	for _, p := range []string{"/api/v1/server/inventory", "/api/v1/server/inventory/logs/basalith-console.service"} {
		w := e.do(newReq("GET", p, ""))
		assert.Equal(t, http.StatusUnauthorized, w.Code, p)
	}
}

func TestInventory_AbsentWithoutPath(t *testing.T) {
	e := newPEnv(t)
	w := e.call("GET", "/api/v1/server/inventory", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "Unknown route")
}

func TestInventory_TooBig(t *testing.T) {
	e, path := newInvEnv(t)
	big := bytes.Repeat([]byte("a"), inventory.MaxFileBytes+10)
	require.NoError(t, os.WriteFile(path, big, 0o600))
	w := e.call("GET", "/api/v1/server/inventory", "")
	expectError(t, w, http.StatusInternalServerError, "internal")
	assert.Contains(t, e.log.String(), "step=inventory_read")
	assert.Contains(t, e.log.String(), `cause="too big"`)
}

func TestInventory_NoDate(t *testing.T) {
	for _, body := range []string{"null", "{}"} {
		e, path := newInvEnv(t)
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		w := e.call("GET", "/api/v1/server/inventory", "")
		expectError(t, w, http.StatusInternalServerError, "internal")
		assert.Contains(t, e.log.String(), "step=inventory_read", body)
		assert.Contains(t, e.log.String(), `cause="unreadable content"`, body)
	}
}

func TestInventory_PermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	e, path := newInvEnv(t)
	writeSnap(t, path, time.Now())
	require.NoError(t, os.Chmod(path, 0))
	w := e.call("GET", "/api/v1/server/inventory", "")
	expectError(t, w, http.StatusInternalServerError, "internal")
	assert.Contains(t, e.log.String(), "step=inventory_read")
	assert.Contains(t, e.log.String(), "permission denied")
}
