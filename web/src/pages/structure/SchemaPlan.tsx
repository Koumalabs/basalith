import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { KeyboardEvent, PointerEvent as ReactPointerEvent } from "react";
import { CircleDashed, KeyRound, Link as LinkIcon, Maximize, Minus, Plus, Table2 } from "lucide-react";
import type { DbForeignKey, DbRelTable } from "../../api-types";
import { Button, cn } from "../../ui";
import { bounds, CARD_W, cardHeight, edgePath, HEAD_H, ROW_H, tableKey, type Places, type Point } from "./layout";
import { shortType } from "./sql";
import { formatInt } from "../../format";

// Schema plan, all in SVG: the geometry goes through attributes (transform,
// x, y, width, height), never an inline style (CSP).

type Viewport = { x: number; y: number; k: number };
const MIN_K = 0.3;
const MAX_K = 2;
const STEP = 1.2;
const PAN = 60;
// Wheel in lines (mouse under Firefox): a line is 16 px.
const LINE = 16;
// Pinch: zoom of exp(PINCH × delta), about 1% per pixel of gesture.
const PINCH = 0.01;
const round = (k: number) => Math.round(k * 1000) / 1000;
const clampK = (k: number) => Math.min(MAX_K, Math.max(MIN_K, round(k)));

// Short types, as psql \d+ abbreviates them (display only).
const SHORT: Record<string, string> = {
  bigint: "int8", integer: "int4", smallint: "int2", boolean: "bool", "double precision": "float8", real: "float4",
  "timestamp with time zone": "timestamptz", "timestamp without time zone": "timestamp", "time with time zone": "timetz",
  "time without time zone": "time", "character varying": "varchar",
};
export function compactType(t: string): string {
  const s = shortType(t);
  if (SHORT[s]) return SHORT[s];
  return s.replace(/^character varying/, "varchar").replace(/^timestamp\((\d)\) with time zone$/, "timestamptz($1)");
}

const cut = (s: string, n: number) => (s.length > n ? `${s.slice(0, Math.max(1, n - 1))}…` : s);

type Drag = { kind: "card" | "pan"; key?: string; sx: number; sy: number; origin: Point; moved: boolean; last: Point };

export type PlanProps = {
  tables: DbRelTable[];
  fks: DbForeignKey[];
  places: Places;
  onPlace: (key: string, p: Point, commit: boolean) => void;
  selected: string | null;
  onSelect: (key: string | null) => void;
  // Tables that match the search; null: no search.
  matches: Set<string> | null;
  // Re-center on a table (n changes on each request).
  centerOn: { key: string; n: number } | null;
};

