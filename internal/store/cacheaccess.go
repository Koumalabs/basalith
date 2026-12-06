package store

import (
	"context"
	"fmt"
	"time"
)

// RecordCacheAccess notes the creation date of a cache access (now); a
// second call for the same name restarts the date.
func (s *Store) RecordCacheAccess(ctx context.Context, name string) error {
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO cache_accesses (name) VALUES ($1)
		ON CONFLICT (name) DO UPDATE SET created_at = now()`, name); err != nil {
		return fmt.Errorf("recording the cache access: %w", err)
	}
	return nil
}

// CacheAccessDates returns the creation date of each known cache access, by name.
func (s *Store) CacheAccessDates(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, created_at FROM cache_accesses`)
	if err != nil {
		return nil, fmt.Errorf("reading the cache access dates: %w", err)
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var name string
		var at time.Time
		if err := rows.Scan(&name, &at); err != nil {
			return nil, fmt.Errorf("reading the cache access dates: %w", err)
		}
		out[name] = at
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading the cache access dates: %w", err)
	}
	return out, nil
}

// ForgetCacheAccess removes the date of a cache access.
func (s *Store) ForgetCacheAccess(ctx context.Context, name string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM cache_accesses WHERE name = $1`, name); err != nil {
		return fmt.Errorf("forgetting the cache access: %w", err)
	}
	return nil
}

// PruneCacheAccesses removes the dates of every access not in keep; an empty
// keep removes them all.
func (s *Store) PruneCacheAccesses(ctx context.Context, keep []string) error {
	if keep == nil {
		keep = []string{}
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM cache_accesses WHERE name <> ALL($1::text[])`, keep); err != nil {
		return fmt.Errorf("pruning the cache accesses: %w", err)
	}
	return nil
}
