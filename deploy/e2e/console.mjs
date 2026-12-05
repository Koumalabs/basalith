// console.mjs: on the computer, with a real browser (Playwright's headless
// Chromium). Usage:
//   PW=<path to playwright-core> BASE=http://127.0.0.1:17400 \
//   EMAIL=... PASSWORD=... PROJECT=e2eapp OUT=<folder> node console.mjs
// 1. login, creation of the project PROJECT on /new-database (three steps:
//    name, ORM (Prisma 7 by default), connection), connection URLs kept in
//    OUT/connection.json (this folder is disposable: it holds a password);
// 2. on the project list: /api/v1 requests counted over 20 s, tab visible
//    (expected <= 4), then 20 s with the tab hidden (expected 0).
import { createRequire } from "node:module";
import { writeFileSync } from "node:fs";
const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PW);
const { BASE, EMAIL, PASSWORD, OUT } = process.env;
const PROJECT = process.env.PROJECT || "e2eapp";
const WINDOW = Number(process.env.WINDOW_MS || 20000);

const browser = await chromium.launch();
const context = await browser.newContext();
const page = await context.newPage();
const log = [];
page.on("request", (r) => {
  const u = new URL(r.url());
  if (u.pathname.startsWith("/api/v1")) log.push({ t: Date.now(), m: r.method(), p: u.pathname, q: u.search });
});

// CSP violations and browser console errors, over the whole session.
const csp = [];
const consoleErrors = [];
await context.addInitScript(() => {
  document.addEventListener("securitypolicyviolation", (e) => {
    console.error(`[csp] ${e.violatedDirective} ${e.blockedURI || ""}`);
  });
});
page.on("console", (m) => {
  if (m.text().startsWith("[csp]")) csp.push(m.text());
  else if (m.type() === "error") consoleErrors.push(m.text());
});

await page.goto(BASE + "/");
await page.getByLabel("Email").fill(EMAIL);
await page.getByLabel("Password").fill(PASSWORD);
await page.getByRole("button", { name: "Sign in" }).click();
await page.waitForURL((u) => !u.pathname.includes("login"), { timeout: 10000 }).catch(() => {});
await page.waitForLoadState("networkidle");
console.log("after login:", page.url());
await page.screenshot({ path: OUT + "/console-1-list.png" });

// MODE=status (v3, docs/verify-server-status.md): counts per path and request
// on /server (STATUS_MS, 70 s by default: longer than the 60 s polling), then
// on the home page (WINDOW_MS), CSP violations, chart paths.
if (process.env.MODE === "status") {
  // The page scrolls in an inner container: a tall window captures everything.
  await page.setViewportSize({ width: 1280, height: Number(process.env.VIEWPORT_H || 2400) });
  const count = async (path, ms, shot) => {
    log.length = 0;
    const t0 = Date.now();
    await page.goto(BASE + path);
    await page.waitForTimeout(ms);
    const by = {};
    for (const r of log) {
      const k = `${r.m} ${r.p}${r.q}`;
      (by[k] ||= []).push(((r.t - t0) / 1000).toFixed(1));
    }
    console.log(`${path}, ${ms / 1000} s with no action: ${log.length} /api/v1 requests`);
    for (const [k, ts] of Object.entries(by)) console.log(`  ${ts.length} x ${k} at +${ts.join(", +")} s`);
    const first20 = log.filter((r) => r.t - t0 <= 20000).length;
    console.log(`  of which ${first20} in the first 20 seconds`);
    if (shot) await page.screenshot({ path: OUT + "/" + shot, fullPage: true });
    return log.slice();
  };
  await count("/server", Number(process.env.STATUS_MS || 70000), "status-1.png");
  const charts = await page.evaluate(() =>
    [...document.querySelectorAll("svg[aria-label]")].map((s) => ({
      label: s.getAttribute("aria-label"),
      paths: s.querySelectorAll("path").length,
      d: [...s.querySelectorAll("path")].map((p) => (p.getAttribute("d") || "").length),
    })),
  );
  console.log(`SVG charts: ${charts.length}`);
  for (const c of charts) console.log(`  ${c.paths} path(s), lengths ${c.d.join("/")}: ${c.label}`);
  const empty = await page.locator("text=No readings yet.").count();
  console.log(`empty charts ("No readings yet."): ${empty}`);
  await count("/", WINDOW, "status-2-home.png");
  console.log(`CSP violations: ${csp.length}`);
  for (const v of csp) console.log("  " + v);
  console.log(`browser console errors: ${consoleErrors.length}`);
  for (const v of consoleErrors) console.log("  " + v.slice(0, 200));
  await browser.close();
  process.exit(0);
}

if (PROJECT !== "-") {
  await page.goto(BASE + "/new-database");
  // Step 1: the name; step 2: the ORM (Prisma 7 by default, kept as is).
  await page.getByLabel("Database name").fill(PROJECT);
  await page.getByRole("button", { name: "Continue" }).click();
  const [resp] = await Promise.all([
    page.waitForResponse((r) => r.url().endsWith("/api/v1/projects") && r.request().method() === "POST"),
    page.getByRole("button", { name: "Create the database" }).click(),
  ]);
  console.log("creation:", resp.status());
  const body = await resp.json();
  writeFileSync(OUT + "/connection.json", JSON.stringify(body.connection, null, 2), { mode: 0o600 });
  // Step 3: the page shows "<name> is ready" (the password is not printed).
  await page.getByRole("heading", { name: `${PROJECT} is ready` }).waitFor({ timeout: 10000 });
  console.log("step 3:", `${PROJECT} is ready`);
  await page.waitForLoadState("networkidle");
  await page.screenshot({ path: OUT + "/console-2-connect.png", fullPage: true });
}

// Count on the project list.
await page.goto(BASE + "/");
await page.waitForLoadState("networkidle");
const vis = await page.evaluate(() => document.visibilityState);
let start = Date.now();
const before = log.length;
// The requests of the page load count: we start again from a reload.
log.length = 0;
start = Date.now();
await page.reload();
await page.waitForTimeout(WINDOW);
const visible = log.filter((r) => r.t >= start);
console.log(`tab ${vis}, ${WINDOW / 1000} s: ${visible.length} /api/v1 requests`);
for (const r of visible) console.log(`  +${((r.t - start) / 1000).toFixed(1)} s ${r.m} ${r.p}`);
await page.screenshot({ path: OUT + "/console-3-project-list.png" });

// Hidden tab: a second tab comes to the front.
const other = await context.newPage();
await other.goto("about:blank");
await other.bringToFront();
await page.waitForTimeout(500);
let hiddenState = await page.evaluate(() => document.visibilityState);
let method = "second tab in front";
if (hiddenState !== "hidden") {
  // Headless: switching tabs does not change visibilityState. We then emulate
  // what the browser does: visibilityState = hidden, then the visibilitychange
  // event.
  await page.evaluate(() => {
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => "hidden" });
    Object.defineProperty(document, "hidden", { configurable: true, get: () => true });
    document.dispatchEvent(new Event("visibilitychange"));
  });
  hiddenState = await page.evaluate(() => document.visibilityState);
  method = "emulated visibilityState + visibilitychange (headless does not hide the tab)";
}
const hstart = Date.now();
await page.waitForTimeout(WINDOW);
const hidden = log.filter((r) => r.t >= hstart);
console.log(`tab ${hiddenState} (${method}), ${WINDOW / 1000} s: ${hidden.length} /api/v1 requests`);
for (const r of hidden) console.log(`  +${((r.t - hstart) / 1000).toFixed(1)} s ${r.m} ${r.p}`);
await browser.close();
