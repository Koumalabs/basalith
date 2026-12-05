package console

import (
	"context"
	"log/slog"
	"time"

	"github.com/basalith/basalith/internal/api"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/poolersetup"
)

// iniOutageEvery: at most one log line per period while
// pgbouncer.ini stays unreadable (the pool page rereads it every 10 s).
const iniOutageEvery = 5 * time.Minute

// poolConfigFrom reads the pool settings from pgbouncer.ini (the file
// written by Basalith, root 0644); unreadable: Read false, and the error.
func poolConfigFrom(path string) (engine.PoolConfig, error) {
	s, err := poolersetup.ReadIni(path)
	if err != nil {
		return engine.PoolConfig{}, err
	}
	return engine.PoolConfig{Read: true, Mode: s.PoolMode, PoolSize: s.DefaultPoolSize, ReservePoolSize: s.ReservePoolSize,
		ReserveTimeoutSeconds: s.ReservePoolTimeout, MaxClientConn: s.MaxClientConn, ServerIdleTimeoutSeconds: s.ServerIdleTimeout}, nil
}

// poolService rereads pgbouncer.ini on every request (under 1 KiB), once
// the project is checked by the engine, then asks it for the rest.
type poolService struct {
	e      *engine.Engine
	ini    string
	log    *slog.Logger
	outage *engine.OutageLog
}

func newPoolService(e *engine.Engine, ini string, log *slog.Logger, now func() time.Time) *poolService {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &poolService{e: e, ini: ini, log: log, outage: engine.NewOutageLog(iniOutageEvery, now)}
}

// config reads the ini and logs a read failure, rate limited. The error
// only cites the path (a file with no secret).
func (p *poolService) config() engine.PoolConfig {
	c, err := poolConfigFrom(p.ini)
	switch p.outage.Observe(err == nil) {
	case engine.OutageDown, engine.OutageStill:
		p.log.Warn("pool: pgbouncer.ini unreadable", "path", p.ini, "err", err)
	case engine.OutageUp:
		p.log.Info("pool: pgbouncer.ini readable again", "path", p.ini)
	}
	return c
}

func (p *poolService) Pool(ctx context.Context, name string) (engine.PoolReport, error) {
	return p.e.Pool(ctx, name, p.config)
}

var _ api.PoolService = (*poolService)(nil)
