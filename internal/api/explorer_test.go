package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/explorer"
)

// fakeExplorer records the calls and returns what it was prepared with.
type fakeExplorer struct {
	err error // returned by all the methods

	calls    []string
	project  string
	rowsQ    explorer.RowsQuery
	values   map[string]explorer.Value
	key      map[string]string
	set      map[string]explorer.Value
	keys     []map[string]string
	sql      string
	ctx      context.Context
	runRes   explorer.RunResult
	schemaIn string
}

func (f *fakeExplorer) note(name, project string, ctx context.Context) {
	f.calls = append(f.calls, name)
	f.project, f.ctx = project, ctx
}

func (f *fakeExplorer) Schemas(ctx context.Context, p string) (explorer.SchemaList, error) {
	f.note("Schemas", p, ctx)
	return explorer.SchemaList{Schemas: []string{"public"}, Truncated: true}, f.err
}

func (f *fakeExplorer) Tables(ctx context.Context, p, schema string) (explorer.TableList, error) {
	f.note("Tables", p, ctx)
	f.schemaIn = schema
	return explorer.TableList{Tables: []explorer.Table{{Name: "t", Kind: "table"}}, Truncated: true}, f.err
}

func (f *fakeExplorer) Structure(ctx context.Context, p, schema, table string) (explorer.Structure, error) {
	f.note("Structure", p, ctx)
	return explorer.Structure{PrimaryKey: []string{"id"}}, f.err
}

func (f *fakeExplorer) Catalog(ctx context.Context, p string) (explorer.Catalog, error) {
	f.note("Catalog", p, ctx)
	return explorer.Catalog{}, f.err
}

func (f *fakeExplorer) Relations(ctx context.Context, p string) (explorer.Relations, error) {
	f.note("Relations", p, ctx)
	return explorer.Relations{}, f.err
}

func (f *fakeExplorer) Indexes(ctx context.Context, p string) (explorer.IndexList, error) {
	f.note("Indexes", p, ctx)
	return explorer.IndexList{}, f.err
}

func (f *fakeExplorer) Functions(ctx context.Context, p string) (explorer.FunctionList, error) {
	f.note("Functions", p, ctx)
	return explorer.FunctionList{}, f.err
}

func (f *fakeExplorer) Triggers(ctx context.Context, p string) (explorer.TriggerList, error) {
	f.note("Triggers", p, ctx)
	return explorer.TriggerList{}, f.err
}

func (f *fakeExplorer) Types(ctx context.Context, p string) (explorer.TypeList, error) {
	f.note("Types", p, ctx)
	return explorer.TypeList{}, f.err
}

func (f *fakeExplorer) Extensions(ctx context.Context, p string) (explorer.ExtensionList, error) {
	f.note("Extensions", p, ctx)
	return explorer.ExtensionList{}, f.err
}

func (f *fakeExplorer) Rows(ctx context.Context, p, schema, table string, q explorer.RowsQuery) (explorer.RowsResult, error) {
	f.note("Rows", p, ctx)
	f.rowsQ = q
	return explorer.RowsResult{Total: -1}, f.err
}

func (f *fakeExplorer) Insert(ctx context.Context, p, schema, table string, v map[string]explorer.Value) ([]*string, []bool, error) {
	f.note("Insert", p, ctx)
	f.values = v
	return []*string{}, nil, f.err
}

func (f *fakeExplorer) Update(ctx context.Context, p, schema, table string, key map[string]string, set map[string]explorer.Value) ([]*string, []bool, error) {
	f.note("Update", p, ctx)
	f.key, f.set = key, set
	return []*string{}, nil, f.err
}

func (f *fakeExplorer) Delete(ctx context.Context, p, schema, table string, keys []map[string]string) (int64, error) {
	f.note("Delete", p, ctx)
	f.keys = keys
	return int64(len(keys)), f.err
}

func (f *fakeExplorer) Run(ctx context.Context, p, sql string) (explorer.RunResult, error) {
	f.note("Run", p, ctx)
	f.sql = sql
	return f.runRes, f.err
}

