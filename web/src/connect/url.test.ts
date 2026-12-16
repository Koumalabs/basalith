import { describe, expect, it } from "vitest";
import { connParams, maskUrl, urlParts } from "./url";

const U = "postgresql://monapp:p%40ss%2Fw@db.example.com:6432/monapp?sslmode=verify-full";

describe("url", () => {
  it("urlParts rebuilds the URL, encoded password included", () => {
    expect(urlParts(U, false).map((p) => p.text).join("")).toBe(U);
    expect(urlParts(U, false).find((p) => p.kind === "pw")?.text).toBe("p%40ss%2Fw");
  });
  it("masked urlParts: only the password changes", () => {
    expect(urlParts(U, true).map((p) => p.text).join("")).toBe(maskUrl(U));
  });
  it("unreadable URL: a single piece", () => {
    expect(urlParts("not a url", false)).toEqual([{ kind: "sep", text: "not a url" }]);
  });
  it("connParams: psql without a password", () => {
    const p = connParams(U, U.replace("/monapp?", "/monapp_migrate?"));
    expect(p).toMatchObject({ host: "db.example.com", port: "6432", db: "monapp", migrateDb: "monapp_migrate", user: "monapp", sslmode: "verify-full" });
    expect(p.psql).toBe('psql "postgresql://monapp@db.example.com:6432/monapp?sslmode=verify-full&sslrootcert=system"');
  });
  it("connParams: psql keeps sslmode=require as it is, without a domain", () => {
    const R = U.replace("verify-full", "require");
    expect(connParams(R, R).psql).toBe('psql "postgresql://monapp@db.example.com:6432/monapp?sslmode=require"');
  });
});
