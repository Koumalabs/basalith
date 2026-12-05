import { ChevronLeft, ChevronRight } from "lucide-react";
import { Button } from "./Button";
import { formatInt } from "../format";
import { cn } from "./cn";

type Props = {
  page: number;
  pages: number;
  onPage: (page: number) => void;
  pageSize?: number;
  onPageSize?: (size: number) => void;
  total?: number;
  sizes?: number[];
  className?: string;
};

export function Pagination({ page, pages, onPage, pageSize, onPageSize, total, sizes = [25, 50, 100], className }: Props) {
  return (
    <nav aria-label="Pagination" className={cn("flex items-center gap-2 text-[12px] text-t2", className)}>
      {total !== undefined && <span className="mr-auto">{formatInt(total)} {total === 1 ? "row" : "rows"}</span>}
      {pageSize !== undefined && onPageSize && (
        <label className="flex items-center gap-1.5">
          <span>Per page</span>
          <select
            value={pageSize}
            onChange={(e) => onPageSize(Number(e.target.value))}
            className="h-[26px] rounded-sm border border-line-2 bg-surface px-1.5 text-t1 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand"
          >
            {sizes.map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
        </label>
      )}
      <Button size="sm" icon aria-label="Previous page" disabled={page <= 1} onClick={() => onPage(page - 1)}>
        <ChevronLeft size={14} aria-hidden="true" />
      </Button>
      <span aria-live="polite">
        {page} / {pages}
      </span>
      <Button size="sm" icon aria-label="Next page" disabled={page >= pages} onClick={() => onPage(page + 1)}>
        <ChevronRight size={14} aria-hidden="true" />
      </Button>
    </nav>
  );
}