type exEnv struct {
	*testEnv
	fx     *fakeExplorer
	cookie *http.Cookie
	csrf   string
}

func newExEnv(t *testing.T) *exEnv {
	t.Helper()
	e := newEnv(t)
	fx := &fakeExplorer{}
	e.srv.d.Explorer = fx
	e.h = e.srv.handler()
	c, csrf := e.login(t)
	return &exEnv{testEnv: e, fx: fx, cookie: c, csrf: csrf}
}

func (e *exEnv) call(method, path, body string) *httptest.ResponseRecorder {
	r := newReq(method, path, body)
	r.AddCookie(e.cookie)
	if !safeMethod(method) {
		r.Header.Set(csrfHeader, e.csrf)
	}
	return e.do(r)
}

const dbBase = "/api/v1/projects/app/db"

var explorerRoutes = []struct{ method, path, body string }{
	{"GET", dbBase + "/schemas", ""},
	{"GET", dbBase + "/tables?schema=public", ""},
	{"GET", dbBase + "/catalog", ""},
	{"GET", dbBase + "/relations", ""},
	{"GET", dbBase + "/indexes", ""},
	{"GET", dbBase + "/functions", ""},
	{"GET", dbBase + "/triggers", ""},
	{"GET", dbBase + "/types", ""},
	{"GET", dbBase + "/extensions", ""},
	{"GET", dbBase + "/tables/public/t/structure", ""},
	{"POST", dbBase + "/tables/public/t/rows/query", `{}`},
	{"POST", dbBase + "/tables/public/t/rows", `{"values":{"a":"1"}}`},
	{"PATCH", dbBase + "/tables/public/t/rows", `{"key":{"id":"1"},"set":{"a":"2"}}`},
	{"DELETE", dbBase + "/tables/public/t/rows", `{"keys":[{"id":"1"}]}`},
	{"POST", dbBase + "/query", `{"sql":"SELECT 1"}`},
}

func TestExplorerAPI_RequiresSessionAndCSRF(t *testing.T) {
	e := newExEnv(t)
	for i, rt := range explorerRoutes {
		name := rt.method + " " + rt.path

		w := e.do(newReq(rt.method, rt.path, rt.body))
		expectError(t, w, http.StatusUnauthorized, codeUnauthorized)

		if !safeMethod(rt.method) {
			r := newReq(rt.method, rt.path, rt.body)
			r.AddCookie(e.cookie)
			expectError(t, e.do(r), http.StatusForbidden, codeCSRF)
			r.Header.Set(csrfHeader, "fake")
			expectError(t, e.do(r), http.StatusForbidden, codeCSRF)
		}
		assert.Len(t, e.fx.calls, i, name)

		w = e.call(rt.method, rt.path, rt.body)
		assert.Equal(t, http.StatusOK, w.Code, name+": "+w.Body.String())
	}
	assert.Len(t, e.fx.calls, len(explorerRoutes))
}

func TestExplorerAPI_PollDoesNotTouchSession(t *testing.T) {
	e := newExEnv(t)
	r := newReq("GET", dbBase+"/schemas", "")
	r.AddCookie(e.cookie)
	r.Header.Set(pollHeader, "1")
	require.Equal(t, http.StatusOK, e.do(r).Code)
	assert.False(t, e.store.lastTouch())
}

