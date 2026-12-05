import { useMemo, useState } from "react";
import { useParams } from "react-router";
import { CircleDashed, Copy as CopyIcon, Link2, Plus } from "lucide-react";
import type { LucideIcon } from "lucide-react";
import type { DbIndexInfo, DbIndexList } from "../../api-types";
import { formatSize } from "../../format";
import { Button, cn, Table, Tabs, Td, Th } from "../../ui";
import { AttentionList } from "./Attention";
import { ListTools, matches, pickSchema, ROW_BUTTON } from "./ListTools";
import { DefinitionPane } from "./DefinitionPane";
import { findings, sizeLabel, statsDays, tableLabel, UNUSED_AFTER_DAYS, usage, type Finding } from "./findings";
import { useOpenInEditor } from "./openInEditor";
import { StructurePage } from "./StructurePage";
import { schemasOf } from "./schemas";
import { useDbRead } from "./useDbRead";
import { formatInt, formatNumber, formatDay } from "../../format";

type Filter = "all" | "review" | "unique";

const ICON: Record<Finding["kind"], LucideIcon> = { unused: CircleDashed, duplicate: CopyIcon, fk: Link2 };

const MONO = "font-mono text-[12px]";

// "1.2 M" beyond a million, otherwise the whole number ("22,410").
export function formatReads(n: number): string {
  if (n >= 1_000_000) return `${formatNumber(n / 1_000_000)} M`;
  return formatInt(n);
}

const day = formatDay;

function headline(list: DbIndexList, now: Date): string {
  const known = list.indexes.every((i) => i.sizeBytes !== null);
  const total = sizeLabel(known ? list.indexes.reduce((s, i) => s + (i.sizeBytes ?? 0), 0) : null);
  const since = `Reads counted since ${day(list.statsSince)}`;
  const tail = statsDays(list.statsSince, now) < UNUSED_AFTER_DAYS ? `${since}: too early to say that an index is unused.` : since.endsWith(".") ? since : `${since}.`;
  // The whole database: the table, for its part, follows the chosen schema.
  const n = list.indexes.length;
  return `${n} ${n === 1 ? "index" : "indexes"} in the database, ${known ? `${total} in total` : "size unknown"}. ${tail}`;
}

const methodLabel = (i: DbIndexInfo) => (i.unique ? `${i.method}, unique` : i.method);

// Usage bar: reads on a logarithmic scale, relative to the most read index.
// Geometry by SVG attributes (no inline style).
function UsageBar({ scans, max }: { scans: number; max: number }) {
  const W = 90;
  const ratio = max > 0 ? Math.log10(1 + scans) / Math.log10(1 + max) : 0;
  return (
    <svg width={W} height={4} viewBox={`0 0 ${W} 4`} aria-hidden="true" className="shrink-0">
      <rect width={W} height={4} rx={2} className="fill-surface-3" />
      {ratio > 0 && <rect width={Math.max(3, W * ratio)} height={4} rx={2} className="fill-t3" />}
    </svg>
  );
}

