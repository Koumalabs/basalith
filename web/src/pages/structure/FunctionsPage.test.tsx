import { afterEach, describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import FunctionsPage from "./FunctionsPage";
import TriggersPage from "./TriggersPage";
import { functionList, triggerList } from "./fixtures";
import { mockDb, renderPage, where } from "./testkit";
import { legacyClasses } from "../../testkit/legacy";

afterEach(() => vi.unstubAllGlobals());

const rowsOf = (name: string) => within(screen.getByRole("table", { name })).getAllByRole("row").slice(1);

describe("FunctionsPage", () => {
  const open = (path = "/projects/boutique/structure/functions") =>
    renderPage(path, "/projects/:name/structure/functions", <FunctionsPage />);

  it("sentence, definer at the top, table", async () => {
    const f = mockDb({ functions: functionList });
    const { container } = open();
    expect(await screen.findByText("5 functions, including 1 that runs with the privileges of its owner.")).toBeInTheDocument();
    const att = screen.getByRole("list", { name: "To review" });
    expect(att).toHaveTextContent("payer(commande bigint, montant numeric): runs with the privileges of its owner; check who can call it.");
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Signature", "Result", "Language", "Security", "Volatility"]);
    const rows = rowsOf("Functions");
    expect(rows).toHaveLength(4);
    const payer = rows.find((r) => r.textContent!.startsWith("payer("))!;
    expect(within(payer).getByText("definer")).toHaveClass("text-warn");
    expect(payer).toHaveTextContent("stable");
    expect(rows.find((r) => r.textContent!.startsWith("purger("))).toHaveTextContent("procedure");
    expect(f).toHaveBeenCalledTimes(1);
    expect(await legacyClasses(container)).toEqual([]);
  });

  it("search, schema, and definition pane on click", async () => {
    mockDb({ functions: functionList });
    const user = userEvent.setup();
    open();
    await screen.findByRole("table", { name: "Functions" });
    await user.type(screen.getByRole("searchbox", { name: "Search for a function" }), "trace");
    expect(rowsOf("Functions")).toHaveLength(1);
    await user.clear(screen.getByRole("searchbox", { name: "Search for a function" }));
    await user.click(screen.getByRole("button", { name: "ventes" }));
    expect(rowsOf("Functions").map((r) => r.textContent)).toEqual([expect.stringMatching(/^total\(f integer\)/)]);
    await user.click(screen.getByRole("button", { name: "public" }));
    await user.click(screen.getByRole("button", { name: "payer(commande bigint, montant numeric)" }));
    const pane = screen.getByRole("complementary", { name: "Definition of payer" });
    expect(pane).toHaveTextContent("STABLE SECURITY DEFINER");
    expect(new URLSearchParams(where().split("|")[0].split("?")[1]).get("f")).toBe("public.payer(bigint, numeric)");
  });

  it("?f=public.touche_maj() opens the pane of that function", async () => {
    mockDb({ functions: functionList });
    open("/projects/boutique/structure/functions?f=public.touche_maj()");
    expect(await screen.findByRole("complementary", { name: "Definition of touche_maj" })).toBeInTheDocument();
  });
});

describe("FunctionsPage, overloads", () => {
  it("two definer overloads: two findings, each with its pane and its address", async () => {
    const p = (args: string, types: string) => ({
      ...functionList.functions[0], key: `public.payer(${types})`, arguments: args,
      definition: `CREATE OR REPLACE FUNCTION public.payer(${args}) -- ${types}`,
    });
    mockDb({ functions: { truncated: false, functions: [p("n integer", "integer"), p("n integer, devise text", "integer, text")] } });
    const user = userEvent.setup();
    renderPage("/projects/boutique/structure/functions", "/projects/:name/structure/functions", <FunctionsPage />);
    const att = await screen.findByRole("list", { name: "To review" });
    expect(within(att).getAllByRole("listitem")).toHaveLength(2);
    await user.click(screen.getByRole("button", { name: "payer(n integer, devise text)" }));
    expect(screen.getByRole("complementary", { name: "Definition of payer" })).toHaveTextContent("-- integer, text");
    expect(screen.getByRole("button", { name: "payer(n integer)" })).toHaveAttribute("aria-pressed", "false");
    expect(new URLSearchParams(where().split("|")[0].split("?")[1]).get("f")).toBe("public.payer(integer, text)");
  });
});

describe("TriggersPage", () => {
  const open = () => renderPage("/projects/boutique/structure/triggers", "/projects/:name/structure/triggers", <TriggersPage />);

  it("sentence, disabled at the top, table and link to the function", async () => {
    mockDb({ triggers: triggerList });
    const user = userEvent.setup();
    open();
    expect(await screen.findByText("3 triggers, including 1 disabled.")).toBeInTheDocument();
    expect(screen.getByRole("list", { name: "To review" })).toHaveTextContent("stocks_trace: disabled on stocks, it no longer runs.");
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Trigger", "Table", "When", "For each", "Function", "State"]);
    const row = rowsOf("Triggers").find((r) => r.textContent!.startsWith("commandes_maj"))!;
    expect(row).toHaveTextContent("BEFORE INSERT OR UPDATE");
    expect(row).toHaveTextContent("row");
    expect(row).toHaveTextContent("enabled");
    const off = rowsOf("Triggers").find((r) => r.textContent!.startsWith("stocks_trace"))!;
    expect(within(off).getByText("disabled")).toHaveClass("text-warn");
    expect(off).toHaveTextContent("statement");
    await user.click(within(row).getByRole("button", { name: "commandes_maj" }));
    expect(screen.getByRole("complementary", { name: "Definition of commandes_maj" })).toHaveTextContent("CREATE TRIGGER commandes_maj");
    await user.click(within(row).getByRole("link", { name: "touche_maj" }));
    expect(where()).toBe("/projects/boutique/structure/functions?f=public.touche_maj()|null");
  });

  it("replica trigger: \"replica only\", not a disabling finding", async () => {
    const rep = { ...triggerList.triggers[0], name: "commandes_rep", enabled: false, replicaOnly: true };
    mockDb({ triggers: { truncated: false, triggers: [rep] } });
    open();
    expect(await screen.findByText("1 trigger, including 1 on replica only.")).toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "To review" })).toBeNull();
    expect(rowsOf("Triggers")[0]).toHaveTextContent("replica only");
  });
});
