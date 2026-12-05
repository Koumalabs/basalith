package explorer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	// ErrNoPrimaryKey: without a primary key, a row cannot be identified and the
	// table stays read-only.
	ErrNoPrimaryKey = errors.New("this table has no primary key: add one to edit its rows")
	// ErrRowGone: the targeted row was deleted, or its key changed.
	ErrRowGone = errors.New("This row no longer exists: refresh the grid.")
	// ErrReadOnlyColumn: generated column or GENERATED ALWAYS identity.
	ErrReadOnlyColumn = errors.New("column cannot be edited")
	// ErrNotUnique: the key targets more rows than expected (inherited table
	// whose key is not unique across the hierarchy); nothing is written.
	ErrNotUnique = errors.New("the key does not identify a single row")
)

// maxDeleteKeys bounds the number of rows of a deletion.
const maxDeleteKeys = 500

// Value is the value of a cell to write. Text nil without Default gives
// NULL; Default gives DEFAULT; the empty string stays an empty string.
type Value struct {
	Text    *string
	Default bool
}

// rowsGone: ErrRowGone with a message specific to the operation.
type rowsGone struct{ msg string }

func (e rowsGone) Error() string        { return e.msg }
func (e rowsGone) Is(target error) bool { return target == ErrRowGone }

// writeTarget: the table resolved in the catalog, ready to be written.
type writeTarget struct {
	st       Structure
	byName   map[string]Column
	editable map[string]bool
	// base: the type of each column without modifier, see baseTypes.
	base map[string]string
	from string
}

// loadTarget resolves the table, refuses one without a primary key and pins
// search_path like Rows: pg_catalog, the type schemas, pg_temp.
func loadTarget(ctx context.Context, c *pgx.Conn, schema, table string) (writeTarget, error) {
	st, oid, err := structureOf(ctx, c, schema, table)
	if err != nil {
		return writeTarget{}, err
	}
	if len(st.PrimaryKey) == 0 {
		return writeTarget{}, ErrNoPrimaryKey
	}
	var always, typeSchemas []string
	err = c.QueryRow(ctx, `
SELECT ARRAY(SELECT a.attname::text FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attidentity = 'a'),
       ARRAY(SELECT DISTINCT n.nspname::text FROM pg_attribute a
               JOIN pg_type t ON t.oid = a.atttypid JOIN pg_namespace n ON n.oid = t.typnamespace
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
                AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast'))
  FROM pg_class c WHERE c.oid = $1`, oid).Scan(&always, &typeSchemas)
	if err != nil {
		return writeTarget{}, fmt.Errorf("reading the table: %w", err)
	}
	base, err := baseTypes(ctx, c, oid)
	if err != nil {
		return writeTarget{}, err
	}
	path := []string{"pg_catalog"}
	for _, s := range typeSchemas {
		path = append(path, pgx.Identifier{s}.Sanitize())
	}
	path = append(path, "pg_temp")
	if _, err := c.Exec(ctx, `SELECT set_config('search_path', $1, false)`, strings.Join(path, ", ")); err != nil {
		return writeTarget{}, fmt.Errorf("preparing the write: %w", err)
	}
	t := writeTarget{st: st, byName: map[string]Column{}, editable: map[string]bool{}, base: base,
		from: pgx.Identifier{schema, table}.Sanitize()}
	for _, col := range st.Columns {
		t.byName[col.Name] = col
		t.editable[col.Name] = col.Generated == ""
	}
	for _, n := range always {
		t.editable[n] = false
	}
	return t, nil
}

// baseTypes gives, per column, the bare type: without modifier, and without
// domain. An explicit CAST to varchar(3), numeric(5,2) or a domain over
// char(3) silently truncates or rounds (the CAST applies the domain's
// modifier); to the bare type, it is the assignment to the column (or the
// comparison, for a filter) that stays exact, refuses a value that is too long
// (22001) and applies the domain's CHECKs. A domain is resolved through
// typbasetype, recursively, and an array through its element.
// The bare name of two types changes their meaning: "character" means char(1) and
// "bit" means bit(1). They go through bpchar and varbit, without a length
// limit. The other bare names (varchar, numeric, time, timestamp, interval...)
// impose no limit. Postgres rounds on assignment (numeric(5,2),
// timestamp(0)): the returned row shows the stored value.
func baseTypes(ctx context.Context, c *pgx.Conn, oid uint32) (map[string]string, error) {
	rows, err := c.Query(ctx, `
WITH RECURSIVE r(attname, oid, arr, depth) AS (
	SELECT a.attname::text, a.atttypid, false, 0
	  FROM pg_attribute a WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
	UNION ALL
	SELECT r.attname, CASE WHEN t.typtype = 'd' THEN t.typbasetype ELSE t.typelem END,
	       r.arr OR t.typtype <> 'd', r.depth + 1
	  FROM r JOIN pg_type t ON t.oid = r.oid
	 WHERE t.typtype = 'd'
	    OR (t.typelem <> 0 AND (SELECT e.typarray FROM pg_type e WHERE e.oid = t.typelem) = t.oid)
)
SELECT DISTINCT ON (attname) attname,
	CASE oid WHEN 'pg_catalog.bpchar'::regtype THEN 'pg_catalog.bpchar'
	         WHEN 'pg_catalog.bit'::regtype THEN 'pg_catalog.varbit'
	         ELSE format_type(oid, NULL) END || CASE WHEN arr THEN '[]' ELSE '' END
  FROM r ORDER BY attname, depth DESC`, oid)
	if err != nil {
		return nil, fmt.Errorf("reading the table: %w", err)
	}
	defer rows.Close()
	base := map[string]string{}
	for rows.Next() {
		var n, ty string
		if err := rows.Scan(&n, &ty); err != nil {
			return nil, fmt.Errorf("reading the table: %w", err)
		}
		base[n] = ty
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading the table: %w", err)
	}
	return base, nil
}

