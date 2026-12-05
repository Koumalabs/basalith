package explorer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrBadQuery: unknown column or operator, missing or invalid value
// for the type, pagination out of range. The message says what to fix.
var ErrBadQuery = errors.New("invalid query")

const (
	// maxPageSize: rows per page, at most.
	maxPageSize = 500
	// maxCellBytes: beyond it, a cell is cut and marked truncated.
	maxCellBytes = 10240
	// maxRowBytes: on a wide table, the per-cell bound goes down so
	// that a row fits in this budget; a page of maxResultBytes then always
	// holds several rows.
	maxRowBytes = maxResultBytes / 10
	// estimateAbove: beyond this reltuples, the total is the estimate.
	estimateAbove = 100000
	// countTimeout bounds the exact count(*) of the total.
	countTimeout = "2s"
	// maxFilters and maxSorts bound the size of the query.
	maxFilters = 50
	maxSorts   = 10
)

// Filter: Op is eq, neq, lt, lte, gt, gte, contains, is_null or is_not_null.
// Value is required except for is_null and is_not_null.
type Filter struct {
	Column string  `json:"column"`
	Op     string  `json:"op"`
	Value  *string `json:"value"`
}

type Sort struct {
	Column string `json:"column"`
	Desc   bool   `json:"desc"`
}

type RowsQuery struct {
	Filters []Filter `json:"filters"`
	Sort    []Sort   `json:"sort"`
	Limit   int      `json:"limit"`
	Offset  int      `json:"offset"`
}

type GridColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Editable bool   `json:"editable"`
}

type RowsResult struct {
	Columns []GridColumn `json:"columns"`
	// Rows: each cell is its Postgres text, or nil for NULL.
	Rows [][]*string `json:"rows"`
	// Truncated only exists if at least one cell is cut.
	Truncated [][]bool `json:"truncated,omitempty"`
	// PageTruncated: the page stopped at the byte cap
	// (maxResultBytes), before Limit rows.
	PageTruncated bool `json:"pageTruncated"`
	// Total is -1 when it is unknown; TotalExact says whether it is a count.
	Total      int64 `json:"total"`
	TotalExact bool  `json:"totalExact"`
	// Key: primary key columns, empty without a key.
	Key []string `json:"key"`
}

// compareOps: the comparison operators, by filter name.
var compareOps = map[string]string{"eq": "=", "neq": "<>", "lt": "<", "lte": "<=", "gt": ">", "gte": ">="}

// escapeLike protects %, _ and \ for an ILIKE with default escaping.
var escapeLike = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func badQuery(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadQuery, fmt.Sprintf(format, a...))
}

// sqlState returns the SQLSTATE of a Postgres error, "" otherwise.
func sqlState(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

// Failure is a data access error for which Postgres gave the
// SQLSTATE. The message contains neither a value nor Postgres text; Code is used
// for the log and the HTTP status.
type Failure struct {
	Code string
	Err  error
}

func (f *Failure) Error() string { return f.Err.Error() }
func (f *Failure) Unwrap() error { return f.Err }

// withCode attaches the SQLSTATE to err, unless it is empty or already attached.
func withCode(code string, err error) error {
	var f *Failure
	if code == "" || err == nil || errors.As(err, &f) {
		return err
	}
	return &Failure{Code: code, Err: err}
}

// readFailure describes a read failure without copying Postgres's
// message, which may quote a cell or filter value.
func readFailure(ctx context.Context, err error) error {
	return withCode(sqlState(err), readMessage(ctx, err))
}

func readMessage(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("reading rows: %w", ctx.Err())
	}
	switch code := sqlState(err); code {
	case "":
		return errors.New("reading rows: unexpected error, try again; if it persists, check the server logs")
	case "57014":
		return errors.New("reading rows: the read timed out, add a filter or reduce the page")
	case "42501":
		return errors.New("reading rows: insufficient rights on this table, check the rights of the project's role")
	default:
		return fmt.Errorf("reading rows: SQL error %s, try again; if it persists, check the server logs", code)
	}
}

