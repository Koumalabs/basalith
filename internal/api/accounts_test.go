package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
)

// accountPassword: the password that the fake engine returns; it must
// only appear in the creation and regeneration responses.
const accountPassword = "Pw-very-secret-42"

type fakeAccounts struct {
	mu       sync.Mutex
	calls    []string
	specs    []engine.AccountSpec
	accounts []engine.Account
	tables   []engine.TableRef
	warnings []engine.AccountWarning
	listErr  error
	tblErr   error
	warnErr  error
	create   func(engine.AccountSpec) (engine.AccountCredentials, error)
	update   func(engine.AccountSpec) error
	reset    func(name string) (engine.AccountCredentials, error)
	del      func(name string) error
	restrict func(kind engine.WarningKind, object string) error
}

func (f *fakeAccounts) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeAccounts) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeAccounts) ListAccounts(_ context.Context, base string) ([]engine.Account, error) {
	f.record("list " + base)
	return f.accounts, f.listErr
}

func (f *fakeAccounts) AccountTables(_ context.Context, base string) ([]engine.TableRef, error) {
	f.record("tables " + base)
	return f.tables, f.tblErr
}

func (f *fakeAccounts) AccountWarnings(_ context.Context, base string) ([]engine.AccountWarning, error) {
	f.record("warnings " + base)
	return f.warnings, f.warnErr
}

func (f *fakeAccounts) CreateAccount(_ context.Context, base string, s engine.AccountSpec) (engine.AccountCredentials, error) {
	f.record("create " + base + " " + s.Name)
	f.mu.Lock()
	f.specs = append(f.specs, s)
	f.mu.Unlock()
	if f.create != nil {
		return f.create(s)
	}
	f.accounts = append(f.accounts, engine.Account{Name: s.Name, Role: engine.AccountRole(base, s.Name), Preset: s.Preset, Marked: s.Preset,
		AllTables: s.Preset != engine.PresetCustom, Tables: s.Tables, ConnLimit: s.ConnLimit})
	return accountCreds(base, s.Name), nil
}

func (f *fakeAccounts) UpdateAccount(_ context.Context, base string, s engine.AccountSpec) error {
	f.record("update " + base + " " + s.Name)
	f.mu.Lock()
	f.specs = append(f.specs, s)
	f.mu.Unlock()
	if f.update != nil {
		return f.update(s)
	}
	return nil
}

func (f *fakeAccounts) ResetAccountPassword(_ context.Context, base, name string) (engine.AccountCredentials, error) {
	f.record("reset " + base + " " + name)
	if f.reset != nil {
		return f.reset(name)
	}
	return accountCreds(base, name), nil
}

func (f *fakeAccounts) DeleteAccount(_ context.Context, base, name string) error {
	f.record("delete " + base + " " + name)
	if f.del != nil {
		return f.del(name)
	}
	return nil
}

func (f *fakeAccounts) RestrictPublic(_ context.Context, base string, kind engine.WarningKind, object string) error {
	f.record(fmt.Sprintf("restrict %s %s %s", base, kind, object))
	if f.restrict != nil {
		return f.restrict(kind, object)
	}
	return nil
}

func (f *fakeAccounts) lastSpec(t *testing.T) engine.AccountSpec {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(t, f.specs)
	return f.specs[len(f.specs)-1]
}

func accountCreds(base, name string) engine.AccountCredentials {
	return engine.BuildAccountCredentials(engine.Settings{PublicHost: "db.example.com", PoolerPort: 6432, SSLMode: "require"},
		base, engine.AccountRole(base, name), accountPassword)
}

type aEnv struct {
	*pEnv
	a *fakeAccounts
}

func newAEnv(t *testing.T) *aEnv {
	t.Helper()
	e := newPEnv(t)
	a := &fakeAccounts{}
	e.srv.d.Accounts = a
	e.h = e.srv.handler()
	return &aEnv{pEnv: e, a: a}
}

