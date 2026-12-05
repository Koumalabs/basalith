import { cn } from "../../ui";

export type Segment = { value: number; className: string };

// Horizontal SVG bar (the CSP forbids `style=`): each segment is a rect placed
// as a percentage of the width, one after the other. Values beyond `max` are
// cut at the edge.
export function Bar({ segments, max, height = 8, className }: { segments: Segment[]; max: number; height?: number; className?: string }) {
  let x = 0;
  const rects = [];
  for (const [i, s] of segments.entries()) {
    const w = max > 0 ? Math.max(0, Math.min(100 - x, (s.value / max) * 100)) : 0;
    if (w > 0) rects.push(<rect key={i} x={`${x}%`} y={0} width={`${w}%`} height={height} className={s.className} />);
    x += w;
  }
  return (
    <svg width="100%" height={height} aria-hidden="true" className={cn("block overflow-hidden rounded-xs", className)}>
      <rect width="100%" height={height} className="fill-surface-3" />
      {rects}
    </svg>
  );
}
