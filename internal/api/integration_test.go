package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/auth"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/explorer"
	"github.com/basalith/basalith/internal/hostinfo"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/testenv"
)

// engineServer adapts the engine to ServerService, with a fixed machine sample.
type engineServer struct{ *engine.Engine }

func (engineServer) Host(context.Context) (hostinfo.Snapshot, error) {
	cpu := 1.0
	return hostinfo.Snapshot{CPUPercent: &cpu, MemPercent: 2, DiskPercent: 3}, nil
}

func TestAPI_EndToEnd(t *testing.T) {
	stack := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	st, err := store.Open(ctx, stack.AdminDSN)
	require.NoError(t, err)
	defer st.Close()
	require.NoError(t, st.CreateAdmin(ctx, testEmail, testPassword))

	pooler := engine.NewPgBouncerPooler(stack.ProjectsFile, stack.PoolerAdminDSN, stack.BackendHost, stack.BackendPort)
	eng, err := engine.Open(ctx, stack.AdminDSN, engine.Secrets{AuthPassword: stack.AuthPassword, ExplorerPassword: stack.ExplorerPassword}, pooler, engine.Settings{
		PublicHost: stack.PoolerHost, PoolerPort: stack.PoolerPort, SSLMode: "disable",
		ICULocale: "en-US", BackendHost: stack.BackendHost, BackendPort: stack.BackendPort,
	})
	require.NoError(t, err)
	defer eng.Close()

	ts := httptest.NewUnstartedServer(nil)
	// The Host header of a client toward this server is its address: we allow it.
	ts.Config.Handler = New(Deps{
		Store: st, Projects: eng, Server: engineServer{eng}, Limiter: auth.NewLimiter(nil),
		Pool:         enginePool{eng},
		AllowedHosts: []string{ts.Listener.Addr().String()},
	})
	ts.Start()
	defer ts.Close()

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{Jar: jar}
	var csrf string
	do := func(method, path string, body any, out any) int {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, ts.URL+path, rd)
		require.NoError(t, err)
		if csrf != "" {
			req.Header.Set(csrfHeader, csrf)
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if out != nil && len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, out), string(raw))
		}
		return resp.StatusCode
	}

	// 1. sign-in
	var sess sessionBody
	require.Equal(t, 200, do("POST", "/api/v1/session", map[string]string{"email": testEmail, "password": testPassword}, &sess))
	csrf = sess.CSRFToken

	// 2. creation, then pgx connection with the returned password
	var created struct {
		Project    projectBody    `json:"project"`
		Connection connectionBody `json:"connection"`
	}
	require.Equal(t, 201, do("POST", "/api/v1/projects", map[string]string{"name": "e2e"}, &created))
	assert.Equal(t, "e2e", created.Project.Name)
	assert.True(t, created.Connection.PasswordShown)
	pgPing := func(url string) error {
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			return err
		}
		defer c.Close(ctx)
		return c.Ping(ctx)
	}
	require.NoError(t, pgPing(created.Connection.DatabaseURL))
	require.NoError(t, pgPing(created.Connection.DirectURL))

	// 3. list
	var list struct{ Projects []projectBody }
	require.Equal(t, 200, do("GET", "/api/v1/projects", nil, &list))
	_, found := findProject(list.Projects, "e2e")
	assert.True(t, found)

	// 4. connection without a password
	var conn connectionBody
	require.Equal(t, 200, do("GET", "/api/v1/projects/e2e/connection", nil, &conn))
	assert.Contains(t, conn.DatabaseURL, ":PASSWORD@")
	assert.False(t, conn.PasswordShown)

	// 5. regeneration: the new password works
	var reset connectionBody
	require.Equal(t, 200, do("POST", "/api/v1/projects/e2e/reset-password", nil, &reset))
	assert.True(t, reset.PasswordShown)
	assert.NotEqual(t, created.Connection.DatabaseURL, reset.DatabaseURL)
	require.NoError(t, pgPing(reset.DatabaseURL))
	require.NoError(t, pgPing(reset.DirectURL))
	assert.Error(t, pgPing(created.Connection.DatabaseURL))

	var srv serverBody
	require.Equal(t, 200, do("GET", "/api/v1/server", nil, &srv))
	assert.NotEmpty(t, srv.PostgresVersion)
	require.NotNil(t, srv.CPUPercent)

	// 5 bis. connection pool, PgBouncer really reached
	var pool engine.PoolReport
	require.Equal(t, 200, do("GET", "/api/v1/projects/e2e/pool", nil, &pool))
	assert.True(t, pool.Pooler.Reachable)
	require.NotNil(t, pool.Budget)
	assert.Equal(t, "e2e", pool.Accounts[0].Role)
	assert.Equal(t, 404, do("GET", "/api/v1/projects/absent/pool", nil, nil))

	// 6. deletion
	require.Equal(t, 204, do("DELETE", "/api/v1/projects/e2e", map[string]string{"confirm": "e2e"}, nil))
	assert.Equal(t, 404, do("GET", "/api/v1/projects/e2e", nil, nil))
}

