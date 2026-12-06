import { readFileSync } from "node:fs";
import { expect, test } from "vitest";
import { INSTALL_COMMAND, INSTALL_SCRIPT_URL } from "../src/config";

test("install.sh redirects to the latest release asset", () => {
  const v = JSON.parse(readFileSync("vercel.json", "utf8"));
  expect(v.redirects).toContainEqual({
    source: "/install.sh",
    destination: "https://github.com/Koumalabs/basalith/releases/latest/download/install.sh",
    permanent: false,
  });
});

test("no response says noindex after launch", () => {
  const v = JSON.parse(readFileSync("vercel.json", "utf8"));
  expect(JSON.stringify(v.headers)).not.toContain("X-Robots-Tag");
});

test("robots.txt allows everything and names the sitemap", () => {
  expect(readFileSync("public/robots.txt", "utf8")).toBe(
    "User-agent: *\nAllow: /\n\nSitemap: https://basalith.dev/sitemap-index.xml\n",
  );
});

test("config builds the command from the domain", () => {
  expect(INSTALL_COMMAND).toBe("curl -fsSL https://basalith.dev/install.sh | sh");
  expect(INSTALL_SCRIPT_URL).toBe(
    "https://github.com/Koumalabs/basalith/releases/latest/download/install.sh",
  );
});

// Vercel's path-to-regexp source as a RegExp: enough for the patterns this file
// uses (":name" segments, ":name*", and a named group with a regex).
function sourceRegExp(source: string): RegExp {
  const re = source
    .replace(/:(\w+)(\([^)]*(?:\([^)]*\)[^)]*)*\))/g, "$2")
    .replace(/\/:(\w+)\*/g, "(?:/.*)?")
    .replace(/:(\w+)/g, "[^/]+");
  return new RegExp(`^${re}$`);
}

test("deep links under /demo/ get the demo app, its asset files never do", () => {
  const v = JSON.parse(readFileSync("vercel.json", "utf8"));
  const demo = v.rewrites.filter((r: { destination: string }) => r.destination === "/demo/index.html");
  const rewritten = (path: string) => demo.some((r: { source: string }) => sourceRegExp(r.source).test(path));
  for (const path of ["/demo", "/demo/", "/demo/projects/shop/sql", "/demo/server"]) expect(rewritten(path), path).toBe(true);
  // A file missing after a redeploy must be a 404, not index.html.
  for (const path of ["/demo/assets/pglite-old.wasm", "/demo/assets/index-old.js"]) expect(rewritten(path), path).toBe(false);
});

test("the demo's hashed assets are cached for a year", () => {
  const v = JSON.parse(readFileSync("vercel.json", "utf8"));
  const rule = v.headers.find((h: { source: string }) => sourceRegExp(h.source).test("/demo/assets/pglite-abc123.wasm") && h.source !== "/(.*)");
  expect(rule?.headers).toContainEqual({ key: "Cache-Control", value: "public, max-age=31536000, immutable" });
  expect(sourceRegExp(rule.source).test("/demo/index.html")).toBe(false);
});

test("the site build makes the demo before the site", () => {
  const p = JSON.parse(readFileSync("package.json", "utf8"));
  const steps = p.scripts.build.split("&&").map((s: string) => s.trim());
  expect(steps.findIndex((s: string) => s.includes("build:demo"))).toBeGreaterThanOrEqual(0);
  expect(steps.findIndex((s: string) => s.includes("build:demo"))).toBeLessThan(steps.indexOf("astro build"));
});
