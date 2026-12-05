package explorer

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// maxCatalogTables: beyond it, Catalog stops and marks Truncated; Tables
// and Schemas stop at the same limit.
const maxCatalogTables = 2000

// SchemaList: the schemas, at most maxCatalogTables; Truncated says there
// are more.
type SchemaList struct {
	Schemas   []string `json:"schemas"`
	Truncated bool     `json:"truncated"`
}

// TableList: the relations of a schema, at most maxCatalogTables; Truncated
// says there are more.
type TableList struct {
	Tables    []Table `json:"tables"`
	Truncated bool    `json:"truncated"`
}

// Table describes a relation of a schema.
type Table struct {
	Name         string `json:"name"`
	Kind         string `json:"kind"` // table, view, materialized_view, foreign_table, partitioned_table
	RowsEstimate int64  `json:"rowsEstimate"`
	SizeBytes    int64  `json:"sizeBytes"`
}

type Column struct {
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Nullable bool    `json:"nullable"`
	Default  *string `json:"default"` // nil for a generated column: see Expression
	Comment  *string `json:"comment"`
	// Identity: "", "always" or "by_default" (attidentity).
	Identity string `json:"identity"`
	// Generated: "", "stored" or "virtual" (attgenerated, PG 18 for virtual).
	Generated string `json:"generated"`
	// Expression: the expression of a generated column, nil otherwise.
	Expression *string `json:"expression"`
}

type ForeignKey struct {
	Name       string   `json:"name"`
	Columns    []string `json:"columns"`
	RefSchema  string   `json:"refSchema"`
	RefTable   string   `json:"refTable"`
	RefColumns []string `json:"refColumns"`
}

type Index struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
	Unique     bool   `json:"unique"`
	Primary    bool   `json:"primary"`
	SizeBytes  int64  `json:"sizeBytes"`
	Scans      int64  `json:"scans"`
	// BacksConstraint: the index backs a PRIMARY KEY, UNIQUE or EXCLUDE constraint
	// (the constraint's DDL recreates it).
	BacksConstraint bool `json:"backsConstraint"`
}

// Constraint: a constraint of the table, with its exact definition
// (pg_get_constraintdef). Type: primary_key, foreign_key, unique, check, exclude.
type Constraint struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Definition string `json:"definition"`
}

type Check struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
}

type Structure struct {
	Kind        string       `json:"kind"` // table, partitioned_table, view, ...
	Constraints []Constraint `json:"constraints"`
	Columns     []Column     `json:"columns"`
	PrimaryKey  []string     `json:"primaryKey"`
	ForeignKeys []ForeignKey `json:"foreignKeys"`
	Indexes     []Index      `json:"indexes"`
	Checks      []Check      `json:"checks"`
}

// Catalog serves the editor's autocompletion.
type Catalog struct {
	Schemas   []CatalogSchema `json:"schemas"`
	Truncated bool            `json:"truncated"`
}

type CatalogSchema struct {
	Name   string         `json:"name"`
	Tables []CatalogTable `json:"tables"`
}

type CatalogTable struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// RowsEstimate: -1 when Postgres has never estimated it (table never analyzed).
	RowsEstimate int64           `json:"rowsEstimate"`
	Columns      []CatalogColumn `json:"columns"`
}

// CatalogColumn: Default is cut to maxCatalogDefault characters, nil for
// a column without a default or a generated one.
type CatalogColumn struct {
	Name       string  `json:"name"`
	Type       string  `json:"type"`
	Nullable   bool    `json:"nullable"`
	Default    *string `json:"default"`
	PrimaryKey bool    `json:"primaryKey"`
}

// maxCatalogDefault bounds the text of a default in the catalog (the editor's help line).
const maxCatalogDefault = 200

// kindSQL translates pg_class.relkind (alias c) into a type name.
const kindSQL = `CASE c.relkind
	WHEN 'r' THEN 'table' WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized_view'
	WHEN 'f' THEN 'foreign_table' WHEN 'p' THEN 'partitioned_table' END`

const relkinds = `c.relkind IN ('r','v','m','f','p')`

// notExtension excludes relations that belong to an extension
// (pg_stat_statements...): they are not the project's objects.
const notExtension = `NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')`

const userSchemas = `n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'`

// keyCols reads the column names of a constraint, in the order of the
// constraint; the two %s are the column of numbers and that of the table.
const keyCols = `ARRAY(SELECT a.attname::text FROM unnest(%s) WITH ORDINALITY k(n, o)
	JOIN pg_attribute a ON a.attrelid = %s AND a.attnum = k.n ORDER BY k.o)`

