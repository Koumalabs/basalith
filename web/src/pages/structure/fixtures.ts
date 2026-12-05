import type { DbForeignKey, DbFunctionList, DbIndexInfo, DbIndexList, DbTriggerList, DbTypeList, DbExtensionList, DbRelations, DbRelTable } from "../../api-types";

const ix = (o: Partial<DbIndexInfo> & Pick<DbIndexInfo, "table" | "name" | "columns">): DbIndexInfo => ({
  schema: "public",
  method: "btree",
  predicate: null,
  unique: false,
  primary: false,
  backsConstraint: false,
  sizeBytes: 16384,
  scans: 100,
  definition: `CREATE INDEX ${o.name} ON public.${o.table} USING btree (${o.columns.join(", ")})`,
  partitioned: false,
  locked: false,
  // As in Go: same table, same method, same columns and same predicate.
  signature: [o.schema ?? "public", o.table, o.method ?? "btree", o.predicate ?? "", ...o.columns].join("|"),
  ...o,
});

export const fkPaiements: DbForeignKey = {
  name: "paiements_commande_id_fkey", schema: "public", table: "paiements", columns: ["commande_id"],
  refSchema: "public", refTable: "commandes", refColumns: ["id"], indexed: false, partitioned: false,
};

// Twelve indexes, 3.4 MB in total: one never read, one duplicate, and a key without an index.
export const indexList: DbIndexList = {
  statsSince: "2026-11-02T08:00:00Z",
  truncated: false,
  unindexedForeignKeys: [fkPaiements],
  indexes: [
    ix({ table: "commandes", name: "commandes_pkey", columns: ["id"], unique: true, primary: true, backsConstraint: true, sizeBytes: 49152, scans: 1_200_000 }),
    ix({ table: "lignes_commande", name: "lignes_commande_commande_id_idx", columns: ["commande_id"], sizeBytes: 57344, scans: 22410 }),
    ix({ table: "commandes", name: "commandes_client_id_idx", columns: ["client_id"], sizeBytes: 32768, scans: 9804 }),
    ix({ table: "clients", name: "clients_email_key", columns: ["email"], unique: true, backsConstraint: true, scans: 3120 }),
    ix({ table: "stocks", name: "stocks_pkey", columns: ["produit_id"], unique: true, primary: true, backsConstraint: true, scans: 48210 }),
    ix({ table: "stocks", name: "stocks_produit_id_idx", columns: ["produit_id"], scans: 0 }),
    ix({ table: "produits", name: "produits_nom_trgm_idx", columns: ["nom gin_trgm_ops"], method: "gin", sizeBytes: 1_992_294, scans: 0 }),
    ix({ table: "paiements", name: "paiements_pkey", columns: ["id"], unique: true, primary: true, backsConstraint: true, sizeBytes: 24576, scans: 2960 }),
    ix({ table: "adresses", name: "adresses_client_id_idx", columns: ["client_id"], scans: 1405 }),
    ix({ table: "produits", name: "produits_categorie_id_idx", columns: ["categorie_id"], scans: 812 }),
    ix({ table: "clients", name: "clients_pkey", columns: ["id"], unique: true, primary: true, backsConstraint: true, scans: 5000, sizeBytes: 1_350_000 }),
    ix({ schema: "ventes", table: "factures", name: "factures_pkey", columns: ["id"], unique: true, primary: true, backsConstraint: true, scans: 40, sizeBytes: 16384 }),
  ],
};

const fn = (o: Partial<import("../../api-types").DbFunction> & { name: string }) => ({
  schema: "public", arguments: "", result: "trigger", language: "plpgsql", kind: "function" as const,
  volatility: "volatile" as const, securityDefiner: false,
  definition: `CREATE OR REPLACE FUNCTION public.${o.name}()\n RETURNS trigger\n LANGUAGE plpgsql\nAS $function$ BEGIN RETURN NEW; END $function$\n`,
  key: `${o.schema ?? "public"}.${o.name}(${(o.arguments ?? "").split(", ").filter(Boolean).map((a) => a.split(" ").slice(-1)[0]).join(", ")})`, ...o,
});

export const functionList: DbFunctionList = {
  truncated: false,
  functions: [
    fn({ name: "payer", arguments: "commande bigint, montant numeric", result: "boolean", volatility: "stable", securityDefiner: true,
      definition: "CREATE OR REPLACE FUNCTION public.payer(commande bigint, montant numeric)\n RETURNS boolean\n LANGUAGE plpgsql\n STABLE SECURITY DEFINER\nAS $function$ BEGIN RETURN montant > 0; END $function$\n" }),
    fn({ name: "touche_maj" }),
    fn({ name: "trace_stock" }),
    fn({ name: "purger", kind: "procedure", result: "", language: "sql" }),
    fn({ schema: "ventes", name: "total", arguments: "f integer", result: "numeric", language: "sql", volatility: "immutable" }),
  ],
};

