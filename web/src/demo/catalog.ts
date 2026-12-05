// Catalog reads of the demo explorer, ported from internal/explorer
// (catalog.go, structure.go) with the same SQL text, limits and response
// fields. Each function runs on a database already given to the request
// (pg.ts withDatabase) and pins search_path as the Go does.
import type {
  DbCatalog,
  DbCatalogColumn,
  DbCatalogTable,
  DbColumn,
  DbConstraint,
  DbExtension,
  DbExtensionList,
  DbForeignKey,
  DbFunction,
  DbFunctionList,
  DbIndexInfo,
  DbIndexList,
  DbRelTable,
  DbRelations,
  DbSchemasResponse,
  DbStructure,
  DbTable,
  DbTablesResponse,
  DbTrigger,
  DbTriggerList,
  DbTypeList,
  DbUserType,
} from "../api-types";
import { catalogFailure, notFound, q } from "./exerr";
import type { Db } from "./pg";

// maxCatalogTables (catalog.go) and maxStructureItems (structure.go).
export const MAX_CATALOG_TABLES = 2000;
export const MAX_STRUCTURE_ITEMS = 2000;
const MAX_CATALOG_DEFAULT = 200;
const MAX_TYPE_USES = 200;

type Row = unknown[];

async function rows(db: Db, sql: string, params: unknown[] = []): Promise<Row[]> {
  const r = await db.query<Row>(sql, params, { rowMode: "array" });
  return r.rows;
}

// --- SQL fragments of catalog.go and structure.go ------------------------------

export const catalogSearchPath = "SET search_path = pg_catalog, pg_temp";

const kindSQL = `CASE c.relkind
	WHEN 'r' THEN 'table' WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized_view'
	WHEN 'f' THEN 'foreign_table' WHEN 'p' THEN 'partitioned_table' END`;

const relkinds = `c.relkind IN ('r','v','m','f','p')`;

const notExtension = `NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')`;

export const userSchemas = String.raw`n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'`;

const keyCols = (nums: string, rel: string) => `ARRAY(SELECT a.attname::text FROM unnest(${nums}) WITH ORDINALITY k(n, o)
	JOIN pg_attribute a ON a.attrelid = ${rel} AND a.attnum = k.n ORDER BY k.o)`;

const userObject = `${userSchemas} AND ${notExtension}`;

const leadingKey = `(string_to_array(i.indkey::text, ' ')::int2[])[1:cardinality(con.conkey)]`;

const partTree = (root: string) => `(WITH RECURSIVE tr(relid) AS (SELECT ${root} UNION ALL
	  SELECT h.inhrelid FROM pg_inherits h JOIN tr ON h.inhparent = tr.relid
	    JOIN pg_class k ON k.oid = h.inhrelid AND k.relispartition) SELECT relid FROM tr)`;

const lockedRel = (rel: string) => `EXISTS (SELECT 1 FROM pg_locks l
	  WHERE l.locktype = 'relation' AND l.mode = 'AccessExclusiveLock'
	    AND l.database = (SELECT d.oid FROM pg_database d WHERE d.datname = current_database())
	    AND (l.relation = ${rel} OR l.relation = (SELECT x.indrelid FROM pg_index x WHERE x.indexrelid = ${rel})))`;

const knownSize = (fn: string, rel: string) => `CASE WHEN ${lockedRel(rel)} THEN NULL ELSE ${fn}(${rel}) END`;

const treeSize = (fn: string, root: string) => `(SELECT CASE WHEN bool_or(z.s IS NULL) THEN NULL ELSE coalesce(sum(z.s), 0) END::bigint
	  FROM (SELECT ${knownSize(fn, "t.relid")} AS s FROM ${partTree(root)} t) z)`;

const structureLockTimeout = "SET lock_timeout = '1s'";

