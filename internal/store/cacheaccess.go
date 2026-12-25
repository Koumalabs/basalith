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

// CacheNamesKept is how long the name of a cache access is remembered after
// it was last seen in Valkey.
const CacheNamesKept = 30 * 24 * time.Hour

// SeeCacheNames records when each cache access was last seen, keeping the
// latest date, and drops the names not seen for CacheNamesKept.
func (s *Store) SeeCacheNames(ctx context.Context, seen map[string]time.Time) error {
	names := make([]string, 0, len(seen))
	dates := make([]time.Time, 0, len(seen))
	for n, at := range seen {
		names, dates = append(names, n), append(dates, at)
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO cache_names (name, seen_at)
		SELECT * FROM unnest($1::text[], $2::timestamptz[])
		ON CONFLICT (name) DO UPDATE SET seen_at = greatest(cache_names.seen_at, excluded.seen_at)`, names, dates); err != nil {
		return fmt.Errorf("recording the names of the cache accesses: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM cache_names WHERE seen_at < $1`, time.Now().Add(-CacheNamesKept)); err != nil {
		return fmt.Errorf("dropping the old names of cache accesses: %w", err)
	}
	return nil
}

// RecentCacheNames returns the names of the cache accesses seen within
// CacheNamesKept, those deleted since included. complete is false while the
// memory is younger than that: an access deleted before it began is missing.
func (s *Store) RecentCacheNames(ctx context.Context) (names []string, complete bool, err error) {
	from := time.Now().Add(-CacheNamesKept)
	var list []string
	if err := s.pool.QueryRow(ctx, `
		SELECT coalesce((SELECT array_agg(name) FROM cache_names WHERE seen_at >= $1), '{}'),
		       coalesce((SELECT min(since) <= $1 FROM cache_names_since), false)`, from).Scan(&list, &complete); err != nil {
		return nil, false, fmt.Errorf("reading the recent names of cache accesses: %w", err)
	}
	return list, complete, nil
}
