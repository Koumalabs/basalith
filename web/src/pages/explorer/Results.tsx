import { useId, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import { Download } from "lucide-react";
import type { DbRunResult } from "../../api-types";
import { Button, Callout, cn, Tabs } from "../../ui";
import CopySql from "./CopySql";
import { formatCount } from "./cells";
import { download, toCSV, toTSV } from "./csv";
import { isNumericType, shownIndex } from "./outcome";

// Beyond this, the cell is cut for display (copy and CSV keep the full value).
const CELL_SHOWN = 1000;

const csvTip =
  "Cells that start with = + - @ or a tab get a leading apostrophe, so a spreadsheet does not run them as a formula. NULL gives an empty cell; the empty string gives \"\".";

const plural = (n: number, one: string, many: string) => `${formatCount(n)} ${n === 1 ? one : many}`;

// Result cell (mockup .grid td): 12.5 px mono, NULL in t3 italic
// (t4 does not reach 4.5:1), empty string in t2, numbers on the right.
const TD = "max-w-[480px] truncate border-r border-b border-line px-3.5 py-1.5 align-top font-mono text-[12.5px] whitespace-pre text-t1";

function Cell({ value, numeric }: { value: string | null; numeric: boolean }) {
  const cls = cn(TD, numeric && "text-right");
  if (value === null) return <td className={cls}><span className="text-t3 italic" data-null="true">NULL</span></td>;
  if (value === "") return <td className={cls}><span className="text-t2" title="Empty string">{'""'}</span></td>;
  return <td className={cls}>{value.length > CELL_SHOWN ? `${value.slice(0, CELL_SHOWN)}…` : value}</td>;
}

type Props = {
  run: DbRunResult;
  // Where to put "Copy" and "CSV" (the pane bar); in the result otherwise.
  actionsIn?: HTMLElement | null;
  // The statement shown, when the parent tracks it (status bar); otherwise kept here.
  index?: number;
  onIndex?: (i: number) => void;
};

export default function Results({ run, actionsIn, index, onIndex }: Props) {
  const uid = useId();
  const [own, setOwn] = useState(() => shownIndex(run));
  const tab = index ?? own;
  const setTab = (i: number) => {
    setOwn(i);
    onIndex?.(i);
  };
  const idx = Math.min(tab, run.results.length - 1);
  const cur = run.results[idx];
  const names = useMemo(() => cur?.columns?.map((c) => c.name) ?? [], [cur]);
  const tsv = useMemo(() => (cur?.columns && cur.rows ? toTSV(names, cur.rows) : ""), [cur, names]);
  if (!cur) return null;
  const rows = cur.rows ?? [];
  const many = run.results.length > 1;
  const numeric = cur.columns?.map((c) => isNumericType(c.type)) ?? [];

  const actions = cur.columns && cur.rows && (
    <span className="flex items-center gap-1.5">
      <CopySql sql={tsv} variant="ghost" label="Copy" title="Copies the table, to paste into a spreadsheet" />
      <Button size="sm" variant="ghost" title={csvTip} onClick={() => download("result.csv", toCSV(names, cur.rows ?? []))}>
        <Download size={14} aria-hidden="true" />
        CSV
      </Button>
    </span>
  );

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      {actions && actionsIn ? createPortal(actions, actionsIn) : null}
      {(many || (actions && !actionsIn)) && (
        <div className="flex flex-none items-center gap-2 border-b border-line px-2.5 py-1">
          {many && (
            <Tabs
              aria-label="Results by statement"
              className="min-w-0 overflow-x-auto"
              idPrefix={`${uid}-tab`}
              controls={`${uid}-panel`}
              value={String(idx)}
              onChange={(id) => setTab(Number(id))}
              items={run.results.map((r, i) => ({
                id: String(i),
                label: `${i + 1}. ${r.command || "?"}`,
                detail: r.columns ? plural(r.rows?.length ?? 0, "row", "rows") : plural(r.rowsAffected, "row", "rows"),
              }))}
            />
          )}
          <span className="flex-1" />
          {!actionsIn && actions}
        </div>
      )}

      <div
        role={many ? "tabpanel" : undefined}
        id={many ? `${uid}-panel` : undefined}
        aria-labelledby={many ? `${uid}-tab-${idx}` : undefined}
        className="flex min-h-0 min-w-0 flex-1 flex-col"
      >
        {cur.truncated && <Callout tone="info" className="m-2 py-1.5">Result truncated to 1,000 rows</Callout>}
        {cur.columns && cur.rows ? (
          rows.length === 0 ? (
            <p className="m-0 p-3 text-t2">No rows.</p>
          ) : (
            <div className="min-h-0 flex-1 overflow-auto" tabIndex={0} role="region" aria-label="Result rows">
              <table className="w-full border-collapse text-[13px]">
                <thead>
                  <tr>
                    <th scope="col" className="sticky top-0 w-11 border-r border-b border-line bg-bg-alt px-2.5 py-[7px]">
                      <span className="sr-only">Row</span>
                    </th>
                    {cur.columns.map((c, i) => (
                      <th
                        key={i}
                        scope="col"
                        className="sticky top-0 border-r border-b border-line bg-bg-alt px-3.5 py-[7px] text-left text-[12px] font-medium whitespace-nowrap text-t2"
                      >
                        {c.name}
                        <span className="ml-1.5 font-mono text-[11px] font-normal text-t3">{c.type}</span>
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody className="[&_tr:hover_td]:bg-surface">
                  {rows.map((row, r) => (
                    <tr key={r}>
                      <td className="w-11 border-r border-b border-line px-2.5 py-1.5 text-right align-top font-mono text-[12px] text-t3">{r + 1}</td>
                      {row.map((v, c) => <Cell key={c} value={v} numeric={numeric[c] ?? false} />)}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )
        ) : (
          <p className="m-0 p-3">{`${cur.command}: ${plural(cur.rowsAffected, "row affected", "rows affected")}.`}</p>
        )}
        {run.truncated && !run.results.some((r) => r.truncated) && (
          <Callout tone="info" className="m-2">Some results were dropped: more than 100 results, or more than 10 MB in total. Run fewer statements at a time.</Callout>
        )}
      </div>
    </div>
  );
}