const fkSelect = `
SELECT con.conname::text, n.nspname::text, c.relname::text, ${keyCols("con.conkey", "con.conrelid")},
       rn.nspname::text, rc.relname::text, ${keyCols("con.confkey", "con.confrelid")},
       EXISTS (SELECT 1 FROM pg_index i
                WHERE i.indrelid = con.conrelid AND i.indpred IS NULL
                  AND i.indisvalid AND i.indnkeyatts >= cardinality(con.conkey)
                  AND (SELECT am.amname FROM pg_class ir JOIN pg_am am ON am.oid = ir.relam WHERE ir.oid = i.indexrelid) IN ('btree', 'hash')
                  AND ${leadingKey} @> con.conkey AND ${leadingKey} <@ con.conkey),
       c.relkind = 'p'
  FROM pg_constraint con
  JOIN pg_class c ON c.oid = con.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_class rc ON rc.oid = con.confrelid JOIN pg_namespace rn ON rn.oid = rc.relnamespace
 WHERE con.contype = 'f' AND con.conparentid = 0 AND NOT c.relispartition AND ${userObject}`;

const scanForeignKey = (r: Row): DbForeignKey => ({
  name: r[0] as string, schema: r[1] as string, table: r[2] as string, columns: r[3] as string[],
  refSchema: r[4] as string, refTable: r[5] as string, refColumns: r[6] as string[],
  indexed: r[7] as boolean, partitioned: r[8] as boolean,
});

const notExtensionObject = (cat: string, alias: string) =>
  `NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = '${cat}'::regclass AND d.objid = ${alias}.oid AND d.deptype = 'e')`;

const projectOrder = `(n.nspname <> 'public'), n.nspname`;

const functionKey = (ns: string, pr: string) => `${ns}.nspname || '.' || ${pr}.proname || '(' || oidvectortypes(${pr}.proargtypes) || ')'`;

// bounded: a list read with LIMIT max+1, cut, and whether it was.
function bounded<T>(list: T[], max = MAX_STRUCTURE_ITEMS): [T[], boolean] {
  return list.length > max ? [list.slice(0, max), true] : [list, false];
}

// x.with: search_path pinned to the catalog, catalog errors without their text.
async function withCatalog<T>(db: Db, fn: () => Promise<T>): Promise<T> {
  try {
    await db.exec(catalogSearchPath);
    return await fn();
  } catch (err) {
    throw catalogFailure(err);
  }
}

async function schemaExists(db: Db, schema: string): Promise<void> {
  const r = await rows(db, `SELECT EXISTS (SELECT 1 FROM pg_namespace n WHERE n.nspname = $1 AND ${userSchemas})`, [schema]);
  if (!r[0]?.[0]) throw notFound(`schema ${q(schema)} does not exist, refresh the list`);
}

// --- catalog.go -------------------------------------------------------------------

export function schemas(db: Db): Promise<DbSchemasResponse> {
  return withCatalog(db, async () => {
    const list = (await rows(db, `SELECT n.nspname::text FROM pg_namespace n WHERE ${userSchemas}
			ORDER BY (n.nspname <> 'public'), n.nspname LIMIT $1`, [MAX_CATALOG_TABLES + 1])).map((r) => r[0] as string);
    const [names, truncated] = bounded(list, MAX_CATALOG_TABLES);
    return { schemas: names, truncated };
  });
}

export function tables(db: Db, schema: string): Promise<DbTablesResponse> {
  return withCatalog(db, async () => {
    await schemaExists(db, schema);
    const list = (await rows(db, `
SELECT c.relname::text, ${kindSQL},
       CASE WHEN c.relkind = 'p'
            THEN (SELECT coalesce(sum(greatest(l.reltuples, 0)), 0) FROM pg_partition_tree(c.oid) t
                    JOIN pg_class l ON l.oid = t.relid WHERE t.isleaf)
            ELSE greatest(c.reltuples, 0) END::bigint,
       CASE WHEN c.relkind = 'p'
            THEN (SELECT coalesce(sum(pg_total_relation_size(t.relid)), 0) FROM pg_partition_tree(c.oid) t)
            ELSE pg_total_relation_size(c.oid) END::bigint
  FROM (SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
         WHERE n.nspname = $1 AND ${relkinds} AND ${notExtension} AND NOT c.relispartition
         ORDER BY c.relname LIMIT $2) l
  JOIN pg_class c ON c.oid = l.oid
 ORDER BY c.relname`, [schema, MAX_CATALOG_TABLES + 1])).map(
      (r): DbTable => ({ name: r[0] as string, kind: r[1] as DbTable["kind"], rowsEstimate: r[2] as number, sizeBytes: r[3] as number }),
    );
    const [out, truncated] = bounded(list, MAX_CATALOG_TABLES);
    return { tables: out, truncated };
  });
}