// noPasswordInLog: the password is never logged.
func (e *aEnv) noPasswordInLog(t *testing.T) {
	t.Helper()
	assert.NotContains(t, e.log.String(), accountPassword)
}

func sampleAccounts() []engine.Account {
	return []engine.Account{
		{Name: "backup", Role: "app.backup", Preset: engine.PresetRead, Marked: engine.PresetRead, AllTables: true, ConnLimit: 2, OpenConnections: 1},
		{Name: "tool", Role: "app.tool", Preset: engine.PresetCustom, Marked: engine.PresetWrite, Modified: true, Unsafe: true, LoginRemoved: true,
			Tables: []engine.TableGrant{{TableRef: engine.TableRef{Schema: "public", Table: "clients"}, Select: true, Delete: true}}, ConnLimit: 5},
		{Name: "old", Role: "app.old", Deleting: true, ConnLimit: 2},
	}
}

func TestAccounts_List(t *testing.T) {
	e := newAEnv(t)
	e.a.accounts = sampleAccounts()
	e.a.tables = []engine.TableRef{{Schema: "public", Table: "clients"}}
	e.a.warnings = []engine.AccountWarning{{Kind: engine.WarningPublicGrant, Object: "public.customers", Privileges: []string{"SELECT"}, Text: "PUBLIC reads public.customers.", Restrictable: true}}
	w := e.call("GET", "/api/v1/projects/app/accounts", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.JSONEq(t, `{
		"owner": {"role": "app"},
		"accounts": [
			{"name":"backup","role":"app.backup","preset":"read","marked":"read","modified":false,"unsafe":false,"deleting":false,
			 "loginRemoved":false,"allTables":true,"tables":[],"connLimit":2,"openConnections":1},
			{"name":"tool","role":"app.tool","preset":"custom","marked":"write","modified":true,"unsafe":true,"deleting":false,
			 "loginRemoved":true,"allTables":false,"tables":[{"schema":"public","table":"clients","select":true,"insert":false,"update":false,"delete":true}],
			 "connLimit":5,"openConnections":0},
			{"name":"old","role":"app.old","preset":"","marked":"","modified":false,"unsafe":false,"deleting":true,
			 "loginRemoved":false,"allTables":false,"tables":[],"connLimit":2,"openConnections":0}
		],
		"tables": [{"schema":"public","table":"clients"}],
		"warnings": [{"kind":"public_grant","object":"public.customers","privileges":["SELECT"],"text":"PUBLIC reads public.customers.","restrictable":true}]
	}`, w.Body.String())
	assert.NotContains(t, w.Body.String(), "password")
}

func TestAccounts_ListEmptyIsArrays(t *testing.T) {
	e := newAEnv(t)
	w := e.call("GET", "/api/v1/projects/app/accounts", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"owner":{"role":"app"},"accounts":[],"tables":[],"warnings":[]}`, w.Body.String())
}

func TestAccounts_ListErrors(t *testing.T) {
	e := newAEnv(t)
	expectError(t, e.call("GET", "/api/v1/projects/Bad-Name/accounts", ""), http.StatusBadRequest, codeInvalidName)
	assert.Empty(t, e.a.called())

	e.a.listErr = fmt.Errorf("listing: %w", engine.ErrProjectNotFound)
	expectError(t, e.call("GET", "/api/v1/projects/app/accounts", ""), http.StatusNotFound, codeProjectNotFound)

	e.a.listErr = nil
	e.a.warnErr = errBoom
	got := expectError(t, e.call("GET", "/api/v1/projects/app/accounts", ""), http.StatusInternalServerError, codeInternal)
	assert.Equal(t, msgInternal, got.Error.Message)
}

func TestAccounts_Create(t *testing.T) {
	e := newAEnv(t)
	w := e.call("POST", "/api/v1/projects/app/accounts", `{"name":"backup","preset":"read"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	spec := e.a.lastSpec(t)
	assert.Equal(t, engine.AccountSpec{Name: "backup", Preset: engine.PresetRead, ConnLimit: defaultAccountConnLimit}, spec)
	assert.Equal(t, 2, defaultAccountConnLimit)

	var got struct {
		Account     *accountBody     `json:"account"`
		Credentials accountCredsBody `json:"credentials"`
		Warning     *string          `json:"warning"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.Account)
	assert.Equal(t, "app.backup", got.Account.Role)
	assert.Equal(t, "read", got.Account.Preset)
	assert.Nil(t, got.Warning)
	c := got.Credentials
	assert.Equal(t, "app.backup", c.Role)
	assert.Equal(t, accountPassword, c.Password)
	assert.Contains(t, c.AppURL, "/app?")
	assert.Contains(t, c.SessionURL, "/app_migrate?")
	assert.Contains(t, c.PgDump, "pg_dump")
	for _, k := range []string{`"appUrl"`, `"sessionUrl"`, `"pgDump"`} {
		assert.Contains(t, w.Body.String(), k)
	}
	e.noPasswordInLog(t)
}

func TestAccounts_CreateCustom(t *testing.T) {
	e := newAEnv(t)
	w := e.call("POST", "/api/v1/projects/app/accounts", `{"name":"tool","preset":"custom","connLimit":7,
		"tables":[{"schema":"public","table":"clients","select":true,"insert":true}]}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, engine.AccountSpec{Name: "tool", Preset: engine.PresetCustom, ConnLimit: 7,
		Tables: []engine.TableGrant{{TableRef: engine.TableRef{Schema: "public", Table: "clients"}, Select: true, Insert: true}}}, e.a.lastSpec(t))
}

func TestAccounts_CreateRejected(t *testing.T) {
	cases := []struct {
		name, body, code string
	}{
		{"invalid name", `{"name":"Upper","preset":"read"}`, codeInvalidAccountName},
		{"empty name", `{"preset":"read"}`, codeInvalidAccountName},
		{"cap 0", `{"name":"a","preset":"read","connLimit":0}`, codeInvalidAccountSpec},
		{"cap 21", `{"name":"a","preset":"read","connLimit":21}`, codeInvalidAccountSpec},
		{"unknown field", `{"name":"a","preset":"read","superuser":true}`, codeBadRequest},
		{"not JSON", `nope`, codeBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newAEnv(t)
			expectError(t, e.call("POST", "/api/v1/projects/app/accounts", tc.body), http.StatusBadRequest, tc.code)
			assert.Empty(t, e.a.called())
		})
	}
}

// The account already exists in Postgres: the password must be shown,
// even if the setup failed, otherwise it is lost.
func TestAccounts_CreateCredentialsWithError(t *testing.T) {
	e := newAEnv(t)
	e.a.create = func(s engine.AccountSpec) (engine.AccountCredentials, error) {
		// The engine already cleans its errors; the API removes the password
		// a second time.
		return accountCreds("app", s.Name), fmt.Errorf("account created, but %s: %w", accountPassword, engine.ErrAccountBusy)
	}
	w := e.call("POST", "/api/v1/projects/app/accounts", `{"name":"backup","preset":"read"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var got struct {
		Credentials accountCredsBody `json:"credentials"`
		Warning     string           `json:"warning"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, accountPassword, got.Credentials.Password)
	assert.Contains(t, got.Warning, "account created")
	assert.NotContains(t, got.Warning, accountPassword)
	e.noPasswordInLog(t)
	// The log only carries the step and the cause, never the engine's text.
	log := e.log.String()
	assert.NotContains(t, log, "account created, but")
	assert.Contains(t, log, "step=create_account")
	assert.Contains(t, log, "account=backup")
}

func TestAccounts_CreateErrors(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{engine.ErrAccountExists, http.StatusConflict, codeAccountExists},
		{engine.ErrInvalidAccountSpec, http.StatusBadRequest, codeInvalidAccountSpec},
		{engine.ErrProjectNotFound, http.StatusNotFound, codeProjectNotFound},
		{engine.ErrAccountBusy, http.StatusServiceUnavailable, codeAccountBusy},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			e := newAEnv(t)
			e.a.create = func(engine.AccountSpec) (engine.AccountCredentials, error) {
				return engine.AccountCredentials{}, fmt.Errorf("creating the account: %w", tc.err)
			}
			expectError(t, e.call("POST", "/api/v1/projects/app/accounts", `{"name":"a","preset":"read"}`), tc.status, tc.code)
		})
	}
}

