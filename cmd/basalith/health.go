package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/buildinfo"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
)

// healthService connects `basalith status` and `basalith doctor` to the machine.
type healthService struct{ deps install.HealthDeps }

func (s healthService) Health(ctx context.Context, projects []string) []hostcheck.Result {
	d := s.deps
	d.Databases = projects
	return install.Health(ctx, d)
}

// WithPool returns the doctor service: only it compares basalith.conf with the
// connection pool settings in place. The inventory (once a minute), status and
// upgrade share healthDeps and read nothing from PgBouncer or Postgres.
func (s healthService) WithPool() cli.HealthService {
	d := s.deps
	d.PoolLive = func(ctx context.Context) (poolsettings.Values, error) {
		ctx, cancel := context.WithTimeout(ctx, poolLiveTimeout)
		defer cancel()
		return readPoolLive(ctx, d.Runner, d.Config.PoolerAdminDSN)
	}
	return healthService{deps: d}
}

func (s healthService) Overview(ctx context.Context) install.Overview {
	return install.Summarize(ctx, s.deps)
}

// openHealth reads the configuration and prepares the checks. The commands
// it runs are not logged: they are reads.
func openHealth() (cli.HealthService, error) {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return nil, err
	}
	return healthService{deps: healthDeps(cfg, system.Files{})}, nil
}

// healthDeps: the dependencies of the doctor checks, reused by
// status and the server inventory (basalith inventory). The runner does not
// log anything: these are reads, and their error output may carry log
// lines.
func healthDeps(cfg config.Config, files system.Files) install.HealthDeps {
	r := system.NewExecRunner(io.Discard)
	return install.HealthDeps{
		Runner: r, Files: files, Host: hostcheck.Host{Runner: r, Files: files},
		Config: cfg, Version: buildinfo.Version, Now: time.Now,
	}
}

// poolLiveTimeout bounds the whole read: a PgBouncer that accepts the
// connection without answering does not block doctor.
const poolLiveTimeout = 5 * time.Second

// readPoolLive reads the connection pool settings in place: SHOW CONFIG on PgBouncer
// (on the port it is listening on right now), SHOW max_connections on Postgres.
func readPoolLive(ctx context.Context, r system.Runner, adminDSN string) (poolsettings.Values, error) {
	conf, err := poolersetup.ShowConfig(ctx, poolersetup.RunningAdminDSN(ctx, r, adminDSN))
	if err != nil {
		return poolsettings.Values{}, err
	}
	v, err := poolValues(conf)
	if err != nil {
		return poolsettings.Values{}, err
	}
	if v.MaxConnections, err = pgsetup.ShowMaxConnections(ctx, r); err != nil {
		return poolsettings.Values{}, err
	}
	return v, nil
}

// poolValues extracts the PgBouncer settings from SHOW CONFIG (MaxConnections,
// which belongs to Postgres, stays at zero).
func poolValues(conf map[string]string) (poolsettings.Values, error) {
	var v poolsettings.Values
	for _, f := range []struct {
		key string
		to  *int
	}{{"default_pool_size", &v.PoolSize}, {"reserve_pool_size", &v.Reserve}, {"max_client_conn", &v.MaxClients}} {
		n, err := strconv.Atoi(conf[f.key])
		if err != nil {
			return v, fmt.Errorf("SHOW CONFIG: %s unreadable", f.key)
		}
		*f.to = n
	}
	if v.Mode = conf["pool_mode"]; v.Mode == "" {
		return v, fmt.Errorf("SHOW CONFIG: pool_mode unreadable")
	}
	return v, nil
}

// certService connects `basalith cert renew` and `basalith cert reload` to
// Let's Encrypt, the provided certificate and PgBouncer.
type certService struct{ deps install.RenewDeps }

func (s certService) Renew(ctx context.Context, force bool) (install.RenewResult, error) {
	return install.RenewCert(ctx, s.deps, force)
}

func (s certService) Reload(ctx context.Context) (install.ReloadResult, error) {
	return install.ReloadCert(ctx, s.deps)
}

// openCert reads the configuration: the systemd timer (renew) or the certbot
// hook (reload) runs the command as root.
func openCert(a cli.CertACME) (cli.CertService, error) {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return nil, err
	}
	// Started by the timer: the ACME client's output goes to the unit's log.
	acme.SetLog(os.Stderr)
	// The raw text of an ACME failure, and the "cert reload" refusals, go
	// to install.log (root, 0600), otherwise to the unit's log. The file
	// stays open until the end of the command, which is short.
	var log io.Writer = os.Stderr
	if f, err := install.OpenLog(system.Files{}); err == nil {
		log = f
	}
	return certService{deps: install.RenewDeps{Files: system.Files{}, Config: cfg, Now: time.Now,
		Directory: a.Directory, CACertPEM: a.CACertPEM, Log: log}}, nil
}
