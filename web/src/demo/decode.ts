// Strict decoding of a request body, as decodeJSON does in internal/api
// (json.Decoder with DisallowUnknownFields, into a struct): an object (or
// null), only known fields (matched without case, like encoding/json), each
// of the right type; null leaves the zero value. Anything else: the caller
// answers 400 "Invalid request.".

// "any": any JSON value, checked by the caller (a Go map or a custom type).
export type FieldType = "string" | "bool" | "int" | "any" | { array: Fields };
export type Fields = Record<string, FieldType>;

// The decoded fields: present ones only, under their declared name.
export type Decoded = Record<string, unknown>;

function field(v: unknown, t: FieldType): { ok: boolean; value?: unknown } {
  if (v === null) return { ok: true };
  if (t === "string") return { ok: typeof v === "string", value: v };
  if (t === "bool") return { ok: typeof v === "boolean", value: v };
  if (t === "any") return { ok: true, value: v };
  if (t === "int") return { ok: typeof v === "number" && Number.isInteger(v), value: v };
  if (!Array.isArray(v)) return { ok: false };
  const out: Decoded[] = [];
  for (const x of v) {
    const d = decodeStrict(x, t.array);
    if (!d) return { ok: false };
    out.push(d);
  }
  return { ok: true, value: out };
}

// Returns the decoded fields, or null when Go would refuse the body. body
// undefined (no body at all): refused, like the EOF of an empty body.
export function decodeStrict(body: unknown, fields: Fields): Decoded | null {
  if (body === undefined) return null;
  if (body === null) return {};
  if (typeof body !== "object" || Array.isArray(body)) return null;
  const names = Object.keys(fields);
  const out: Decoded = {};
  for (const [k, v] of Object.entries(body as Record<string, unknown>)) {
    const name = names.find((n) => n === k) ?? names.find((n) => n.toLowerCase() === k.toLowerCase());
    if (name === undefined) return null;
    const r = field(v, fields[name]);
    if (!r.ok) return null;
    if (r.value !== undefined) out[name] = r.value;
  }
  return out;
}