// Each engine error, through the update route.
func TestAccounts_ErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{engine.ErrInvalidAccountName, http.StatusBadRequest, codeInvalidAccountName},
		{engine.ErrInvalidAccountSpec, http.StatusBadRequest, codeInvalidAccountSpec},
		{engine.ErrProjectNotFound, http.StatusNotFound, codeProjectNotFound},
		{engine.ErrNotAProject, http.StatusForbidden, codeNotAProject},
		{engine.ErrAccountNotFound, http.StatusNotFound, codeAccountNotFound},
		{engine.ErrWarningNotFound, http.StatusNotFound, codeWarningNotFound},
		{engine.ErrAccountExists, http.StatusConflict, codeAccountExists},
		{engine.ErrAccountUnsafe, http.StatusConflict, codeAccountUnsafe},
		{engine.ErrAccountLoginRemoved, http.StatusConflict, codeAccountLoginGone},
		{engine.ErrAccountDeleting, http.StatusConflict, codeAccountDeleting},
		{engine.ErrAccountManualFix, http.StatusConflict, codeAccountManualFix},
		{engine.ErrAccountBusy, http.StatusServiceUnavailable, codeAccountBusy},
		{engine.ErrPoolerUnreachable, http.StatusServiceUnavailable, codePoolerDown},
		{errBoom, http.StatusInternalServerError, codeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			e := newAEnv(t)
			msg := fmt.Sprintf("updating account %q: %v", "app.tool", tc.err)
			e.a.update = func(engine.AccountSpec) error { return fmt.Errorf("updating account %q: %w", "app.tool", tc.err) }
			got := expectError(t, e.call("PUT", "/api/v1/projects/app/accounts/tool", `{"preset":"read"}`), tc.status, tc.code)
			switch {
			case tc.status == http.StatusInternalServerError:
				assert.Equal(t, msgInternal, got.Error.Message)
				assert.NotContains(t, e.log.String(), "boom", "never the error text in the log")
				assert.Contains(t, e.log.String(), "step=update_account")
			case tc.code == codeAccountBusy:
				assert.Contains(t, got.Error.Message, "try again")
			case tc.code == codeProjectNotFound || tc.code == codeNotAProject || tc.code == codePoolerDown:
				assert.NotEmpty(t, got.Error.Message)
			default:
				assert.Equal(t, msg, got.Error.Message, "the engine's message, for the console")
			}
		})
	}
}

