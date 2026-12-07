// The per-database cache fields the console no longer has (the Cache page
// replaced them). The demo still serves them until it gets the Cache page:
// typed here only so that it builds meanwhile.
import type { CacheConnection, Connection, Project } from "../api-types";

export type LegacyProject = Project & { cache?: boolean; cacheUnknown?: boolean };
export type LegacyConnection = Connection & { cache?: CacheConnection & { warning?: string } };
export type LegacyCreatedProject = { project: LegacyProject; connection: LegacyConnection };
