package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const wantCSP = "default-src 'self'; img-src 'self' data:; style-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

func TestHostAllowlist(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c, _ := e.login(t)
	before := e.store.lookupCount()

	r := newReq(http.MethodGet, "/api/v1/session", "")
	r.Host = "evil.example"
	r.AddCookie(c)
	w := e.do(r)
	expectError(t, w, http.StatusMisdirectedRequest, "host_not_allowed")
	if n := e.store.lookupCount(); n != before {
		t.Fatalf("LookupSession called %d times with a refused Host", n-before)
	}
	if w.Header().Get("Content-Security-Policy") != wantCSP {
		t.Fatal("security headers missing on 421")
	}

	for _, host := range []string{"localhost:7400", "LOCALHOST:7400", "127.0.0.1:7400"} {
		r := newReq(http.MethodGet, "/api/v1/session", "")
		r.Host = host
		r.AddCookie(c)
		if w := e.do(r); w.Code != http.StatusOK {
			t.Fatalf("Host %s: status %d", host, w.Code)
		}
	}

	// Loopback names pass on any port; the rest is refused.
	for _, host := range []string{"evil.example:7400", "localhost:7400.evil.example", "localhost:", "localhost:abc", "127.0.0.1.evil.example:7400"} {
		r := newReq(http.MethodGet, "/api/v1/session", "")
		r.Host = host
		if w := e.do(r); w.Code != http.StatusMisdirectedRequest {
			t.Fatalf("Host %s: status %d, expected 421", host, w.Code)
		}
	}
}

func checkSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	want := map[string]string{
		"Content-Security-Policy": wantCSP,
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
		"X-Frame-Options":         "DENY",
	}
	for k, v := range want {
		if got := h.Get(k); got != v {
			t.Errorf("%s = %q, expected %q", k, got, v)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c, _ := e.login(t)

	r := newReq(http.MethodGet, "/api/v1/session", "")
	r.AddCookie(c)
	w := e.do(r)
	checkSecurityHeaders(t, w.Header())
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("Cache-Control absent")
	}

	// Unknown route: JSON 404, same headers.
	r = newReq(http.MethodGet, "/api/v1/nope", "")
	r.AddCookie(c)
	w = e.do(r)
	ae := expectError(t, w, http.StatusNotFound, "bad_request")
	if ae.Error.Message != "Unknown route." {
		t.Errorf("message %q", ae.Error.Message)
	}
	checkSecurityHeaders(t, w.Header())
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("Cache-Control missing on 404")
	}

	// Without a session: 401, same headers.
	w = e.do(newReq(http.MethodGet, "/api/v1/nope", ""))
	expectError(t, w, http.StatusUnauthorized, "unauthorized")
	checkSecurityHeaders(t, w.Header())
}

func TestProtect(t *testing.T) {
	t.Parallel()
	called := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusTeapot)
	})
	h := Protect(inner, []string{"localhost:7400"})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Host = "evil.example:7400"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMisdirectedRequest || called {
		t.Fatalf("status %d, called %v", w.Code, called)
	}
	checkSecurityHeaders(t, w.Header())

	r.Host = "localhost:7400"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusTeapot || !called {
		t.Fatalf("status %d, called %v", w.Code, called)
	}
	checkSecurityHeaders(t, w.Header())
	if w.Header().Get("Cache-Control") != "" {
		t.Error("Protect must not impose Cache-Control (reserved for the API)")
	}
}

func TestUnauthorized(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	w := e.do(newReq(http.MethodGet, "/api/v1/projects", ""))
	expectError(t, w, http.StatusUnauthorized, "unauthorized")

	// Unknown cookie: 401 too.
	r := newReq(http.MethodGet, "/api/v1/session", "")
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "unknown"})
	expectError(t, e.do(r), http.StatusUnauthorized, "unauthorized")
}

func TestLookupErrorIsInternal(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c, _ := e.login(t)
	e.store.lookErr = errBoom
	r := newReq(http.MethodGet, "/api/v1/session", "")
	r.AddCookie(c)
	w := e.do(r)
	ae := expectError(t, w, http.StatusInternalServerError, "internal")
	if ae.Error.Message != "Internal error, see the console log." {
		t.Errorf("message %q", ae.Error.Message)
	}
	if strings.Contains(w.Body.String(), "boom") {
		t.Error("the internal error leaks into the response")
	}
	// Logged by its step only, never by its text.
	if !strings.Contains(e.log.String(), "internal error") || !strings.Contains(e.log.String(), "step=session_lookup") {
		t.Errorf("the internal error is not logged: %s", e.log.String())
	}
	if strings.Contains(e.log.String(), "boom") {
		t.Error("the text of the internal error is logged")
	}
}

// Request canceled by the client while reading the session: 499, without
// an internal error in the log.
func TestLookupCanceledIs499(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c, _ := e.login(t)
	e.store.lookErr = context.Canceled
	r := newReq(http.MethodGet, "/api/v1/session", "")
	r.AddCookie(c)
	w := e.do(r)
	if w.Code != statusClientClosed {
		t.Fatalf("code %d", w.Code)
	}
	if strings.Contains(e.log.String(), "internal error") {
		t.Errorf("cancellation logged as an internal error: %s", e.log.String())
	}
}

