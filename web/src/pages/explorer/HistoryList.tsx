import { memo } from "react";
import { Button, cn } from "../../ui";
import type { HistoryEntry } from "./history";
import { formatDateTime } from "../../format";

const oneLine = (s: string) => s.replace(/\s+/g, " ").trim().slice(0, 120);
const when = formatDateTime;

type Props = { history: HistoryEntry[]; onPick: (sql: string) => void; onClear: () => void };

// History of the bottom pane: a click puts the query back in the current tab.
function HistoryList({ history, onPick, onClear }: Props) {
  if (history.length === 0) return <p className="m-0 p-3.5 text-t2">The last 50 queries you run will appear here.</p>;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <ul className="m-0 min-h-0 flex-1 list-none overflow-auto p-1.5">
        {history.map((h, i) => (
          <li key={`${h.at}-${i}`}>
            <button
              type="button"
              className="flex w-full cursor-pointer items-center gap-3 rounded-sm border-0 bg-transparent px-2 py-1.5 text-left text-t1 transition-colors duration-100 hover:bg-surface-2"
              onClick={() => onPick(h.sql)}
              title="Put back in the current tab"
            >
              <span className="min-w-0 flex-1 truncate font-mono text-[12px]">{oneLine(h.sql)}</span>
              <span className="shrink-0 text-[12px] text-t2">{when(h.at)}</span>
              <span className={cn("w-16 shrink-0 text-right text-[12px]", h.ok ? "text-brand" : h.stopped ? "text-warn" : "text-err-text")}>
                {h.ok ? "Success" : h.stopped ? "Stopped" : "Error"}
              </span>
            </button>
          </li>
        ))}
      </ul>
      <div className="flex flex-none justify-end border-t border-line px-2.5 py-1.5">
        <Button size="sm" variant="ghost" onClick={onClear}>Clear history</Button>
      </div>
    </div>
  );
}

export default memo(HistoryList);
