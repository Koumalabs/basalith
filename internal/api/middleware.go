package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/store"
)

const (
	csp = "default-src 'self'; img-src 'self' data:; style-src 'self'; " +
		"frame-ancestors 'none'; base-uri 'none'; form-action 'self'"
	maxBodyBytes = 64 << 10
	csrfHeader   = "X-CSRF-Token"
	pollHeader   = "X-Basalith-Poll"
)

// CSPWithStyleNonce returns the console's CSP with an additional style nonce:
// CodeMirror injects its style sheets in <style> tags, which
// "style-src 'self'" alone refuses. The nonce is valid for a single response.
func CSPWithStyleNonce(nonce string) string {
	return strings.Replace(csp, "style-src 'self';", "style-src 'self' 'nonce-"+nonce+"';", 1)
}

// Protect refuses any request whose Host header is not allowed, which
// blocks DNS rebinding, then sets the security headers on all
// responses. The Host check comes before everything else, cookies
// included. A host:port entry is exact; an entry without a port allows that
// name on any port; loopback names pass on any port
// (ssh -L tunnel). Names compared case-insensitively.
func Protect(h http.Handler, allowedHosts []string) http.Handler {
	hosts := newHostMatcher(allowedHosts)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Content-Security-Policy", csp)
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("X-Frame-Options", "DENY")
		if !hosts.allows(r.Host) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				hd.Set("Cache-Control", "no-store")
			}
			writeError(w, http.StatusMisdirectedRequest, codeHostNotAllowed, "Host not allowed.")
			return
		}
		h.ServeHTTP(w, r)
	})
}

type hostMatcher struct {
	names map[string]bool // name alone: any port
	exact map[string]bool // name|port
}

var loopbackNames = map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true}

func newHostMatcher(entries []string) hostMatcher {
	m := hostMatcher{names: map[string]bool{}, exact: map[string]bool{}}
	for _, e := range entries {
		name, port, ok := splitHost(e, true)
		switch {
		case !ok:
		case port == "":
			m.names[name] = true
		default:
			m.exact[name+"|"+port] = true
		}
	}
	return m
}

func (m hostMatcher) allows(host string) bool {
	name, port, ok := splitHost(host, false)
	if !ok {
		return false
	}
	return loopbackNames[name] || m.names[name] || (port != "" && m.exact[name+"|"+port])
}

// splitHost splits "name", "name:port", "[v6]" or "[v6]:port" into name
// (lowercase, without brackets) and numeric port, possibly empty. A bare
// IPv6 is only accepted in the configuration (bareV6).
func splitHost(s string, bareV6 bool) (name, port string, ok bool) {
	s = strings.ToLower(s)
	if n, p, err := net.SplitHostPort(s); err == nil {
		if p == "" || len(p) > 5 || strings.Trim(p, "0123456789") != "" {
			return "", "", false
		}
		name, port = n, p
	} else if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		name = s[1 : len(s)-1]
	} else if !strings.Contains(s, ":") {
		name = s
	} else if ip, err := netip.ParseAddr(s); bareV6 && err == nil && ip.Is6() {
		name = s
	} else {
		return "", "", false
	}
	if name == "" || strings.ContainsAny(name, "[]") {
		return "", "", false
	}
	return name, port, true
}

// apiHeaders forbids caching and limits the body (bodyLimit).
func apiHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, bodyLimit(r.URL.Path))
		h.ServeHTTP(w, r)
	})
}

// bodyLimit: 1 MB for the explorer (/projects/{name}/db/..., never
// /projects/{name}/db alone, which is not a route) and for accounts
// (/projects/{name}/accounts and beyond: creation happens on
// /accounts itself, and a Custom account can list hundreds of
// tables), 64 KB elsewhere.
func bodyLimit(p string) int64 {
	seg, deeper := projectSubPath(p)
	switch {
	case seg == "db" && deeper:
		return maxDBBodyBytes
	case seg == "accounts":
		return maxAccountsBodyBytes
	}
	return maxBodyBytes
}

// projectSubPath: the segment that follows /api/v1/projects/{name}/ ("db",
// "accounts"...), "" if there is none; deeper: a "/" follows it.
func projectSubPath(p string) (seg string, deeper bool) {
	rest, ok := strings.CutPrefix(p, "/api/v1/projects/")
	if !ok {
		return "", false
	}
	_, after, ok := strings.Cut(rest, "/")
	if !ok {
		return "", false
	}
	seg, _, deeper = strings.Cut(after, "/")
	return seg, deeper
}

type ctxKey struct{}

type authed struct {
	token string
	sess  store.Session
}

func sessionFrom(ctx context.Context) (authed, bool) {
	a, ok := ctx.Value(ctxKey{}).(authed)
	return a, ok
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// requireSession requires a valid session for every /api/v1/* except
// POST /api/v1/session, then the CSRF token for every unsafe method.
// A request marked X-Basalith-Poll: 1 does not extend the session.
// DELETE /api/v1/session without a valid session answers 204 directly,
// clearing the cookie: there is nothing to close.
func (s *server) requireSession(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isSession := r.URL.Path == "/api/v1/session"
		if isSession && r.Method == http.MethodPost {
			h.ServeHTTP(w, r)
			return
		}
		logout := isSession && r.Method == http.MethodDelete

		var sess store.Session
		c, err := r.Cookie(cookieName)
		if err == nil && c.Value != "" {
			// The interface's periodic polling does not count as activity.
			poll := r.Header.Get(pollHeader) == "1"
			sess, err = s.d.Store.LookupSession(r.Context(), c.Value, !poll)
			if err != nil && !errors.Is(err, store.ErrSessionNotFound) {
				writeInternal(w, r, s.log, "session_lookup", err)
				return
			}
		} else {
			err = store.ErrSessionNotFound
		}
		if err != nil {
			if logout {
				clearCookie(w, r)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "Sign-in required.")
			return
		}

		if !safeMethod(r.Method) {
			got := r.Header.Get(csrfHeader)
			if got == "" || sess.CSRF == "" ||
				subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRF)) != 1 {
				writeError(w, http.StatusForbidden, codeCSRF, "Missing or invalid CSRF token.")
				return
			}
		}
		ctx := context.WithValue(r.Context(), ctxKey{}, authed{token: c.Value, sess: sess})
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// statusRecorder keeps the response status for the log.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// logRequests writes one line per request: method, path (without the
// query), status and duration. Never a body, cookie or header.
func (s *server) logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		h.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		s.log.Info("request", "method", r.Method, "path", r.URL.Path,
			"status", status, "duration", time.Since(start))
	})
}
