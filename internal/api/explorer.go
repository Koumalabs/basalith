package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/explorer"
)

const (
	// maxDBBodyBytes: body of the /db routes (the SQL text can go up to 200 KB).
	maxDBBodyBytes = 1 << 20
	// maxAccountsBodyBytes: body of the /accounts routes (table list of a
	// Custom account).
	maxAccountsBodyBytes = 1 << 20
	// defaultPageSize: rows per page when the request gives no limit.
	defaultPageSize = 100
	// statusClientClosed: the client is gone; only the log sees it.
	statusClientClosed = 499

	codeNotFound         = "not_found"
	codeReadOnlyColumn   = "read_only_column"
	codeNoPrimaryKey     = "no_primary_key"
	codeRowGone          = "row_gone"
	codeNotUnique        = "not_unique"
	codeConstraint       = "constraint_violation"
	codeTimeout          = "timeout"
	codeExplorerBusy     = "explorer_busy"
	codeServerFull       = "server_full"
	codeForbidden        = "forbidden"
	codeDatabase         = "database_error"
	codeBodyTooLarge     = "body_too_large"
	badQueryPrefix       = "invalid query: "
	msgBadBody           = "Invalid request: the body is not the expected JSON, check the fields sent."
	msgBodyTooLarge      = "The request body is over 1 MB: send less data at a time."
	msgSchemaRequired    = "Specify the schema in the URL, for example ?schema=public."
	msgNoKeys            = "No row to delete: name at least one key."
	msgClientClosed      = "Request interrupted."
	msgDefaultMustBeTrue = `the value {"default":true} is the only object form accepted`
)

// ExplorerService: reading and writing a project's data
// (internal/explorer).
type ExplorerService interface {
	Schemas(ctx context.Context, project string) (explorer.SchemaList, error)
	Tables(ctx context.Context, project, schema string) (explorer.TableList, error)
	Structure(ctx context.Context, project, schema, table string) (explorer.Structure, error)
	Catalog(ctx context.Context, project string) (explorer.Catalog, error)
	Relations(ctx context.Context, project string) (explorer.Relations, error)
	Indexes(ctx context.Context, project string) (explorer.IndexList, error)
	Functions(ctx context.Context, project string) (explorer.FunctionList, error)
	Triggers(ctx context.Context, project string) (explorer.TriggerList, error)
	Types(ctx context.Context, project string) (explorer.TypeList, error)
	Extensions(ctx context.Context, project string) (explorer.ExtensionList, error)
	Rows(ctx context.Context, project, schema, table string, q explorer.RowsQuery) (explorer.RowsResult, error)
	Insert(ctx context.Context, project, schema, table string, values map[string]explorer.Value) ([]*string, []bool, error)
	Update(ctx context.Context, project, schema, table string, key map[string]string, set map[string]explorer.Value) ([]*string, []bool, error)
	Delete(ctx context.Context, project, schema, table string, keys []map[string]string) (int64, error)
	Run(ctx context.Context, project, sql string) (explorer.RunResult, error)
}

var _ ExplorerService = (*explorer.Explorer)(nil)

// httpErr: an error already translated into an HTTP response.
type httpErr struct {
	status        int
	code, message string
}

func (e *httpErr) Error() string { return e.message }

func badBody(err error) error {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return &httpErr{http.StatusRequestEntityTooLarge, codeBodyTooLarge, msgBodyTooLarge}
	}
	return &httpErr{http.StatusBadRequest, codeBadRequest, msgBadBody}
}

// cellValue decodes a value to write: null gives NULL, a string gives
// text (the empty string stays empty), {"default":true} gives DEFAULT.
type cellValue explorer.Value

func (c *cellValue) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case bytes.Equal(b, []byte("null")):
		*c = cellValue{}
	case len(b) > 0 && b[0] == '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*c = cellValue{Text: &s}
	case len(b) > 0 && b[0] == '{':
		var o struct {
			Default *bool `json:"default"`
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&o); err != nil {
			return err
		}
		if o.Default == nil || !*o.Default {
			return errors.New(msgDefaultMustBeTrue)
		}
		*c = cellValue{Default: true}
	default:
		return errors.New("a value is a string, null or {\"default\":true}")
	}
	return nil
}

func toValues(in map[string]cellValue) map[string]explorer.Value {
	out := make(map[string]explorer.Value, len(in))
	for k, v := range in {
		out[k] = explorer.Value(v)
	}
	return out
}

// exCall: what a handler adds to the log.
type exCall struct{ sqlstate string }

type exHandler func(r *http.Request, project string, c *exCall) (any, error)

