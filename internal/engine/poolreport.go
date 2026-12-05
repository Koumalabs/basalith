package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/poolsettings"
)

// poolerReadTimeout bounds the SHOW POOLS read: the page reads it every
// 10 s, a slow pooler must not make it wait.
const poolerReadTimeout = 2 * time.Second

// maxPoolRoles bounds the read of the budget's databases and roles; beyond
// it, the read fails rather than underestimating the budget.
const maxPoolRoles = 5000

// PoolConfig: the PgBouncer settings read from pgbouncer.ini by the
// caller. Read false: file unreadable, the other fields are empty.
type PoolConfig struct {
	Read                  bool   `json:"read"`
	Mode                  string `json:"mode"`
	PoolSize              int    `json:"poolSize"`
	ReservePoolSize       int    `json:"reservePoolSize"`
	ReserveTimeoutSeconds int    `json:"reserveTimeoutSeconds"`
	MaxClientConn         int    `json:"maxClientConn"`
	// ServerIdleTimeoutSeconds: a pool connection idle for longer
	// is closed (server_idle_timeout).
	ServerIdleTimeoutSeconds int `json:"serverIdleTimeoutSeconds"`
}

// PoolReport: the pool of a database, read-only.
type PoolReport struct {
	Port     int            `json:"port"`
	TLS      bool           `json:"tls"`
	Config   PoolConfig     `json:"config"`
	Pooler   PoolerLive     `json:"pooler"`
	Postgres PostgresLive   `json:"postgres"`
	Budget   *PoolBudget    `json:"budget"`
	Accounts []AccountConns `json:"accounts"`
	// MigratePoolSize: pool size of the <database>_migrate alias.
	MigratePoolSize int `json:"migratePoolSize"`
}

// PoolerLive: the live state of the application pool (the (database, database
// role) pair of SHOW POOLS). Reachable false: the admin console
// did not answer, the other fields are 0.
type PoolerLive struct {
	Reachable      bool `json:"reachable"`
	Clients        int  `json:"clients"`
	Waiting        int  `json:"waiting"`
	Active         int  `json:"active"`
	Idle           int  `json:"idle"`
	MaxWaitSeconds int  `json:"maxWaitSeconds"`
	// ClientsAll: clients of all databases, against max_client_conn.
	ClientsAll int `json:"clientsAll"`
}

// PostgresLive: Postgres connections, whole server.
type PostgresLive struct {
	Open              int `json:"open"`
	Max               int `json:"max"`
	SuperuserReserved int `json:"superuserReserved"`
	// Reserved: reserved_connections (pg_use_reserved_connections roles).
	Reserved int `json:"reserved"`
}

// PoolBudget: the most the pools can open, against what
// Postgres accepts from ordinary roles.
type PoolBudget struct {
	Available  int          `json:"available"`
	Bases      []BudgetBase `json:"bases"`
	Migrations int          `json:"migrations"`
	Accounts   int          `json:"accounts"`
	Explorer   int          `json:"explorer"`
	Total      int          `json:"total"`
	Margin     int          `json:"margin"`
}

// BudgetBase: pool and reserve of a database.
type BudgetBase struct {
	Name string `json:"name"`
	Size int    `json:"size"`
}

// AccountConns: open connections of a database role and its ceiling.
// Kind: "application" (the database role, ceiling pool + reserve),
// "migrations" (the <database>_migrate alias, connections read from PgBouncer),
// "account" (rolconnlimit). Open nil: unknown. Limit 0: unknown.
type AccountConns struct {
	Role string `json:"role"`
	Kind string `json:"kind"`
	Open *int   `json:"open"`
	// OpenFrom: where Open comes from, "pooler" (server connections of SHOW POOLS)
	// or "postgres" (pg_stat_activity, all connections of the role).
	OpenFrom string `json:"openFrom"`
	Limit    int    `json:"limit"`
	Reached  bool   `json:"reached"`
}

// poolsReader: a pooler that can read SHOW POOLS (PgBouncerPooler).
type poolsReader interface {
	Pools(ctx context.Context) ([]PoolStat, error)
}

// budgetOf computes the budget: pool + reserve per database, the migrations
// access per database (MigratePoolSize + reserve), each account at its ceiling (with no
// ceiling: all that its two pools open), the explorer at its ceiling.
func budgetOf(conf PoolConfig, pg PostgresLive, bases []string, accountLimits, explorerLimits []int) PoolBudget {
	v := poolsettings.Values{PoolSize: conf.PoolSize, Reserve: conf.ReservePoolSize, Mode: conf.Mode, MaxClients: conf.MaxClientConn, MaxConnections: pg.Max}
	r := poolsettings.BudgetOf(v, poolsettings.Usage{Bases: bases, AccountLimits: accountLimits, ExplorerLimits: explorerLimits,
		SuperuserReserved: pg.SuperuserReserved, Reserved: pg.Reserved})
	b := PoolBudget{Available: r.Available, Bases: []BudgetBase{}, Migrations: r.Migrations, Accounts: r.Accounts,
		Explorer: r.Explorer, Total: r.Total, Margin: r.Margin}
	for _, n := range bases {
		b.Bases = append(b.Bases, BudgetBase{Name: n, Size: r.PerBase})
	}
	return b
}

