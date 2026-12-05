import type { DbForeignKey, DbRelTable } from "../../api-types";

// Geometry of the schema plan (SVG units, before zoom).
export const CARD_W = 220;
export const HEAD_H = 30;
export const ROW_H = 24;
const PAD_B = 4;
const GAP_X = 100;
const GAP_Y = 32;
const MARGIN = 40;

export type Point = { x: number; y: number };
export type Places = Record<string, Point>;

export const tableKey = (schema: string, name: string) => `${schema}.${name}`;
export const cardHeight = (t: { columns: unknown[] }) => HEAD_H + t.columns.length * ROW_H + PAD_B;

// Layered arrangement: a table is to the right of those it references
// (layer = 1 + the highest of the referenced tables; a loop is cut). Within
// a layer, the order follows the average place of the referenced tables.
export function autoLayout(tables: DbRelTable[], fks: DbForeignKey[]): Places {
  const keys = new Set(tables.map((t) => tableKey(t.schema, t.name)));
  const targets = new Map<string, string[]>();
  for (const f of fks) {
    const from = tableKey(f.schema, f.table);
    const to = tableKey(f.refSchema, f.refTable);
    if (from === to || !keys.has(from) || !keys.has(to)) continue;
    targets.set(from, [...(targets.get(from) ?? []), to]);
  }
  const layer = new Map<string, number>();
  const visiting = new Set<string>();
  const depth = (k: string): number => {
    const known = layer.get(k);
    if (known !== undefined) return known;
    if (visiting.has(k)) return 0;
    visiting.add(k);
    const d = Math.max(-1, ...(targets.get(k) ?? []).map(depth)) + 1;
    visiting.delete(k);
    layer.set(k, d);
    return d;
  };
  const sorted = [...tables].sort((a, b) => a.name.localeCompare(b.name));
  for (const t of sorted) depth(tableKey(t.schema, t.name));

  const columns: DbRelTable[][] = [];
  for (const t of sorted) {
    const l = layer.get(tableKey(t.schema, t.name))!;
    (columns[l] ??= []).push(t);
  }
  const rank = new Map<string, number>();
  const out: Places = {};
  columns.forEach((col, l) => {
    const bary = (t: DbRelTable) => {
      const r = (targets.get(tableKey(t.schema, t.name)) ?? []).map((k) => rank.get(k)).filter((v): v is number => v !== undefined);
      return r.length ? r.reduce((s, v) => s + v, 0) / r.length : Number.MAX_SAFE_INTEGER;
    };
    const ordered = l === 0 ? col : [...col].sort((a, b) => bary(a) - bary(b) || a.name.localeCompare(b.name));
    let y = MARGIN;
    ordered.forEach((t, i) => {
      const k = tableKey(t.schema, t.name);
      rank.set(k, i);
      out[k] = { x: MARGIN + l * (CARD_W + GAP_X), y };
      y += cardHeight(t) + GAP_Y;
    });
  });
  return out;
}

const rowY = (p: Point, row: number) => p.y + HEAD_H + row * ROW_H + ROW_H / 2;

// Line of a key: from the edge of the source column row to the edge of the
// target column row, on the side facing each other.
export function edgePath(from: Point, fromRow: number, to: Point, toRow: number): string {
  const sy = rowY(from, fromRow);
  const ty = rowY(to, toRow);
  const right = to.x >= from.x + CARD_W / 2;
  const sx = right ? from.x + CARD_W : from.x;
  const tx = right ? to.x : to.x + CARD_W;
  const dx = Math.max(40, Math.abs(tx - sx) / 2) * (right ? 1 : -1);
  return `M${sx} ${sy} C${sx + dx} ${sy}, ${tx - dx} ${ty}, ${tx} ${ty}`;
}

// The rectangle that contains all the cards.
export function bounds(tables: DbRelTable[], places: Places): { x: number; y: number; w: number; h: number } {
  let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
  for (const t of tables) {
    const p = places[tableKey(t.schema, t.name)];
    if (!p) continue;
    x0 = Math.min(x0, p.x);
    y0 = Math.min(y0, p.y);
    x1 = Math.max(x1, p.x + CARD_W);
    y1 = Math.max(y1, p.y + cardHeight(t));
  }
  return x0 === Infinity ? { x: 0, y: 0, w: 0, h: 0 } : { x: x0, y: y0, w: x1 - x0, h: y1 - y0 };
}
