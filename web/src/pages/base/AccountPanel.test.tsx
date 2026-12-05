import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import AccountPanel from "./AccountPanel";
import { legacyClasses } from "../../testkit/legacy";
import { ACCOUNTS, TABLES, bodyOf, calls, cred, json, mockAccounts } from "./accounts.fixtures";

function renderCreate() {
  const onChanged = vi.fn();
  const onClose = vi.fn();
  render(<AccountPanel base="boutique" tables={TABLES} mode="create" onChanged={onChanged} onClose={onClose} />);
  return { onChanged, onClose, panel: screen.getByRole("dialog", { name: "New account" }) };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Account creation panel", () => {
  it("name: rule ^[a-z][a-z0-9_]{0,20}$, role prefix in the field, \"Create\" disabled while it is invalid", async () => {
    mockAccounts();
    const user = userEvent.setup();
    const { panel } = renderCreate();
    const name = within(panel).getByLabelText("Account name");
    const create = within(panel).getByRole("button", { name: "Create" });
    expect(create).toBeDisabled();
    expect(within(panel).getByTestId("role-prefix")).toHaveTextContent(/^boutique\.$/);

    for (const bad of ["1outil", "Outil", "outil-2", "a".repeat(22), "_x"]) {
      await user.clear(name);
      await user.type(name, bad);
      expect(create, bad).toBeDisabled();
      expect(within(panel).getByText(/Invalid name/), bad).toBeInTheDocument();
    }
    for (const good of ["a", "outil_2", "a".repeat(21)]) {
      await user.clear(name);
      await user.type(name, good);
      expect(create, good).toBeEnabled();
      expect(within(panel).queryByText(/Invalid name/)).toBeNull();
    }
  });

  it("three roles as radio segments (Read-only by default), help of the chosen role only, limit from 1 to 20, 2 by default", async () => {
    mockAccounts();
    const user = userEvent.setup();
    const { panel } = renderCreate();
    const group = within(panel).getByRole("radiogroup", { name: "Role" });
    expect(within(group).getAllByRole("radio").map((r) => r.getAttribute("aria-label")))
      .toEqual(["Read-only", "Read and write data", "Custom"]);
    expect(within(group).getAllByRole("radio").map((r) => r.closest("label")?.textContent))
      .toEqual(["Read-only", "Read and write", "Custom"]);
    expect(within(group).getByRole("radio", { name: /Read-only/ })).toBeChecked();
    expect(group).toHaveAccessibleDescription("Read all tables and views, including ones created later.");
    await user.click(within(group).getByRole("radio", { name: "Custom" }));
    expect(group).toHaveAccessibleDescription("Table by table, four privileges to choose from. A table created later is not included.");
    expect(within(panel).queryByText(/Read all tables/)).toBeNull();
    await user.click(within(group).getByRole("radio", { name: "Read-only" }));
    await user.type(within(panel).getByLabelText("Account name"), "outil");
    const limit = within(panel).getByLabelText("Connection limit");
    expect(limit).toHaveValue(2);
    const create = within(panel).getByRole("button", { name: "Create" });
    for (const [v, ok] of [["0", false], ["21", false], ["1", true], ["20", true], ["", false], ["2.5", false]] as const) {
      await user.clear(limit);
      if (v) await user.type(limit, v);
      if (ok) expect(create, v).toBeEnabled();
      else expect(create, v).toBeDisabled();
    }
  });

  it("Custom: tables grouped by schema, four boxes per table, one \"all\" box per schema and per privilege", async () => {
    const f = mockAccounts();
    const user = userEvent.setup();
    const { panel, onChanged } = renderCreate();
    await user.type(within(panel).getByLabelText("Account name"), "outil");
    expect(within(panel).queryByRole("group", { name: "Schema public" })).toBeNull();
    await user.click(within(panel).getByRole("radio", { name: /Custom/ }));
    const pub = within(panel).getByRole("group", { name: "Schema public" });
    const ventes = within(panel).getByRole("group", { name: "Schema ventes" });
    for (const t of ["clients", "commandes"]) for (const r of ["Read", "Add", "Edit", "Delete"])
      expect(within(pub).getByRole("checkbox", { name: `${r} public.${t}` })).not.toBeChecked();
    expect(within(ventes).getAllByRole("checkbox")).toHaveLength(4 + 4);

    // No box ticked: invalid spec.
    const create = within(panel).getByRole("button", { name: "Create" });
    expect(create).toBeDisabled();
    expect(within(panel).getByText("Tick at least one privilege on a table.")).toBeInTheDocument();

    const allRead = within(pub).getByRole("checkbox", { name: "Read: all tables in public" });
    await user.click(allRead);
    expect(within(pub).getByRole("checkbox", { name: "Read public.clients" })).toBeChecked();
    expect(within(pub).getByRole("checkbox", { name: "Read public.commandes" })).toBeChecked();
    expect(within(ventes).getByRole("checkbox", { name: "Read ventes.factures" })).not.toBeChecked();
    expect(allRead).toBeChecked();
    expect(create).toBeEnabled();
    expect(within(panel).getByText("2 of 3 tables · 2 privileges")).toBeInTheDocument();
    expect(within(panel).queryByText("Tick at least one privilege on a table.")).toBeNull();

    // A single table: the "all" box is half ticked.
    await user.click(within(pub).getByRole("checkbox", { name: "Read public.commandes" }));
    expect((allRead as HTMLInputElement).indeterminate).toBe(true);
    expect(allRead).not.toBeChecked();
    expect(allRead).toHaveAccessibleDescription("1 of 2 tables");
    // IDs taken from the position of the group, not from the schema name.
    expect(allRead.getAttribute("aria-describedby")).not.toContain("public");
    await user.click(allRead);
    expect(within(pub).getByRole("checkbox", { name: "Read public.commandes" })).toBeChecked();
    await user.click(allRead);
    expect(within(pub).getByRole("checkbox", { name: "Read public.clients" })).not.toBeChecked();

    await user.click(within(pub).getByRole("checkbox", { name: "Add public.commandes" }));
    await user.click(within(ventes).getByRole("checkbox", { name: "Delete: all tables in ventes" }));
    await user.click(create);
    await screen.findByRole("dialog", { name: "Credentials for boutique.outil" });
    expect(bodyOf(calls(f, "POST", "/accounts")[0])).toEqual({
      name: "outil",
      preset: "custom",
      connLimit: 2,
      tables: [
        { schema: "public", table: "commandes", select: false, insert: true, update: false, delete: false },
        { schema: "ventes", table: "factures", select: false, insert: false, update: false, delete: true },
      ],
    });
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("Custom: English plurals of the table and privilege counts (0, 1, 2)", async () => {
    mockAccounts();
    const user = userEvent.setup();
    render(<AccountPanel base="boutique" tables={[{ schema: "public", table: "clients" }]} mode="create" onChanged={() => {}} onClose={() => {}} />);
    await user.click(screen.getByRole("radio", { name: /Custom/ }));
    const all = screen.getByRole("checkbox", { name: "Read: all tables in public" });
    expect(all).toHaveAccessibleDescription("0 of 1 table");
    await user.click(all);
    expect(all).toHaveAccessibleDescription("1 of 1 table");
    expect(screen.getByText("1 of 1 table · 1 privilege")).toBeInTheDocument();
    await user.click(screen.getByRole("checkbox", { name: "Add public.clients" }));
    expect(screen.getByText("1 of 1 table · 2 privileges")).toBeInTheDocument();
  });

  it("Custom: plural of the tables in the \"all\" box description (0 and 2 tables)", async () => {
    mockAccounts();
    const user = userEvent.setup();
    const two = [{ schema: "public", table: "clients" }, { schema: "public", table: "commandes" }];
    render(<AccountPanel base="boutique" tables={two} mode="create" onChanged={() => {}} onClose={() => {}} />);
    await user.click(screen.getByRole("radio", { name: /Custom/ }));
    const all = screen.getByRole("checkbox", { name: "Read: all tables in public" });
    expect(all).toHaveAccessibleDescription("0 of 2 tables");
    await user.click(all);
    expect(all).toHaveAccessibleDescription("2 of 2 tables");
    expect(screen.getByText("2 of 2 tables · 2 privileges")).toBeInTheDocument();
  });

  it("database without a table: Custom says so", async () => {
    mockAccounts();
    const user = userEvent.setup();
    render(<AccountPanel base="boutique" tables={[]} mode="create" onChanged={() => {}} onClose={() => {}} />);
    await user.click(screen.getByRole("radio", { name: /Custom/ }));
    expect(screen.getByText("No tables in this database yet.")).toBeInTheDocument();
  });

  it("a single POST, even on double click", async () => {
    let release: (r: Response) => void = () => {};
    const f = mockAccounts((_u, i) => (i?.method === "POST" ? new Promise<Response>((r) => { release = r; }) : undefined));
    const user = userEvent.setup();
    const { panel } = renderCreate();
    await user.type(within(panel).getByLabelText("Account name"), "outil");
    const create = within(panel).getByRole("button", { name: "Create" });
    await user.dblClick(create);
    await user.keyboard("{Enter}");
    expect(calls(f, "POST")).toHaveLength(1);
    expect(create).toBeDisabled();
    release(json(201, { credentials: cred("boutique.outil") }));
    await screen.findByRole("dialog", { name: "Credentials for boutique.outil" });
    expect(calls(f, "POST")).toHaveLength(1);
  });

  it("API refusal: its message; the panel stays open", async () => {
    mockAccounts((_u, i) => (i?.method === "POST" ? json(409, { error: { code: "account_exists", message: "the account already exists: a role \"boutique.outil\" already exists" } }) : undefined));
    const user = userEvent.setup();
    const { panel, onChanged, onClose } = renderCreate();
    await user.type(within(panel).getByLabelText("Account name"), "outil");
    await user.click(within(panel).getByRole("button", { name: "Create" }));
    expect(await within(panel).findByRole("alert")).toHaveTextContent("the account already exists: a role \"boutique.outil\" already exists");
    expect(within(panel).queryByRole("button", { name: "Retry" })).toBeNull();
    expect(onChanged).toHaveBeenCalledTimes(1);
    expect(onClose).not.toHaveBeenCalled();
    expect(within(panel).getByRole("button", { name: "Create" })).toBeEnabled();
  });

  it("Escape or Cancel closes the form without confirmation", async () => {
    mockAccounts();
    const user = userEvent.setup();
    const { onClose } = renderCreate();
    await user.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledTimes(1);
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalledTimes(2);
  });
});

describe("Account panel, design system", () => {
  it("creation, edit (account changed by hand) and regeneration: no styles.css class", async () => {
    mockAccounts();
    const user = userEvent.setup();
    const { panel } = renderCreate();
    await user.type(within(panel).getByLabelText("Account name"), "1");
    await user.click(within(panel).getByRole("radio", { name: /Custom/ }));
    expect(within(panel).getByText(/Invalid name/)).toBeInTheDocument();
    expect(await legacyClasses(document.body)).toEqual([]);
    cleanup();
    const bricole = ACCOUNTS.find((a) => a.name === "bricole")!;
    render(<AccountPanel base="boutique" tables={TABLES} mode="edit" account={bricole} onChanged={() => {}} onClose={() => {}} />);
    expect(screen.getByRole("dialog", { name: "Edit boutique.bricole" })).toHaveTextContent("Changed outside the console");
    expect(await legacyClasses(document.body)).toEqual([]);
    cleanup();
    render(<AccountPanel base="boutique" tables={TABLES} mode="reset" account={bricole} onChanged={() => {}} onClose={() => {}} />);
    expect(screen.getByRole("dialog", { name: "Regenerate the password of boutique.bricole" })).toBeInTheDocument();
    expect(await legacyClasses(document.body)).toEqual([]);
  });

  it("non-modal panel on the right, same layout as Sheet", () => {
    mockAccounts();
    const { panel } = renderCreate();
    expect(panel).toHaveAttribute("aria-modal", "false");
    expect(panel).toHaveClass("fixed", "right-0", "bg-overlay");
    // Slide-in (panel-in keyframe of index.css), turned off under prefers-reduced-motion.
    expect(panel).toHaveClass("animate-[panel-in_140ms_ease-out]", "motion-reduce:animate-none");
    expect(within(panel).getByRole("button", { name: "Close panel" })).toBeInTheDocument();
  });
});
