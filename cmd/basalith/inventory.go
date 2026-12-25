package main

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/buildinfo"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/tlsprobe"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/upgrade"
)

// pgTimeout bounds the connection to Postgres and each inventory read.
const pgTimeout = 2 * time.Second

// runInventory is "basalith inventory", started as root every minute by
// basalith-inventory.timer: it takes the inventory and writes it to
// units.InventoryPath. Nothing is printed; an error carries only its
// step and a short cause (see inventoryStep).
func runInventory(ctx context.Context) error {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return inventoryStep("config", err)
	}
	files := system.Files{}
	d, closeDeps := inventoryDeps(ctx, cfg, files)
	defer closeDeps()
	if err := inventory.Write(files, units.InventoryPath, inventory.Collect(ctx, d)); err != nil {
		return inventoryStep("write", err)
	}
	return nil
}

// inventoryStep returns the failure of step with a short cause taken from
// err (missing, permissions, or the errno name): never the text of err, which
// may carry a path, a secret or a log line.
func inventoryStep(step string, err error) error {
	cause := "failed"
	var errno syscall.Errno
	switch {
	case errors.Is(err, fs.ErrNotExist):
		cause = "missing"
	case errors.Is(err, fs.ErrPermission):
		cause = "permissions"
	case errors.As(err, &errno):
		cause = errno.Error()
	}
	return &cli.InventoryError{Step: step, Cause: cause}
}

// inventoryDeps connects the inventory to the machine: the doctor checks
// (same dependencies as status and doctor, doctor thresholds), the
// superuser connection to Postgres, the certificate served by the pooler and the
// masker. The returned function closes the connection to Postgres.
func inventoryDeps(ctx context.Context, cfg config.Config, files system.Files) (inventory.Deps, func()) {
	return inventoryDepsWith(ctx, cfg, files, healthDeps(cfg, files))
}

// inventoryDepsWith is inventoryDeps with the doctor dependencies given (the
// tests pass a stub runner).
func inventoryDepsWith(ctx context.Context, cfg config.Config, files system.Files, hd install.HealthDeps) (inventory.Deps, func()) {
	pg := &superuser{dsn: cfg.AdminDSN}
	set := cfg.Modules
	if set == nil {
		set = modules.Defaults()
	}
	// The port lists of the Ports page are the reading of doctor's "ports"
	// check (Collect calls Health first): the machine is read once.
	var lists struct {
		mu   sync.Mutex
		read bool
		view ports.View
		err  error
	}
	hd.OnPorts = func(v ports.View, err error) {
		lists.mu.Lock()
		defer lists.mu.Unlock()
		lists.read, lists.view, lists.err = true, v, err
	}
	d := inventory.Deps{
		// The one from healthDeps: it logs neither the commands nor their
		// error output (raw log lines).
		Runner: hd.Runner,
		Health: func(ctx context.Context) []hostcheck.Result {
			h := hd
			// Like doctor: without the project list, the backup
			// directories present count as expected.
			if names, err := pg.projects(ctx); err == nil {
				h.Databases = names
			}
			return install.Health(ctx, h)
		},
		Ports: func(context.Context) (ports.View, error) {
			lists.mu.Lock()
			defer lists.mu.Unlock()
			if !lists.read {
				return ports.View{}, errPortsNotRead
			}
			return lists.view, lists.err
		},
		Config:    cfg,
		ModuleSet: set,
		View:      func() (modules.View, error) { return modules.ReadView(files) },
		PG:        pg.settings,
		Upgrade:   func() *inventory.Upgrade { return upgradeInProgress(files) },
		CertMode:  cfg.CertMode(),
		// Only if doctor's "tls" check did not read the date.
		CertProbe: func(ctx context.Context) *time.Time {
			end, _ := tlsprobe.NotAfter(ctx, net.JoinHostPort(cfg.PublicHost, strconv.Itoa(cfg.PoolerPort)))
			return end
		},
		Version: buildinfo.Version,
		Now:     time.Now,
		// The alerts.conf tokens too: a failed send may
		// quote them in the basalith-alerts.service log.
		Masker: system.NewMasker(append(inventory.Secrets(cfg), alerts.ConfSecrets(files)...)),
	}
	return d, pg.close
}

// upgradeInProgress reads the state of the updates, then the lock, then the
// state again when it says "interrupted": an update that starts or ends in
// between must not be called interrupted for a minute.
func upgradeInProgress(f system.Files) *inventory.Upgrade {
	st, err := upgrade.ReadState(f)
	switch {
	case upgrade.Running(f):
		return &inventory.Upgrade{Phase: inventory.UpgradeRunning}
	case err != nil:
		return &inventory.Upgrade{Phase: inventory.UpgradeUnknown}
	case st.Phase != upgrade.Staged:
		return nil
	}
	if st, err = upgrade.ReadState(f); err == nil && st.Phase != upgrade.Staged {
		return nil
	}
	return &inventory.Upgrade{Phase: inventory.UpgradeInterrupted}
}

// errPortsNotRead: Health did not run the "ports" check.
var errPortsNotRead = errors.New("ports not read")

// superuser is doctor's superuser connection (BASALITH_ADMIN_DSN), on
// the Basalith database, where pg_stat_statements is installed. It is opened
// on the first read, only once per inventory: a failure is kept.
type superuser struct {
	dsn string

	mu   sync.Mutex
	done bool
	conn *pgx.Conn
	err  error
}

func (s *superuser) get(ctx context.Context) (*pgx.Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.done {
		s.done = true
		cc, err := pgx.ParseConfig(s.dsn)
		if err != nil {
			s.err = err
			return nil, err
		}
		cc.Database = store.DBName
		cc.ConnectTimeout = pgTimeout
		cctx, cancel := context.WithTimeout(ctx, pgTimeout)
		defer cancel()
		s.conn, s.err = pgx.ConnectConfig(cctx, cc)
	}
	return s.conn, s.err
}

func (s *superuser) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		_ = s.conn.Close(context.Background())
		s.conn = nil
	}
}

// projects lists the project databases, like store.ProjectNames.
func (s *superuser) projects(ctx context.Context) ([]string, error) {
	c, err := s.get(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, pgTimeout)
	defer cancel()
	rows, err := c.Query(ctx, `SELECT datname FROM pg_database
		WHERE shobj_description(oid, 'pg_database') = $1 ORDER BY datname`, engine.ProjectComment)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if names == nil {
		names = []string{}
	}
	return names, nil
}

// settings reads the Postgres settings that the inventory shows (keys
// inventory.PG*), within ctx's deadline.
func (s *superuser) settings(ctx context.Context) (map[string]string, error) {
	c, err := s.get(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, k := range []string{inventory.PGServerVersion, inventory.PGMaxConnections, inventory.PGSharedBuffers, inventory.PGEffectiveCacheSize} {
		var v string
		// k is one of the constants above, never an input.
		if err := c.QueryRow(ctx, "SHOW "+k).Scan(&v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	var one int
	switch err := c.QueryRow(ctx, "select 1 from pg_extension where extname='pg_stat_statements'").Scan(&one); {
	case err == nil:
		out[inventory.PGStatStatements] = "on"
	case errors.Is(err, pgx.ErrNoRows):
		out[inventory.PGStatStatements] = "off"
	default:
		return nil, err
	}
	return out, nil
}
