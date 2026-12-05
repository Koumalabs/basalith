import { describe, expect, it } from "vitest";
import { autoLayout, CARD_W, cardHeight, edgePath, HEAD_H, ROW_H, tableKey } from "./layout";
import { relations } from "./fixtures";

const pub = relations.tables.filter((t) => t.schema === "public");
const fks = relations.foreignKeys.filter((f) => f.schema === "public");

describe("layout", () => {
  it("a table is to the right of those it references", () => {
    const p = autoLayout(pub, fks);
    const x = (n: string) => p[tableKey("public", n)].x;
    expect(x("clients")).toBeLessThan(x("commandes"));
    expect(x("adresses")).toBeLessThan(x("commandes"));
    expect(x("commandes")).toBeLessThan(x("lignes_commande"));
    expect(x("commandes")).toBeLessThan(x("paiements"));
    expect(x("categories")).toBeLessThan(x("produits"));
    expect(x("produits")).toBeLessThan(x("stocks"));
    // A key to the table itself does not push it.
    expect(x("categories")).toBe(x("clients"));
  });

  it("no card overlaps another", () => {
    const p = autoLayout(pub, fks);
    const boxes = pub.map((t) => ({ ...p[tableKey(t.schema, t.name)], h: cardHeight(t) }));
    for (const [i, a] of boxes.entries()) {
      for (const b of boxes.slice(i + 1)) {
        const apart = a.x + CARD_W <= b.x || b.x + CARD_W <= a.x || a.y + a.h <= b.y || b.y + b.h <= a.y;
        expect(apart).toBe(true);
      }
    }
  });

  it("a loop of keys does not block the arrangement", () => {
    const t = (name: string) => ({ schema: "public", name, rowsEstimate: 0, sizeBytes: 0, columns: [{ name: "id", type: "int", nullable: false, primaryKey: true, enum: false }] });
    const k = (a: string, b: string) => ({ name: `${a}_${b}`, schema: "public", table: a, columns: ["id"], refSchema: "public", refTable: b, refColumns: ["id"], indexed: true, partitioned: false });
    const p = autoLayout([t("a"), t("b")], [k("a", "b"), k("b", "a")]);
    expect(Object.keys(p)).toHaveLength(2);
  });

  it("a line goes from the edge of the source column to the edge of the target column", () => {
    const d = edgePath({ x: 400, y: 100 }, 2, { x: 40, y: 40 }, 0);
    const sy = 100 + HEAD_H + 2 * ROW_H + ROW_H / 2;
    const ty = 40 + HEAD_H + ROW_H / 2;
    expect(d.startsWith(`M400 ${sy} C`)).toBe(true);
    expect(d.endsWith(`${40 + CARD_W} ${ty}`)).toBe(true);
    // Target on the right: from the right edge of the source to the left edge of the target.
    expect(edgePath({ x: 40, y: 0 }, 0, { x: 400, y: 0 }, 0).startsWith(`M${40 + CARD_W} `)).toBe(true);
  });
});