// structureOf reads the structure on a pinned session and returns the
// table's OID with it (rows.ts and Task 5's writes use both).
export async function structureOf(db: Db, schema: string, table: string): Promise<{ st: DbStructure; oid: number }> {
  const head = await rows(db, `SELECT c.oid, ${kindSQL} FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2 AND ${relkinds} AND ${notExtension} AND ${userSchemas}`, [schema, table]);
  if (head.length === 0) throw notFound(`${q(schema)}.${q(table)} does not exist, refresh the list`);
  const oid = head[0][0] as number;
  const kind = head[0][1] as DbStructure["kind"];

  const columns = (await rows(db, `
SELECT a.attname::text, format_type(a.atttypid, a.atttypmod), NOT a.attnotnull,
       CASE WHEN a.attgenerated = '' THEN pg_get_expr(d.adbin, d.adrelid) END,
       CASE WHEN a.attgenerated <> '' THEN pg_get_expr(d.adbin, d.adrelid) END,
       col_description(a.attrelid, a.attnum),
       CASE a.attidentity WHEN 'a' THEN 'always' WHEN 'd' THEN 'by_default' ELSE '' END,
       CASE a.attgenerated WHEN 's' THEN 'stored' WHEN 'v' THEN 'virtual' ELSE '' END
  FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
 WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
 ORDER BY a.attnum`, [oid])).map(
    (r): DbColumn => ({
      name: r[0] as string, type: r[1] as string, nullable: r[2] as boolean, default: r[3] as string | null,
      comment: r[5] as string | null, identity: r[6] as DbColumn["identity"], generated: r[7] as DbColumn["generated"],
      expression: r[4] as string | null,
    }),
  );

  const pk = await rows(db, `SELECT ${keyCols("conkey", "conrelid")}
			FROM pg_constraint WHERE conrelid = $1 AND contype = 'p'`, [oid]);
  const primaryKey = (pk[0]?.[0] as string[] | undefined) ?? [];

  const foreignKeys = (await rows(db, `
SELECT con.conname::text, ${keyCols("con.conkey", "con.conrelid")},
       rn.nspname::text, rc.relname::text, ${keyCols("con.confkey", "con.confrelid")}
  FROM pg_constraint con
  JOIN pg_class rc ON rc.oid = con.confrelid JOIN pg_namespace rn ON rn.oid = rc.relnamespace
 WHERE con.conrelid = $1 AND con.contype = 'f' ORDER BY con.conname`, [oid])).map((r) => ({
    name: r[0] as string, columns: r[1] as string[], refSchema: r[2] as string, refTable: r[3] as string, refColumns: r[4] as string[],
  }));

  const indexes = (await rows(db, `
SELECT ic.relname::text, pg_get_indexdef(i.indexrelid), i.indisunique, i.indisprimary,
       pg_relation_size(i.indexrelid), coalesce(st.idx_scan, 0),
       EXISTS (SELECT 1 FROM pg_constraint k WHERE k.conindid = i.indexrelid AND k.conrelid = i.indrelid AND k.contype IN ('p','u','x'))
  FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid
  LEFT JOIN pg_stat_user_indexes st ON st.indexrelid = i.indexrelid
 WHERE i.indrelid = $1 ORDER BY ic.relname`, [oid])).map((r) => ({
    name: r[0] as string, definition: r[1] as string, unique: r[2] as boolean, primary: r[3] as boolean,
    sizeBytes: r[4] as number, scans: r[5] as number, backsConstraint: r[6] as boolean,
  }));

  const checks = (await rows(db, `SELECT conname::text, pg_get_constraintdef(oid) FROM pg_constraint
			WHERE conrelid = $1 AND contype = 'c' ORDER BY conname`, [oid])).map((r) => ({ name: r[0] as string, definition: r[1] as string }));

  const constraints = (await rows(db, `SELECT conname::text,
			CASE contype WHEN 'p' THEN 'primary_key' WHEN 'f' THEN 'foreign_key' WHEN 'u' THEN 'unique'
			             WHEN 'c' THEN 'check' ELSE 'exclude' END,
			pg_catalog.pg_get_constraintdef(oid)
			FROM pg_constraint WHERE conrelid = $1 AND contype IN ('p','f','u','c','x')
			ORDER BY array_position(ARRAY['p','f','u','c','x']::"char"[], contype), conname`, [oid])).map(
    (r): DbConstraint => ({ name: r[0] as string, type: r[1] as DbConstraint["type"], definition: r[2] as string }),
  );

  return { st: { kind, constraints, columns, primaryKey, foreignKeys, indexes, checks }, oid };
}

