// Starting width of a grid column, by its type and content.
// Manual resizing stays first (TanStack Table state).

const MIN = 72;
const MAX = 420;
const PER_CHAR = 7.5;
const MARGIN = 32;
const SAMPLE = 50;
// The header also carries the key (or link) icon and the menu chevron: without this room,
// the name would be cut in a narrow column (the type may be cut: it has a title).
const HEADER_CHROME = 40;

// Postgres type without precision or modifier: "numeric(10,2)" → "numeric".
const bare = (type: string) => type.toLowerCase().replace(/\(.*?\)/g, "").trim();

const NUMERIC = /^(smallint|integer|bigint|int|int2|int4|int8|serial|smallserial|bigserial|serial2|serial4|serial8|numeric|decimal|real|double precision|float4|float8|money)$/;
const INT_OR_BOOL = /^(smallint|integer|bigint|int|int2|int4|int8|serial|smallserial|bigserial|serial2|serial4|serial8|boolean|bool)$/;

// Numbers aligned right in the grid (an array of integers is not one).
export const isNumericType = (type: string) => NUMERIC.test(bare(type));

function base(type: string): number {
  const t = bare(type);
  if (t.endsWith("[]")) return 180;
  if (INT_OR_BOOL.test(t)) return 90;
  if (NUMERIC.test(t)) return 110;
  if (t === "uuid") return 300;
  if (/^(date|timestamp|time|interval)\b/.test(t) || t === "timestamptz" || t === "timetz") return 210;
  if (t === "json" || t === "jsonb") return 260;
  return 180;
}

const fit = (chars: number) => chars * PER_CHAR + MARGIN;

// Reads only the first 50 values already loaded: no request.
export function initialWidth(type: string, sample: (string | null)[], name: string): number {
  let w = Math.max(base(type), fit(name.length) + HEADER_CHROME);
  for (const v of sample.slice(0, SAMPLE)) if (v !== null) w = Math.max(w, fit(v.length));
  return Math.round(Math.min(MAX, Math.max(MIN, w)));
}
