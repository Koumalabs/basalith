// Accounts of a database (internal/api/accounts.go and the engine rules it
// applies: engine/accounts.go). The validation order, codes and texts are
// those of the Go: API checks first (account name, connection cap), then the
// engine's (description, project, existing role, unknown table), whose
// messages carry the operation and the role ("create account \"shop.x\": ...").
import type {
  Account,
  AccountCredentials,
  AccountsResponse,
  AccountTableGrant,
  AccountWarning,
  CreatedAccount,
  ResetAccountPassword,
  RestrictResponse,
  UpdatedAccount,
} from "../api-types";
import { decodeStrict, type Decoded, type Fields } from "./decode";
import { revokePublic, syncAccount } from "./pg";
import { generatePassword, invalidRequest, isResponse, pathProject, poolerURL } from "./projects";
import { libpqRoot } from "../connect/url";
import { fail, noContent, ok, route, type DemoRequest, type DemoResponse } from "./router";
import { MIGRATE_SUFFIX, type DemoAccount, type DemoProject } from "./state";

const DEFAULT_CONN_LIMIT = 2;
const MIN_CONN_LIMIT = 1;
const MAX_CONN_LIMIT = 20;
const ACCOUNT_NAME_RE = /^[a-z][a-z0-9_]{0,20}$/;

const msgAccountConfirm = "The retyped name does not match: the account was not deleted.";

// Go's %q for the names that reach here.
const q = (s: string) => JSON.stringify(s);

const byName = <T extends { name: string }>(a: T, b: T) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
const byTable = (a: { schema: string; table: string }, b: { schema: string; table: string }) =>
  a.schema !== b.schema ? (a.schema < b.schema ? -1 : 1) : a.table < b.table ? -1 : a.table > b.table ? 1 : 0;

// engine.ValidateAccountName: null or the error text.
export function validateAccountName(name: string): string | null {
  return ACCOUNT_NAME_RE.test(name)
    ? null
    : `invalid account name: ${q(name)} must be 1 to 21 characters (lowercase letters, digits, _) and start with a letter`;
}

const specError = "invalid account description";

const grantFields: Fields = { schema: "string", table: "string", select: "bool", insert: "bool", update: "bool", delete: "bool" };
const specFields: Fields = { preset: "string", tables: { array: grantFields }, connLimit: "int" };

type Spec = { preset: string; tables: AccountTableGrant[]; connLimit: number };

// accountSpecIn.spec: the cap (2 when absent) and the grants.
function readSpec(d: Decoded): Spec | string {
  const n = (d.connLimit as number | undefined) ?? DEFAULT_CONN_LIMIT;
  if (n < MIN_CONN_LIMIT || n > MAX_CONN_LIMIT) {
    return `${specError}: the connection cap must be between ${MIN_CONN_LIMIT} and ${MAX_CONN_LIMIT} (got ${n})`;
  }
  const tables = ((d.tables as Decoded[] | undefined) ?? []).map((t) => ({
    schema: (t.schema as string | undefined) ?? "",
    table: (t.table as string | undefined) ?? "",
    select: Boolean(t.select), insert: Boolean(t.insert), update: Boolean(t.update), delete: Boolean(t.delete),
  }));
  return { preset: (d.preset as string | undefined) ?? "", tables, connLimit: n };
}

// engine.validateAccountSpec: what does not need the database.
function checkSpec(s: Spec): string | null {
  switch (s.preset) {
    case "read":
    case "write":
      return s.tables.length > 0 ? `${specError}: role ${s.preset} covers all tables, without a table list` : null;
    case "custom": {
      if (s.tables.length === 0) return `${specError}: a custom account must have at least one table`;
      const seen = new Set<string>();
      for (const t of s.tables) {
        if (!t.select && !t.insert && !t.update && !t.delete) return `${specError}: table ${t.schema}.${t.table} has no right`;
        const k = JSON.stringify([t.schema, t.table]);
        if (seen.has(k)) return `${specError}: table ${t.schema}.${t.table} appears twice`;
        seen.add(k);
      }
      return null;
    }
  }
  return `${specError}: unknown ready-made role ${q(s.preset)}`;
}

