import { memo, useMemo, useState } from "react";
import { ChevronDown, ChevronRight, Eye, KeyRound, RefreshCw, Search, Table2 } from "lucide-react";
import type { DbCatalog } from "../../api-types";
import { Button, Input, Select } from "../../ui";
import { formatCount } from "./cells";
import { compactType, quoteIdent } from "./sqlText";

type Props = {
  cat: DbCatalog | null;
  busy: boolean;
  failed: boolean;
  onInsert: (text: string) => void;
  onRefresh: () => void;
};

// Schema of the left bar (mockup .tree): a click on a table or a
// column inserts its name at the cursor; the arrow expands the columns.
function SchemaTree({ cat, busy, failed, onInsert, onRefresh }: Props) {
  const schemas = useMemo(() => cat?.schemas ?? [], [cat]);
  const [schema, setSchema] = useState<string | null>(null);
  const [filter, setFilter] = useState("");
  const [open, setOpen] = useState<Set<string>>(() => new Set());
  const cur = schemas.find((s) => s.name === schema) ?? schemas[0];
  const q = filter.trim().toLowerCase();
  const tables = (cur?.tables ?? []).filter((t) => q === "" || t.name.toLowerCase().includes(q));
  const toggle = (k: string) =>
    setOpen((o) => {
      const n = new Set(o);
      if (n.has(k)) n.delete(k);
      else n.add(k);
      return n;
    });
  const tableName = (name: string) => (cur && cur.name !== "public" ? `${quoteIdent(cur.name)}.${quoteIdent(name)}` : quoteIdent(name));

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex flex-none flex-col gap-2 p-2.5">
        <Input
          type="search"
          size="sm"
          aria-label="Filter tables"
          placeholder="Filter tables"
          prefix={<Search size={14} aria-hidden="true" />}
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
        {schemas.length > 1 && (
          <Select size="sm" aria-label="Schema" value={cur?.name ?? ""} onChange={(e) => setSchema(e.target.value)} className="font-mono">
            {schemas.map((s) => <option key={s.name} value={s.name}>{s.name}</option>)}
          </Select>
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-auto pb-2">
        {!cat && !failed && <p className="m-0 px-3.5 py-1 text-[12px] text-t3">Reading the schema…</p>}
        {failed && !cat && <p className="m-0 px-3.5 py-1 text-[12px] text-t3">Could not read the schema.</p>}
        {cat && tables.length === 0 && (
          <p className="m-0 px-3.5 py-1 text-[12px] text-t3">{q ? "No table matches." : "No tables in this schema."}</p>
        )}
        <ul className="m-0 list-none p-0">
          {tables.map((t) => {
            const k = `${cur!.name}.${t.name}`;
            const isOpen = open.has(k);
            const Icon = t.kind === "view" || t.kind === "materialized_view" ? Eye : Table2;
            return (
              <li key={k}>
                <div className="flex items-center text-[12.5px] text-t2 hover:bg-surface-2 hover:text-t1">
                  <button
                    type="button"
                    aria-expanded={isOpen}
                    aria-label={`Columns of ${t.name}`}
                    onClick={() => toggle(k)}
                    className="grid size-6 shrink-0 cursor-pointer place-items-center border-0 bg-transparent pl-1.5 text-t3 hover:text-t1 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand"
                  >
                    {isOpen ? <ChevronDown size={13} aria-hidden="true" /> : <ChevronRight size={13} aria-hidden="true" />}
                  </button>
                  <button
                    type="button"
                    title={`Insert ${t.name} at the cursor`}
                    aria-label={`Insert ${t.name}${t.rowsEstimate >= 0 ? `, about ${formatCount(t.rowsEstimate)} ${t.rowsEstimate === 1 ? "row" : "rows"}` : ""}`}
                    onClick={() => onInsert(tableName(t.name))}
                    className="flex min-w-0 flex-1 cursor-pointer items-center gap-[7px] border-0 bg-transparent py-1 pr-3.5 pl-1 text-left text-inherit focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand"
                  >
                    <Icon size={14} aria-hidden="true" className="shrink-0 text-t3" />
                    <span className="min-w-0 truncate">{t.name}</span>
                    {t.rowsEstimate >= 0 && <span className="ml-auto shrink-0 text-[11px] text-t3">{formatCount(t.rowsEstimate)}</span>}
                  </button>
                </div>
                {isOpen && (
                  <ul className="m-0 list-none p-0">
                    {t.columns.map((c) => (
                      <li key={c.name}>
                        <button
                          type="button"
                          title={`Insert ${c.name} at the cursor`}
                          aria-label={`Insert ${c.name}${c.primaryKey ? ", primary key" : ""}, ${c.type}`}
                          onClick={() => onInsert(quoteIdent(c.name))}
                          className="flex w-full cursor-pointer items-center gap-2 border-0 bg-transparent py-[2.5px] pr-3.5 pl-[38px] text-left font-mono text-[11.5px] text-t2 hover:bg-surface-2 hover:text-t1 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-brand"
                        >
                          {c.primaryKey ? <KeyRound size={11} aria-hidden="true" className="shrink-0 text-pk" /> : <span aria-hidden="true" className="w-[11px] shrink-0" />}
                          <span className={c.primaryKey ? "min-w-0 truncate text-pk" : "min-w-0 truncate"}>{c.name}</span>
                          <span className="ml-auto max-w-[55%] shrink-0 truncate text-t3">{compactType(c.type)}</span>
                        </button>
                      </li>
                    ))}
                  </ul>
                )}
              </li>
            );
          })}
        </ul>
      </div>
      <div className="flex flex-none border-t border-line p-2">
        <Button size="sm" variant="ghost" onClick={onRefresh} disabled={busy}>
          <RefreshCw size={14} aria-hidden="true" />
          Refresh schema
        </Button>
      </div>
    </div>
  );
}

export default memo(SchemaTree);