// Rows reads a page of rows from a table or a view.
//
// The read runs under search_path = pg_catalog, <schemas of the types of the
// table>, pg_temp: a project operator does not hide the system ones, and
// extension types (citext...) keep their operators.
func (x *Explorer) Rows(ctx context.Context, project, schema, table string, q RowsQuery) (RowsResult, error) {
	if q.Limit < 1 || q.Limit > maxPageSize {
		return RowsResult{}, badQuery("the page must hold from 1 to %d rows", maxPageSize)
	}
	if q.Offset < 0 {
		return RowsResult{}, badQuery("the offset cannot be negative")
	}
	if len(q.Filters) > maxFilters || len(q.Sort) > maxSorts {
		return RowsResult{}, badQuery("too many filters or sorts (%d filters and %d sorts at most)", maxFilters, maxSorts)
	}

	res := RowsResult{Columns: []GridColumn{}, Rows: [][]*string{}, Key: []string{}}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		st, oid, err := structureOf(ctx, c, schema, table)
		if err != nil {
			return err
		}
		var relkind string
		var estimate int64
		var alwaysIdentity, typeSchemas []string
		err = c.QueryRow(ctx, `
SELECT c.relkind::text,
       CASE WHEN c.relkind = 'p'
            THEN (SELECT coalesce(sum(greatest(l.reltuples, 0)), 0) FROM pg_partition_tree(c.oid) t
                    JOIN pg_class l ON l.oid = t.relid WHERE t.isleaf)
            ELSE greatest(c.reltuples, 0) END::bigint,
       ARRAY(SELECT a.attname::text FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attidentity = 'a'),
       ARRAY(SELECT DISTINCT n.nspname::text FROM pg_attribute a
               JOIN pg_type t ON t.oid = a.atttypid JOIN pg_namespace n ON n.oid = t.typnamespace
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
                AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast'))
  FROM pg_class c WHERE c.oid = $1`, oid).Scan(&relkind, &estimate, &alwaysIdentity, &typeSchemas)
		if err != nil {
			return fmt.Errorf("reading the table: %w", err)
		}

		// Filters: type without modifier, see baseTypes (char(3) and bit(3)
		// do not compare through "character" or "bit").
		base, err := baseTypes(ctx, c, oid)
		if err != nil {
			return err
		}
		byName := map[string]Column{}
		for _, col := range st.Columns {
			byName[col.Name] = col
		}
		// The read follows the table's types: their schema is in the path.
		path := []string{"pg_catalog"}
		for _, s := range typeSchemas {
			path = append(path, pgx.Identifier{s}.Sanitize())
		}
		path = append(path, "pg_temp")
		if _, err := c.Exec(ctx, `SELECT set_config('search_path', $1, false)`, strings.Join(path, ", ")); err != nil {
			return fmt.Errorf("preparing the read: %w", err)
		}

		// Query: every identifier comes from st (the catalog), never from the client.
		var args []any
		param := func(v string) string {
			args = append(args, v)
			return fmt.Sprintf("$%d", len(args))
		}
		var where []string
		for _, f := range q.Filters {
			col, ok := byName[f.Column]
			if !ok {
				return badQuery("column %q does not exist in this table", f.Column)
			}
			id := pgx.Identifier{col.Name}.Sanitize()
			switch f.Op {
			case "is_null":
				where = append(where, id+" IS NULL")
			case "is_not_null":
				where = append(where, id+" IS NOT NULL")
			case "contains":
				if f.Value == nil {
					return badQuery("the filter on %q needs a value", f.Column)
				}
				where = append(where, fmt.Sprintf(`CAST(%s AS text) ILIKE '%%' || %s || '%%'`, id, param(escapeLike.Replace(*f.Value))))
			default:
				op, ok := compareOps[f.Op]
				if !ok {
					return badQuery("operator %q does not exist: use eq, neq, lt, lte, gt, gte, contains, is_null or is_not_null", f.Op)
				}
				if f.Value == nil {
					return badQuery("the filter on %q needs a value", f.Column)
				}
				// The type comes from format_type (baseTypes), not from the client. The internal CAST
				// to text fixes the parameter's type: Postgres rejects the
				// value at conversion, not pgx at encoding.
				where = append(where, fmt.Sprintf("%s %s CAST(CAST(%s AS text) AS %s)", id, op, param(*f.Value), base[col.Name]))
			}
		}
		whereSQL := ""
		if len(where) > 0 {
			whereSQL = " WHERE " + strings.Join(where, " AND ")
		}

		var order []string
		inSort := map[string]bool{}
		for _, s := range q.Sort {
			col, ok := byName[s.Column]
			if !ok {
				return badQuery("column %q does not exist in this table", s.Column)
			}
			inSort[col.Name] = true
			o := pgx.Identifier{col.Name}.Sanitize()
			if s.Desc {
				o += " DESC"
			}
			order = append(order, o)
		}
		// Tie-break: without it, two pages of the same sort could overlap.
		if len(st.PrimaryKey) > 0 {
			for _, k := range st.PrimaryKey {
				if !inSort[k] {
					order = append(order, pgx.Identifier{k}.Sanitize())
				}
			}
		} else if relkind == "r" || relkind == "m" || relkind == "p" {
			order = append(order, "ctid") // a view has no ctid
		}
		orderSQL := ""
		if len(order) > 0 {
			orderSQL = " ORDER BY " + strings.Join(order, ", ")
		}

		readOnly := relkind == "v" || relkind == "m" || len(st.PrimaryKey) == 0
		always := map[string]bool{}
		for _, n := range alwaysIdentity {
			always[n] = true
		}
		sel := make([]string, len(st.Columns))
		cellBytes := cellLimit(len(st.Columns))
		for i, col := range st.Columns {
			// left() bounds the transfer from Postgres, hence each row read:
			// cellBytes+1 characters are enough to know whether the cell exceeds
			// cellBytes bytes.
			sel[i] = selectCell(col.Name, cellBytes)
			res.Columns = append(res.Columns, GridColumn{Name: col.Name, Type: col.Type,
				Editable: !readOnly && col.Generated == "" && !always[col.Name]})
		}
		if len(sel) == 0 {
			return badQuery("this table has no columns")
		}
		res.Key = append(res.Key, st.PrimaryKey...)

		from := pgx.Identifier{schema, table}.Sanitize()
		pageArgs := append(append([]any{}, args...), q.Limit, q.Offset)
		rows, err := c.Query(ctx, fmt.Sprintf("SELECT %s FROM %s%s%s LIMIT $%d OFFSET $%d",
			strings.Join(sel, ", "), from, whereSQL, orderSQL, len(args)+1, len(args)+2), pageArgs...)
		if err != nil {
			return x.queryFailure(ctx, c, err, q, byName, base)
		}
		defer rows.Close()
		var cuts [][]bool
		anyCut := false
		size := 0
		for rows.Next() {
			cells := make([]*string, len(sel))
			dest := make([]any, len(sel))
			for i := range cells {
				dest[i] = &cells[i]
			}
			if err := rows.Scan(dest...); err != nil {
				return readFailure(ctx, err)
			}
			cut, rowSize := cutRow(cells, cellBytes)
			// Page cap, counted like an editor result: we
			// stop, the rest is not kept.
			if size+rowSize > maxResultBytes {
				res.PageTruncated = true
				break
			}
			size += rowSize
			res.Rows = append(res.Rows, cells)
			cuts = append(cuts, cut)
			anyCut = anyCut || cut != nil
		}
		if err := rows.Err(); err != nil {
			return x.queryFailure(ctx, c, err, q, byName, base)
		}
		rows.Close()
		if anyCut {
			for i, cut := range cuts {
				if cut == nil {
					cuts[i] = make([]bool, len(sel))
				}
			}
			res.Truncated = cuts
		}

		// Total.
		if estimate > estimateAbove {
			res.Total = estimate
			if len(q.Filters) > 0 {
				res.Total = -1
			}
			return nil
		}
		res.Total, res.TotalExact = -1, false
		tx, err := c.Begin(ctx)
		if err != nil {
			return readFailure(ctx, err)
		}
		defer func() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
			defer cancel()
			_ = tx.Rollback(rctx)
		}()
		if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '"+countTimeout+"'"); err != nil {
			return readFailure(ctx, err)
		}
		var n int64
		err = tx.QueryRow(ctx, "SELECT count(*) FROM "+from+whereSQL, args...).Scan(&n)
		switch {
		case err == nil:
			res.Total, res.TotalExact = n, true
		case ctx.Err() == nil && sqlState(err) == "57014":
			// Too long: the total stays unknown, the page is served.
		default:
			return readFailure(ctx, err)
		}
		return nil
	})
	if err != nil {
		return RowsResult{}, err
	}
	return res, nil
}

