package explorer

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSchemas_Order(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE SCHEMA zeta`, `CREATE SCHEMA alpha`)
	got, err := x.Schemas(ctx, "app")
	require.NoError(t, err)
	require.Equal(t, []string{"public", "alpha", "zeta"}, got.Schemas)
	require.False(t, got.Truncated)
}

func TestTables_Kinds(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE t (id int)`,
		`CREATE VIEW v AS SELECT id FROM t`,
		`CREATE MATERIALIZED VIEW mv AS SELECT id FROM t`,
		`CREATE TABLE p (id int) PARTITION BY RANGE (id)`,
	)
	list, err := x.Tables(ctx, "app", "public")
	require.NoError(t, err)
	require.False(t, list.Truncated)
	got := list.Tables
	kinds := map[string]string{}
	for _, tb := range got {
		kinds[tb.Name] = tb.Kind
	}
	// The project's database also contains the pg_stat_statements views.
	for name, kind := range map[string]string{
		"t": "table", "v": "view", "mv": "materialized_view", "p": "partitioned_table",
	} {
		require.Equal(t, kind, kinds[name], name)
	}

	_, err = x.Tables(ctx, "app", "nope")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestStructure_Full(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE parent (a int, b int, PRIMARY KEY (a, b))`,
		`CREATE TABLE child (
			id int GENERATED ALWAYS AS IDENTITY,
			a int NOT NULL,
			b int NOT NULL,
			email text DEFAULT 'x@y',
			qty int CHECK (qty > 0),
			double_qty int GENERATED ALWAYS AS (qty * 2) STORED,
			PRIMARY KEY (a, id),
			CONSTRAINT child_parent_fk FOREIGN KEY (b, a) REFERENCES parent (a, b)
		)`,
		`CREATE UNIQUE INDEX child_email_key ON child (email)`,
		`COMMENT ON COLUMN child.email IS 'address'`,
	)
	s, err := x.Structure(ctx, "app", "public", "child")
	require.NoError(t, err)

	names := []string{}
	for _, c := range s.Columns {
		names = append(names, c.Name)
	}
	require.Equal(t, []string{"id", "a", "b", "email", "qty", "double_qty"}, names)
	require.Equal(t, "always", s.Columns[0].Identity)
	require.Equal(t, "table", s.Kind)
	require.False(t, s.Columns[0].Nullable)
	require.Equal(t, "integer", s.Columns[0].Type)
	require.Equal(t, "stored", s.Columns[5].Generated)
	require.Nil(t, s.Columns[5].Default)
	require.NotNil(t, s.Columns[5].Expression)
	require.Contains(t, *s.Columns[5].Expression, "qty * 2")
	require.Nil(t, s.Columns[3].Expression)
	require.Equal(t, "", s.Columns[4].Generated)
	require.True(t, s.Columns[4].Nullable)
	require.NotNil(t, s.Columns[3].Default)
	require.Contains(t, *s.Columns[3].Default, "x@y")
	require.NotNil(t, s.Columns[3].Comment)
	require.Equal(t, "address", *s.Columns[3].Comment)
	require.Nil(t, s.Columns[1].Comment)

	require.Equal(t, []string{"a", "id"}, s.PrimaryKey)
	require.Len(t, s.ForeignKeys, 1)
	fk := s.ForeignKeys[0]
	require.Equal(t, "child_parent_fk", fk.Name)
	require.Equal(t, []string{"b", "a"}, fk.Columns)
	require.Equal(t, "public", fk.RefSchema)
	require.Equal(t, "parent", fk.RefTable)
	require.Equal(t, []string{"a", "b"}, fk.RefColumns)

	require.Len(t, s.Checks, 1)
	require.Contains(t, s.Checks[0].Definition, "qty > 0")

	idx := map[string]Index{}
	for _, i := range s.Indexes {
		idx[i.Name] = i
	}
	require.Len(t, idx, 2)
	require.True(t, idx["child_pkey"].Primary)
	require.True(t, idx["child_pkey"].Unique)
	require.True(t, idx["child_email_key"].Unique)
	require.False(t, idx["child_email_key"].Primary)
	require.Contains(t, idx["child_email_key"].Definition, "CREATE UNIQUE INDEX")
}

func TestStructure_UnknownTable(t *testing.T) {
	_, x, ctx := setup(t)
	_, err := x.Structure(ctx, "app", "public", "nope")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = x.Structure(ctx, "app", "nope", "t")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestCatalog_Truncated(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `DO $$ BEGIN FOR i IN 1..2001 LOOP
		EXECUTE format('CREATE TABLE %I (id int, label text)', 't' || i);
	END LOOP; END $$`)
	cat, err := x.Catalog(ctx, "app")
	require.NoError(t, err)
	require.True(t, cat.Truncated)
	n := 0
	for _, s := range cat.Schemas {
		n += len(s.Tables)
	}
	require.Equal(t, 2000, n, fmt.Sprint(len(cat.Schemas)))
	require.Equal(t, "public", cat.Schemas[0].Name)
	// The names t1, t10, t100... sort before t2: t1 is in the first 2,000.
	for _, tb := range cat.Schemas[0].Tables {
		if tb.Name == "t1" {
			require.Equal(t, []CatalogColumn{{Name: "id", Type: "integer", Nullable: true}, {Name: "label", Type: "text", Nullable: true}}, tb.Columns)
			require.EqualValues(t, -1, tb.RowsEstimate)
			return
		}
	}
	t.Fatal("table t1 is missing from the catalog")
}

// Tables and Schemas stop at 2,000, like Catalog, and say so.
func TestTablesAndSchemas_Truncated(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `DO $$ BEGIN FOR i IN 1..2001 LOOP
		EXECUTE format('CREATE TABLE %I (id int)', 't' || i);
		EXECUTE format('CREATE SCHEMA %I', 's' || i);
	END LOOP; END $$`)
	tables, err := x.Tables(ctx, "app", "public")
	require.NoError(t, err)
	require.True(t, tables.Truncated)
	require.Len(t, tables.Tables, 2000)
	require.Equal(t, "t1", tables.Tables[0].Name)

	schemas, err := x.Schemas(ctx, "app")
	require.NoError(t, err)
	require.True(t, schemas.Truncated)
	require.Len(t, schemas.Schemas, 2000)
	require.Equal(t, "public", schemas.Schemas[0])
}

func TestCatalog_Small(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE a (id int)`, `CREATE SCHEMA empty`)
	cat, err := x.Catalog(ctx, "app")
	require.NoError(t, err)
	require.False(t, cat.Truncated)
	require.Len(t, cat.Schemas, 2)
	require.Equal(t, "public", cat.Schemas[0].Name)
	require.Equal(t, "empty", cat.Schemas[1].Name)
	require.Empty(t, cat.Schemas[1].Tables)
	var found bool
	for _, tb := range cat.Schemas[0].Tables {
		found = found || (tb.Name == "a" && tb.Kind == "table" && len(tb.Columns) == 1)
	}
	require.True(t, found)
}