// cast writes the conversion of a text parameter to the column's type;
// the type name comes from format_type, never from the client.
func cast(n int, typ string) string {
	return fmt.Sprintf("CAST(CAST($%d AS text) AS %s)", n, typ)
}

// valueSQL translates a Value, and adds its parameter if needed.
func (t writeTarget) valueSQL(v Value, name string, args *[]any) string {
	switch {
	case v.Default:
		return "DEFAULT"
	case v.Text == nil:
		return "NULL"
	}
	*args = append(*args, *v.Text)
	return cast(len(*args), t.base[name])
}

// checkValues validates the columns of a submission, in alphabetical order so
// that the messages are stable.
func (t writeTarget) checkValues(values map[string]Value) ([]string, error) {
	names := make([]string, 0, len(values))
	for n := range values {
		col, ok := t.byName[n]
		if !ok {
			return nil, badQuery("column %q does not exist in this table", n)
		}
		if !t.editable[col.Name] {
			return nil, fmt.Errorf("%w: column %q is computed by Postgres, remove it from your input", ErrReadOnlyColumn, n)
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return names, nil
}

// returning reads the row, in column order, each cell bounded
// as in a Rows page (see cutRow): a huge value does not get through.
func (t writeTarget) returning() string {
	lim := cellLimit(len(t.st.Columns))
	out := make([]string, len(t.st.Columns))
	for i, col := range t.st.Columns {
		out[i] = selectCell(col.Name, lim)
	}
	return " RETURNING " + strings.Join(out, ", ")
}

// cutReturned cuts the row read by returning; the matrix always has one
// entry per column.
func (t writeTarget) cutReturned(row []*string) []bool {
	cut, _ := cutRow(row, cellLimit(len(t.st.Columns)))
	if cut == nil {
		cut = make([]bool, len(row))
	}
	return cut
}

// keyWhere writes the primary key condition; key must name all the
// columns of the key, and nothing else.
func (t writeTarget) keyWhere(key map[string]string, args *[]any) (string, error) {
	for n := range key {
		if !slices.Contains(t.st.PrimaryKey, n) {
			return "", badQuery("the key contains %q, which is not a column of the primary key (%s)", n, strings.Join(t.st.PrimaryKey, ", "))
		}
	}
	conds := make([]string, len(t.st.PrimaryKey))
	for i, k := range t.st.PrimaryKey {
		v, ok := key[k]
		if !ok {
			return "", badQuery("the key must name the whole primary key (%s): %q is missing", strings.Join(t.st.PrimaryKey, ", "), k)
		}
		*args = append(*args, v)
		conds[i] = pgx.Identifier{k}.Sanitize() + " = " + cast(len(*args), t.base[k])
	}
	return strings.Join(conds, " AND "), nil
}

// run executes fn in a transaction: committed if fn succeeds, otherwise rolled back.
// On a Postgres failure, the faulty values are looked up after the
// rollback, on the released connection, to name the column.
func (x *Explorer) run(ctx context.Context, project, schema, table, verb string, probe map[string]Value,
	fn func(tx pgx.Tx, t writeTarget) error) error {
	return x.with(ctx, project, func(c *pgx.Conn) error {
		t, err := loadTarget(ctx, c, schema, table)
		if err != nil {
			return err
		}
		tx, err := c.Begin(ctx)
		if err != nil {
			return writeFailure(ctx, c, err, verb, t, nil)
		}
		committed := false
		defer func() {
			if !committed {
				rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
				defer cancel()
				_ = tx.Rollback(rctx)
			}
		}()
		if err := fn(tx, t); err != nil {
			if errors.Is(err, ErrBadQuery) || errors.Is(err, ErrRowGone) || errors.Is(err, ErrReadOnlyColumn) || errors.Is(err, ErrNotUnique) {
				return err
			}
			// Rollback first: the search for the faulty value
			// needs a connection without an aborted transaction.
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
			_ = tx.Rollback(rctx)
			cancel()
			committed = true
			return writeFailure(ctx, c, err, verb, t, probe)
		}
		if err := tx.Commit(ctx); err != nil {
			committed = true
			return writeFailure(ctx, c, err, verb, t, probe)
		}
		committed = true
		return nil
	})
}

// writeFailure describes a write failure without copying Postgres's
// message, which quotes the value ("Key (email)=(a@b.c) already exists").
// Only the column and constraint names, which come from the catalog,
// are kept.
func writeFailure(ctx context.Context, c *pgx.Conn, err error, verb string, t writeTarget, probe map[string]Value) error {
	return withCode(sqlState(err), writeMessage(ctx, c, err, verb, t, probe))
}

func writeMessage(ctx context.Context, c *pgx.Conn, err error, verb string, t writeTarget, probe map[string]Value) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", verb, ctx.Err())
	}
	code := sqlState(err)
	constraint, column := "", ""
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		constraint, column = pg.ConstraintName, pg.ColumnName
		if _, ok := t.byName[column]; !ok {
			column = ""
		}
	}
	switch {
	case code == "":
		return fmt.Errorf("%s: unexpected error, try again; if it persists, check the server logs", verb)
	case strings.HasPrefix(code, "22"):
		if column == "" {
			column = invalidColumn(ctx, c, t, probe, code == "22001")
		}
		if column != "" {
			return badQuery("invalid value for column %q, of type %s: fix the value you entered", column, t.byName[column].Type)
		}
		return badQuery("an entered value is invalid for the type of its column: fix it")
	case code == "23502":
		if column != "" {
			return badQuery("column %q cannot be NULL: enter a value or use its default value", column)
		}
		return badQuery("a column cannot be NULL: enter a value or use its default value")
	case code == "23505":
		return badQuery("the uniqueness constraint %q refuses this value, already present in another row: enter a different value", constraint)
	case code == "23503":
		return badQuery("the foreign key %q refuses the operation: the value does not exist in the referenced table, or linked rows depend on it; fix the value or delete the linked rows first", constraint)
	case code == "23514":
		return badQuery("the constraint %q refuses this value: enter a value that satisfies it", constraint)
	case strings.HasPrefix(code, "23"):
		return badQuery("the constraint %q refuses this write: fix the values you entered", constraint)
	case code == "42501":
		return fmt.Errorf("%s: insufficient rights on this table, check the rights of the project's role", verb)
	case code == "57014":
		return fmt.Errorf("%s: the operation timed out, try again", verb)
	case code == "55P03":
		return fmt.Errorf("%s: the table is locked by another operation, try again in a moment", verb)
	default:
		return fmt.Errorf("%s: SQL error %s, try again; if it persists, check the server logs", verb, code)
	}
}

