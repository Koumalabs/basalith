package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/basalith/basalith/internal/engine"
)

// AccountService: the accounts of a database (internal/engine, spec "Accounts of a
// database"). base is the project's name, name the account's short name.
type AccountService interface {
	ListAccounts(ctx context.Context, base string) ([]engine.Account, error)
	AccountTables(ctx context.Context, base string) ([]engine.TableRef, error)
	AccountWarnings(ctx context.Context, base string) ([]engine.AccountWarning, error)
	CreateAccount(ctx context.Context, base string, s engine.AccountSpec) (engine.AccountCredentials, error)
	UpdateAccount(ctx context.Context, base string, s engine.AccountSpec) error
	ResetAccountPassword(ctx context.Context, base, name string) (engine.AccountCredentials, error)
	DeleteAccount(ctx context.Context, base, name string) error
	RestrictPublic(ctx context.Context, base string, kind engine.WarningKind, object string) error
}

var _ AccountService = (*engine.Engine)(nil)

// Error codes for accounts.
const (
	codeInvalidAccountName = "invalid_account_name"
	codeInvalidAccountSpec = "invalid_account_spec"
	codeAccountExists      = "account_exists"
	codeAccountNotFound    = "account_not_found"
	codeWarningNotFound    = "warning_not_found"
	codeAccountUnsafe      = "account_unsafe"
	codeAccountDeleting    = "account_deleting"
	codeAccountLoginGone   = "account_login_removed"
	codeAccountManualFix   = "account_manual_fix"
	codeAccountBusy        = "account_busy"
)

const (
	// defaultAccountConnLimit: connection cap of an account when the
	// request gives none (spec § 7.2).
	defaultAccountConnLimit = 2
	minAccountConnLimit     = 1
	maxAccountConnLimit     = 20

	msgAccountBusy       = "The database is busy (lock held by the application, or structure changed during the operation): try again in a few seconds."
	msgAccountDeleteBusy = "The database is busy (lock held by the application): the account can no longer connect, run the deletion again in a few seconds."
	msgAccountConfirm    = "The retyped name does not match: the account was not deleted."
)

func (s *server) registerAccounts(mux *http.ServeMux) {
	if s.d.Accounts == nil {
		return
	}
	const p = "/api/v1/projects/{name}/accounts"
	mux.HandleFunc("GET "+p, s.listAccounts)
	mux.HandleFunc("POST "+p, s.createAccount)
	mux.HandleFunc("POST "+p+"/restrict", s.restrictPublic)
	mux.HandleFunc("PUT "+p+"/{account}", s.updateAccount)
	mux.HandleFunc("POST "+p+"/{account}/reset-password", s.resetAccountPassword)
	mux.HandleFunc("DELETE "+p+"/{account}", s.deleteAccount)
}

// --- Corps JSON ---------------------------------------------------------------

type tableRefBody struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
}

type tableGrantBody struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
	Select bool   `json:"select"`
	Insert bool   `json:"insert"`
	Update bool   `json:"update"`
	Delete bool   `json:"delete"`
}

type accountBody struct {
	Name            string           `json:"name"`
	Role            string           `json:"role"`
	Preset          string           `json:"preset"`
	Marked          string           `json:"marked"`
	Modified        bool             `json:"modified"`
	Unsafe          bool             `json:"unsafe"`
	Deleting        bool             `json:"deleting"`
	LoginRemoved    bool             `json:"loginRemoved"`
	AllTables       bool             `json:"allTables"`
	Tables          []tableGrantBody `json:"tables"`
	ConnLimit       int              `json:"connLimit"`
	OpenConnections int              `json:"openConnections"`
}

type warningBody struct {
	Kind         string   `json:"kind"`
	Object       string   `json:"object"`
	Privileges   []string `json:"privileges"`
	Text         string   `json:"text"`
	Restrictable bool     `json:"restrictable"`
}

// accountCredsBody: returned only by creation and regeneration.
type accountCredsBody struct {
	Role       string `json:"role"`
	Password   string `json:"password"`
	AppURL     string `json:"appUrl"`
	SessionURL string `json:"sessionUrl"`
	PgDump     string `json:"pgDump"`
}

