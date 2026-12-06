package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/basalith/basalith/internal/engine"
)

const (
	msgCacheOff           = "The cache module is off. Turn it on first: sudo basalith module enable cache"
	msgCacheNameReserved  = "%s cannot have a cache: the name default and the names starting with basalith are reserved for Valkey."
	msgCacheUnavailable   = "The cache did not answer: try again in a few seconds. If it lasts, run \"sudo basalith doctor\"."
	msgCacheDeletePending = "The database is deleted, but its cache could not be removed yet (Valkey did not answer): Basalith removes it as soon as Valkey answers again."
)

// cacheConnection: the cache of a database. REDIS_URL, the prefix its keys
// must start with, and in IP mode (self-signed certificate) the served
// certificate as REDIS_CA (public). The password appears only right after a
// creation or a regeneration (passwordShown); otherwise the URL carries
// PASSWORD.
type cacheConnection struct {
	URL           string `json:"url"`
	KeyPrefix     string `json:"keyPrefix"`
	PasswordShown bool   `json:"passwordShown"`
	CA            string `json:"ca,omitempty"`
	// Warning: the cache works with this URL, but a step after the change
	// failed (partial add or regeneration).
	Warning string `json:"warning,omitempty"`
}

func (s *server) cacheSettings() engine.CacheSettings {
	port := 0
	if s.d.Cache != nil {
		port = s.d.Cache.Port
	}
	return engine.CacheSettings{PublicHost: s.d.Server.Settings().PublicHost, Port: port}
}

func (s *server) cacheBody(ctx context.Context, c engine.CacheCredentials, shown bool) cacheConnection {
	b := cacheConnection{URL: c.URL, KeyPrefix: c.KeyPrefix, PasswordShown: shown, Warning: c.Warning}
	// IP mode only: a certificate from a public authority needs no CA.
	if s.d.CertMode == "selfsigned" && s.d.CertPEM != nil {
		b.CA = string(s.d.CertPEM(ctx))
	}
	return b
}

// cacheName reads {name} for the cache routes: the cache module must be on
// (409), the name valid (400) and not kept by Valkey (422: a database named
// default, created before the rule, exists but cannot have a cache).
func (s *server) cacheName(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s.d.Cache == nil {
		writeError(w, http.StatusConflict, codeCacheOff, msgCacheOff)
		return "", false
	}
	name := r.PathValue("name")
	if err := engine.ValidateCacheName(name); err != nil {
		s.writeEngineError(w, r, err, name)
		return "", false
	}
	return name, true
}

// writeCacheResult answers a cache creation or regeneration: the
// credentials, password shown once, or the error.
func (s *server) writeCacheResult(w http.ResponseWriter, r *http.Request, name string, c engine.CacheCredentials, err error) {
	if err != nil {
		s.writeEngineError(w, r, err, name)
		return
	}
	if c.URL == "" {
		writeInternal(w, r, s.log, "cache", errors.New("cache operation without credentials or error"))
		return
	}
	writeJSON(w, http.StatusOK, s.cacheBody(r.Context(), c, true))
}

func (s *server) addCache(w http.ResponseWriter, r *http.Request) {
	name, ok := s.cacheName(w, r)
	if !ok {
		return
	}
	c, err := s.d.Projects.AddCache(r.Context(), name)
	s.writeCacheResult(w, r, name, c, err)
}

func (s *server) resetCachePassword(w http.ResponseWriter, r *http.Request) {
	name, ok := s.cacheName(w, r)
	if !ok {
		return
	}
	c, err := s.d.Projects.ResetCachePassword(r.Context(), name)
	s.writeCacheResult(w, r, name, c, err)
}

// removeCache removes the cache of a database, which stays; the name must be
// retyped, as for a deletion: the keys are lost.
func (s *server) removeCache(w http.ResponseWriter, r *http.Request) {
	name, ok := s.cacheName(w, r)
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
		writeError(w, http.StatusBadRequest, codeConfirmMismatch, msgConfirmMismatch)
		return
	}
	if err := s.d.Projects.RemoveCache(r.Context(), name); err != nil {
		s.writeEngineError(w, r, err, name)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
