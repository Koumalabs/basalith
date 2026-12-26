import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import type { UpdateComponent, UpdateRun, UpdatesResponse, UpdatesState } from "../../api-types";
import UpdatesCard from "./UpdatesCard";
import { page } from "./useInstall";
import { json } from "./testFixture";
import { legacyClasses } from "../../testkit/legacy";
import { traits } from "../../testkit/traits";

const NOW = new Date(2026, 10, 17, 10, 0, 0);
const PATH = "/api/v1/server/updates";
const NEW = "v1.5.0";
const iso = (msAgo = 0) => new Date(Date.now() - msAgo).toISOString();

const COMPONENTS: UpdateComponent[] = [
  { name: "postgres", installed: "18.6", latest: "18.7", kind: "new" },
  { name: "pgbouncer", installed: "1.24.1", latest: "1.24.1", kind: "none" },
  { name: "valkey", installed: "9.2.1", latest: "9.2.2", kind: "new" },
];
const same = COMPONENTS.map((c): UpdateComponent => ({ ...c, latest: c.installed, kind: "none" }));

const state = (b: Partial<UpdatesState["basalith"]> = {}): UpdatesState => ({
  checkedAt: new Date(2026, 10, 17, 2, 30).toISOString(),
  basalith: { status: "ok", installed: "v1.4.1", latest: NEW, securitySince: "", postgres: "18.7", pgbouncer: "1.24.1", summary: "Postgres 18.7 fixes two bugs.", security: false, ...b },
  postgres: { status: "ok", embedded: "18.6", upstream: "18.6" },
  reboot: { required: false },
  ubuntu: { status: "ok", unattended: true, securityPending: 0 },
});
const run = (over: Partial<UpdateRun>): UpdateRun => ({
  id: "req-1", from: "v1.4.1", version: NEW, state: "running", step: "prepare", startedAt: iso(), at: iso(), elapsedSeconds: 0, ...over,
});

// The fake server: what GET answers, how it fails, and what was asked.
let body: UpdatesResponse;
let down: boolean;
let post: () => Response;
let reads: { at: number; poll: boolean }[];
let posts: unknown[];