// TestExplorerAPI_RealPostgres: from the HTTP session to Postgres, with the real explorer.
func TestExplorerAPI_RealPostgres(t *testing.T) {
	stack := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	st, err := store.Open(ctx, stack.AdminDSN)
	require.NoError(t, err)
	defer st.Close()
	require.NoError(t, st.CreateAdmin(ctx, testEmail, testPassword))

	pooler := engine.NewPgBouncerPooler(stack.ProjectsFile, stack.PoolerAdminDSN, stack.BackendHost, stack.BackendPort)
	eng, err := engine.Open(ctx, stack.AdminDSN, engine.Secrets{AuthPassword: stack.AuthPassword, ExplorerPassword: stack.ExplorerPassword}, pooler, engine.Settings{
		PublicHost: stack.PoolerHost, PoolerPort: stack.PoolerPort, SSLMode: "disable",
		ICULocale: "en-US", BackendHost: stack.BackendHost, BackendPort: stack.BackendPort,
	})
	require.NoError(t, err)
	defer eng.Close()
	_, err = eng.Create(ctx, "app", engine.CreateOptions{})
	require.NoError(t, err)

	ts := httptest.NewUnstartedServer(nil)
	ts.Config.Handler = New(Deps{
		Store: st, Projects: eng, Server: engineServer{eng}, Limiter: auth.NewLimiter(nil),
		AllowedHosts: []string{ts.Listener.Addr().String()}, Explorer: explorer.New(eng),
	})
	ts.Start()
	defer ts.Close()

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{Jar: jar}
	var csrf string
	do := func(method, path string, body any, out any) int {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, ts.URL+path, rd)
		require.NoError(t, err)
		if csrf != "" {
			req.Header.Set(csrfHeader, csrf)
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if out != nil && len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, out), string(raw))
		}
		return resp.StatusCode
	}
	const db = "/api/v1/projects/app/db"

	require.Equal(t, 401, do("GET", db+"/schemas", nil, nil))
	var sess sessionBody
	require.Equal(t, 200, do("POST", "/api/v1/session", map[string]string{"email": testEmail, "password": testPassword}, &sess))
	csrf = sess.CSRFToken

	// The editor creates the table; a SQL error from the editor stays a 200.
	var run struct {
		Results []struct {
			Command string
			Rows    [][]*string
		}
		Error *struct{ Code string }
	}
	require.Equal(t, 200, do("POST", db+"/query", map[string]string{
		"sql": `CREATE TABLE "Order Items" (id serial PRIMARY KEY, note text, qty int NOT NULL DEFAULT 1);
		        INSERT INTO "Order Items"(note) VALUES ('a'), (NULL), ('');
		        SELECT count(*) FROM "Order Items"`,
	}, &run))
	require.Nil(t, run.Error)
	require.Len(t, run.Results, 3)
	assert.Equal(t, "3", *run.Results[2].Rows[0][0])

	run.Error = nil
	require.Equal(t, 200, do("POST", db+"/query", map[string]string{"sql": "SELECT * FROM missing"}, &run))
	require.NotNil(t, run.Error)
	assert.Equal(t, "42P01", run.Error.Code)

	var schemas struct{ Schemas []string }
	require.Equal(t, 200, do("GET", db+"/schemas", nil, &schemas))
	assert.Contains(t, schemas.Schemas, "public")

	var tables struct{ Tables []struct{ Name string } }
	require.Equal(t, 200, do("GET", db+"/tables?schema=public", nil, &tables))
	require.Len(t, tables.Tables, 1)
	assert.Equal(t, "Order Items", tables.Tables[0].Name)

	var structure explorer.Structure
	require.Equal(t, 200, do("GET", db+"/tables/public/Order%20Items/structure", nil, &structure))
	assert.Equal(t, []string{"id"}, structure.PrimaryKey)

	var cat explorer.Catalog
	require.Equal(t, 200, do("GET", db+"/catalog", nil, &cat))
	assert.NotEmpty(t, cat.Schemas)

	var rel explorer.Relations
	require.Equal(t, 200, do("GET", db+"/relations", nil, &rel))
	require.Len(t, rel.Tables, 1)
	assert.Equal(t, "Order Items", rel.Tables[0].Name)

	var ixs explorer.IndexList
	require.Equal(t, 200, do("GET", db+"/indexes", nil, &ixs))
	assert.NotEmpty(t, ixs.Indexes)

	for _, path := range []string{"/functions", "/triggers", "/types", "/extensions"} {
		var v map[string]any
		require.Equal(t, 200, do("GET", db+path, nil, &v), path)
	}

	rows := db + "/tables/public/Order%20Items/rows"
	var page struct {
		Rows  [][]*string
		Total int64
		Key   []string
	}
	require.Equal(t, 200, do("POST", rows+"/query", map[string]any{
		"sort": []map[string]any{{"column": "id"}},
	}, &page))
	require.Len(t, page.Rows, 3)
	assert.Equal(t, int64(3), page.Total)
	assert.Nil(t, page.Rows[1][1], "NULL")
	require.NotNil(t, page.Rows[2][1])
	assert.Equal(t, "", *page.Rows[2][1], "empty string")

	// Insert: null, empty, DEFAULT.
	var ins struct{ Row []*string }
	require.Equal(t, 200, do("POST", rows, map[string]any{"values": map[string]any{
		"note": "", "qty": map[string]bool{"default": true},
	}}, &ins))
	require.Len(t, ins.Row, 3)
	assert.Equal(t, "", *ins.Row[1])
	assert.Equal(t, "1", *ins.Row[2])

	// Update: NULL, then a row that has gone.
	var upd struct{ Row []*string }
	require.Equal(t, 200, do("PATCH", rows, map[string]any{
		"key": map[string]string{"id": *ins.Row[0]}, "set": map[string]any{"note": nil},
	}, &upd))
	assert.Nil(t, upd.Row[1])
	var apiErr apiError
	require.Equal(t, 409, do("PATCH", rows, map[string]any{
		"key": map[string]string{"id": "999"}, "set": map[string]any{"note": "x"},
	}, &apiErr))
	assert.Equal(t, "row_gone", apiErr.Error.Code)

	// NULL in a NOT NULL column (23502): 409.
	apiErr = apiError{}
	require.Equal(t, 409, do("PATCH", rows, map[string]any{
		"key": map[string]string{"id": *ins.Row[0]}, "set": map[string]any{"qty": nil},
	}, &apiErr), apiErr.Error.Message)
	// Duplicate primary key: constraint violated (409).
	apiErr = apiError{}
	require.Equal(t, 409, do("PATCH", rows, map[string]any{
		"key": map[string]string{"id": *ins.Row[0]}, "set": map[string]any{"id": "1"},
	}, &apiErr), apiErr.Error.Message)
	assert.Equal(t, "constraint_violation", apiErr.Error.Code)

	// Unknown table or project: 404; invalid filter: 400.
	apiErr = apiError{}
	require.Equal(t, 404, do("POST", db+"/tables/public/missing/rows/query", map[string]any{}, &apiErr))
	assert.Equal(t, 404, do("GET", "/api/v1/projects/unknown/db/schemas", nil, nil))
	assert.Equal(t, 400, do("POST", rows+"/query", map[string]any{
		"filters": []map[string]any{{"column": "missing", "op": "eq", "value": "1"}},
	}, nil))

	// Deletion.
	var del struct{ Deleted int }
	require.Equal(t, 200, do("DELETE", rows, map[string]any{"keys": []map[string]string{{"id": *ins.Row[0]}}}, &del))
	assert.Equal(t, 1, del.Deleted)
}

// enginePool: the engine behind PoolService, with the default settings
// of poolersetup (what the installer writes).
type enginePool struct{ *engine.Engine }

func (p enginePool) Pool(ctx context.Context, name string) (engine.PoolReport, error) {
	return p.Engine.Pool(ctx, name, func() engine.PoolConfig {
		return engine.PoolConfig{Read: true, Mode: "transaction", PoolSize: 10, ReservePoolSize: 5, ReserveTimeoutSeconds: 5, MaxClientConn: 1000}
	})
}
