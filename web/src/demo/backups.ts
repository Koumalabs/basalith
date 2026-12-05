// Backups of a project (projectBackups in internal/api/projects.go): the
// nightly dumps, the most recent first, with the retention and whether the
// backups module is on.
import type { ProjectBackups } from "../api-types";
import { isResponse, pathProject } from "./projects";
import { ok, route } from "./router";
import { SERVER, backupsOf, state } from "./state";

route("GET", "/api/v1/projects/{name}/backups", (req) => {
  const p = pathProject(req);
  if (isResponse(p)) return p;
  const body: ProjectBackups = {
    backups: backupsOf(p),
    retentionDays: SERVER.backupRetentionDays,
    enabled: state.modules.backups,
  };
  return ok(body);
});
