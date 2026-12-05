package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
)

type fakePool struct {
	report engine.PoolReport
	err    error
	calls  []string
}

func (f *fakePool) Pool(_ context.Context, name string) (engine.PoolReport, error) {
	f.calls = append(f.calls, name)
	return f.report, f.err
}

func newPoolEnv(t *testing.T) (*pEnv, *fakePool) {
	t.Helper()
	e := newPEnv(t)
	f := &fakePool{}
	e.srv.d.Pool = f
	e.h = e.srv.handler()
	return e, f
}

func TestPool_Get(t *testing.T) {
	e, f := newPoolEnv(t)
	open := 2
	f.report = engine.PoolReport{Port: 6543, TLS: true, Pooler: engine.PoolerLive{Reachable: false},
		Budget:   &engine.PoolBudget{Available: 97, Margin: 24, Bases: []engine.BudgetBase{}},
		Accounts: []engine.AccountConns{{Role: "app.stats", Kind: "account", Open: &open, Limit: 2, Reached: true}}}
	w := e.call("GET", "/api/v1/projects/app/pool", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{"app"}, f.calls)
	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, false, got["pooler"].(map[string]any)["reachable"])
	assert.EqualValues(t, 24, got["budget"].(map[string]any)["margin"])
	assert.EqualValues(t, 6543, got["port"])
	assert.Equal(t, true, got["tls"])
}

func TestPool_Errors(t *testing.T) {
	e, f := newPoolEnv(t)
	expectError(t, e.call("GET", "/api/v1/projects/Bad-Name/pool", ""), http.StatusBadRequest, codeInvalidName)
	assert.Empty(t, f.calls)

	f.err = fmt.Errorf("pool: %w", engine.ErrProjectNotFound)
	expectError(t, e.call("GET", "/api/v1/projects/absent/pool", ""), http.StatusNotFound, codeProjectNotFound)

	f.err = errBoom
	expectError(t, e.call("GET", "/api/v1/projects/app/pool", ""), http.StatusInternalServerError, codeInternal)

	// Sans session.
	expectError(t, e.do(newReq("GET", "/api/v1/projects/app/pool", "")), http.StatusUnauthorized, codeUnauthorized)
}

func TestPool_NoServiceNoRoute(t *testing.T) {
	e := newPEnv(t)
	expectError(t, e.call("GET", "/api/v1/projects/app/pool", ""), http.StatusNotFound, codeBadRequest)
}