// grantAccount: every chosen table must be a table or view of the project.
function unknownTable(p: DemoProject, s: Spec): string | null {
  if (s.preset !== "custom") return null;
  for (const t of s.tables) {
    if (!p.relations.some((r) => r.schema === t.schema && r.table === t.table)) return `${specError}: unknown table ${t.schema}.${t.table}`;
  }
  return null;
}

export function accountBody(p: DemoProject, a: DemoAccount): Account {
  const custom = a.preset === "custom";
  return {
    name: a.name, role: `${p.name}.${a.name}`, preset: a.preset, marked: a.preset,
    modified: false, unsafe: false, deleting: false, loginRemoved: false,
    allTables: !custom, tables: custom ? [...a.tables].sort(byTable) : [],
    connLimit: a.connLimit, openConnections: a.openConnections,
  };
}

// engine.BuildAccountCredentials.
export function accountCredentials(base: string, name: string, password: string): AccountCredentials {
  const role = `${base}.${name}`;
  const url = poolerURL(role, password, base + MIGRATE_SUFFIX);
  const session = url + libpqRoot(new URL(url).searchParams.get("sslmode") ?? "");
  return {
    role, password,
    appUrl: poolerURL(role, password, base),
    sessionUrl: session,
    pgDump: `pg_dump --format=custom --file=${base}.dump "${session}"`,
  };
}

export function accountsList(p: DemoProject): AccountsResponse {
  return {
    owner: { role: p.name },
    accounts: [...p.accounts].sort(byName).map((a) => accountBody(p, a)),
    tables: [...p.relations].sort(byTable),
    warnings: p.warnings,
  };
}

const PATH = "/api/v1/projects/{name}/accounts";

// pathAccount: the project, then the account name (not yet the account).
function pathAccount(req: DemoRequest): { p: DemoProject; name: string } | DemoResponse {
  const bad = validateAccountName(req.params.account);
  // The project name is validated first; its existence is checked by the
  // engine, after the account name.
  const p = pathProject(req);
  if (isResponse(p) && p.status === 400) return p;
  if (bad) return fail(400, "invalid_account_name", bad);
  if (isResponse(p)) return p;
  return { p, name: req.params.account };
}

route("GET", PATH, (req) => {
  const p = pathProject(req);
  if (isResponse(p)) return p;
  return ok(accountsList(p));
});

route("POST", PATH, async (req) => {
  const name = req.params.name;
  const p = pathProject(req);
  if (isResponse(p) && p.status === 400) return p;
  const d = decodeStrict(req.body, { name: "string", ...specFields });
  if (!d) return invalidRequest();
  const acct = (d.name as string | undefined) ?? "";
  const badName = validateAccountName(acct);
  if (badName) return fail(400, "invalid_account_name", badName);
  const spec = readSpec(d);
  if (typeof spec === "string") return fail(400, "invalid_account_spec", spec);
  const role = `${name}.${acct}`;
  const op = `create account ${q(role)}`;
  const badSpec = checkSpec(spec);
  if (badSpec) return fail(400, "invalid_account_spec", `${op}: ${badSpec}`);
  if (isResponse(p)) return p;
  if (p.accounts.some((a) => a.name === acct)) {
    return fail(409, "account_exists", `${op}: the account already exists: a role ${q(role)} already exists`);
  }
  const unknown = unknownTable(p, spec);
  if (unknown) return fail(400, "invalid_account_spec", `${op}: ${unknown}`);
  const a: DemoAccount = {
    name: acct, preset: spec.preset as DemoAccount["preset"], tables: spec.preset === "custom" ? spec.tables : [],
    connLimit: spec.connLimit, openConnections: 0, createdAt: Date.now(),
  };
  p.accounts.push(a);
  // The role in the database, if it is open (otherwise when it opens).
  await syncAccount(p.name, acct, a);
  const body: CreatedAccount = { credentials: accountCredentials(p.name, acct, generatePassword()), account: accountBody(p, a) };
  return { status: 201, body };
});

