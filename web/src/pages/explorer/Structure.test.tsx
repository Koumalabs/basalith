import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import Structure, { createTableSql, DDL_HEADER } from "./Structure";
import type { DbStructure } from "../../api-types";
import type { StructureState } from "./useStructure";
import { legacyClasses } from "../../testkit/legacy";

const col = (name: string, type: string, over: Partial<DbStructure["columns"][0]> = {}): DbStructure["columns"][0] => ({
  name, type, nullable: true, default: null, comment: null, identity: "", generated: "", expression: null, ...over,
});
const data: DbStructure = {
  columns: [
    col("id", "integer", { nullable: false, identity: "always" }),
    col("statut", "public.mon_type", { default: "'actif'::mon_type", comment: "<b>état</b>" }),
    col("total", "numeric", { generated: "virtual", expression: "(a + b)" }),
    col("client_id", "integer"),
  ],
  primaryKey: ["id"],
  foreignKeys: [
    { name: "fk_client", columns: ["client_id"], refSchema: "public", refTable: "clients", refColumns: ["id"] },
    { name: "fk_audit", columns: ["id"], refSchema: "audit", refTable: "Order Items", refColumns: ["id"] },
  ],
  kind: "table",
  constraints: [
    { name: "commandes_pkey", type: "primary_key", definition: "PRIMARY KEY (id)" },
    { name: "fk_client", type: "foreign_key", definition: "FOREIGN KEY (client_id) REFERENCES clients(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED" },
    { name: "u_statut", type: "unique", definition: "UNIQUE (statut)" },
    { name: "total_pos", type: "check", definition: "CHECK ((total > 0))" },
  ],
  indexes: [
    { name: "commandes_pkey", definition: "CREATE UNIQUE INDEX commandes_pkey ON public.commandes USING btree (id)", unique: true, primary: true, sizeBytes: 0, scans: 0, backsConstraint: true },
    { name: "u_statut", definition: "CREATE UNIQUE INDEX u_statut ON public.commandes USING btree (statut)", unique: true, primary: false, sizeBytes: 0, scans: 0, backsConstraint: true },
    { name: "commandes_client_idx", definition: "CREATE INDEX commandes_client_idx ON public.commandes USING btree (client_id)", unique: false, primary: false, sizeBytes: 0, scans: 0, backsConstraint: false },
  ],
  checks: [{ name: "total_pos", definition: "CHECK ((total > 0))" }],
};

function Where() {
  return <p data-testid="where">{useLocation().pathname}</p>;
}
const renderStructure = (state: Partial<StructureState> = {}) =>
  render(
    <MemoryRouter initialEntries={["/x"]}>
      <Routes>
        <Route path="/x" element={<Structure project="pilote" schema="public" table="commandes" state={{ data, error: null, reload: () => {}, ...state }} />} />
        <Route path="*" element={null} />
      </Routes>
      <Where />
    </MemoryRouter>,
  );

afterEach(() => vi.unstubAllGlobals());

describe("Structure", () => {
  it("foreign key → opens the target tab", async () => {
    const user = userEvent.setup();
    renderStructure();
    const link = screen.getByRole("link", { name: "clients" });
    expect(link).toHaveAttribute("href", "/projects/pilote/tables/public/clients");
    // Target in another schema: schema shown, identifiers encoded.
    const other = screen.getByRole("link", { name: "audit.Order Items" });
    expect(other).toHaveAttribute("href", "/projects/pilote/tables/audit/Order%20Items");
    await user.click(other);
    expect(screen.getByTestId("where")).toHaveTextContent("/projects/pilote/tables/audit/Order%20Items");
  });

  it("columns: qualified type, default, generated, comment as text", () => {
    renderStructure();
    const row = screen.getByRole("cell", { name: "public.mon_type" }).closest("tr")!;
    expect(within(row).getByText("'actif'::mon_type")).toBeInTheDocument();
    expect(within(row).getByText("<b>état</b>")).toBeInTheDocument(); // text, not HTML
    expect(row.querySelector("b")).toBeNull();
    expect(screen.getByRole("cell", { name: /^generated/ })).toHaveTextContent("generated (virtual): (a + b)");
    expect(screen.getByText("identity (always)")).toBeInTheDocument();
    expect(screen.getByText(/, primary key/)).toBeInTheDocument();
    expect(screen.getByText("CHECK ((total > 0))")).toBeInTheDocument();
  });

  it("Copy SQL copies the definition", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    const user = userEvent.setup();
    renderStructure();
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    await user.click(screen.getByRole("button", { name: "Copy SQL (approximate)" }));
    expect(writeText).toHaveBeenCalledWith(createTableSql(data, "public", "commandes"));
    expect(await screen.findByText("Copied.")).toBeInTheDocument();
    const sql = writeText.mock.calls[0][0] as string;
    expect(sql).toContain('CREATE TABLE "public"."commandes"');
    expect(sql.startsWith(DDL_HEADER)).toBe(true);
    expect(sql.startsWith("-- Rebuilt from the catalog. Not included: sequences (nextval), partitioning, options, privileges, comments. Review before use.\n")).toBe(true);
    expect(sql).toContain('"id" integer GENERATED ALWAYS AS IDENTITY NOT NULL');
    expect(sql).toContain('"total" numeric GENERATED ALWAYS AS ((a + b)) VIRTUAL');
    expect(sql).toContain('CONSTRAINT "fk_client" FOREIGN KEY (client_id) REFERENCES clients(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED');
    expect(sql).toContain('CONSTRAINT "u_statut" UNIQUE (statut)');
    // Only the index without a constraint is recreated separately.
    expect(sql).toContain("CREATE INDEX commandes_client_idx ON public.commandes USING btree (client_id);");
    expect(sql).not.toContain("CREATE UNIQUE INDEX");
  });

  it("view: copy disabled, with the reason", () => {
    renderStructure({ data: { ...data, kind: "view" } });
    expect(screen.getByRole("button", { name: "Copy SQL (approximate)" })).toBeDisabled();
    expect(screen.getByRole("status")).toHaveTextContent(/No CREATE TABLE.*view/);
  });

  it("named tables, column headers", () => {
    renderStructure();
    expect(screen.getByRole("table", { name: "Columns" })).toBeInTheDocument();
    expect(screen.getByRole("table", { name: "Foreign keys" })).toBeInTheDocument();
    expect(screen.getAllByRole("columnheader", { name: "Name" })[0]).toHaveAttribute("scope", "col");
  });

  it("no class from styles.css (tables, PK, copy, error)", async () => {
    const { container, unmount } = renderStructure({ error: "Slow." });
    expect(screen.getByText("PK")).toBeInTheDocument();
    expect(await legacyClasses(container)).toEqual([]);
    unmount();
    const r = renderStructure({ data: null, error: "Boom" });
    expect(await legacyClasses(r.container)).toEqual([]);
  });

  it("error: cause and Retry", async () => {
    const reload = vi.fn();
    const user = userEvent.setup();
    renderStructure({ data: null, error: "schema or table not found", reload });
    expect(screen.getByRole("alert")).toHaveTextContent("schema or table not found");
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(reload).toHaveBeenCalledOnce();
  });
});
