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

test("every response says noindex before launch", () => {
  const v = JSON.parse(readFileSync("vercel.json", "utf8"));
  expect(v.headers).toContainEqual({
    source: "/(.*)",
    headers: [{ key: "X-Robots-Tag", value: "noindex" }],
  });
});

test("robots.txt disallows everything", () => {
  expect(readFileSync("public/robots.txt", "utf8")).toBe("User-agent: *\nDisallow: /\n");
});

test("config builds the command from the domain", () => {
  expect(INSTALL_COMMAND).toBe("curl -fsSL https://basalith.dev/install.sh | sh");
  expect(INSTALL_SCRIPT_URL).toBe(
    "https://github.com/Koumalabs/basalith/releases/latest/download/install.sh",
  );
});

test("every /demo/ route serves the demo app, files first", () => {
  const v = JSON.parse(readFileSync("vercel.json", "utf8"));
  expect(v.rewrites).toContainEqual({ source: "/demo/:path*", destination: "/demo/index.html" });
});

test("the site build runs the demo build first", () => {
  const p = JSON.parse(readFileSync("package.json", "utf8"));
  expect(p.scripts.build).toBe("npm --prefix ../web ci && npm --prefix ../web run build:demo && astro build");
  expect(p.scripts["build:site"]).toBe("astro build");
});