func TestAccounts_Update(t *testing.T) {
	e := newAEnv(t)
	e.a.accounts = sampleAccounts()
	w := e.call("PUT", "/api/v1/projects/app/accounts/tool", `{"preset":"custom","connLimit":3,
		"tables":[{"schema":"public","table":"clients","select":true}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, engine.AccountSpec{Name: "tool", Preset: engine.PresetCustom, ConnLimit: 3,
		Tables: []engine.TableGrant{{TableRef: engine.TableRef{Schema: "public", Table: "clients"}, Select: true}}}, e.a.lastSpec(t))
	var got struct {
		Account *accountBody `json:"account"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	require.NotNil(t, got.Account)
	assert.Equal(t, "tool", got.Account.Name)
	assert.NotContains(t, w.Body.String(), "password")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	// Cap absent: 2.
	require.Equal(t, http.StatusOK, e.call("PUT", "/api/v1/projects/app/accounts/tool", `{"preset":"write"}`).Code)
	assert.Equal(t, engine.AccountSpec{Name: "tool", Preset: engine.PresetWrite, ConnLimit: 2}, e.a.lastSpec(t))
}

func TestAccounts_UpdateRejected(t *testing.T) {
	e := newAEnv(t)
	expectError(t, e.call("PUT", "/api/v1/projects/app/accounts/app.tool", `{"preset":"read"}`), http.StatusBadRequest, codeInvalidAccountName)
	expectError(t, e.call("PUT", "/api/v1/projects/app/accounts/Tool", `{"preset":"read"}`), http.StatusBadRequest, codeInvalidAccountName)
	// The name does not change: it is not in the body.
	expectError(t, e.call("PUT", "/api/v1/projects/app/accounts/tool", `{"name":"other","preset":"read"}`), http.StatusBadRequest, codeBadRequest)
	expectError(t, e.call("PUT", "/api/v1/projects/app/accounts/tool", `{"preset":"read","connLimit":-1}`), http.StatusBadRequest, codeInvalidAccountSpec)
	assert.Empty(t, e.a.called())
}

func TestAccounts_Reset(t *testing.T) {
	e := newAEnv(t)
	w := e.call("POST", "/api/v1/projects/app/accounts/backup/reset-password", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	var got struct {
		Credentials accountCredsBody `json:"credentials"`
		Warning     *string          `json:"warning"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, accountPassword, got.Credentials.Password)
	assert.Equal(t, "app.backup", got.Credentials.Role)
	assert.Nil(t, got.Warning)
	assert.Equal(t, []string{"reset app backup"}, e.a.called())
	e.noPasswordInLog(t)
}

// Password changed, connections not cut: credentials and warning.
func TestAccounts_ResetCredentialsWithError(t *testing.T) {
	e := newAEnv(t)
	e.a.reset = func(name string) (engine.AccountCredentials, error) {
		return accountCreds("app", name), fmt.Errorf("password changed, but %s: %w", accountPassword, engine.ErrPoolerUnreachable)
	}
	w := e.call("POST", "/api/v1/projects/app/accounts/backup/reset-password", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got struct {
		Credentials accountCredsBody `json:"credentials"`
		Warning     string           `json:"warning"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, accountPassword, got.Credentials.Password)
	assert.Contains(t, got.Warning, "password changed")
	assert.NotContains(t, got.Warning, accountPassword)
	e.noPasswordInLog(t)
	log := e.log.String()
	assert.NotContains(t, log, "password changed, but")
	assert.Contains(t, log, "step=reset_account_password")
}

func TestAccounts_ResetErrors(t *testing.T) {
	e := newAEnv(t)
	e.a.reset = func(string) (engine.AccountCredentials, error) {
		return engine.AccountCredentials{}, fmt.Errorf("regenerating: %w", engine.ErrAccountDeleting)
	}
	expectError(t, e.call("POST", "/api/v1/projects/app/accounts/backup/reset-password", ""), http.StatusConflict, codeAccountDeleting)
	e.a.reset = func(string) (engine.AccountCredentials, error) {
		return engine.AccountCredentials{}, fmt.Errorf("regenerating: %w", engine.ErrAccountUnsafe)
	}
	expectError(t, e.call("POST", "/api/v1/projects/app/accounts/backup/reset-password", ""), http.StatusConflict, codeAccountUnsafe)
	expectError(t, e.call("POST", "/api/v1/projects/app/accounts/X/reset-password", ""), http.StatusBadRequest, codeInvalidAccountName)
}

func TestAccounts_Delete(t *testing.T) {
	e := newAEnv(t)
	w := e.call("DELETE", "/api/v1/projects/app/accounts/backup", `{"confirm":"backup"}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, []string{"delete app backup"}, e.a.called())
}

func TestAccounts_DeleteRejected(t *testing.T) {
	e := newAEnv(t)
	expectError(t, e.call("DELETE", "/api/v1/projects/app/accounts/backup", `{"confirm":"other"}`), http.StatusBadRequest, codeConfirmMismatch)
	expectError(t, e.call("DELETE", "/api/v1/projects/app/accounts/backup", `{"confirm":"app.backup"}`), http.StatusBadRequest, codeConfirmMismatch)
	expectError(t, e.call("DELETE", "/api/v1/projects/app/accounts/backup", ""), http.StatusBadRequest, codeBadRequest)
	assert.Empty(t, e.a.called())

	e.a.del = func(string) error { return fmt.Errorf("deleting: %w", engine.ErrAccountBusy) }
	got := expectError(t, e.call("DELETE", "/api/v1/projects/app/accounts/backup", `{"confirm":"backup"}`), http.StatusServiceUnavailable, codeAccountBusy)
	assert.Contains(t, got.Error.Message, "run the deletion again")
	e.a.del = func(string) error { return fmt.Errorf("deleting: %w", engine.ErrAccountManualFix) }
	expectError(t, e.call("DELETE", "/api/v1/projects/app/accounts/backup", `{"confirm":"backup"}`), http.StatusConflict, codeAccountManualFix)
}

func TestAccounts_Restrict(t *testing.T) {
	e := newAEnv(t)
	e.a.warnings = []engine.AccountWarning{{Kind: engine.WarningRLS, Object: "public.notes", Privileges: []string{}, Text: "RLS", Restrictable: false}}
	w := e.call("POST", "/api/v1/projects/app/accounts/restrict", `{"kind":"public_grant","object":"public.customers"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.JSONEq(t, `{"warnings":[{"kind":"rls","object":"public.notes","privileges":[],"text":"RLS","restrictable":false}]}`, w.Body.String())
	assert.Equal(t, []string{"restrict app public_grant public.customers", "warnings app"}, e.a.called())
}

func TestAccounts_RestrictErrors(t *testing.T) {
	e := newAEnv(t)
	e.a.restrict = func(engine.WarningKind, string) error {
		return fmt.Errorf("restricting: %w", engine.ErrWarningNotFound)
	}
	expectError(t, e.call("POST", "/api/v1/projects/app/accounts/restrict", `{"kind":"public_grant","object":"x"}`), http.StatusNotFound, codeWarningNotFound)
	expectError(t, e.call("POST", "/api/v1/projects/app/accounts/restrict", `{"kind":"public_grant","object":"x","all":true}`), http.StatusBadRequest, codeBadRequest)
}

// Every write requires the session and the CSRF token.
func TestAccounts_WritesNeedSessionAndCSRF(t *testing.T) {
	writes := []struct{ method, path, body string }{
		{"POST", "/api/v1/projects/app/accounts", `{"name":"a","preset":"read"}`},
		{"PUT", "/api/v1/projects/app/accounts/a", `{"preset":"read"}`},
		{"POST", "/api/v1/projects/app/accounts/a/reset-password", ""},
		{"DELETE", "/api/v1/projects/app/accounts/a", `{"confirm":"a"}`},
		{"POST", "/api/v1/projects/app/accounts/restrict", `{"kind":"public_grant","object":"x"}`},
	}
	e := newAEnv(t)
	for _, wr := range writes {
		r := newReq(wr.method, wr.path, wr.body)
		r.AddCookie(e.cookie)
		expectError(t, e.do(r), http.StatusForbidden, codeCSRF)

		r = newReq(wr.method, wr.path, wr.body)
		r.Header.Set(csrfHeader, e.csrf)
		expectError(t, e.do(r), http.StatusUnauthorized, codeUnauthorized)
	}
	expectError(t, e.do(newReq("GET", "/api/v1/projects/app/accounts", "")), http.StatusUnauthorized, codeUnauthorized)
	assert.Empty(t, e.a.called())
}

// Without an account service, the routes do not exist.
func TestAccounts_NoService(t *testing.T) {
	e := newPEnv(t)
	expectError(t, e.call("GET", "/api/v1/projects/app/accounts", ""), http.StatusNotFound, codeBadRequest)
}

// Accounts do not take the path reserved for the explorer (1 MB):
// the body limit stays the API's.
func TestAccounts_BodyLimit(t *testing.T) {
	const table = `{"schema":"public","table":"a_fairly_long_table","select":true,"insert":true},`
	body := func(n int) string {
		return `{"name":"a","preset":"custom","tables":[` + strings.Repeat(table, n) + `{"schema":"public","table":"fin","select":true}]}`
	}
	e := newAEnv(t)
	mid := body(900)
	require.Greater(t, len(mid), maxBodyBytes)
	require.Less(t, len(mid), maxAccountsBodyBytes)
	w := e.call("POST", "/api/v1/projects/app/accounts", mid)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Len(t, e.a.lastSpec(t).Tables, 901)

	e = newAEnv(t)
	big := body(maxAccountsBodyBytes/len(table) + 10)
	expectError(t, e.call("POST", "/api/v1/projects/app/accounts", big), http.StatusBadRequest, codeBadRequest)
	assert.Empty(t, e.a.called())
}

// Connection removed by hand: 409, the engine's text says what to do; the
// regeneration returns no password.
func TestAccounts_LoginRemoved(t *testing.T) {
	e := newAEnv(t)
	e.a.reset = func(string) (engine.AccountCredentials, error) {
		return engine.AccountCredentials{}, fmt.Errorf("regenerating the password of account %q: %w", "app.tool", engine.ErrAccountLoginRemoved)
	}
	w := e.call("POST", "/api/v1/projects/app/accounts/tool/reset-password", "")
	got := expectError(t, w, http.StatusConflict, codeAccountLoginGone)
	assert.Contains(t, got.Error.Message, "login removed by hand: delete the account, then create it again to reopen it")
	assert.NotContains(t, w.Body.String(), accountPassword)
	e.noPasswordInLog(t)
}

// A cleaned engine error only keeps the SQLSTATE from Postgres: the
// 500 logs it, without the text.
func TestAccounts_InternalLogsSQLState(t *testing.T) {
	e := newAEnv(t)
	e.a.update = func(engine.AccountSpec) error {
		return fmt.Errorf("updating the account: secret relation: %w", &pgconn.PgError{Code: "42P01"})
	}
	expectError(t, e.call("PUT", "/api/v1/projects/app/accounts/tool", `{"preset":"read"}`), http.StatusInternalServerError, codeInternal)
	assert.Contains(t, e.log.String(), "sqlstate=42P01")
	assert.NotContains(t, e.log.String(), "secret relation")
}

// m6: 1 MB for /db/... (not /db alone, as before accounts) and for
// /accounts, /accounts/...; 64 KB elsewhere.
func TestBodyLimit(t *testing.T) {
	for p, want := range map[string]int64{
		"/api/v1/projects/app/db/query":          maxDBBodyBytes,
		"/api/v1/projects/app/db/":               maxDBBodyBytes,
		"/api/v1/projects/app/db":                maxBodyBytes,
		"/api/v1/projects/app/dbx/query":         maxBodyBytes,
		"/api/v1/projects/app/accounts":          maxAccountsBodyBytes,
		"/api/v1/projects/app/accounts/a":        maxAccountsBodyBytes,
		"/api/v1/projects/app/accounts/restrict": maxAccountsBodyBytes,
		"/api/v1/projects/app":                   maxBodyBytes,
		"/api/v1/projects/app/settings":          maxBodyBytes,
		"/api/v1/session":                        maxBodyBytes,
		"/api/v1/projects/db/query":              maxBodyBytes,
	} {
		assert.Equal(t, want, bodyLimit(p), p)
	}
}