function serve(over: Partial<UpdatesResponse> = {}) {
  body = { state: state(), attempts: [], auto: true, network: true, hour: "04:00", components: COMPONENTS, poolMode: "transaction", install: { ready: true }, run: null, pending: null, ...over };
}
const visibility = (v: "visible" | "hidden") => {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => v });
  document.dispatchEvent(new Event("visibilitychange"));
};
const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
const open = async () => {
  const r = render(<MemoryRouter><UpdatesCard /></MemoryRouter>);
  await pass(0);
  return r;
};
const panel = () => document.querySelector<HTMLElement>("[data-upd-panel]")!;
const comp = (label: string) => within(panel()).getByText(label, { selector: "[data-upd-comp] b" }).closest("li")! as HTMLElement;
const button = () => within(panel()).queryByRole("button", { name: `Install ${NEW}` });
const dialog = () => screen.getByRole("dialog", { name: `Install Basalith ${NEW}` });
const confirm = async () => {
  fireEvent.click(button()!);
  fireEvent.click(within(dialog()).getByRole("button", { name: `Install ${NEW}` }));
  await pass(0);
};

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
  vi.setSystemTime(NOW);
  visibility("visible");
  down = false; reads = []; posts = [];
  post = () => json({ id: "req-1" }, 202);
  serve();
  vi.spyOn(page, "reload").mockImplementation(() => {});
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    if (init.method === "POST") {
      expect(url).toBe(`${PATH}/install`);
      posts.push(JSON.parse(String(init.body)));
      return post();
    }
    expect(url).toBe(PATH);
    reads.push({ at: Date.now(), poll: (init.headers as Record<string, string>)["X-Basalith-Poll"] === "1" });
    if (down) throw new TypeError("Failed to fetch");
    return json(body);
  }));
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("a version to install", () => {
  it("one button, each service before and after, and what the applications see", async () => {
    await open();
    expect(within(panel()).getByRole("heading", { level: 3 })).toHaveTextContent(`Basalith ${NEW} is available`);
    expect(panel()).toHaveTextContent("Postgres 18.7 fixes two bugs.");
    expect(within(panel()).getAllByRole("button", { name: /^Install/ })).toHaveLength(1);
    expect(comp("Basalith")).toHaveTextContent(`v1.4.1 to ${NEW}`);
    expect(comp("Basalith")).toHaveTextContent("the console restarts");
    expect(comp("Postgres")).toHaveTextContent("18.6 to 18.7");
    expect(comp("Postgres")).toHaveTextContent("restarts, requests wait a few seconds");
    expect(comp("PgBouncer")).toHaveTextContent("1.24.1");
    expect(comp("PgBouncer")).toHaveTextContent("no new version");
    expect(comp("Valkey")).toHaveTextContent("restarts, keys are kept");
    expect(within(panel()).getByText("sudo basalith upgrade", { selector: "code" })).toBeInTheDocument();
    expect(within(panel()).getByRole("button", { name: "Copy sudo basalith upgrade" })).toBeInTheDocument();
  });

  it("same version, another image: said, not shown as a new version", async () => {
    serve({ components: [{ name: "postgres", installed: "18.6", latest: "18.6", kind: "rebuilt" }, { name: "pgbouncer", installed: "1.24.1", kind: "unknown" }] });
    await open();
    expect(comp("Postgres")).toHaveTextContent("18.6 rebuilt");
    expect(comp("PgBouncer")).toHaveTextContent("may restart, connections refused for a few seconds");
  });

  it("security version: same button, and what the night will do", async () => {
    serve({ state: state({ status: "warning", security: true }) });
    await open();
    expect(panel()).toHaveTextContent("security update");
    expect(panel()).toHaveTextContent("Will install tonight at 04:00 (server time).");
    expect(button()).not.toBeNull();
  });

  it.each<["network" | "running" | "settings", RegExp, string | null]>([
    ["network", /network check is turned off/, "sudo basalith upgrade"],
    ["settings", /settings are unreadable/, "sudo basalith doctor"],
    ["running", /Another Basalith command is changing the server/, null],
  ])("not from here (%s): why, and the command", async (why, text, cmd) => {
    serve({ install: { ready: false, why } });
    await open();
    expect(button()).toBeNull();
    expect(panel()).toHaveTextContent(text);
    if (cmd) expect(within(panel()).getByText(cmd, { selector: "code" })).toBeInTheDocument();
    else expect(panel().querySelector("code")).toBeNull();
  });

  it("an earlier update was interrupted: the command, even with nothing newer", async () => {
    serve({ state: state({ latest: "v1.4.1" }), components: same, install: { ready: false, why: "interrupted" } });
    await open();
    expect(panel()).toHaveTextContent(/An earlier update was interrupted/);
    expect(within(panel()).getByText("sudo basalith upgrade", { selector: "code" })).toBeInTheDocument();
    expect(panel()).not.toHaveTextContent("up to date");
    expect(within(panel()).getByRole("heading")).toHaveTextContent("Basalith needs attention");
  });

  it("no stroke on the panel, no old class", async () => {
    await open();
    expect(traits(panel())).toEqual([]);
    for (const el of panel().querySelectorAll("[data-upd-comp], ul")) expect(traits(el), el.textContent ?? "").toEqual([]);
    expect(await legacyClasses(panel())).toEqual([]);
  });
});

describe("nothing to install", () => {
  it("the installed versions, no button, no command", async () => {
    serve({ state: state({ latest: "v1.4.1", summary: "" }), components: same, install: { ready: false, why: "none" } });
    await open();
    expect(within(panel()).getByRole("heading", { level: 3 })).toHaveTextContent("Basalith is up to date");
    for (const [l, v] of [["Basalith", "v1.4.1"], ["Postgres", "18.6"], ["PgBouncer", "1.24.1"], ["Valkey", "9.2.1"]]) expect(comp(l)).toHaveTextContent(`${l}${v}`);
    expect(panel()).not.toHaveTextContent("no new version");
    expect(within(panel()).queryAllByRole("button")).toHaveLength(0);
  });

  it("cache off: no Valkey", async () => {
    serve({ components: COMPONENTS.slice(0, 2) });
    await open();
    expect(panel().querySelectorAll("[data-upd-comp]")).toHaveLength(3);
    expect(panel()).not.toHaveTextContent("Valkey");
  });
});

