package explorer

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Reads for the Structure section: the whole database at once, over the
// project's schemas, without the extensions' objects. Each list stops at
// maxStructureItems and says so (Truncated).

// maxStructureItems bounds each list of the Structure section.
const maxStructureItems = 2000

// Relations: the tables (ordinary and partitioned, without the partitions)
// and the foreign keys between them, for the schema map.
type Relations struct {
	Tables      []RelTable      `json:"tables"`
	ForeignKeys []RelForeignKey `json:"foreignKeys"`
	Truncated   bool            `json:"truncated"`
}

type RelTable struct {
	Schema       string `json:"schema"`
	Name         string `json:"name"`
	RowsEstimate int64  `json:"rowsEstimate"`
	// SizeBytes: nil when another connection locks the table
	// (ALTER TABLE, VACUUM FULL): unknown size rather than a blocked page.
	SizeBytes *int64      `json:"sizeBytes"`
	Columns   []RelColumn `json:"columns"`
}

type RelColumn struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Nullable   bool   `json:"nullable"`
	PrimaryKey bool   `json:"primaryKey"`
	// Enum: the column is of an enumerated type.
	Enum bool `json:"enum"`
}

// RelForeignKey: a foreign key. Indexed says that a non-partial index of
// the source table starts with its columns (in any order):
// without it, each deletion in the target table scans the source.
type RelForeignKey struct {
	Name       string   `json:"name"`
	Schema     string   `json:"schema"`
	Table      string   `json:"table"`
	Columns    []string `json:"columns"`
	RefSchema  string   `json:"refSchema"`
	RefTable   string   `json:"refTable"`
	RefColumns []string `json:"refColumns"`
	Indexed    bool     `json:"indexed"`
	// Partitioned: the source table is partitioned (no CONCURRENTLY index).
	Partitioned bool `json:"partitioned"`
}

// userObject: relation (alias c, schema n) of the project, outside extensions.
const userObject = userSchemas + ` AND ` + notExtension

// leadingKey: the first n columns of index i, n being the number of
// columns of constraint con.
const leadingKey = `(string_to_array(i.indkey::text, ' ')::int2[])[1:cardinality(con.conkey)]`

// partTree: the relation root and everything that descends from it (partitions, child
// indexes), through pg_inherits, without classic inheritance. pg_partition_tree would take a lock on
// each partition and wait behind an ALTER TABLE.
func partTree(root string) string {
	return `(WITH RECURSIVE tr(relid) AS (SELECT ` + root + ` UNION ALL
	  SELECT h.inhrelid FROM pg_inherits h JOIN tr ON h.inhparent = tr.relid
	    JOIN pg_class k ON k.oid = h.inhrelid AND k.relispartition) SELECT relid FROM tr)`
}

// knownSize: fn(rel), or NULL when a connection holds or waits for an
// exclusive lock on rel or on its table (for an index): the measurement would wait.
func knownSize(fn, rel string) string {
	return `CASE WHEN ` + lockedRel(rel) + ` THEN NULL ELSE ` + fn + `(` + rel + `) END`
}

// lockedRel: a connection holds or waits for an exclusive lock on rel, or
// on the table of rel when it is an index. pg_relation_size and
// pg_get_indexdef would wait for this lock.
func lockedRel(rel string) string {
	return `EXISTS (SELECT 1 FROM pg_locks l
	  WHERE l.locktype = 'relation' AND l.mode = 'AccessExclusiveLock'
	    AND l.database = (SELECT d.oid FROM pg_database d WHERE d.datname = current_database())
	    AND (l.relation = ` + rel + ` OR l.relation = (SELECT x.indrelid FROM pg_index x WHERE x.indexrelid = ` + rel + `)))`
}

// treeSize: the size of root and its descendants, NULL if one is missing.
func treeSize(fn, root string) string {
	return `(SELECT CASE WHEN bool_or(z.s IS NULL) THEN NULL ELSE coalesce(sum(z.s), 0) END::bigint
	  FROM (SELECT ` + knownSize(fn, "t.relid") + ` AS s FROM ` + partTree(root) + ` t) z)`
}

