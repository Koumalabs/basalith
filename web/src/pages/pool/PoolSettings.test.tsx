import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { StrictMode } from "react";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import type { PoolReport, PoolResult, PoolSettingsView } from "../../api-types";
import { json } from "../base/testkit";
import { poolReport, poolSettingsView } from "./fixtures";
import PoolPage from "./PoolPage";

const PATH = "/api/v1/pool/settings";

function setVisibility(v: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => v });
  document.dispatchEvent(new Event("visibilitychange"));
}

let pool: PoolReport;
let poolStatus = 200;
let view: PoolSettingsView;
let settingsStatus = 200;
let postStatus = 202;
let postBody: unknown = { id: "r1" };
let posts: unknown[] = [];

function stub() {
  const f = vi.fn(async (url: string, init?: RequestInit) => {
    if (url === PATH && init?.method === "POST") {
      posts.push(JSON.parse(String(init.body)));
      return json(postStatus, postBody);
    }
    if (url === PATH) {
      if (settingsStatus !== 200) return json(settingsStatus, { error: { code: "internal", message: "Internal error, see the console log." } });
      return json(200, view);
    }
    if (poolStatus !== 200) return json(poolStatus, { error: { code: "internal", message: "Internal error, see the console log." } });
    return json(200, pool);
  });
  vi.stubGlobal("fetch", f);
  return f;
}
const settingsReads = (f: ReturnType<typeof stub>) =>
  f.mock.calls.filter((c) => String(c[0]) === PATH && (c[1] as RequestInit | undefined)?.method !== "POST").length;
const poolReads = (f: ReturnType<typeof stub>) => f.mock.calls.filter((c) => String(c[0]).endsWith("/pool")).length;

const flush = () => act(async () => { await vi.advanceTimersByTimeAsync(0); });
const wait = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
const page = () => (
  <MemoryRouter initialEntries={["/projects/boutique/pool"]}>
    <Routes>
      <Route path="/projects/:name/pool" element={<PoolPage />} />
    </Routes>
  </MemoryRouter>
);
const renderPage = () => render(page());
const block = () => screen.getByRole("region", { name: "Pool settings" });
const click = async (el: Element) => { fireEvent.click(el); await flush(); };
const type = async (el: Element, value: string) => { fireEvent.change(el, { target: { value } }); await flush(); };

async function openEdit() {
  await click(within(block()).getByRole("button", { name: "Edit" }));
}
async function openMax() {
  await click(within(block()).getByRole("button", { name: "Change the maximum" }));
  return screen.getByRole("dialog", { name: "Change the Postgres maximum" });
}
const result = (o: Partial<PoolResult>): PoolResult => ({
  id: "r1", source: "console", state: "applied", message: "Settings applied", restart: false,
  startedAt: "2026-11-17T10:00:00Z", at: "2026-11-17T10:00:02Z", ...o,
});

beforeEach(() => {
  vi.useFakeTimers();
  setVisibility("visible");
  pool = poolReport();
  poolStatus = 200;
  view = poolSettingsView();
  settingsStatus = 200;
  postStatus = 202;
  postBody = { id: "r1" };
  posts = [];
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Pool settings: read", () => {
  it("the five settings, \"Edit\" and \"Change the maximum\", the new block footer", async () => {
    stub();
    renderPage();
    await flush();
    const card = block();
    const rows = within(card).getAllByRole("listitem");
    expect(rows.map((r) => r.querySelector("[data-setting-value]")?.textContent?.replace(/\s/g, " "))).toEqual(["10", "5", "transaction", "1,000", "100"]);
    expect(within(card).getByRole("button", { name: "Edit" })).toBeEnabled();
    expect(within(rows[4]).getByRole("button", { name: "Change the maximum" })).toBeEnabled();
    expect(card).not.toHaveTextContent("Read-only");
    expect(card).toHaveTextContent("nobody is cut off");
    expect(card).toHaveTextContent("The values are kept in basalith.conf: \"sudo basalith install\" takes them over as they are.");
    expect(card.querySelector("input")).toBeNull();
  });

  it("the values come from the settings read (basalith.conf), not from the pool report", async () => {
    view = poolSettingsView({ values: { size: 20, reserve: 5, mode: "session", clients: 1200, maxConnections: 150 } });
    stub();
    renderPage();
    await flush();
    const rows = within(block()).getAllByRole("listitem");
    expect(rows.map((r) => r.querySelector("[data-setting-value]")?.textContent?.replace(/\s/g, " "))).toEqual(["20", "5", "session", "1,200", "150"]);
  });

  it("Postgres is not answering (null usage): buttons inactive, it says why", async () => {
    view = poolSettingsView({ usage: null });
    stub();
    renderPage();
    await flush();
    expect(within(block()).getByRole("button", { name: "Edit" })).toBeDisabled();
    expect(within(block()).getByRole("button", { name: "Change the maximum" })).toBeDisabled();
    expect(block()).toHaveTextContent("Postgres is not answering");
  });
});

