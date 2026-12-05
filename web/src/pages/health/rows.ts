// Expandable rows of the Health lists (queries, errors): one <details> per
// row, separated by a rule; summary in a grid, chevron that turns on
// opening. Opening shows in the background, never in a colored stroke.
export const ROW = "group border-t border-line first:border-t-0";
export const SUMMARY =
  "grid cursor-pointer list-none items-center gap-5 px-4 py-3.5 transition-colors duration-100 [&::-webkit-details-marker]:hidden " +
  "hover:bg-surface-2 group-open:bg-surface-2 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand";
export const CHEVRON = "flex-none text-t3 transition-transform duration-150 group-open:rotate-90";
// Main text cut to one line, then the detail in 12 px.
export const MAIN = "block min-w-0";
export const LINE = "block truncate font-mono text-[13px]";
export const META = "mt-1 block text-[12px] text-t3 tabular-nums";
// Expanded content: same background as the open summary.
export const OPENED = "bg-surface-2";
// Message of an empty card.
export const EMPTY = "m-0 px-4 py-3 text-t2";
