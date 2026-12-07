// The Cache page of the demo (internal/api/cache_access.go): the shared
// Valkey and its accesses. The passwords are made on the fly and shown once
// in the answer; the state keeps names, dates and clients only.
import type { CacheCredentials, CacheView } from "../api-types";
import { decodeStrict } from "./decode";
import { fail, noContent, ok, route, type DemoResponse } from "./router";
import { generatePassword, invalidRequest } from "./projects";
import { SELF_SIGNED_PEM, cacheNumbers } from "./server";
import { DAY } from "./data/clock";
import { SERVER, loadedAt, state } from "./state";

const NAME_RE = /^[a-z][a-z0-9_-]{0,47}$/;

const FORMAT = "1 to 48 characters (lowercase letters, digits, - and _), starting with a letter.";
const msgInvalidName = (name: string) => `${name === "" ? "The access name is not valid" : name + " is not a valid access name"}: ${FORMAT}`;
const msgReserved = (name: string) =>
  `${name} is reserved: the name default and the names starting with basalith belong to Valkey and Basalith.`;
const msgExists = (name: string) => `An access named ${name} already exists.`;
const msgNotFound = (name: string) => `No access named ${name}.`;
const msgConfirm = "The retyped name does not match: nothing was deleted.";

function credentials(name: string): CacheCredentials {
  const c: CacheCredentials = {
    name,
    url: `rediss://${name}:${generatePassword()}@${SERVER.host}:${SERVER.cachePort}`,
    keyPrefix: `${name}:`,
  };
  if (state.domain.mode === "selfsigned") c.ca = SELF_SIGNED_PEM;
  return c;
}

const noStore = { "Cache-Control": "no-store" };

route("GET", "/api/v1/cache", () => {
  const n = cacheNumbers(Date.now());
  const body: CacheView = {
    enabled: true,
    host: SERVER.host,
    port: SERVER.cachePort,
    tls: state.domain.mode === "selfsigned" ? "selfsigned" : "domain",
    ...(state.domain.mode === "selfsigned" ? { ca: SELF_SIGNED_PEM } : {}),
    valkey: {
      usedBytes: n.usedBytes, maxBytes: n.maxBytes, evictedKeys: n.evictedKeys, clients: n.clients,
      authFailures10m: 0, startedAt: new Date(loadedAt - 3 * DAY).toISOString(),
    },
    accesses: state.cacheAccesses.map((a) => ({ name: a.name, clients: a.clients, createdAt: new Date(a.createdAt).toISOString(), state: "ok" as const })),
  };
  return ok(body);
});

route("POST", "/api/v1/cache/accesses", (req) => {
  const d = decodeStrict(req.body, { name: "string" });
  if (!d) return invalidRequest();
  const name = (d.name as string | undefined) ?? "";
  // cacheaccess.Create: format, then reserved names, then existence.
  if (!NAME_RE.test(name)) return fail(400, "invalid_name", msgInvalidName(name));
  if (name === "default" || name.startsWith("basalith")) return fail(422, "cache_name_reserved", msgReserved(name));
  if (state.cacheAccesses.some((a) => a.name === name)) return fail(409, "cache_access_exists", msgExists(name));
  state.cacheAccesses.push({ name, clients: 0, createdAt: Date.now() });
  state.cacheAccesses.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  return { status: 201, body: credentials(name), headers: noStore } satisfies DemoResponse;
});

route("POST", "/api/v1/cache/accesses/{name}/password", (req) => {
  const name = req.params.name;
  if (!state.cacheAccesses.some((a) => a.name === name)) return fail(404, "cache_access_not_found", msgNotFound(name));
  return ok(credentials(name), noStore);
});

route("DELETE", "/api/v1/cache/accesses/{name}", (req) => {
  const name = req.params.name;
  const d = decodeStrict(req.body, { confirm: "string" });
  if (!d) return invalidRequest();
  if ((d.confirm ?? "") !== name) return fail(400, "confirm_mismatch", msgConfirm);
  const i = state.cacheAccesses.findIndex((a) => a.name === name);
  if (i < 0) return fail(404, "cache_access_not_found", msgNotFound(name));
  state.cacheAccesses.splice(i, 1);
  return noContent();
});
