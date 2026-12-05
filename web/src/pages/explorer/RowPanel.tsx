import { useEffect, useId, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Button, Callout, Input, PageError, Radio, Sheet, Textarea } from "../../ui";
import type { DbColumn, DbValue } from "../../api-types";
import { insertable, wantsTextarea } from "./cells";

const TEXT_TYPE = /^(text|character|citext|name)/;

type Mode = "value" | "null" | "default";
type Entry = { mode: Mode; text: string };

type Props = {
  table: string;
  columns: DbColumn[];
  // insert: starting values (duplicate); view: the row shown.
  initial?: Record<string, DbValue>;
  mode: "insert" | "view";
  error: string | null;
  busy: boolean;
  // again: "Save and new", the panel stays open.
  onSubmit: (values: Record<string, DbValue>, again: boolean) => void;
  onClose: () => void;
  // Note shown under the header (values cut for reading, for example).
  note?: string | null;
  // Input changed since opening (insert only).
  onDirty?: (dirty: boolean) => void;
  // Changes when the grid refuses to replace this panel: message and focus.
  nudge?: number;
};

export const keepText = "Finish or cancel this row before opening another.";

export function initialEntries(cols: DbColumn[], initial?: Record<string, DbValue>): Record<string, Entry> {
  const out: Record<string, Entry> = {};
  for (const c of cols) {
    const v = initial?.[c.name];
    if (v === null) out[c.name] = { mode: "null", text: "" };
    else if (typeof v === "string") out[c.name] = { mode: "value", text: v };
    else if (v) out[c.name] = { mode: "default", text: "" };
    else {
      // An empty field would send "", which an integer, a date... refuses, so NULL by default.
      const mode: Mode = c.default !== null || c.identity !== "" ? "default" : c.nullable && !TEXT_TYPE.test(c.type) ? "null" : "value";
      out[c.name] = { mode, text: "" };
    }
  }
  return out;
}

export function toValues(cols: DbColumn[], entries: Record<string, Entry>): Record<string, DbValue> {
  const out: Record<string, DbValue> = {};
  for (const c of cols) {
    const e = entries[c.name];
    out[c.name] = e.mode === "null" ? null : e.mode === "default" ? { default: true } : e.text;
  }
  return out;
}

// Default shown: "auto" for an identity, otherwise the expression.
const defaultText = (c: DbColumn) => (c.identity !== "" ? "auto" : c.default);
const required = (c: DbColumn) => !c.nullable && c.default === null && c.identity === "";

// Non-modal side panel (Sheet without a veil): the grid stays usable beside it.
export default function RowPanel({ table, columns, initial, mode, error, busy, onSubmit, onClose, note, onDirty, nudge = 0 }: Props) {
  const uid = useId();
  const view = mode === "view";
  const cols = view ? columns : insertable(columns);
  const [entries, setEntries] = useState(() => initialEntries(cols, initial));
  const [start] = useState(() => JSON.stringify(entries));
  const dirty = !view && JSON.stringify(entries) !== start;
  const form = useRef<HTMLFormElement>(null);

  useEffect(() => {
    onDirty?.(dirty);
  }, [dirty, onDirty]);

  // Focus on the first field to fill (a column set to "default" is skipped); in view mode, on Close.
  // On open (the parent remounts the panel for a new entry), and on every refusal to replace it.
  useEffect(() => {
    const el = form.current;
    if (!el) return;
    if (view) {
      el.querySelector<HTMLElement>("[data-close]")?.focus();
      return;
    }
    const fields = [...el.querySelectorAll<HTMLElement>("[data-field]")];
    (fields.find((f) => f.dataset.mode !== "default") ?? fields[0])?.focus();
  }, [nudge, view]);

  const set = (name: string, p: Partial<Entry>) => setEntries((m) => ({ ...m, [name]: { ...m[name], ...p } }));

  function submit(again: boolean) {
    if (!busy && !view) onSubmit(toValues(cols, entries), again);
  }

  const title = view ? `Row of ${table}` : "New row";
  return (
    <Sheet
      open
      modal={false}
      title={title}
      meta={view ? "Read-only." : `Table ${table}. A column set to "default" gets its default value.`}
      onClose={onClose}
      closeDisabled={busy}
      formRef={form}
      busy={busy}
      onSubmit={(e: FormEvent) => {
        e.preventDefault();
        submit(false);
      }}
      footer={
        view ? (
          <Button onClick={onClose}>Close</Button>
        ) : (
          <>
            <Button className="mr-auto" onClick={onClose} disabled={busy}>Cancel</Button>
            <Button onClick={() => submit(true)} disabled={busy}>Save and new</Button>
            <Button type="submit" variant="primary" disabled={busy}>Save</Button>
          </>
        )
      }
    >
      {note && <Callout tone="info">{note}</Callout>}
      {nudge > 0 && <Callout tone="warn" role="status">{keepText}</Callout>}
      {cols.map((c, i) => {
        const e = entries[c.name];
        const def = defaultText(c);
        const always = c.identity === "always";
        const textarea = wantsTextarea(c.type, view ? e.text : null);
        const common = {
          id: `${uid}-${i}`,
          "aria-label": `Value of ${c.name}`,
          autoComplete: "off",
          spellCheck: false,
          "data-field": true,
          "data-mode": e.mode,
        };
        const field = view ? (
          textarea ? (
            <Textarea rows={4} readOnly value={e.text} placeholder={e.mode === "null" ? "NULL" : undefined} {...common} />
          ) : (
            <Input readOnly value={e.text} placeholder={e.mode === "null" ? "NULL" : undefined} className="font-mono text-[12.5px]" {...common} />
          )
        ) : always ? null : (
          (() => {
            const edit = {
              ...common,
              value: e.text,
              // Typing in the field selects "value".
              onChange: (ev: { target: { value: string } }) => set(c.name, { mode: "value", text: ev.target.value }),
            };
            return textarea ? <Textarea rows={3} {...edit} /> : <Input className="font-mono text-[12.5px]" {...edit} />;
          })()
        );
        return (
          <div className="flex flex-col gap-1.5" key={c.name} role="group" aria-labelledby={`${uid}-${i}-n`}>
            <div className="flex items-baseline gap-2">
              <label id={`${uid}-${i}-n`} htmlFor={`${uid}-${i}`} className="font-mono text-t1">{c.name}</label>
              <span className="font-mono text-[11px] text-t3">{c.type}</span>
              {!view && required(c) && <span className="ml-auto text-[12px] text-warn">required</span>}
            </div>
            {!view && (
              <div className="flex gap-3.5 text-[12px]" role="radiogroup" aria-label={c.name}>
                {(["value", "null", "default"] as Mode[]).map((m) => (
                  <Radio
                    key={m}
                    name={`${uid}-mode-${i}`}
                    checked={e.mode === m}
                    disabled={(m === "null" && !c.nullable) || (m !== "default" && always)}
                    onChange={() => set(c.name, { mode: m })}
                    label={m === "value" ? "value" : m === "null" ? "NULL" : "default"}
                  />
                ))}
              </div>
            )}
            {field}
            {!view && always && <p className="m-0 text-xs text-t3">GENERATED ALWAYS identity: Postgres always computes the value.</p>}
            {!view && def !== null && <p className="m-0 text-xs text-t3">{`Default: ${def}`}</p>}
          </div>
        );
      })}
      {error && <PageError>{error}</PageError>}
    </Sheet>
  );
}
