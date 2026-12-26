export type Project = {
  name: string;
  sizeBytes: number;
  connections: number;
  tables: number;
  // Present and true when the table count could not be read (tables is 0).
  tablesUnknown?: boolean;
  status: "healthy" | "warning" | "alert";
  // Why the state is not "healthy"; empty if healthy.
  statusReason: string;
  // Code of the cause of the state (slow, locks, connections, errors, server, backup); empty if healthy.
  statusCause: string;
  lastBackupAt: string | null;
};

// The shared Valkey cache in GET /api/v1/server (cache module). The numbers
// are null without a recent reading; a reading taken just after Valkey
// restarted can be all zeros. evictedKeys counts from Valkey's last start.
export type ServerCache = {
  enabled: boolean;
  port: number;
  usedBytes: number | null;
  maxBytes: number | null;
  evictedKeys: number | null;
  clients: number | null;
};

export type ServerInfo = {
  publicHost: string;
  poolerPort: number;
  poolerTLS: boolean;
  connections: number;
  postgresVersion: string;
  maxConnections: number;
  cpuPercent: number | null;
  memPercent: number | null;
  diskPercent: number | null;
  vercelRegion?: string;
  backupDir: string;
  backupRetentionDays: number;
  backupsEnabled: boolean;
  backupTime: string;
  // Server time minus UTC, in minutes (absent from older servers).
  utcOffsetMinutes?: number;
  certificate: { mode: CertMode; notAfter: string | null; fingerprint?: string };
  // null: the cache module is off (absent from older servers: off too).
  cache?: ServerCache | null;
};

export type ProjectBackups = {
  backups: { file: string; at: string; sizeBytes: number }[];
  retentionDays: number;
  enabled: boolean;
};

// Mode of the certificate the pooler serves ("selfsigned": no domain, IP address).
export type CertMode = "letsencrypt" | "provided" | "selfsigned" | "none" | "";

export type Connection = {
  databaseUrl: string;
  directUrl: string;
  passwordShown: boolean;
  warning?: string;
  // Pool mode behind DATABASE_URL; absent: unknown (shown as transaction,
  // the default of Basalith).
  mode?: "transaction" | "session";
};

// What the connection block of a cache access shows (CacheSection): its
// REDIS_URL, the prefix its keys must start with, and on a self-signed
// server (IP mode) the served certificate for REDIS_CA. The password is in
// the URL only right after a creation or a new password (passwordShown);
// otherwise the URL holds PASSWORD.
export type CacheConnection = {
  url: string;
  keyPrefix: string;
  passwordShown: boolean;
  ca?: string;
};

// GET /api/v1/cache: the Cache page. Module off: { enabled: false } only.
// The Valkey numbers come from the latest stored reading: null without a
// recent one (startedAt is never collected, always null for now).
export type CacheAccess = {
  name: string;
  clients: number;
  createdAt: string | null;
  // "deleting": a deletion stopped half-way (Delete again finishes it);
  // "custom": rules set by hand in Valkey, Basalith only deletes it.
  state: "ok" | "deleting" | "custom";
};

export type CacheValkey = {
  usedBytes: number | null;
  maxBytes: number | null;
  evictedKeys: number | null;
  clients: number | null;
  authFailures10m: number | null;
  startedAt: string | null;
};

export type CacheView =
  | { enabled: false }
  | {
      enabled: true;
      host: string;
      port: number;
      tls: "domain" | "selfsigned";
      // The served certificate, in self-signed mode only.
      ca?: string;
      valkey: CacheValkey;
      accesses: CacheAccess[];
      // The list could not be read (accesses is then empty).
      accessesError?: string;
    };

// Answer of a creation or a new password: the password is inside `url`,
// shown once. `warning`: the access works, but a step after it failed.
export type CacheCredentials = {
  name: string;
  url: string;
  keyPrefix: string;
  ca?: string;
  warning?: string;
};

export type CreatedProject = {
  project: Project;
  connection: Connection;
};

// --- Explorer: /api/v1/projects/{name}/db/... ---

export type DbTable = {
  name: string;
  kind: "table" | "view" | "materialized_view" | "foreign_table" | "partitioned_table";
  rowsEstimate: number;
  sizeBytes: number;
};

