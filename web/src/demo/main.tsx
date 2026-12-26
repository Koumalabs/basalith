// Entry of the demo (demo.html): the real console, answered by a fake API
// that runs in the browser. installFetch must run before the first request.
import { StrictMode, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { installFetch } from "./router";
import { installDownloads } from "./download";
import "./session";
import "./projects";
import "./cache";
import "./accounts";
import "./backups";
import "./server";
import "./status";
import "./health";
import "./explorer";
import { SessionProvider } from "../session";
import { AppRoutes } from "../routes";
import { page } from "../pages/server/useInstall";
import { Banner } from "./Banner";
// Same fonts and stylesheet as src/main.tsx.
import "@fontsource-variable/instrument-sans";
import "@fontsource-variable/jetbrains-mono";
import "../index.css";
import "./demo.css";

installFetch();
installDownloads();

// The console reloads the page once an update is installed. A reload would lose
// the state of the demo: the pages are mounted again instead.
function Console() {
  const [n, setN] = useState(0);
  useEffect(() => {
    page.reload = () => setN((v) => v + 1);
  }, []);
  return <AppRoutes key={n} />;
}

const basename = import.meta.env.BASE_URL.replace(/\/$/, "");

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <BrowserRouter basename={basename}>
      <SessionProvider>
        <Banner />
        <div className="demo-console">
          <Console />
        </div>
      </SessionProvider>
    </BrowserRouter>
  </StrictMode>,
);