describe("the dialog", () => {
  it("what the applications see, the backup, no restart of the server, nothing to type", async () => {
    await open();
    fireEvent.click(button()!);
    const d = dialog();
    expect(d).toHaveTextContent("Connections through PgBouncer are kept");
    expect(d).toHaveTextContent("The keys are kept.");
    expect(within(d).queryByText("PgBouncer")).toBeNull();
    expect(d).toHaveTextContent("All databases are backed up first.");
    expect(d).toHaveTextContent("The server is not restarted.");
    expect(d.querySelectorAll("input")).toHaveLength(0);
    fireEvent.click(within(d).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(posts).toEqual([]);
  });

  it("one request, even with two clicks", async () => {
    await open();
    fireEvent.click(button()!);
    const go = within(dialog()).getByRole("button", { name: `Install ${NEW}` });
    fireEvent.click(go);
    fireEvent.click(go);
    await pass(0);
    expect(posts).toEqual([{ version: NEW }]);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("refused by the console: said in the dialog, and the page reads again", async () => {
    await open();
    post = () => json({ error: { code: "update_unavailable", message: "This version is no longer the one to install: reload the page." } }, 409);
    const before = reads.length;
    await confirm();
    expect(within(dialog()).getByRole("alert")).toHaveTextContent("This version is no longer the one to install");
    expect(reads.length).toBe(before + 1);
    expect(within(dialog()).getByRole("button", { name: "Cancel" })).toBeEnabled();
  });
});

describe("while it installs", () => {
  const started = async () => {
    await open();
    body = { ...body, pending: "req-1", install: { ready: false, why: "running" } };
    await confirm();
  };

  it("the step and the time, from the server", async () => {
    await started();
    expect(within(panel()).getByRole("heading", { level: 3 })).toHaveTextContent(`Installing Basalith ${NEW}`);
    expect(button()).toBeNull();
    const current = () => panel().querySelector("[aria-current=step]");
    expect(current()).toHaveTextContent("Downloading the version and checking its signature");
    body = { ...body, run: run({ step: "backup", elapsedSeconds: 72 }) };
    await pass(2000);
    expect(current()).toHaveTextContent("Backing up all databases");
    expect(panel()).toHaveTextContent("1 min 12 s");
    await pass(1000);
    expect(panel()).toHaveTextContent("1 min 13 s");
    body = { ...body, run: run({ step: "verify", elapsedSeconds: 80 }) };
    await pass(1000);
    expect(current()).toHaveTextContent("Checking that everything works");
  });

  it("going back: says so, without calling the install done", async () => {
    await started();
    body = { ...body, run: run({ step: "rollback" }) };
    await pass(2000);
    expect(panel().querySelector("[aria-current=step]")).toHaveTextContent("Putting Basalith v1.4.1 back");
    expect(within(panel()).getByRole("heading", { level: 3 })).toHaveTextContent("Going back to Basalith v1.4.1");
    expect(panel()).toHaveTextContent("The new version did not pass its checks");
  });

  it("the console restarts: no error, then the result and one reload", async () => {
    await started();
    body = { ...body, run: run({ step: "install" }) };
    await pass(2000);
    down = true;
    await pass(6000);
    expect(panel()).toHaveTextContent("The console is restarting");
    expect(document.body).not.toHaveTextContent(/unreachable|Last read failed|Could not read/);
    down = false;
    serve({ state: state({ installed: NEW }), components: same, install: { ready: false, why: "none" }, run: run({ state: "installed", step: "verify", downtimeSeconds: 3, held: true, cache: "kept", at: iso() }) });
    await pass(2000);
    expect(page.reload).toHaveBeenCalledTimes(1);
    await pass(120_000);
    expect(page.reload).toHaveBeenCalledTimes(1);
  });

  it("the console does not come back: what to look at", async () => {
    await started();
    body = { ...body, run: run({ step: "install" }) };
    await pass(2000);
    down = true;
    await pass(180_000);
    expect(within(panel()).getByText("sudo basalith status", { selector: "code" })).toBeInTheDocument();
  });

  it("opened during an update: followed, then reloaded", async () => {
    serve({ run: run({ step: "backup", elapsedSeconds: 40 }), pending: "req-1", install: { ready: false, why: "running" } });
    await open();
    await pass(0);
    expect(panel()).toHaveTextContent("40 s");
    serve({ run: run({ state: "installed" }) });
    await pass(2000);
    expect(page.reload).toHaveBeenCalledTimes(1);
  });

  it("never picked up: 135 s later, nothing was done", async () => {
    await open();
    await confirm();
    await pass(130_000);
    expect(within(panel()).getByRole("heading", { level: 3 })).toHaveTextContent("Installing");
    await pass(6_000);
    expect(document.body).toHaveTextContent("No answer from the server, nothing was done");
    expect(document.body).toHaveTextContent("sudo journalctl -u basalith-updates-request");
    expect(button()).not.toBeNull();
    expect(page.reload).not.toHaveBeenCalled();
  });

  it("reads failing for 135 s prove nothing: still waiting", async () => {
    await open();
    await confirm();
    down = true;
    await pass(200_000);
    expect(document.body).not.toHaveTextContent("nothing was done");
  });

  it("reads: 1 at rest over 20 s, 10 at most while it runs, none extends the session", async () => {
    await open();
    await pass(20_000);
    expect(reads).toHaveLength(1);
    body = { ...body, pending: "req-1" };
    await confirm();
    reads = [];
    body = { ...body, run: run({ step: "backup" }) };
    await pass(20_000);
    expect(reads.length).toBeGreaterThanOrEqual(9);
    expect(reads.length).toBeLessThanOrEqual(10);
    expect(reads.every((r) => r.poll)).toBe(true);
  });

  it("hidden tab or page left: no read", async () => {
    await started();
    reads = [];
    act(() => visibility("hidden"));
    await pass(20_000);
    expect(reads).toHaveLength(0);
    act(() => visibility("visible"));
    await pass(0);
    expect(reads).toHaveLength(1);
    cleanup();
    reads = [];
    await pass(20_000);
    expect(reads).toHaveLength(0);
  });
});

describe("the result", () => {
  const result = async (over: Partial<UpdateRun>, r: Partial<UpdatesResponse> = {}) => {
    serve({ run: run({ at: iso(60_000), ...over }), ...r });
    await open();
    return document.querySelector<HTMLElement>("[data-upd-outcome]")!;
  };
  const done = { state: state({ installed: NEW }), components: same, install: { ready: false, why: "none" } } satisfies Partial<UpdatesResponse>;

  it("installed: the measured wait and the cache", async () => {
    const o = await result({ state: "installed", downtimeSeconds: 3, held: true, cache: "kept" }, done);
    expect(o).toHaveTextContent(`Basalith ${NEW} is installed`);
    expect(o).toHaveTextContent("Requests waited 3 s, none was refused. The cache keys were kept.");
    expect(page.reload).not.toHaveBeenCalled();
  });
  it("installed: downtime, emptied cache and why", async () => {
    const o = await result({ state: "installed", downtimeSeconds: 12, cache: "emptied", cacheWhy: "the copy took more than 60 s" }, done);
    expect(o).toHaveTextContent("Downtime: 12 s. The cache was emptied: the copy took more than 60 s.");
  });
  it("installed without any downtime", async () => {
    expect(await result({ state: "installed" }, done)).toHaveTextContent("No downtime was measured.");
  });
  it("refused: nothing was changed, once, and why", async () => {
    const o = await result({ state: "refused", message: "A transaction lasts more than 30 s. Nothing was changed." });
    expect(o).toHaveTextContent(`Basalith ${NEW} was not installed: nothing was changed`);
    expect(o).toHaveTextContent("A transaction lasts more than 30 s.");
    expect(o.textContent!.match(/nothing was changed/gi)).toHaveLength(1);
    expect(button()).not.toBeNull();
  });
  it("failed: the previous version was put back, and why", async () => {
    const o = await result({ state: "failed", step: "rollback", message: "The pooler does not start." });
    expect(o).toHaveTextContent(`Basalith ${NEW} was not installed: the previous version was put back`);
    expect(o).toHaveTextContent("The pooler does not start.");
  });
  it("failed twice: does not claim that the previous version is back", async () => {
    const o = await result({ state: "failed", step: "rollback", inconsistent: true, message: "Going back failed." }, { install: { ready: false, why: "interrupted" } });
    expect(o).not.toHaveTextContent("was put back");
    expect(o).toHaveTextContent("could not be put back");
    expect(within(o).getByText("sudo basalith doctor", { selector: "code" })).toBeInTheDocument();
  });
  it("interrupted: the command, said once", async () => {
    const o = await result({ state: "interrupted", step: "install" }, { install: { ready: false, why: "interrupted" } });
    expect(o).toHaveTextContent("The update was interrupted");
    expect(screen.getAllByText("sudo basalith upgrade", { selector: "code" })).toHaveLength(1);
  });

  it("history: says what came from the console", async () => {
    serve({ attempts: [{ at: iso(60_000), version: NEW, result: "installed", source: "console", downtimeSeconds: 3, held: true, cache: "emptied" }, { at: iso(3_600_000), version: "v1.4.1", result: "installed" }] });
    await open();
    const [a, b] = document.querySelectorAll("[data-upd-hist] li");
    expect(a).toHaveTextContent(`${NEW} · from the console · requests waited 3 s · cache emptied`);
    expect(b).not.toHaveTextContent("from the console");
  });
});
