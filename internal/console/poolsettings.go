package console

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/api"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// systemctlTimeout bounds reading the state of the request service.
const systemctlTimeout = 5 * time.Second

// requestActive reads the state of a request service (pool, domain):
// active, activating or deactivating: active. systemctl failing: active
// too (the state is unknown, only the time rule applies then).
func requestActive(r system.Runner, unit string) func(ctx context.Context) bool {
	return func(ctx context.Context) bool {
		ctx, cancel := context.WithTimeout(ctx, systemctlTimeout)
		defer cancel()
		res, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"show", "-p", "ActiveState", "--value", unit}})
		if err != nil {
			return true
		}
		switch strings.TrimSpace(string(res.Stdout)) {
		case "active", "activating", "deactivating":
			return true
		}
		return false
	}
}

// poolRequestActive reads the state of basalith-pool-request.service.
func poolRequestActive(r system.Runner) func(ctx context.Context) bool {
	return requestActive(r, units.PoolRequestService)
}

// newPoolSettingsSource: the pool settings read from the real files,
// the budget through the engine, the requests dropped in /run/basalith/pool.
func newPoolSettingsSource(e *engine.Engine, host string, r system.Runner, log *slog.Logger) *api.PoolSettingsSource {
	return &api.PoolSettingsSource{
		Files:         system.Files{},
		Now:           time.Now,
		Usage:         e.PoolUsage,
		ServiceActive: poolRequestActive(r),
		Host:          host,
		Log:           log,
	}
}

// poolMode reads pool_mode from pgbouncer.ini at each call (the Pool page
// changes it while the console runs); unreadable file: "" (unknown).
func poolMode(f system.Files) func() string {
	return func() string {
		b, err := f.Read(poolersetup.IniPath)
		if err != nil {
			return ""
		}
		return poolersetup.ParseIni(b).PoolMode
	}
}