func TestExtensionRelationsHidden(t *testing.T) {
	_, x, ctx := setup(t)
	tables, err := x.Tables(ctx, "app", "public")
	require.NoError(t, err)
	for _, tb := range tables.Tables {
		require.False(t, strings.HasPrefix(tb.Name, "pg_stat_statements"), tb.Name)
	}
	cat, err := x.Catalog(ctx, "app")
	require.NoError(t, err)
	for _, tb := range cat.Schemas[0].Tables {
		require.False(t, strings.HasPrefix(tb.Name, "pg_stat_statements"), tb.Name)
	}
	_, err = x.Structure(ctx, "app", "public", "pg_stat_statements")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestEmptySlicesAreNotNull(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE bare ()`, `CREATE SCHEMA empty`)
	s, err := x.Structure(ctx, "app", "public", "bare")
	require.NoError(t, err)
	b, err := json.Marshal(s)
	require.NoError(t, err)
	require.NotContains(t, string(b), "null")

	tables, err := x.Tables(ctx, "app", "empty")
	require.NoError(t, err)
	b, err = json.Marshal(tables)
	require.NoError(t, err)
	require.Equal(t, `{"tables":[],"truncated":false}`, string(b))

	cat, err := x.Catalog(ctx, "app")
	require.NoError(t, err)
	b, err = json.Marshal(cat)
	require.NoError(t, err)
	require.NotContains(t, string(b), "null")
	require.Contains(t, string(b), `"name":"empty","tables":[]`)
}

func TestTables_SizeAndRowsEstimate(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE plain (id int)`,
		`CREATE TABLE part (id int) PARTITION BY RANGE (id)`,
		`CREATE TABLE part_1 PARTITION OF part FOR VALUES FROM (0) TO (100)`,
		`CREATE TABLE part_2 PARTITION OF part FOR VALUES FROM (100) TO (200)`,
		`INSERT INTO plain SELECT generate_series(1, 7)`,
		`INSERT INTO part SELECT generate_series(0, 9) * 20`,
		`ANALYZE plain`, `ANALYZE part`,
	)
	tables, err := x.Tables(ctx, "app", "public")
	require.NoError(t, err)
	got := map[string]Table{}
	for _, tb := range tables.Tables {
		got[tb.Name] = tb
	}
	require.EqualValues(t, 7, got["plain"].RowsEstimate)
	require.Positive(t, got["plain"].SizeBytes)
	require.EqualValues(t, 10, got["part"].RowsEstimate)
	require.Positive(t, got["part"].SizeBytes)
	require.NotContains(t, got, "part_1") // partitions are not listed separately
}

