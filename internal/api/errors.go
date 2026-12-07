package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"

	"github.com/jackc/pgx/v5/pgconn"
)

// API error codes.
const (
	codeBadRequest     = "bad_request"
	codeUnauthorized   = "unauthorized"
	codeCSRF           = "csrf"
	codeRateLimited    = "rate_limited"
	codeHostNotAllowed = "host_not_allowed"
	codeInternal       = "internal"
	codePoolerDown     = "pooler_unavailable"

	codeInvalidName     = "invalid_name"
	codeProjectExists   = "project_exists"
	codeProjectNotFound = "project_not_found"
	codeNotAProject     = "not_a_project"
	codeConfirmMismatch = "confirm_mismatch"

	codeCacheOff            = "cache_off"
	codeCacheNameReserved   = "cache_name_reserved"
	codeCacheUnavailable    = "cache_unavailable"
	codeCacheLockMissing    = "cache_lock_missing"
	codeCacheAccessExists   = "cache_access_exists"
	codeCacheAccessCustom   = "cache_access_custom"
	codeCacheAccessDeleting = "cache_access_deleting"
	codeCacheAccessNotFound = "cache_access_not_found"
	codeCacheTimeout        = "cache_timeout"
	codeCacheRefused        = "cache_refused"
)

// msgPoolerChanging: the PgBouncer admin console is not answering;
// the usual case is a change of the pooler port (about 10 s).
const msgPoolerChanging = "The pooler is not answering, maybe because it is changing port: try again in a few seconds. If it lasts, run \"sudo basalith doctor\"."

const msgInternal = "Internal error, see the console log."

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// writeJSON writes v as JSON with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes {"error":{"code":..., "message":...}}.
func writeError(w http.ResponseWriter, status int, code, message string) {
	var b errorBody
	b.Error.Code, b.Error.Message = code, message
	writeJSON(w, status, b)
}

var (
	dsnRe   = regexp.MustCompile(`postgres(?:ql)?://[^\s@]*@`)
	cacheRe = regexp.MustCompile(`rediss?://[^\s@]*@`)
)

// redact removes the credentials from connection URLs (Postgres and cache).
func redact(s string) string {
	return cacheRe.ReplaceAllString(dsnRe.ReplaceAllString(s, "postgresql://***@"), "rediss://***@")
}

// writeInternal answers 500 without revealing anything and only logs the step and
// the SQLSTATE, never the error text (Postgres copies values into it),
// like statusFail. Client gone (context.Canceled): 499, nothing in the log.
func writeInternal(w http.ResponseWriter, r *http.Request, log *slog.Logger, step string, err error) {
	if errors.Is(err, context.Canceled) {
		writeError(w, statusClientClosed, codeBadRequest, msgClientClosed)
		return
	}
	attrs := append([]any{"method", r.Method, "path", r.URL.Path, "step", step}, sqlstate(err)...)
	log.Error("internal error", attrs...)
	writeError(w, http.StatusInternalServerError, codeInternal, msgInternal)
}

// sqlstate returns the "sqlstate" log attribute of a Postgres error,
// nothing otherwise: the only detail of an error that the console logs.
func sqlstate(err error) []any {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return []any{"sqlstate", pe.Code}
	}
	return nil
}