route("PUT", `${PATH}/{account}`, async (req) => {
  const x = pathAccount(req);
  if (isResponse(x) && x.status === 400) return x;
  const d = decodeStrict(req.body, specFields);
  if (!d) return invalidRequest();
  const spec = readSpec(d);
  if (typeof spec === "string") return fail(400, "invalid_account_spec", spec);
  const role = `${req.params.name}.${req.params.account}`;
  const op = `change account ${q(role)}`;
  const badSpec = checkSpec(spec);
  if (badSpec) return fail(400, "invalid_account_spec", `${op}: ${badSpec}`);
  if (isResponse(x)) return x;
  const a = x.p.accounts.find((y) => y.name === x.name);
  if (!a) return fail(404, "account_not_found", `${op}: account not found: ${q(role)}`);
  const unknown = unknownTable(x.p, spec);
  if (unknown) return fail(400, "invalid_account_spec", `${op}: ${unknown}`);
  a.preset = spec.preset as DemoAccount["preset"];
  a.tables = spec.preset === "custom" ? spec.tables : [];
  a.connLimit = spec.connLimit;
  a.openConnections = Math.min(a.openConnections, a.connLimit);
  await syncAccount(x.p.name, a.name, a);
  const body: UpdatedAccount = { account: accountBody(x.p, a) };
  return ok(body);
});

route("POST", `${PATH}/{account}/reset-password`, (req) => {
  const x = pathAccount(req);
  if (isResponse(x)) return x;
  const role = `${x.p.name}.${x.name}`;
  if (!x.p.accounts.some((a) => a.name === x.name)) {
    return fail(404, "account_not_found", `regenerate the password of account ${q(role)}: account not found: ${q(role)}`);
  }
  const body: ResetAccountPassword = { credentials: accountCredentials(x.p.name, x.name, generatePassword()) };
  return ok(body);
});

route("DELETE", `${PATH}/{account}`, async (req) => {
  const x = pathAccount(req);
  if (isResponse(x) && x.status === 400) return x;
  const d = decodeStrict(req.body, { confirm: "string" });
  if (!d) return invalidRequest();
  if (((d.confirm as string | undefined) ?? "") !== req.params.account) return fail(400, "confirm_mismatch", msgAccountConfirm);
  if (isResponse(x)) return x;
  const i = x.p.accounts.findIndex((a) => a.name === x.name);
  const role = `${x.p.name}.${x.name}`;
  if (i < 0) return fail(404, "account_not_found", `delete account ${q(role)}: account not found: ${q(role)}`);
  x.p.accounts.splice(i, 1);
  await syncAccount(x.p.name, x.name, null);
  return noContent();
});

route("POST", `${PATH}/restrict`, async (req) => {
  const p = pathProject(req);
  if (isResponse(p) && p.status === 400) return p;
  const d = decodeStrict(req.body, { kind: "string", object: "string" });
  if (!d) return invalidRequest();
  const kind = (d.kind as string | undefined) ?? "";
  const object = (d.object as string | undefined) ?? "";
  const op = `restrict ${q(object)}`;
  if (kind === "rls") {
    return fail(400, "invalid_account_spec", `${op}: ${specError}: row-level security cannot be restricted (no PUBLIC right to remove)`);
  }
  if (kind !== "security_definer" && kind !== "public_grant") {
    return fail(400, "invalid_account_spec", `${op}: ${specError}: unknown detour path kind ${q(kind)}`);
  }
  if (isResponse(p)) return p;
  const i = p.warnings.findIndex((w: AccountWarning) => w.kind === kind && w.object === object && w.restrictable);
  if (i < 0) {
    return fail(404, "warning_not_found", `${op}: detour path not found: already restricted or never reported: ${kind} ${q(object)}`);
  }
  const w = p.warnings[i];
  p.warnings = p.warnings.filter((_, j) => j !== i);
  // The database, if it is open, loses the right too (otherwise its seed
  // no longer grants it, see pg.ts publicGrants).
  if (w.kind === "public_grant") await revokePublic(p.name, w.object, w.privileges);
  const body: RestrictResponse = { warnings: p.warnings };
  return ok(body);
});