// invalidColumn looks for, one conversion at a time, the column whose value
// is rejected by its type. The connection no longer has an open transaction.
//
// An explicit CAST to varchar(3) truncates instead of failing (22001, value
// too long, which only assignment refuses): for this code, the faulty
// column is the one whose value changes when going through its exact type.
func invalidColumn(ctx context.Context, c *pgx.Conn, t writeTarget, probe map[string]Value, tooLong bool) string {
	names := make([]string, 0, len(probe))
	for n := range probe {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		v := probe[n]
		col, ok := t.byName[n]
		if v.Default || v.Text == nil || !ok {
			continue
		}
		var truncated bool
		err := c.QueryRow(ctx, fmt.Sprintf("SELECT CAST(CAST($1 AS text) AS %s)::text IS DISTINCT FROM CAST(CAST($1 AS text) AS %s)::text",
			t.base[n], col.Type), *v.Text).Scan(&truncated)
		if err != nil && strings.HasPrefix(sqlState(err), "22") || err == nil && tooLong && truncated {
			return n
		}
	}
	return ""
}

// Insert adds a row and returns it, in column order.
func (x *Explorer) Insert(ctx context.Context, project, schema, table string, values map[string]Value) ([]*string, []bool, error) {
	var row []*string
	var cut []bool
	err := x.run(ctx, project, schema, table, "inserting the row", values, func(tx pgx.Tx, t writeTarget) error {
		names, err := t.checkValues(values)
		if err != nil {
			return err
		}
		var args []any
		sql := "INSERT INTO " + t.from
		if len(names) == 0 {
			sql += " DEFAULT VALUES"
		} else {
			cols, vals := make([]string, len(names)), make([]string, len(names))
			for i, n := range names {
				cols[i] = pgx.Identifier{n}.Sanitize()
				vals[i] = t.valueSQL(values[n], n, &args)
			}
			sql += " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(vals, ", ") + ")"
		}
		all, err := queryRows(ctx, tx, sql+t.returning(), args, len(t.st.Columns))
		if err != nil {
			return err
		}
		if len(all) != 1 {
			return errors.New("inserting the row: no row returned")
		}
		row, cut = all[0], t.cutReturned(all[0])
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return row, cut, nil
}

// Update changes the row with primary key key and returns it. It must
// exist: otherwise ErrRowGone, and nothing is written.
func (x *Explorer) Update(ctx context.Context, project, schema, table string, key map[string]string, set map[string]Value) ([]*string, []bool, error) {
	var row []*string
	var cut []bool
	err := x.run(ctx, project, schema, table, "updating the row", set, func(tx pgx.Tx, t writeTarget) error {
		names, err := t.checkValues(set)
		if err != nil {
			return err
		}
		if len(names) == 0 {
			return badQuery("no column to update")
		}
		var args []any
		assigns := make([]string, len(names))
		for i, n := range names {
			assigns[i] = pgx.Identifier{n}.Sanitize() + " = " + t.valueSQL(set[n], n, &args)
		}
		where, err := t.keyWhere(key, &args)
		if err != nil {
			return err
		}
		all, err := queryRows(ctx, tx, "UPDATE "+t.from+" SET "+strings.Join(assigns, ", ")+" WHERE "+where+t.returning(), args, len(t.st.Columns))
		if err != nil {
			return err
		}
		switch len(all) {
		case 0:
			return rowsGone{ErrRowGone.Error()}
		case 1:
			row, cut = all[0], t.cutReturned(all[0])
			return nil
		}
		return fmt.Errorf("%w: %d rows have this key (inherited table?), nothing was changed; make the key unique across the whole hierarchy", ErrNotUnique, len(all))
	})
	if err != nil {
		return nil, nil, err
	}
	return row, cut, nil
}

// Delete deletes the rows with keys keys, all or nothing: if one is
// missing, ErrRowGone and nothing is deleted.
func (x *Explorer) Delete(ctx context.Context, project, schema, table string, keys []map[string]string) (int64, error) {
	if len(keys) == 0 {
		return 0, badQuery("no row to delete")
	}
	if len(keys) > maxDeleteKeys {
		return 0, badQuery("you cannot delete more than %d rows at once: select fewer", maxDeleteKeys)
	}
	var n int64
	err := x.run(ctx, project, schema, table, "deleting rows", nil, func(tx pgx.Tx, t writeTarget) error {
		// One text column per key column; duplicates count as one.
		pk := t.st.PrimaryKey
		cols := make([][]string, len(pk))
		seen := map[string]bool{}
		unique := 0
		for _, key := range keys {
			var scratch []any
			if _, err := t.keyWhere(key, &scratch); err != nil {
				return err
			}
			id := fmt.Sprintf("%q", scratch)
			if seen[id] {
				continue
			}
			seen[id] = true
			unique++
			for i, v := range scratch {
				cols[i] = append(cols[i], v.(string))
			}
		}
		args := make([]any, len(pk))
		pkSQL, sel, un, as := make([]string, len(pk)), make([]string, len(pk)), make([]string, len(pk)), make([]string, len(pk))
		for i, k := range pk {
			args[i] = cols[i]
			pkSQL[i] = pgx.Identifier{k}.Sanitize()
			as[i] = fmt.Sprintf("k%d", i)
			sel[i] = fmt.Sprintf("CAST(u.k%d AS %s)", i, t.base[k])
			un[i] = fmt.Sprintf("CAST($%d AS text[])", i+1)
		}
		tag, err := tx.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE (%s) IN (SELECT %s FROM unnest(%s) AS u(%s))",
			t.from, strings.Join(pkSQL, ", "), strings.Join(sel, ", "), strings.Join(un, ", "), strings.Join(as, ", ")), args...)
		if err != nil {
			return err
		}
		switch got := tag.RowsAffected(); {
		case got < int64(unique):
			return rowsGone{"Some rows no longer exist: refresh the grid, nothing was deleted."}
		case got > int64(unique):
			return fmt.Errorf("%w: the deletion targeted %d rows but would have touched %d (inherited table?), nothing was deleted; make the key unique across the whole hierarchy", ErrNotUnique, unique, got)
		}
		n = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// queryRows runs a RETURNING query and reads all its rows.
func queryRows(ctx context.Context, tx pgx.Tx, sql string, args []any, ncols int) ([][]*string, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]*string
	for rows.Next() {
		cells := make([]*string, ncols)
		dest := make([]any, ncols)
		for i := range cells {
			dest[i] = &cells[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, cells)
	}
	return out, rows.Err()
}
