// Tour of the console demo (not part of npm test): every route of
// src/routes.tsx under /demo/, for the projects shop, blog and analytics, at
// 1440x900 and at 390x844. For each page it records console errors and
// warnings, failed requests, error text in the page, horizontal scroll, and a
// screenshot. Then, on /demo/, /demo/projects/shop and a table page, it
// counts the requests per URL over 15 s after load: they must stay bounded
// (the console polls through the in-page API, not the network) and none may
// go to /api/.
//
// Usage (Playwright installed globally, a demo build served with /demo/* ->
// /demo/index.html):
//   cd web && npm run build:demo
//   NODE_PATH=$(npm root -g) node web/scripts/demo-tour.mjs http://localhost:4400 /tmp/demo-tour
// Writes <out>/<viewport>-<page>.png and <out>/report.json; exits 1 on a finding.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

// NODE_PATH applies to require, not to import.
const require = createRequire(import.meta.url);
const { chromium } = require("playwright");

const [base = "http://localhost:4400", out = "demo-tour"] = process.argv.slice(2);
const root = base.replace(/\/$/, "");
mkdirSync(out, { recursive: true });

const PROJECTS = ["shop", "blog", "analytics"];
const TABLE = { shop: "public/orders", blog: "public/posts", analytics: "public/events" };
const VIEWPORTS = { desktop: { width: 1440, height: 900 }, mobile: { width: 390, height: 844 } };
const WATCH_MS = 15_000;
// Above this many requests for one URL in the 15 s, the page loops.
const MAX_PER_URL = 3;

// The routes, read from routes.tsx so that a new page is not forgotten.
function routePaths() {
  const src = readFileSync(join(dirname(fileURLToPath(import.meta.url)), "../src/routes.tsx"), "utf8");
  const paths = [...src.matchAll(/<Route\s+path="([^"]+)"/g)].map((m) => m[1]).filter((p) => p !== "*");
  const urls = [];
  for (const p of paths) {
    if (!p.includes(":name")) {
      urls.push(p);
      continue;
    }
    for (const name of PROJECTS) {
      urls.push(p.replace(":name", name).replace(":schema/:table", TABLE[name]));
    }
  }
  return urls;
}

const slug = (path) => (path === "/" ? "home" : path.slice(1).replaceAll("/", "_"));

// Waits for the page to settle: no network for 500 ms, nothing busy, no
// "Loading" text, for 15 s at most (a page that never settles is a finding).
async function settle(page) {
  const start = Date.now();
  let settled = true;
  try {
    await page.waitForLoadState("networkidle", { timeout: 15_000 });
  } catch {
    settled = false;
  }
  try {
    await page.waitForFunction(
      () => !document.querySelector('[aria-busy="true"]') && !/Loading/.test(document.querySelector("#root")?.innerText ?? ""),
      undefined,
      { timeout: Math.max(1000, 15_000 - (Date.now() - start)) },
    );
  } catch {
    settled = false;
  }
  await page.waitForTimeout(500);
  return settled;
}

function watch(page) {
  const seen = { console: [], failed: [], api: [], requests: [] };
  page.on("console", (m) => {
    if (m.type() === "error" || m.type() === "warning") seen.console.push(`${m.type()}: ${m.text()}`);
  });
  page.on("pageerror", (e) => seen.console.push(`pageerror: ${e.message}`));
  page.on("requestfailed", (r) => seen.failed.push(`${r.url()} ${r.failure()?.errorText ?? ""}`));
  page.on("response", (r) => {
    if (r.status() >= 400) seen.failed.push(`${r.status()} ${r.url()}`);
  });
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.pathname.startsWith("/api/")) seen.api.push(r.url());
    seen.requests.push({ at: Date.now(), url: r.url() });
  });
  return seen;
}

// Error text the console shows: alerts, and the texts of a failed page.
async function pageErrors(page) {
  return page.evaluate(() => {
    const out = [];
    for (const el of document.querySelectorAll('[role="alert"]')) {
      const t = el.textContent?.trim();
      if (t) out.push(`alert: ${t.slice(0, 200)}`);
    }
    const text = document.body.innerText;
    for (const re of [/Internal error[^\n]*/, /Unexpected error[^\n]*/, /Unknown route[^\n]*/, /Page not found/, /Something went wrong[^\n]*/]) {
      const m = re.exec(text);
      if (m) out.push(`text: ${m[0].slice(0, 200)}`);
    }
    return out;
  });
}