func TestExplorerAPI_ErrorMapping(t *testing.T) {
	failure := func(code string) error {
		return &explorer.Failure{Code: code, Err: errors.New("editing the row: constraint violated, check the values")}
	}
	cases := []struct {
		name    string
		err     error
		status  int
		code    string
		message string // expected substring, empty: no check
	}{
		{"not found", explorer.ErrNotFound, 404, "not_found", "not found"},
		{"unknown project", fmt.Errorf("x: %w", engine.ErrProjectNotFound), 404, codeProjectNotFound, "No project app"},
		{"not a project", engine.ErrNotAProject, 403, codeNotAProject, ""},
		{"bad query", fmt.Errorf("%w: column x does not exist, pick another", explorer.ErrBadQuery), 400, codeBadRequest, "column x does not exist, pick another"},
		{"read only", fmt.Errorf("%w: id", explorer.ErrReadOnlyColumn), 400, "read_only_column", ""},
		{"no pk", explorer.ErrNoPrimaryKey, 400, "no_primary_key", "primary key"},
		{"row gone", explorer.ErrRowGone, 409, "row_gone", "This row no longer exists: refresh the grid."},
		{"not unique", explorer.ErrNotUnique, 409, "not_unique", ""},
		{"unique constraint", failure("23505"), 409, "constraint_violation", "constraint violated"},
		{"uniqueness described as invalid query", &explorer.Failure{Code: "23505", Err: fmt.Errorf("%w: the uniqueness constraint %q refuses this value, enter a different value", explorer.ErrBadQuery, "t_pkey")},
			409, "constraint_violation", "the uniqueness constraint \"t_pkey\" refuses"},
		{"invalid value (class 22)", &explorer.Failure{Code: "22P02", Err: fmt.Errorf("%w: invalid value, fix it", explorer.ErrBadQuery)}, 400, codeBadRequest, "invalid value, fix it"},
		{"check constraint", failure("23514"), 409, "constraint_violation", ""},
		{"explorer busy", explorer.ErrBusy, 429, "explorer_busy", "Too many explorer queries are running on this project (10 at most). Wait for one to finish, or stop it, then try again."},
		{"Postgres full", explorer.ErrServerFull, 503, "server_full", "Postgres has reached its maximum number of connections (max_connections): no new connection is possible for now. Check the server page, or close connections from your applications, then try again."},
		{"timeout", failure("57014"), 504, "timeout", ""},
		{"rights", failure("42501"), 403, "forbidden", ""},
		{"other SQLSTATE", failure("XX000"), 500, codeDatabase, "constraint violated"},
		{"unknown", errors.New("boom"), 500, codeInternal, msgInternal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newExEnv(t)
			e.fx.err = c.err
			w := e.call("POST", dbBase+"/tables/public/t/rows/query", `{"limit":10}`)
			got := expectError(t, w, c.status, c.code)
			if c.message != "" {
				assert.Contains(t, got.Error.Message, c.message)
			}
			assert.NotContains(t, got.Error.Message, "invalid query: ")
		})
	}

	// The console receives the explorer's message without the "invalid query: "
	// prefix that ErrBadQuery adds when it wraps the details.
	t.Run("bad query message without prefix", func(t *testing.T) {
		e := newExEnv(t)
		e.fx.err = fmt.Errorf("%w: %s", explorer.ErrBadQuery, "column x does not exist, pick another")
		w := e.call("POST", dbBase+"/tables/public/t/rows/query", `{"limit":10}`)
		got := expectError(t, w, 400, codeBadRequest)
		assert.Equal(t, "column x does not exist, pick another", got.Error.Message)
		assert.Equal(t, "invalid query: ", badQueryPrefix)
	})
	t.Run("catalog: timeout", func(t *testing.T) {
		e := newExEnv(t)
		e.fx.err = failure("57014")
		expectError(t, e.call("GET", dbBase+"/catalog", ""), 504, codeTimeout)
	})
	t.Run("invalid project name", func(t *testing.T) {
		e := newExEnv(t)
		expectError(t, e.call("GET", "/api/v1/projects/BASALITH!/db/schemas", ""), 400, codeInvalidName)
		assert.Empty(t, e.fx.calls)
	})
	t.Run("client gone", func(t *testing.T) {
		e := newExEnv(t)
		e.fx.err = fmt.Errorf("reading: %w", context.Canceled)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := newReq("POST", dbBase+"/query", `{"sql":"SELECT 1"}`).WithContext(ctx)
		r.AddCookie(e.cookie)
		r.Header.Set(csrfHeader, e.csrf)
		assert.Equal(t, 499, e.do(r).Code)
		assert.NotContains(t, e.log.String(), "level=ERROR")
	})
}

