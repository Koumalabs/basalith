import { describe, expect, it } from "vitest";
import { findings, usage } from "./findings";
import { indexList } from "./fixtures";
import type { DbIndexList } from "../../api-types";

const now = new Date("2026-11-17T08:00:00Z");
const byName = (n: string) => indexList.indexes.find((i) => i.name === n)!;

describe("findings", () => {
  it("three findings: unused, duplicate, key without an index", () => {
    const f = findings(indexList, now);
    expect(f.map((x) => [x.kind, x.target])).toEqual([
      ["unused", "produits_nom_trgm_idx"],
      ["duplicate", "stocks_produit_id_idx"],
      ["fk", "paiements.commande_id"],
    ]);
    expect(f[0].title).toBe("An index never read");
    expect(f[0].text).toBe("1.9 MB, no read since Nov 2; unless it is recent, no query uses it.");
    expect(f[0].sql).toBe('DROP INDEX CONCURRENTLY "public"."produits_nom_trgm_idx";');
    expect(f[1].title).toBe("A duplicate index");
    expect(f[1].text).toBe("covers the same column as the primary key of stocks.");
    expect(f[1].sql).toBe('DROP INDEX CONCURRENTLY "public"."stocks_produit_id_idx";');
    expect(f[2].title).toBe("A foreign key without an index");
    expect(f[2].text).toBe("each delete in commandes scans all of paiements.");
    expect(f[2].sql).toBe('CREATE INDEX CONCURRENTLY ON "public"."paiements" ("commande_id");');
  });

  it("unused: not before 7 days of statistics, nor for a unique or constraint index", () => {
    expect(findings({ ...indexList, statsSince: "2026-11-14T08:00:00Z" }, now).map((x) => x.kind)).not.toContain("unused");
    const list: DbIndexList = { ...indexList, unindexedForeignKeys: [], indexes: [{ ...byName("clients_email_key"), scans: 0 }, { ...byName("produits_categorie_id_idx"), scans: 0, backsConstraint: true }] };
    expect(findings(list, now)).toEqual([]);
  });

  it("duplicate: same signature (computed by Go) only; two unique ones make no finding", () => {
    const a = byName("stocks_pkey");
    const b = { ...byName("stocks_produit_id_idx"), scans: 7 };
    const base = { ...indexList, unindexedForeignKeys: [] };
    // Same displayed columns, but text_pattern_ops, INCLUDE or DESC: different signature.
    expect(findings({ ...base, indexes: [a, { ...b, signature: `${b.signature}|text_pattern_ops` }] }, now)).toEqual([]);
    expect(findings({ ...base, indexes: [a, { ...b, signature: `${b.signature}|include` }] }, now)).toEqual([]);
    expect(findings({ ...base, indexes: [a, { ...b, unique: true, backsConstraint: true }] }, now)).toEqual([]);
    // Two non-unique ones: the least read is named, only once.
    const c = { ...b, name: "stocks_bis_idx", scans: 5 };
    const d = { ...b, scans: 9 };
    const f = findings({ ...base, indexes: [c, d] }, now);
    expect(f.map((x) => x.target)).toEqual(["stocks_bis_idx"]);
    expect(f[0].text).toBe("covers the same column as stocks_produit_id_idx.");
  });

  it("identifiers quoted in the SQL", () => {
    const list: DbIndexList = {
      ...indexList,
      indexes: [],
      unindexedForeignKeys: [{ name: "k", schema: "Ventes", table: 'a"b', columns: ["x", "Y"], refSchema: "Ventes", refTable: "c", refColumns: ["id", "id2"], indexed: false, partitioned: false }],
    };
    expect(findings(list, now)[0].sql).toBe('CREATE INDEX CONCURRENTLY ON "Ventes"."a""b" ("x", "Y");');
    expect(findings(list, now)[0].text).toBe("each delete in Ventes.c scans all of Ventes.a\"b.");
  });

  it("partitioned table: SQL without CONCURRENTLY, with the lock said in a comment", () => {
    const part = { ...byName("produits_nom_trgm_idx"), partitioned: true };
    const fk = { ...indexList.unindexedForeignKeys[0], partitioned: true };
    const f = findings({ ...indexList, indexes: [part], unindexedForeignKeys: [fk] }, now);
    expect(f[0].sql).toBe(
      '-- Partitioned table: DROP INDEX CONCURRENTLY is not possible there; this drop takes an\n-- ACCESS EXCLUSIVE lock on the table and its partitions (reads and writes wait).\nDROP INDEX "public"."produits_nom_trgm_idx";',
    );
    expect(f[1].sql).toBe(
      '-- Partitioned table: CREATE INDEX CONCURRENTLY is not possible there; the build blocks\n-- writes on the table and its partitions until it ends.\nCREATE INDEX ON "public"."paiements" ("commande_id");',
    );
  });

  it("outside public, the target names the schema; size unknown for a locked index", () => {
    const v = { ...byName("produits_nom_trgm_idx"), schema: "ventes", sizeBytes: null };
    const f = findings({ ...indexList, indexes: [v], unindexedForeignKeys: [] }, now);
    expect(f[0].target).toBe("ventes.produits_nom_trgm_idx");
    expect(f[0].text).toMatch(/^size unknown, no read since Nov 2/);
  });

  it("usage of an index", () => {
    const f = findings(indexList, now);
    expect(usage(byName("commandes_pkey"), f)).toBe("primary key");
    expect(usage(byName("clients_email_key"), f)).toBe("unique constraint");
    expect(usage(byName("stocks_produit_id_idx"), f)).toBe("duplicate");
    expect(usage(byName("produits_nom_trgm_idx"), f)).toBe("never read");
    expect(usage(byName("commandes_client_id_idx"), f)).toBe("");
  });
});