// cutRow cuts each cell of cells beyond lim bytes, on a character
// boundary, and returns the cut matrix (nil if nothing is cut) and
// the counted size of the row.
func cutRow(cells []*string, lim int) (cut []bool, size int) {
	for i, cell := range cells {
		size += cellOverhead
		if cell == nil {
			continue
		}
		if len(*cell) <= lim {
			size += len(*cell)
			continue
		}
		n := lim
		for n > 0 && !utf8.RuneStart((*cell)[n]) {
			n--
		}
		s := (*cell)[:n]
		cells[i] = &s
		if cut == nil {
			cut = make([]bool, len(cells))
		}
		cut[i] = true
		size += n
	}
	return cut, size
}

// selectCell reads a column as text, bounded from Postgres to lim+1
// characters: enough to know whether it exceeds lim bytes.
func selectCell(name string, lim int) string {
	return fmt.Sprintf("left(CAST(%s AS text), %d)", pgx.Identifier{name}.Sanitize(), lim+1)
}

// cellLimit: bytes kept per cell for a table of n columns, at most
// maxCellBytes, and few enough for a row to fit in maxRowBytes.
func cellLimit(n int) int {
	if n > 0 && maxRowBytes/n < maxCellBytes {
		return maxRowBytes / n
	}
	return maxCellBytes
}