export type DbColumn = {
  name: string;
  type: string;
  nullable: boolean;
  default: string | null;
  comment: string | null;
  identity: "" | "always" | "by_default";
  generated: "" | "stored" | "virtual";
  expression: string | null;
};

export type DbConstraint = {
  name: string;
  type: "primary_key" | "foreign_key" | "unique" | "check" | "exclude";
  definition: string; // pg_get_constraintdef
};

export type DbStructure = {
  kind: DbTable["kind"];
  constraints: DbConstraint[];
  columns: DbColumn[];
  primaryKey: string[];
  foreignKeys: {
    name: string;
    columns: string[];
    refSchema: string;
    refTable: string;
    refColumns: string[];
  }[];
  indexes: {
    name: string;
    definition: string;
    unique: boolean;
    primary: boolean;
    sizeBytes: number;
    scans: number;
    backsConstraint: boolean;
  }[];
  checks: { name: string; definition: string }[];
};

// SQL editor catalog. rowsEstimate -1: never estimated (table never
// analyzed); default cut at 200 characters, null without a default or for a generated column.
export type DbCatalogColumn = { name: string; type: string; nullable: boolean; default: string | null; primaryKey: boolean };
export type DbCatalogTable = { name: string; kind: string; rowsEstimate: number; columns: DbCatalogColumn[] };
export type DbCatalog = {
  schemas: { name: string; tables: DbCatalogTable[] }[];
  truncated: boolean;
};

// Structure section (GET /db/relations, /db/indexes, /db/functions,
// /db/triggers, /db/types, /db/extensions). Each list stops at 2,000
// and says so (`truncated`).
export type DbRelColumn = { name: string; type: string; nullable: boolean; primaryKey: boolean; enum: boolean };
export type DbRelTable = { schema: string; name: string; rowsEstimate: number; sizeBytes: number | null; columns: DbRelColumn[] };
// sizeBytes null: table locked by another connection, size unknown.
export type DbForeignKey = {
  name: string;
  schema: string;
  table: string;
  columns: string[];
  refSchema: string;
  refTable: string;
  refColumns: string[];
  // A valid index (btree or hash), not partial, of the source starts with these columns.
  indexed: boolean;
  partitioned: boolean; // source table is partitioned: no CONCURRENTLY
};
export type DbRelations = { tables: DbRelTable[]; foreignKeys: DbForeignKey[]; truncated: boolean };

export type DbIndexInfo = {
  schema: string;
  table: string;
  name: string;
  columns: string[]; // column or expression, in order
  method: string;
  predicate: string | null; // condition of a partial index
  unique: boolean;
  primary: boolean;
  backsConstraint: boolean;
  sizeBytes: number | null; // null: locked, size unknown
  scans: number; // partitioned index: sum of its children
  definition: string; // empty if the table was locked
  partitioned: boolean;
  locked: boolean;
  signature: string; // equal for two indexes that index exactly the same thing
};
export type DbIndexList = {
  indexes: DbIndexInfo[];
  unindexedForeignKeys: DbForeignKey[];
  statsSince: string; // statistics reset, otherwise server start
  truncated: boolean;
};

export type DbFunction = {
  key: string; // schema.name(types), unique across overloads
  schema: string;
  name: string;
  arguments: string;
  result: string; // empty for a procedure
  language: string;
  kind: "function" | "procedure";
  volatility: "immutable" | "stable" | "volatile";
  securityDefiner: boolean;
  definition: string;
};
export type DbFunctionList = { functions: DbFunction[]; truncated: boolean };

export type DbTrigger = {
  schema: string;
  table: string;
  name: string;
  timing: "BEFORE" | "AFTER" | "INSTEAD OF";
  events: ("INSERT" | "DELETE" | "UPDATE" | "TRUNCATE")[];
  forEach: "ROW" | "STATEMENT";
  functionSchema: string;
  functionName: string;
  functionKey: string; // DbFunction.key of the function called
  enabled: boolean; // fires in normal operation
  replicaOnly: boolean; // ENABLE REPLICA: only on a replica
  definition: string;
};
export type DbTriggerList = { triggers: DbTrigger[]; truncated: boolean };

export type DbColumnRef = { schema: string; table: string; column: string };
export type DbUserType = {
  schema: string;
  name: string;
  kind: "enum" | "domain";
  values: string[];
  baseType: string;
  notNull: boolean;
  checks: string[];
  usedBy: DbColumnRef[];
};
export type DbTypeList = { types: DbUserType[]; truncated: boolean };