// structureLockTimeout: safety net if a lock arrives between the check of
// pg_locks and the measurement; the read then fails fast instead of waiting.
const structureLockTimeout = "SET lock_timeout = '1s'"

// fkSelect reads the foreign keys (alias con, source table c, schema n).
var fkSelect = `
SELECT con.conname::text, n.nspname::text, c.relname::text, ` + fmt.Sprintf(keyCols, "con.conkey", "con.conrelid") + `,
       rn.nspname::text, rc.relname::text, ` + fmt.Sprintf(keyCols, "con.confkey", "con.confrelid") + `,
       EXISTS (SELECT 1 FROM pg_index i
                WHERE i.indrelid = con.conrelid AND i.indpred IS NULL
                  AND i.indisvalid AND i.indnkeyatts >= cardinality(con.conkey)
                  AND (SELECT am.amname FROM pg_class ir JOIN pg_am am ON am.oid = ir.relam WHERE ir.oid = i.indexrelid) IN ('btree', 'hash')
                  AND ` + leadingKey + ` @> con.conkey AND ` + leadingKey + ` <@ con.conkey),
       c.relkind = 'p'
  FROM pg_constraint con
  JOIN pg_class c ON c.oid = con.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_class rc ON rc.oid = con.confrelid JOIN pg_namespace rn ON rn.oid = rc.relnamespace
 WHERE con.contype = 'f' AND con.conparentid = 0 AND NOT c.relispartition AND ` + userObject

func scanForeignKey(r pgx.CollectableRow) (RelForeignKey, error) {
	var fk RelForeignKey
	err := r.Scan(&fk.Name, &fk.Schema, &fk.Table, &fk.Columns, &fk.RefSchema, &fk.RefTable, &fk.RefColumns, &fk.Indexed, &fk.Partitioned)
	return fk, err
}

// bounded cuts a list read with LIMIT max+1 and says whether it was cut.
func bounded[T any](list []T) ([]T, bool) {
	if list == nil {
		return []T{}, false
	}
	if len(list) > maxStructureItems {
		return list[:maxStructureItems], true
	}
	return list, false
}

// Relations reads the tables, their columns and the foreign keys.
func (x *Explorer) Relations(ctx context.Context, project string) (Relations, error) {
	out := Relations{Tables: []RelTable{}, ForeignKeys: []RelForeignKey{}}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		if _, err := c.Exec(ctx, structureLockTimeout); err != nil {
			return fmt.Errorf("preparing the tables read: %w", err)
		}
		rows, err := c.Query(ctx, `
SELECT n.nspname::text, c.relname::text,
       CASE WHEN c.relkind = 'p'
            THEN (SELECT coalesce(sum(greatest(l.reltuples, 0)), 0) FROM `+partTree("c.oid")+` t
                    JOIN pg_class l ON l.oid = t.relid WHERE l.relkind <> 'p')
            ELSE greatest(c.reltuples, 0) END::bigint,
       `+treeSize("pg_total_relation_size", "c.oid")+`,
       ARRAY(SELECT a.attname::text FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT format_type(a.atttypid, a.atttypmod) FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT NOT a.attnotnull FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT EXISTS (SELECT 1 FROM pg_constraint k WHERE k.conrelid = c.oid AND k.contype = 'p' AND a.attnum = ANY (k.conkey))
               FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT ty.typtype = 'e' FROM pg_attribute a JOIN pg_type ty ON ty.oid = a.atttypid
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum)
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind IN ('r','p') AND NOT c.relispartition AND `+userObject+`
 ORDER BY (n.nspname <> 'public'), n.nspname, c.relname
 LIMIT $1`, maxStructureItems+1)
		if err != nil {
			return fmt.Errorf("reading tables: %w", err)
		}
		tables, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (RelTable, error) {
			var t RelTable
			var names, types []string
			var nullable, pk, enum []bool
			if err := r.Scan(&t.Schema, &t.Name, &t.RowsEstimate, &t.SizeBytes, &names, &types, &nullable, &pk, &enum); err != nil {
				return t, err
			}
			t.Columns = make([]RelColumn, len(names))
			for i := range names {
				t.Columns[i] = RelColumn{Name: names[i], Type: types[i], Nullable: nullable[i], PrimaryKey: pk[i], Enum: enum[i]}
			}
			return t, nil
		})
		if err != nil {
			return fmt.Errorf("reading tables: %w", err)
		}
		var cutT, cutF bool
		out.Tables, cutT = bounded(tables)

		rows, err = c.Query(ctx, fkSelect+`
 ORDER BY (n.nspname <> 'public'), n.nspname, c.relname, con.conname
 LIMIT $1`, maxStructureItems+1)
		if err != nil {
			return fmt.Errorf("reading foreign keys: %w", err)
		}
		fks, err := pgx.CollectRows(rows, scanForeignKey)
		if err != nil {
			return fmt.Errorf("reading foreign keys: %w", err)
		}
		out.ForeignKeys, cutF = bounded(fks)
		out.Truncated = cutT || cutF
		return nil
	})
	return out, catalogFailure(err)
}

