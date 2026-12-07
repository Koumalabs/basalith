package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/cacheaccess"
	"github.com/basalith/basalith/internal/store"
)

// CacheAccessService: the accesses to the shared Valkey cache
// (internal/cacheaccess).
type CacheAccessService interface {
	List(ctx context.Context) ([]cacheaccess.Access, error)
	Create(ctx context.Context, name string) (cacheaccess.Credentials, error)
	ResetPassword(ctx context.Context, name string) (cacheaccess.Credentials, error)
	Delete(ctx context.Context, name string) error
}

var _ CacheAccessService = (*cacheaccess.Service)(nil)

const (
	msgCacheOff         = "The cache module is off. Turn it on first: sudo basalith module enable cache"
	msgCacheUnavailable = "The cache did not answer, or another cache change is under way: try again in a few seconds. If it lasts, run \"sudo basalith doctor\"."
	// msgCacheLockMissing: the path is units.CacheLockPath.
	msgCacheLockMissing = "The cache lock file /var/lib/basalith/cache.lock is missing: run sudo basalith upgrade."
	msgCacheRefused     = "Valkey refused the change: run sudo basalith doctor."
	msgCacheConfirm     = "The retyped name does not match: nothing was deleted."
)

func (s *server) registerCache(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/cache", s.getCache)
	mux.HandleFunc("POST /api/v1/cache/accesses", s.createCacheAccess)
	mux.HandleFunc("POST /api/v1/cache/accesses/{name}/password", s.cacheAccessPassword)
	mux.HandleFunc("DELETE /api/v1/cache/accesses/{name}", s.deleteCacheAccess)
}

// cacheAccesses returns the service, nil when the cache module is off.
func (s *server) cacheAccesses() CacheAccessService {
	if s.d.Cache == nil {
		return nil
	}
	return s.d.Cache.Accesses
}

// cachePage: GET /api/v1/cache, module on.
type cachePage struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	// TLS: "selfsigned" or "domain"; CA (the served certificate) in
	// self-signed mode only.
	TLS           string            `json:"tls"`
	CA            string            `json:"ca,omitempty"`
	Valkey        valkeyNumbers     `json:"valkey"`
	Accesses      []cacheAccessBody `json:"accesses"`
	AccessesError string            `json:"accessesError,omitempty"`
}

// valkeyNumbers: the latest stored sample; null without a recent one.
// StartedAt is not collected: always null for now.
type valkeyNumbers struct {
	UsedBytes       *int64     `json:"usedBytes"`
	MaxBytes        *int64     `json:"maxBytes"`
	EvictedKeys     *int64     `json:"evictedKeys"`
	Clients         *int       `json:"clients"`
	AuthFailures10m *int64     `json:"authFailures10m"`
	StartedAt       *time.Time `json:"startedAt"`
}

type cacheAccessBody struct {
	Name      string     `json:"name"`
	Clients   int        `json:"clients"`
	CreatedAt *time.Time `json:"createdAt"`
	State     string     `json:"state"`
}

// cacheCredsBody: the credentials of an access, shown once; the password
// is only inside URL.
type cacheCredsBody struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	KeyPrefix string `json:"keyPrefix"`
	CA        string `json:"ca,omitempty"`
	Warning   string `json:"warning,omitempty"`
}

func (s *server) getCache(w http.ResponseWriter, r *http.Request) {
	svc := s.cacheAccesses()
	if svc == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"enabled": false})
		return
	}
	c := s.d.Cache
	ctx := r.Context()
	p := cachePage{Enabled: true, Host: c.Host, Port: c.Port, TLS: "domain", Valkey: s.valkeyNumbers(ctx), Accesses: []cacheAccessBody{}}
	if s.d.CertMode == "selfsigned" {
		p.TLS = "selfsigned"
		if s.d.CertPEM != nil {
			p.CA = string(s.d.CertPEM(ctx))
		}
	}
	list, err := svc.List(ctx)
	if err != nil {
		if _, _, msg, known := cacheAccessError(err, ""); known {
			p.AccessesError = msg
		} else {
			if !errors.Is(err, context.Canceled) {
				s.log.Error("cache accesses unavailable", append([]any{"step", "list_cache_accesses"}, sqlstate(err)...)...)
			}
			p.AccessesError = msgInternal
		}
	}
	for _, a := range list {
		b := cacheAccessBody{Name: a.Name, Clients: a.Clients, State: string(a.State)}
		if !a.Created.IsZero() {
			t := a.Created.UTC()
			b.CreatedAt = &t
		}
		p.Accesses = append(p.Accesses, b)
	}
	writeJSON(w, http.StatusOK, p)
}

// latestCacheSample: the latest stored sample, false without a recent one
// (Valkey unreachable, store unreadable).
func (s *server) latestCacheSample(ctx context.Context) (store.CacheSample, bool) {
	c := s.d.Cache
	x, ok, err := c.Latest(ctx)
	if err != nil {
		s.log.Warn("cache sample unavailable", "err", redact(err.Error()))
		return store.CacheSample{}, false
	}
	if !ok || c.now().Sub(x.At) > cacheStale {
		return store.CacheSample{}, false
	}
	return x, true
}

func (s *server) valkeyNumbers(ctx context.Context) valkeyNumbers {
	var v valkeyNumbers
	x, ok := s.latestCacheSample(ctx)
	if !ok {
		return v
	}
	v.UsedBytes, v.MaxBytes, v.EvictedKeys, v.Clients = &x.Used, &x.Max, &x.Evicted, &x.Clients
	v.AuthFailures10m = s.authFailures(ctx)
	return v
}

