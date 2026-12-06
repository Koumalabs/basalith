import { useEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { useLocation, useNavigate, useParams } from "react-router";
import { api, ApiError } from "../../api";
import type { Connection } from "../../api-types";
import { useConnect } from "../../connect/ConnectContext";
import { Button, Card, CardBody, DangerZone, Label, PageError } from "../../ui";
import DeleteDialog from "../DeleteDialog";
import { BasePage } from "./BasePage";
import { CacheSettings } from "./CacheSettings";
import { useBase } from "./useBase";

// Regenerates the password after confirmation, then opens the Connect panel
// with the new URLs. They live only in the panel's state: no URL, no router
// state, no log.
function PasswordSection({ name }: { name: string }) {
  const { openConnect } = useConnect();
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);
  const resetting = useRef(false);
  const regenButton = useRef<HTMLButtonElement>(null);
  const sectionRef = useRef<HTMLElement>(null);

  // Arrival through "Regenerate it in Settings" of the Connect panel: the
  // section scrolls into view and its button takes focus.
  const location = useLocation();
  useEffect(() => {
    if (location.hash !== "#password") return;
    sectionRef.current?.scrollIntoView?.({ block: "start" });
    regenButton.current?.focus();
  }, [location.key, location.hash]);

  async function regenerate() {
    if (resetting.current) return;
    resetting.current = true;
    setBusy(true);
    setError("");
    setDone(false);
    try {
      const c = await api.post<Connection>(`/api/v1/projects/${encodeURIComponent(name)}/reset-password`);
      // The "Regenerate" button disappears with the confirmation: focus first
      // goes back to "Regenerate password", which the panel keeps as its
      // opener and returns to on close (not <body>).
      flushSync(() => {
        setConfirming(false);
        setDone(true);
      });
      regenButton.current?.focus();
      openConnect(c);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Unexpected error.");
    } finally {
      resetting.current = false;
      setBusy(false);
    }
  }

  return (
    <section id="password" ref={sectionRef}>
      <Card>
        <CardBody className="flex flex-col gap-3">
          <div>
            <Label as="h2" className="m-0">Password</Label>
            <p className="mt-1.5 mb-0 text-t2">A new password replaces the old one: your applications will need the new URLs.</p>
          </div>
          <div>
            {!confirming ? (
              <Button ref={regenButton} onClick={() => setConfirming(true)}>Regenerate password</Button>
            ) : (
              // Confirmation in place: it warns of a cut (flat tint, no border).
              <div role="alertdialog" aria-labelledby="regen-msg" className="rounded-md bg-warn-soft p-3">
                <p id="regen-msg" className="m-0 text-t1">The connections open with the old password will be cut.</p>
                <div className="mt-3 flex items-center gap-2">
                  <Button disabled={busy} onClick={() => setConfirming(false)}>Cancel</Button>
                  <Button variant="primary" disabled={busy} onClick={() => void regenerate()}>Regenerate</Button>
                </div>
              </div>
            )}
          </div>
          {/* Empty, the region stays in the tree (out of the flow, no display:none): its content is announced. */}
          <p className="m-0 text-t2 empty:absolute" role="status">
            {done ? "Password regenerated: the new URLs are in the Connect panel, to copy into your applications." : ""}
          </p>
          {error && <PageError>{error}</PageError>}
        </CardBody>
      </Card>
    </section>
  );
}

function SettingsView({ name }: { name: string }) {
  const navigate = useNavigate();
  const base = useBase(name);
  const { project, server } = base;
  const [deleting, setDeleting] = useState(false);

  return (
    <BasePage name={name} title="Settings" base={base}>
      {project && server && (
        <>
          <PasswordSection name={name} />
          <CacheSettings name={name} project={project} moduleOn={server.cache != null} />
          <section className="mt-4">
            <DangerZone
              titleAs="h2"
              title="Danger zone"
              description="Deletion is permanent: the database, its role and its migrations access disappear."
              action={<Button variant="danger" className="shrink-0" onClick={() => setDeleting(true)}>Delete database</Button>}
            />
          </section>
          {deleting && (
            <DeleteDialog
              name={name}
              onClose={() => setDeleting(false)}
              onSending={base.pause}
              backups={project.lastBackupAt ? { dir: server.backupDir, days: server.backupRetentionDays } : null}
              stats={{ tables: project.tables, sizeBytes: project.sizeBytes, tablesUnknown: project.tablesUnknown }}
              onDeleted={(warning) => navigate("/", { state: { deleted: name, warning } })}
            />
          )}
        </>
      )}
    </BasePage>
  );
}

// key={name}: changing database remounts the page (and clears its message).
export default function Settings() {
  const { name } = useParams();
  if (!name) return null;
  return <SettingsView key={name} name={name} />;
}