// IndexList: the indexes of the project's tables, the foreign keys that no
// index covers, and since when reads (Scans) are counted.
type IndexList struct {
	Indexes              []IndexInfo     `json:"indexes"`
	UnindexedForeignKeys []RelForeignKey `json:"unindexedForeignKeys"`
	// StatsSince: reset of the database statistics
	// (pg_stat_database.stats_reset), otherwise the server start.
	StatsSince time.Time `json:"statsSince"`
	Truncated  bool      `json:"truncated"`
}

type IndexInfo struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
	Name   string `json:"name"`
	// Columns: each column of the key, or its expression (lower(email)).
	Columns []string `json:"columns"`
	Method  string   `json:"method"`
	// Predicate: the condition of a partial index, nil otherwise.
	Predicate       *string `json:"predicate"`
	Unique          bool    `json:"unique"`
	Primary         bool    `json:"primary"`
	BacksConstraint bool    `json:"backsConstraint"`
	// SizeBytes: nil if the index or its table is locked (unknown size).
	// For a partitioned index, the sum of its child indexes.
	SizeBytes *int64 `json:"sizeBytes"`
	// Scans: for a partitioned index, the sum of the reads of its children
	// (pg_stat_user_indexes only counts leaf indexes).
	Scans      int64  `json:"scans"`
	Definition string `json:"definition"`
	// Partitioned: the index is on a partitioned table (neither CREATE nor
	// DROP INDEX CONCURRENTLY possible).
	Partitioned bool `json:"partitioned"`
	// Locked: the table was locked (ALTER TABLE, VACUUM FULL): neither
	// size nor definition (empty), and the expressions are "expression".
	Locked bool `json:"locked"`
	// Signature: equal for two indexes of the same table that index exactly
	// the same thing (method, columns and expressions, operator classes,
	// collations, order, INCLUDE columns, predicate, NULLS NOT DISTINCT).
	Signature string `json:"signature"`
}

