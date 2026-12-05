import { useId } from "react";
import { RefreshCw } from "lucide-react";
import { Link } from "react-router";
import { Button, cn, PageError, Table, Tag, Td, Th } from "../../ui";
import type { DbColumn, DbStructure } from "../../api-types";
import CopySql from "./CopySql";
import { kindLabel } from "./TableList";
import type { StructureState } from "./useStructure";

const q = (s: string) => `"${s.replace(/"/g, '""')}"`;
const qualified = (schema: string, table: string) => `${q(schema)}.${q(table)}`;
// Target table shown: the schema appears only if it differs from the table's.
export const refLabel = (refSchema: string, refTable: string, schema: string) =>
  refSchema === schema ? refTable : `${refSchema}.${refTable}`;

export const DDL_HEADER =
  "-- Rebuilt from the catalog. Not included: sequences (nextval), partitioning, options, privileges, comments. Review before use.";

function columnSql(c: DbColumn): string {
  let s = `  ${q(c.name)} ${c.type}`;
  if (c.generated !== "") s += ` GENERATED ALWAYS AS (${c.expression ?? "NULL /* expression not read */"}) ${c.generated === "virtual" ? "VIRTUAL" : "STORED"}`;
  else if (c.identity !== "") s += ` GENERATED ${c.identity === "always" ? "ALWAYS" : "BY DEFAULT"} AS IDENTITY`;
  else if (c.default !== null) s += ` DEFAULT ${c.default}`;
  if (!c.nullable) s += " NOT NULL";
  return s;
}

// DDL rebuilt from the catalog: columns, constraints (exact Postgres definition),
// then the indexes that do not back a constraint.
export function createTableSql(s: DbStructure, schema: string, table: string): string {
  const lines = [
    ...s.columns.map(columnSql),
    ...s.constraints.map((k) => `  CONSTRAINT ${q(k.name)} ${k.definition}`),
  ];
  const out = [DDL_HEADER, `CREATE TABLE ${qualified(schema, table)} (\n${lines.join(",\n")}\n);`];
  for (const i of s.indexes) if (!i.backsConstraint) out.push(`${i.definition};`);
  return out.join("\n");
}

type Props = { project: string; schema: string; table: string; state: StructureState };

const MONO = "font-mono text-[12px]";

// Section title: board label (.lab), tied to the table it names.
function Heading({ id, children }: { id: string; children: string }) {
  return (
    <h2 id={id} className="mt-2.5 mb-0 text-[12px] font-medium text-t2">
      {children}
    </h2>
  );
}

// Read failure (no data): the cause and "Retry".
export function ReadFailure({ text, onRetry }: { text: string; onRetry: () => void }) {
  return (
    <PageError>
      <span className="flex flex-wrap items-center gap-2.5">
        {text}
        <Button size="sm" onClick={onRetry}>Retry</Button>
      </span>
    </PageError>
  );
}

export default function Structure({ project, schema, table, state }: Props) {
  const { data, error, reload } = state;
  const uid = useId();
  if (!data) {
    return error ? <ReadFailure text={`Could not read the structure: ${error}`} onRetry={reload} /> : <p className="m-0 text-t2">Loading…</p>;
  }
  const pk = new Set(data.primaryKey);
  const base = `/projects/${encodeURIComponent(project)}/tables`;

  return (
    <div className="flex flex-col gap-2.5">
      {error && <PageError>{`Structure not refreshed: ${error}`}</PageError>}
      <div className="flex flex-wrap items-center gap-2">
        <CopySql
          sql={createTableSql(data, schema, table)}
          label="Copy SQL (approximate)"
          disabled={data.kind !== "table"}
          disabledReason={`No CREATE TABLE for this object (${kindLabel(data.kind).toLowerCase()}). Copy its definition from the SQL editor.`}
        />
        <span className="flex-1" />
        <Button size="sm" onClick={reload}>
          <RefreshCw size={14} aria-hidden="true" />
          Refresh
        </Button>
      </div>

      <Heading id={`${uid}-h0`}>Columns</Heading>
      <Table aria-labelledby={`${uid}-h0`}>
        <thead>
          <tr>
            {["Name", "Type", "NULL", "Default", "Identity / generated", "Comment"].map((h) => <Th key={h} scope="col">{h}</Th>)}
          </tr>
        </thead>
        <tbody>
          {data.columns.map((c) => (
            <tr key={c.name}>
              <Td className={MONO}>
                {c.name}
                {pk.has(c.name) && (
                  <span title="Primary key" className="ml-1.5 inline-flex align-middle">
                    <Tag className="border-line-3 text-pk">PK<span className="sr-only">, primary key</span></Tag>
                  </span>
                )}
              </Td>
              <Td className={cn(MONO, "text-t2")}>{c.type}</Td>
              <Td>{c.nullable ? "yes" : "no"}</Td>
              <Td className={cn(MONO, "text-t2")}>{c.default ?? ""}</Td>
              <Td>
                {c.generated !== "" ? (
                  <span>{c.generated === "virtual" ? "generated (virtual)" : "generated"}<code className={MONO}>{c.expression ? `: ${c.expression}` : ""}</code></span>
                ) : c.identity !== "" ? (c.identity === "always" ? "identity (always)" : "identity (by default)") : ""}
              </Td>
              <Td className="text-t2">{c.comment ?? ""}</Td>
            </tr>
          ))}
        </tbody>
      </Table>

      <Heading id={`${uid}-h1`}>Foreign keys</Heading>
      {data.foreignKeys.length === 0 ? (
        <p className="m-0 text-t2">No foreign keys.</p>
      ) : (
        <Table aria-labelledby={`${uid}-h1`}>
          <thead>
            <tr>{["Name", "Columns", "Target table", "Target columns"].map((h) => <Th key={h} scope="col">{h}</Th>)}</tr>
          </thead>
          <tbody>
            {data.foreignKeys.map((f) => (
              <tr key={f.name}>
                <Td className={MONO}>{f.name}</Td>
                <Td className={MONO}>{f.columns.join(", ")}</Td>
                <Td>
                  <Link
                    className={cn(MONO, "text-t1 underline decoration-line-3 underline-offset-[3px] hover:decoration-t3 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand")}
                    to={`${base}/${encodeURIComponent(f.refSchema)}/${encodeURIComponent(f.refTable)}`}
                  >
                    {refLabel(f.refSchema, f.refTable, schema)}
                  </Link>
                </Td>
                <Td className={MONO}>{f.refColumns.join(", ")}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}

      <Heading id={`${uid}-h2`}>CHECK constraints</Heading>
      {data.checks.length === 0 ? (
        <p className="m-0 text-t2">No CHECK constraints.</p>
      ) : (
        <Table aria-labelledby={`${uid}-h2`}>
          <thead>
            <tr>{["Name", "Definition"].map((h) => <Th key={h} scope="col">{h}</Th>)}</tr>
          </thead>
          <tbody>
            {data.checks.map((c) => (
              <tr key={c.name}>
                <Td className={MONO}>{c.name}</Td>
                <Td className={MONO}>{c.definition}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </div>
  );
}
