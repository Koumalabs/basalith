// Package store keeps the administrator accounts and the console sessions
// in the "basalith" database.
package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

const (
	// DBName is the Basalith database.
	DBName = "basalith"

	// lockKey serializes the creation of the database and the schema between several
	// processes that open the store at the same time.
	lockKey int64 = 7022857782

	defaultConnectTimeout = 10 * time.Second
)

// Store gives access to the accounts and the sessions.
type Store struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// Open connects with adminDSN, creates the "basalith" database if it is missing,
// applies the schema and returns a store linked to that database.
func Open(ctx context.Context, adminDSN string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(adminDSN)
	if err != nil {
		return nil, errors.New("opening the store: invalid DSN")
	}
	withConnectTimeout(&cfg.ConnConfig.Config)

	if err := ensureDatabase(ctx, cfg.ConnConfig); err != nil {
		return nil, err
	}

	cfg = cfg.Copy()
	cfg.ConnConfig.Database = DBName
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("opening the store: %w", err)
	}
	if err := applySchema(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool, now: time.Now}, nil
}

// Close closes the connections.
func (s *Store) Close() { s.pool.Close() }

func withConnectTimeout(c *pgconn.Config) {
	if c.ConnectTimeout == 0 {
		c.ConnectTimeout = defaultConnectTimeout
	}
}

func ensureDatabase(ctx context.Context, cc *pgx.ConnConfig) error {
	conn, err := pgx.ConnectConfig(ctx, cc)
	if err != nil {
		return fmt.Errorf("opening the store: administrator connection: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		return fmt.Errorf("opening the store: lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, lockKey)
	}()

	var exists bool
	if err := conn.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, DBName).Scan(&exists); err != nil {
		return fmt.Errorf("opening the store: %w", err)
	}
	if !exists {
		_, err := conn.Exec(ctx, `CREATE DATABASE `+DBName+` TEMPLATE template0 ENCODING 'UTF8'`)
		var pgErr *pgconn.PgError
		if err != nil && !(errors.As(err, &pgErr) && pgErr.Code == "42P04") {
			return fmt.Errorf("opening the store: creating the database: %w", err)
		}
	}
	if _, err := conn.Exec(ctx, `REVOKE ALL ON DATABASE `+DBName+` FROM PUBLIC`); err != nil {
		return fmt.Errorf("opening the store: removing PUBLIC rights: %w", err)
	}
	return nil
}

func applySchema(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("opening the store: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
		return fmt.Errorf("opening the store: lock: %w", err)
	}
	if _, err := tx.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("opening the store: schema: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("opening the store: schema: %w", err)
	}
	return nil
}
