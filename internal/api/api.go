// Package api exposes the console's HTTP API under /api/v1/.
package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/basalith/basalith/internal/auth"
	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostinfo"
	"github.com/basalith/basalith/internal/store"
)

// SessionStore: administrator accounts and sessions (internal/store).
type SessionStore interface {
	AdminByEmail(ctx context.Context, email string) (store.Admin, error)
	CreateSession(ctx context.Context, adminID int64) (token, csrf string, err error)
	// LookupSession: touch false for a polling request, which does not
	// count as activity.
	LookupSession(ctx context.Context, token string, touch bool) (store.Session, error)
	DeleteSession(ctx context.Context, token string) error
}

// ProjectService: operations on projects (internal/engine).
type ProjectService interface {
	Create(ctx context.Context, name string, opts engine.CreateOptions) (engine.Credentials, error)
	List(ctx context.Context) ([]engine.ProjectInfo, error)
	ResetPassword(ctx context.Context, name string) (engine.Credentials, error)
	Delete(ctx context.Context, name string) error
	// The cache of a database (cache module).
	AddCache(ctx context.Context, name string) (engine.CacheCredentials, error)
	RemoveCache(ctx context.Context, name string) error
	ResetCachePassword(ctx context.Context, name string) (engine.CacheCredentials, error)
}

// ServerService: state of the Postgres server and of the machine.
type ServerService interface {
	Server(ctx context.Context) (engine.ServerInfo, error)
	Settings() engine.Settings
	Host(ctx context.Context) (hostinfo.Snapshot, error)
}

var (
	_ SessionStore   = (*store.Store)(nil)
	_ ProjectService = (*engine.Engine)(nil)
)

// BackupService: backups of a project, identified by the name of its database.
type BackupService interface {
	Latest(db string) (time.Time, bool, error)
	// List returns the backups of db, from the most recent to the oldest.
	List(db string) ([]backup.Backup, error)
	RemoveAll(db string) error
	// MarkDeleted: the project was deleted with its backups kept; the
	// rotation clears them past retention (backup.MarkDeleted).
	MarkDeleted(db string) error
}

// CertInfo: the certificate served by the pooler.
type CertInfo struct {
	Mode     string     `json:"mode"`     // "letsencrypt" | "provided" | "selfsigned" | "none" (sslmode=disable)
	NotAfter *time.Time `json:"notAfter"` // nil: unreadable
	// Fingerprint: SHA-256 of the self-signed certificate (selfsigned mode only).
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Deps: the API's dependencies.
type Deps struct {
	Store        SessionStore
	Projects     ProjectService
	Server       ServerService
	Limiter      *auth.Limiter
	AllowedHosts []string // accepted Host headers: exact host:port, or name alone (any port)
	VercelRegion string
	// Backups can be nil: no backups.
	Backups BackupService
	// Explorer can be nil: no /db routes.
	Explorer ExplorerService
	// Accounts can be nil: no /accounts routes.
	Accounts AccountService
	// Status can be nil: no /status routes.
	Status StatusService
	// Pool can be nil: no /pool route.
	Pool                PoolService
	BackupDir           string // backups folder, shown in the console
	BackupRetentionDays int
	// BackupsEnabled: the backups module is active. When false, the console
	// says so on every page.
	BackupsEnabled bool
	// BackupTime: time (HH:MM) of the nightly backup.
	BackupTime string
	// CertStatus can be nil: certificate unknown.
	CertStatus func(ctx context.Context) CertInfo
	// CertPEM returns the served leaf certificate (nil: unavailable) and
	// CertMode its mode. The download route answers only in "selfsigned" mode.
	CertPEM  func(ctx context.Context) []byte
	CertMode string
	// InventoryPath: the server inventory (inventory.Read). Empty: no
	// /server/inventory routes.
	InventoryPath string
	// Updates can be nil: no /server/updates route.
	Updates *UpdatesSource
	// Alerts can be nil: no /server/alerts routes.
	Alerts *AlertsSource
	// PoolSettings can be nil: no /pool/settings routes.
	PoolSettings PoolSettingsService
	// Domain can be nil: no /server/domain routes.
	Domain *DomainSource
	// Cache can be nil: the cache module is off, GET /server says cache: null.
	Cache *CacheSource
	// PoolMode returns the pool_mode of PgBouncer, read at each call
	// ("transaction" or "session"; empty: unknown). nil: unknown.
	PoolMode func() string
	Log      *slog.Logger
}

const (
	// maxConcurrentVerify: simultaneous argon2id verifications at most.
	maxConcurrentVerify = 2
	// verifyWait: maximum wait for a verification slot.
	verifyWait = 5 * time.Second
)

type server struct {
	d   Deps
	log *slog.Logger

	verify     func(encoded, pw string) (bool, error)
	dummy      func(pw string)
	sem        chan struct{}
	semTimeout time.Duration

	alertsPending alertsPending
}

func newServer(d Deps) *server {
	log := d.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &server{
		d:          d,
		log:        log,
		verify:     auth.VerifyPassword,
		dummy:      auth.DummyVerify,
		sem:        make(chan struct{}, maxConcurrentVerify),
		semTimeout: verifyWait,
	}
}

// New returns the API handler, mounted under /api/v1/. Each request
// goes through, in order: log, Host check, security headers,
// no-store and body limit, session, CSRF, then the route.
func New(d Deps) http.Handler { return newServer(d).handler() }

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/session", s.login)
	mux.HandleFunc("GET /api/v1/session", s.getSession)
	mux.HandleFunc("DELETE /api/v1/session", s.logout)
	mux.HandleFunc("GET /api/v1/server", s.getServer)
	mux.HandleFunc("GET /api/v1/projects", s.listProjects)
	mux.HandleFunc("POST /api/v1/projects", s.createProject)
	mux.HandleFunc("GET /api/v1/projects/{name}", s.getProject)
	mux.HandleFunc("GET /api/v1/projects/{name}/connection", s.projectConnection)
	mux.HandleFunc("GET /api/v1/projects/{name}/backups", s.projectBackups)
	mux.HandleFunc("POST /api/v1/projects/{name}/reset-password", s.resetPassword)
	mux.HandleFunc("DELETE /api/v1/projects/{name}", s.deleteProject)
	mux.HandleFunc("POST /api/v1/projects/{name}/cache", s.addCache)
	mux.HandleFunc("DELETE /api/v1/projects/{name}/cache", s.removeCache)
	mux.HandleFunc("POST /api/v1/projects/{name}/cache/reset-password", s.resetCachePassword)
	s.registerExplorer(mux)
	s.registerAccounts(mux)
	s.registerPool(mux)
	s.registerStatus(mux)
	s.registerInventory(mux)
	mux.HandleFunc("GET /api/v1/server/certificate.pem", s.getCertificate)
	s.registerUpdates(mux)
	s.registerAlerts(mux)
	s.registerPoolSettings(mux)
	s.registerDomain(mux)
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, codeBadRequest, "Unknown route.")
	})

	var h http.Handler = mux
	h = s.requireSession(h) // includes the CSRF check
	h = apiHeaders(h)
	h = Protect(h, s.d.AllowedHosts)
	return s.logRequests(h)
}