func TestCSRF(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c, csrf := e.login(t)

	r := newReq(http.MethodDelete, "/api/v1/session", "")
	r.AddCookie(c)
	expectError(t, e.do(r), http.StatusForbidden, "csrf")

	r = newReq(http.MethodDelete, "/api/v1/session", "")
	r.AddCookie(c)
	r.Header.Set("X-CSRF-Token", "wrong")
	expectError(t, e.do(r), http.StatusForbidden, "csrf")

	r = newReq(http.MethodGet, "/api/v1/session", "")
	r.AddCookie(c)
	if w := e.do(r); w.Code != http.StatusOK {
		t.Fatalf("GET without a token: status %d", w.Code)
	}

	r = newReq(http.MethodDelete, "/api/v1/session", "")
	r.AddCookie(c)
	r.Header.Set("X-CSRF-Token", csrf)
	w := e.do(r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE with a token: status %d (%s)", w.Code, w.Body)
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("cookie not cleared: %q", w.Header().Get("Set-Cookie"))
	}

	// The session is deleted.
	r = newReq(http.MethodGet, "/api/v1/session", "")
	r.AddCookie(c)
	expectError(t, e.do(r), http.StatusUnauthorized, "unauthorized")
}

func TestLogoutWithoutSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, withCookie := range []bool{false, true} {
		r := newReq(http.MethodDelete, "/api/v1/session", "")
		if withCookie {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: "gone"})
		}
		w := e.do(r)
		if w.Code != http.StatusNoContent {
			t.Fatalf("cookie=%v: status %d", withCookie, w.Code)
		}
		if !strings.Contains(w.Header().Get("Set-Cookie"), "Max-Age=0") {
			t.Fatalf("cookie=%v: cookie not cleared", withCookie)
		}
	}
}

func TestLogDoesNotLeak(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c, csrf := e.login(t)
	r := newReq(http.MethodGet, "/api/v1/session?x=querysecret", "")
	r.AddCookie(c)
	e.do(r)
	// A wrong password logged too, without a leak.
	e.do(loginReq(testEmail, "wrong-password-secret"))

	log := e.log.String()
	for _, secret := range []string{testPassword, "wrong-password-secret", c.Value, csrf, "querysecret"} {
		if strings.Contains(log, secret) {
			t.Errorf("the log contains %q:\n%s", secret, log)
		}
	}
	for _, want := range []string{"method=POST", "path=/api/v1/session", "status=200", "status=401", "duration="} {
		if !strings.Contains(log, want) {
			t.Errorf("the log does not contain %q:\n%s", want, log)
		}
	}
}

func TestProtectHosts(t *testing.T) {
	t.Parallel()
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })
	h := Protect(inner, []string{"127.0.0.1:7400", "console.tail.ts.net", "c.ts.net:7400", "[fd7a::1]"})
	for host, want := range map[string]int{
		// Entry without a port: that name on any port, case ignored.
		"console.tail.ts.net:7400": http.StatusTeapot,
		"Console.Tail.TS.net:8443": http.StatusTeapot,
		"console.tail.ts.net":      http.StatusTeapot,
		"evil.example:7400":        http.StatusMisdirectedRequest,
		"tail.ts.net:7400":         http.StatusMisdirectedRequest,
		// Entry with a port: exact.
		"c.ts.net:7400": http.StatusTeapot,
		"c.ts.net:7401": http.StatusMisdirectedRequest,
		"c.ts.net":      http.StatusMisdirectedRequest,
		// Loopback on any port (ssh -L 8400:127.0.0.1:7400).
		"localhost:8400": http.StatusTeapot,
		"127.0.0.1:8400": http.StatusTeapot,
		"[::1]:8400":     http.StatusTeapot,
		"LOCALHOST:7400": http.StatusTeapot,
		// IPv6 in brackets.
		"[fd7a::1]:7400": http.StatusTeapot,
		"[fd7a::2]:7400": http.StatusMisdirectedRequest,
		"fd7a::1":        http.StatusMisdirectedRequest,
		// Non-numeric port: refused.
		"console.tail.ts.net:x":         http.StatusMisdirectedRequest,
		"localhost:7400.evil.example":   http.StatusMisdirectedRequest,
		"console.tail.ts.net:7400:7400": http.StatusMisdirectedRequest,
		"":                              http.StatusMisdirectedRequest,
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Host %q: status %d, expected %d", host, w.Code, want)
		}
	}
}

func TestPollDoesNotTouchSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c, _ := e.login(t)
	for _, tc := range []struct {
		header string
		touch  bool
	}{{"", true}, {"1", false}, {"0", true}, {"yes", true}} {
		r := newReq(http.MethodGet, "/api/v1/session", "")
		r.AddCookie(c)
		if tc.header != "" {
			r.Header.Set("X-Basalith-Poll", tc.header)
		}
		if w := e.do(r); w.Code != http.StatusOK {
			t.Fatalf("X-Basalith-Poll %q: status %d", tc.header, w.Code)
		}
		if got := e.store.lastTouch(); got != tc.touch {
			t.Errorf("X-Basalith-Poll %q: touch = %v, expected %v", tc.header, got, tc.touch)
		}
	}
}