// Indexes reads each index of the project's tables (and materialized views).
func (x *Explorer) Indexes(ctx context.Context, project string) (IndexList, error) {
	out := IndexList{Indexes: []IndexInfo{}, UnindexedForeignKeys: []RelForeignKey{}}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		if _, err := c.Exec(ctx, structureLockTimeout); err != nil {
			return fmt.Errorf("preparing the indexes read: %w", err)
		}
		rows, err := c.Query(ctx, `
SELECT n.nspname::text, c.relname::text, ic.relname::text,
       CASE WHEN lk.locked
            THEN ARRAY(SELECT coalesce((SELECT a.attname::text FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attnum = k.n AND k.n > 0), 'expression')
                         FROM unnest((string_to_array(i.indkey::text, ' ')::int2[])[1:i.indnkeyatts]) WITH ORDINALITY k (n, o) ORDER BY k.o)
            ELSE ARRAY(SELECT pg_get_indexdef(i.indexrelid, k, true) FROM generate_series(1, i.indnkeyatts) k ORDER BY k) END,
       am.amname::text, pg_get_expr(i.indpred, i.indrelid), i.indisunique, i.indisprimary,
       EXISTS (SELECT 1 FROM pg_constraint k WHERE k.conindid = i.indexrelid AND k.conrelid = i.indrelid AND k.contype IN ('p','u','x')),
       `+treeSize("pg_relation_size", "i.indexrelid")+`,
       CASE WHEN ic.relkind = 'I'
            THEN (SELECT coalesce(sum(s.idx_scan), 0) FROM `+partTree("i.indexrelid")+` t JOIN pg_stat_user_indexes s ON s.indexrelid = t.relid)
            ELSE coalesce(st.idx_scan, 0) END::bigint,
       CASE WHEN lk.locked THEN '' ELSE pg_get_indexdef(i.indexrelid) END, c.relkind = 'p', lk.locked,
       concat_ws('|', i.indrelid, ic.relam, i.indkey::text, i.indnkeyatts, i.indclass::text, i.indcollation::text, i.indoption::text,
                 coalesce(pg_get_expr(i.indexprs, i.indrelid), ''), coalesce(pg_get_expr(i.indpred, i.indrelid), ''), i.indnullsnotdistinct)
  FROM pg_index i
  JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_am am ON am.oid = ic.relam
  JOIN pg_class c ON c.oid = i.indrelid JOIN pg_namespace n ON n.oid = c.relnamespace
  LEFT JOIN pg_stat_user_indexes st ON st.indexrelid = i.indexrelid
  CROSS JOIN LATERAL (SELECT `+lockedRel("i.indexrelid")+` AS locked) lk
 WHERE c.relkind IN ('r','p','m') AND NOT c.relispartition AND `+userObject+`
 ORDER BY (n.nspname <> 'public'), n.nspname, c.relname, ic.relname
 LIMIT $1`, maxStructureItems+1)
		if err != nil {
			return fmt.Errorf("reading indexes: %w", err)
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (IndexInfo, error) {
			var ix IndexInfo
			err := r.Scan(&ix.Schema, &ix.Table, &ix.Name, &ix.Columns, &ix.Method, &ix.Predicate, &ix.Unique, &ix.Primary,
				&ix.BacksConstraint, &ix.SizeBytes, &ix.Scans, &ix.Definition, &ix.Partitioned, &ix.Locked, &ix.Signature)
			return ix, err
		})
		if err != nil {
			return fmt.Errorf("reading indexes: %w", err)
		}
		var cutI, cutF bool
		out.Indexes, cutI = bounded(list)

		rows, err = c.Query(ctx, `SELECT * FROM (`+fkSelect+`) f (name, schema, tbl, cols, ref_schema, ref_table, ref_cols, indexed, partitioned)
 WHERE NOT f.indexed
 ORDER BY (f.schema <> 'public'), f.schema, f.tbl, f.name
 LIMIT $1`, maxStructureItems+1)
		if err != nil {
			return fmt.Errorf("reading foreign keys: %w", err)
		}
		fks, err := pgx.CollectRows(rows, scanForeignKey)
		if err != nil {
			return fmt.Errorf("reading foreign keys: %w", err)
		}
		out.UnindexedForeignKeys, cutF = bounded(fks)
		out.Truncated = cutI || cutF

		err = c.QueryRow(ctx, `SELECT coalesce((SELECT stats_reset FROM pg_stat_database WHERE datname = current_database()),
			pg_postmaster_start_time())`).Scan(&out.StatsSince)
		if err != nil {
			return fmt.Errorf("reading the statistics date: %w", err)
		}
		return nil
	})
	return out, catalogFailure(err)
}

// notExtensionObject excludes an object (alias a, of catalog cat) that
// belongs to an extension.
func notExtensionObject(cat, alias string) string {
	return `NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = '` + cat + `'::regclass AND d.objid = ` + alias + `.oid AND d.deptype = 'e')`
}

// projectOrder: public first, then schema order (alias n).
const projectOrder = `(n.nspname <> 'public'), n.nspname`

