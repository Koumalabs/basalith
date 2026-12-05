// The schemas of a list of objects: public first, then alphabetical order.
export function schemasOf(items: { schema: string }[]): string[] {
  const set = [...new Set(items.map((i) => i.schema))];
  return set.sort((a, b) => Number(b === "public") - Number(a === "public") || a.localeCompare(b));
}