// explore validates the project, runs h, logs one line (project, route,
// duration, SQLSTATE: never SQL, value or result) and answers.
func (s *server) explore(h exHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		project, ok := s.pathName(w, r)
		if !ok {
			return
		}
		start := time.Now()
		var c exCall
		out, err := h(r, project, &c)
		status := http.StatusOK
		if err != nil {
			var code, msg string
			status, code, msg = s.explorerError(err, project, r, &c)
			if status == statusClientClosed {
				writeError(w, status, codeBadRequest, msgClientClosed)
			} else if code == codeInternal {
				writeInternal(w, r, s.log, "explorer", err)
			} else {
				writeError(w, status, code, msg)
			}
		} else {
			writeJSON(w, status, out)
		}
		attrs := []any{"project", project, "route", r.Pattern, "status", status, "duration", time.Since(start)}
		if c.sqlstate != "" {
			attrs = append(attrs, "sqlstate", c.sqlstate)
		}
		s.log.Info("explorer", attrs...)
	}
}

// explorerError translates an explorer error into status, code and
// message; c receives the SQLSTATE for the log.
func (s *server) explorerError(err error, project string, r *http.Request, c *exCall) (int, string, string) {
	var he *httpErr
	var f *explorer.Failure
	if errors.As(err, &f) {
		c.sqlstate = f.Code
	}
	switch {
	case errors.As(err, &he):
		return he.status, he.code, he.message
	case errors.Is(err, engine.ErrInvalidName):
		return http.StatusBadRequest, codeInvalidName, err.Error()
	case errors.Is(err, engine.ErrProjectNotFound):
		return http.StatusNotFound, codeProjectNotFound, fmt.Sprintf("No project %s.", project)
	case errors.Is(err, engine.ErrNotAProject):
		return http.StatusForbidden, codeNotAProject, fmt.Sprintf("%s is not a Basalith project.", project)
	case errors.Is(err, explorer.ErrNotFound):
		return http.StatusNotFound, codeNotFound, err.Error()
	case f != nil && strings.HasPrefix(f.Code, "23"):
		// Before ErrBadQuery: the explorer describes a violated constraint
		// as an invalid query, but it is a conflict with the data.
		return http.StatusConflict, codeConstraint, strings.TrimPrefix(err.Error(), badQueryPrefix)
	case errors.Is(err, explorer.ErrBadQuery):
		return http.StatusBadRequest, codeBadRequest, strings.TrimPrefix(err.Error(), badQueryPrefix)
	case errors.Is(err, explorer.ErrReadOnlyColumn):
		return http.StatusBadRequest, codeReadOnlyColumn, err.Error()
	case errors.Is(err, explorer.ErrNoPrimaryKey):
		return http.StatusBadRequest, codeNoPrimaryKey, err.Error()
	case errors.Is(err, explorer.ErrRowGone):
		return http.StatusConflict, codeRowGone, err.Error()
	case errors.Is(err, explorer.ErrNotUnique):
		return http.StatusConflict, codeNotUnique, err.Error()
	case errors.Is(err, explorer.ErrBusy):
		return http.StatusTooManyRequests, codeExplorerBusy, explorer.ErrBusy.Error()
	case errors.Is(err, explorer.ErrServerFull):
		return http.StatusServiceUnavailable, codeServerFull, explorer.ErrServerFull.Error()
	case f != nil:
		switch {
		case f.Code == "57014":
			return http.StatusGatewayTimeout, codeTimeout, err.Error()
		case f.Code == "42501":
			return http.StatusForbidden, codeForbidden, err.Error()
		}
		return http.StatusInternalServerError, codeDatabase, err.Error()
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		return statusClientClosed, codeBadRequest, msgClientClosed
	}
	return http.StatusInternalServerError, codeInternal, msgInternal
}

func (s *server) registerExplorer(mux *http.ServeMux) {
	if s.d.Explorer == nil {
		return
	}
	const db = "/api/v1/projects/{name}/db"
	const tbl = db + "/tables/{schema}/{table}"
	mux.HandleFunc("GET "+db+"/schemas", s.explore(s.exSchemas))
	mux.HandleFunc("GET "+db+"/tables", s.explore(s.exTables))
	mux.HandleFunc("GET "+db+"/catalog", s.explore(s.exCatalog))
	// Structure section: the whole database in one read per page.
	for path, read := range map[string]func(context.Context, string) (any, error){
		"/relations":  func(c context.Context, p string) (any, error) { return s.d.Explorer.Relations(c, p) },
		"/indexes":    func(c context.Context, p string) (any, error) { return s.d.Explorer.Indexes(c, p) },
		"/functions":  func(c context.Context, p string) (any, error) { return s.d.Explorer.Functions(c, p) },
		"/triggers":   func(c context.Context, p string) (any, error) { return s.d.Explorer.Triggers(c, p) },
		"/types":      func(c context.Context, p string) (any, error) { return s.d.Explorer.Types(c, p) },
		"/extensions": func(c context.Context, p string) (any, error) { return s.d.Explorer.Extensions(c, p) },
	} {
		mux.HandleFunc("GET "+db+path, s.explore(func(r *http.Request, p string, _ *exCall) (any, error) {
			return read(r.Context(), p)
		}))
	}
	mux.HandleFunc("GET "+tbl+"/structure", s.explore(s.exStructure))
	mux.HandleFunc("POST "+tbl+"/rows/query", s.explore(s.exRows))
	mux.HandleFunc("POST "+tbl+"/rows", s.explore(s.exInsert))
	mux.HandleFunc("PATCH "+tbl+"/rows", s.explore(s.exUpdate))
	mux.HandleFunc("DELETE "+tbl+"/rows", s.explore(s.exDelete))
	mux.HandleFunc("POST "+db+"/query", s.explore(s.exRun))
}

