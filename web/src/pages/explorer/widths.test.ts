import { describe, expect, it } from "vitest";
import { initialWidth, isNumericType } from "./widths";

describe("initialWidth", () => {
  it("base by type", () => {
    expect(initialWidth("int4", ["1", "22"], "id")).toBe(90);
    expect(initialWidth("integer", [], "n")).toBe(90);
    expect(initialWidth("boolean", ["true"], "ok")).toBe(90);
    expect(initialWidth("numeric(10,2)", ["343.00"], "prix")).toBe(110);
    expect(initialWidth("uuid", ["0b0f8f9e-5c3c-4c47-9b9e-2f7c6a1d9e11"], "id")).toBe(302);
    expect(initialWidth("timestamp", ["2026-06-05 22:07:23.763"], "date")).toBe(210);
    expect(initialWidth("timestamp(3) without time zone", [], "at")).toBe(210);
    expect(initialWidth("text", ["court"], "nom")).toBe(180);
    expect(initialWidth("jsonb", ["{}"], "meta")).toBe(260);
  });

  it("long text: capped at 420", () => {
    expect(initialWidth("text", ["x".repeat(500)], "note")).toBe(420);
  });

  it("long column name: widens (room for the icon and the chevron included)", () => {
    expect(initialWidth("int4", ["1"], "nombre_de_paiements_en_retard")).toBe(290); // 29 × 7.5 + 32 + 40, rounded
    // A "userId" foreign key in int4: the name fits in full next to the icon and the menu.
    expect(initialWidth("int4", ["2"], "userId")).toBe(117); // 6 × 7.5 + 32 + 40
  });

  it("value longer than the base: widens (7.5 px per character + 32)", () => {
    expect(initialWidth("text", ["a".repeat(30)], "n")).toBe(30 * 7.5 + 32);
  });

  it("NULLs ignored; only the first 50 values count", () => {
    expect(initialWidth("text", [null, null], "n")).toBe(180);
    const sample = [...Array.from({ length: 50 }, () => "a"), "b".repeat(200)];
    expect(initialWidth("text", sample, "n")).toBe(180);
  });

  it("never under 72 px", () => {
    expect(initialWidth("int4", [], "")).toBeGreaterThanOrEqual(72);
  });
});

describe("isNumericType", () => {
  it("integers and numerics, not text", () => {
    for (const t of ["int4", "integer", "bigint", "smallint", "numeric(10,2)", "double precision", "real", "money"]) expect(isNumericType(t)).toBe(true);
    for (const t of ["text", "uuid", "boolean", "integer[]", "timestamp"]) expect(isNumericType(t)).toBe(false);
  });
});