export function structure(db: Db, schema: string, table: string): Promise<DbStructure> {
  return withCatalog(db, async () => (await structureOf(db, schema, table)).st);
}

// catalogColumns: the columns read by separate subqueries, a missing detail
// keeping its cautious value.
function catalogColumns(cols: string[], types: string[], nullable: boolean[], defaults: (string | null)[], pk: boolean[]): DbCatalogColumn[] {
  return cols.map((name, i) => ({
    name,
    type: types[i] ?? "",
    nullable: nullable[i] ?? true,
    default: defaults[i] ?? null,
    primaryKey: pk[i] ?? false,
  }));
}

export function catalog(db: Db): Promise<DbCatalog> {
  return withCatalog(db, async () => {
    const names = (await rows(db, `SELECT n.nspname::text FROM pg_namespace n WHERE ${userSchemas}
			ORDER BY (n.nspname <> 'public'), n.nspname`)).map((r) => r[0] as string);
    const cat: DbCatalog = { schemas: names.map((name) => ({ name, tables: [] })), truncated: false };
    const pos = new Map(names.map((n, i) => [n, i]));
    const list = await rows(db, `
SELECT n.nspname::text, c.relname::text, ${kindSQL},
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
 WHERE ${relkinds} AND ${notExtension} AND NOT c.relispartition AND ${userSchemas}
 ORDER BY (n.nspname <> 'public'), n.nspname, c.relname
 LIMIT $1`, [MAX_CATALOG_TABLES + 1, MAX_CATALOG_DEFAULT]);
    let n = 0;
    for (const r of list) {
      n++;
      if (n > MAX_CATALOG_TABLES) {
        cat.truncated = true;
        break;
      }
      const t: DbCatalogTable = {
        name: r[1] as string, kind: r[2] as string, rowsEstimate: r[8] as number,
        columns: catalogColumns(r[3] as string[], r[4] as string[], r[5] as boolean[], r[6] as (string | null)[], r[7] as boolean[]),
      };
      const i = pos.get(r[0] as string);
      if (i !== undefined) cat.schemas[i].tables.push(t);
    }
    return cat;
  });
}

// --- structure.go -----------------------------------------------------------------

export function relations(db: Db): Promise<DbRelations> {
  return withCatalog(db, async () => {
    await db.exec(structureLockTimeout);
    const list = (await rows(db, `
SELECT n.nspname::text, c.relname::text,
       CASE WHEN c.relkind = 'p'
            THEN (SELECT coalesce(sum(greatest(l.reltuples, 0)), 0) FROM ${partTree("c.oid")} t
                    JOIN pg_class l ON l.oid = t.relid WHERE l.relkind <> 'p')
            ELSE greatest(c.reltuples, 0) END::bigint,
       ${treeSize("pg_total_relation_size", "c.oid")},
       ARRAY(SELECT a.attname::text FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT format_type(a.atttypid, a.atttypmod) FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT NOT a.attnotnull FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT EXISTS (SELECT 1 FROM pg_constraint k WHERE k.conrelid = c.oid AND k.contype = 'p' AND a.attnum = ANY (k.conkey))
               FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum),
       ARRAY(SELECT ty.typtype = 'e' FROM pg_attribute a JOIN pg_type ty ON ty.oid = a.atttypid
              WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum)
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind IN ('r','p') AND NOT c.relispartition AND ${userObject}
 ORDER BY (n.nspname <> 'public'), n.nspname, c.relname
 LIMIT $1`, [MAX_STRUCTURE_ITEMS + 1])).map((r): DbRelTable => {
      const names = r[4] as string[], types = r[5] as string[], nullable = r[6] as boolean[], pk = r[7] as boolean[], en = r[8] as boolean[];
      return {
        schema: r[0] as string, name: r[1] as string, rowsEstimate: r[2] as number, sizeBytes: r[3] as number | null,
        columns: names.map((name, i) => ({ name, type: types[i], nullable: nullable[i], primaryKey: pk[i], enum: en[i] })),
      };
    });
    const [tablesOut, cutT] = bounded(list);
    const fks = (await rows(db, `${fkSelect}
 ORDER BY (n.nspname <> 'public'), n.nspname, c.relname, con.conname
 LIMIT $1`, [MAX_STRUCTURE_ITEMS + 1])).map(scanForeignKey);
    const [fkOut, cutF] = bounded(fks);
    return { tables: tablesOut, foreignKeys: fkOut, truncated: cutT || cutF };
  });
}