// accountSpecIn: the body of the update; creation adds name.
type accountSpecIn struct {
	Preset    engine.Preset    `json:"preset"`
	Tables    []tableGrantBody `json:"tables"`
	ConnLimit *int             `json:"connLimit"` // absent: defaultAccountConnLimit
}

func toAccountBody(a engine.Account) accountBody {
	b := accountBody{
		Name: a.Name, Role: a.Role, Preset: string(a.Preset), Marked: string(a.Marked),
		Modified: a.Modified, Unsafe: a.Unsafe, Deleting: a.Deleting, LoginRemoved: a.LoginRemoved, AllTables: a.AllTables,
		Tables: make([]tableGrantBody, 0, len(a.Tables)), ConnLimit: a.ConnLimit, OpenConnections: a.OpenConnections,
	}
	for _, t := range a.Tables {
		b.Tables = append(b.Tables, tableGrantBody{Schema: t.Schema, Table: t.Table, Select: t.Select, Insert: t.Insert, Update: t.Update, Delete: t.Delete})
	}
	return b
}

func toWarningBodies(ws []engine.AccountWarning) []warningBody {
	out := make([]warningBody, 0, len(ws))
	for _, w := range ws {
		privs := w.Privileges
		if privs == nil {
			privs = []string{}
		}
		out = append(out, warningBody{Kind: string(w.Kind), Object: w.Object, Privileges: privs, Text: w.Text, Restrictable: w.Restrictable})
	}
	return out
}

func toCredsBody(c engine.AccountCredentials) accountCredsBody {
	return accountCredsBody{Role: c.Role, Password: c.Password, AppURL: c.AppURL, SessionURL: c.SessionURL, PgDump: c.PgDump}
}

// spec builds the description of account name; an error is already
// translated for the client.
func (in accountSpecIn) spec(name string) (engine.AccountSpec, error) {
	n := defaultAccountConnLimit
	if in.ConnLimit != nil {
		n = *in.ConnLimit
		if n < minAccountConnLimit || n > maxAccountConnLimit {
			return engine.AccountSpec{}, fmt.Errorf("%w: the connection cap must be between %d and %d (got %d)",
				engine.ErrInvalidAccountSpec, minAccountConnLimit, maxAccountConnLimit, n)
		}
	}
	s := engine.AccountSpec{Name: name, Preset: in.Preset, ConnLimit: n}
	for _, t := range in.Tables {
		s.Tables = append(s.Tables, engine.TableGrant{
			TableRef: engine.TableRef{Schema: t.Schema, Table: t.Table},
			Select:   t.Select, Insert: t.Insert, Update: t.Update, Delete: t.Delete,
		})
	}
	return s, nil
}

// --- Errors -------------------------------------------------------------------

// accountMessage: the text of an engine error, for a response (never
// for the log).
// The engine already cleaned it; URLs and the password, if any (secrets),
// are removed a second time.
func accountMessage(err error, secrets ...string) string {
	msg := redact(err.Error())
	for _, sec := range secrets {
		if sec != "" {
			msg = strings.ReplaceAll(msg, sec, "***")
		}
	}
	return msg
}