function IndexesView({ project }: { project: string }) {
  const read = useDbRead<DbIndexList>(project, "indexes");
  const openInEditor = useOpenInEditor(project);
  const [filter, setFilter] = useState<Filter>("all");
  const [query, setQuery] = useState("");
  const [schema, setSchema] = useState<string | null>(null);
  const [chosen, setChosen] = useState<string | null>(null);
  const list = read.data;
  const now = new Date();
  const found = useMemo(() => (list ? findings(list, new Date()) : []), [list]);

  const schemas = list ? schemasOf(list.indexes) : [];
  const current = pickSchema(schemas, schema);
  const inSchema = (list?.indexes ?? []).filter((i) => i.schema === current);
  const flagged = (i: DbIndexInfo) => found.some((f) => f.index === i);
  // Findings of the chosen schema: the cards, the "To review" count and the table say the same thing.
  const schemaFound = found.filter((f) => (f.index ? f.index.schema : f.fk?.schema) === current);
  const fkFound = schemaFound.filter((f) => f.kind === "fk").length;
  const shown = inSchema
    .filter((i) => (filter === "review" ? flagged(i) : filter === "unique" ? i.unique : true))
    .filter((i) => matches(query, i.name, i.table, ...i.columns));
  const maxScans = Math.max(0, ...(list?.indexes ?? []).map((i) => i.scans));
  const selected = list?.indexes.find((i) => `${i.schema}.${i.name}` === chosen) ?? null;
  const selectedFinding = selected ? found.find((f) => f.index === selected) : undefined;

  const template = `-- New index: replace the table and the columns, then run.\nCREATE INDEX CONCURRENTLY ON "${current.replace(/"/g, '""')}"."table" ("column");`;

  return (
    <StructurePage
      title="Indexes"
      line={list ? headline(list, now) : null}
      read={read}
      truncated={list?.truncated}
      actions={
        <Button onClick={() => openInEditor(template)}>
          <Plus size={14} aria-hidden="true" />
          Create index
        </Button>
      }
    >
      {list && (
        <>
          <AttentionList
            items={schemaFound.map((f) => ({ key: f.key, icon: ICON[f.kind], title: f.title, target: f.target, text: f.text, action: "View query", onAction: () => openInEditor(f.sql) }))}
          />
          <div className={cn("grid gap-4", selected && "min-[1100px]:grid-cols-[minmax(0,1fr)_380px]")}>
            <div className="min-w-0">
              <ListTools search={query} onSearch={setQuery} placeholder="Search for an index" schemas={schemas} schema={current} onSchema={setSchema}>
                <Tabs
                  aria-label="Filter the indexes"
                  value={filter}
                  onChange={(v) => setFilter(v as Filter)}
                  items={[
                    { id: "all", label: "All", count: inSchema.length },
                    { id: "review", label: "To review", count: schemaFound.length },
                    { id: "unique", label: "Unique", count: inSchema.filter((i) => i.unique).length },
                  ]}
                />
              </ListTools>
              {shown.length === 0 ? (
                <p className="m-0 py-3 text-t2">{inSchema.length === 0 ? "No index in this schema." : "No index matches."}</p>
              ) : (
                <div className="overflow-x-auto">
                  <Table aria-label="Indexes">
                    <thead>
                      <tr>
                        {["Index", "Table", "Columns", "Method", "Size", "Reads", "Usage"].map((h) => (
                          <Th key={h} scope="col" numeric={h === "Size" || h === "Reads"}>{h}</Th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {shown.map((i) => {
                        const key = `${i.schema}.${i.name}`;
                        const use = usage(i, found);
                        const warn = flagged(i);
                        return (
                          <tr
                            key={key}
                            onClick={() => setChosen(key)}
                            className={cn("cursor-pointer", warn && "bg-warn-soft", chosen === key && "bg-surface-3")}
                          >
                            <Td className={MONO}>
                              <button
                                type="button"
                                aria-pressed={chosen === key}
                                onClick={(e) => { e.stopPropagation(); setChosen(key); }}
                                className={ROW_BUTTON}
                              >
                                {i.name}
                              </button>
                            </Td>
                            <Td className={cn(MONO, "whitespace-nowrap")}>{i.table}</Td>
                            <Td className={MONO}>
                              {i.columns.join(", ")}
                              {i.predicate && <span className="text-t3">{` WHERE ${i.predicate}`}</span>}
                            </Td>
                            <Td>
                              <span className="inline-flex h-[18px] items-center rounded-xs bg-surface-2 px-1.5 text-[11px] whitespace-nowrap text-t2">{methodLabel(i)}</span>
                            </Td>
                            <Td numeric className={cn("whitespace-nowrap", i.sizeBytes === null && "text-t3")}>{i.sizeBytes === null ? "unknown" : formatSize(i.sizeBytes)}</Td>
                            <Td numeric className="whitespace-nowrap tabular-nums">{formatReads(i.scans)}</Td>
                            <Td>
                              <span className="flex items-center gap-3 whitespace-nowrap">
                                <UsageBar scans={i.scans} max={maxScans} />
                                <span className={cn("text-[12px]", warn ? "text-warn" : "text-t3")}>{use}</span>
                              </span>
                            </Td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </Table>
                </div>
              )}
              {filter === "review" && fkFound > 0 && (
                <p className="m-0 py-3 text-[12.5px] text-t2">
                  {fkFound === 1 ? "And 1 foreign key without an index, at the top of the page." : `And ${fkFound} foreign keys without an index, at the top of the page.`}
                </p>
              )}
            </div>
            {selected && (
              <DefinitionPane
                title={selected.name}
                meta={`${tableLabel(selected.schema, selected.table)}, ${sizeLabel(selected.sizeBytes)}, ${formatReads(selected.scans)} ${selected.scans === 1 ? "read" : "reads"}`}
                sql={selected.definition ? `${selected.definition};` : ""}
                onClose={() => setChosen(null)}
                actions={selectedFinding && <Button size="sm" onClick={() => openInEditor(selectedFinding.sql)}>View query</Button>}
              >
                {!selected.definition && (
                  <p className="m-0 text-[12.5px] text-t2">Definition unreadable: another connection locks the table (ALTER TABLE, VACUUM FULL). Refresh later.</p>
                )}
                {selectedFinding && <p className="m-0 text-[12.5px] text-warn">{`${selectedFinding.title} : ${selectedFinding.text}`}</p>}
              </DefinitionPane>
            )}
          </div>
        </>
      )}
    </StructurePage>
  );
}

export default function IndexesPage() {
  const { name } = useParams();
  if (!name) return null;
  return <IndexesView key={name} project={name} />;
}
