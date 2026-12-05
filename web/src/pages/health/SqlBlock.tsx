import type { ReactNode } from "react";
import { classHighlighter, highlightCode } from "@lezer/highlight";
import { PostgreSQL } from "@codemirror/lang-sql";
import { cn } from "../../ui";
import { formatSql } from "./formatSql";
import { SQL_BLOCK } from "./sqlFrame";

// SQL formatted and colored with the tok-* classes of the editor. Loaded
// lazily: the SQL parser only comes when a query is opened.
export default function SqlBlock({ sql, className }: { sql: string; className?: string }) {
  const text = formatSql(sql);
  const parts: ReactNode[] = [];
  highlightCode(
    text,
    PostgreSQL.language.parser.parse(text),
    classHighlighter,
    (code, classes) => parts.push(classes ? <span key={parts.length} className={classes}>{code}</span> : code),
    () => parts.push("\n"),
  );
  return <pre className={cn(SQL_BLOCK, className)}>{parts}</pre>;
}
