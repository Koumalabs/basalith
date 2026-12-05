import { afterEach, describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import TypesPage, { typeSql } from "./TypesPage";
import ExtensionsPage from "./ExtensionsPage";
import { extensionList, typeList } from "./fixtures";
import { mockDb, renderPage, where } from "./testkit";
import { legacyClasses } from "../../testkit/legacy";

afterEach(() => vi.unstubAllGlobals());
const rowsOf = (name: string) => within(screen.getByRole("table", { name })).getAllByRole("row").slice(1);

describe("TypesPage", () => {
  const open = () => renderPage("/projects/boutique/structure/types", "/projects/:name/structure/types", <TypesPage />);

  it("rebuilt SQL, values and identifiers quoted", () => {
    expect(typeSql(typeList.types[0])).toBe(`CREATE TYPE "public"."statut_commande" AS ENUM ('brouillon', 'ouverte', 'l''expédiée');`);
    expect(typeSql(typeList.types[1])).toBe(`CREATE DOMAIN "public"."courriel" AS text NOT NULL CHECK ((VALUE ~~ '%@%'::text));`);
  });

  it("sentence, unused type at the top, kind, values, columns as links, pane", async () => {
    mockDb({ types: typeList });
    const user = userEvent.setup();
    const { container } = open();
    expect(await screen.findByText("2 types: 1 enum, 1 domain.")).toBeInTheDocument();
    expect(screen.getByRole("list", { name: "To review" })).toHaveTextContent("courriel: no column uses it.");
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Type", "Kind", "Values", "Columns"]);
    const [enumRow, domainRow] = rowsOf("Types");
    expect(enumRow).toHaveTextContent("enum");
    expect(enumRow).toHaveTextContent("brouillon, ouverte, l'expédiée");
    expect(within(enumRow).getByRole("link", { name: "commandes.statut" })).toHaveAttribute("href", "/projects/boutique/tables/public/commandes");
    expect(within(enumRow).getByRole("link", { name: "ventes.factures.statut" })).toHaveAttribute("href", "/projects/boutique/tables/ventes/factures");
    expect(domainRow).toHaveTextContent("domain");
    expect(domainRow).toHaveTextContent("text, NOT NULL, CHECK ((VALUE ~~ '%@%'::text))");
    expect(domainRow).toHaveTextContent("none");
    await user.click(within(enumRow).getByRole("button", { name: "statut_commande" }));
    expect(screen.getByRole("complementary", { name: "Definition of statut_commande" })).toHaveTextContent("AS ENUM");
    expect(await legacyClasses(container)).toEqual([]);
  });
});

describe("ExtensionsPage", () => {
  const open = () => renderPage("/projects/boutique/structure/extensions", "/projects/:name/structure/extensions", <ExtensionsPage />);

  it("installed first, then available with their query", async () => {
    const f = mockDb({ extensions: extensionList });
    const user = userEvent.setup();
    open();
    expect(await screen.findByText("3 extensions installed, 2 available on the server.")).toBeInTheDocument();
    const tables = screen.getAllByRole("table");
    expect(tables.map((t) => t.getAttribute("aria-label"))).toEqual(["Installed", "Available"]);
    expect(rowsOf("Installed").map((r) => r.querySelector("td")!.textContent)).toEqual(["pg_stat_statements", "pg_trgm", "plpgsql"]);
    expect(rowsOf("Installed")[1]).toHaveTextContent("1.6");
    const uuid = rowsOf("Available")[1];
    await user.click(within(uuid).getByRole("button", { name: "View query" }));
    expect(where()).toBe('/projects/boutique/sql|{"basalithSql":"CREATE EXTENSION IF NOT EXISTS \\"uuid-ossp\\";"}');
    expect(f).toHaveBeenCalledTimes(1);
  });

  it("the search filters both lists", async () => {
    mockDb({ extensions: extensionList });
    const user = userEvent.setup();
    open();
    await screen.findByRole("table", { name: "Installed" });
    await user.type(screen.getByRole("searchbox", { name: "Search for an extension" }), "crypto");
    expect(screen.queryByRole("table", { name: "Installed" })).toBeNull();
    expect(rowsOf("Available")).toHaveLength(1);
  });
});