func schemaExists(ctx context.Context, c *pgx.Conn, schema string) error {
	var ok bool
	err := c.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace n WHERE n.nspname = $1 AND `+userSchemas+`)`, schema).Scan(&ok)
	if err != nil {
		return fmt.Errorf("reading the catalog: %w", err)
	}
	if !ok {
		return fmt.Errorf("%w: schema %q does not exist, refresh the list", ErrNotFound, schema)
	}
	return nil
}

// Schemas returns the project's schemas: public first, then alphabetical
// order, at most maxCatalogTables.
func (x *Explorer) Schemas(ctx context.Context, project string) (SchemaList, error) {
	out := SchemaList{Schemas: []string{}}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, `SELECT n.nspname::text FROM pg_namespace n WHERE `+userSchemas+`
			ORDER BY (n.nspname <> 'public'), n.nspname LIMIT $1`, maxCatalogTables+1)
		if err != nil {
			return fmt.Errorf("listing schemas: %w", err)
		}
		out.Schemas, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return fmt.Errorf("listing schemas: %w", err)
		}
		if len(out.Schemas) > maxCatalogTables {
			out.Schemas, out.Truncated = out.Schemas[:maxCatalogTables], true
		}
		return nil
	})
	return out, catalogFailure(err)
}

// catalogFailure replaces a Postgres error with a *Failure whose message
// has no Postgres text; the other errors (ErrNotFound, connection) stay.
func catalogFailure(err error) error {
	code := sqlState(err)
	if err == nil || code == "" {
		return err
	}
	var msg string
	switch code {
	case "57014":
		msg = "reading the catalog: the read timed out, try again"
	case "42501":
		msg = "reading the catalog: insufficient rights, check the rights of the project's role"
	default:
		msg = fmt.Sprintf("reading the catalog: SQL error %s, try again; if it persists, check the server logs", code)
	}
	return withCode(code, errors.New(msg))
}

// Tables returns the tables, views and other relations of a schema. The
// partitions of a partitioned table are not listed separately. The list
// stops at maxCatalogTables: the size is only computed for those.
func (x *Explorer) Tables(ctx context.Context, project, schema string) (TableList, error) {
	out := TableList{Tables: []Table{}}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		if err := schemaExists(ctx, c, schema); err != nil {
			return err
		}
		rows, err := c.Query(ctx, `
SELECT c.relname::text, `+kindSQL+`,
       CASE WHEN c.relkind = 'p'
            THEN (SELECT coalesce(sum(greatest(l.reltuples, 0)), 0) FROM pg_partition_tree(c.oid) t
                    JOIN pg_class l ON l.oid = t.relid WHERE t.isleaf)
            ELSE greatest(c.reltuples, 0) END::bigint,
       CASE WHEN c.relkind = 'p'
            THEN (SELECT coalesce(sum(pg_total_relation_size(t.relid)), 0) FROM pg_partition_tree(c.oid) t)
            ELSE pg_total_relation_size(c.oid) END::bigint
  FROM (SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
         WHERE n.nspname = $1 AND `+relkinds+` AND `+notExtension+` AND NOT c.relispartition
         ORDER BY c.relname LIMIT $2) l
  JOIN pg_class c ON c.oid = l.oid
 ORDER BY c.relname`, schema, maxCatalogTables+1)
		if err != nil {
			return fmt.Errorf("listing tables: %w", err)
		}
		out.Tables, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Table, error) {
			var t Table
			err := r.Scan(&t.Name, &t.Kind, &t.RowsEstimate, &t.SizeBytes)
			return t, err
		})
		if err != nil {
			return fmt.Errorf("listing tables: %w", err)
		}
		if len(out.Tables) > maxCatalogTables {
			out.Tables, out.Truncated = out.Tables[:maxCatalogTables], true
		}
		return nil
	})
	return out, catalogFailure(err)
}

// Structure describes a table: columns, keys, indexes and CHECK constraints.
func (x *Explorer) Structure(ctx context.Context, project, schema, table string) (Structure, error) {
	var s Structure
	err := x.with(ctx, project, func(c *pgx.Conn) (err error) {
		s, _, err = structureOf(ctx, c, schema, table)
		return err
	})
	return s, catalogFailure(err)
}

// structureOf reads the structure on an already open connection, and returns the table's OID.
func structureOf(ctx context.Context, c *pgx.Conn, schema, table string) (Structure, uint32, error) {
	var s Structure
	var oid uint32
	err := func() error {
		err := c.QueryRow(ctx, `SELECT c.oid, `+kindSQL+` FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2 AND `+relkinds+` AND `+notExtension+` AND `+userSchemas, schema, table).Scan(&oid, &s.Kind)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: %q.%q does not exist, refresh the list", ErrNotFound, schema, table)
		}
		if err != nil {
			return fmt.Errorf("reading the structure: %w", err)
		}

		rows, err := c.Query(ctx, `
