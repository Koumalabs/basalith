// @vitest-environment node
// The console shipped with Basalith (vite.config.ts) must not contain the
// demo's code nor PGlite: build both configs in memory and compare.
import { build, type Rollup } from "vite";
import { expect, test } from "vitest";

async function modules(configFile: string): Promise<{ ids: string[]; text: string }> {
  const out = (await build({
    configFile,
    logLevel: "silent",
    build: { write: false },
  })) as Rollup.RollupOutput | Rollup.RollupOutput[];
  const outputs = (Array.isArray(out) ? out : [out]).flatMap((o) => o.output);
  const ids = outputs.flatMap((o) => (o.type === "chunk" ? o.moduleIds : []));
  const text = outputs
    .map((o) => (o.type === "chunk" ? o.code : typeof o.source === "string" ? o.source : ""))
    .join("\n");
  return { ids, text };
}

const isDemo = (id: string) => id.includes("/src/demo/");
const isPglite = (id: string) => id.toLowerCase().includes("pglite");

test("the production console bundle has no demo code and no PGlite", async () => {
  const prod = await modules("vite.config.ts");
  expect(prod.ids.length).toBeGreaterThan(10);
  expect(prod.ids.filter(isDemo)).toEqual([]);
  expect(prod.ids.filter(isPglite)).toEqual([]);
  expect(prod.text).not.toMatch(/pglite/i);
  expect(prod.text).not.toContain("installFetch");
  expect(prod.text).not.toContain("fictional data, reset when you reload");
}, 120_000);

test("the check sees the demo code in the demo bundle", async () => {
  const demo = await modules("vite.demo.config.ts");
  expect(demo.ids.some((id) => id.endsWith("/src/demo/main.tsx"))).toBe(true);
  expect(demo.text).toContain("fictional data, reset when you reload");
}, 120_000);
