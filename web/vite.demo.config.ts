// Build of the console demo (basalith.dev/demo/): the same console, with a
// fake API in the browser (src/demo). Written into the site's public folder,
// which Vercel publishes with the site. The production console keeps
// vite.config.ts and never contains src/demo nor PGlite.
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// The demo page is demo.html in the sources (index.html is the console's) and
// index.html in the output, the file Vercel serves for /demo/.
const demoIndex: Plugin = {
  name: "basalith-demo-index",
  enforce: "post",
  apply: "build",
  generateBundle(_, bundle) {
    const page = bundle["demo.html"];
    if (!page || page.type !== "asset") throw new Error("demo.html missing from the bundle");
    delete bundle["demo.html"];
    this.emitFile({ type: "asset", fileName: "index.html", source: page.source });
  },
};

// Dev server: every page under /demo/ is the single-page app, like the
// Vercel rewrite in site/vercel.json.
const demoFallback: Plugin = {
  name: "basalith-demo-fallback",
  apply: "serve",
  configureServer(server) {
    server.middlewares.use((raw, _res, next) => {
      // Without @types/node, IncomingMessage does not expose url and headers.
      const req = raw as unknown as { url?: string; headers: { accept?: string } };
      const url = req.url ?? "";
      if (req.headers.accept?.includes("text/html") && /^\/demo(\/|$)/.test(url) && !/\.\w+(\?|$)/.test(url)) {
        req.url = "/demo/demo.html";
      }
      next();
    });
  },
};

export default defineConfig({
  base: "/demo/",
  plugins: [react(), tailwindcss(), demoIndex, demoFallback],
  // PGlite loads its wasm and data files by URL: pre-bundling breaks them.
  optimizeDeps: { exclude: ["@electric-sql/pglite"] },
  // Each project's database runs in a module worker (src/demo/pg.worker.ts),
  // which imports PGlite dynamically: the worker bundle is split, so ES.
  worker: { format: "es" },
  build: {
    outDir: "../site/public/demo",
    emptyOutDir: true,
    modulePreload: { polyfill: false },
    assetsInlineLimit: 0,
    rollupOptions: { input: "demo.html" },
  },
});
