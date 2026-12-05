package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/basalith/basalith/internal/auth"
	"github.com/basalith/basalith/internal/store"
)

const (
	testHost     = "localhost:7400"
	testEmail    = "admin@example.com"
	testPassword = "correct horse battery"
)

// fakeStore is an in-memory SessionStore.
type fakeStore struct {
	mu       sync.Mutex
	admins   map[string]store.Admin
	sessions map[string]store.Session
	lookups  int
	touches  []bool // touch value of each LookupSession
	n        int
	lookErr  error
}

// testHash: hash of testPassword, computed once (argon2id is slow under -race).
var testHash = sync.OnceValues(func() (string, error) { return auth.HashPassword(testPassword) })

func newFakeStore(t *testing.T) *fakeStore {
	t.Helper()
	hash, err := testHash()
	if err != nil {
		t.Fatal(err)
	}
	return &fakeStore{
		admins:   map[string]store.Admin{testEmail: {ID: 1, Email: testEmail, PasswordHash: hash}},
		sessions: map[string]store.Session{},
	}
}

func (f *fakeStore) AdminByEmail(_ context.Context, email string) (store.Admin, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.admins[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return store.Admin{}, store.ErrAdminNotFound
	}
	return a, nil
}

func (f *fakeStore) CreateSession(_ context.Context, adminID int64) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	token := "tok-secret-" + strings.Repeat("x", f.n)
	csrf := "csrf-secret-" + strings.Repeat("y", f.n)
	var email string
	for _, a := range f.admins {
		if a.ID == adminID {
			email = a.Email
		}
	}
	f.sessions[token] = store.Session{AdminID: adminID, Email: email, CSRF: csrf, ExpiresAt: time.Now().Add(time.Hour)}
	return token, csrf, nil
}

func (f *fakeStore) LookupSession(_ context.Context, token string, touch bool) (store.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	f.touches = append(f.touches, touch)
	if f.lookErr != nil {
		return store.Session{}, f.lookErr
	}
	s, ok := f.sessions[token]
	if !ok {
		return store.Session{}, store.ErrSessionNotFound
	}
	return s, nil
}

func (f *fakeStore) DeleteSession(_ context.Context, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sessions, token)
	return nil
}

func (f *fakeStore) lastTouch() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.touches[len(f.touches)-1]
}

func (f *fakeStore) lookupCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lookups
}

// syncBuffer is a log buffer safe for concurrent use.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type testEnv struct {
	store *fakeStore
	srv   *server
	h     http.Handler
	log   *syncBuffer
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	fs := newFakeStore(t)
	buf := &syncBuffer{}
	d := Deps{
		Store:        fs,
		Limiter:      auth.NewLimiter(nil),
		AllowedHosts: []string{testHost, "127.0.0.1:7400"},
		Log:          slog.New(slog.NewTextHandler(buf, nil)),
	}
	s := newServer(d)
	return &testEnv{store: fs, srv: s, h: s.handler(), log: buf}
}

func (e *testEnv) do(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func newReq(method, path, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	r.Host = testHost
	r.RemoteAddr = "192.0.2.10:51234"
	return r
}

func loginReq(email, password string) *http.Request {
	b, _ := json.Marshal(map[string]string{"email": email, "password": password})
	return newReq(http.MethodPost, "/api/v1/session", string(b))
}

// login opens a session and returns the cookie and the CSRF token.
func (e *testEnv) login(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	w := e.do(loginReq(testEmail, testPassword))
	if w.Code != http.StatusOK {
		t.Fatalf("login: status %d, body %s", w.Code, w.Body)
	}
	var body struct{ CSRFToken string }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			return c, body.CSRFToken
		}
	}
	t.Fatal("login: no cookie")
	return nil, ""
}

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeError(t *testing.T, w *httptest.ResponseRecorder) apiError {
	t.Helper()
	var e apiError
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("unreadable error body %q: %v", w.Body, err)
	}
	return e
}

func expectError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) apiError {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, expected %d (body %s)", w.Code, status, w.Body)
	}
	e := decodeError(t, w)
	if e.Error.Code != code {
		t.Fatalf("code %q, expected %q", e.Error.Code, code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type %q", ct)
	}
	return e
}

var errBoom = errors.New("boom")