// indexes: the Go read; statsSince is stats_reset, otherwise the server start
// (given by the caller: the demo server's boot, not PGlite's).
export function indexes(db: Db, serverStart: Date): Promise<DbIndexList> {
  return withCatalog(db, async () => {
    await db.exec(structureLockTimeout);
    const list = (await rows(db, `
SELECT n.nspname::text, c.relname::text, ic.relname::text,
       CASE WHEN lk.locked
            THEN ARRAY(SELECT coalesce((SELECT a.attname::text FROM pg_attribute a WHERE a.attrelid = i.indrelid AND a.attnum = k.n AND k.n > 0), 'expression')
                         FROM unnest((string_to_array(i.indkey::text, ' ')::int2[])[1:i.indnkeyatts]) WITH ORDINALITY k (n, o) ORDER BY k.o)
            ELSE ARRAY(SELECT pg_get_indexdef(i.indexrelid, k, true) FROM generate_series(1, i.indnkeyatts) k ORDER BY k) END,
       am.amname::text, pg_get_expr(i.indpred, i.indrelid), i.indisunique, i.indisprimary,
       EXISTS (SELECT 1 FROM pg_constraint k WHERE k.conindid = i.indexrelid AND k.conrelid = i.indrelid AND k.contype IN ('p','u','x')),
       ${treeSize("pg_relation_size", "i.indexrelid")},
       CASE WHEN ic.relkind = 'I'
            THEN (SELECT coalesce(sum(s.idx_scan), 0) FROM ${partTree("i.indexrelid")} t JOIN pg_stat_user_indexes s ON s.indexrelid = t.relid)
            ELSE coalesce(st.idx_scan, 0) END::bigint,
       CASE WHEN lk.locked THEN '' ELSE pg_get_indexdef(i.indexrelid) END, c.relkind = 'p', lk.locked,
       concat_ws('|', i.indrelid, ic.relam, i.indkey::text, i.indnkeyatts, i.indclass::text, i.indcollation::text, i.indoption::text,
                 coalesce(pg_get_expr(i.indexprs, i.indrelid), ''), coalesce(pg_get_expr(i.indpred, i.indrelid), ''), i.indnullsnotdistinct)
  FROM pg_index i
  JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_am am ON am.oid = ic.relam
  JOIN pg_class c ON c.oid = i.indrelid JOIN pg_namespace n ON n.oid = c.relnamespace
  LEFT JOIN pg_stat_user_indexes st ON st.indexrelid = i.indexrelid
  CROSS JOIN LATERAL (SELECT ${lockedRel("i.indexrelid")} AS locked) lk
 WHERE c.relkind IN ('r','p','m') AND NOT c.relispartition AND ${userObject}
 ORDER BY (n.nspname <> 'public'), n.nspname, c.relname, ic.relname
 LIMIT $1`, [MAX_STRUCTURE_ITEMS + 1])).map(
      (r): DbIndexInfo => ({
        schema: r[0] as string, table: r[1] as string, name: r[2] as string, columns: r[3] as string[], method: r[4] as string,
        predicate: r[5] as string | null, unique: r[6] as boolean, primary: r[7] as boolean, backsConstraint: r[8] as boolean,
        sizeBytes: r[9] as number | null, scans: r[10] as number, definition: r[11] as string, partitioned: r[12] as boolean,
        locked: r[13] as boolean, signature: r[14] as string,
      }),
    );
    const [ixOut, cutI] = bounded(list);
    const fks = (await rows(db, `SELECT * FROM (${fkSelect}) f (name, schema, tbl, cols, ref_schema, ref_table, ref_cols, indexed, partitioned)
 WHERE NOT f.indexed
 ORDER BY (f.schema <> 'public'), f.schema, f.tbl, f.name
 LIMIT $1`, [MAX_STRUCTURE_ITEMS + 1])).map(scanForeignKey);
    const [fkOut, cutF] = bounded(fks);
    const reset = (await rows(db, `SELECT (SELECT stats_reset FROM pg_stat_database WHERE datname = current_database())`))[0]?.[0] as Date | null;
    return { indexes: ixOut, unindexedForeignKeys: fkOut, statsSince: (reset ?? serverStart).toISOString(), truncated: cutI || cutF };
  });
}

