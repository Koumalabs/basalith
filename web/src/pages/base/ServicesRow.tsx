import type { ServerInfo } from "../../api-types";
import { Dot } from "../../ui";
import { formatServerClock } from "../../format";

const DAY = 24 * 60 * 60 * 1000;
// Below this, the certificate dot turns amber.
const CERT_WARN_DAYS = 14;

const CERT_ISSUER: Record<string, string> = { letsencrypt: "Let's Encrypt", provided: "Provided", selfsigned: "Self-signed" };

type Tone = "ok" | "warn" | "err" | "off";
type Item = { key: string; text: string; dot: Tone };

function certificate(c: ServerInfo["certificate"], now: Date): Omit<Item, "key"> {
  if (c.mode === "none") return { text: "TLS off", dot: "off" };
  if (!c.notAfter) return { text: "Certificate unreadable", dot: "warn" };
  const days = Math.floor((new Date(c.notAfter).getTime() - now.getTime()) / DAY);
  const issuer = CERT_ISSUER[c.mode];
  const name = issuer ? `${issuer} certificate` : "Certificate";
  if (days < 0) return { text: `${name}, expired`, dot: "err" };
  return { text: `${name}, valid for ${days} ${days === 1 ? "day" : "days"}`, dot: days < CERT_WARN_DAYS ? "warn" : "ok" };
}

// Services row, at the bottom of a database overview: Postgres, pooler,
// certificate, backups (mockup `.svc`).
export default function ServicesRow({ server, now }: { server: ServerInfo; now: Date }) {
  const items: Item[] = [
    { key: "Postgres", text: `Postgres ${server.postgresVersion}`, dot: "ok" },
    { key: "Pooler", text: server.poolerTLS ? "Pooler with TLS" : "Pooler without TLS", dot: server.poolerTLS ? "ok" : "off" },
    { key: "Certificate", ...certificate(server.certificate, now) },
    {
      key: "Backups",
      text: server.backupsEnabled ? `Backups every night at ${formatServerClock(server.backupTime, server.utcOffsetMinutes)}` : "Backups are off",
      dot: server.backupsEnabled ? "ok" : "warn",
    },
  ];
  return (
    <ul aria-label="Services" className="m-0 mt-7 flex list-none flex-wrap gap-x-7 gap-y-2 rounded-lg border border-line px-4 py-3 text-[12.5px] text-t2">
      {items.map((it) => (
        <li key={it.key} data-svc={it.key} className="flex min-w-0 items-center gap-[7px]">
          <Dot tone={it.dot} />
          <span className="min-w-0">{it.text}</span>
        </li>
      ))}
    </ul>
  );
}
