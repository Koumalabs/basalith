import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { BrowserRouter, MemoryRouter, Route, Routes } from "react-router";
import Accounts from "./Accounts";
import { useAccountCount } from "../../layout/accountCount";
import { legacyClasses } from "../../testkit/legacy";
import { strokeOffenders } from "../../ui/guards";
import { ACCOUNTS, LIST, PW, WARNINGS, bodyOf, calls, cred, json, listReads, mockAccounts } from "./accounts.fixtures";

const BUSY = { error: { code: "account_busy", message: "The database is busy (lock held by the application, or structure changed during the operation): try again in a few seconds." } };

function renderPage(path = "/projects/boutique/accounts") {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/projects/:name/accounts" element={<Accounts />} />
      </Routes>
    </MemoryRouter>,
  );
}

const table = () => screen.findByRole("table", { name: "Accounts" });
// Row of an account, by its short name (in bold in the first cell).
function row(name: string): HTMLElement {
  const hit = screen.getAllByRole("row").find((r) => r.querySelector("td b")?.textContent === name);
  if (!hit) throw new Error(`no row ${name}`);
  return hit;
}

async function openMenu(user: ReturnType<typeof userEvent.setup>, name: string) {
  await user.click(screen.getByRole("button", { name: `Actions for account ${name}` }));
  return screen.getByRole("menu", { name: `Actions for account ${name}` });
}

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

function Count({ base }: { base: string }) {
  return <p data-testid="nb">{String(useAccountCount(base))}</p>;
}

describe("Accounts, list", () => {
  it("publishes the number of accounts read, for the bar", async () => {
    mockAccounts();
    render(
      <MemoryRouter initialEntries={["/projects/boutique/accounts"]}>
        <Routes><Route path="/projects/:name/accounts" element={<><Accounts /><Count base="boutique" /></>} /></Routes>
      </MemoryRouter>,
    );
    await table();
    expect(screen.getByTestId("nb")).toHaveTextContent(String(ACCOUNTS.length));
  });

  it("owner first, then one row per account: name, role, scope, limit, open connections", async () => {
    const f = mockAccounts();
    renderPage();
    await table();
    expect(screen.getByRole("heading", { level: 1, name: "Accounts" })).toBeInTheDocument();
    const rows = within(screen.getByRole("table", { name: "Accounts" })).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(1 + ACCOUNTS.length);

    const owner = rows[0];
    expect(owner).toHaveTextContent("boutique");
    expect(owner).toHaveTextContent("owner, all privileges");
    expect(within(owner).getByRole("link", { name: "Password in Settings" })).toHaveAttribute("href", "/projects/boutique/settings");
    expect(within(owner).queryByRole("button")).toBeNull();

    const cells = (name: string) => within(row(name)).getAllByRole("cell").map((c) => c.textContent);
    expect(cells("lecteur").slice(1, 5)).toEqual(["Read-only", "all tables", "2", "1"]);
    expect(cells("outil").slice(1, 5)).toEqual(["Custom", "3 tables", "5", "0"]);
    expect(cells("ecrivain").slice(1, 5)).toEqual(["Read and write data", "all tables", "3", "2"]);
    expect(cells("bricole").slice(1, 3)).toEqual(["Custom", "1 table"]);
    expect(row("lecteur")).toHaveTextContent("boutique.lecteur");

    expect(row("bricole")).toHaveTextContent("Changed outside the console");
    expect(row("casse")).toHaveTextContent("Changed outside the console");
    expect(row("lecteur")).not.toHaveTextContent("Changed outside the console");
    expect(row("ferme")).toHaveTextContent("Login removed by hand");
    expect(row("ferme")).not.toHaveTextContent("Changed outside the console");
    expect(row("bricole")).not.toHaveTextContent("Login removed by hand");
    expect(row("vieux")).toHaveTextContent("Deletion in progress");
    expect(listReads(f)).toBe(1);
  });

  it("scope: English plural of the tables (0, 1, 2)", async () => {
    const mk = (name: string, n: number) => ({
      ...ACCOUNTS[1], name, role: `boutique.${name}`, tables: ACCOUNTS[1].tables.slice(0, n),
    });
    mockAccounts(undefined, () => ({ ...LIST, accounts: [mk("zero", 0), mk("one", 1), mk("two", 2)], warnings: [] }));
    renderPage();
    await table();
    const scope = (name: string) => within(row(name)).getAllByRole("cell")[2].textContent;
    expect(scope("zero")).toBe("0 tables");
    expect(scope("one")).toBe("1 table");
    expect(scope("two")).toBe("2 tables");
  });

  it("no read on a timer: 5 min later, still a single request", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const f = mockAccounts();
    renderPage();
    await table();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5 * 60_000);
    });
    expect(f).toHaveBeenCalledTimes(1);
    expect(listReads(f)).toBe(1);
  });

  it("unknown project: message and link to the projects", async () => {
    mockAccounts((u) => (u.endsWith("/accounts") ? json(404, { error: { code: "project_not_found", message: "No project x." } }) : undefined));
    renderPage("/projects/x/accounts");
    expect(await screen.findByText(/No project/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "All projects" })).toBeInTheDocument();
  });

  it("database busy: API message and \"Retry\", which reads again", async () => {
    let n = 0;
    const f = mockAccounts((_u, i) => ((i?.method ?? "GET") === "GET" && n++ === 0 ? json(503, BUSY) : undefined));
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent(BUSY.error.message);
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await table();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(listReads(f)).toBe(2);
  });

  it("database busy without a message: fallback text, and \"Retry\"", async () => {
    mockAccounts(() => json(503, { error: { code: "account_busy", message: "" } }));
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent("The database is busy: try again in a moment.");
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });

  it("other error: the API message", async () => {
    mockAccounts(() => json(500, { error: { code: "internal", message: "Internal error, see the console log." } }));
    renderPage();
    expect(await screen.findByRole("alert")).toHaveTextContent("Internal error, see the console log.");
  });
});