func TestExplorerAPI_BadInput(t *testing.T) {
	e := newExEnv(t)
	for name, rt := range map[string]struct{ method, path, body string }{
		"broken json":           {"POST", dbBase + "/query", `{"sql":`},
		"unknown field":         {"POST", dbBase + "/query", `{"sql":"x","other":1}`},
		"unknown filter":        {"POST", dbBase + "/tables/public/t/rows/query", `{"bogus":1}`},
		"numeric value":         {"POST", dbBase + "/tables/public/t/rows", `{"values":{"a":42}}`},
		"default false":         {"POST", dbBase + "/tables/public/t/rows", `{"values":{"a":{"default":false}}}`},
		"unknown object":        {"POST", dbBase + "/tables/public/t/rows", `{"values":{"a":{"x":1}}}`},
		"tables without schema": {"GET", dbBase + "/tables", ""},
		"non-text key":          {"PATCH", dbBase + "/tables/public/t/rows", `{"key":{"id":1},"set":{}}`},
		"deletion without key":  {"DELETE", dbBase + "/tables/public/t/rows", `{"keys":[]}`},
	} {
		t.Run(name, func(t *testing.T) {
			expectError(t, e.call(rt.method, rt.path, rt.body), 400, codeBadRequest)
		})
	}
	assert.Empty(t, e.fx.calls)
}

func TestExplorerAPI_BodyLimit(t *testing.T) {
	e := newExEnv(t)
	big := `{"sql":"` + strings.Repeat("a", 1<<20) + `"}`
	expectError(t, e.call("POST", dbBase+"/query", big), http.StatusRequestEntityTooLarge, "body_too_large")
	assert.Empty(t, e.fx.calls)

	// A 200 KB text fits within the limit, well beyond the 64 KB of the other routes.
	ok := `{"sql":"` + strings.Repeat("a", 200<<10) + `"}`
	require.Equal(t, 200, e.call("POST", dbBase+"/query", ok).Code)
	assert.Len(t, e.fx.sql, 200<<10)

	// Routes outside the explorer keep their limit.
	w := e.call("POST", "/api/v1/projects", `{"name":"`+strings.Repeat("a", 100<<10)+`"}`)
	assert.Equal(t, 400, w.Code)
	assert.Equal(t, 1, len(e.fx.calls))
}

func TestExplorerAPI_LogsNoSQLNorValues(t *testing.T) {
	const secret = "SENTINELLE-7f3a"
	e := newExEnv(t)
	e.fx.runRes = explorer.RunResult{
		Results: []explorer.StatementResult{{Command: "SELECT", Rows: [][]*string{{ptr(secret)}}}},
		Error:   &explorer.SQLError{Message: "syntax error near " + secret, Code: "42601"},
	}
	e.fx.err = nil

	e.call("POST", dbBase+"/query", `{"sql":"SELECT '`+secret+`'"}`)
	e.call("POST", dbBase+"/tables/public/t/rows/query",
		`{"filters":[{"column":"a","op":"eq","value":"`+secret+`"}]}`)
	e.call("POST", dbBase+"/tables/public/t/rows", `{"values":{"a":"`+secret+`"}}`)
	e.fx.err = &explorer.Failure{Code: "23505", Err: errors.New("adding the row: duplicate, change the value")}
	e.call("PATCH", dbBase+"/tables/public/t/rows", `{"key":{"id":"`+secret+`"},"set":{"a":"`+secret+`"}}`)
	e.call("DELETE", dbBase+"/tables/public/t/rows", `{"keys":[{"id":"`+secret+`"}]}`)
	e.fx.err = errors.New("boom")
	e.call("POST", dbBase+"/query", `{"sql":"SELECT '`+secret+`'"}`)

	logs := e.log.String()
	assert.NotContains(t, logs, secret)
	assert.NotContains(t, logs, "SELECT")
	assert.Contains(t, logs, "sqlstate=42601")
	assert.Contains(t, logs, "sqlstate=23505")
	assert.Contains(t, logs, "project=app")
	assert.Contains(t, logs, "duration=")
	assert.Contains(t, logs, "POST /api/v1/projects/{name}/db/query")
}

func ptr(s string) *string { return &s }