export type DbExtension = { name: string; version: string; schema: string; comment: string };
export type DbExtensionList = { installed: DbExtension[]; available: DbExtension[]; truncated: boolean };

// Value to write: null gives NULL, a string gives text, {default:true} gives DEFAULT.
export type DbValue = string | null | { default: true };

export type DbRowsQuery = {
  filters?: {
    column: string;
    op: "eq" | "neq" | "lt" | "lte" | "gt" | "gte" | "contains" | "is_null" | "is_not_null";
    value?: string | null;
  }[];
  sort?: { column: string; desc: boolean }[];
  limit?: number; // 100 by default, 500 at most
  offset?: number;
};

// A cell is its Postgres text, or null for NULL.
export type DbRowsResult = {
  columns: { name: string; type: string; editable: boolean }[];
  rows: (string | null)[][];
  truncated?: boolean[][];
  pageTruncated?: boolean; // page stopped at the byte cap, before limit rows
  total: number; // -1: unknown
  totalExact: boolean;
  key: string[];
};

export type DbSqlError = {
  message: string;
  detail?: string;
  hint?: string;
  code: string;
  position?: number;
  line?: number;
  column?: number;
};

export type DbRunResult = {
  results: {
    command: string;
    rowsAffected: number;
    columns: { name: string; type: string }[] | null;
    rows: (string | null)[][] | null;
    truncated: boolean;
  }[];
  error: DbSqlError | null;
  elapsedMs: number;
  truncated: boolean;
};

// truncated: list cut at 2,000 items.
export type DbSchemasResponse = { schemas: string[]; truncated: boolean };
export type DbTablesResponse = { tables: DbTable[]; truncated: boolean };
// row: the row written, cut like a page; truncated: one entry per column.
export type DbRowResponse = { row: (string | null)[]; truncated: boolean[] };
export type DbDeleteResponse = { deleted: number };

// Body of any API error response, explorer included.
export type DbErrorCode =
  | "bad_request" | "invalid_name" | "project_not_found" | "not_a_project"
  | "not_found" | "read_only_column" | "no_primary_key" | "row_gone" | "not_unique"
  | "constraint_violation" | "timeout" | "forbidden" | "database_error"
  | "body_too_large" | "unauthorized" | "csrf" | "internal";
export type DbError = { error: { code: DbErrorCode; message: string } };

// "Server status" page (routes /api/v1/status*).
export type StatusLevel = "ok" | "warning" | "alert";
export type StatusReason = { code: string; level: StatusLevel; message: string };
export type StatusBucket = {
  start: string;
  cpuPercent: number | null;
  memPercent: number | null;
  diskPercent: number | null;
  connections: number | null;
  maxConnections: number | null;
  queriesPerSec: number | null;
  transactionsPerSec: number | null;
  pgErrors: number;
  poolerErrors: number;
  errorRate: number | null;
  poolerWaiting: number | null;
};
export type StatusRange = "1h" | "24h" | "7d";
export type StatusResponse = {
  verdict: { level: StatusLevel; reasons: StatusReason[]; sampledAt: string | null };
  bucketSeconds: number;
  series: StatusBucket[];
  logBytes: number;
  // What reading the logs and pg_stat_statements could not collect,
  // over the period shown (lagSeconds: at the last reading).
  ingest: { lostBytes: number; skippedLines: number; lagSeconds: number; statementsEvicted: number };
  // Databases judged, the most worrying first.
  bases: StatusBase[];
};
export type StatusBase = {
  name: string; level: StatusLevel; slow: { since: string; meanMs: number; baselineMs: number } | null;
  reason: string; meanMs: number | null; connections: number; maxConnections: number;
};
export type SlowQuery = { database: string; query: string; calls: number; meanMs: number; totalMs: number; rows: number };
export type StatusErrorSource = "postgres" | "pooler";
export type RecentError = {
  at: string; source: StatusErrorSource; severity: string; sqlState: string;
  database: string; user: string; message: string;
};
export type ErrorGroup = { source: StatusErrorSource; sqlState: string; message: string; count: number; last: string };
export type StatusErrorsResponse = { recent: RecentError[]; groups: ErrorGroup[] };
export type ProjectSeries = { queriesPerSec: (number | null)[]; connections: (number | null)[]; sizeBytes: (number | null)[] };

