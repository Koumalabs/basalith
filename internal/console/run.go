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
	closeCache := WithCache(cfg, &es)
	defer closeCache()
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
		Updates:             updatesSource(config.DefaultFile),
		Alerts:              &api.AlertsSource{Files: system.Files{}, Now: time.Now},
		PoolSettings:        newPoolSettingsSource(e, cfg.PublicHost, system.NewExecRunner(io.Discard), log),
		PoolMode:            poolMode(system.Files{}),
		Domain:              newDomainSource(cfg, system.NewExecRunner(io.Discard), log),
		Cache:               cacheSource(cfg, st),
		Log:                 log,
	})
	return serve(ctx, cfg.ConsoleListen, Handler(apiHandler, Assets(), hosts), allowPublic, log)
}

// WithCache gives the engine its handle on Valkey when the cache module is on:
// the cache port, the pending-delete folder and a cache.Lazy on the admin
// socket. Lazy dials on the first call and again after a failure, so the
// engine opens (and the console starts) whether Valkey is up or not. This
// handle is the process's own: the collector runs in another process
// (basalith-collector.service) with its own connection. The returned function
// closes the connection.
func WithCache(cfg config.Config, s *engine.Settings) func() {
	if !cfg.Modules.On(modules.Cache) {
		return func() {}
	}
	l := cache.NewLazy(cfg.ValkeySocket, cfg.ValkeyAdminPassword)
	s.Cache = l
	s.CachePort = cfg.Settings.WithDefaultPorts().CachePort
	s.CachePendingDir = units.CachePendingDeleteDir
	return l.Close
}

// cacheSource: the cache of GET /api/v1/server, read from the collector's
// latest sample; nil when the cache module is off.
func cacheSource(cfg config.Config, st *store.Store) *api.CacheSource {
	if !cfg.Modules.On(modules.Cache) {
		return nil
	}
	return &api.CacheSource{Port: cfg.Settings.WithDefaultPorts().CachePort, Latest: st.LatestCacheSample, Now: time.Now}
}

// updatesSource: the update files (read as basalith, 0640
// root:basalith), the binary in place, and the settings reread from confPath
// on every request.
func updatesSource(confPath string) *api.UpdatesSource {
	return &api.UpdatesSource{
		Files:     system.Files{},
		Installed: buildinfo.Version,
		Embedded:  pgsetup.Version(),
		Settings:  updatesSettingsReader(confPath),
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
		return api.UpdatesSettings{ModuleOn: st.Modules.On(modules.Updates), Network: st.UpdatesNetwork, Hour: st.UpdatesHour}, nil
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