// writeAccountError translates an engine error on accounts. A 4xx
// carries the engine's message, for the console; a 500 (writeInternal), a
// generic message, and the log only keeps the step and the SQLSTATE.
// busyMsg: the ErrAccountBusy message for this operation (empty when
// the error cannot be one: validation before the engine).
func (s *server) writeAccountError(w http.ResponseWriter, r *http.Request, err error, base, step, busyMsg string) {
	msg := accountMessage(err)
	switch {
	case errors.Is(err, context.Canceled):
		writeInternal(w, r, s.log, step, err)
	case errors.Is(err, engine.ErrInvalidAccountName):
		writeError(w, http.StatusBadRequest, codeInvalidAccountName, msg)
	case errors.Is(err, engine.ErrInvalidAccountSpec):
		writeError(w, http.StatusBadRequest, codeInvalidAccountSpec, msg)
	case errors.Is(err, engine.ErrAccountNotFound):
		writeError(w, http.StatusNotFound, codeAccountNotFound, msg)
	case errors.Is(err, engine.ErrWarningNotFound):
		writeError(w, http.StatusNotFound, codeWarningNotFound, msg)
	case errors.Is(err, engine.ErrAccountExists):
		writeError(w, http.StatusConflict, codeAccountExists, msg)
	case errors.Is(err, engine.ErrAccountDeleting):
		writeError(w, http.StatusConflict, codeAccountDeleting, msg)
	case errors.Is(err, engine.ErrAccountUnsafe):
		writeError(w, http.StatusConflict, codeAccountUnsafe, msg)
	case errors.Is(err, engine.ErrAccountLoginRemoved):
		writeError(w, http.StatusConflict, codeAccountLoginGone, msg)
	case errors.Is(err, engine.ErrAccountManualFix):
		writeError(w, http.StatusConflict, codeAccountManualFix, msg)
	case errors.Is(err, engine.ErrAccountBusy):
		writeError(w, http.StatusServiceUnavailable, codeAccountBusy, busyMsg)
	case errors.Is(err, engine.ErrInvalidName), errors.Is(err, engine.ErrProjectNotFound),
		errors.Is(err, engine.ErrNotAProject), errors.Is(err, engine.ErrPoolerUnreachable):
		s.writeEngineError(w, r, err, base)
	default:
		// Never the error text in the log: the step and the SQLSTATE
		// (client gone: 499).
		writeInternal(w, r, s.log, step, err)
	}
}

// pathAccount reads {name} and {account} and validates them; otherwise it answers 400.
func (s *server) pathAccount(w http.ResponseWriter, r *http.Request) (base, name string, ok bool) {
	base, ok = s.pathName(w, r)
	if !ok {
		return "", "", false
	}
	name = r.PathValue("account")
	if err := engine.ValidateAccountName(name); err != nil {
		s.writeAccountError(w, r, err, base, "account_name", "")
		return "", "", false
	}
	return base, name, true
}

// rereadAccount rereads account name after a successful write; nil if it
// is unreadable (logged) or missing: the console rereads the list.
func (s *server) rereadAccount(ctx context.Context, base, name string) *accountBody {
	list, err := s.d.Accounts.ListAccounts(ctx, base)
	if err != nil {
		s.log.Warn("account unreadable after the write", append([]any{"project", base, "account", name, "step", "list_accounts", "cause", causeOf(err)}, sqlstate(err)...)...)
		return nil
	}
	for _, a := range list {
		if a.Name == name {
			b := toAccountBody(a)
			return &b
		}
	}
	return nil
}

// --- Routes --------------------------------------------------------------------

func (s *server) listAccounts(w http.ResponseWriter, r *http.Request) {
	base, ok := s.pathName(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	accts, err := s.d.Accounts.ListAccounts(ctx, base)
	if err != nil {
		s.writeAccountError(w, r, err, base, "list_accounts", msgAccountBusy)
		return
	}
	tables, err := s.d.Accounts.AccountTables(ctx, base)
	if err != nil {
		s.writeAccountError(w, r, err, base, "account_tables", msgAccountBusy)
		return
	}
	warns, err := s.d.Accounts.AccountWarnings(ctx, base)
	if err != nil {
		s.writeAccountError(w, r, err, base, "account_warnings", msgAccountBusy)
		return
	}
	accounts := make([]accountBody, 0, len(accts))
	for _, a := range accts {
		accounts = append(accounts, toAccountBody(a))
	}
	refs := make([]tableRefBody, 0, len(tables))
	for _, t := range tables {
		refs = append(refs, tableRefBody{Schema: t.Schema, Table: t.Table})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		// The owner role carries the project's name.
		"owner":    map[string]string{"role": base},
		"accounts": accounts,
		"tables":   refs,
		"warnings": toWarningBodies(warns),
	})
}

