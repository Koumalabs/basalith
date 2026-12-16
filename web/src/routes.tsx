import { lazy, Suspense } from "react";
import { Link, Route, Routes } from "react-router";
import Placeholder from "./pages/Placeholder";
import Shell from "./layout/Shell";
import Login from "./pages/Login";
import Projects from "./pages/Projects";
import { NewDatabaseRedirect } from "./pages/NewDatabaseContext";
import Project from "./pages/Project";
import Tables from "./pages/explorer/Tables";
import Status from "./pages/status/Status";
import ModulesPage from "./pages/server/ModulesPage";
import ServicesPage from "./pages/server/ServicesPage";
import PortsPage from "./pages/server/PortsPage";
import UpdatesPage from "./pages/server/UpdatesPage";
import AlertsPage from "./pages/server/AlertsPage";
import ConfigPage from "./pages/server/ConfigPage";
import Domain from "./pages/server/Domain";
import Health from "./pages/base/Health";
import Backups from "./pages/base/Backups";
import Settings from "./pages/base/Settings";
import Accounts from "./pages/base/Accounts";
import { ConnectRedirect } from "./connect/ConnectContext";
import IndexesPage from "./pages/structure/IndexesPage";
import SchemaPage from "./pages/structure/SchemaPage";
import FunctionsPage from "./pages/structure/FunctionsPage";
import TriggersPage from "./pages/structure/TriggersPage";
import TypesPage from "./pages/structure/TypesPage";
import ExtensionsPage from "./pages/structure/ExtensionsPage";
import PoolPage from "./pages/pool/PoolPage";
import CachePage from "./pages/cache/CachePage";

// CodeMirror is heavy: it loads only when /projects/:name/sql is opened.
const SqlEditor = lazy(() => import("./pages/explorer/SqlEditor"));

function NotFound() {
  return (
    <>
      <Placeholder title="Page not found" />
      <p><Link to="/">Back to home</Link></p>
    </>
  );
}

export function AppRoutes() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route element={<Shell />}>
        <Route path="/" element={<Projects />} />
        <Route path="/new-database" element={<NewDatabaseRedirect />} />
        <Route path="/cache" element={<CachePage />} />
        <Route path="/server" element={<Status />} />
        <Route path="/server/modules" element={<ModulesPage />} />
        <Route path="/server/services" element={<ServicesPage />} />
        <Route path="/server/ports" element={<PortsPage />} />
        <Route path="/server/updates" element={<UpdatesPage />} />
        <Route path="/server/alerts" element={<AlertsPage />} />
        <Route path="/server/configuration" element={<ConfigPage />} />
        <Route path="/server/domain" element={<Domain />} />
        <Route path="/projects/:name" element={<Project />} />
        <Route path="/projects/:name/connect" element={<ConnectRedirect />} />
        <Route path="/projects/:name/tables" element={<Tables />} />
        <Route path="/projects/:name/tables/:schema/:table" element={<Tables />} />
        <Route path="/projects/:name/sql" element={<Suspense fallback={<p className="m-0 text-t2">Loading the editor…</p>}><SqlEditor /></Suspense>} />
        <Route path="/projects/:name/structure/schema" element={<SchemaPage />} />
        <Route path="/projects/:name/structure/indexes" element={<IndexesPage />} />
        <Route path="/projects/:name/structure/functions" element={<FunctionsPage />} />
        <Route path="/projects/:name/structure/triggers" element={<TriggersPage />} />
        <Route path="/projects/:name/structure/types" element={<TypesPage />} />
        <Route path="/projects/:name/structure/extensions" element={<ExtensionsPage />} />
        <Route path="/projects/:name/pool" element={<PoolPage />} />
        <Route path="/projects/:name/backups" element={<Backups />} />
        <Route path="/projects/:name/health" element={<Health />} />
        <Route path="/projects/:name/accounts" element={<Accounts />} />
        <Route path="/projects/:name/settings" element={<Settings />} />
        <Route path="*" element={<NotFound />} />
      </Route>
    </Routes>
  );
}