// "Health" page of a database (routes /api/v1/status/bases/{name}…).
// Levels ok|warning|alert; the texts (title, evidence, likely) are
// written by the server: shown as they are.
export type BaseCause = {
  code: "slow" | "locks" | "connections" | "errors" | "server" | "backup" | "backup-unreadable";
  level: StatusLevel; title: string; evidence: string; main: boolean; query?: string; share?: number;
  // queryId: the query of `query` (slow code), as a string.
  queryId?: string;
};
// share: share of the time of its database (0 to 1), null if that time is zero.
export type PeriodQuery = {
  queryId: string; database?: string; query: string; calls: number;
  meanMs: number; totalMs: number; rows: number; share: number | null;
  // cacheHit: share of blocks read from cache (0 to 1), null without a block. maxMs and
  // minMs: extremes since queries.statsSince, null if not read.
  cacheHit: number | null; maxMs: number | null; minMs: number | null;
};
// count, first, last: over the period; hourly: 24 counts per hour over
// the last 24 hours, [23] = the current hour.
export type ErrorSummary = {
  database?: string; source: StatusErrorSource; sqlState: string; message: string;
  count: number; first: string; last: string; hourly: number[];
};
// /api/v1/status/period: queries and errors of the whole server. `others` and
// `partial` can be missing: read with a fallback.
export type PeriodResponse = {
  queries: { items: PeriodQuery[]; others?: number | null; partial?: boolean };
  errors: ErrorSummary[];
};
export type BaseHealth = {
  verdict: {
    level: StatusLevel;
    slow: { since: string; meanMs: number; baselineMs: number } | null;
    historyShort: boolean; likely: string; meanMs: number | null; errors: number; sampledAt: string | null;
    // Without a reading of the database over 15 min: the last reading of the server if it is
    // stale (collector stopped), otherwise null.
    lastSampleAt: string | null;
  };
  causes: BaseCause[]; connections: number; maxConnections: number; bucketSeconds: number;
  series: { start: string; meanMs: number | null; queriesPerSec: number | null; connections: number | null; partial: boolean }[];
  queries: { items: PeriodQuery[]; others: number | null; partial: boolean; statsSince: string | null };
  // errors: groups of the period (count over the period, hourly over 24 h).
  // errorsHourly: total errors of the database per hour over the 24 h
  // ending at the current hour ([23]), whatever the period; null if
  // not read.
  errors: ErrorSummary[]; errorsHourly: number[] | null; recent: RecentError[];
};
export type NowSession = { pid: number; user: string; application: string; state: string; seconds: number; stateSeconds: number; query: string };
export type BaseNow = { running: NowSession[]; blocked: { waiting: NowSession; blocker: NowSession; waitSeconds: number }[]; readAt: string };

// "Server" page (routes /api/v1/server/inventory*): the reading taken as
// root every minute, without the logs (read separately, on expand). The `error`
// codes are step codes; the texts are said by the page.
export type InventoryCheck = {
  id: string; title: string; status: "ok" | "failed" | "skipped";
  detail: string; fix: string; blocking: boolean;
};
// userMustDo empty: turning it off asks for nothing. channels: only
// for the active alerts module.
export type InventoryModule = {
  name: string; on: boolean; title: string; whenOn: string; whenOff: string; userMustDo: string;
  units: string[]; channels: string[]; error?: string;
};
// module empty: core service. present false: turned off with its module
// (error empty) or absent from the machine (error "missing").
export type InventoryService = {
  id: string; label: string; kind: "service" | "timer" | "container"; module: string; present: boolean;
  active: string; sub: string; since: string | null; restarts: number;
  lastRun: string | null; lastResult: string; nextRun: string | null; error?: string;
  // note "ufw": basalith-firewall.service absent because the firewall goes through UFW.
  // note "nftables": basalith-firewall-nftables.service inactive because nftables.service is.
  note?: string;
};
export type InventoryRow = { label: string; value: string; mono: boolean; secret: boolean };
export type InventoryGroup = { id: string; title: string; rows: InventoryRow[]; error?: string };
// Ports page: the three lists the firewall sees, read only (the console
// never opens nor closes a port). origin and command are already the texts
// to show; command empty: nothing to do. mode "off": the firewall module is
// disabled. noteCommand: the command the note ends on (absent from older
// binaries, empty when there is none).
export type PortEntry = { port: number; proto: "tcp" | "udp"; program: string; origin: string; command: string };
export type InventoryPorts = {
  mode: "nftables" | "ufw" | "off"; open: PortEntry[]; docker: PortEntry[]; blocked: PortEntry[]; note: string; noteCommand?: string;
};
export type InventoryResponse = {
  at: string; version: string; durationMs: number; ageSeconds: number;
  checks: InventoryCheck[]; modules: InventoryModule[]; services: InventoryService[]; config: InventoryGroup[];
  // null: the ports could not be read; absent from an inventory taken by an
  // older binary.
  ports?: InventoryPorts | null;
};
// filtered: detail lines removed (Postgres and pooler).
export type InventoryLog = {
  id: string; lines: { at: string; text: string }[]; filtered: boolean; error?: string; at: string;
};

