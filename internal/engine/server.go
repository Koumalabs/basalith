package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// ServerInfo describes the Postgres server.
type ServerInfo struct {
	PostgresVersion string // first word of server_version, for example "18.6"
	Connections     int    // client backends, all databases combined
	MaxConnections  int
}

// Server returns the state of the Postgres server.
func (e *Engine) Server(ctx context.Context) (ServerInfo, error) {
	var info ServerInfo
	var version, maxConns string
	if err := e.pool.QueryRow(ctx, `SHOW server_version`).Scan(&version); err != nil {
		return ServerInfo{}, fmt.Errorf("server state: version: %w", err)
	}
	fields := strings.Fields(version)
	if len(fields) == 0 {
		return ServerInfo{}, fmt.Errorf("server state: empty version")
	}
	info.PostgresVersion = fields[0]
	if err := e.pool.QueryRow(ctx, `SHOW max_connections`).Scan(&maxConns); err != nil {
		return ServerInfo{}, fmt.Errorf("server state: max_connections: %w", err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(maxConns))
	if err != nil {
		return ServerInfo{}, fmt.Errorf("server state: max_connections %q unreadable", maxConns)
	}
	info.MaxConnections = n
	if err := e.pool.QueryRow(ctx,
		`SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend'`,
	).Scan(&info.Connections); err != nil {
		return ServerInfo{}, fmt.Errorf("server state: connections: %w", err)
	}
	return info, nil
}

// Settings returns the settings the engine was opened with.
func (e *Engine) Settings() Settings {
	return e.settings
}
