import { RefreshCw } from "lucide-react";
import { formatSize } from "../../format";
import { Button, PageError, Table, Td, Th } from "../../ui";
import CopySql from "./CopySql";
import { ReadFailure } from "./Structure";
import type { StructureState } from "./useStructure";
import { formatInt } from "../../format";

export const unusedHint = "never used since the statistics were last reset";

const MONO = "font-mono text-[12px]";

export default function Indexes({ state }: { state: StructureState }) {
  const { data, error, reload } = state;
  if (!data) {
    return error ? <ReadFailure text={`Could not read indexes: ${error}`} onRetry={reload} /> : <p className="m-0 text-t2">Loading…</p>;
  }

  return (
    <div className="flex flex-col gap-2.5">
      {error && <PageError>{`Indexes not refreshed: ${error}`}</PageError>}
      <div className="flex flex-wrap items-center gap-2">
        <CopySql sql={data.indexes.map((i) => `${i.definition};`).join("\n")} disabled={data.indexes.length === 0} />
        <span className="flex-1" />
        <Button size="sm" onClick={reload}>
          <RefreshCw size={14} aria-hidden="true" />
          Refresh
        </Button>
      </div>
      {data.indexes.length === 0 ? (
        <p className="m-0 text-t2">No indexes on this table.</p>
      ) : (
        <Table aria-label="Indexes">
          <thead>
            <tr>
              {["Name", "Definition", "Type", "Size", "Reads", "Note"].map((h) => (
                <Th key={h} scope="col" numeric={h === "Size" || h === "Reads"}>{h}</Th>
              ))}
            </tr>
          </thead>
          <tbody>
            {data.indexes.map((i) => (
              <tr key={i.name}>
                <Td className={MONO}>{i.name}</Td>
                <Td><code className={`${MONO} text-t2 whitespace-pre-wrap wrap-anywhere`}>{i.definition}</code></Td>
                <Td>{i.primary ? "primary" : i.unique ? "unique" : ""}</Td>
                <Td numeric>{formatSize(i.sizeBytes)}</Td>
                <Td numeric className={MONO}>{formatInt(i.scans)}</Td>
                <Td>{i.scans === 0 && !i.primary && <span className="text-warn">{unusedHint}</span>}</Td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </div>
  );
}
