import { lazy, Suspense, type ReactNode } from "react";
import { X } from "lucide-react";
import { Button } from "../../ui";
import CopySql from "../explorer/CopySql";
import { CODE_FRAME } from "./codeFrame";

const SqlCode = lazy(() => import("./SqlCode"));

// Right pane of the Structure pages: the definition of the chosen row,
// "Copy", and optional actions (Open in the editor…). Without SQL (unreadable
// definition), neither code nor "Copy".
export function DefinitionPane({ title, meta, sql, onClose, actions, children }: {
  title: string;
  meta?: ReactNode;
  sql: string;
  onClose: () => void;
  actions?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <aside
      aria-label={`Definition of ${title}`}
      className="flex min-w-0 flex-col gap-3 self-start rounded-md border border-line-2 bg-surface p-3.5 min-[1100px]:sticky min-[1100px]:top-0"
    >
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <b className="block font-mono text-[13px] font-medium [overflow-wrap:anywhere]">{title}</b>
          {meta && <span className="mt-0.5 block text-[12px] text-t2">{meta}</span>}
        </div>
        <Button size="sm" variant="ghost" aria-label="Close definition" title="Close" onClick={onClose}>
          <X size={14} aria-hidden="true" />
        </Button>
      </div>
      {children}
      {sql && (
        <Suspense fallback={<pre className={CODE_FRAME}>{sql}</pre>}>
          <SqlCode sql={sql} />
        </Suspense>
      )}
      {(sql || actions) && (
        <div className="flex flex-wrap items-center gap-2">
          {sql && <CopySql sql={sql} label="Copy" />}
          {actions}
        </div>
      )}
    </aside>
  );
}
