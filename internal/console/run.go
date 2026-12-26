package console

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/basalith/basalith/internal/api"
	"github.com/basalith/basalith/internal/auth"
	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/buildinfo"
	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cacheaccess"
	"github.com/basalith/basalith/internal/components"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/explorer"
	"github.com/basalith/basalith/internal/hostinfo"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// serverService combines the engine and the machine sampler.
type serverService struct {
	*engine.Engine
	sampler *hostinfo.Sampler
}

func (s serverService) Host(ctx context.Context) (hostinfo.Snapshot, error) {
	return s.sampler.Snapshot(ctx)
}

var _ api.ServerService = serverService{}

// backups links the backups folder to the API interface.
type backups struct{ dir string }

func (b backups) Latest(db string) (time.Time, bool, error) {
	bk, ok, err := backup.Latest(b.dir, db)
	return bk.Time, ok, err
}

func (b backups) List(db string) ([]backup.Backup, error) { return backup.List(b.dir, db) }

func (b backups) RemoveAll(db string) error { return backup.RemoveAll(b.dir, db) }

func (b backups) MarkDeleted(db string) error { return backup.MarkDeleted(b.dir, db) }

func (b backups) MarkCreated(db string) error { return backup.MarkCreated(b.dir, db, time.Now()) }

var _ api.BackupService = backups{}

// Run opens the engine and the store, then serves the console until ctx is canceled.
func Run(ctx context.Context, cfg config.Config, allowPublic bool, log *slog.Logger) error {
	if err := cfg.RequireExplorer(); err != nil {
		return err
	}
	for _, a := range cfg.ConsoleListen {
		if err := CheckListenAddr(a, allowPublic); err != nil {
			return err
		}
	}
	pooler := engine.NewPgBouncerPooler(cfg.PgBouncerProjectsFile, cfg.PoolerAdminDSN, cfg.BackendHost, cfg.BackendPort)
	es := engine.Settings{
		PublicHost:  cfg.PublicHost,
		PoolerPort:  cfg.PoolerPort,
		SSLMode:     cfg.SSLMode,
		ICULocale:   cfg.ICULocale,
		BackendHost: cfg.BackendHost,
		BackendPort: cfg.BackendPort,
		Logger:      log,
	}
	e, err := engine.Open(ctx, cfg.AdminDSN, engine.Secrets{AuthPassword: cfg.AuthPassword, ExplorerPassword: cfg.ExplorerPassword}, pooler, es)
	if err != nil {
		return err
	}
	defer e.Close()
	st, err := store.Open(ctx, cfg.AdminDSN)
	if err != nil {
		return err
	}
	defer st.Close()

	diskPath := "/"
	if _, err := os.Stat("/var/lib/basalith"); err == nil {
		diskPath = "/var/lib/basalith"
	}
	statusSvc, closeStatus, err := openStatus(ctx, cfg, st)
	if err != nil {
		return err
	}
	defer closeStatus()

	hosts := AllowedHosts(cfg.ConsoleListen, cfg.ConsoleHosts)
	certs := newCertStatus(cfg, log)
	cacheSrc, closeCache := cacheSource(cfg, st, certs.PEM, log)
	defer closeCache()
	apiHandler := api.New(api.Deps{
		Store:        st,
		Projects:     e,
		Server:       serverService{Engine: e, sampler: hostinfo.NewSampler(diskPath)},
		Limiter:      auth.NewLimiter(time.Now),
		AllowedHosts: hosts,
		VercelRegion: cfg.VercelRegion,
		Backups:      backups{dir: cfg.BackupDir},
		Explorer:     explorer.New(e),
		Accounts:     e,
		Pool:         newPoolService(e, poolersetup.IniPath, log, nil),
		Status:       statusSvc,

		BackupDir:           cfg.BackupDir,
		BackupRetentionDays: cfg.BackupRetentionDays,
		BackupsEnabled:      cfg.Modules.On(modules.Backups),
		BackupTime:          units.BackupOnCalendarTime,
		CertStatus:          certs.Status,
		CertPEM:             certs.PEM,
		CertMode:            cfg.CertMode(),
		InventoryPath:       inventoryPath(),
		Updates:             updatesSource(config.DefaultFile, system.NewExecRunner(io.Discard)),
		Alerts:              &api.AlertsSource{Files: system.Files{}, Now: time.Now},
		PoolSettings:        newPoolSettingsSource(e, cfg.PublicHost, system.NewExecRunner(io.Discard), log),
		PoolMode:            poolMode(system.Files{}),
		Domain:              newDomainSource(cfg, system.NewExecRunner(io.Discard), log),
		Cache:               cacheSrc,
		Log:                 log,
	})
	return serve(ctx, cfg.ConsoleListen, Handler(apiHandler, Assets(), hosts), allowPublic, log)
}

// The date table of the cache accesses.
var _ cacheaccess.Dates = (*store.Store)(nil)

