import { ProgressBar, cn } from "../../ui";

// Share of the time (0 to 1): bar and percentage. Beyond half of the time,
// the bar turns orange. The bar doubles the written percentage: it stays out
// of the accessibility tree.
export function formatShare(share: number): string {
  return `${Math.round(share * 100)}%`;
}

export default function ShareBar({ share, className }: { share: number | null; className?: string }) {
  const pct = share === null ? 0 : Math.max(0, Math.min(100, share * 100));
  return (
    <span className={cn("flex min-w-0 items-center gap-2.5", className)}>
      <span aria-hidden="true" className="min-w-10 flex-1">
        <ProgressBar value={pct} tone={share !== null && share > 0.5 ? "warn" : "neutral"} />
      </span>
      <span className="w-10 flex-none text-right font-mono text-[12px] font-semibold tabular-nums">
        {share === null ? "–" : formatShare(share)}
      </span>
    </span>
  );
}