export function functions(db: Db): Promise<DbFunctionList> {
  return withCatalog(db, async () => {
    const list = (await rows(db, `
SELECT ${functionKey("n", "p")}, n.nspname::text, p.proname::text, pg_get_function_arguments(p.oid),
       CASE WHEN p.prokind = 'p' THEN '' ELSE coalesce(pg_get_function_result(p.oid), '') END,
       l.lanname::text,
       CASE p.prokind WHEN 'p' THEN 'procedure' ELSE 'function' END,
       CASE p.provolatile WHEN 'i' THEN 'immutable' WHEN 's' THEN 'stable' ELSE 'volatile' END,
       p.prosecdef, pg_get_functiondef(p.oid)
  FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace JOIN pg_language l ON l.oid = p.prolang
 WHERE p.prokind IN ('f','p') AND ${userSchemas} AND ${notExtensionObject("pg_proc", "p")}
 ORDER BY ${projectOrder}, p.proname, p.oid
 LIMIT $1`, [MAX_STRUCTURE_ITEMS + 1])).map(
      (r): DbFunction => ({
        key: r[0] as string, schema: r[1] as string, name: r[2] as string, arguments: r[3] as string, result: r[4] as string,
        language: r[5] as string, kind: r[6] as DbFunction["kind"], volatility: r[7] as DbFunction["volatility"],
        securityDefiner: r[8] as boolean, definition: r[9] as string,
      }),
    );
    const [out, truncated] = bounded(list);
    return { functions: out, truncated };
  });
}

// Bits of pg_trigger.tgtype.
const TG_ROW = 1 << 0, TG_BEFORE = 1 << 1, TG_INSERT = 1 << 2, TG_DELETE = 1 << 3, TG_UPDATE = 1 << 4, TG_TRUNCATE = 1 << 5, TG_INSTEAD = 1 << 6;

function triggerTiming(t: number): DbTrigger["timing"] {
  if (t & TG_INSTEAD) return "INSTEAD OF";
  if (t & TG_BEFORE) return "BEFORE";
  return "AFTER";
}

function triggerEvents(t: number): DbTrigger["events"] {
  const out: DbTrigger["events"] = [];
  if (t & TG_INSERT) out.push("INSERT");
  if (t & TG_DELETE) out.push("DELETE");
  if (t & TG_UPDATE) out.push("UPDATE");
  if (t & TG_TRUNCATE) out.push("TRUNCATE");
  return out;
}