// cacheSource: the cache of GET /api/v1/server and of the Cache section:
// the collector's samples, and the accesses service on a Valkey handle
// dialed on demand. nil when the cache module is off. The returned
// function closes the Valkey handle.
func cacheSource(cfg config.Config, st *store.Store, certPEM func(ctx context.Context) []byte, log *slog.Logger) (*api.CacheSource, func()) {
	if !cfg.Modules.On(modules.Cache) {
		return nil, func() {}
	}
	svc, closeCache := CacheAccesses(cfg, st, certPEM, log)
	return &api.CacheSource{
		Host:     cfg.PublicHost,
		Port:     cfg.Settings.WithDefaultPorts().CachePort,
		Latest:   st.LatestCacheSample,
		Since:    st.CacheSince,
		Accesses: svc,
		Now:      time.Now,
	}, closeCache
}

// CacheAccesses returns the service of the cache accesses, shared by the
// console and the command line (basalith cache), on a Valkey handle dialed
// on demand; nil when the cache module is off. certPEM gives the served
// certificate in self-signed mode (CertPEM). The returned function closes
// the Valkey handle.
func CacheAccesses(cfg config.Config, d cacheaccess.Dates, certPEM func(ctx context.Context) []byte, log *slog.Logger) (*cacheaccess.Service, func()) {
	if !cfg.Modules.On(modules.Cache) {
		return nil, func() {}
	}
	admin := cache.NewLazy(cfg.ValkeySocket, cfg.ValkeyAdminPassword)
	svc := cacheaccess.New(admin, d, cacheaccess.Settings{
		Host:       cfg.PublicHost,
		Port:       cfg.Settings.WithDefaultPorts().CachePort,
		SelfSigned: cfg.CertMode() == "selfsigned",
		CA:         certPEM,
	}, units.CacheLockPath, log)
	return svc, admin.Close
}

// CertPEM returns a reader of the served self-signed certificate (nil in
// any other mode), for the command line; log nil discards.
func CertPEM(cfg config.Config, log *slog.Logger) func(ctx context.Context) []byte {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return newCertStatus(cfg, log).PEM
}

// updatesSource: the update files (read as basalith, 0640
// root:basalith), the binary in place, and the settings reread from confPath
// on every request.
func updatesSource(confPath string, r system.Runner) *api.UpdatesSource {
	return &api.UpdatesSource{
		Files:         system.Files{},
		Installed:     buildinfo.Version,
		Embedded:      pgsetup.Version(),
		Components:    components.Embedded(),
		Settings:      updatesSettingsReader(confPath),
		ServiceActive: requestActive(r, units.UpdatesRequestService),
		Now:           time.Now,
	}
}

var updatesHourRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// updatesSettingsReader reads the updates module, the slot and the network from
// the file itself, like at startup (config.ParseFile, then
// config.ParseSettings): the console's environment, frozen at its
// launch by systemd, says nothing more recent.
func updatesSettingsReader(path string) func() (api.UpdatesSettings, error) {
	return func() (api.UpdatesSettings, error) {
		f, err := os.Open(path)
		if err != nil {
			return api.UpdatesSettings{}, err
		}
		defer f.Close()
		vals, err := config.ParseFile(f)
		if err != nil {
			return api.UpdatesSettings{}, fmt.Errorf("%s: %w", path, err)
		}
		st, err := config.ParseSettings(vals)
		if err != nil {
			return api.UpdatesSettings{}, fmt.Errorf("%s: %w", path, err)
		}
		if !updatesHourRe.MatchString(st.UpdatesHour) {
			return api.UpdatesSettings{}, fmt.Errorf("%s: %s is invalid", path, config.KeyUpdatesTime)
		}
		return api.UpdatesSettings{ModuleOn: st.Modules.On(modules.Updates), CacheOn: st.Modules.On(modules.Cache), Network: st.UpdatesNetwork, Hour: st.UpdatesHour, AutoReboot: st.UpdatesReboot}, nil
	}
}

// inventoryPath: the server inventory, BASALITH_INVENTORY_PATH if it is
// set (tests and trials), otherwise the location written by basalith
// inventory.
func inventoryPath() string {
	if v := os.Getenv("BASALITH_INVENTORY_PATH"); v != "" {
		return v
	}
	return units.InventoryPath
}

// openStatus opens the connection to the basalith database that serves the server state
// to the API: the console reads the metrics, basalith-collector.service
// writes them. The returned function closes the connection.
func openStatus(ctx context.Context, cfg config.Config, st *store.Store) (*status.Service, func(), error) {
	pool, err := openMetricsPool(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	return status.NewService(st, pool), pool.Close, nil
}

// openMetricsPool opens two connections to the basalith database, with the
// administrator.
func openMetricsPool(ctx context.Context, cfg config.Config) (*pgxpool.Pool, error) {
	pcfg, err := pgxpool.ParseConfig(cfg.AdminDSN)
	if err != nil {
		return nil, errors.New("server state: invalid administrator DSN")
	}
	pcfg.ConnConfig.Database = store.DBName
	pcfg.MaxConns = 2
	pool, err := pgxpool.NewWithConfig(ctx, pcfg)
	if err != nil {
		return nil, errors.New("server state: could not connect to Postgres")
	}
	return pool, nil
}
