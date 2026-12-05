import type { PoolBound, PoolSettingsView, PoolUsage, PoolValues } from "../../api-types";

// The same rules and the same messages as internal/poolsettings
// (budget.go, validate.go): the page refuses in advance what root
// would refuse. The budget cases are shared with the Go test
// (testdata/budget-cases.json).

// poolsettings.MigratePoolSize and NofileMargin (the rest comes from the view).
export const MIGRATE_POOL_SIZE = 3;
export const NOFILE_MARGIN = 100;

export type Budget = { total: number; available: number };

// Per database pool + reserve, per database the migrations access, each
// account at its cap (without a cap: its two pools), the explorer at its cap.
export function budgetWith(v: PoolValues, u: PoolUsage): Budget {
  const pool = v.size + v.reserve;
  const migr = MIGRATE_POOL_SIZE + v.reserve;
  const bases = (u.bases ?? []).length;
  let total = (pool + migr) * bases;
  for (const l of u.accountLimits ?? []) total += l < 0 ? pool + migr : l;
  for (const l of u.explorerLimits ?? []) total += l < 0 ? 0 : l;
  return { total, available: v.maxConnections - u.superuserReserved - u.reserved };
}

const outOf = (n: number, b: PoolBound) => !Number.isInteger(n) || n < b.min || n > b.max;

const same = (a: PoolValues, b: PoolValues) =>
  a.size === b.size && a.reserve === b.reserve && a.mode === b.mode && a.clients === b.clients && a.maxConnections === b.maxConnections;

// The kind of a refusal: a bound or the mode, nothing to change, PgBouncer's
// file descriptors, or the connection budget.
export type RefusalKind = "bounds" | "nothing" | "descriptors" | "budget";
export type Refusal = { kind: RefusalKind; message: string };

// The refusal of poolsettings.Validate (its message word for word), or null. An
// empty or non-integer field counts as out of bounds (Go only receives integers).
export function refusalOf(cur: PoolValues, want: PoolValues, u: PoolUsage, view: PoolSettingsView): Refusal | null {
  const b = view.bounds;
  const errs: string[] = [];
  const check = (label: string, n: number, bound: PoolBound) => {
    if (outOf(n, bound)) errs.push(`${label} must be between ${bound.min} and ${bound.max}`);
  };
  check("the pool size", want.size, b.size);
  check("the reserve", want.reserve, b.reserve);
  check("the maximum number of clients", want.clients, b.clients);
  check("the Postgres maximum", want.maxConnections, b.maxConnections);
  if (!view.modes.includes(want.mode)) errs.push("the mode must be transaction or session");
  if (errs.length > 0) return { kind: "bounds", message: errs.join("; ") };
  if (same(want, cur)) return { kind: "nothing", message: "nothing to change" };
  const nb = budgetWith(want, u);
  const need = want.clients + nb.total + NOFILE_MARGIN;
  if (need > view.nofile) {
    return { kind: "descriptors", message: `PgBouncer would need ${need} file descriptors (${want.clients} clients, ${nb.total} pool connections, ${NOFILE_MARGIN} margin), it has ${view.nofile}: lower the maximum number of clients` };
  }
  const was = budgetWith(cur, u);
  const over = nb.total - nb.available;
  if (over > 0 && over >= was.total - was.available) {
    return { kind: "budget", message: `the pools could open ${nb.total} connections, Postgres accepts ${nb.available}: lower the size or the reserve, or raise the Postgres maximum` };
  }
  return null;
}

// A budget overrun (not a bound): the page shows it in numbers.
export const isBudgetRefusal = (r: Refusal | null) => r?.kind === "budget";