export function triggers(db: Db): Promise<DbTriggerList> {
  return withCatalog(db, async () => {
    const list = (await rows(db, `
SELECT n.nspname::text, c.relname::text, t.tgname::text, t.tgtype::int, fn.nspname::text, f.proname::text, ${functionKey("fn", "f")},
       t.tgenabled IN ('O', 'A'), t.tgenabled = 'R', pg_get_triggerdef(t.oid, true)
  FROM pg_trigger t
  JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_proc f ON f.oid = t.tgfoid JOIN pg_namespace fn ON fn.oid = f.pronamespace
 WHERE NOT t.tgisinternal AND t.tgparentid = 0 AND ${userObject}
 ORDER BY ${projectOrder}, c.relname, t.tgname
 LIMIT $1`, [MAX_STRUCTURE_ITEMS + 1])).map((r): DbTrigger => {
      const tgtype = r[3] as number;
      return {
        schema: r[0] as string, table: r[1] as string, name: r[2] as string,
        timing: triggerTiming(tgtype), events: triggerEvents(tgtype), forEach: tgtype & TG_ROW ? "ROW" : "STATEMENT",
        functionSchema: r[4] as string, functionName: r[5] as string, functionKey: r[6] as string,
        enabled: r[7] as boolean, replicaOnly: r[8] as boolean, definition: r[9] as string,
      };
    });
    const [out, truncated] = bounded(list);
    return { triggers: out, truncated };
  });
}

export function types(db: Db): Promise<DbTypeList> {
  const uses = (col: string) => `ARRAY(SELECT ${col} FROM pg_attribute a JOIN pg_class uc ON uc.oid = a.attrelid JOIN pg_namespace un ON un.oid = uc.relnamespace
			WHERE a.atttypid IN (t.oid, t.typarray) AND a.attnum > 0 AND NOT a.attisdropped AND uc.relkind IN ('r','p','v','m','f') AND NOT uc.relispartition
			ORDER BY (un.nspname <> 'public'), un.nspname, uc.relname, a.attnum LIMIT ${MAX_TYPE_USES})`;
  return withCatalog(db, async () => {
    const list = (await rows(db, `
SELECT n.nspname::text, t.typname::text, CASE t.typtype WHEN 'e' THEN 'enum' ELSE 'domain' END,
       ARRAY(SELECT e.enumlabel::text FROM pg_enum e WHERE e.enumtypid = t.oid ORDER BY e.enumsortorder),
       CASE WHEN t.typtype = 'd' THEN format_type(t.typbasetype, t.typtypmod) ELSE '' END,
       t.typnotnull,
       ARRAY(SELECT pg_get_constraintdef(k.oid) FROM pg_constraint k WHERE k.contypid = t.oid AND k.contype = 'c' ORDER BY k.conname),
       ${uses("un.nspname::text")}, ${uses("uc.relname::text")}, ${uses("a.attname::text")}
  FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
 WHERE t.typtype IN ('e','d') AND ${userSchemas} AND ${notExtensionObject("pg_type", "t")}
 ORDER BY ${projectOrder}, t.typname
 LIMIT $1`, [MAX_STRUCTURE_ITEMS + 1])).map((r): DbUserType => {
      const schemasOf = r[7] as string[], tablesOf = r[8] as string[], cols = r[9] as string[];
      return {
        schema: r[0] as string, name: r[1] as string, kind: r[2] as DbUserType["kind"], values: (r[3] as string[] | null) ?? [],
        baseType: r[4] as string, notNull: r[5] as boolean, checks: (r[6] as string[] | null) ?? [],
        usedBy: cols.map((column, i) => ({ schema: schemasOf[i], table: tablesOf[i], column })),
      };
    });
    const [out, truncated] = bounded(list);
    return { types: out, truncated };
  });
}

export function extensions(db: Db): Promise<DbExtensionList> {
  const scan = (r: Row): DbExtension => ({ name: r[0] as string, version: r[1] as string, schema: r[2] as string, comment: r[3] as string });
  return withCatalog(db, async () => {
    const inst = (await rows(db, `
SELECT e.extname::text, e.extversion, n.nspname::text, coalesce(a.comment, '')
  FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
  LEFT JOIN pg_available_extensions a ON a.name = e.extname
 ORDER BY e.extname LIMIT $1`, [MAX_STRUCTURE_ITEMS + 1])).map(scan);
    const avail = (await rows(db, `
SELECT a.name::text, coalesce(a.default_version, ''), '', coalesce(a.comment, '')
  FROM pg_available_extensions a WHERE a.installed_version IS NULL
 ORDER BY a.name LIMIT $1`, [MAX_STRUCTURE_ITEMS + 1])).map(scan);
    const [i, cutI] = bounded(inst);
    const [a, cutA] = bounded(avail);
    return { installed: i, available: a, truncated: cutI || cutA };
  });
}
