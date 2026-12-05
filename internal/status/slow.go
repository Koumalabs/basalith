package status

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"
)

// maxQueryBytes: maximum size of the text of a returned query.
const maxQueryBytes = 2000

// SlowQuery is a normalized query from pg_stat_statements.
type SlowQuery struct {
	Database string  `json:"database"`
	Query    string  `json:"query"`
	Calls    int64   `json:"calls"`
	MeanMs   float64 `json:"meanMs"`
	TotalMs  float64 `json:"totalMs"`
	Rows     int64   `json:"rows"`
}

// slowSQL: only databases marked as a project count, and only non-superuser
// roles (the console works as superuser, including in the project
// databases). left() bounds what Postgres sends; the exact cut in bytes is
// done afterwards.
const slowSQL = `SELECT d.datname::text, left(s.query, 2000), s.calls, s.mean_exec_time, s.total_exec_time, s.rows
	FROM pg_stat_statements s
	JOIN pg_database d ON d.oid = s.dbid
	JOIN pg_roles r ON r.oid = s.userid
	WHERE shobj_description(d.oid, 'pg_database') = 'basalith:project' AND NOT r.rolsuper
		AND ($2 = '' OR d.datname = $2)
	ORDER BY %s DESC, s.queryid LIMIT $1`

// SlowQueries returns the slowest project queries: order is
// "mean" (average duration) or "total" (cumulated duration). database "": all projects.
func SlowQueries(ctx context.Context, q pgxQuerier, order string, limit int, database string) ([]SlowQuery, error) {
	var col string
	switch order {
	case "mean":
		col = "s.mean_exec_time"
	case "total":
		col = "s.total_exec_time"
	default:
		return nil, errors.New("slow queries: unknown sort")
	}
	rows, err := q.Query(ctx, fmt.Sprintf(slowSQL, col), limit, database)
	if err != nil {
		return nil, fmt.Errorf("reading slow queries: %w", err)
	}
	defer rows.Close()
	out := []SlowQuery{}
	for rows.Next() {
		var s SlowQuery
		if err := rows.Scan(&s.Database, &s.Query, &s.Calls, &s.MeanMs, &s.TotalMs, &s.Rows); err != nil {
			return nil, fmt.Errorf("reading slow queries: %w", err)
		}
		s.Query = truncUTF8(s.Query, maxQueryBytes)
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading slow queries: %w", err)
	}
	return out, nil
}

// truncUTF8 cuts s to at most max bytes, without breaking a character.
func truncUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	n := max
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
