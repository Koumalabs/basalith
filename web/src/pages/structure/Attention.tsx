import type { LucideIcon } from "lucide-react";
import { Button, cn } from "../../ui";

// "What deserves attention", at the top of the Structure pages ("Indexes"
// mockup): one card per finding, the object in monospace, a sentence and an
// action.
export type AttentionItem = {
  key: string;
  icon: LucideIcon;
  title: string;
  target: string;
  text: string;
  action: string;
  onAction: () => void;
};

export function AttentionList({ items }: { items: AttentionItem[] }) {
  if (items.length === 0) return null;
  return (
    <ul aria-label="To review" className="m-0 mb-6 grid list-none grid-cols-1 gap-3 p-0 min-[1100px]:grid-cols-3">
      {items.map(({ key, icon: Icon, title, target, text, action, onAction }) => (
        <li key={key} className="flex gap-3 rounded-md border border-line-2 bg-surface p-3.5">
          <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-sm bg-warn-soft text-warn">
            <Icon size={16} strokeWidth={1.7} />
          </span>
          <div className="flex min-w-0 flex-col items-start gap-2">
            <h3 className="m-0 text-[13.5px] font-medium">{title}</h3>
            <p className="m-0 text-t2 [overflow-wrap:anywhere]">
              <code className={cn("font-mono text-[12px] text-t1")}>{target}</code>
              {`: ${text}`}
            </p>
            <Button size="sm" onClick={onAction}>{action}</Button>
          </div>
        </li>
      ))}
    </ul>
  );
}
