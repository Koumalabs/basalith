import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Outlet, useParams } from "react-router";

// Each page is replaced by its name, so the test reads the route table only.
function stub(name: string) {
  return {
    default: function Stub() {
      const p = useParams();
      return <h1>{`${name} ${JSON.stringify(p)}`}</h1>;
    },
  };
}
vi.mock("./layout/Shell", () => ({ default: () => <Outlet /> }));
vi.mock("./pages/Login", () => stub("Login"));
vi.mock("./pages/Projects", () => stub("Projects"));
vi.mock("./pages/NewDatabaseContext", () => ({ NewDatabaseRedirect: stub("NewDatabase").default }));
vi.mock("./pages/Project", () => stub("Project"));
vi.mock("./pages/explorer/Tables", () => stub("Tables"));
vi.mock("./pages/explorer/SqlEditor", () => stub("SqlEditor"));
vi.mock("./pages/status/Status", () => stub("Status"));
vi.mock("./pages/server/ModulesPage", () => stub("Modules"));
vi.mock("./pages/server/ServicesPage", () => stub("Services"));
vi.mock("./pages/server/PortsPage", () => stub("Ports"));
vi.mock("./pages/server/UpdatesPage", () => stub("Updates"));
vi.mock("./pages/server/AlertsPage", () => stub("Alerts"));
vi.mock("./pages/server/ConfigPage", () => stub("Config"));
vi.mock("./pages/base/Health", () => stub("Health"));
vi.mock("./pages/base/Backups", () => stub("Backups"));
vi.mock("./pages/base/Settings", () => stub("Settings"));
vi.mock("./pages/base/Accounts", () => stub("Accounts"));
vi.mock("./connect/ConnectContext", () => ({ ConnectRedirect: stub("Connect").default }));
vi.mock("./pages/structure/IndexesPage", () => stub("Indexes"));
vi.mock("./pages/structure/SchemaPage", () => stub("Schema"));
vi.mock("./pages/structure/FunctionsPage", () => stub("Functions"));
vi.mock("./pages/structure/TriggersPage", () => stub("Triggers"));
vi.mock("./pages/structure/TypesPage", () => stub("Types"));
vi.mock("./pages/structure/ExtensionsPage", () => stub("Extensions"));
vi.mock("./pages/pool/PoolPage", () => stub("Pool"));
vi.mock("./pages/cache/CachePage", () => stub("Cache"));

import { AppRoutes } from "./routes";

function at(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <AppRoutes />
    </MemoryRouter>,
  );
}

const P = '{"name":"pilote"}';
const cases: [string, string][] = [
  ["/login", "Login {}"],
  ["/", "Projects {}"],
  ["/new-database", "NewDatabase {}"],
  ["/cache", "Cache {}"],
  ["/server", "Status {}"],
  ["/server/modules", "Modules {}"],
  ["/server/services", "Services {}"],
  ["/server/ports", "Ports {}"],
  ["/server/updates", "Updates {}"],
  ["/server/alerts", "Alerts {}"],
  ["/server/configuration", "Config {}"],
  ["/projects/pilote", `Project ${P}`],
  ["/projects/pilote/connect", `Connect ${P}`],
  ["/projects/pilote/tables", `Tables ${P}`],
  ["/projects/pilote/tables/public/clients", 'Tables {"name":"pilote","schema":"public","table":"clients"}'],
  ["/projects/pilote/sql", `SqlEditor ${P}`],
  ["/projects/pilote/structure/schema", `Schema ${P}`],
  ["/projects/pilote/structure/indexes", `Indexes ${P}`],
  ["/projects/pilote/structure/functions", `Functions ${P}`],
  ["/projects/pilote/structure/triggers", `Triggers ${P}`],
  ["/projects/pilote/structure/types", `Types ${P}`],
  ["/projects/pilote/structure/extensions", `Extensions ${P}`],
  ["/projects/pilote/pool", `Pool ${P}`],
  ["/projects/pilote/backups", `Backups ${P}`],
  ["/projects/pilote/health", `Health ${P}`],
  ["/projects/pilote/accounts", `Accounts ${P}`],
  ["/projects/pilote/settings", `Settings ${P}`],
];

// Former French paths, built from segments.
const OLD_PATHS = [
  ["projets", "x"], ["connexion"], ["serveur"], ["projects", "pilote", "sauvegardes"], ["projects", "pilote", "structure", "index"],
  ["etat"], ["projects", "pilote", "activite"], ["projects", "pilote", "erreurs"],
].map((parts) => ["", ...parts].join("/"));

describe("route table", () => {
  it.each(cases)("%s renders its page", async (path, heading) => {
    at(path);
    expect(await screen.findByRole("heading", { level: 1, name: heading })).toBeInTheDocument();
  });

  it.each(OLD_PATHS)(
    "%s is the not-found page, with a link home",
    async (path) => {
      at(path);
      expect(await screen.findByRole("heading", { level: 1, name: "Page not found" })).toBeInTheDocument();
      expect(screen.getByRole("link", { name: "Back to home" })).toHaveAttribute("href", "/");
    },
  );
});
