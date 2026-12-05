import { useEffect, useState } from "react";
import { useParams } from "react-router";
import { api, ApiError } from "../../api";
import type { ProjectBackups } from "../../api-types";
import { formatBackupDate, formatSize, formatServerClock } from "../../format";
import { Button, Callout, Card, PageError, Table, Td, Th } from "../../ui";
import { BasePage } from "./BasePage";
import CopyButton from "./CopyButton";
import { useBase } from "./useBase";

const ENABLE = "sudo basalith module enable backups";

// Command to copy: monospace, readable in full (wrapped where needed).
const CMD = "font-mono text-[12px] text-t2 [overflow-wrap:anywhere]";

// With no option, `restore` creates a new database beside the old one: it never overwrites.
const restoreCommand = (name: string, file: string) => `sudo basalith restore ${name} ${file}`;

// One read on mount (and on "Refresh"): the list changes only once a night.
function useBackups(name: string, enabled: boolean) {
  const [data, setData] = useState<ProjectBackups | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [round, setRound] = useState(0);

  useEffect(() => {
    if (!enabled) return;
    const ctl = new AbortController();
    api
      .get<ProjectBackups>(`/api/v1/projects/${encodeURIComponent(name)}/backups`, { signal: ctl.signal })
      .then((d) => { setData(d); setError(null); })
      .catch((e) => {
        if ((e as Error)?.name === "AbortError") return;
        // Unknown database: `BasePage` (through useBase) announces it.
        if (e instanceof ApiError && e.code === "project_not_found") return;
        setError(e instanceof ApiError ? e.message : "Unexpected error.");
      });
    return () => ctl.abort();
  }, [name, enabled, round]);

  return { data, error, refresh: () => setRound((r) => r + 1) };
}

function BackupsView({ name }: { name: string }) {
  const base = useBase(name);
  const { server } = base;
  const { data, error, refresh } = useBackups(name, !base.notFound);

  return (
    <BasePage
      name={name}
      title="Backups"
      base={base}
      actions={<Button onClick={refresh}>Refresh</Button>}
    >
      {error && <PageError className="mb-4">{error}</PageError>}
      {data && server && (
        <>
          {data.enabled ? (
            <p className="mt-0 mb-2.5 text-t2">{`Every night at ${formatServerClock(server.backupTime, server.utcOffsetMinutes)} · kept ${data.retentionDays} ${data.retentionDays === 1 ? "day" : "days"}`}</p>
          ) : (
            <Callout tone="warn" role="note" title="Backups are off" className="my-3.5">
              <span className="mt-1.5 flex flex-wrap items-center gap-2">
                <code className={CMD}>{ENABLE}</code>
                <CopyButton text={ENABLE} />
              </span>
            </Callout>
          )}
          {data.backups.length === 0 ? (
            <p className="m-0 text-t2">
              {data.enabled
                ? `No backups yet. The first one runs tonight at ${formatServerClock(server.backupTime, server.utcOffsetMinutes)}.`
                : "No backups yet."}
            </p>
          ) : (
            <>
              <Card className="mt-2 overflow-x-auto">
                <Table>
                  <thead>
                    <tr>
                      <Th>Date</Th>
                      <Th>Size</Th>
                      <Th>Restore</Th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.backups.map((b) => {
                      const cmd = restoreCommand(name, b.file);
                      return (
                        <tr key={b.file}>
                          <Td>{formatBackupDate(b.at)}</Td>
                          <Td className="tabular-nums">{formatSize(b.sizeBytes)}</Td>
                          <Td>
                            <span className="flex flex-wrap items-center gap-2">
                              <code className={CMD}>{cmd}</code>
                              <CopyButton text={cmd} />
                            </span>
                          </Td>
                        </tr>
                      );
                    })}
                  </tbody>
                </Table>
              </Card>
              <p className="mt-1.5 mb-0 text-[12px] text-t2">{`A restore creates a new database ${name}_restore_<today's date> (the day you restore, not the day of the backup), without touching ${name}. Run the command on the server.`}</p>
            </>
          )}
        </>
      )}
    </BasePage>
  );
}

export default function Backups() {
  const { name } = useParams();
  if (!name) return null;
  return <BackupsView key={name} name={name} />;
}
