package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cacheaccess"
	"github.com/basalith/basalith/internal/store"
)

type fakeCacheAccesses struct {
	mu       sync.Mutex
	calls    []string
	accesses []cacheaccess.Access
	listErr  error
	create   func(string) (cacheaccess.Credentials, error)
	reset    func(string) (cacheaccess.Credentials, error)
	del      func(string) error
}

func (f *fakeCacheAccesses) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeCacheAccesses) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeCacheAccesses) List(context.Context) ([]cacheaccess.Access, error) {
	f.record("list")
	return f.accesses, f.listErr
}

func (f *fakeCacheAccesses) Create(_ context.Context, name string) (cacheaccess.Credentials, error) {
	f.record("create " + name)
	if f.create != nil {
		return f.create(name)
	}
	return fakeCacheCreds(name, "S3cretS3cret"), nil
}

func (f *fakeCacheAccesses) ResetPassword(_ context.Context, name string) (cacheaccess.Credentials, error) {
	f.record("reset " + name)
	if f.reset != nil {
		return f.reset(name)
	}
	return fakeCacheCreds(name, "N3wN3wN3w"), nil
}

func (f *fakeCacheAccesses) Delete(_ context.Context, name string) error {
	f.record("delete " + name)
	if f.del != nil {
		return f.del(name)
	}
	return nil
}

func fakeCacheCreds(name, pw string) cacheaccess.Credentials {
	return cacheaccess.Credentials{
		Name: name, Password: pw, URL: "rediss://" + name + ":" + pw + "@db.example.com:6380", KeyPrefix: name + ":",
	}
}

var cacheNow = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

// newCacheEnv: a signed-in session, the cache module on, a recent sample,
// and a fake service.
func newCacheEnv(t *testing.T) (*pEnv, *fakeCacheAccesses) {
	t.Helper()
	e := newPEnv(t)
	f := &fakeCacheAccesses{}
	sample := store.CacheSample{At: cacheNow.Add(-40 * time.Second), Used: 10 << 20, Max: 64 << 20, Evicted: 7, AuthFailures: 95, Clients: 4}
	e.srv.d.Cache = &CacheSource{
		Port: 6380, Host: "db.example.com", Now: func() time.Time { return cacheNow },
		Latest:   func(context.Context) (store.CacheSample, bool, error) { return sample, true, nil },
		Accesses: f,
	}
	return e, f
}