export function SchemaPlan({ tables, fks, places, onPlace, selected, onSelect, matches, centerOn }: PlanProps) {
  const box = useRef<HTMLDivElement>(null);
  const [vp, setVp] = useState<Viewport>({ x: 0, y: 0, k: 1 });
  const [size, setSize] = useState({ w: 0, h: 0 });
  const drag = useRef<Drag | null>(null);
  const fitted = useRef(false);
  // Current scale, read at the start of a Safari pinch.
  const scale = useRef(1);
  useEffect(() => {
    scale.current = vp.k;
  }, [vp.k]);

  // Size of the frame (none in jsdom: no fit, no minimap).
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const measure = () => {
      const r = el.getBoundingClientRect();
      setSize((s) => (s.w === r.width && s.h === r.height ? s : { w: r.width, h: r.height }));
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const fit = useCallback(() => {
    const b = bounds(tables, places);
    if (size.w === 0 || b.w === 0) {
      setVp({ x: 0, y: 0, k: 1 });
      return;
    }
    const k = clampK(Math.min(1, (size.w - 48) / b.w, (size.h - 48) / b.h));
    setVp({ k, x: (size.w - b.w * k) / 2 - b.x * k, y: (size.h - b.h * k) / 2 - b.y * k });
  }, [tables, places, size]);

  // First display: the whole schema in the frame.
  useEffect(() => {
    if (fitted.current || size.w === 0) return;
    fitted.current = true;
    fit();
  }, [fit, size.w]);

  // Requested centering: applied during the render, once per request
  // (https://react.dev/learn/you-might-not-need-an-effect#adjusting-some-state-when-a-prop-changes).
  const [centered, setCentered] = useState(centerOn);
  if (centerOn !== centered) {
    setCentered(centerOn);
    const t = centerOn && tables.find((x) => tableKey(x.schema, x.name) === centerOn.key);
    const p = centerOn && places[centerOn.key];
    if (t && p && size.w !== 0) {
      setVp((v) => ({ ...v, x: size.w / 2 - (p.x + CARD_W / 2) * v.k, y: size.h / 2 - (p.y + cardHeight(t) / 2) * v.k }));
    }
  }

  // Zoom around a point of the frame (the center by default); `to` gives the
  // target scale from the current scale.
  const zoomTo = useCallback((to: (k: number) => number, at?: Point) => {
    setVp((v) => {
      const k = clampK(to(v.k));
      const c = at ?? { x: size.w / 2, y: size.h / 2 };
      return { k, x: c.x - ((c.x - v.x) * k) / v.k, y: c.y - ((c.y - v.y) * k) / v.k };
    });
  }, [size]);
  const zoom = useCallback((factor: number, at?: Point) => zoomTo((k) => k * factor, at), [zoomTo]);

  // Wheel and trackpad, as in drawing tools: dragging (two fingers, wheel)
  // moves the plan; pinching or Ctrl + wheel zooms, in proportion to the
  // gesture (a trackpad sends dozens of events per gesture, a fixed step per
  // event made it unusable). Safari sends the pinch as gesture events.
  // Non-passive listeners, attached in the commit (layout effect) so they exist
  // as soon as the plan does: the page stays still.
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const local = (e: { clientX: number; clientY: number }) => {
      const r = el.getBoundingClientRect();
      return { x: e.clientX - r.left, y: e.clientY - r.top };
    };
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const unit = e.deltaMode === 1 ? LINE : e.deltaMode === 2 ? el.clientHeight : 1;
      const dx = e.deltaX * unit;
      const dy = e.deltaY * unit;
      if (e.ctrlKey || e.metaKey) {
        zoom(Math.exp(-dy * PINCH), local(e));
        return;
      }
      // Shift + mouse wheel: horizontal scroll.
      const [px, py] = e.shiftKey && dx === 0 ? [dy, 0] : [dx, dy];
      setVp((v) => ({ ...v, x: v.x - px, y: v.y - py }));
    };
    type Gesture = Event & { scale: number; clientX: number; clientY: number };
    let startK = 1;
    const onGestureStart = (e: Event) => {
      e.preventDefault();
      startK = scale.current;
    };
    const onGestureChange = (e: Event) => {
      e.preventDefault();
      const g = e as Gesture;
      zoomTo(() => startK * g.scale, local(g));
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    el.addEventListener("gesturestart", onGestureStart, { passive: false });
    el.addEventListener("gesturechange", onGestureChange, { passive: false });
    return () => {
      el.removeEventListener("wheel", onWheel);
      el.removeEventListener("gesturestart", onGestureStart);
      el.removeEventListener("gesturechange", onGestureChange);
    };
  }, [zoom, zoomTo]);

  const startCard = (e: ReactPointerEvent<SVGGElement>, key: string) => {
    if (e.button !== 0) return;
    e.stopPropagation();
    const origin = places[key];
    drag.current = { kind: "card", key, sx: e.clientX, sy: e.clientY, origin, moved: false, last: origin };
    e.currentTarget.setPointerCapture?.(e.pointerId);
  };
  const startPan = (e: ReactPointerEvent<SVGSVGElement>) => {
    if (e.button !== 0) return;
    drag.current = { kind: "pan", sx: e.clientX, sy: e.clientY, origin: { x: vp.x, y: vp.y }, moved: false, last: { x: vp.x, y: vp.y } };
    e.currentTarget.setPointerCapture?.(e.pointerId);
  };
  const move = (e: ReactPointerEvent<SVGSVGElement>) => {
    const d = drag.current;
    if (!d) return;
    const dx = e.clientX - d.sx;
    const dy = e.clientY - d.sy;
    if (!d.moved && Math.abs(dx) + Math.abs(dy) < 4) return;
    d.moved = true;
    if (d.kind === "card" && d.key) {
      d.last = { x: Math.round(d.origin.x + dx / vp.k), y: Math.round(d.origin.y + dy / vp.k) };
      onPlace(d.key, d.last, false);
    } else {
      d.last = { x: d.origin.x + dx, y: d.origin.y + dy };
      setVp((v) => ({ ...v, x: d.last.x, y: d.last.y }));
    }
  };
  const end = () => {
    const d = drag.current;
    drag.current = null;
    if (!d) return;
    if (d.kind === "card" && d.key) {
      if (d.moved) onPlace(d.key, d.last, true);
      else onSelect(d.key);
    } else if (!d.moved) onSelect(null);
  };

  const keys = (e: KeyboardEvent<HTMLDivElement>) => {
    const pan: Record<string, Point> = { ArrowLeft: { x: PAN, y: 0 }, ArrowRight: { x: -PAN, y: 0 }, ArrowUp: { x: 0, y: PAN }, ArrowDown: { x: 0, y: -PAN } };
    if (pan[e.key]) {
      e.preventDefault();
      setVp((v) => ({ ...v, x: v.x + pan[e.key].x, y: v.y + pan[e.key].y }));
    } else if (e.key === "+" || e.key === "=") {
      e.preventDefault();
      zoom(STEP);
    } else if (e.key === "-") {
      e.preventDefault();
      zoom(1 / STEP);
    } else if (e.key === "0") {
      e.preventDefault();
      fit();
    } else if (e.key === "Escape") onSelect(null);
  };

  const inPlan = new Map(tables.map((t) => [tableKey(t.schema, t.name), t]));
  const edges = fks.filter((f) => inPlan.has(tableKey(f.schema, f.table)) && inPlan.has(tableKey(f.refSchema, f.refTable)));
  // What touches the chosen table: itself, its neighbors, its lines and their columns.
  const related = new Set<string>();
  const hotColumns = new Set<string>();
  if (selected) {
    related.add(selected);
    for (const f of fks) {
      const from = tableKey(f.schema, f.table);
      const to = tableKey(f.refSchema, f.refTable);
      if (from !== selected && to !== selected) continue;
      related.add(from).add(to);
      for (const c of f.columns) hotColumns.add(`${from}.${c}`);
      for (const c of f.refColumns) hotColumns.add(`${to}.${c}`);
    }
  }
  const fkColumns = new Set(fks.flatMap((f) => f.columns.map((c) => `${tableKey(f.schema, f.table)}.${c}`)));
  const dim = (key: string) => (selected !== null && !related.has(key)) || (matches !== null && !matches.has(key));
  const rowOf = (t: DbRelTable, col: string) => Math.max(0, t.columns.findIndex((c) => c.name === col));

  const b = bounds(tables, places);
  const MINI_W = 150;
  const MINI_H = 90;

  return (
    <div
      ref={box}
      role="group"
      aria-label="Schema plan: drag to move the plan or a card, arrows to move, + and - to zoom, 0 to fit"
      tabIndex={0}
      onKeyDown={keys}
      className="relative h-full min-h-0 w-full overflow-hidden bg-bg bg-[radial-gradient(var(--color-line-2)_1px,transparent_1px)] bg-[size:16px_16px] focus-visible:-outline-offset-2"
    >
      <svg className="block h-full w-full cursor-grab touch-none select-none" onPointerDown={startPan} onPointerMove={move} onPointerUp={end} onPointerCancel={end}>
        <g data-viewport="" transform={`translate(${round(vp.x)} ${round(vp.y)}) scale(${vp.k})`}>
          {edges.map((f) => {
            const from = tableKey(f.schema, f.table);
            const to = tableKey(f.refSchema, f.refTable);
            const s = inPlan.get(from)!;
            const t = inPlan.get(to)!;
            const hot = selected !== null && (from === selected || to === selected);
            const ps = places[from];
            const pt = places[to];
            const sr = rowOf(s, f.columns[0]);
            const tr = rowOf(t, f.refColumns[0]);
            const d = from === to
              ? `M${ps.x + CARD_W} ${ps.y + HEAD_H + sr * ROW_H + ROW_H / 2} c40 0, 40 ${(tr - sr) * ROW_H}, 0 ${(tr - sr) * ROW_H}`
              : edgePath(ps, sr, pt, tr);
            return (
              <path
                key={`${from}.${f.name}`}
                data-edge=""
                d={d}
                fill="none"
                strokeWidth={hot ? 1.6 : 1.2}
                className={cn(hot ? "stroke-brand" : "stroke-line-3", selected !== null && !hot && "opacity-30")}
              />
            );
          })}
          {tables.map((t) => {
            const key = tableKey(t.schema, t.name);
            const p = places[key];
            const h = cardHeight(t);
            const sel = key === selected;
            return (
              <g
                key={key}
                role="button"
                tabIndex={0}
                aria-label={`Table ${t.name}, ${formatInt(t.rowsEstimate)} ${t.rowsEstimate === 1 ? "row" : "rows"}`}
                aria-pressed={sel}
                transform={`translate(${p.x} ${p.y})`}
                onPointerDown={(e) => startCard(e, key)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    e.stopPropagation();
                    onSelect(sel ? null : key);
                  }
                }}
                className={cn("cursor-pointer outline-none focus-visible:[&>rect:first-child]:stroke-brand", dim(key) && "opacity-30")}
              >
                <rect width={CARD_W} height={h} rx={6} strokeWidth={1} className={cn(sel ? "fill-surface-3 stroke-line-3" : "fill-surface stroke-line-2")} />
                <Table2 x={10} y={8} width={14} height={14} strokeWidth={1.6} className="text-t3" aria-hidden="true" />
                <text x={30} y={19.5} className="fill-t1 font-mono text-[12.5px] font-medium">{cut(t.name, 20)}</text>
                <text x={CARD_W - 10} y={19.5} textAnchor="end" className="fill-t3 font-mono text-[11px]">{formatInt(t.rowsEstimate)}</text>
                <line x1={0} x2={CARD_W} y1={HEAD_H} y2={HEAD_H} strokeWidth={1} className="stroke-line-2" />
                {t.columns.map((c, i) => {
                  const y0 = HEAD_H + i * ROW_H;
                  const ck = `${key}.${c.name}`;
                  const type = compactType(c.type);
                  const typeText = cut(type, 15);
                  const room = Math.floor((CARD_W - 38 - typeText.length * 6.6 - 8) / 7.4);
                  const Icon = c.primaryKey ? KeyRound : fkColumns.has(ck) ? LinkIcon : c.nullable ? CircleDashed : null;
                  return (
                    <g key={c.name}>
                      {hotColumns.has(ck) && <rect x={1} y={y0} width={CARD_W - 2} height={ROW_H} className="fill-surface-2" />}
                      {Icon && (
                        <Icon
                          x={10} y={y0 + 6} width={12} height={12} strokeWidth={1.7} aria-hidden="true"
                          {...(c.primaryKey ? { "data-pk": "" } : {})}
                          className={c.primaryKey ? "text-pk" : "text-t3"}
                        />
                      )}
                      <text x={30} y={y0 + 16} className="fill-t1 font-mono text-[12px]">{cut(c.name, room)}</text>
                      <text x={CARD_W - 10} y={y0 + 16} textAnchor="end" className={cn("font-mono text-[11px]", c.enum ? "fill-(--syn-sql-type)" : "fill-t3")}>{typeText}</text>
                    </g>
                  );
                })}
              </g>
            );
          })}
        </g>
      </svg>

      <div className="absolute bottom-3 left-3 flex flex-col gap-1">
        <Button size="sm" aria-label="Zoom in" title="Zoom in" onClick={() => zoom(STEP)}><Plus size={14} aria-hidden="true" /></Button>
        <Button size="sm" aria-label="Zoom out" title="Zoom out" onClick={() => zoom(1 / STEP)}><Minus size={14} aria-hidden="true" /></Button>
        <Button size="sm" aria-label="Fit" title="Fit" onClick={fit}><Maximize size={14} aria-hidden="true" /></Button>
      </div>

      {size.w > 0 && b.w > 0 && (
        <svg
          aria-hidden="true"
          width={MINI_W}
          height={MINI_H}
          viewBox={`${b.x - 20} ${b.y - 20} ${b.w + 40} ${b.h + 40}`}
          className="absolute right-3 bottom-3 rounded-sm border border-line-2 bg-bg-alt max-[720px]:hidden"
        >
          {tables.map((t) => {
            const key = tableKey(t.schema, t.name);
            const p = places[key];
            return <rect key={key} x={p.x} y={p.y} width={CARD_W} height={cardHeight(t)} rx={8} className={key === selected ? "fill-brand" : "fill-surface-3"} />;
          })}
          <rect
            x={-vp.x / vp.k} y={-vp.y / vp.k} width={size.w / vp.k} height={size.h / vp.k}
            fill="none" strokeWidth={Math.max(4, (b.w + 40) / MINI_W)} className="stroke-t3"
          />
        </svg>
      )}
    </div>
  );
}
