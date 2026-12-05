/// <reference types="vitest/config" />
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// emptyOutDir deletes dist/.gitkeep, tracked so that //go:embed compiles
// with no built interface: each build writes it again.
const keepGitkeep: Plugin = {
  name: "basalith-gitkeep",
  apply: "build",
  generateBundle() {
    this.emitFile({ type: "asset", fileName: ".gitkeep", source: "" });
  },
};

const consoleURL = "http://127.0.0.1:7400";

type ProxyEvents = {
  on(event: "proxyReq", fn: (req: { getHeader(name: string): unknown; setHeader(name: string, value: string): void }) => void): void;
};

export default defineConfig({
  plugins: [react(), tailwindcss(), keepGitkeep],
  build: {
    outDir: "../internal/console/dist",
    emptyOutDir: true,
    modulePreload: { polyfill: false },
    assetsInlineLimit: 0,
  },
  server: {
    proxy: {
      "/api": {
        target: consoleURL,
        changeOrigin: true,
        // changeOrigin rewrites Host but not Origin: the console would then
        // refuse the login (403 csrf, Origin ≠ Host).
        configure: (proxy) => {
          // Without @types/node, ProxyServer does not expose its EventEmitter methods.
          (proxy as unknown as ProxyEvents).on("proxyReq", (req) => {
            if (req.getHeader("origin")) req.setHeader("origin", consoleURL);
          });
        },
      },
    },
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test-setup.ts"],
  },
});
