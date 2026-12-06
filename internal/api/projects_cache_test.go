package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/store"
)

const testCertPEM = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"

// newCacheEnv: the cache module on, the certificate in mode.
func newCacheEnv(t *testing.T, mode string) *pEnv {
	t.Helper()
	e := newPEnv(t)
	e.srv.d.Cache = &CacheSource{Port: 6380, Latest: func(context.Context) (store.CacheSample, bool, error) {
		return store.CacheSample{}, false, nil
	}}
	e.srv.d.CertMode = mode
	e.srv.d.CertPEM = func(context.Context) []byte {
		if mode != "selfsigned" {
			return nil
		}
		return []byte(testCertPEM)
	}
	return e
}

type cacheConn struct {
	URL           string  `json:"url"`
	KeyPrefix     string  `json:"keyPrefix"`
	PasswordShown bool    `json:"passwordShown"`
	CA            *string `json:"ca"`
}

func TestCreate_WithCache(t *testing.T) {
	for _, mode := range []string{"letsencrypt", "selfsigned"} {
		e := newCacheEnv(t, mode)
		w := e.call("POST", "/api/v1/projects", `{"name":"myapp","cache":true}`)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		var got struct {
			Connection struct {
				DatabaseURL string     `json:"databaseUrl"`
				Cache       *cacheConn `json:"cache"`
				Warning     string     `json:"warning"`
			} `json:"connection"`
		}
		require.NoError(t, jsonDecode(w, &got))
		require.NotNil(t, got.Connection.Cache, mode)
		c := got.Connection.Cache
		assert.Equal(t, "rediss://myapp:C4chePw@db.example.com:6380", c.URL)
		assert.Equal(t, "myapp:", c.KeyPrefix)
		assert.True(t, c.PasswordShown)
		assert.Empty(t, got.Connection.Warning)
		if mode == "selfsigned" {
			require.NotNil(t, c.CA, "IP mode: the served certificate")
			assert.Equal(t, testCertPEM, *c.CA)
		} else {
			assert.Nil(t, c.CA, "a public certificate needs no CA")
		}
		assert.Equal(t, []string{"create myapp with cache", "list"}, e.p.called())
		assert.NotContains(t, e.log.String(), "C4chePw")
	}

	// Without cache: no cache object.
	e := newCacheEnv(t, "letsencrypt")
	w := e.call("POST", "/api/v1/projects", `{"name":"plain"}`)
	require.Equal(t, http.StatusCreated, w.Code)
	assert.NotContains(t, w.Body.String(), `"cache":{`)
}