func TestCacheAccess_GetModuleOff(t *testing.T) {
	e := newPEnv(t)
	w := e.call("GET", "/api/v1/cache", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.JSONEq(t, `{"enabled":false}`, w.Body.String())

	// The source of GET /server without a service: off as well.
	e.srv.d.Cache = &CacheSource{Port: 6380}
	w = e.call("GET", "/api/v1/cache", "")
	assert.JSONEq(t, `{"enabled":false}`, w.Body.String())
}

func TestCacheAccess_Get(t *testing.T) {
	e, f := newCacheEnv(t)
	e.srv.d.CertMode = "letsencrypt"
	created := time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC)
	f.accesses = []cacheaccess.Access{
		{Name: "app", Clients: 3, Created: created, State: cacheaccess.StateOK},
		{Name: "old", State: cacheaccess.StateDeleting},
		{Name: "Hand", Clients: 1, State: cacheaccess.StateCustom},
	}
	var since time.Time
	e.srv.d.Cache.Since = func(_ context.Context, t time.Time) ([]store.CacheSample, error) {
		since = t
		return []store.CacheSample{
			{At: cacheNow.Add(-9 * time.Minute), AuthFailures: 90},
			{At: cacheNow.Add(-5 * time.Minute), AuthFailures: 100},
			// Valkey restarted: the counter starts again from zero.
			{At: cacheNow.Add(-40 * time.Second), AuthFailures: 6},
		}, nil
	}
	w := e.call("GET", "/api/v1/cache", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.JSONEq(t, `{"enabled":true,"host":"db.example.com","port":6380,"tls":"domain",
		"valkey":{"usedBytes":10485760,"maxBytes":67108864,"evictedKeys":7,"clients":4,"authFailures10m":16,"startedAt":null},
		"accesses":[
			{"name":"app","clients":3,"createdAt":"2026-12-01T08:30:00Z","state":"ok"},
			{"name":"old","clients":0,"createdAt":null,"state":"deleting"},
			{"name":"Hand","clients":1,"createdAt":null,"state":"custom"}]}`, w.Body.String())
	assert.Equal(t, cacheNow.Add(-10*time.Minute-30*time.Second), since)
}

func TestCacheAccess_GetSelfSigned(t *testing.T) {
	e, _ := newCacheEnv(t)
	e.srv.d.CertMode = "selfsigned"
	e.srv.d.CertPEM = func(context.Context) []byte { return []byte("-----BEGIN CERTIFICATE-----\nX\n") }
	w := e.call("GET", "/api/v1/cache", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got map[string]any
	require.NoError(t, jsonDecode(w, &got))
	assert.Equal(t, "selfsigned", got["tls"])
	assert.Equal(t, "-----BEGIN CERTIFICATE-----\nX\n", got["ca"])
	assert.Equal(t, []any{}, got["accesses"], "an empty list, never null")
}

func TestCacheAccess_GetNoNumbers(t *testing.T) {
	e, _ := newCacheEnv(t)
	// No sample for three passes: Valkey is not answering the collector.
	e.srv.d.Cache.Latest = func(context.Context) (store.CacheSample, bool, error) {
		return store.CacheSample{At: cacheNow.Add(-4 * time.Minute), Used: 1}, true, nil
	}
	e.srv.d.Cache.Since = func(context.Context, time.Time) ([]store.CacheSample, error) {
		t.Fatal("no recent sample: no window read")
		return nil, nil
	}
	w := e.call("GET", "/api/v1/cache", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"valkey":{"usedBytes":null,"maxBytes":null,"evictedKeys":null,"clients":null,"authFailures10m":null,"startedAt":null}`)

	// A recent sample, but the window unreadable or too short: the failed
	// logins only are null.
	e.srv.d.Cache.Latest = func(context.Context) (store.CacheSample, bool, error) {
		return store.CacheSample{At: cacheNow.Add(-30 * time.Second), Used: 1}, true, nil
	}
	e.srv.d.Cache.Since = func(context.Context, time.Time) ([]store.CacheSample, error) { return nil, errors.New("store down") }
	w = e.call("GET", "/api/v1/cache", "")
	assert.Contains(t, w.Body.String(), `"usedBytes":1,`)
	assert.Contains(t, w.Body.String(), `"authFailures10m":null`)
	e.srv.d.Cache.Since = func(context.Context, time.Time) ([]store.CacheSample, error) {
		return []store.CacheSample{{At: cacheNow.Add(-30 * time.Second), AuthFailures: 3}}, nil
	}
	w = e.call("GET", "/api/v1/cache", "")
	assert.Contains(t, w.Body.String(), `"authFailures10m":null`)
}

func TestCacheAccess_GetValkeyUnreachable(t *testing.T) {
	e, f := newCacheEnv(t)
	f.listErr = fmt.Errorf("list the cache users: %w", cacheaccess.ErrUnavailable)
	w := e.call("GET", "/api/v1/cache", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var got map[string]any
	require.NoError(t, jsonDecode(w, &got))
	assert.Equal(t, []any{}, got["accesses"])
	assert.Equal(t, msgCacheUnavailable, got["accessesError"])

	// Any other failure: the page still answers, the cause in the log only.
	f.listErr = errBoom
	w = e.call("GET", "/api/v1/cache", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NoError(t, jsonDecode(w, &got))
	assert.Equal(t, msgInternal, got["accessesError"])
}

func TestCacheAccess_Create(t *testing.T) {
	e, f := newCacheEnv(t)
	w := e.call("POST", "/api/v1/cache/accesses", `{"name":"app"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.JSONEq(t, `{"name":"app","url":"rediss://app:S3cretS3cret@db.example.com:6380","keyPrefix":"app:"}`, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, []string{"create app"}, f.called())
}

func TestCacheAccess_CreateWithCAAndWarning(t *testing.T) {
	e, f := newCacheEnv(t)
	f.create = func(name string) (cacheaccess.Credentials, error) {
		c := fakeCacheCreds(name, "S3cretS3cret")
		c.CA, c.Warning = "PEM", "Run sudo basalith doctor."
		return c, nil
	}
	w := e.call("POST", "/api/v1/cache/accesses", `{"name":"app"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.JSONEq(t, `{"name":"app","url":"rediss://app:S3cretS3cret@db.example.com:6380","keyPrefix":"app:","ca":"PEM","warning":"Run sudo basalith doctor."}`, w.Body.String())
}

func TestCacheAccess_CreateBadBody(t *testing.T) {
	e, f := newCacheEnv(t)
	expectError(t, e.call("POST", "/api/v1/cache/accesses", `{"name":"app","extra":1}`), 400, "bad_request")
	expectError(t, e.call("POST", "/api/v1/cache/accesses", `not json`), 400, "bad_request")
	assert.Empty(t, f.called())
}

func TestCacheAccess_Password(t *testing.T) {
	e, f := newCacheEnv(t)
	w := e.call("POST", "/api/v1/cache/accesses/app/password", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"name":"app","url":"rediss://app:N3wN3wN3w@db.example.com:6380","keyPrefix":"app:"}`, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.Equal(t, []string{"reset app"}, f.called())
}

func TestCacheAccess_Delete(t *testing.T) {
	e, f := newCacheEnv(t)
	w := e.call("DELETE", "/api/v1/cache/accesses/app", `{"confirm":"app"}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Empty(t, w.Body.String())
	assert.Equal(t, []string{"delete app"}, f.called())
}

func TestCacheAccess_DeleteConfirmMismatch(t *testing.T) {
	e, f := newCacheEnv(t)
	got := expectError(t, e.call("DELETE", "/api/v1/cache/accesses/app", `{"confirm":"ap"}`), 400, "confirm_mismatch")
	assert.Equal(t, msgCacheConfirm, got.Error.Message)
	expectError(t, e.call("DELETE", "/api/v1/cache/accesses/app", `{}`), 400, "confirm_mismatch")
	expectError(t, e.call("DELETE", "/api/v1/cache/accesses/app", `{"confirm":"app","x":1}`), 400, "bad_request")
	expectError(t, e.call("DELETE", "/api/v1/cache/accesses/app", ``), 400, "bad_request")
	assert.Empty(t, f.called())
}

// A user made by hand may have a name outside the format: the API leaves
// the name to the service, which deletes it.
func TestCacheAccess_DeleteCustomName(t *testing.T) {
	e, f := newCacheEnv(t)
	w := e.call("DELETE", "/api/v1/cache/accesses/Hand.User", `{"confirm":"Hand.User"}`)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, []string{"delete Hand.User"}, f.called())
}

func TestCacheAccess_ModuleOffRoutes(t *testing.T) {
	e := newPEnv(t)
	for _, c := range [][3]string{
		{"POST", "/api/v1/cache/accesses", `{"name":"app"}`},
		{"POST", "/api/v1/cache/accesses/app/password", ""},
		{"DELETE", "/api/v1/cache/accesses/app", `{"confirm":"app"}`},
	} {
		got := expectError(t, e.call(c[0], c[1], c[2]), 409, "cache_off")
		assert.Equal(t, msgCacheOff, got.Error.Message)
	}
}

func TestCacheAccess_ErrorsMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
		msg    string
	}{
		{fmt.Errorf("%w: %q must be...", cacheaccess.ErrInvalidName, "app"), 400, "invalid_name",
			"app is not a valid access name: 1 to 48 characters (lowercase letters, digits, - and _), starting with a letter."},
		{fmt.Errorf("%w: %q", cacheaccess.ErrNameReserved, "app"), 422, "cache_name_reserved",
			"app is reserved: the name default and the names starting with basalith belong to Valkey and Basalith."},
		{fmt.Errorf("%w: %q", cacheaccess.ErrExists, "app"), 409, "cache_access_exists", "An access named app already exists."},
		{fmt.Errorf("%w: %q", cacheaccess.ErrCustom, "app"), 409, "cache_access_custom",
			"app has custom rules set by hand in Valkey: Basalith can only delete it."},
		{fmt.Errorf("%w: %q", cacheaccess.ErrDeleting, "app"), 409, "cache_access_deleting",
			"The deletion of app is not finished: delete it again to finish."},
		{cacheaccess.ErrOff, 409, "cache_off", msgCacheOff},
		{fmt.Errorf("%w: %q", cacheaccess.ErrNotFound, "app"), 404, "cache_access_not_found", "No access named app."},
		{fmt.Errorf("list: %w", cacheaccess.ErrUnavailable), 503, "cache_unavailable", msgCacheUnavailable},
		{fmt.Errorf("%w: %w: the cache lock file is missing", cacheaccess.ErrUnavailable, cacheaccess.ErrLockMissing), 503, "cache_lock_missing",
			"The cache lock file /var/lib/basalith/cache.lock is missing: run sudo basalith upgrade."},
		{fmt.Errorf("keys: %w", cacheaccess.ErrTimeout), 504, "cache_timeout",
			"Valkey took too long to delete the keys of app: the access is disabled; delete it again to finish."},
		{fmt.Errorf("save: %w", cacheaccess.ErrReplied), 502, "cache_refused", "Valkey refused the change: run sudo basalith doctor."},
		{errBoom, 500, "internal", msgInternal},
	}
	for _, c := range cases {
		t.Run(c.code, func(t *testing.T) {
			e, f := newCacheEnv(t)
			f.create = func(string) (cacheaccess.Credentials, error) { return cacheaccess.Credentials{}, c.err }
			f.reset = f.create
			f.del = func(string) error { return c.err }
			for _, r := range [][3]string{
				{"POST", "/api/v1/cache/accesses", `{"name":"app"}`},
				{"POST", "/api/v1/cache/accesses/app/password", ""},
				{"DELETE", "/api/v1/cache/accesses/app", `{"confirm":"app"}`},
			} {
				got := expectError(t, e.call(r[0], r[1], r[2]), c.status, c.code)
				assert.Equal(t, c.msg, got.Error.Message, r[1])
			}
		})
	}
}

// The routes go through the session and CSRF checks like every other.
func TestCacheAccess_SessionAndCSRF(t *testing.T) {
	e, f := newCacheEnv(t)
	for _, c := range [][3]string{
		{"GET", "/api/v1/cache", ""},
		{"POST", "/api/v1/cache/accesses", `{"name":"app"}`},
		{"POST", "/api/v1/cache/accesses/app/password", ""},
		{"DELETE", "/api/v1/cache/accesses/app", `{"confirm":"app"}`},
	} {
		expectError(t, e.do(newReq(c[0], c[1], c[2])), 401, "unauthorized")
		if c[0] != "GET" {
			r := newReq(c[0], c[1], c[2])
			r.AddCookie(e.cookie)
			expectError(t, e.do(r), 403, "csrf")
		}
	}
	assert.Empty(t, f.called())
}

// The password never reaches the log, neither on success nor on failure.
func TestCacheAccess_NoPasswordInLog(t *testing.T) {
	e, f := newCacheEnv(t)
	e.call("POST", "/api/v1/cache/accesses", `{"name":"app"}`)
	e.call("POST", "/api/v1/cache/accesses/app/password", "")
	f.reset = func(string) (cacheaccess.Credentials, error) {
		return cacheaccess.Credentials{}, errors.New("rediss://app:Le4k3d@x failed")
	}
	e.call("POST", "/api/v1/cache/accesses/app/password", "")
	for _, s := range []string{"S3cretS3cret", "N3wN3wN3w", "Le4k3d"} {
		assert.NotContains(t, e.log.String(), s)
	}
}

// An empty or missing name: a message with a subject, never one starting
// with a space.
func TestCacheAccess_CreateEmptyName(t *testing.T) {
	e, f := newCacheEnv(t)
	f.create = func(name string) (cacheaccess.Credentials, error) {
		return cacheaccess.Credentials{}, cacheaccess.ValidateName(name)
	}
	for _, body := range []string{`{"name":""}`, `{}`} {
		got := expectError(t, e.call("POST", "/api/v1/cache/accesses", body), 400, "invalid_name")
		assert.Equal(t, "The access name is not valid: 1 to 48 characters (lowercase letters, digits, - and _), starting with a letter.", got.Error.Message)
	}
}
