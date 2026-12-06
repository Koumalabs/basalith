package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// What the collector did to unblock Valkey during a pass (CacheSample.Event).
const (
	// CacheScriptKilled: a script ran past busy-reply-threshold and SCRIPT
	// KILL stopped it.
	CacheScriptKilled = "script-killed"
	// CacheRestarted: the script had already written (UNKILLABLE): SHUTDOWN
	// NOSAVE, Docker started Valkey again, the cache starts empty.
	CacheRestarted = "restarted"
)

// CacheSample is a sample of the Valkey cache. The counters (Evicted,
// AuthFailures) count from Valkey's start: they fall back to zero when it
// restarts.
type CacheSample struct {
	At                               time.Time
	Used, Max, Evicted, AuthFailures int64
	Clients                          int
	Event                            string // "", CacheScriptKilled or CacheRestarted
}

// InsertCacheSample writes a cache sample; a second one at the same time is
// ignored.
func (s *Store) InsertCacheSample(ctx context.Context, x CacheSample) error {
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO metrics_cache (at, used_bytes, max_bytes, evicted_keys, auth_failures, clients, event)
		VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (at) DO NOTHING`,
		x.At, x.Used, x.Max, x.Evicted, x.AuthFailures, x.Clients, x.Event); err != nil {
		return fmt.Errorf("writing the cache sample: %w", err)
	}
	return nil
}

const cacheColumns = `at, used_bytes, max_bytes, evicted_keys, auth_failures, clients, event`

func scanCache(row pgx.Row) (CacheSample, error) {
	var x CacheSample
	err := row.Scan(&x.At, &x.Used, &x.Max, &x.Evicted, &x.AuthFailures, &x.Clients, &x.Event)
	return x, err
}

// LatestCacheSample returns the most recent cache sample; false if there is
// none.
func (s *Store) LatestCacheSample(ctx context.Context) (CacheSample, bool, error) {
	x, err := scanCache(s.pool.QueryRow(ctx, `SELECT `+cacheColumns+` FROM metrics_cache ORDER BY at DESC LIMIT 1`))
	if err == pgx.ErrNoRows {
		return CacheSample{}, false, nil
	}
	if err != nil {
		return CacheSample{}, false, fmt.Errorf("reading the latest cache sample: %w", err)
	}
	return x, true, nil
}

// CacheSince returns the cache samples since since (inclusive), sorted by
// date. The alerts read them.
func (s *Store) CacheSince(ctx context.Context, since time.Time) ([]CacheSample, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+cacheColumns+` FROM metrics_cache WHERE at >= $1 ORDER BY at`, since)
	if err != nil {
		return nil, fmt.Errorf("reading the cache samples: %w", err)
	}
	defer rows.Close()
	var out []CacheSample
	for rows.Next() {
		x, err := scanCache(rows)
		if err != nil {
			return nil, fmt.Errorf("reading the cache samples: %w", err)
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading the cache samples: %w", err)
	}
	return out, nil
}