func TestCreate_CacheFails_WarningNotError(t *testing.T) {
	e := newCacheEnv(t, "letsencrypt")
	e.p.create = func(name string) (engine.Credentials, error) {
		c := fakeCreds(name, "S3cret")
		c.Warning = "The database is created, but its cache could not be added (Valkey did not answer). Add it from the console, or with sudo basalith project cache add myapp."
		return c, nil
	}
	w := e.call("POST", "/api/v1/projects", `{"name":"myapp","cache":true}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var got struct {
		Connection struct {
			DatabaseURL string    `json:"databaseUrl"`
			Cache       *struct{} `json:"cache"`
			Warning     string    `json:"warning"`
		} `json:"connection"`
	}
	require.NoError(t, jsonDecode(w, &got))
	assert.Contains(t, got.Connection.DatabaseURL, ":S3cret@", "the database password is still shown")
	assert.Nil(t, got.Connection.Cache)
	assert.Contains(t, got.Connection.Warning, "its cache could not be added")
}

func TestCreate_CacheModuleOff(t *testing.T) {
	e := newPEnv(t) // Cache nil: module off
	w := e.call("POST", "/api/v1/projects", `{"name":"myapp","cache":true}`)
	got := expectError(t, w, http.StatusConflict, "cache_off")
	assert.Contains(t, got.Error.Message, "sudo basalith module enable cache")
	assert.Empty(t, e.p.called(), "nothing created")

	for _, c := range [][3]string{
		{"POST", "/api/v1/projects/myapp/cache", ""},
		{"DELETE", "/api/v1/projects/myapp/cache", `{"confirm":"myapp"}`},
		{"POST", "/api/v1/projects/myapp/cache/reset-password", ""},
	} {
		got := expectError(t, e.call(c[0], c[1], c[2]), http.StatusConflict, "cache_off")
		assert.Contains(t, got.Error.Message, "sudo basalith module enable cache")
	}
	assert.Empty(t, e.p.called())

	// The engine says so too (module turned off since the console started).
	e = newCacheEnv(t, "letsencrypt")
	e.p.addCache = func(string) (engine.CacheCredentials, error) { return engine.CacheCredentials{}, engine.ErrCacheOff }
	expectError(t, e.call("POST", "/api/v1/projects/myapp/cache", ""), http.StatusConflict, "cache_off")
}

// A database named default (created before the rule) exists, but Valkey keeps
// the name: 422 with the reason.
func TestAddCache_ReservedName(t *testing.T) {
	e := newCacheEnv(t, "letsencrypt")
	e.p.projects = []engine.ProjectInfo{{Name: "default"}}
	w := e.call("POST", "/api/v1/projects/default/cache", "")
	got := expectError(t, w, http.StatusUnprocessableEntity, "cache_name_reserved")
	assert.Contains(t, got.Error.Message, "default")
	assert.Contains(t, got.Error.Message, "reserved")
	assert.Empty(t, e.p.called())

	// Creating basalithapp with a cache: the engine refuses it.
	e.p.create = func(name string) (engine.Credentials, error) {
		return engine.Credentials{}, engine.ValidateCacheName(name)
	}
	expectError(t, e.call("POST", "/api/v1/projects", `{"name":"basalithapp","cache":true}`), http.StatusUnprocessableEntity, "cache_name_reserved")

	expectError(t, e.call("POST", "/api/v1/projects/Bad-Name/cache", ""), http.StatusBadRequest, "invalid_name")
}

func TestAddCache(t *testing.T) {
	e := newCacheEnv(t, "selfsigned")
	w := e.call("POST", "/api/v1/projects/myapp/cache", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got cacheConn
	require.NoError(t, jsonDecode(w, &got))
	assert.Equal(t, "rediss://myapp:C4chePw@db.example.com:6380", got.URL)
	assert.True(t, got.PasswordShown)
	require.NotNil(t, got.CA)

	cases := []struct {
		err    error
		status int
		code   string
	}{
		{fmt.Errorf("add: %w", engine.ErrCacheExists), 409, "cache_exists"},
		{fmt.Errorf("add: %w: %q", engine.ErrProjectNotFound, "myapp"), 404, "project_not_found"},
		{fmt.Errorf("add: %w: dial unix: refused", engine.ErrCacheUnavailable), 503, "cache_unavailable"},
	}
	for _, c := range cases {
		e.p.addCache = func(string) (engine.CacheCredentials, error) { return engine.CacheCredentials{}, c.err }
		got := expectError(t, e.call("POST", "/api/v1/projects/myapp/cache", ""), c.status, c.code)
		assert.NotContains(t, got.Error.Message, "dial unix")
	}
}

func TestRemoveCache_NeedsConfirm(t *testing.T) {
	e := newCacheEnv(t, "letsencrypt")
	for _, body := range []string{"", `{}`, `{"confirm":"other"}`} {
		w := e.call("DELETE", "/api/v1/projects/myapp/cache", body)
		require.Equal(t, http.StatusBadRequest, w.Code, body)
	}
	got := expectError(t, e.call("DELETE", "/api/v1/projects/myapp/cache", `{"confirm":"other"}`), 400, "confirm_mismatch")
	assert.Equal(t, "The retyped name does not match: nothing was deleted.", got.Error.Message)
	assert.Empty(t, e.p.called())

	w := e.call("DELETE", "/api/v1/projects/myapp/cache", `{"confirm":"myapp"}`)
	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Equal(t, []string{"remove-cache myapp"}, e.p.called())

	e.p.removeCache = func(string) error { return fmt.Errorf("x: %w", engine.ErrCacheUnavailable) }
	expectError(t, e.call("DELETE", "/api/v1/projects/myapp/cache", `{"confirm":"myapp"}`), 503, "cache_unavailable")
}

func TestResetCachePassword(t *testing.T) {
	e := newCacheEnv(t, "letsencrypt")
	w := e.call("POST", "/api/v1/projects/myapp/cache/reset-password", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got cacheConn
	require.NoError(t, jsonDecode(w, &got))
	assert.Equal(t, "rediss://myapp:N3wC4che@db.example.com:6380", got.URL)
	assert.True(t, got.PasswordShown)
	assert.Nil(t, got.CA)
	assert.Equal(t, []string{"reset-cache myapp"}, e.p.called())

	e.p.resetCache = func(string) (engine.CacheCredentials, error) {
		return engine.CacheCredentials{}, fmt.Errorf("x: %w", engine.ErrCacheNotFound)
	}
	got2 := expectError(t, e.call("POST", "/api/v1/projects/myapp/cache/reset-password", ""), 404, "cache_not_found")
	assert.Equal(t, "Database myapp has no cache.", got2.Error.Message)
}

// The database is deleted, its cache will follow: success with a warning.
func TestDelete_CachePendingIsWarning(t *testing.T) {
	e := newCacheEnv(t, "letsencrypt")
	e.p.del = func(string) error { return fmt.Errorf("delete project myapp: %w", engine.ErrCacheDeletePending) }
	w := e.call("DELETE", "/api/v1/projects/myapp", `{"confirm":"myapp"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got struct{ Warning string }
	require.NoError(t, jsonDecode(w, &got))
	assert.Contains(t, got.Warning, "as soon as Valkey answers again")
}

// No password in any GET response; GET .../connection gives the cache URL
// with the literal PASSWORD.
func TestCache_NoPasswordInGET(t *testing.T) {
	e := newCacheEnv(t, "selfsigned")
	w := e.call("POST", "/api/v1/projects", `{"name":"myapp","cache":true}`)
	require.Equal(t, http.StatusCreated, w.Code)
	e.p.projects = []engine.ProjectInfo{{Name: "myapp", Cache: true}, {Name: "plain"}, {Name: "unknown", CacheUnknown: true}}

	for _, path := range []string{"/api/v1/projects", "/api/v1/projects/myapp", "/api/v1/projects/myapp/connection", "/api/v1/server"} {
		w := e.call("GET", path, "")
		require.Equal(t, http.StatusOK, w.Code, path+": "+w.Body.String())
		for _, pw := range []string{"S3cret", "C4chePw"} {
			assert.NotContains(t, w.Body.String(), pw, path)
		}
	}

	w = e.call("GET", "/api/v1/projects/myapp/connection", "")
	var got struct {
		Cache *cacheConn `json:"cache"`
	}
	require.NoError(t, jsonDecode(w, &got))
	require.NotNil(t, got.Cache)
	assert.Equal(t, "rediss://myapp:PASSWORD@db.example.com:6380", got.Cache.URL)
	assert.Equal(t, "myapp:", got.Cache.KeyPrefix)
	assert.False(t, got.Cache.PasswordShown)
	require.NotNil(t, got.Cache.CA)

	w = e.call("GET", "/api/v1/projects/plain/connection", "")
	assert.NotContains(t, w.Body.String(), `"cache"`)

	var list struct {
		Projects []map[string]any `json:"projects"`
	}
	require.NoError(t, jsonDecode(e.call("GET", "/api/v1/projects", ""), &list))
	byName := map[string]map[string]any{}
	for _, p := range list.Projects {
		byName[p["name"].(string)] = p
	}
	assert.Equal(t, true, byName["myapp"]["cache"])
	assert.Equal(t, false, byName["plain"]["cache"])
	assert.Nil(t, byName["plain"]["cacheUnknown"])
	assert.Equal(t, true, byName["unknown"]["cacheUnknown"])

	// Module off: no cache in the connection, even if the engine said so.
	e.srv.d.Cache = nil
	w = e.call("GET", "/api/v1/projects/myapp/connection", "")
	assert.NotContains(t, w.Body.String(), `"cache"`)

	for _, pw := range []string{"S3cret", "C4chePw", "N3wC4che"} {
		assert.NotContains(t, e.log.String(), pw)
	}
}

// A reset or an add answered without password in the log, and a cache error
// never repeats Valkey's text.
func TestCache_NoPasswordInLogOrError(t *testing.T) {
	e := newCacheEnv(t, "letsencrypt")
	require.Equal(t, http.StatusOK, e.call("POST", "/api/v1/projects/myapp/cache/reset-password", "").Code)
	require.Equal(t, http.StatusOK, e.call("POST", "/api/v1/projects/myapp/cache", "").Code)
	e.p.resetCache = func(string) (engine.CacheCredentials, error) {
		return engine.CacheCredentials{}, errors.New("rediss://myapp:L3aked@db.example.com:6380 refused")
	}
	w := e.call("POST", "/api/v1/projects/myapp/cache/reset-password", "")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	for _, pw := range []string{"N3wC4che", "C4chePw", "L3aked"} {
		assert.NotContains(t, e.log.String(), pw)
		assert.False(t, strings.Contains(w.Body.String(), pw))
	}
}

// A partial add or reset (the user set, a follow-up step failed): the
// credentials come back with the warning, never an error.
func TestCacheCredentials_PartialWarning(t *testing.T) {
	e := newCacheEnv(t, "letsencrypt")
	const warn = "The new cache password works, but a follow-up step failed."
	e.p.resetCache = func(name string) (engine.CacheCredentials, error) {
		c := engine.BuildCacheCredentials(engine.CacheSettings{PublicHost: "db.example.com", Port: 6380}, name, "N3wC4che")
		c.Warning = warn
		return c, nil
	}
	w := e.call("POST", "/api/v1/projects/myapp/cache/reset-password", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got struct {
		URL     string `json:"url"`
		Warning string `json:"warning"`
	}
	require.NoError(t, jsonDecode(w, &got))
	assert.Equal(t, "rediss://myapp:N3wC4che@db.example.com:6380", got.URL)
	assert.Equal(t, warn, got.Warning)
}