func TestStructure_ConstraintDefinitions(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE parent (id int PRIMARY KEY)`,
		`CREATE TABLE child (
			id int GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
			p int,
			email text,
			CONSTRAINT child_email_key UNIQUE (email),
			CONSTRAINT child_p_fk FOREIGN KEY (p) REFERENCES parent (id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
			CONSTRAINT child_p_pos CHECK (p > 0)
		)`,
		`CREATE INDEX child_p_idx ON child (p)`,
	)
	s, err := x.Structure(ctx, "app", "public", "child")
	require.NoError(t, err)
	require.Equal(t, "by_default", s.Columns[0].Identity)
	defs := map[string]Constraint{}
	for _, k := range s.Constraints {
		defs[k.Name] = k
	}
	require.Len(t, defs, 4)
	require.Equal(t, "primary_key", defs["child_pkey"].Type)
	require.Equal(t, "PRIMARY KEY (id)", defs["child_pkey"].Definition)
	require.Equal(t, "unique", defs["child_email_key"].Type)
	require.Equal(t, "UNIQUE (email)", defs["child_email_key"].Definition)
	require.Equal(t, "foreign_key", defs["child_p_fk"].Type)
	require.Equal(t, "FOREIGN KEY (p) REFERENCES public.parent(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED", defs["child_p_fk"].Definition)
	require.Equal(t, "check", defs["child_p_pos"].Type)

	backs := map[string]bool{}
	for _, i := range s.Indexes {
		backs[i.Name] = i.BacksConstraint
	}
	require.Equal(t, map[string]bool{"child_pkey": true, "child_email_key": true, "child_p_idx": false}, backs)
}

func TestStructure_VirtualGeneratedColumn(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE t (a int, v int GENERATED ALWAYS AS (a * 2) VIRTUAL, s int GENERATED ALWAYS AS (a * 3) STORED)`)
	s, err := x.Structure(ctx, "app", "public", "t")
	require.NoError(t, err)
	require.Equal(t, "virtual", s.Columns[1].Generated)
	require.Contains(t, *s.Columns[1].Expression, "a * 2")
	require.Equal(t, "stored", s.Columns[2].Generated)
}

