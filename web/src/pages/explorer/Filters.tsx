import { useEffect, useId, useRef, useState } from "react";
import type { FormEvent } from "react";
import { ListFilter, X } from "lucide-react";
import { Button, BUTTON_ACTIVE_CLASSES, cn, Input, menuPanelClass, Select } from "../../ui";
import { needsValue, OPS } from "./cells";
import type { Filter, Op } from "./cells";

type Draft = { column: string; op: Op; value: string };

// Exact body sent to the API: no value for "is empty" and "is not empty".
export function toFilters(drafts: Draft[]): Filter[] {
  return drafts.map((d) => (needsValue(d.op) ? { column: d.column, op: d.op, value: d.value } : { column: d.column, op: d.op }));
}

type Props = {
  columns: string[];
  applied: Filter[];
  onApply: (f: Filter[]) => void;
  // "Filter on this column" (header menu): opens the panel with one more filter
  // on this column. `n` changes on every request.
  add?: { column: string; n: number } | null;
};

const toDrafts = (f: Filter[]): Draft[] => f.map((x) => ({ column: x.column, op: x.op, value: x.value ?? "" }));

export default function Filters({ columns, applied, onApply, add }: Props) {
  const uid = useId();
  const [open, setOpen] = useState(false);
  const [drafts, setDrafts] = useState<Draft[]>(() => toDrafts(applied));
  const panel = useRef<HTMLFormElement>(null);
  const [seenAdd, setSeenAdd] = useState(0);
  const [focusLast, setFocusLast] = useState(0);
  // Request received: state adjusted during render, not in an effect.
  if (add && add.n !== seenAdd) {
    setSeenAdd(add.n);
    setDrafts([...toDrafts(applied), { column: add.column, op: "eq", value: "" }]);
    setOpen(true);
    setFocusLast(add.n);
  }
  // The cursor goes into the value of the added filter.
  useEffect(() => {
    if (focusLast === 0) return;
    const values = panel.current?.querySelectorAll<HTMLInputElement>("input");
    values?.[values.length - 1]?.focus();
  }, [focusLast]);

  const patch = (i: number, p: Partial<Draft>) => setDrafts((d) => d.map((x, j) => (j === i ? { ...x, ...p } : x)));

  const submit = (e: FormEvent) => {
    e.preventDefault();
    onApply(toFilters(drafts));
    setOpen(false);
  };

  return (
    <div className="relative">
      <Button
        size="sm"
        // Filters applied: the active-state tint, without aria-pressed (the button opens a panel).
        className={applied.length > 0 ? BUTTON_ACTIVE_CLASSES : undefined}
        aria-expanded={open}
        aria-controls={`${uid}-panel`}
        onClick={() => {
          if (!open) setDrafts(toDrafts(applied));
          setOpen(!open);
        }}
      >
        <ListFilter size={14} aria-hidden="true" />
        {applied.length > 0 ? `Filter (${applied.length})` : "Filter"}
      </Button>
      {open && (
        <form
          ref={panel}
          id={`${uid}-panel`}
          className={cn(menuPanelClass, "absolute top-[calc(100%+6px)] left-0 z-50 flex w-[560px] max-w-[90vw] flex-col gap-2 p-3")}
          onSubmit={submit}
          aria-label="Filters"
        >
          {drafts.length === 0 && <p className="m-0 text-t2">No filters. All rows are shown.</p>}
          {drafts.map((d, i) => (
            <div className="grid grid-cols-[1fr_130px_1fr_auto] items-center gap-1.5" key={i}>
              <Select size="sm" aria-label={`Column of filter ${i + 1}`} value={d.column} onChange={(e) => patch(i, { column: e.target.value })}>
                {columns.map((c) => (
                  <option key={c} value={c}>{c}</option>
                ))}
              </Select>
              <Select size="sm" aria-label={`Operator of filter ${i + 1}`} value={d.op} onChange={(e) => patch(i, { op: e.target.value as Op })}>
                {OPS.map((o) => (
                  <option key={o.op} value={o.op}>{o.label}</option>
                ))}
              </Select>
              {needsValue(d.op) ? (
                <Input
                  size="sm"
                  aria-label={`Value of filter ${i + 1}`}
                  value={d.value}
                  autoComplete="off"
                  spellCheck={false}
                  onChange={(e) => patch(i, { value: e.target.value })}
                />
              ) : (
                <span />
              )}
              <Button variant="ghost" size="sm" icon aria-label={`Remove filter ${i + 1}`} onClick={() => setDrafts((x) => x.filter((_, j) => j !== i))}>
                <X size={14} aria-hidden="true" />
              </Button>
            </div>
          ))}
          <div className="flex justify-between">
            <Button
              size="sm"
              disabled={columns.length === 0}
              onClick={() => setDrafts((x) => [...x, { column: columns[0] ?? "", op: "eq", value: "" }])}
            >
              + Filter
            </Button>
            <Button type="submit" size="sm" variant="primary">Apply</Button>
          </div>
        </form>
      )}
    </div>
  );
}
