package status

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/basalith/basalith/internal/store"
)

const (
	// topPerTranche: queries kept per database and per slice.
	topPerBucket = 20
	// trancheLen: duration of a slice of kept queries.
	bucketLen = 5 * time.Minute
)

// pg_stat_statements reads for the time per database: same filters as
// callsSQL (databases marked as a project, non-superuser roles). Each
// minute is read without the text (showtext := false: nothing is read from the
// texts file); the text is read only at the end of a slice, for the kept
// queries. left() bounds what Postgres sends; truncUTF8 cuts afterwards.
const (
	stmtsSQL = `SELECT d.datname::text, s.userid, s.queryid, s.toplevel, s.calls, s.total_exec_time, s.rows,
			s.shared_blks_hit, s.shared_blks_read
		FROM pg_stat_statements(showtext := false) s
		JOIN pg_database d ON d.oid = s.dbid
		JOIN pg_roles r ON r.oid = s.userid
		WHERE shobj_description(d.oid, 'pg_database') = 'basalith:project' AND NOT r.rolsuper
			AND s.queryid IS NOT NULL`
	// Mark that changes at every reset of pg_stat_statements or
	// Postgres restart: the earlier deltas no longer apply.
	resetSQL = `SELECT coalesce(stats_reset::text, '') || '|' || pg_postmaster_start_time()::text FROM pg_stat_statements_info`
	textSQL  = `SELECT d.datname::text, s.queryid, coalesce(left(s.query, 2000), '')
		FROM pg_stat_statements s
		JOIN pg_database d ON d.oid = s.dbid
		JOIN pg_roles r ON r.oid = s.userid
		WHERE s.queryid = ANY($1)
			AND shobj_description(d.oid, 'pg_database') = 'basalith:project' AND NOT r.rolsuper`
)

// stmtKey: an entry of pg_stat_statements.
type stmtKey struct {
	DB       string
	UserID   uint32
	QueryID  int64
	TopLevel bool
}

// stmtVal: the counters of an entry, or their delta between two reads.
type stmtVal struct {
	Calls    int64
	ExecMs   float64
	Rows     int64
	BlksHit  int64 // blocks read from the Postgres cache
	BlksRead int64 // blocks read outside the cache
}

func (v stmtVal) add(o stmtVal) stmtVal {
	return stmtVal{
		Calls: v.Calls + o.Calls, ExecMs: v.ExecMs + o.ExecMs, Rows: v.Rows + o.Rows,
		BlksHit: v.BlksHit + o.BlksHit, BlksRead: v.BlksRead + o.BlksRead,
	}
}

// queryKey: a query of a database, all roles combined.
type queryKey struct {
	DB      string
	QueryID int64
}

// stmtDeltas returns the deltas between two reads, summed by (database, queryid),
// all roles combined. Entry absent before, or counters going down: it was
// recreated, the delta is its current value. Entry gone (evicted):
// ignored. A query with no delta does not appear.
func stmtDeltas(prev, cur map[stmtKey]stmtVal) map[queryKey]stmtVal {
	out := map[queryKey]stmtVal{}
	for k, c := range cur {
		d := c
		if p, ok := prev[k]; ok && c.Calls >= p.Calls && c.ExecMs >= p.ExecMs && c.Rows >= p.Rows &&
			c.BlksHit >= p.BlksHit && c.BlksRead >= p.BlksRead {
			d = stmtVal{
				Calls: c.Calls - p.Calls, ExecMs: c.ExecMs - p.ExecMs, Rows: c.Rows - p.Rows,
				BlksHit: c.BlksHit - p.BlksHit, BlksRead: c.BlksRead - p.BlksRead,
			}
		}
		if d == (stmtVal{}) {
			continue
		}
		qk := queryKey{DB: k.DB, QueryID: k.QueryID}
		out[qk] = out[qk].add(d)
	}
	return out
}

// topQueries returns, for each database, its n queries with the largest ExecMs
// (then QueryID ascending).
func topQueries(acc map[queryKey]stmtVal, n int) map[string][]queryKey {
	by := map[string][]queryKey{}
	for k := range acc {
		by[k.DB] = append(by[k.DB], k)
	}
	for db, ks := range by {
		slices.SortFunc(ks, func(a, b queryKey) int {
			if c := cmp.Compare(acc[b].ExecMs, acc[a].ExecMs); c != 0 {
				return c
			}
			return cmp.Compare(a.QueryID, b.QueryID)
		})
		if len(ks) > n {
			ks = ks[:n]
		}
		by[db] = ks
	}
	return by
}

// trancheOf returns the start of the slice of t (5-minute date_bin, in UTC).
func bucketOf(t time.Time) time.Time { return t.UTC().Truncate(bucketLen) }

