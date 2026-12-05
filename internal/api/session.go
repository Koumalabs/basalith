package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/store"
)

const (
	cookieName     = "basalith_session"
	maxEmailLen    = 254
	maxPasswordLen = 1024
	msgBadLogin    = "Wrong email or password."
)

type sessionBody struct {
	Email     string `json:"email"`
	CSRFToken string `json:"csrfToken"`
}

// decodeJSON reads exactly one JSON object with no unknown field.
func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the JSON object")
	}
	return nil
}

// clientIP: the connection's address, without the port. X-Forwarded-For is
// never read: the console is not behind a proxy.
func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// sameOrigin refuses a request coming from another origin, based on Origin and
// Sec-Fetch-Site when they are present.
func sameOrigin(r *http.Request) bool {
	if o := r.Header.Values("Origin"); len(o) > 0 {
		u, err := url.Parse(o[0])
		if err != nil || len(o) > 1 || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	if v := r.Header.Values("Sec-Fetch-Site"); len(v) > 0 && (len(v) > 1 || v[0] != "same-origin") {
		return false
	}
	return true
}

func ceilDiv(d, unit time.Duration) int64 { return int64((d + unit - 1) / unit) }

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeError(w, http.StatusForbidden, codeCSRF, "Request from another origin refused.")
		return
	}
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Invalid request.")
		return
	}
	if len(in.Email) > maxEmailLen || len(in.Password) > maxPasswordLen {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Email or password too long.")
		return
	}

	ip := clientIP(r)
	if ok, retry := s.d.Limiter.Attempt(ip, in.Email); !ok {
		w.Header().Set("Retry-After", strconv.FormatInt(ceilDiv(retry, time.Second), 10))
		writeError(w, http.StatusTooManyRequests, codeRateLimited,
			fmt.Sprintf("Too many attempts. Try again in %d min.", ceilDiv(retry, time.Minute)))
		return
	}

	admin, err := s.d.Store.AdminByEmail(r.Context(), in.Email)
	known := err == nil
	if err != nil && !errors.Is(err, store.ErrAdminNotFound) {
		writeInternal(w, r, s.log, "admin_lookup", err)
		return
	}

	if !s.acquireVerify(r.Context()) {
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusTooManyRequests, codeRateLimited,
			"Too many sign-ins in progress, try again in a few seconds.")
		return
	}
	var (
		ok   bool
		verr error
	)
	func() {
		defer func() { <-s.sem }()
		if known {
			ok, verr = s.verify(admin.PasswordHash, in.Password)
		} else {
			s.dummy(in.Password)
		}
	}()
	if verr != nil {
		writeInternal(w, r, s.log, "verify_password", verr)
		return
	}
	if !ok {
		writeError(w, http.StatusUnauthorized, codeUnauthorized, msgBadLogin)
		return
	}

	s.d.Limiter.Succeed(ip, in.Email)
	token, csrf, err := s.d.Store.CreateSession(r.Context(), admin.ID)
	if err != nil {
		writeInternal(w, r, s.log, "create_session", err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, sessionBody{Email: admin.Email, CSRFToken: csrf})
}

// acquireVerify takes a verification slot, waiting at most
// semTimeout (and not beyond the request).
func (s *server) acquireVerify(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, s.semTimeout)
	defer cancel()
	select {
	case s.sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *server) getSession(w http.ResponseWriter, r *http.Request) {
	a, ok := sessionFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, codeUnauthorized, "Sign-in required.")
		return
	}
	writeJSON(w, http.StatusOK, sessionBody{Email: a.sess.Email, CSRFToken: a.sess.CSRF})
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	a, ok := sessionFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, codeUnauthorized, "Sign-in required.")
		return
	}
	clearCookie(w, r)
	if err := s.d.Store.DeleteSession(r.Context(), a.token); err != nil {
		writeInternal(w, r, s.log, "delete_session", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// clearCookie clears the session cookie (Max-Age=0).
func clearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
}