// Updates (route /api/v1/server/updates): the state file of
// "updates check", reviewed for the binary in place, and the last 20
// automatic attempts, the most recent first. state null: not checked
// yet. Absent dates mean "none". Texts already cleaned and
// bounded by the server, shown as text.
export type UpdateStatus = "ok" | "warning" | "error" | "not-configured" | "disabled" | "";
export type UpdatesState = {
  checkedAt: string;
  basalith: {
    status: UpdateStatus; installed: string; latest: string; securitySince: string;
    postgres: string; pgbouncer: string; summary: string; security: boolean;
    lastSuccess?: string; failingSince?: string; error?: string;
  };
  postgres: { status: UpdateStatus; embedded: string; upstream: string; eol?: string; behindSince?: string; detail?: string };
  reboot: { required: boolean; since?: string; packages?: string[] };
  ubuntu: { status: UpdateStatus; unattended: boolean; securityPending: number; pendingSince?: string };
};
export type UpdateResult = "installed" | "failed" | "blocked" | "restarted" | "announced";
export type UpdateAttempt = {
  at: string; version?: string; result: UpdateResult; reason?: string;
  downtimeSeconds?: number; packages?: string[];
  // PgBouncer held the requests: they waited downtimeSeconds, none was refused.
  held?: boolean;
  // Automatic reboot refused (the previous one was not enough…).
  rebootRefused?: boolean;
  // Asked for in the console; absent: by the nightly run.
  source?: "console";
  // What became of the cache keys, when Valkey was restarted.
  cache?: UpdateCache;
};
export type UpdateCache = "kept" | "emptied";
// A service in the version in place and in the one to install. rebuilt: same
// version, another image. unknown: one of the two versions does not say.
export type UpdateComponent = {
  name: "postgres" | "pgbouncer" | "valkey"; installed: string; latest?: string;
  kind: "new" | "rebuilt" | "none" | "unknown";
};
// The last update started from the console. interrupted: it stopped without a
// result. inconsistent: it failed, and the previous version could not be put back.
export type UpdateStep = "prepare" | "backup" | "install" | "verify" | "rollback";
export type UpdateRun = {
  id: string; from: string; version: string;
  state: "running" | "installed" | "refused" | "failed" | "interrupted";
  step?: UpdateStep; message?: string; inconsistent?: boolean;
  downtimeSeconds?: number; held?: boolean; cache?: UpdateCache; cacheWhy?: string;
  startedAt: string; at: string; elapsedSeconds: number;
};
// Whether the version can be installed from the console, or why not.
export type UpdateWhy = "none" | "unpublished" | "settings" | "network" | "running" | "interrupted";
export type UpdateOffer = { ready: boolean; why?: UpdateWhy };
// Settings reread from basalith.conf on every request. auto: security
// updates install on their own (module active and network allowed),
// every night at `hour` (server time, HH:MM). network:
// BASALITH_UPDATES_NETWORK. settingsUnreadable: settings unreadable, auto and
// network false. attemptsUnreadable: history unreadable (attempts empty),
// the state is still read.
export type UpdatesResponse = {
  state: UpdatesState | null; attempts: UpdateAttempt[]; attemptsUnreadable?: boolean;
  auto: boolean; network: boolean;
  // autoReboot: BASALITH_UPDATES_REBOOT, shown only (changed with sudo basalith updates auto-reboot on|off).
  autoReboot?: boolean; hour: string; settingsUnreadable?: boolean;
  // build: commit of a binary that is not a published version, shown instead of "unknown".
  build?: string;
  // Valkey is absent from components when the cache module is off.
  components?: UpdateComponent[]; poolMode?: string; install?: UpdateOffer;
  // pending: the request that waits for its result.
  run?: UpdateRun | null; pending?: string | null;
};