SELECT a.attname::text, format_type(a.atttypid, a.atttypmod), NOT a.attnotnull,
       CASE WHEN a.attgenerated = '' THEN pg_get_expr(d.adbin, d.adrelid) END,
       CASE WHEN a.attgenerated <> '' THEN pg_get_expr(d.adbin, d.adrelid) END,
       col_description(a.attrelid, a.attnum),
       CASE a.attidentity WHEN 'a' THEN 'always' WHEN 'd' THEN 'by_default' ELSE '' END,
       CASE a.attgenerated WHEN 's' THEN 'stored' WHEN 'v' THEN 'virtual' ELSE '' END
  FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
 WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
 ORDER BY a.attnum`, oid)
		if err != nil {
			return fmt.Errorf("reading columns: %w", err)
		}
		if s.Columns == nil {
			s.Columns = []Column{}
		}
		s.Columns, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Column, error) {
			var col Column
			err := r.Scan(&col.Name, &col.Type, &col.Nullable, &col.Default, &col.Expression, &col.Comment, &col.Identity, &col.Generated)
			return col, err
		})
		if err != nil {
			return fmt.Errorf("reading columns: %w", err)
		}

		s.PrimaryKey = []string{}
		err = c.QueryRow(ctx, `SELECT `+fmt.Sprintf(keyCols, "conkey", "conrelid")+`
			FROM pg_constraint WHERE conrelid = $1 AND contype = 'p'`, oid).Scan(&s.PrimaryKey)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("reading the primary key: %w", err)
		}

		rows, err = c.Query(ctx, `
SELECT con.conname::text, `+fmt.Sprintf(keyCols, "con.conkey", "con.conrelid")+`,
       rn.nspname::text, rc.relname::text, `+fmt.Sprintf(keyCols, "con.confkey", "con.confrelid")+`
  FROM pg_constraint con
  JOIN pg_class rc ON rc.oid = con.confrelid JOIN pg_namespace rn ON rn.oid = rc.relnamespace
 WHERE con.conrelid = $1 AND con.contype = 'f' ORDER BY con.conname`, oid)
		if err != nil {
			return fmt.Errorf("reading foreign keys: %w", err)
		}
		s.ForeignKeys, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ForeignKey, error) {
			var fk ForeignKey
			err := r.Scan(&fk.Name, &fk.Columns, &fk.RefSchema, &fk.RefTable, &fk.RefColumns)
			return fk, err
		})
		if err != nil {
			return fmt.Errorf("reading foreign keys: %w", err)
		}
		if s.ForeignKeys == nil {
			s.ForeignKeys = []ForeignKey{}
		}

		rows, err = c.Query(ctx, `