// queryFailure translates the failure of the page query. A filter value
// that is invalid for its type, or an operator meaningless for that type, are
// query errors; the rest is a read failure.
func (x *Explorer) queryFailure(ctx context.Context, c *pgx.Conn, err error, q RowsQuery, cols map[string]Column, base map[string]string) error {
	return withCode(sqlState(err), x.queryMessage(ctx, c, err, q, cols, base))
}

func (x *Explorer) queryMessage(ctx context.Context, c *pgx.Conn, err error, q RowsQuery, cols map[string]Column, base map[string]string) error {
	switch code := sqlState(err); {
	case strings.HasPrefix(code, "22") && ctx.Err() == nil:
		// Look for the faulty value: one conversion at a time, on a
		// connection whose transaction is already over (no open tx).
		for _, f := range q.Filters {
			col := cols[f.Column]
			if f.Value == nil || compareOps[f.Op] == "" {
				continue
			}
			if _, perr := c.Exec(ctx, fmt.Sprintf("SELECT CAST(CAST($1 AS text) AS %s)", base[col.Name]), *f.Value); perr != nil && strings.HasPrefix(sqlState(perr), "22") {
				return badQuery("Invalid value for column %s: it must be of type %s", col.Name, col.Type)
			}
		}
		return badQuery("a filter value is invalid: check the values of your filters")
	case code == "42883" || code == "42804":
		return badQuery("a filter or a sort does not apply to the type of its column: use \"contains\", \"is NULL\", or change the column")
	}
	return readFailure(ctx, err)
}
