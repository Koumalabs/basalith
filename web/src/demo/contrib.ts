// The contrib extensions the demo's Postgres offers (Structure > Extensions
// lists them as available, CREATE EXTENSION installs them): a common subset of
// what a Postgres 18 server ships, from PGlite's bundles (a few KB each,
// fetched when a database opens). Imported dynamically, like PGlite itself.
import type { Extension } from "@electric-sql/pglite";

export async function contribExtensions(): Promise<Record<string, Extension>> {
  const mods = await Promise.all([
    import("@electric-sql/pglite/contrib/btree_gin").then((m) => ["btree_gin", m.btree_gin] as const),
    import("@electric-sql/pglite/contrib/btree_gist").then((m) => ["btree_gist", m.btree_gist] as const),
    import("@electric-sql/pglite/contrib/citext").then((m) => ["citext", m.citext] as const),
    import("@electric-sql/pglite/contrib/fuzzystrmatch").then((m) => ["fuzzystrmatch", m.fuzzystrmatch] as const),
    import("@electric-sql/pglite/contrib/hstore").then((m) => ["hstore", m.hstore] as const),
    import("@electric-sql/pglite/contrib/ltree").then((m) => ["ltree", m.ltree] as const),
    import("@electric-sql/pglite/contrib/pg_trgm").then((m) => ["pg_trgm", m.pg_trgm] as const),
    import("@electric-sql/pglite/contrib/tablefunc").then((m) => ["tablefunc", m.tablefunc] as const),
    import("@electric-sql/pglite/contrib/unaccent").then((m) => ["unaccent", m.unaccent] as const),
    import("@electric-sql/pglite/contrib/uuid_ossp").then((m) => ["uuid_ossp", m.uuid_ossp] as const),
  ]);
  return Object.fromEntries(mods);
}
