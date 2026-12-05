import { describe, expect, it } from "vitest";
import { ident, qualified, shortType } from "./sql";

describe("sql", () => {
  it("quotes the identifiers", () => {
    expect(ident("commandes")).toBe('"commandes"');
    expect(ident('a"b')).toBe('"a""b"');
    expect(qualified("Ventes 2026", "Factures")).toBe('"Ventes 2026"."Factures"');
  });
  it("removes the public schema from a qualified type", () => {
    expect(shortType("public.statut")).toBe("statut");
    expect(shortType("ventes.statut")).toBe("ventes.statut");
    expect(shortType("timestamp with time zone")).toBe("timestamp with time zone");
  });
});
