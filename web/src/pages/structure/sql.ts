// SQL offered by the Structure section: each identifier is quoted, its quotes
// doubled (like the explorer's DDL). Nothing is executed here.

export const ident = (s: string) => `"${s.replace(/"/g, '""')}"`;
export const qualified = (schema: string, name: string) => `${ident(schema)}.${ident(name)}`;

// The catalog qualifies types outside pg_catalog (public.status): the public
// schema adds nothing to the reading.
export const shortType = (t: string) => (t.startsWith("public.") ? t.slice("public.".length) : t);
