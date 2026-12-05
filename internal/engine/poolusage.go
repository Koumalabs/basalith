package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/basalith/basalith/internal/poolsettings"
)

// readPostgresLive reads max_connections, the reserved connections and the
// open client connections.
func readPostgresLive(ctx context.Context, q rowsQuerier) (PostgresLive, error) {
	var p PostgresLive
	err := q.QueryRow(ctx, `
SELECT pg_catalog.current_setting('max_connections')::int,
       pg_catalog.current_setting('superuser_reserved_connections')::int,
       COALESCE(NULLIF(pg_catalog.current_setting('reserved_connections', true), ''), '0')::int,
       (SELECT pg_catalog.count(*)::int FROM pg_catalog.pg_stat_activity WHERE backend_type = 'client backend')`).
		Scan(&p.Max, &p.SuperuserReserved, &p.Reserved, &p.Open)
	return p, err
}

// projectBases returns the project databases, by name.
func projectBases(ctx context.Context, q rowsQuerier, limit int) ([]string, error) {
	rows, err := q.Query(ctx, `
SELECT d.datname FROM pg_catalog.pg_database d
WHERE pg_catalog.shobj_description(d.oid, 'pg_database') = $1
ORDER BY d.datname LIMIT $2`, projectComment, limit+1)
	if err != nil {
		return nil, err
	}
	bases, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err == nil && len(bases) > limit {
		return nil, fmt.Errorf("more than %d project databases: the budget cannot be computed", limit)
	}
	return bases, err
}

// roleConns: a role the budget can count, its ceiling and its
// open connections.
type roleConns struct {
	name, comment string
	limit, open   int
}

// poolRoles returns the database role (if it exists), the accounts and the
// explorer roles, by name. Empty base: no database role.
func poolRoles(ctx context.Context, q rowsQuerier, base string, limit int) ([]roleConns, error) {
	rows, err := q.Query(ctx, `
SELECT r.rolname, r.rolconnlimit, COALESCE(pg_catalog.shobj_description(r.oid, 'pg_authid'), ''), COALESCE(a.n, 0)
FROM pg_catalog.pg_roles r
LEFT JOIN (SELECT usename, pg_catalog.count(*)::int AS n FROM pg_catalog.pg_stat_activity
           WHERE backend_type = 'client backend' GROUP BY usename) a ON a.usename = r.rolname
WHERE (r.rolname = $1 AND $1 <> '')
   OR `+markLike("pg_catalog.shobj_description(r.oid, 'pg_authid')")+`
   OR pg_catalog.starts_with(r.rolname, $2)
ORDER BY r.rolname LIMIT $3`, base, explorerPrefix, limit+1)
	if err != nil {
		return nil, err
	}
	roles, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (roleConns, error) {
		var x roleConns
		err := row.Scan(&x.name, &x.limit, &x.comment, &x.open)
		return x, err
	})
	if err == nil && len(roles) > limit {
		return nil, fmt.Errorf("more than %d roles (accounts and explorer): the budget cannot be computed", limit)
	}
	return roles, err
}

type roleKind int

const (
	roleOther roleKind = iota
	roleExplorer
	roleAccount
)

// roleKindOf: an explorer role, an account, or nothing the budget
// counts (an account being deleted no longer connects).
func roleKindOf(x roleConns) roleKind {
	switch {
	case strings.HasPrefix(x.name, explorerPrefix):
		return roleExplorer
	case isDeleting(x.comment):
		return roleOther
	case isMark(x.comment):
		return roleAccount
	}
	return roleOther
}

// roleLimits returns the ceilings of the accounts and those of the
// explorer roles; the database role is not part of it.
func roleLimits(roles []roleConns, base string) (accounts, explorer []int) {
	for _, x := range roles {
		if x.name == base {
			continue
		}
		switch roleKindOf(x) {
		case roleExplorer:
			explorer = append(explorer, x.limit)
		case roleAccount:
			accounts = append(accounts, x.limit)
		}
	}
	return accounts, explorer
}

// readPoolUsage reads what the budget counts besides the settings.
func readPoolUsage(ctx context.Context, q rowsQuerier) (poolsettings.Usage, error) {
	return readPoolUsageLimit(ctx, q, maxPoolRoles)
}

// readPoolUsageLimit: readPoolUsage with at most limit databases and limit roles
// (beyond: an error, never an underestimated budget).
func readPoolUsageLimit(ctx context.Context, q rowsQuerier, limit int) (poolsettings.Usage, error) {
	pg, err := readPostgresLive(ctx, q)
	if err != nil {
		return poolsettings.Usage{}, fmt.Errorf("pool usage: Postgres settings: %w", err)
	}
	bases, err := projectBases(ctx, q, limit)
	if err != nil {
		return poolsettings.Usage{}, fmt.Errorf("pool usage: databases: %w", err)
	}
	roles, err := poolRoles(ctx, q, "", limit)
	if err != nil {
		return poolsettings.Usage{}, fmt.Errorf("pool usage: accounts: %w", err)
	}
	acc, expl := roleLimits(roles, "")
	return poolsettings.Usage{Bases: bases, AccountLimits: acc, ExplorerLimits: expl,
		SuperuserReserved: pg.SuperuserReserved, Reserved: pg.Reserved}, nil
}

// PoolUsage reads, for the budget: the project databases, the ceiling of the
// accounts (except accounts being deleted; -1 with no ceiling), that of the
// explorer roles, superuser_reserved_connections and reserved_connections.
// Read-only.
func (e *Engine) PoolUsage(ctx context.Context) (poolsettings.Usage, error) {
	return readPoolUsage(ctx, e.pool)
}

// PoolUsageAt is PoolUsage on a single admin connection, without
// bootstrapping Postgres as Open does: the service that applies the pool
// settings changes nothing else.
func PoolUsageAt(ctx context.Context, adminDSN string) (poolsettings.Usage, error) {
	cfg, err := pgx.ParseConfig(adminDSN)
	if err != nil {
		// The pgx message may repeat the DSN, password included.
		return poolsettings.Usage{}, errors.New("pool usage: invalid admin DSN")
	}
	withConnectTimeout(&cfg.Config)
	pinRole(cfg)
	cfg.RuntimeParams["search_path"] = pinnedSearchPath
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return poolsettings.Usage{}, fmt.Errorf("pool usage: admin connection: %w", err)
	}
	defer closeQuietly(ctx, c)
	return readPoolUsage(ctx, c)
}