async function horizontalScroll(page) {
  return page.evaluate(() => {
    const d = document.documentElement;
    const over = [];
    if (d.scrollWidth > d.clientWidth + 1) over.push(`document ${d.scrollWidth} > ${d.clientWidth}`);
    // Page-level boxes wider than the window (tables and code scroll inside
    // their own box, which is fine).
    for (const el of document.querySelectorAll("#root *")) {
      const r = el.getBoundingClientRect();
      if (r.width > 0 && r.right > d.clientWidth + 1 && getComputedStyle(el).position !== "fixed") {
        let clipped = false;
        for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
          const s = getComputedStyle(p);
          if (s.overflowX !== "visible" && p.getBoundingClientRect().right <= d.clientWidth + 1) {
            clipped = true;
            break;
          }
        }
        if (!clipped) {
          over.push(`${el.tagName.toLowerCase()}${el.className && typeof el.className === "string" ? "." + el.className.split(" ").slice(0, 3).join(".") : ""} right=${Math.round(r.right)}`);
          if (over.length > 5) break;
        }
      }
    }
    return over;
  });
}

const browser = await chromium.launch();
const report = { base: root, pages: [], traffic: [], findings: 0 };

for (const [vp, size] of Object.entries(VIEWPORTS)) {
  const ctx = await browser.newContext({ viewport: size, deviceScaleFactor: 1 });
  for (const path of routePaths()) {
    const page = await ctx.newPage();
    const seen = watch(page);
    const url = `${root}/demo${path === "/" ? "/" : path}`;
    await page.goto(url, { waitUntil: "load" });
    const settled = await settle(page);
    const entry = {
      viewport: vp,
      path,
      finalPath: new URL(page.url()).pathname,
      settled,
      console: seen.console,
      failed: seen.failed,
      api: seen.api,
      errors: await pageErrors(page),
      hscroll: await horizontalScroll(page),
      shot: `${vp}-${slug(path)}.png`,
    };
    await page.screenshot({ path: join(out, entry.shot) });
    const bad = !settled || entry.console.length || entry.failed.length || entry.api.length || entry.errors.length || entry.hscroll.length;
    if (bad) report.findings++;
    console.log(`${bad ? "FAIL" : "ok  "} ${vp} ${path}${entry.finalPath !== `/demo${path === "/" ? "/" : path}` ? ` -> ${entry.finalPath}` : ""}`);
    for (const k of ["console", "failed", "api", "errors", "hscroll"]) for (const l of entry[k]) console.log(`     ${k}: ${l}`);
    if (!settled) console.log("     did not settle in 15 s");
    report.pages.push(entry);
    await page.close();
  }
  await ctx.close();
}

// Requests per URL over 15 s after load.
const ctx = await browser.newContext({ viewport: VIEWPORTS.desktop });
for (const path of ["/", "/projects/shop", "/projects/shop/tables/public/orders"]) {
  const page = await ctx.newPage();
  const seen = watch(page);
  await page.goto(`${root}/demo${path}`, { waitUntil: "load" });
  await settle(page);
  const from = Date.now();
  await page.waitForTimeout(WATCH_MS);
  const counts = {};
  for (const r of seen.requests) if (r.at >= from) counts[r.url] = (counts[r.url] ?? 0) + 1;
  const loadCount = seen.requests.filter((r) => r.at < from).length;
  const loops = Object.entries(counts).filter(([, n]) => n > MAX_PER_URL);
  const bad = loops.length > 0 || seen.api.length > 0;
  if (bad) report.findings++;
  report.traffic.push({ path, requestsAtLoad: loadCount, inWindow: counts, api: seen.api, windowMs: WATCH_MS });
  console.log(`${bad ? "FAIL" : "ok  "} traffic ${path}: ${loadCount} requests until settled, ${Object.values(counts).reduce((a, b) => a + b, 0)} in the next ${WATCH_MS / 1000} s, ${seen.api.length} to /api/`);
  for (const [u, n] of Object.entries(counts)) console.log(`     ${n} x ${u}`);
  await page.close();
}
await ctx.close();
await browser.close();

writeFileSync(join(out, "report.json"), JSON.stringify(report, null, 2));
console.log(`${report.pages.length} pages, ${report.findings} with findings; screenshots and report.json in ${out}`);
process.exit(report.findings > 0 ? 1 : 0);