// --- Accounts of a database: /api/v1/projects/{name}/accounts ---

export type AccountPreset = "read" | "write" | "custom";
export type AccountTableRef = { schema: string; table: string };
export type AccountTableGrant = AccountTableRef & { select: boolean; insert: boolean; update: boolean; delete: boolean };

// Reread from Postgres on every read. modified: real privileges different from the
// role of the mark (preset is then "custom", marked keeps the
// mark, tables the real privileges). unsafe: modified outside the console
// in a way the console refuses to repair (neither modify nor regenerate).
// deleting: interrupted deletion (preset and marked empty); only
// deletion is allowed. loginRemoved: login removed by hand
// (NOLOGIN, CONNECT removed, password expiry, limit 0); modifying
// or regenerating would reopen it, refused (409 account_login_removed): only
// deletion is allowed.
export type Account = {
  name: string; // short name, without "<database>."
  role: string; // <database>.<name>
  preset: AccountPreset | "";
  marked: AccountPreset | "";
  modified: boolean;
  unsafe: boolean;
  deleting: boolean;
  loginRemoved: boolean;
  allTables: boolean;
  tables: AccountTableGrant[];
  connLimit: number;
  openConnections: number;
};

export type AccountWarningKind = "security_definer" | "public_grant" | "rls";
export type AccountWarning = {
  kind: AccountWarningKind;
  object: string;
  privileges: string[];
  text: string;
  restrictable: boolean; // false for "rls": nothing to remove
};

// Rendered once, on creation and on regeneration.
export type AccountCredentials = { role: string; password: string; appUrl: string; sessionUrl: string; pgDump: string };

export type AccountsResponse = {
  owner: { role: string };
  accounts: Account[];
  tables: AccountTableRef[];
  warnings: AccountWarning[];
};

// connLimit absent: 2; otherwise from 1 to 20.
export type AccountSpecInput = { preset: AccountPreset; tables?: AccountTableGrant[]; connLimit?: number };
export type CreateAccountInput = AccountSpecInput & { name: string };

// account absent: reread impossible, reread the list. warning: the
// account exists (or the password changed) but the operation did not
// go all the way; the credentials stay valid and will not be shown again.
export type CreatedAccount = { account?: Account; credentials: AccountCredentials; warning?: string };
export type UpdatedAccount = { account?: Account };
export type ResetAccountPassword = { credentials: AccountCredentials; warning?: string };
// DELETE …/accounts/{account}: body { confirm: "<short name>" }, response 204.
export type DeleteAccountInput = { confirm: string };
export type RestrictInput = { kind: AccountWarningKind; object: string };
export type RestrictResponse = { warnings?: AccountWarning[] };

// Alerts (GET /api/v1/server/alerts). Never a secret value: the
// channels only say "configured". message: already in English, without a
// secret (written by root).
export type AlertsAction = "configure" | "remove" | "test" | "watch";
export type AlertsChannel = "discord" | "telegram";
export type AlertsOutcome = {
  id: string;
  action: AlertsAction | "";
  channel?: string;
  ok: boolean;
  message: string;
  at: string;
};
// viewUnreadable: modules.json unreadable; watch and channels then say
// nothing about the real state.
export type AlertsResponse = {
  watch: boolean;
  channels: string[];
  last: AlertsOutcome | null;
  tests: Record<string, AlertsOutcome>;
  pending: string | null;
  viewUnreadable: boolean;
};
// POST /api/v1/server/alerts/requests → 202 { id }. values: Discord
// [webhook URL]; Telegram [bot token, chat]. Carries
// secrets: never logged, never in a URL.
export type AlertsRequest = {
  action: AlertsAction;
  channel?: AlertsChannel;
  values?: string[];
  watch?: boolean;
};

