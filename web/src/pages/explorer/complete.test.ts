import { describe, expect, it } from "vitest";
import { EditorState } from "@codemirror/state";
import { CompletionContext } from "@codemirror/autocomplete";
import type { CompletionResult } from "@codemirror/autocomplete";
import { PostgreSQL, sql } from "@codemirror/lang-sql";
import { contextAt, helpLine, sqlCompletion } from "./complete";
import type { DbCatalog, DbCatalogColumn } from "../../api-types";

const col = (name: string, type: string, o: Partial<DbCatalogColumn> = {}): DbCatalogColumn => ({ name, type, nullable: true, default: null, primaryKey: false, ...o });
const cat: DbCatalog = {
  truncated: false,
  schemas: [
    {
      name: "public",
      tables: [
        { name: "commandes", kind: "table", rowsEstimate: 342, columns: [col("id", "bigint", { primaryKey: true, nullable: false }), col("client_id", "bigint", { nullable: false }), col("cree_le", "timestamp with time zone", { nullable: false, default: "now()" }), col("note", "text")] },
        { name: "clients", kind: "table", rowsEstimate: 5, columns: [col("id", "bigint", { primaryKey: true, nullable: false }), col("nom", "text")] },
        { name: "Ma Table", kind: "view", rowsEstimate: -1, columns: [col("Prénom", "text")] },
        { name: "Archives", kind: "table", rowsEstimate: 1, columns: [col("ligne", "text")] },
      ],
    },
    { name: "ventes", tables: [{ name: "factures", kind: "table", rowsEstimate: 9, columns: [col("numero", "text")] }] },
  ],
};

// "|" marks the cursor.
function at(text: string) {
  const pos = text.indexOf("|");
  return { doc: text.slice(0, pos) + text.slice(pos + 1), pos };
}
const kind = (text: string) => {
  const { doc, pos } = at(text);
  return contextAt(doc, pos, cat);
};
const names = (c: ReturnType<typeof kind>) => (c.kind === "tables" ? [] : (c.kind === "columns" ? c.of : c.from).map((r) => r.table.name));

function complete(text: string, explicit = false): CompletionResult | null {
  const { doc, pos } = at(text);
  const state = EditorState.create({ doc, extensions: [sql({ dialect: PostgreSQL })] });
  return sqlCompletion(() => cat)(new CompletionContext(state, pos, explicit)) as CompletionResult | null;
}
const labels = (r: CompletionResult | null) => (r?.options ?? []).map((o) => o.label);

describe("contextAt", () => {
  it("after FROM or JOIN: the tables", () => {
    expect(kind("select * from |").kind).toBe("tables");
    expect(kind("select * from comm|").kind).toBe("tables");
    expect(kind("select * from commandes c join |").kind).toBe("tables");
    expect(kind("SELECT * FROM a, |").kind).toBe("tables");
  });

  it("after alias. or table.: the columns of that table, alias declared after the cursor included", () => {
    expect(kind("select c.| from commandes c")).toMatchObject({ kind: "columns" });
    expect(names(kind("select c.| from commandes c"))).toEqual(["commandes"]);
    expect(names(kind("select cl.n| from commandes c join clients as cl on cl.id = c.client_id"))).toEqual(["clients"]);
    expect(names(kind("select commandes.| from commandes"))).toEqual(["commandes"]);
    expect(names(kind('select t.| from "Ma Table" t'))).toEqual(["Ma Table"]);
    expect(names(kind("select f.| from ventes.factures f"))).toEqual(["factures"]);
  });

  it("an unquoted name is folded to lowercase, as Postgres reads it", () => {
    // archives and ARCHIVES mean "archives", which does not exist; only "Archives" finds the table.
    expect(names(kind("select a.| from archives a"))).toEqual([]);
    expect(names(kind("select a.| from ARCHIVES a"))).toEqual([]);
    expect(names(kind('select a.| from "Archives" a'))).toEqual(["Archives"]);
    // An unquoted COMMANDES does mean commandes.
    expect(names(kind("select c.| from COMMANDES c"))).toEqual(["commandes"]);
    expect(names(kind("select C.| from commandes c"))).toEqual(["commandes"]);
    expect(names(kind("select f.| from VENTES.factures f"))).toEqual(["factures"]);
  });

  it("schema.: the tables of that schema", () => {
    expect(kind("select * from ventes.|")).toEqual({ kind: "tables", schema: "ventes" });
  });

  it("elsewhere: only the FROM tables of the statement, which stops at a semicolon", () => {
    const c = kind("select * from clients; select | from commandes c join clients cl on true; select 1 from ventes.factures");
    expect(c.kind).toBe("any");
    expect(names(c)).toEqual(["commandes", "clients"]);
    expect(names(kind("select |"))).toEqual([]);
  });
});