describe("Pool settings: Edit", () => {
  it("four fields, never the maximum; budget recomputed on typing; \"before:\" under a changed field", async () => {
    stub();
    renderPage();
    await flush();
    await openEdit();
    const card = block();
    expect(within(card).getByRole("textbox", { name: "Pool size" })).toHaveValue("10");
    expect(within(card).getByRole("textbox", { name: "Reserve" })).toHaveValue("5");
    expect(within(card).getByRole("group", { name: "Mode" })).toBeInTheDocument();
    expect(within(card).getByRole("textbox", { name: "Max clients" })).toHaveValue("1000");
    expect(within(card).getAllByRole("textbox")).toHaveLength(3);
    expect(within(card).queryByRole("textbox", { name: /maximum/i })).toBeNull();
    expect(within(card).queryByRole("button", { name: "Change the maximum" })).toBeNull();
    expect(within(card).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(card).toHaveTextContent(/the pools could open 73 connections out of 97/i);
    expect(card).not.toHaveTextContent("before:");
    expect(within(card).getByRole("button", { name: "Apply" })).toBeDisabled();

    await type(within(card).getByRole("textbox", { name: "Pool size" }), "15");
    expect(card).toHaveTextContent(/the pools could open 83 connections out of 97/i);
    expect(card).toHaveTextContent("14 spare");
    expect(card).toHaveTextContent("before: 10");
    expect(within(card).getByRole("button", { name: "Apply" })).toBeEnabled();
  });

  it("overrun: \"Apply\" disabled, the number, in yellow, no field in red", async () => {
    stub();
    renderPage();
    await flush();
    await openEdit();
    const card = block();
    await type(within(card).getByRole("textbox", { name: "Pool size" }), "30");
    await type(within(card).getByRole("textbox", { name: "Reserve" }), "10");
    expect(card).toHaveTextContent("The pools could open 133 connections, Postgres accepts 97");
    expect(within(card).getByText("over by 36")).toBeInTheDocument();
    expect(within(card).getByText(/The pools could open 133/)).toHaveClass("text-warn");
    expect(within(card).getByRole("button", { name: "Apply" })).toBeDisabled();
    expect(card.querySelector("[aria-invalid=true]")).toBeNull();
  });

  it("bound exceeded: \"Apply\" disabled, with the message", async () => {
    stub();
    renderPage();
    await flush();
    await openEdit();
    const card = block();
    await type(within(card).getByRole("textbox", { name: "Pool size" }), "600");
    expect(card).toHaveTextContent("The pool size must be between 1 and 500.");
    expect(within(card).getByRole("button", { name: "Apply" })).toBeDisabled();
    await type(within(card).getByRole("textbox", { name: "Pool size" }), "");
    expect(within(card).getByRole("button", { name: "Apply" })).toBeDisabled();
  });

  it("session mode: what it costs", async () => {
    stub();
    renderPage();
    await flush();
    await openEdit();
    const card = block();
    const SESSION = "In session mode, each client keeps its server connection as long as it stays connected: the pool fills up faster.";
    expect(card).not.toHaveTextContent(SESSION);
    await click(within(within(card).getByRole("group", { name: "Mode" })).getByRole("button", { name: "session" }));
    expect(card).toHaveTextContent(SESSION);
    expect(card).toHaveTextContent("before: transaction");
    expect(within(card).getByRole("button", { name: "Apply" })).toBeEnabled();
  });

  it("\"Cancel\" returns to the read view", async () => {
    stub();
    renderPage();
    await flush();
    await openEdit();
    await type(within(block()).getByRole("textbox", { name: "Pool size" }), "15");
    await click(within(block()).getByRole("button", { name: "Cancel" }));
    expect(block().querySelector("input")).toBeNull();
    expect(within(block()).getAllByRole("listitem")[0].querySelector("[data-setting-value]")).toHaveTextContent("10");
    expect(within(block()).getByRole("button", { name: "Edit" })).toBeEnabled();
  });

  it("send: POST with the five values, the digests read and restart: false", async () => {
    const f = stub();
    renderPage();
    await flush();
    await openEdit();
    await type(within(block()).getByRole("textbox", { name: "Pool size" }), "15");
    await click(within(block()).getByRole("button", { name: "Apply" }));
    expect(posts).toEqual([{
      values: { size: 15, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 100 },
      digests: { pgbouncer: "a".repeat(64), postgres: "b".repeat(64) },
      restart: false,
    }]);
    const call = f.mock.calls.find((c) => (c[1] as RequestInit | undefined)?.method === "POST")!;
    expect(String(call[0])).toBe(PATH);
    expect(block().querySelector("input")).toBeNull();
  });
});

describe("Pool settings: Change the maximum", () => {
  it("a single field, the databases cut off named, the budget recomputed", async () => {
    stub();
    renderPage();
    await flush();
    const dlg = await openMax();
    expect(within(dlg).getAllByRole("textbox")).toHaveLength(2);
    expect(within(dlg).getByRole("textbox", { name: "New maximum" })).toHaveValue("100");
    expect(within(dlg).queryByRole("textbox", { name: "Pool size" })).toBeNull();
    const bases = within(dlg).getByRole("list", { name: "Databases that wait" });
    expect(within(bases).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["blog", "boutique"]);
    expect(dlg).toHaveTextContent("Today 100 connections, 97 of them left to accounts.");
    await type(within(dlg).getByRole("textbox", { name: "New maximum" }), "150");
    expect(dlg).toHaveTextContent("The pools could open 73 connections out of 147.");
    expect(dlg).toHaveTextContent("before: 100, from 20 to 1,000");
  });

  it("\"Restart Postgres\" inactive until the host name is exact; send with restart: true", async () => {
    stub();
    renderPage();
    await flush();
    const dlg = await openMax();
    await type(within(dlg).getByRole("textbox", { name: "New maximum" }), "150");
    const go = within(dlg).getByRole("button", { name: "Restart Postgres" });
    const confirm = within(dlg).getByRole("textbox", { name: /To confirm/ });
    expect(go).toBeDisabled();
    for (const bad of ["VPS-prod.exemple.fr", "vps-prod.exemple.fr  ", " vps-prod.exemple.fr", "vps-prod.exemple"]) {
      await type(confirm, bad);
      expect(go).toBeDisabled();
    }
    await type(confirm, "vps-prod.exemple.fr");
    expect(go).toBeEnabled();
    await click(go);
    expect(posts).toEqual([{
      values: { size: 10, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 150 },
      digests: { pgbouncer: "a".repeat(64), postgres: "b".repeat(64) },
      restart: true,
    }]);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("maximum unchanged or out of bounds: inactive, even with the exact name", async () => {
    stub();
    renderPage();
    await flush();
    const dlg = await openMax();
    const go = within(dlg).getByRole("button", { name: "Restart Postgres" });
    await type(within(dlg).getByRole("textbox", { name: /To confirm/ }), "vps-prod.exemple.fr");
    expect(go).toBeDisabled();
    await type(within(dlg).getByRole("textbox", { name: "New maximum" }), "1001");
    expect(go).toBeDisabled();
    expect(dlg).toHaveTextContent("The Postgres maximum must be between 20 and 1000.");
  });

  it("the two forms are never open together", async () => {
    stub();
    renderPage();
    await flush();
    await openEdit();
    expect(within(block()).queryByRole("button", { name: "Change the maximum" })).toBeNull();
    await click(within(block()).getByRole("button", { name: "Cancel" }));
    const dlg = await openMax();
    expect(dlg).toBeInTheDocument();
    expect(block().querySelector("input")).toBeNull();
    await click(within(dlg).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

describe("Pool settings: after sending", () => {
  async function sendEdit() {
    await openEdit();
    await type(within(block()).getByRole("textbox", { name: "Pool size" }), "15");
    await click(within(block()).getByRole("button", { name: "Apply" }));
  }

  it("one read every 2 s, stop at the first final state carrying the ID: \"Applied\"", async () => {
    const f = stub();
    renderPage();
    await flush();
    await sendEdit();
    const before = settingsReads(f);
    expect(screen.getByText("Applying the change")).toBeInTheDocument();
    expect(within(block()).getByRole("button", { name: "Edit" })).toBeDisabled();
    expect(within(block()).getByRole("button", { name: "Change the maximum" })).toBeDisabled();
    await wait(2_000);
    expect(settingsReads(f) - before).toBe(1);
    view = poolSettingsView({ last: result({ id: "other", state: "applied" }) });
    await wait(2_000);
    expect(settingsReads(f) - before).toBe(2);
    expect(screen.queryByText("Applied")).toBeNull();
    view = poolSettingsView({ last: result({ state: "running" }) });
    await wait(2_000);
    view = poolSettingsView({
      values: { size: 15, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 100 },
      last: result({ state: "applied", before: { size: 10, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 100 }, after: { size: 15, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 100 } }),
    });
    await wait(2_000);
    expect(settingsReads(f) - before).toBe(4);
    expect(screen.getByText("Applied")).toBeInTheDocument();
    expect(screen.getByText(/Pool size changed from 10 to 15/)).toBeInTheDocument();
    expect(within(block()).getAllByRole("listitem")[0].querySelector("[data-setting-value]")).toHaveTextContent("15");
    expect(within(block()).getByRole("button", { name: "Edit" })).toBeEnabled();
    await wait(20_000);
    expect(settingsReads(f) - before).toBe(4);
  });

  it("applied with two changes: one sentence, joined with \"; \", labels lowercased after the first", async () => {
    stub();
    renderPage();
    await flush();
    await sendEdit();
    const b = { size: 10, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 100 };
    view = poolSettingsView({ last: result({ state: "applied", before: b, after: { ...b, size: 15, reserve: 6 } }) });
    await wait(2_000);
    expect(screen.getByText("Pool size changed from 10 to 15; reserve changed from 5 to 6. Reloaded by PgBouncer without a cut.")).toBeInTheDocument();
  });

  it("applied with a Postgres maximum change after another one: proper noun kept", async () => {
    stub();
    renderPage();
    await flush();
    await sendEdit();
    const b = { size: 10, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 100 };
    view = poolSettingsView({ last: result({ state: "applied", restart: false, before: b, after: { ...b, size: 15, maxConnections: 120 } }) });
    await wait(2_000);
    expect(screen.getByText("Pool size changed from 10 to 15; Postgres maximum changed from 100 to 120. Reloaded by PgBouncer without a cut.")).toBeInTheDocument();
  });

  it("refusal and failure: their message", async () => {
    stub();
    renderPage();
    await flush();
    await sendEdit();
    view = poolSettingsView({ last: result({ state: "refused", message: "the settings changed since the page was opened, reload it" }) });
    await wait(2_000);
    expect(screen.getByText("Refused, nothing changed")).toBeInTheDocument();
    expect(screen.getByText("The settings changed since the page was opened, reload it.")).toBeInTheDocument();

    postBody = { id: "r2" };
    await sendEdit();
    expect(screen.queryByText("Refused, nothing changed")).toBeNull();
    view = poolSettingsView({ last: result({ id: "r2", state: "failed", restart: true, downtimeSeconds: 78, message: "Postgres does not restart: it did not accept connections within 60 s. Postgres runs with the old value (100)." }) });
    await wait(2_000);
    expect(screen.getByText("Failed")).toBeInTheDocument();
    expect(screen.getByText(/Postgres does not restart: it did not accept connections within 60 s/)).toBeInTheDocument();
    expect(screen.getByText("1 min 18 s")).toBeInTheDocument();
  });

  it("7 minutes with no final state: \"interrupted\", with pool show and doctor, then no more reads", async () => {
    const f = stub();
    renderPage();
    await flush();
    await sendEdit();
    view = poolSettingsView({ last: result({ state: "running" }) });
    await wait(7 * 60_000 - 2_000);
    expect(screen.queryByText(/Interrupted/)).toBeNull();
    await wait(2_000);
    expect(screen.getByText("Interrupted: the request did not finish")).toBeInTheDocument();
    expect(screen.getByText(/We do not know whether the change was applied: check with the two commands below\./)).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent(/nothing (was )?changed/i);
    expect(screen.getByText("sudo basalith pool show")).toBeInTheDocument();
    expect(screen.getByText("sudo basalith doctor")).toBeInTheDocument();
    expect(within(block()).getByRole("button", { name: "Edit" })).toBeEnabled();
    const n = settingsReads(f);
    await wait(20_000);
    expect(settingsReads(f)).toBe(n);
  });

  it("\"interrupted\" returned by the server: same box, stop", async () => {
    stub();
    renderPage();
    await flush();
    await sendEdit();
    view = poolSettingsView({ last: result({ state: "interrupted" }) });
    await wait(2_000);
    expect(screen.getByText("Interrupted: the request did not finish")).toBeInTheDocument();
  });

  it("2 min 15 s with no result at all for the ID: no answer from the server", async () => {
    const f = stub();
    renderPage();
    await flush();
    await sendEdit();
    await wait(134_000);
    expect(screen.queryByText(/No answer from the server/)).toBeNull();
    await wait(2_000);
    expect(screen.getByText("No answer from the server, nothing was done: look at \"sudo journalctl -u basalith-pool-request\"")).toBeInTheDocument();
    const n = settingsReads(f);
    await wait(20_000);
    expect(settingsReads(f)).toBe(n);
  });

  it("a \"running\" state for the ID rules out the 2 min 15 s delay", async () => {
    stub();
    renderPage();
    await flush();
    await sendEdit();
    view = poolSettingsView({ last: result({ state: "running" }) });
    await wait(200_000);
    expect(screen.queryByText(/No answer from the server/)).toBeNull();
  });

  it("409: a request is already in progress; 400: the message received", async () => {
    const f = stub();
    renderPage();
    await flush();
    postStatus = 409;
    postBody = { error: { code: "request_pending", message: "A request is already in progress: wait for its result." } };
    await sendEdit();
    expect(screen.getByText("A request is already in progress: wait for its result.")).toBeInTheDocument();
    const n = settingsReads(f);
    await wait(10_000);
    expect(settingsReads(f)).toBe(n);

    postStatus = 400;
    postBody = { error: { code: "settings_refused", message: "the settings changed since the page was opened, reload it" } };
    await click(within(block()).getByRole("button", { name: "Apply" }));
    expect(screen.getByText("The settings changed since the page was opened, reload it.")).toBeInTheDocument();
  });

  it("unmount while waiting: no more reads", async () => {
    const f = stub();
    const r = renderPage();
    await flush();
    await sendEdit();
    await wait(4_000);
    r.unmount();
    const n = f.mock.calls.length;
    await wait(60_000);
    expect(f.mock.calls.length).toBe(n);
  });

  it("a request of this console pending on load: the page waits for its result", async () => {
    view = poolSettingsView({ pending: "r9" });
    const f = stub();
    renderPage();
    await flush();
    expect(within(block()).getByRole("button", { name: "Edit" })).toBeDisabled();
    view = poolSettingsView({ last: result({ id: "r9", state: "applied" }) });
    await wait(2_000);
    expect(screen.getByText("Applied")).toBeInTheDocument();
    const n = settingsReads(f);
    await wait(20_000);
    expect(settingsReads(f)).toBe(n);
  });
});

describe("Pool settings: the page says only what it knows", () => {
  async function sendEdit() {
    await openEdit();
    await type(within(block()).getByRole("textbox", { name: "Pool size" }), "15");
    await click(within(block()).getByRole("button", { name: "Apply" }));
  }
  const UNREACHABLE = "The console can no longer reach the server: we do not know whether the request was taken. Check with \"sudo basalith pool show\".";

  it("failing reads while waiting: the error shows, and at the end of the delay a sentence with no certainty", async () => {
    const f = stub();
    renderPage();
    await flush();
    await sendEdit();
    settingsStatus = 500;
    await wait(2_000);
    expect(screen.getByText("Could not read the result: Internal error, see the console log.")).toBeInTheDocument();
    await wait(134_000);
    expect(screen.queryByText(/No answer from the server/)).toBeNull();
    expect(screen.getByText(UNREACHABLE)).toBeInTheDocument();
    const n = settingsReads(f);
    await wait(20_000);
    expect(settingsReads(f)).toBe(n);
  });

  it("a read that succeeds again clears the error", async () => {
    stub();
    renderPage();
    await flush();
    await sendEdit();
    settingsStatus = 500;
    await wait(2_000);
    settingsStatus = 200;
    await wait(2_000);
    expect(screen.queryByText(/Could not read the result/)).toBeNull();
  });

  it("successful reads with no result for the ID: \"nothing was done\" is still said", async () => {
    stub();
    renderPage();
    await flush();
    await sendEdit();
    await wait(136_000);
    expect(screen.getByText(/No answer from the server, nothing was done/)).toBeInTheDocument();
    expect(screen.queryByText(UNREACHABLE)).toBeNull();
  });

  it("\"Apply\" inactive on opening: it says why", async () => {
    stub();
    renderPage();
    await flush();
    await openEdit();
    expect(within(block()).getByRole("button", { name: "Apply" })).toBeDisabled();
    expect(block()).toHaveTextContent("Nothing to change: edit a value to apply.");
  });

  it("\"Restart Postgres\" inactive with the maximum unchanged: it says why", async () => {
    stub();
    renderPage();
    await flush();
    const dlg = await openMax();
    expect(dlg).toHaveTextContent("Nothing to change: type a new maximum.");
    await type(within(dlg).getByRole("textbox", { name: "New maximum" }), "150");
    expect(dlg).not.toHaveTextContent("Nothing to change");
  });

  it("host name unknown: the dialog says so, with no button that is ever active", async () => {
    view = poolSettingsView({ host: "" });
    stub();
    renderPage();
    await flush();
    const dlg = await openMax();
    expect(dlg).toHaveTextContent("Server host name unknown: change the maximum with \"sudo basalith pool set --max-connections N\".");
    expect(within(dlg).queryByRole("button", { name: "Restart Postgres" })).toBeNull();
    expect(within(dlg).queryByRole("textbox", { name: /To confirm/ })).toBeNull();
  });

  it("refusal or failure with no message: a fallback text, no empty paragraph", async () => {
    stub();
    const { container } = renderPage();
    await flush();
    await sendEdit();
    view = poolSettingsView({ last: result({ state: "refused", message: "" }) });
    await wait(2_000);
    expect(screen.getByText("The server gave no reason: look at \"sudo journalctl -u basalith-pool-request\".")).toBeInTheDocument();
    for (const p of container.querySelectorAll("p")) expect(p.textContent?.trim()).not.toBe("");

    postBody = { id: "r2" };
    await sendEdit();
    view = poolSettingsView({ last: result({ id: "r2", state: "failed", message: "  " }) });
    await wait(2_000);
    expect(screen.getByText("The server gave no cause: check with \"sudo basalith pool show\" and \"sudo basalith doctor\".")).toBeInTheDocument();
    for (const p of container.querySelectorAll("p")) expect(p.textContent?.trim()).not.toBe("");
  });
});

describe("Pool settings: network cost", () => {
  it("idle: a single read of the settings in 20 s, besides the pool every 10 s", async () => {
    const f = stub();
    renderPage();
    await flush();
    await wait(20_000);
    expect(settingsReads(f)).toBe(1);
    expect(poolReads(f)).toBe(3);
  });

  it("idle under StrictMode: two reads of the settings, no more", async () => {
    const f = stub();
    render(<StrictMode>{page()}</StrictMode>);
    await flush();
    await wait(20_000);
    expect(settingsReads(f)).toBe(2);
  });

  it("while waiting: 10 reads in 20 s; after the final state, none", async () => {
    const f = stub();
    renderPage();
    await flush();
    await openEdit();
    await type(within(block()).getByRole("textbox", { name: "Pool size" }), "15");
    await click(within(block()).getByRole("button", { name: "Apply" }));
    const before = settingsReads(f);
    await wait(20_000);
    expect(settingsReads(f) - before).toBe(10);
    view = poolSettingsView({ last: result({ state: "applied" }) });
    await wait(2_000);
    const after = settingsReads(f);
    await wait(20_000);
    expect(settingsReads(f)).toBe(after);
  });

  it("hidden tab when idle: no read of the settings on return", async () => {
    const f = stub();
    renderPage();
    await flush();
    setVisibility("hidden");
    await wait(20_000);
    setVisibility("visible");
    await flush();
    expect(settingsReads(f)).toBe(1);
  });

  it("no inline style, in any state", async () => {
    stub();
    const { container } = renderPage();
    await flush();
    await openEdit();
    await type(within(block()).getByRole("textbox", { name: "Pool size" }), "30");
    expect(container.querySelector("[style]")).toBeNull();
    await click(within(block()).getByRole("button", { name: "Cancel" }));
    const dlg = await openMax();
    expect(dlg.querySelector("[style]")).toBeNull();
  });
});

describe("Pool settings: connection counts follow the English plural", () => {
  // One account capped at N, no database, no explorer: the pools open N connections.
  it.each([
    [1, "Today 1 connection, "],
    [2, "Today 2 connections, "],
  ])("%d connection(s) in the edit card and in the maximum dialog", async (n, today) => {
    view = poolSettingsView({
      values: { size: 10, reserve: 5, mode: "transaction", clients: 1000, maxConnections: n },
      usage: { bases: [], accountLimits: [n], explorerLimits: [], superuserReserved: 0, reserved: 0 },
    });
    stub();
    renderPage();
    await flush();
    await openEdit();
    const card = block();
    expect(card).toHaveTextContent(new RegExp(`The pools could open ${n} ${n === 1 ? "connection" : "connections"}`));
    expect(card).not.toHaveTextContent("1 connections");
    await click(within(card).getByRole("button", { name: "Cancel" }));
    const dlg = await openMax();
    expect(dlg).toHaveTextContent(today);
    expect(dlg).not.toHaveTextContent("1 connections");
  });
});

// In transaction mode, PgBouncer holds the requests while Postgres restarts:
// the texts say they wait. In session mode there is no pause: still a cut.
describe("Pool settings: restart held by PgBouncer", () => {
  async function sendEdit() {
    await openEdit();
    await type(within(block()).getByRole("textbox", { name: "Pool size" }), "15");
    await click(within(block()).getByRole("button", { name: "Apply" }));
  }
  const session = () => poolSettingsView({ values: { size: 10, reserve: 5, mode: "session", clients: 1000, maxConnections: 100 } });

  it("transaction mode: the footer and the dialog say the requests wait", async () => {
    stub();
    renderPage();
    await flush();
    expect(block()).toHaveTextContent("The Postgres maximum needs a restart: requests through PgBouncer wait a few seconds, none is refused.");
    expect(block()).not.toHaveTextContent("all databases are cut off");
    const dlg = await openMax();
    expect(dlg).toHaveTextContent("Postgres restarts: requests wait a few seconds");
    expect(dlg).toHaveTextContent("PgBouncer holds the requests while Postgres restarts: queries in progress finish first, new ones wait, none is refused. If a transaction lasts more than 30 s, nothing is changed and this page names it. Connections made straight to Postgres are cut.");
    expect(dlg).not.toHaveTextContent("Queries in progress fail");
    expect(within(dlg).getByRole("list", { name: "Databases that wait" })).toBeInTheDocument();
  });

  it("session mode: the footer and the dialog still say the databases are cut off", async () => {
    view = session();
    stub();
    renderPage();
    await flush();
    expect(block()).toHaveTextContent("The Postgres maximum needs a restart: all databases are cut off for a few seconds.");
    const dlg = await openMax();
    expect(dlg).toHaveTextContent("Postgres restarts: all databases are cut off for a few seconds");
    expect(dlg).toHaveTextContent("Queries in progress fail and the applications reconnect.");
    expect(within(dlg).getByRole("list", { name: "Databases cut off" })).toBeInTheDocument();
  });

  it("result: held says the requests waited, otherwise the cut", async () => {
    stub();
    renderPage();
    await flush();
    await sendEdit();
    const b = { size: 10, reserve: 5, mode: "transaction", clients: 1000, maxConnections: 100 };
    view = poolSettingsView({ last: result({ state: "applied", restart: true, held: true, downtimeSeconds: 4.2, before: b, after: { ...b, maxConnections: 120 } }) });
    await wait(2_000);
    expect(screen.getByText("Postgres maximum changed from 100 to 120. Requests waited 4.2 s, none refused.")).toBeInTheDocument();

    postBody = { id: "r2" };
    await sendEdit();
    view = poolSettingsView({ last: result({ id: "r2", state: "applied", restart: true, downtimeSeconds: 4.2, before: b, after: { ...b, maxConnections: 120 } }) });
    await wait(2_000);
    expect(screen.getByText("Postgres maximum changed from 100 to 120. Postgres was cut off for 4.2 s.")).toBeInTheDocument();
  });
});