// functionKey: the key of a function (alias pr) of schema (alias ns).
func functionKey(ns, pr string) string {
	return ns + `.nspname || '.' || ` + pr + `.proname || '(' || oidvectortypes(` + pr + `.proargtypes) || ')'`
}

type FunctionList struct {
	Functions []Function `json:"functions"`
	Truncated bool       `json:"truncated"`
}

// Function: a function or a procedure (neither aggregate nor window function).
type Function struct {
	// Key: schema.name(argument types), unique even across overloads.
	Key       string `json:"key"`
	Schema    string `json:"schema"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	// Result: empty for a procedure.
	Result          string `json:"result"`
	Language        string `json:"language"`
	Kind            string `json:"kind"`       // function, procedure
	Volatility      string `json:"volatility"` // immutable, stable, volatile
	SecurityDefiner bool   `json:"securityDefiner"`
	Definition      string `json:"definition"`
}

// Functions reads the project's functions and procedures, with their definition.
func (x *Explorer) Functions(ctx context.Context, project string) (FunctionList, error) {
	out := FunctionList{Functions: []Function{}}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, `
SELECT `+functionKey("n", "p")+`, n.nspname::text, p.proname::text, pg_get_function_arguments(p.oid),
       CASE WHEN p.prokind = 'p' THEN '' ELSE coalesce(pg_get_function_result(p.oid), '') END,
       l.lanname::text,
       CASE p.prokind WHEN 'p' THEN 'procedure' ELSE 'function' END,
       CASE p.provolatile WHEN 'i' THEN 'immutable' WHEN 's' THEN 'stable' ELSE 'volatile' END,
       p.prosecdef, pg_get_functiondef(p.oid)
  FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace JOIN pg_language l ON l.oid = p.prolang
 WHERE p.prokind IN ('f','p') AND `+userSchemas+` AND `+notExtensionObject("pg_proc", "p")+`
 ORDER BY `+projectOrder+`, p.proname, p.oid
 LIMIT $1`, maxStructureItems+1)
		if err != nil {
			return fmt.Errorf("reading functions: %w", err)
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Function, error) {
			var f Function
			err := r.Scan(&f.Key, &f.Schema, &f.Name, &f.Arguments, &f.Result, &f.Language, &f.Kind, &f.Volatility, &f.SecurityDefiner, &f.Definition)
			return f, err
		})
		if err != nil {
			return fmt.Errorf("reading functions: %w", err)
		}
		out.Functions, out.Truncated = bounded(list)
		return nil
	})
	return out, catalogFailure(err)
}

type TriggerList struct {
	Triggers  []Trigger `json:"triggers"`
	Truncated bool      `json:"truncated"`
}

// Trigger: a trigger written by the project (not those of foreign keys).
type Trigger struct {
	Schema         string   `json:"schema"`
	Table          string   `json:"table"`
	Name           string   `json:"name"`
	Timing         string   `json:"timing"`  // BEFORE, AFTER, INSTEAD OF
	Events         []string `json:"events"`  // INSERT, DELETE, UPDATE, TRUNCATE
	ForEach        string   `json:"forEach"` // ROW, STATEMENT
	FunctionSchema string   `json:"functionSchema"`
	FunctionName   string   `json:"functionName"`
	// FunctionKey: the key (Function.Key) of the called function (tgfoid).
	FunctionKey string `json:"functionKey"`
	// Enabled: fires normally (tgenabled O or A).
	Enabled bool `json:"enabled"`
	// ReplicaOnly: ENABLE REPLICA, only fires on a logical
	// replica (session_replication_role = replica).
	ReplicaOnly bool   `json:"replicaOnly"`
	Definition  string `json:"definition"`
}

// Bits of pg_trigger.tgtype (src/include/catalog/pg_trigger.h).
const (
	tgRow      = 1 << 0
	tgBefore   = 1 << 1
	tgInsert   = 1 << 2
	tgDelete   = 1 << 3
	tgUpdate   = 1 << 4
	tgTruncate = 1 << 5
	tgInstead  = 1 << 6
)

func triggerTiming(t int) string {
	switch {
	case t&tgInstead != 0:
		return "INSTEAD OF"
	case t&tgBefore != 0:
		return "BEFORE"
	}
	return "AFTER"
}

func triggerEvents(t int) []string {
	out := []string{}
	for _, e := range []struct {
		bit  int
		name string
	}{{tgInsert, "INSERT"}, {tgDelete, "DELETE"}, {tgUpdate, "UPDATE"}, {tgTruncate, "TRUNCATE"}} {
		if t&e.bit != 0 {
			out = append(out, e.name)
		}
	}
	return out
}

// Triggers reads the triggers of the project's tables.
func (x *Explorer) Triggers(ctx context.Context, project string) (TriggerList, error) {
	out := TriggerList{Triggers: []Trigger{}}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, `
SELECT n.nspname::text, c.relname::text, t.tgname::text, t.tgtype::int, fn.nspname::text, f.proname::text, `+functionKey("fn", "f")+`,
       t.tgenabled IN ('O', 'A'), t.tgenabled = 'R', pg_get_triggerdef(t.oid, true)
  FROM pg_trigger t
  JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_proc f ON f.oid = t.tgfoid JOIN pg_namespace fn ON fn.oid = f.pronamespace
 WHERE NOT t.tgisinternal AND t.tgparentid = 0 AND `+userObject+`
 ORDER BY `+projectOrder+`, c.relname, t.tgname
 LIMIT $1`, maxStructureItems+1)
		if err != nil {
			return fmt.Errorf("reading triggers: %w", err)
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Trigger, error) {
			var tr Trigger
			var tgtype int
			err := r.Scan(&tr.Schema, &tr.Table, &tr.Name, &tgtype, &tr.FunctionSchema, &tr.FunctionName, &tr.FunctionKey, &tr.Enabled, &tr.ReplicaOnly, &tr.Definition)
			tr.Timing, tr.Events, tr.ForEach = triggerTiming(tgtype), triggerEvents(tgtype), "STATEMENT"
			if tgtype&tgRow != 0 {
				tr.ForEach = "ROW"
			}
			return tr, err
		})
		if err != nil {
			return fmt.Errorf("reading triggers: %w", err)
		}
		out.Triggers, out.Truncated = bounded(list)
		return nil
	})
	return out, catalogFailure(err)
}

type TypeList struct {
	Types     []UserType `json:"types"`
	Truncated bool       `json:"truncated"`
}

// UserType: an enumerated type or a domain, and the columns that use it
// (itself or an array of it), 200 at most.
type UserType struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
	Kind   string `json:"kind"` // enum, domain
	// Values: the values of an enumerated type, in their order.
	Values []string `json:"values"`
	// BaseType, NotNull, Checks: those of a domain.
	BaseType string      `json:"baseType"`
	NotNull  bool        `json:"notNull"`
	Checks   []string    `json:"checks"`
	UsedBy   []ColumnRef `json:"usedBy"`
}

type ColumnRef struct {
	Schema string `json:"schema"`
	Table  string `json:"table"`
	Column string `json:"column"`
}

// maxTypeUses bounds the columns listed for a type.
const maxTypeUses = 200

// Types reads the enumerated types and domains of the project.
func (x *Explorer) Types(ctx context.Context, project string) (TypeList, error) {
	out := TypeList{Types: []UserType{}}
	uses := func(col string) string {
		return `ARRAY(SELECT ` + col + ` FROM pg_attribute a JOIN pg_class uc ON uc.oid = a.attrelid JOIN pg_namespace un ON un.oid = uc.relnamespace
			WHERE a.atttypid IN (t.oid, t.typarray) AND a.attnum > 0 AND NOT a.attisdropped AND uc.relkind IN ('r','p','v','m','f') AND NOT uc.relispartition
			ORDER BY (un.nspname <> 'public'), un.nspname, uc.relname, a.attnum LIMIT ` + fmt.Sprint(maxTypeUses) + `)`
	}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, `
SELECT n.nspname::text, t.typname::text, CASE t.typtype WHEN 'e' THEN 'enum' ELSE 'domain' END,
       ARRAY(SELECT e.enumlabel::text FROM pg_enum e WHERE e.enumtypid = t.oid ORDER BY e.enumsortorder),
       CASE WHEN t.typtype = 'd' THEN format_type(t.typbasetype, t.typtypmod) ELSE '' END,
       t.typnotnull,
       ARRAY(SELECT pg_get_constraintdef(k.oid) FROM pg_constraint k WHERE k.contypid = t.oid AND k.contype = 'c' ORDER BY k.conname),
       `+uses("un.nspname::text")+`, `+uses("uc.relname::text")+`, `+uses("a.attname::text")+`
  FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
 WHERE t.typtype IN ('e','d') AND `+userSchemas+` AND `+notExtensionObject("pg_type", "t")+`
 ORDER BY `+projectOrder+`, t.typname
 LIMIT $1`, maxStructureItems+1)
		if err != nil {
			return fmt.Errorf("reading types: %w", err)
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (UserType, error) {
			var ty UserType
			var schemas, tables, cols []string
			if err := r.Scan(&ty.Schema, &ty.Name, &ty.Kind, &ty.Values, &ty.BaseType, &ty.NotNull, &ty.Checks, &schemas, &tables, &cols); err != nil {
				return ty, err
			}
			ty.UsedBy = make([]ColumnRef, len(cols))
			for i := range cols {
				ty.UsedBy[i] = ColumnRef{Schema: schemas[i], Table: tables[i], Column: cols[i]}
			}
			if ty.Values == nil {
				ty.Values = []string{}
			}
			if ty.Checks == nil {
				ty.Checks = []string{}
			}
			return ty, nil
		})
		if err != nil {
			return fmt.Errorf("reading types: %w", err)
		}
		out.Types, out.Truncated = bounded(list)
		return nil
	})
	return out, catalogFailure(err)
}

// ExtensionList: the extensions installed in the database, then those that the
// server offers and that it does not have.
type ExtensionList struct {
	Installed []Extension `json:"installed"`
	Available []Extension `json:"available"`
	Truncated bool        `json:"truncated"`
}

// Extension: Version is the installed version, or the default version
// of an available extension (whose Schema is then empty).
type Extension struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Schema  string `json:"schema"`
	Comment string `json:"comment"`
}

// Extensions reads the installed and available extensions.
func (x *Explorer) Extensions(ctx context.Context, project string) (ExtensionList, error) {
	out := ExtensionList{Installed: []Extension{}, Available: []Extension{}}
	scan := func(r pgx.CollectableRow) (Extension, error) {
		var e Extension
		err := r.Scan(&e.Name, &e.Version, &e.Schema, &e.Comment)
		return e, err
	}
	err := x.with(ctx, project, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, `
SELECT e.extname::text, e.extversion, n.nspname::text, coalesce(a.comment, '')
  FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
  LEFT JOIN pg_available_extensions a ON a.name = e.extname
 ORDER BY e.extname LIMIT $1`, maxStructureItems+1)
		if err != nil {
			return fmt.Errorf("reading extensions: %w", err)
		}
		inst, err := pgx.CollectRows(rows, scan)
		if err != nil {
			return fmt.Errorf("reading extensions: %w", err)
		}
		rows, err = c.Query(ctx, `
SELECT a.name::text, coalesce(a.default_version, ''), '', coalesce(a.comment, '')
  FROM pg_available_extensions a WHERE a.installed_version IS NULL
 ORDER BY a.name LIMIT $1`, maxStructureItems+1)
		if err != nil {
			return fmt.Errorf("reading extensions: %w", err)
		}
		avail, err := pgx.CollectRows(rows, scan)
		if err != nil {
			return fmt.Errorf("reading extensions: %w", err)
		}
		var cutI, cutA bool
		out.Installed, cutI = bounded(inst)
		out.Available, cutA = bounded(avail)
		out.Truncated = cutI || cutA
		return nil
	})
	return out, catalogFailure(err)
}