func (s *server) exSchemas(r *http.Request, p string, _ *exCall) (any, error) {
	v, err := s.d.Explorer.Schemas(r.Context(), p)
	if err != nil {
		return nil, err
	}
	if v.Schemas == nil {
		v.Schemas = []string{}
	}
	return v, nil
}

func (s *server) exTables(r *http.Request, p string, _ *exCall) (any, error) {
	schema := r.URL.Query().Get("schema")
	if schema == "" {
		return nil, &httpErr{http.StatusBadRequest, codeBadRequest, msgSchemaRequired}
	}
	v, err := s.d.Explorer.Tables(r.Context(), p, schema)
	if err != nil {
		return nil, err
	}
	if v.Tables == nil {
		v.Tables = []explorer.Table{}
	}
	return v, nil
}

func (s *server) exCatalog(r *http.Request, p string, _ *exCall) (any, error) {
	return s.d.Explorer.Catalog(r.Context(), p)
}

func (s *server) exStructure(r *http.Request, p string, _ *exCall) (any, error) {
	return s.d.Explorer.Structure(r.Context(), p, r.PathValue("schema"), r.PathValue("table"))
}

func (s *server) exRows(r *http.Request, p string, _ *exCall) (any, error) {
	var q explorer.RowsQuery
	if err := decodeJSON(r, &q); err != nil {
		return nil, badBody(err)
	}
	if q.Limit == 0 {
		q.Limit = defaultPageSize
	}
	return s.d.Explorer.Rows(r.Context(), p, r.PathValue("schema"), r.PathValue("table"), q)
}

// rowBody: the written row, cut like a grid page, and its
// cut matrix (one entry per column).
func rowBody(row []*string, truncated []bool) map[string]any {
	if row == nil {
		row = []*string{}
	}
	if truncated == nil {
		truncated = []bool{}
	}
	return map[string]any{"row": row, "truncated": truncated}
}

func (s *server) exInsert(r *http.Request, p string, _ *exCall) (any, error) {
	var in struct {
		Values map[string]cellValue `json:"values"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return nil, badBody(err)
	}
	row, cut, err := s.d.Explorer.Insert(r.Context(), p, r.PathValue("schema"), r.PathValue("table"), toValues(in.Values))
	if err != nil {
		return nil, err
	}
	return rowBody(row, cut), nil
}

func (s *server) exUpdate(r *http.Request, p string, _ *exCall) (any, error) {
	var in struct {
		Key map[string]string    `json:"key"`
		Set map[string]cellValue `json:"set"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return nil, badBody(err)
	}
	row, cut, err := s.d.Explorer.Update(r.Context(), p, r.PathValue("schema"), r.PathValue("table"), in.Key, toValues(in.Set))
	if err != nil {
		return nil, err
	}
	return rowBody(row, cut), nil
}

func (s *server) exDelete(r *http.Request, p string, _ *exCall) (any, error) {
	var in struct {
		Keys []map[string]string `json:"keys"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return nil, badBody(err)
	}
	if len(in.Keys) == 0 {
		return nil, &httpErr{http.StatusBadRequest, codeBadRequest, msgNoKeys}
	}
	n, err := s.d.Explorer.Delete(r.Context(), p, r.PathValue("schema"), r.PathValue("table"), in.Keys)
	if err != nil {
		return nil, err
	}
	return map[string]int64{"deleted": n}, nil
}

// exRun runs the editor's text. r.Context() cancels the request if the
// client leaves. An administrator SQL error is not an HTTP error:
// it is in the result, of which only the SQLSTATE goes to the log.
func (s *server) exRun(r *http.Request, p string, c *exCall) (any, error) {
	var in struct {
		SQL string `json:"sql"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return nil, badBody(err)
	}
	res, err := s.d.Explorer.Run(r.Context(), p, in.SQL)
	if err != nil {
		return nil, err
	}
	if res.Error != nil {
		c.sqlstate = res.Error.Code
	}
	if res.Results == nil {
		res.Results = []explorer.StatementResult{}
	}
	return res, nil
}
