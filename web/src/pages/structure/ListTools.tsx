import type { ReactNode } from "react";
import { Search } from "lucide-react";
import { Input, Segmented } from "../../ui";

// Bar above a Structure list: what goes on the left (tabs), the search, and
// the schema choice when there are several.
export function ListTools({ search, onSearch, placeholder, schemas, schema, onSchema, children }: {
  search: string;
  onSearch: (v: string) => void;
  placeholder: string;
  schemas: string[];
  schema: string;
  onSchema: (s: string) => void;
  children?: ReactNode;
}) {
  return (
    <div className="mb-2 flex flex-wrap items-center gap-2 border-b border-line pb-2">
      {children}
      <span className="flex-1" />
      <Input
        type="search"
        size="sm"
        aria-label={placeholder}
        placeholder={placeholder}
        value={search}
        onChange={(e) => onSearch(e.target.value)}
        prefix={<Search size={14} aria-hidden="true" />}
        frameClassName="w-[220px] max-[720px]:w-full"
      />
      {schemas.length > 1 && <Segmented aria-label="Schema" value={schema} onChange={onSchema} options={schemas.map((s) => ({ value: s, label: s }))} />}
    </div>
  );
}

// The chosen schema if it still exists, otherwise the first (public first).
export const pickSchema = (schemas: string[], chosen: string | null) => (chosen && schemas.includes(chosen) ? chosen : (schemas[0] ?? "public"));

export const matches = (q: string, ...fields: string[]) => {
  const t = q.trim().toLowerCase();
  return !t || fields.some((f) => f.toLowerCase().includes(t));
};

// Button of the first cell: chooses the row (definition pane).
export const ROW_BUTTON =
  "cursor-pointer border-0 bg-transparent p-0 text-left font-mono text-[12px] whitespace-nowrap text-t1 hover:underline";