// statements samples the pg_stat_statements deltas since the previous
// pass and writes them: time per database on every pass, kept queries
// at every end of slice. A read that fails does not touch the state: the
// next pass computes the delta from the last successful read, if
// the interruption is short (one missed pass). Beyond that, the delta would be
// written as one minute: we start again from a new starting point.
func (c *Collector) statements(ctx context.Context, now time.Time, projects []store.ProjectSample) {
	cur, ok := c.readStmts(ctx)
	if !ok {
		return
	}
	var mark string
	if err := c.d.PG.QueryRow(ctx, resetSQL).Scan(&mark); err != nil {
		c.fail("statements", err)
		return
	}
	prev, prevAt := c.stmts, c.stmtsAt
	first := !c.haveStmts || mark != c.resetMark || now.Sub(prevAt) > 2*c.every
	c.stmts, c.stmtsAt, c.resetMark, c.haveStmts = cur, now, mark, true
	if first {
		// No starting point, counters reset or long
		// interruption: empty slice.
		c.bucket, c.acc, c.partialPending = bucketOf(now), map[queryKey]stmtVal{}, false
		return
	}

	deltas := stmtDeltas(prev, cur)
	var top []store.TopQuery
	for k, d := range deltas {
		c.acc[k] = c.acc[k].add(d)
	}
	if t := bucketOf(now); t != c.bucket {
		top = append(top, c.closeBucket(ctx)...)
		c.bucket = t
	}

	if err := c.d.Store.InsertStatements(ctx, baseTimes(now, projects, deltas, c.partialPending), top); err != nil {
		c.fail("statements_save", err)
		return
	}
	c.partialPending = false
}

// baseTimes returns one row per project database (0 without a call) and per database
// present in the deltas, sorted by name.
func baseTimes(now time.Time, projects []store.ProjectSample, deltas map[queryKey]stmtVal, partial bool) []store.BaseTime {
	per := map[string]stmtVal{}
	for _, p := range projects {
		per[p.Project] = stmtVal{}
	}
	for k, d := range deltas {
		per[k.DB] = per[k.DB].add(d)
	}
	out := make([]store.BaseTime, 0, len(per))
	for db, v := range per {
		out = append(out, store.BaseTime{At: now, Project: db, Calls: v.Calls, ExecMs: v.ExecMs, Partial: partial})
	}
	slices.SortFunc(out, func(a, b store.BaseTime) int { return cmp.Compare(a.Project, b.Project) })
	return out
}

// closeTranche returns the kept queries of the current slice and empties
// the accumulator. The text of a query that disappeared meanwhile stays empty; if
// reading the texts fails, the numbers are kept without text.
func (c *Collector) closeBucket(ctx context.Context) []store.TopQuery {
	acc := c.acc
	c.acc = map[queryKey]stmtVal{}
	if len(acc) == 0 {
		return nil
	}
	keep := topQueries(acc, topPerBucket)
	var ids []int64
	seen := map[int64]bool{}
	for _, ks := range keep {
		for _, k := range ks {
			if !seen[k.QueryID] {
				seen[k.QueryID] = true
				ids = append(ids, k.QueryID)
			}
		}
	}
	texts := c.readTexts(ctx, ids)
	var out []store.TopQuery
	for _, ks := range keep {
		for _, k := range ks {
			v := acc[k]
			out = append(out, store.TopQuery{
				Start: c.bucket, Project: k.DB, QueryID: k.QueryID, Query: texts[k],
				Calls: v.Calls, ExecMs: v.ExecMs, Rows: v.Rows, BlksHit: v.BlksHit, BlksRead: v.BlksRead,
			})
		}
	}
	slices.SortFunc(out, func(a, b store.TopQuery) int {
		return cmp.Or(cmp.Compare(a.Project, b.Project), cmp.Compare(b.ExecMs, a.ExecMs), cmp.Compare(a.QueryID, b.QueryID))
	})
	return out
}

// readStmts reads the pg_stat_statements counters, without the text.
func (c *Collector) readStmts(ctx context.Context) (map[stmtKey]stmtVal, bool) {
	rows, err := c.d.PG.Query(ctx, stmtsSQL)
	if err != nil {
		c.fail("statements", err)
		return nil, false
	}
	defer rows.Close()
	cur := map[stmtKey]stmtVal{}
	for rows.Next() {
		var k stmtKey
		var v stmtVal
		if err := rows.Scan(&k.DB, &k.UserID, &k.QueryID, &k.TopLevel, &v.Calls, &v.ExecMs, &v.Rows, &v.BlksHit, &v.BlksRead); err != nil {
			c.fail("statements", err)
			return nil, false
		}
		cur[k] = v
	}
	if err := rows.Err(); err != nil {
		c.fail("statements", err)
		return nil, false
	}
	return cur, true
}

// readTexts reads the text of the kept queries, cut at maxQueryBytes. On
// failure, only the step code is logged and the texts stay empty.
func (c *Collector) readTexts(ctx context.Context, ids []int64) map[queryKey]string {
	out := map[queryKey]string{}
	if len(ids) == 0 {
		return out
	}
	rows, err := c.d.PG.Query(ctx, textSQL, ids)
	if err != nil {
		c.fail("statements_text", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k queryKey
		var q string
		if err := rows.Scan(&k.DB, &k.QueryID, &q); err != nil {
			c.fail("statements_text", err)
			return map[queryKey]string{}
		}
		if _, ok := out[k]; !ok {
			out[k] = truncUTF8(q, maxQueryBytes)
		}
	}
	if err := rows.Err(); err != nil {
		c.fail("statements_text", err)
		return map[queryKey]string{}
	}
	return out
}
