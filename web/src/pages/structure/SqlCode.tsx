import type { ReactNode } from "react";
import { classHighlighter, highlightCode } from "@lezer/highlight";
import { PostgreSQL } from "@codemirror/lang-sql";
import { cn } from "../../ui";
import { CODE_FRAME } from "./codeFrame";

// Definition colored with the editor's tok-* classes, as Postgres writes it
// (no reformatting). Loaded lazily (SQL parser).
export default function SqlCode({ sql, className }: { sql: string; className?: string }) {
  const parts: ReactNode[] = [];
  highlightCode(
    sql,
    PostgreSQL.language.parser.parse(sql),
    classHighlighter,
    (code, classes) => parts.push(classes ? <span key={parts.length} className={classes}>{code}</span> : code),
    () => parts.push("\n"),
  );
  return <pre className={cn(CODE_FRAME, className)}>{parts}</pre>;
}