SELECT ic.relname::text, pg_get_indexdef(i.indexrelid), i.indisunique, i.indisprimary,
       pg_relation_size(i.indexrelid), coalesce(st.idx_scan, 0),
       EXISTS (SELECT 1 FROM pg_constraint k WHERE k.conindid = i.indexrelid AND k.conrelid = i.indrelid AND k.contype IN ('p','u','x'))
  FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid
  LEFT JOIN pg_stat_user_indexes st ON st.indexrelid = i.indexrelid
 WHERE i.indrelid = $1 ORDER BY ic.relname`, oid)
		if err != nil {
			return fmt.Errorf("reading indexes: %w", err)
		}
		s.Indexes, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Index, error) {
			var ix Index
			err := r.Scan(&ix.Name, &ix.Definition, &ix.Unique, &ix.Primary, &ix.SizeBytes, &ix.Scans, &ix.BacksConstraint)
			return ix, err
		})
		if err != nil {
			return fmt.Errorf("reading indexes: %w", err)
		}
		if s.Indexes == nil {
			s.Indexes = []Index{}
		}

		rows, err = c.Query(ctx, `SELECT conname::text, pg_get_constraintdef(oid) FROM pg_constraint
			WHERE conrelid = $1 AND contype = 'c' ORDER BY conname`, oid)
		if err != nil {
			return fmt.Errorf("reading CHECK constraints: %w", err)
		}
		s.Checks, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Check, error) {
			var ck Check
			err := r.Scan(&ck.Name, &ck.Definition)
			return ck, err
		})
		if err != nil {
			return fmt.Errorf("reading CHECK constraints: %w", err)
		}
		if s.Checks == nil {
			s.Checks = []Check{}
		}

		rows, err = c.Query(ctx, `SELECT conname::text,
			CASE contype WHEN 'p' THEN 'primary_key' WHEN 'f' THEN 'foreign_key' WHEN 'u' THEN 'unique'
			             WHEN 'c' THEN 'check' ELSE 'exclude' END,
			pg_catalog.pg_get_constraintdef(oid)
			FROM pg_constraint WHERE conrelid = $1 AND contype IN ('p','f','u','c','x')
			ORDER BY array_position(ARRAY['p','f','u','c','x']::"char"[], contype), conname`, oid)
		if err != nil {
			return fmt.Errorf("reading constraints: %w", err)
		}
		s.Constraints, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Constraint, error) {
			var k Constraint
			err := r.Scan(&k.Name, &k.Type, &k.Definition)
			return k, err
		})
		if err != nil {
			return fmt.Errorf("reading constraints: %w", err)
		}
		if s.Constraints == nil {
			s.Constraints = []Constraint{}
		}
		return nil
	}()
	return s, oid, err
}

// catalogColumns assembles the columns read by separate subqueries. A
// concurrent ALTER can give arrays of different lengths: a missing
// detail keeps its cautious value (empty type, NULL allowed, no
// default, not in the primary key) instead of making the read panic.
func catalogColumns(cols, types []string, nullable []bool, defaults []*string, pk []bool) []CatalogColumn {
	out := make([]CatalogColumn, 0, len(cols))
	for i, name := range cols {
		col := CatalogColumn{Name: name, Nullable: true}
		if i < len(types) {
			col.Type = types[i]
		}
		if i < len(nullable) {
			col.Nullable = nullable[i]
		}
		if i < len(defaults) {
			col.Default = defaults[i]
		}
		if i < len(pk) {
			col.PrimaryKey = pk[i]
		}
		out = append(out, col)
	}
	return out
}

// Catalog reads the schemas, their tables and their columns, for
// autocompletion. It stops at 2,000 tables and then marks Truncated.
func (x *Explorer) Catalog(ctx context.Context, project string) (Catalog, error) {
	cat := Catalog{Schemas: []CatalogSchema{}}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, `SELECT n.nspname::text FROM pg_namespace n WHERE `+userSchemas+`
			ORDER BY (n.nspname <> 'public'), n.nspname`)
		if err != nil {
			return fmt.Errorf("reading the catalog: %w", err)
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return fmt.Errorf("reading the catalog: %w", err)
		}
		pos := map[string]int{}
		for i, n := range names {
			pos[n] = i
			cat.Schemas = append(cat.Schemas, CatalogSchema{Name: n, Tables: []CatalogTable{}})
		}

		rows, err = c.Query(ctx, `
SELECT n.nspname::text, c.relname::text, `+kindSQL+`,
       ARRAY(SELECT a.attname::text FROM pg_attribute a
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT format_type(a.atttypid, a.atttypmod) FROM pg_attribute a
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT NOT a.attnotnull FROM pg_attribute a
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT CASE WHEN a.attgenerated = '' THEN left(pg_get_expr(d.adbin, d.adrelid), $2) END
               FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT coalesce(a.attnum = ANY (k.conkey), false) FROM pg_attribute a
               LEFT JOIN pg_constraint k ON k.conrelid = c.oid AND k.contype = 'p'
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       CASE WHEN c.relkind = 'p'
            THEN (SELECT coalesce(sum(l.reltuples) FILTER (WHERE l.reltuples >= 0), -1) FROM pg_partition_tree(c.oid) t
                    JOIN pg_class l ON l.oid = t.relid WHERE t.isleaf)
            ELSE c.reltuples END::bigint
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE `+relkinds+` AND `+notExtension+` AND NOT c.relispartition AND `+userSchemas+`
 ORDER BY (n.nspname <> 'public'), n.nspname, c.relname
 LIMIT $1`, maxCatalogTables+1, maxCatalogDefault)
		if err != nil {
			return fmt.Errorf("reading the catalog: %w", err)
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var schema string
			t := CatalogTable{Columns: []CatalogColumn{}}
			var cols, types []string
			var nullable, pk []bool
			var defaults []*string
			if err := rows.Scan(&schema, &t.Name, &t.Kind, &cols, &types, &nullable, &defaults, &pk, &t.RowsEstimate); err != nil {
				return fmt.Errorf("reading the catalog: %w", err)
			}
			n++
			if n > maxCatalogTables {
				cat.Truncated = true
				break
			}
			t.Columns = catalogColumns(cols, types, nullable, defaults, pk)
			if i, ok := pos[schema]; ok { // otherwise: schema created between the two reads
				cat.Schemas[i].Tables = append(cat.Schemas[i].Tables, t)
			}
		}
		return rows.Err()
	})
	return cat, catalogFailure(err)
}
