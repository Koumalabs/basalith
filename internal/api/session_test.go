package api

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sessionCookie(t *testing.T, resp *http.Response) *http.Cookie {
	t.Helper()
	for _, c := range resp.Cookies() {
		if c.Name == cookieName {
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func TestLogin_Success(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	w := e.do(loginReq(testEmail, testPassword))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	c := sessionCookie(t, w.Result())
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Secure {
		t.Fatalf("cookie attributes: %+v", c)
	}
	raw := w.Header().Get("Set-Cookie")
	if !strings.Contains(raw, "HttpOnly") || !strings.Contains(raw, "SameSite=Strict") || strings.Contains(raw, "Secure") {
		t.Fatalf("Set-Cookie %q", raw)
	}
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["email"] != testEmail || body["csrfToken"] == "" {
		t.Fatalf("corps %v", body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("Cache-Control absent")
	}

	// GET /api/v1/session returns the same thing.
	r := newReq(http.MethodGet, "/api/v1/session", "")
	r.AddCookie(c)
	w2 := e.do(r)
	var got map[string]string
	if err := json.Unmarshal(w2.Body.Bytes(), &got); err != nil || got["email"] != testEmail || got["csrfToken"] != body["csrfToken"] {
		t.Fatalf("GET session: %d %s", w2.Code, w2.Body)
	}
}

func TestLogin_SecureOverTLS(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := loginReq(testEmail, testPassword)
	r.TLS = &tls.ConnectionState{}
	w := e.do(r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if c := sessionCookie(t, w.Result()); !c.Secure {
		t.Fatal("cookie without Secure on TLS")
	}
}

func TestLogin_UnknownEmailSameShape(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var dummies atomic.Int32
	e.srv.dummy = func(string) { dummies.Add(1) }

	bad := e.do(loginReq(testEmail, "wrong password!!"))
	unk := e.do(loginReq("nobody@example.com", "wrong password!!"))
	if bad.Code != http.StatusUnauthorized || unk.Code != bad.Code {
		t.Fatalf("statuses %d and %d", bad.Code, unk.Code)
	}
	if bad.Body.String() != unk.Body.String() {
		t.Fatalf("different bodies: %s / %s", bad.Body, unk.Body)
	}
	ae := expectError(t, unk, http.StatusUnauthorized, "unauthorized")
	if ae.Error.Message != "Wrong email or password." {
		t.Fatalf("message %q", ae.Error.Message)
	}
	if dummies.Load() != 1 {
		t.Fatalf("DummyVerify called %d times, expected 1", dummies.Load())
	}
	if len(unk.Result().Cookies()) != 0 {
		t.Fatal("cookie set on failure")
	}
}

func TestLogin_RateLimited(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var verifies atomic.Int32
	real := e.srv.verify
	e.srv.verify = func(enc, pw string) (bool, error) { verifies.Add(1); return real(enc, pw) }

	for i := range 5 {
		if w := e.do(loginReq(testEmail, "wrong password!!")); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d", i+1, w.Code)
		}
	}
	w := e.do(loginReq(testEmail, testPassword))
	ae := expectError(t, w, http.StatusTooManyRequests, "rate_limited")
	secs, err := strconv.Atoi(w.Header().Get("Retry-After"))
	if err != nil || secs <= 0 || secs > 15*60 {
		t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
	}
	if ae.Error.Message != "Too many attempts. Try again in 15 min." {
		t.Fatalf("message %q", ae.Error.Message)
	}
	if verifies.Load() != 5 {
		t.Fatalf("password verified %d times, expected 5 (not on the blocked attempt)", verifies.Load())
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("cookie set while blocked")
	}

	// Another IP is not blocked.
	r := loginReq(testEmail, testPassword)
	r.RemoteAddr = "198.51.100.7:4000"
	if w := e.do(r); w.Code != http.StatusOK {
		t.Fatalf("other IP: status %d", w.Code)
	}
}

func TestLogin_SuccessResetsCounters(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for range 4 {
		e.do(loginReq(testEmail, "wrong password!!"))
	}
	e.login(t)
	for i := range 4 {
		if w := e.do(loginReq(testEmail, "wrong password!!")); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d after success: status %d", i+1, w.Code)
		}
	}
}

func TestLogin_IgnoresXForwardedFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for i := range 6 {
		r := loginReq(testEmail, "wrong password!!")
		r.Header.Set("X-Forwarded-For", "203.0.113."+strconv.Itoa(i))
		w := e.do(r)
		if i == 5 && w.Code != http.StatusTooManyRequests {
			t.Fatalf("6th attempt: status %d, is X-Forwarded-For taken into account?", w.Code)
		}
	}
}

func TestLogin_CrossOrigin(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cases := []struct {
		name   string
		header string
		value  string
		status int
	}{
		{"foreign origin", "Origin", "http://evil.example", http.StatusForbidden},
		{"null origin", "Origin", "null", http.StatusForbidden},
		{"same host other port", "Origin", "http://localhost:9999", http.StatusForbidden},
		{"same origin", "Origin", "http://localhost:7400", http.StatusOK},
		{"cross-site", "Sec-Fetch-Site", "cross-site", http.StatusForbidden},
		{"same-site", "Sec-Fetch-Site", "same-site", http.StatusForbidden},
		{"same-origin", "Sec-Fetch-Site", "same-origin", http.StatusOK},
	}
	for _, c := range cases {
		r := loginReq(testEmail, testPassword)
		r.Header.Set(c.header, c.value)
		w := e.do(r)
		if w.Code != c.status {
			t.Errorf("%s: status %d, expected %d", c.name, w.Code, c.status)
			continue
		}
		if c.status == http.StatusForbidden {
			expectError(t, w, http.StatusForbidden, "csrf")
		}
	}
}

func TestLogin_BadRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var verifies atomic.Int32
	e.srv.verify = func(string, string) (bool, error) { verifies.Add(1); return false, nil }
	e.srv.dummy = func(string) { verifies.Add(1) }

	cases := map[string]string{
		"invalid JSON":      `{"email":`,
		"unknown field":     `{"email":"a@b.c","password":"x","admin":true}`,
		"extra data":        `{"email":"a@b.c","password":"x"} {}`,
		"wrong type":        `{"email":1,"password":"x"}`,
		"email too long":    `{"email":"` + strings.Repeat("a", 255) + `","password":"x"}`,
		"password too long": `{"email":"a@b.c","password":"` + strings.Repeat("p", 1025) + `"}`,
		"corps > 64 Kio":    `{"email":"a@b.c","password":"x","pad":"` + strings.Repeat("z", 70<<10) + `"}`,
	}
	for name, body := range cases {
		w := e.do(newReq(http.MethodPost, "/api/v1/session", body))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", name, w.Code)
			continue
		}
		expectError(t, w, http.StatusBadRequest, "bad_request")
	}
	if verifies.Load() != 0 {
		t.Fatalf("%d verifications on invalid requests", verifies.Load())
	}
	// Invalid requests do not count as attempts.
	for range 5 {
		e.do(newReq(http.MethodPost, "/api/v1/session", `{"email":`))
	}
	e.srv.verify = func(string, string) (bool, error) { return true, nil }
	if w := e.do(loginReq(testEmail, testPassword)); w.Code != http.StatusOK {
		t.Fatalf("after invalid requests: status %d", w.Code)
	}
	// Exact limits accepted.
	e.srv.verify = func(string, string) (bool, error) { return false, nil }
	r := loginReq(strings.Repeat("a", 254), strings.Repeat("p", 1024))
	r.RemoteAddr = "198.51.100.9:1"
	if w := e.do(r); w.Code != http.StatusUnauthorized {
		t.Fatalf("at the limits: status %d", w.Code)
	}
}