// GET /api/v1/projects/{name}/pool: the connection pool of a database, read
// only (engine.PoolReport). pooler.reachable false: the PgBouncer
// console did not answer, its numbers are 0. config.read false:
// pgbouncer.ini unreadable, budget zero. open null: unknown; limit 0: unknown.
export type PoolConfig = {
  read: boolean;
  mode: string;
  poolSize: number;
  reservePoolSize: number;
  reserveTimeoutSeconds: number;
  maxClientConn: number;
  serverIdleTimeoutSeconds: number;
};
export type PoolerLive = {
  reachable: boolean;
  clients: number;
  waiting: number;
  active: number;
  idle: number;
  maxWaitSeconds: number;
  clientsAll: number;
};
export type PostgresLive = { open: number; max: number; superuserReserved: number; reserved: number };
export type PoolBudget = {
  available: number;
  bases: { name: string; size: number }[];
  migrations: number;
  accounts: number;
  explorer: number;
  total: number;
  margin: number;
};
export type AccountConns = {
  role: string;
  kind: "application" | "migrations" | "account";
  open: number | null;
  // "pooler": server connections of SHOW POOLS; "postgres": pg_stat_activity,
  // all the connections of the role (for the application: migrations included).
  openFrom: "pooler" | "postgres" | "";
  limit: number;
  // True only for an account at its cap.
  reached: boolean;
};
export type PoolReport = {
  port: number;
  tls: boolean;
  config: PoolConfig;
  pooler: PoolerLive;
  postgres: PostgresLive;
  budget: PoolBudget | null;
  accounts: AccountConns[];
  migratePoolSize: number;
};

// GET /api/v1/pool/settings: the pool settings (internal/api
// PoolSettingsView). values and digests null: files unreadable; usage
// null: Postgres does not answer; last: the last result ("interrupted"
// if it will never finish); pending: the request of this console that is waiting.
// The usage lists can arrive as null (empty Go slice).
export type PoolValues = { size: number; reserve: number; mode: string; clients: number; maxConnections: number };
export type PoolUsage = {
  bases: string[] | null;
  accountLimits: number[] | null;
  explorerLimits: number[] | null;
  superuserReserved: number;
  reserved: number;
};
export type PoolBound = { min: number; max: number };
export type PoolDigests = { pgbouncer: string; postgres: string };
export type PoolResultState = "applied" | "refused" | "failed" | "running" | "interrupted";
export type PoolResult = {
  id: string;
  source: "console" | "command";
  state: PoolResultState;
  message: string;
  before?: PoolValues;
  after?: PoolValues;
  restart: boolean;
  downtimeSeconds?: number;
  // PgBouncer held the requests during the restart (none was refused).
  held?: boolean;
  startedAt: string;
  at: string;
};
export type PoolSettingsView = {
  values: PoolValues | null;
  bounds: { size: PoolBound; reserve: PoolBound; clients: PoolBound; maxConnections: PoolBound };
  modes: string[];
  nofile: number;
  digests: PoolDigests | null;
  usage: PoolUsage | null;
  host: string;
  last: PoolResult | null;
  pending: string | null;
};
// POST /api/v1/pool/settings: 202 { id }.
export type PoolSettingsInput = { values: PoolValues; digests: PoolDigests; restart: boolean };

// Domain page (GET /api/v1/server/domain). "interrupted" is never written by
// root: the console reads it from a "running" result whose service stopped.
export type DomainState = "running" | "done" | "failed" | "refused" | "interrupted";

export type DomainResult = {
  id: string;
  state: DomainState;
  domain: string;
  cause?: string;
  fix?: string;
  // On a success: what is left to do (the console did not restart).
  note?: string;
  startedAt: string;
  at: string;
};

export type DomainRecord = { type: "A" | "AAAA"; value: string };

export type DomainView = {
  mode: CertMode;
  host: string;
  // A domain can be added: the server has none and Basalith makes its certificate.
  canAdd: boolean;
  records: DomainRecord[];
  certificate: { mode: CertMode; notAfter: string | null; fingerprint?: string } | null;
  // Warning shown before the switch (install.MsgPinnedAppsStop).
  pinnedNote: string;
  last: DomainResult | null;
  pending: string | null;
};

export type DomainCheck = { ok: boolean; detail: string; fix: string };
