import { createContext, useContext } from "react";
import type { ServerInfo } from "../api-types";

// Server record read once by the shell (Shell) and passed to the pages that
// need it (Postgres version in the status bar of the SQL editor), without a second read.
export const ServerInfoContext = createContext<ServerInfo | null>(null);

export const useServerInfoValue = () => useContext(ServerInfoContext);
