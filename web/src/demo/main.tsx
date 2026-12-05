// Entry of the demo (demo.html): the real console, answered by a fake API
// that runs in the browser. installFetch must run before the first request.
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { installFetch } from "./router";
import "./session";
import { SessionProvider } from "../session";
import { AppRoutes } from "../routes";
import { Banner } from "./Banner";
// Same fonts and stylesheet as src/main.tsx.
import "@fontsource-variable/instrument-sans";
import "@fontsource-variable/jetbrains-mono";
import "../index.css";
import "./demo.css";

installFetch();

const basename = import.meta.env.BASE_URL.replace(/\/$/, "");

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <BrowserRouter basename={basename}>
      <SessionProvider>
        <Banner />
        <div className="demo-console">
          <AppRoutes />
        </div>
      </SessionProvider>
    </BrowserRouter>
  </StrictMode>,
);