func (s *server) createAccount(w http.ResponseWriter, r *http.Request) {
	base, ok := s.pathName(w, r)
	if !ok {
		return
	}
	var in struct {
		Name string `json:"name"`
		accountSpecIn
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Invalid request.")
		return
	}
	if err := engine.ValidateAccountName(in.Name); err != nil {
		s.writeAccountError(w, r, err, base, "account_name", "")
		return
	}
	spec, err := in.spec(in.Name)
	if err != nil {
		s.writeAccountError(w, r, err, base, "account_spec", "")
		return
	}
	creds, err := s.d.Accounts.CreateAccount(r.Context(), base, spec)
	if creds.Password == "" {
		if err == nil {
			err = errors.New("creation without credentials or error")
		}
		s.writeAccountError(w, r, err, base, "create_account", msgAccountBusy)
		return
	}
	// The account exists: the password is only shown here, so no more
	// errors from this point on.
	out := map[string]any{"credentials": toCredsBody(creds)}
	if err != nil {
		// The text (which may cite the pooler's host) goes to the response only.
		s.log.Warn("account created, privileges not brought into line", append([]any{"project", base, "account", in.Name, "step", "create_account", "cause", causeOf(err)}, sqlstate(err)...)...)
		out["warning"] = accountMessage(err, creds.Password)
	}
	if a := s.rereadAccount(r.Context(), base, in.Name); a != nil {
		out["account"] = a
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *server) updateAccount(w http.ResponseWriter, r *http.Request) {
	base, name, ok := s.pathAccount(w, r)
	if !ok {
		return
	}
	var in accountSpecIn
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Invalid request.")
		return
	}
	spec, err := in.spec(name)
	if err != nil {
		s.writeAccountError(w, r, err, base, "account_spec", "")
		return
	}
	if err := s.d.Accounts.UpdateAccount(r.Context(), base, spec); err != nil {
		s.writeAccountError(w, r, err, base, "update_account", msgAccountBusy)
		return
	}
	out := map[string]any{}
	if a := s.rereadAccount(r.Context(), base, name); a != nil {
		out["account"] = a
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) resetAccountPassword(w http.ResponseWriter, r *http.Request) {
	base, name, ok := s.pathAccount(w, r)
	if !ok {
		return
	}
	creds, err := s.d.Accounts.ResetAccountPassword(r.Context(), base, name)
	if creds.Password == "" {
		if err == nil {
			err = errors.New("regeneration without credentials or error")
		}
		s.writeAccountError(w, r, err, base, "reset_account_password", msgAccountBusy)
		return
	}
	// The password changed: the credentials are always returned.
	out := map[string]any{"credentials": toCredsBody(creds)}
	if err != nil {
		s.log.Warn("account password changed, connections not cut", append([]any{"project", base, "account", name, "step", "reset_account_password", "cause", causeOf(err)}, sqlstate(err)...)...)
		out["warning"] = accountMessage(err, creds.Password)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	base, name, ok := s.pathAccount(w, r)
	if !ok {
		return
	}
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Invalid request.")
		return
	}
	if in.Confirm != name {
		writeError(w, http.StatusBadRequest, codeConfirmMismatch, msgAccountConfirm)
		return
	}
	if err := s.d.Accounts.DeleteAccount(r.Context(), base, name); err != nil {
		s.writeAccountError(w, r, err, base, "delete_account", msgAccountDeleteBusy)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) restrictPublic(w http.ResponseWriter, r *http.Request) {
	base, ok := s.pathName(w, r)
	if !ok {
		return
	}
	var in struct {
		Kind   engine.WarningKind `json:"kind"`
		Object string             `json:"object"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Invalid request.")
		return
	}
	if err := s.d.Accounts.RestrictPublic(r.Context(), base, in.Kind, in.Object); err != nil {
		s.writeAccountError(w, r, err, base, "restrict_public", msgAccountBusy)
		return
	}
	// Restricted: no more errors. List unreadable: absent, the console rereads.
	out := map[string]any{}
	if ws, err := s.d.Accounts.AccountWarnings(r.Context(), base); err != nil {
		s.log.Warn("diverted paths unreadable after the restriction", append([]any{"project", base, "step", "account_warnings", "cause", causeOf(err)}, sqlstate(err)...)...)
	} else {
		out["warnings"] = toWarningBodies(ws)
	}
	writeJSON(w, http.StatusOK, out)
}