describe("Accounts, ⋯ menu", () => {
  it("by keyboard: Enter opens on \"Edit\", arrows, Escape gives focus back", async () => {
    mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    const trigger = screen.getByRole("button", { name: "Actions for account lecteur" });
    expect(trigger).toHaveAttribute("aria-haspopup", "menu");
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    trigger.focus();
    await user.keyboard("{Enter}");
    const menu = screen.getByRole("menu", { name: "Actions for account lecteur" });
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(within(menu).getAllByRole("menuitem").map((m) => m.textContent)).toEqual(["Edit", "Regenerate password", "Delete"]);
    expect(within(menu).getByRole("menuitem", { name: "Edit" })).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(within(menu).getByRole("menuitem", { name: "Regenerate password" })).toHaveFocus();
    await user.keyboard("{ArrowDown}{ArrowDown}");
    expect(within(menu).getByRole("menuitem", { name: "Edit" })).toHaveFocus();
    await user.keyboard("{ArrowUp}");
    expect(within(menu).getByRole("menuitem", { name: "Delete" })).toHaveFocus();
    await user.keyboard("{Home}");
    expect(within(menu).getByRole("menuitem", { name: "Edit" })).toHaveFocus();
    await user.keyboard("{End}");
    expect(within(menu).getByRole("menuitem", { name: "Delete" })).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).toBeNull();
    expect(trigger).toHaveFocus();
    // Down arrow on the button: opens the menu too.
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Edit" })).toHaveFocus();
    await user.keyboard("{End}{Enter}");
    expect(screen.getByRole("dialog", { name: /Delete the account/ })).toBeInTheDocument();
  });

  it("menu outside the list (never clipped by its scroll), fixed position, opened upward for lack of room", async () => {
    mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    const trigger = screen.getByRole("button", { name: "Actions for account vieux" });
    const rect = (top: number) => ({ top, bottom: top + 28, left: 900, right: 928, width: 28, height: 28, x: 900, y: top, toJSON: () => ({}) });
    vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue(rect(window.innerHeight - 30) as DOMRect);
    const menu = await openMenu(user, "vieux");
    expect(menu.parentElement).toBe(document.body);
    expect(menu.closest("table")).toBeNull();
    expect(menu).toHaveClass("fixed");
    expect(menu).toHaveAttribute("data-place", "up");
    await user.keyboard("{Escape}");
    expect(trigger).toHaveFocus();
    vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue(rect(100) as DOMRect);
    await user.click(trigger);
    expect(screen.getByRole("menu")).toHaveAttribute("data-place", "down");
    // A click inside the menu is not a click elsewhere.
    await user.click(within(screen.getByRole("menu")).getByRole("menuitem", { name: "Delete" }));
    expect(screen.getByRole("dialog", { name: /Delete the account boutique\.vieux/ })).toBeInTheDocument();
  });

  it("a click elsewhere closes the menu", async () => {
    mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    await openMenu(user, "lecteur");
    await user.click(screen.getByRole("heading", { level: 1 }));
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it.each([
    ["casse", /Changed outside the console in a way Basalith does not repair/],
    ["vieux", /Deletion interrupted/],
    ["ferme", /would reopen it\. Delete the account, then create it again to reopen it\./],
  ])("%s: only \"Delete\" is allowed, the reason is written", async (name, reason) => {
    const f = mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    const menu = await openMenu(user, name);
    for (const label of ["Edit", "Regenerate password"]) {
      const item = within(menu).getByRole("menuitem", { name: label });
      expect(item).toHaveAttribute("aria-disabled", "true");
      expect(item).toHaveAccessibleDescription(reason);
    }
    expect(within(menu).getByRole("menuitem", { name: "Delete" })).not.toHaveAttribute("aria-disabled");
    // The reason is written in the row, outside the menu (which holds only its entries).
    expect(menu).not.toHaveTextContent(reason);
    expect(row(name)).toHaveTextContent(reason);
    await user.click(within(menu).getByRole("menuitem", { name: "Edit" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(f.mock.calls.filter(([, i]) => i?.method && i.method !== "GET")).toHaveLength(0);
  });
});

describe("Accounts, warnings", () => {
  it("exact text, \"Restrict\" only if restrictable, then the page is read again", async () => {
    let after = false;
    const f = mockAccounts(undefined, () => (after ? { ...LIST, warnings: [WARNINGS[1]] } : LIST));
    const user = userEvent.setup();
    renderPage();
    const list = await screen.findByRole("list", { name: "Warnings" });
    const items = within(list).getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent(WARNINGS[0].text);
    expect(items[1]).toHaveTextContent(WARNINGS[1].text);
    expect(within(items[0]).getByRole("button", { name: "Restrict" })).toBeInTheDocument();
    expect(within(items[1]).queryByRole("button")).toBeNull();
    expect(screen.getByText(
      "When an account is created or changed, Basalith removes everyone's privilege to call these functions; an indirect call by another account (view, default value, policy) may then fail.",
    )).toBeInTheDocument();

    after = true;
    await user.click(within(items[0]).getByRole("button", { name: "Restrict" }));
    await waitFor(() => expect(listReads(f)).toBe(2));
    const restrict = calls(f, "POST", "/accounts/restrict");
    expect(restrict).toHaveLength(1);
    expect(restrict[0][0]).toBe("/api/v1/projects/boutique/accounts/restrict");
    expect(bodyOf(restrict[0])).toEqual({ kind: "security_definer", object: "public.payer(integer)" });
    await waitFor(() => expect(within(screen.getByRole("list", { name: "Warnings" })).getAllByRole("listitem")).toHaveLength(1));
  });

  it("without a warning, the explanation line stays under the accounts list", async () => {
    mockAccounts(undefined, () => ({ ...LIST, warnings: [] }));
    renderPage();
    await table();
    expect(screen.queryByRole("list", { name: "Warnings" })).toBeNull();
    expect(screen.getByText(/Basalith removes everyone's privilege to call these functions/)).toBeInTheDocument();
  });
});

describe("Accounts, deletion", () => {
  it("confirmation by the full role; the API receives the short name, then the list is read again", async () => {
    const f = mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    const menu = await openMenu(user, "lecteur");
    await user.click(within(menu).getByRole("menuitem", { name: "Delete" }));
    const dialog = screen.getByRole("dialog", { name: /Delete the account boutique\.lecteur/ });
    const input = within(dialog).getByLabelText("To confirm, type boutique.lecteur below");
    expect(input).toHaveFocus();
    const submit = within(dialog).getByRole("button", { name: "Delete account" });
    expect(submit).toBeDisabled();
    await user.type(input, "lecteur");
    expect(submit).toBeDisabled();
    await user.clear(input);
    await user.type(input, "boutique.lecteur");
    expect(submit).toBeEnabled();
    await user.dblClick(submit);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByRole("button", { name: "New account" })).toHaveFocus();
    const del = calls(f, "DELETE");
    expect(del).toHaveLength(1);
    expect(del[0][0]).toBe("/api/v1/projects/boutique/accounts/lecteur");
    expect(bodyOf(del[0])).toEqual({ confirm: "lecteur" });
    await waitFor(() => expect(listReads(f)).toBe(2));
  });

  it("refusal: the API message stays in the dialog, and the list is read again", async () => {
    const f = mockAccounts((_u, i) => (i?.method === "DELETE" ? json(409, { error: { code: "account_manual_fix", message: "account to fix by hand: objects owned in 2 databases" } }) : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await openMenu(user, "vieux")).getByRole("menuitem", { name: "Delete" }));
    const dialog = screen.getByRole("dialog", { name: /Delete the account/ });
    await user.type(within(dialog).getByRole("textbox"), "boutique.vieux");
    await user.click(within(dialog).getByRole("button", { name: "Delete account" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("account to fix by hand: objects owned in 2 databases");
    await waitFor(() => expect(listReads(f)).toBe(2));
  });
});

describe("Accounts, panel", () => {
  it("edit an account changed outside the console: starts from the real privileges, as Custom; PUT then read again", async () => {
    const f = mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await openMenu(user, "bricole")).getByRole("menuitem", { name: "Edit" }));
    const panel = screen.getByRole("dialog", { name: "Edit boutique.bricole" });
    expect(panel).toHaveTextContent("Changed outside the console");
    expect(within(panel).getByRole("radio", { name: /Custom/ })).toBeChecked();
    expect(within(panel).getByRole("checkbox", { name: "Read public.clients" })).toBeChecked();
    expect(within(panel).getByRole("checkbox", { name: "Add public.clients" })).toBeChecked();
    expect(within(panel).getByRole("checkbox", { name: "Edit public.clients" })).not.toBeChecked();
    expect(within(panel).getByRole("checkbox", { name: "Read public.commandes" })).not.toBeChecked();
    expect(within(panel).queryByLabelText("Account name")).toBeNull();
    await user.click(within(panel).getByRole("checkbox", { name: "Read ventes.factures" }));
    await user.click(within(panel).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const put = calls(f, "PUT");
    expect(put).toHaveLength(1);
    expect(put[0][0]).toBe("/api/v1/projects/boutique/accounts/bricole");
    expect(bodyOf(put[0])).toEqual({
      preset: "custom",
      connLimit: 2,
      tables: [
        { schema: "public", table: "clients", select: true, insert: true, update: false, delete: false },
        { schema: "ventes", table: "factures", select: true, insert: false, update: false, delete: false },
      ],
    });
    await waitFor(() => expect(listReads(f)).toBe(2));
  });

  it("edit a Read account: starts from its role; PUT without tables", async () => {
    const f = mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await openMenu(user, "lecteur")).getByRole("menuitem", { name: "Edit" }));
    const panel = screen.getByRole("dialog", { name: "Edit boutique.lecteur" });
    expect(within(panel).getByRole("radio", { name: /Read-only/ })).toBeChecked();
    await user.click(within(panel).getByRole("radio", { name: /Read and write data/ }));
    await user.click(within(panel).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(calls(f, "PUT")).toHaveLength(1));
    expect(bodyOf(calls(f, "PUT")[0])).toEqual({ preset: "write", connLimit: 2 });
  });

  it("create: credentials masked, copyable; confirmed close; one read after the creation", async () => {
    const f = mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New account" }));
    const panel = screen.getByRole("dialog", { name: "New account" });
    expect(within(panel).getByLabelText("Account name")).toHaveFocus();
    await user.type(within(panel).getByLabelText("Account name"), "sauvegarde");
    await user.click(within(panel).getByRole("button", { name: "Create" }));

    const done = await screen.findByRole("dialog", { name: "Credentials for boutique.sauvegarde" });
    expect(document.body.textContent).not.toContain(PW);
    for (const label of ["Password", "Application URL", "pg_dump URL (session)", "pg_dump command"]) {
      expect(within(done).getByRole("group", { name: label })).toBeInTheDocument();
    }
    expect(within(done).getByRole("button", { name: "Copy password" })).toBeInTheDocument();
    expect(within(done).getByRole("button", { name: "Copy Application URL" })).toBeInTheDocument();
    expect(within(done).getByRole("button", { name: "Copy pg_dump URL" })).toBeInTheDocument();
    expect(within(done).getByRole("button", { name: "Copy pg_dump command" })).toBeInTheDocument();
    // While the panel is open, no other action can replace it.
    expect(screen.getByRole("button", { name: "New account" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Actions for account lecteur" })).toBeDisabled();
    await user.click(within(done).getByRole("button", { name: "Show password" }));
    expect(within(done).getByRole("group", { name: "Password" })).toHaveTextContent(PW);
    expect(within(done).getByRole("group", { name: "pg_dump command" })).toHaveTextContent(cred().pgDump);

    await user.click(within(done).getByRole("button", { name: "Close" }));
    const ask = within(done).getByRole("alertdialog");
    expect(ask).toHaveTextContent("The password will not be shown again. Did you copy it?");
    await user.click(within(ask).getByRole("button", { name: "Go back" }));
    expect(within(done).queryByRole("alertdialog")).toBeNull();
    await user.keyboard("{Escape}");
    await user.click(within(within(done).getByRole("alertdialog")).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.body.textContent).not.toContain(PW);
    expect(calls(f, "POST", "/accounts")).toHaveLength(1);
    expect(bodyOf(calls(f, "POST", "/accounts")[0])).toEqual({ name: "sauvegarde", preset: "read", connLimit: 2 });
    expect(listReads(f)).toBe(2);
    expect(screen.getByRole("button", { name: "New account" })).toHaveFocus();
  });

  it("credentials returned with a warning: both are shown", async () => {
    mockAccounts((u, i) => (i?.method === "POST" && u.endsWith("/accounts")
      ? json(201, { credentials: cred(), warning: "account created, but: the database is busy" })
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New account" }));
    await user.type(screen.getByLabelText("Account name"), "sauvegarde");
    await user.click(screen.getByRole("button", { name: "Create" }));
    const done = await screen.findByRole("dialog", { name: "Credentials for boutique.sauvegarde" });
    expect(within(done).getByRole("alert")).toHaveTextContent("account created, but: the database is busy");
    expect(within(done).getByRole("group", { name: "Password" })).toBeInTheDocument();
  });

  it("creation refused, database busy: API message and \"Retry\" sends the creation again", async () => {
    let n = 0;
    const f = mockAccounts((u, i) => (i?.method === "POST" && u.endsWith("/accounts") && n++ === 0 ? json(503, BUSY) : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New account" }));
    await user.type(screen.getByLabelText("Account name"), "sauvegarde");
    await user.click(screen.getByRole("button", { name: "Create" }));
    const panel = screen.getByRole("dialog", { name: "New account" });
    expect(await within(panel).findByRole("alert")).toHaveTextContent(BUSY.error.message);
    await user.click(within(panel).getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("dialog", { name: "Credentials for boutique.sauvegarde" })).toBeInTheDocument();
    expect(calls(f, "POST", "/accounts")).toHaveLength(2);
  });

  it("regenerate with a warning (cut failed): does not say the connections are cut", async () => {
    mockAccounts((u) => (u.endsWith("/reset-password") ? json(200, { credentials: cred("boutique.outil"), warning: "cut the connections: the pooler does not answer" }) : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await openMenu(user, "outil")).getByRole("menuitem", { name: "Regenerate password" }));
    await user.click(screen.getByRole("button", { name: "Regenerate" }));
    const done = await screen.findByRole("dialog", { name: "Credentials for boutique.outil" });
    expect(done).toHaveTextContent("Password regenerated. It is shown only here.");
    expect(done).not.toHaveTextContent(/\bopen connections of this account are cut/);
    expect(within(done).getByRole("alert")).toHaveTextContent("cut the connections: the pooler does not answer");
  });

  it("credentials shown: the link to Settings becomes text, with the reason", async () => {
    mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    expect(screen.getByRole("link", { name: "Password in Settings" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "New account" }));
    // Form only: the link stays.
    expect(screen.getByRole("link", { name: "Password in Settings" })).toBeInTheDocument();
    await user.type(screen.getByLabelText("Account name"), "sauvegarde");
    await user.click(screen.getByRole("button", { name: "Create" }));
    await screen.findByRole("dialog", { name: "Credentials for boutique.sauvegarde" });
    expect(screen.queryByRole("link", { name: "Password in Settings" })).toBeNull();
    const owner = within(screen.getByRole("table", { name: "Accounts" })).getAllByRole("row")[1];
    expect(owner).toHaveTextContent("Password in Settings");
    expect(owner).toHaveTextContent("Close the credentials panel first.");
  });

  it("regenerate: confirmation, then credentials; one read after", async () => {
    const f = mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await openMenu(user, "outil")).getByRole("menuitem", { name: "Regenerate password" }));
    const panel = screen.getByRole("dialog", { name: "Regenerate the password of boutique.outil" });
    expect(panel).toHaveTextContent("The open connections of this account will be cut");
    await user.dblClick(within(panel).getByRole("button", { name: "Regenerate" }));
    expect(await screen.findByRole("dialog", { name: "Credentials for boutique.outil" })).toBeInTheDocument();
    const reset = calls(f, "POST", "/reset-password");
    expect(reset).toHaveLength(1);
    expect(reset[0][0]).toBe("/api/v1/projects/boutique/accounts/outil/reset-password");
    await waitFor(() => expect(listReads(f)).toBe(2));
  });
});

describe("Accounts, the password stays in the page", () => {
  it("not in the address, not in the history, not in the storage", async () => {
    window.history.replaceState(null, "", "/projects/boutique/accounts");
    mockAccounts();
    const user = userEvent.setup();
    render(
      <BrowserRouter>
        <Routes>
          <Route path="/projects/:name/accounts" element={<Accounts />} />
        </Routes>
      </BrowserRouter>,
    );
    await table();
    await user.click(screen.getByRole("button", { name: "New account" }));
    await user.type(screen.getByLabelText("Account name"), "sauvegarde");
    await user.click(screen.getByRole("button", { name: "Create" }));
    const done = await screen.findByRole("dialog", { name: "Credentials for boutique.sauvegarde" });
    await user.click(within(done).getByRole("button", { name: "Show password" }));
    expect(document.body.textContent).toContain(PW);

    const stored = (s: Storage) => Array.from({ length: s.length }, (_, i) => `${s.key(i)}=${s.getItem(s.key(i)!)}`).join("\n");
    for (const where of [window.location.href, JSON.stringify(window.history.state), stored(localStorage), stored(sessionStorage)]) {
      expect(where).not.toContain(PW);
    }
    expect(window.location.pathname).toBe("/projects/boutique/accounts");
    window.history.replaceState(null, "", "/");
  });
});

// The chosen role and the ticked boxes read from their background and their
// mark (ChoiceCard and Checkbox of ui/, checked in Choice.test.tsx): here,
// that the page uses them, and that no colored stroke is put on the active one.
describe("Accounts, design system", () => {
  it("choice without a colored stroke", async () => {
    mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New account" }));
    const panel = screen.getByRole("dialog", { name: "New account" });
    const chosen = within(panel).getByRole("radio", { name: /Read-only/ });
    expect(chosen).toBeChecked();
    expect(strokeOffenders(chosen.closest("label")!.className)).toEqual([]);
    expect(chosen.closest("label")).toHaveClass("has-checked:bg-surface-3");
    await user.click(within(panel).getByRole("radio", { name: /Custom/ }));
    const boxes = within(panel).getAllByRole("checkbox");
    expect(boxes.length).toBeGreaterThanOrEqual(2 * 4 + 4 + 4 * 2);
    const read = within(panel).getByRole("checkbox", { name: "Read public.clients" });
    await user.click(read);
    expect(read).toBeChecked();
    // Checkbox of ui/: ticked in white (t1), never in green.
    for (const b of boxes) {
      expect(b).toHaveClass("checked:bg-t1");
      expect(strokeOffenders(b.className)).toEqual([]);
    }
    const all = within(panel).getByRole("checkbox", { name: "Read: all tables in public" });
    expect((all as HTMLInputElement).indeterminate).toBe(true);
    expect(await legacyClasses(document.body)).toEqual([]);
  });

  it("list, warnings, ⋯ menu and deletion dialog: no styles.css class", async () => {
    mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await screen.findByRole("list", { name: "Warnings" });
    expect(await legacyClasses(document.body)).toEqual([]);
    const menu = await openMenu(user, "casse");
    expect(await legacyClasses(document.body)).toEqual([]);
    for (const item of within(menu).getAllByRole("menuitem")) expect(strokeOffenders(item.className)).toEqual([]);
    await user.click(within(menu).getByRole("menuitem", { name: "Delete" }));
    const dialog = screen.getByRole("dialog", { name: /Delete the account boutique\.casse/ });
    expect(dialog).toHaveAccessibleDescription(/Its open connections are cut/);
    await user.type(within(dialog).getByRole("textbox"), "boutique.casse");
    expect(within(dialog).getByText("Exact name: deletion is possible.")).toBeInTheDocument();
    expect(await legacyClasses(document.body)).toEqual([]);
  });

  it("deletion in progress: the cross and Escape cannot do anything", async () => {
    mockAccounts((_u, i) => (i?.method === "DELETE" ? new Promise<Response>(() => {}) : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(within(await openMenu(user, "lecteur")).getByRole("menuitem", { name: "Delete" }));
    const dialog = screen.getByRole("dialog", { name: /Delete the account/ });
    await user.type(within(dialog).getByRole("textbox"), "boutique.lecteur");
    await user.click(within(dialog).getByRole("button", { name: "Delete account" }));
    expect(within(dialog).getByRole("button", { name: "Close" })).toBeDisabled();
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeDisabled();
    dialog.dispatchEvent(new Event("cancel", { cancelable: true }));
    expect(screen.getByRole("dialog", { name: /Delete the account/ })).toBeInTheDocument();
  });

  it("credentials panel: no styles.css class, close confirmation included", async () => {
    mockAccounts((u, i) => (i?.method === "POST" && u.endsWith("/accounts")
      ? json(201, { credentials: cred(), warning: "account created, but: the database is busy" })
      : undefined));
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New account" }));
    await user.type(screen.getByLabelText("Account name"), "sauvegarde");
    await user.click(screen.getByRole("button", { name: "Create" }));
    const done = await screen.findByRole("dialog", { name: "Credentials for boutique.sauvegarde" });
    expect(await legacyClasses(document.body)).toEqual([]);
    await user.click(within(done).getByRole("button", { name: "Close" }));
    expect(within(done).getByRole("alertdialog")).toBeInTheDocument();
    expect(await legacyClasses(document.body)).toEqual([]);
  });

  it("warnings without a border; inactive menu entries in t3 (4.5:1 contrast)", async () => {
    mockAccounts();
    const user = userEvent.setup();
    renderPage();
    const tile = (await screen.findByRole("list", { name: "Warnings" })).closest("section")!;
    expect(tile).toHaveClass("bg-warn-soft");
    expect(tile.className).not.toMatch(/(^|\s)border(\s|-)/);
    const menu = await openMenu(user, "casse");
    const off = within(menu).getByRole("menuitem", { name: "Edit" });
    expect(off).toHaveClass("aria-disabled:text-t3");
    expect(off.className).not.toContain("aria-disabled:text-t4");
  });

  it("credentials close confirmation: t1 text", async () => {
    mockAccounts();
    const user = userEvent.setup();
    renderPage();
    await table();
    await user.click(screen.getByRole("button", { name: "New account" }));
    await user.type(screen.getByLabelText("Account name"), "sauvegarde");
    await user.click(screen.getByRole("button", { name: "Create" }));
    const done = await screen.findByRole("dialog", { name: "Credentials for boutique.sauvegarde" });
    await user.click(within(done).getByRole("button", { name: "Close" }));
    expect(within(done).getByText("The password will not be shown again. Did you copy it?")).toHaveClass("text-t1");
  });
});