const tr = (o: Partial<import("../../api-types").DbTrigger> & { name: string; table: string }) => ({
  schema: "public", timing: "BEFORE" as const, events: ["UPDATE" as const], forEach: "ROW" as const,
  functionSchema: "public", functionName: "touche_maj", enabled: true, replicaOnly: false,
  functionKey: `${o.functionSchema ?? "public"}.${o.functionName ?? "touche_maj"}()`,
  definition: `CREATE TRIGGER ${o.name} BEFORE UPDATE ON public.${o.table} FOR EACH ROW EXECUTE FUNCTION touche_maj()`, ...o,
});

export const triggerList: DbTriggerList = {
  truncated: false,
  triggers: [
    tr({ name: "commandes_maj", table: "commandes", events: ["INSERT", "UPDATE"] }),
    tr({ name: "stocks_trace", table: "stocks", timing: "AFTER", events: ["UPDATE"], forEach: "STATEMENT", functionName: "trace_stock", enabled: false }),
    tr({ name: "produits_maj", table: "produits" }),
  ],
};

export const typeList: DbTypeList = {
  truncated: false,
  types: [
    { schema: "public", name: "statut_commande", kind: "enum", values: ["brouillon", "ouverte", "l'expédiée"], baseType: "", notNull: false, checks: [],
      usedBy: [{ schema: "public", table: "commandes", column: "statut" }, { schema: "ventes", table: "factures", column: "statut" }] },
    { schema: "public", name: "courriel", kind: "domain", values: [], baseType: "text", notNull: true, checks: ["CHECK ((VALUE ~~ '%@%'::text))"], usedBy: [] },
  ],
};

export const extensionList: DbExtensionList = {
  truncated: false,
  installed: [
    { name: "pg_stat_statements", version: "1.11", schema: "public", comment: "track planning and execution statistics of all SQL statements executed" },
    { name: "pg_trgm", version: "1.6", schema: "public", comment: "text similarity measurement and index searching based on trigrams" },
    { name: "plpgsql", version: "1.0", schema: "pg_catalog", comment: "PL/pgSQL procedural language" },
  ],
  available: [
    { name: "pgcrypto", version: "1.3", schema: "", comment: "cryptographic functions" },
    { name: "uuid-ossp", version: "1.1", schema: "", comment: "generate universally unique identifiers (UUIDs)" },
  ],
};

const col = (name: string, type: string, o: Partial<import("../../api-types").DbRelColumn> = {}) => ({ name, type, nullable: false, primaryKey: false, enum: false, ...o });
const table = (name: string, rows: number, columns: ReturnType<typeof col>[], schema = "public"): DbRelTable => ({ schema, name, rowsEstimate: rows, sizeBytes: 98304, columns });
const fk = (table: string, column: string, refTable: string, indexed = true, schema = "public") => ({
  name: `${table}_${column}_fkey`, schema, table, columns: [column], refSchema: "public", refTable, refColumns: [refTable === "stocks" ? "produit_id" : "id"], indexed, partitioned: false,
});

// Eight tables and eight relations (the "Schema on a plan" mockup).
export const relations: DbRelations = {
  truncated: false,
  tables: [
    table("adresses", 7, [col("id", "bigint", { primaryKey: true }), col("client_id", "bigint"), col("ligne1", "text"), col("ville", "text"), col("code_postal", "text")]),
    table("categories", 6, [col("id", "bigint", { primaryKey: true }), col("nom", "text"), col("parent_id", "bigint", { nullable: true })]),
    table("clients", 5, [col("id", "bigint", { primaryKey: true }), col("email", "text"), col("nom", "text"), col("telephone", "text", { nullable: true }), col("cree_le", "timestamp with time zone")]),
    table("commandes", 342, [col("id", "bigint", { primaryKey: true }), col("client_id", "bigint"), col("adresse_id", "bigint"), col("total", "numeric"), col("statut", "public.statut_commande", { enum: true }), col("cree_le", "timestamp with time zone")]),
    table("lignes_commande", 891, [col("id", "bigint", { primaryKey: true }), col("commande_id", "bigint"), col("produit_id", "bigint"), col("quantite", "integer"), col("prix_unitaire", "numeric")]),
    table("paiements", 318, [col("id", "bigint", { primaryKey: true }), col("commande_id", "bigint"), col("montant", "numeric"), col("moyen", "public.moyen_paiement", { enum: true }), col("regle_le", "timestamp with time zone", { nullable: true })]),
    table("produits", 48, [col("id", "bigint", { primaryKey: true }), col("categorie_id", "bigint"), col("nom", "text"), col("prix", "numeric"), col("actif", "boolean")]),
    table("stocks", 48, [col("produit_id", "bigint", { primaryKey: true }), col("quantite", "integer"), col("mis_a_jour", "timestamp with time zone")]),
    table("factures", 300, [col("id", "integer", { primaryKey: true }), col("commande_id", "bigint")], "ventes"),
  ],
  foreignKeys: [
    fk("adresses", "client_id", "clients"),
    fk("categories", "parent_id", "categories"),
    fk("commandes", "client_id", "clients"),
    fk("commandes", "adresse_id", "adresses"),
    fk("lignes_commande", "commande_id", "commandes"),
    fk("lignes_commande", "produit_id", "produits"),
    fk("paiements", "commande_id", "commandes", false),
    fk("produits", "categorie_id", "categories"),
    fk("stocks", "produit_id", "produits"),
    fk("factures", "commande_id", "commandes", true, "ventes"),
  ],
};
