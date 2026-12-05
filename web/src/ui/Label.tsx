import type { ElementType, ReactNode } from "react";
import { cn } from "./cn";

type Props = { as?: "span" | "h2" | "h3" | "th" | "dt"; id?: string; dim?: boolean; className?: string; children?: ReactNode };

/** Discreet label, in lowercase in the text font (identity, spec 2026-11-17). `th` stays a table cell. */
export function Label({ as = "span", id, dim, className, children }: Props) {
  const Tag: ElementType = as;
  return (
    <Tag
      id={id}
      className={cn(
        "text-[12px] font-normal",
        dim ? "text-t3" : "text-t2",
        as !== "th" && "block",
        className,
      )}
    >
      {children}
    </Tag>
  );
}