func TestLogin_ConcurrentVerifyCap(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.srv.semTimeout = 100 * time.Millisecond
	release := make(chan struct{})
	var running, peak atomic.Int32
	e.srv.verify = func(string, string) (bool, error) {
		n := running.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		<-release
		running.Add(-1)
		return false, nil
	}

	// Two sign-ins take the two slots.
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() {
			r := loginReq(testEmail, "wrong password!!")
			r.RemoteAddr = "198.51.100." + strconv.Itoa(i+1) + ":1"
			e.do(r)
		})
	}
	deadline := time.Now().Add(5 * time.Second)
	for running.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the two verifications did not start")
		}
		time.Sleep(time.Millisecond)
	}

	// The third waits then gives up.
	r := loginReq(testEmail, "wrong password!!")
	r.RemoteAddr = "198.51.100.50:1"
	w := e.do(r)
	ae := expectError(t, w, http.StatusTooManyRequests, "rate_limited")
	if w.Header().Get("Retry-After") != "5" {
		t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
	}
	if ae.Error.Message != "Too many sign-ins in progress, try again in a few seconds." {
		t.Fatalf("message %q", ae.Error.Message)
	}
	close(release)
	wg.Wait()
	if peak.Load() != 2 {
		t.Fatalf("peak of %d simultaneous verifications", peak.Load())
	}
}

func TestLogin_BlockedDoesNotTakeSemaphore(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.srv.semTimeout = 50 * time.Millisecond
	for range 5 {
		e.do(loginReq(testEmail, "wrong password!!"))
	}
	// Slots taken: a blocked client gets the limiter's 429, right away.
	e.srv.sem <- struct{}{}
	e.srv.sem <- struct{}{}
	defer func() { <-e.srv.sem; <-e.srv.sem }()
	w := e.do(loginReq(testEmail, testPassword))
	ae := expectError(t, w, http.StatusTooManyRequests, "rate_limited")
	if !strings.HasPrefix(ae.Error.Message, "Too many attempts.") {
		t.Fatalf("message %q", ae.Error.Message)
	}
}