describe("sqlCompletion", () => {
  it("tables after FROM: public ones without schema, others qualified, names quoted when needed", () => {
    const r = complete("select * from |", true);
    expect(labels(r)).toEqual(expect.arrayContaining(["commandes", "clients", '"Ma Table"', "ventes.factures"]));
    expect(labels(r)).not.toContain("SELECT");
    expect(r!.options.find((o) => o.label === "commandes")).toMatchObject({ detail: "table" });
    expect(r!.options.find((o) => o.label === '"Ma Table"')).toMatchObject({ detail: "view" });
  });

  it("columns after alias: only those of the table, with their type and the help line", () => {
    const r = complete("select * from commandes c where c.c|");
    expect(labels(r)).toEqual(["id", "client_id", "cree_le", "note"]);
    const o = r!.options.find((x) => x.label === "cree_le")!;
    expect(o.detail).toBe("timestamptz");
    expect(o.info).toBe("commandes.cree_le, not null, default now()");
    expect(r!.from).toBe("select * from commandes c where c.".length);
  });

  it("column quoted when needed", () => {
    expect(labels(complete('select t.| from "Ma Table" t'))).toEqual(['"Prénom"']);
  });

  it("elsewhere: columns of the FROM tables first (boost), then the keywords", () => {
    const r = complete("select c| from commandes", true)!;
    const ids = r.options.map((o) => o.label);
    expect(ids).toContain("cree_le");
    expect(ids).toContain("CASE");
    const colBoost = r.options.find((o) => o.label === "cree_le")!.boost ?? 0;
    const kwBoost = r.options.find((o) => o.label === "CASE")!.boost ?? 0;
    expect(colBoost).toBeGreaterThan(kwBoost);
    // The columns of a table outside the FROM are not offered.
    expect(ids).not.toContain("nom");
  });

  it("nothing without a started word, except on request or after a dot", () => {
    expect(complete("select |")).toBeNull();
    expect(complete("select |", true)).not.toBeNull();
    expect(complete("select * from commandes c where c.|")).not.toBeNull();
  });

  it("without a catalog: keywords only", () => {
    const { doc, pos } = at("sel|");
    const state = EditorState.create({ doc, extensions: [sql({ dialect: PostgreSQL })] });
    const r = sqlCompletion(() => null)(new CompletionContext(state, pos, false)) as CompletionResult;
    expect(labels(r)).toContain("SELECT");
  });
});

describe("table info text", () => {
  it("rows estimated: 0, 1 and 2 follow the English plural, unknown shows no count", () => {
    const local: DbCatalog = {
      truncated: false,
      schemas: [{ name: "public", tables: [
        { name: "t0", kind: "table", rowsEstimate: 0, columns: [] },
        { name: "t1", kind: "table", rowsEstimate: 1, columns: [] },
        { name: "t2", kind: "table", rowsEstimate: 2, columns: [] },
        { name: "tu", kind: "table", rowsEstimate: -1, columns: [] },
      ] }],
    };
    const state = EditorState.create({ doc: "select * from ", extensions: [sql({ dialect: PostgreSQL })] });
    const r = sqlCompletion(() => local)(new CompletionContext(state, state.doc.length, true)) as CompletionResult;
    const info = (l: string) => r.options.find((o) => o.label === l)!.info;
    expect(info("t0")).toBe("public.t0, ~0 rows estimated");
    expect(info("t1")).toBe("public.t1, ~1 row estimated");
    expect(info("t2")).toBe("public.t2, ~2 rows estimated");
    expect(info("tu")).toBe("public.tu");
  });
});

describe("helpLine", () => {
  it("qualified name, then not null and default when the catalog gives them", () => {
    expect(helpLine("commandes", col("cree_le", "timestamptz", { nullable: false, default: "now()" }))).toBe("commandes.cree_le, not null, default now()");
    expect(helpLine("commandes", col("note", "text"))).toBe("commandes.note");
    expect(helpLine("commandes", col("id", "bigint", { nullable: false, primaryKey: true }))).toBe("commandes.id, primary key, not null");
  });
});