// Pool reads the pool of the database: settings (readConf, called once the project is checked),
// live PgBouncer (SHOW POOLS, at most poolerReadTimeout; unreachable:
// Pooler.Reachable false, no error), Postgres, budget and connections per
// account. The project is checked before any read. Read-only.
func (e *Engine) Pool(ctx context.Context, base string, readConf func() PoolConfig) (PoolReport, error) {
	if err := e.checkBase(ctx, base); err != nil {
		return PoolReport{}, err
	}
	conf := readConf()
	r := PoolReport{Port: e.settings.PoolerPort, TLS: e.settings.SSLMode != "disable", Config: conf, Accounts: []AccountConns{}}

	var err error
	if r.Postgres, err = readPostgresLive(ctx, e.pool); err != nil {
		return PoolReport{}, fmt.Errorf("pool of %s: Postgres settings: %w", base, err)
	}
	bases, err := projectBases(ctx, e.pool, maxPoolRoles)
	if err != nil {
		return PoolReport{}, fmt.Errorf("pool of %s: databases: %w", base, err)
	}
	roles, err := poolRoles(ctx, e.pool, base, maxPoolRoles)
	if err != nil {
		return PoolReport{}, fmt.Errorf("pool of %s: accounts: %w", base, err)
	}

	r.MigratePoolSize = MigratePoolSize
	pooled := e.readPooler(ctx, base, &r.Pooler)

	accountLimits, explorerLimits := roleLimits(roles, base)
	var app AccountConns
	var accounts []AccountConns
	for _, x := range roles {
		open := x.open
		switch {
		case x.name == base:
			// The database role also goes through <database>_migrate: only the
			// server connections of the (database, database) pair are its own.
			// Without a pooler, pg_stat_activity counts the whole role, and says so.
			if pooled != nil {
				app = AccountConns{Role: base, Kind: "application", Open: &pooled.app, OpenFrom: "pooler"}
			} else {
				app = AccountConns{Role: base, Kind: "application", Open: &open, OpenFrom: "postgres"}
			}
		case roleKindOf(x) == roleAccount:
			if mb, _, ok := parseAccountComment(x.comment); ok && mb == base && strings.HasPrefix(x.name, base+".") {
				accounts = append(accounts, AccountConns{Role: x.name, Kind: "account", Open: &open, OpenFrom: "postgres", Limit: x.limit,
					Reached: x.limit >= 0 && open >= x.limit})
			}
		}
	}
	if app.Role == "" {
		app = AccountConns{Role: base, Kind: "application"}
	}
	migr := AccountConns{Role: base + MigrateSuffix, Kind: "migrations"}
	if pooled != nil {
		migr.Open, migr.OpenFrom = &pooled.migrate, "pooler"
	}
	if conf.Read {
		app.Limit = conf.PoolSize + conf.ReservePoolSize
		migr.Limit = MigratePoolSize + conf.ReservePoolSize
		b := budgetOf(conf, r.Postgres, bases, accountLimits, explorerLimits)
		r.Budget = &b
	}
	// Reached only applies to accounts, the only ones with a ceiling of their own.
	r.Accounts = append(append(r.Accounts, app, migr), accounts...)
	return r, nil
}

// pooledConns: server connections read from SHOW POOLS.
type pooledConns struct{ app, migrate int }

// poolerOutageEvery: at most one log line per period while the
// PgBouncer console stays unreachable.
const poolerOutageEvery = 5 * time.Minute

func (e *Engine) poolerOutage() *OutageLog {
	e.outageOnce.Do(func() { e.outage = NewOutageLog(poolerOutageEvery, e.clock) })
	return e.outage
}

// readPooler fills live from SHOW POOLS and returns the server connections
// of the (database, database) pair and of the <database>_migrate alias (nil if the pooler
// did not answer). Outages are logged spaced out (OutageLog), without
// the error text (it may quote the host and port).
func (e *Engine) readPooler(ctx context.Context, base string, live *PoolerLive) *pooledConns {
	pr, ok := e.pooler.(poolsReader)
	if !ok {
		return nil
	}
	pctx, cancel := context.WithTimeout(ctx, poolerReadTimeout)
	defer cancel()
	stats, err := pr.Pools(pctx)
	if err != nil && ctx.Err() != nil {
		return nil // request abandoned: nothing to say about the pooler
	}
	switch e.poolerOutage().Observe(err == nil) {
	case OutageDown:
		e.log.Warn("pool: PgBouncer console unreachable", "project", base, "step", "show_pools")
	case OutageStill:
		e.log.Warn("pool: PgBouncer console still unreachable", "project", base, "step", "show_pools")
	case OutageUp:
		e.log.Info("pool: PgBouncer console reachable again", "project", base, "step", "show_pools")
	}
	if err != nil {
		return nil
	}
	live.Reachable = true
	var out pooledConns
	for _, s := range stats {
		if s.Database == "pgbouncer" {
			continue // the admin console itself
		}
		live.ClientsAll += s.ClActive + s.ClWaiting
		servers := s.SvActive + s.SvIdle + s.SvUsed + s.SvTested + s.SvLogin
		switch {
		case s.Database == base && s.User == base:
			live.Clients = s.ClActive + s.ClWaiting
			live.Waiting = s.ClWaiting
			live.Active = s.SvActive
			live.Idle = servers - s.SvActive
			live.MaxWaitSeconds = s.MaxWait
			out.app = servers
		case s.Database == base+MigrateSuffix:
			out.migrate += servers
		}
	}
	return &out
}