func TestExplorerAPI_ValueEncoding(t *testing.T) {
	e := newExEnv(t)
	body := `{"values":{"n":null,"empty":"","text":"a","d":{"default":true}}}`
	require.Equal(t, 200, e.call("POST", dbBase+"/tables/public/t/rows", body).Code)
	v := e.fx.values
	require.Len(t, v, 4)
	assert.Equal(t, explorer.Value{}, v["n"])
	assert.Equal(t, explorer.Value{Text: ptr("")}, v["empty"])
	assert.Equal(t, explorer.Value{Text: ptr("a")}, v["text"])
	assert.Equal(t, explorer.Value{Default: true}, v["d"])

	body = `{"key":{"id":"7"},"set":{"n":null,"d":{"default":true},"empty":""}}`
	require.Equal(t, 200, e.call("PATCH", dbBase+"/tables/public/t/rows", body).Code)
	assert.Equal(t, map[string]string{"id": "7"}, e.fx.key)
	assert.Equal(t, explorer.Value{}, e.fx.set["n"])
	assert.Equal(t, explorer.Value{Default: true}, e.fx.set["d"])
	assert.Equal(t, explorer.Value{Text: ptr("")}, e.fx.set["empty"])
}

func TestExplorerAPI_ArgumentsAndShapes(t *testing.T) {
	e := newExEnv(t)

	w := e.call("GET", dbBase+"/tables?schema=public", "")
	assert.JSONEq(t, `{"tables":[{"name":"t","kind":"table","rowsEstimate":0,"sizeBytes":0}],"truncated":true}`, w.Body.String())
	assert.Equal(t, "public", e.fx.schemaIn)
	assert.Equal(t, "app", e.fx.project)

	// Limit absent: 100 by default; a given Limit is passed on as is.
	e.call("POST", dbBase+"/tables/public/t/rows/query", `{}`)
	assert.Equal(t, 100, e.fx.rowsQ.Limit)
	e.call("POST", dbBase+"/tables/public/t/rows/query",
		`{"filters":[{"column":"a","op":"is_null"}],"sort":[{"column":"a","desc":true}],"limit":500,"offset":20}`)
	assert.Equal(t, explorer.RowsQuery{
		Filters: []explorer.Filter{{Column: "a", Op: "is_null"}},
		Sort:    []explorer.Sort{{Column: "a", Desc: true}}, Limit: 500, Offset: 20,
	}, e.fx.rowsQ)

	assert.JSONEq(t, `{"schemas":["public"],"truncated":true}`, e.call("GET", dbBase+"/schemas", "").Body.String())
	assert.JSONEq(t, `{"row":[],"truncated":[]}`, e.call("POST", dbBase+"/tables/public/t/rows", `{"values":{}}`).Body.String())
	w = e.call("DELETE", dbBase+"/tables/public/t/rows", `{"keys":[{"id":"1"},{"id":"2"}]}`)
	assert.JSONEq(t, `{"deleted":2}`, w.Body.String())
}

// A client that leaves cancels the request, hence the SQL query.
func TestExplorerAPI_RunUsesRequestContext(t *testing.T) {
	e := newExEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	r := newReq("POST", dbBase+"/query", `{"sql":"SELECT 1"}`).WithContext(ctx)
	r.AddCookie(e.cookie)
	r.Header.Set(csrfHeader, e.csrf)
	e.do(r)
	require.NotNil(t, e.fx.ctx)
	assert.NoError(t, e.fx.ctx.Err())
	cancel()
	assert.Error(t, e.fx.ctx.Err())
}

func TestExplorerAPI_RunSQLErrorIs200(t *testing.T) {
	e := newExEnv(t)
	e.fx.runRes = explorer.RunResult{Error: &explorer.SQLError{Message: "oops", Code: "42P01"}, Truncated: true}
	w := e.call("POST", dbBase+"/query", `{"sql":"x"}`)
	require.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), `"error":{"message":"oops","code":"42P01"}`)
	assert.Contains(t, w.Body.String(), `"truncated":true`)
}

func TestExplorerAPI_NilExplorer(t *testing.T) {
	e := newEnv(t)
	c, _ := e.login(t)
	r := newReq("GET", dbBase+"/schemas", "")
	r.AddCookie(c)
	expectError(t, e.do(r), 404, codeBadRequest)
}
