package poolersetup_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/testenv"
)

// TestPooler_SearchPathNotTracked guards deploy/pgbouncer/untracked-parameters.patch.
// Since 1.26.0, PgBouncer tracks search_path and default_transaction_read_only
// and sets them again on every server connection, which breaks two things:
//   - the default it sets again is the one read when the pool was opened: an
//     "ALTER DATABASE ... SET search_path" run later (basalith-migrate asks for
//     one) never reached the clients, even on a new server connection;
//   - an empty search_path was sent as "SET search_path=;" and the client was
//     cut: pg_dump and pg_restore empty it first
//     (https://github.com/pgbouncer/pgbouncer/issues/1663).
func TestPooler_SearchPathNotTracked(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	super, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer super.Close()
	require.NoError(t, engine.Bootstrap(ctx, super, engine.Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
	_, err = super.Exec(ctx, "CREATE ROLE app LOGIN PASSWORD 'pw'")
	require.NoError(t, err)
	_, err = super.Exec(ctx, "CREATE DATABASE app OWNER app")
	require.NoError(t, err)

	dial := func() *pgx.Conn {
		cfg, err := pgx.ParseConfig("postgres://app:pw@localhost/app?sslmode=disable")
		require.NoError(t, err)
		cfg.Host, cfg.Port = s.PoolerHost, uint16(s.PoolerPort)
		cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
		c, err := pgx.ConnectConfig(ctx, cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close(context.Background()) })
		return c
	}
	pid := func(q interface {
		QueryRow(context.Context, string, ...any) pgx.Row
	}) (n int) {
		require.NoError(t, q.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&n))
		return n
	}

	// Each client below holds its server connection, so that the next one gets
	// a new one.
	hold := func(c *pgx.Conn) pgx.Tx {
		tx, err := c.Begin(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		return tx
	}

	dump, app := dial(), dial()
	first := pid(dump)
	_, err = dump.Exec(ctx, "SELECT pg_catalog.set_config('search_path', '', false)")
	require.NoError(t, err)
	require.Equal(t, first, pid(hold(app)), "the application must take the connection of the dump")
	require.NotEqual(t, first, pid(dump), "a client with an empty search_path must not be cut")
	hold(dump)

	for _, q := range []string{
		"ALTER DATABASE app SET search_path = public, extensions",
		"ALTER DATABASE app SET default_transaction_read_only = on",
	} {
		_, err = super.Exec(ctx, q)
		require.NoError(t, err)
	}
	var path, readOnly string
	next := hold(dial())
	require.NoError(t, next.QueryRow(ctx, "SELECT current_setting('search_path'), current_setting('default_transaction_read_only')").Scan(&path, &readOnly))
	require.Equal(t, "public, extensions", path, "a new server connection must have the search_path of the database")
	require.Equal(t, "on", readOnly, "a new server connection must have the default_transaction_read_only of the database")
}
