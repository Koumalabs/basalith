// Projects of the demo (internal/api/projects.go). Task 2 only lists them:
// the shell, the sidebar and the home page read the list on every page.
// Creation, deletion and the project routes come with Task 3.
import { ok, route } from "./router";
import { projectBody, projectsByName } from "./state";

route("GET", "/api/v1/projects", () => {
  const now = Date.now();
  return ok({ projects: projectsByName().map((p) => projectBody(p, now)) });
});
