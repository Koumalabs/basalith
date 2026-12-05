import { vi } from "vitest";
import type { Account, AccountCredentials, AccountsResponse, AccountTableRef, AccountWarning } from "../../api-types";

// Test data of the Accounts page (database "boutique", fictional host).
export const PW = "Zq8mT4vLx2Rk9pWn";
export const cred = (role = "boutique.sauvegarde"): AccountCredentials => ({
  role,
  password: PW,
  appUrl: `postgresql://${role}:${PW}@db.test.invalid:6432/boutique?sslmode=require`,
  sessionUrl: `postgresql://${role}:${PW}@db.test.invalid:6432/boutique_migrate?sslmode=require`,
  pgDump: `pg_dump --format=custom --file=boutique.dump "postgresql://${role}:${PW}@db.test.invalid:6432/boutique_migrate?sslmode=require"`,
});

export const TABLES: AccountTableRef[] = [
  { schema: "public", table: "clients" },
  { schema: "public", table: "commandes" },
  { schema: "ventes", table: "factures" },
];

const grant = (schema: string, table: string, r: Partial<Record<"select" | "insert" | "update" | "delete", boolean>>) => ({
  schema, table, select: false, insert: false, update: false, delete: false, ...r,
});

function account(name: string, p: Partial<Account>): Account {
  return {
    name, role: `boutique.${name}`, preset: "read", marked: "read", modified: false, unsafe: false, deleting: false,
    loginRemoved: false, allTables: true, tables: [], connLimit: 2, openConnections: 0, ...p,
  };
}

export const ACCOUNTS: Account[] = [
  account("lecteur", { openConnections: 1 }),
  account("outil", {
    preset: "custom", marked: "custom", allTables: false, connLimit: 5,
    tables: [grant("public", "clients", { select: true }), grant("public", "commandes", { select: true, insert: true }), grant("ventes", "factures", { select: true })],
  }),
  account("ecrivain", { preset: "write", marked: "write", connLimit: 3, openConnections: 2 }),
  account("bricole", {
    preset: "custom", marked: "read", modified: true, allTables: false,
    tables: [grant("public", "clients", { select: true, insert: true })],
  }),
  account("casse", { preset: "custom", marked: "write", modified: true, unsafe: true, allTables: false, tables: [grant("public", "clients", { select: true })] }),
  account("ferme", { preset: "custom", marked: "read", modified: true, loginRemoved: true, allTables: false, tables: [grant("public", "clients", { select: true })] }),
  account("vieux", { preset: "", marked: "", deleting: true, allTables: false, connLimit: 1 }),
];

export const WARNINGS: AccountWarning[] = [
  {
    kind: "security_definer", object: "public.payer(integer)", privileges: ["EXECUTE"], restrictable: true,
    text: "Function public.payer(integer) can write with the owner's rights, whichever account calls it",
  },
  {
    kind: "rls", object: "public.clients", privileges: [], restrictable: false,
    text: "pg_dump will fail: table public.clients has row-level security enabled",
  },
];

export const LIST: AccountsResponse = { owner: { role: "boutique" }, accounts: ACCOUNTS, tables: TABLES, warnings: WARNINGS };

export const json = (status: number, body?: unknown) =>
  body === undefined ? new Response(null, { status }) : new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

type Handler = (url: string, init: RequestInit | undefined) => Response | Promise<Response> | undefined;

// Fake server: `handle` answers first (undefined: default answer).
// By default: GET of the list → `list()`, POST of creation → 201, PUT → 200,
// regeneration → 200, DELETE → 204, restriction → 200.
export function mockAccounts(handle: Handler = () => undefined, list: () => AccountsResponse = () => LIST) {
  const f = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url, init) => {
    const u = String(url);
    const hit = await handle(u, init);
    if (hit) return hit;
    const m = init?.method ?? "GET";
    if (m === "GET" && u.endsWith("/accounts")) return json(200, list());
    if (m === "POST" && u.endsWith("/accounts/restrict")) return json(200, { warnings: [] });
    if (m === "POST" && u.endsWith("/reset-password")) return json(200, { credentials: cred(`boutique.${u.split("/").at(-2)}`) });
    if (m === "POST" && u.endsWith("/accounts")) {
      const body = JSON.parse(String(init?.body)) as { name: string };
      return json(201, { credentials: cred(`boutique.${body.name}`) });
    }
    if (m === "PUT") return json(200, {});
    if (m === "DELETE") return json(204);
    return json(404, { error: { code: "not_found", message: "Not found." } });
  });
  vi.stubGlobal("fetch", f);
  return f;
}

export const calls = (f: ReturnType<typeof mockAccounts>, method: string, end = "") =>
  f.mock.calls.filter(([u, i]) => (i?.method ?? "GET") === method && String(u).endsWith(end));
export const listReads = (f: ReturnType<typeof mockAccounts>) => calls(f, "GET", "/accounts").length;
export const bodyOf = (c: [string, RequestInit?]) => JSON.parse(String(c[1]?.body));