func TestStructure_KindOfView(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE TABLE t (a int)`, `CREATE VIEW v AS SELECT a FROM t`)
	s, err := x.Structure(ctx, "app", "public", "v")
	require.NoError(t, err)
	require.Equal(t, "view", s.Kind)
}

// The catalog also gives, for the editor, the estimated rows and the column details.
func TestCatalog_ColumnDetails(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE orders (id bigint PRIMARY KEY, total numeric NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), note text,
			long text DEFAULT '`+strings.Repeat("x", 300)+`', double numeric GENERATED ALWAYS AS (total * 2) STORED)`,
		`INSERT INTO orders (id, total) VALUES (1, 1), (2, 2), (3, 3)`,
		`ANALYZE orders`,
		`CREATE TABLE never (a int, b int, PRIMARY KEY (b, a))`,
	)
	cat, err := x.Catalog(ctx, "app")
	require.NoError(t, err)
	got := map[string]CatalogTable{}
	for _, tb := range cat.Schemas[0].Tables {
		got[tb.Name] = tb
	}
	c := got["orders"]
	require.EqualValues(t, 3, c.RowsEstimate)
	require.EqualValues(t, -1, got["never"].RowsEstimate)

	cols := map[string]CatalogColumn{}
	for _, col := range c.Columns {
		cols[col.Name] = col
	}
	require.True(t, cols["id"].PrimaryKey)
	require.False(t, cols["id"].Nullable)
	require.Equal(t, "bigint", cols["id"].Type)
	require.False(t, cols["total"].PrimaryKey)
	require.False(t, cols["total"].Nullable)
	require.NotNil(t, cols["created_at"].Default)
	require.Equal(t, "now()", *cols["created_at"].Default)
	require.True(t, cols["note"].Nullable)
	require.Nil(t, cols["note"].Default)
	require.NotNil(t, cols["long"].Default)
	require.Len(t, []rune(*cols["long"].Default), 200)
	// A generated column has no default.
	require.Nil(t, cols["double"].Default)

	j := got["never"].Columns
	require.True(t, j[0].PrimaryKey)
	require.True(t, j[1].PrimaryKey)
}

func TestCatalog_RowsEstimateOfViewsAndPartitions(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e,
		`CREATE TABLE measures (id int, month int) PARTITION BY LIST (month)`,
		`CREATE TABLE measures_1 PARTITION OF measures FOR VALUES IN (1)`,
		`CREATE TABLE measures_2 PARTITION OF measures FOR VALUES IN (2)`,
		`INSERT INTO measures VALUES (1, 1), (2, 1), (3, 2), (4, 2), (5, 2)`,
		`ANALYZE measures_1`,
		`ANALYZE measures_2`,
		`CREATE TABLE blank (id int, month int) PARTITION BY LIST (month)`,
		`CREATE TABLE blank_1 PARTITION OF blank FOR VALUES IN (1)`,
		`CREATE TABLE alone (id int, month int) PARTITION BY LIST (month)`,
		`CREATE VIEW recent_rows AS SELECT * FROM measures`,
	)
	cat, err := x.Catalog(ctx, "app")
	require.NoError(t, err)
	got := map[string]CatalogTable{}
	for _, tb := range cat.Schemas[0].Tables {
		got[tb.Name] = tb
	}
	// A partitioned table: the sum of its analyzed partitions; the partitions are not listed.
	require.EqualValues(t, 5, got["measures"].RowsEstimate)
	require.NotContains(t, got, "measures_1")
	// Never analyzed, or without a partition: unknown.
	require.EqualValues(t, -1, got["blank"].RowsEstimate)
	require.EqualValues(t, -1, got["alone"].RowsEstimate)
	// A view has no row count.
	require.Equal(t, "view", got["recent_rows"].Kind)
	require.EqualValues(t, -1, got["recent_rows"].RowsEstimate)
}

func TestCatalogColumns_LengthsDiffer(t *testing.T) {
	d := "0"
	// A column added between two subqueries (concurrent ALTER): no panic,
	// the columns without detail keep cautious values.
	got := catalogColumns([]string{"a", "b"}, []string{"int4"}, []bool{false}, []*string{&d}, nil)
	require.Equal(t, []CatalogColumn{
		{Name: "a", Type: "int4", Nullable: false, Default: &d},
		{Name: "b", Type: "", Nullable: true},
	}, got)
	require.Equal(t, []CatalogColumn{}, catalogColumns(nil, nil, nil, nil, nil))
}