// authFailures: the failed logins on Valkey over the window of the
// cache-auth alert, from the stored samples (alerts.CacheAuthFailures).
// nil: unknown (too few samples, or unreadable).
func (s *server) authFailures(ctx context.Context) *int64 {
	c := s.d.Cache
	if c.Since == nil {
		return nil
	}
	now := c.now()
	pts, err := c.Since(ctx, now.Add(-alerts.CacheAuthWindow-30*time.Second))
	if err != nil {
		s.log.Warn("cache samples unavailable", "err", redact(err.Error()))
		return nil
	}
	n, ok := alerts.CacheAuthFailures(pts, now)
	if !ok {
		return nil
	}
	return &n
}

func (s *server) createCacheAccess(w http.ResponseWriter, r *http.Request) {
	svc := s.cacheAccesses()
	if svc == nil {
		writeError(w, http.StatusConflict, codeCacheOff, msgCacheOff)
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Invalid request.")
		return
	}
	c, err := svc.Create(r.Context(), in.Name)
	if err != nil {
		s.writeCacheAccessError(w, r, "create_cache_access", err, in.Name)
		return
	}
	writeCacheCreds(w, http.StatusCreated, c)
}

func (s *server) cacheAccessPassword(w http.ResponseWriter, r *http.Request) {
	svc := s.cacheAccesses()
	if svc == nil {
		writeError(w, http.StatusConflict, codeCacheOff, msgCacheOff)
		return
	}
	name := r.PathValue("name")
	c, err := svc.ResetPassword(r.Context(), name)
	if err != nil {
		s.writeCacheAccessError(w, r, "reset_cache_access", err, name)
		return
	}
	writeCacheCreds(w, http.StatusOK, c)
}

// deleteCacheAccess: the name is left to the service, a user made by hand
// may have one outside the format.
func (s *server) deleteCacheAccess(w http.ResponseWriter, r *http.Request) {
	svc := s.cacheAccesses()
	if svc == nil {
		writeError(w, http.StatusConflict, codeCacheOff, msgCacheOff)
		return
	}
	name := r.PathValue("name")
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, codeBadRequest, "Invalid request.")
		return
	}
	if in.Confirm != name {
		writeError(w, http.StatusBadRequest, codeConfirmMismatch, msgCacheConfirm)
		return
	}
	if err := svc.Delete(r.Context(), name); err != nil {
		s.writeCacheAccessError(w, r, "delete_cache_access", err, name)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeCacheCreds writes the credentials, never stored by a cache.
func writeCacheCreds(w http.ResponseWriter, status int, c cacheaccess.Credentials) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, cacheCredsBody{Name: c.Name, URL: c.URL, KeyPrefix: c.KeyPrefix, CA: c.CA, Warning: c.Warning})
}

func (s *server) writeCacheAccessError(w http.ResponseWriter, r *http.Request, step string, err error, name string) {
	if status, code, msg, ok := cacheAccessError(err, name); ok {
		writeError(w, status, code, msg)
		return
	}
	writeInternal(w, r, s.log, step, err)
}

// cacheAccessError maps an error of the cache service; false: an internal
// error.
func cacheAccessError(err error, name string) (status int, code, msg string, ok bool) {
	switch {
	case errors.Is(err, cacheaccess.ErrOff):
		return http.StatusConflict, codeCacheOff, msgCacheOff, true
	case errors.Is(err, cacheaccess.ErrInvalidName):
		subject := name + " is not a valid access name"
		if name == "" {
			subject = "The access name is not valid"
		}
		return http.StatusBadRequest, codeInvalidName,
			subject + ": 1 to 48 characters (lowercase letters, digits, - and _), starting with a letter.", true
	case errors.Is(err, cacheaccess.ErrNameReserved):
		return http.StatusUnprocessableEntity, codeCacheNameReserved,
			name + " is reserved: the name default and the names starting with basalith belong to Valkey and Basalith.", true
	case errors.Is(err, cacheaccess.ErrExists):
		return http.StatusConflict, codeCacheAccessExists, fmt.Sprintf("An access named %s already exists.", name), true
	case errors.Is(err, cacheaccess.ErrCustom):
		return http.StatusConflict, codeCacheAccessCustom, name + " has custom rules set by hand in Valkey: Basalith can only delete it.", true
	case errors.Is(err, cacheaccess.ErrDeleting):
		return http.StatusConflict, codeCacheAccessDeleting, "The deletion of " + name + " is not finished: delete it again to finish.", true
	case errors.Is(err, cacheaccess.ErrNotFound):
		return http.StatusNotFound, codeCacheAccessNotFound, fmt.Sprintf("No access named %s.", name), true
	case errors.Is(err, cacheaccess.ErrTimeout):
		return http.StatusGatewayTimeout, codeCacheTimeout,
			"Valkey took too long to delete the keys of " + name + ": the access is disabled; delete it again to finish.", true
	case errors.Is(err, cacheaccess.ErrLockMissing):
		// Before ErrUnavailable, which it comes with: waiting will not help.
		return http.StatusServiceUnavailable, codeCacheLockMissing, msgCacheLockMissing, true
	case errors.Is(err, cacheaccess.ErrUnavailable):
		return http.StatusServiceUnavailable, codeCacheUnavailable, msgCacheUnavailable, true
	case errors.Is(err, cacheaccess.ErrReplied):
		return http.StatusBadGateway, codeCacheRefused, msgCacheRefused, true
	}
	return 0, "", "", false
}
