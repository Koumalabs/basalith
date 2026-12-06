# Cache accesses Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace "one Valkey user per Postgres database" with a Cache section where Valkey accesses are created for themselves (one per app environment), from the console, the API and the CLI.

**Architecture:** A new package `internal/cacheaccess` holds the business rules (names, create / new password / delete in steps, list, file lock, outage log), on two small interfaces: `Admin` (Valkey, implemented by `internal/cache`) and `Dates` (creation dates, implemented by `internal/store`). The engine of databases loses every cache concern. The API gets `/api/v1/cache…`, the CLI `basalith cache …`, the console a `/cache` page built from the validated mockup.

**Tech Stack:** Go 1.26 (valkey-go v1.0.80, pgx, cobra, testcontainers), Valkey 9.2.1 (pinned image), React 19 + Vite + Tailwind 4 (console), Astro Starlight (docs).

**Spec:** `docs/superpowers/specs/2026-12-06-cache-acces-design.md` (French, binding). It builds on `docs/superpowers/specs/2026-12-06-cache-valkey-design.md` (container, TLS, ACL rule, firewall, watchdog, alerts: unchanged).

**Mockup (visual reference and starting code of the page):** `/Users/tharsan/Workspace/basalith/.worktrees/cache-proto/web/src/pages/cache/CachePage.tsx` (throwaway worktree, never committed; local state only).

## Global Constraints

- Access name: `^[a-z][a-z0-9_-]{0,47}$`; `default` and every name starting with `basalith` are reserved.
- Key prefix of an access: `<name>:`; ACL rule unchanged (today's `cache.ProjectRule`, renamed `AccessRule`).
- Credentials: `REDIS_URL=rediss://<name>:<password>@<host>:6380` (port from settings), `REDIS_KEY_PREFIX=<name>:`, `REDIS_CA` (served certificate) only in self-signed mode. Password: 32 random characters, shown once, Valkey stores only `#<sha256 hex>`.
- Delete order: (1) `ACL SETUSER <name> off resetpass`, `ACL SAVE`, `CLIENT KILL USER <name>`; (2) `SCAN MATCH <name>:*` + `UNLINK`; (3) `ACL DELUSER`, `ACL SAVE`, delete the date row. A user that is `off` = an interrupted delete.
- Create never scans keys; refuses a name present in Valkey (409, also when it is an interrupted delete).
- Non-standard users (rule differs from `AccessRule`, or name outside the format): listed as "Custom rules", Delete only; New password → 409 `cache_access_custom`. `default` and `basalith-admin` never listed.
- Mutating operations take a `flock` on `/var/lib/basalith/cache.lock` (shared by console user `basalith` and root CLI), never the Postgres advisory lock.
- No polling: the Cache page reads on open and after each action; the sidebar count is read once by the shell and updated after actions.
- Console texts in English, in the tone of the existing pages; no emoji; no colored side border on any element (active states use fills, as the existing UI does).
- Every commit: English message ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`; `git add` file by file; never `docs/design/maquettes/config-compte-v1.html` nor `.DS_Store`.
- Checks after each task: `go build ./... && go vet ./... && test -z "$(gofmt -l .)"`, `go test -short ./...`; integration tests of touched packages without `-short` (Docker available); when `web/` is touched, from `web/`: `npm run lint && npx vitest run && npx tsc -b && npm run build && npm run build:demo`.

## Review Focus

1. Two creates of the same name at the same time (console + CLI): exactly one succeeds, the other gets 409; the password shown to the winner keeps working. → Task 4 test `TestCreate_ConcurrentSameName`.
2. An access named `shop` next to `shop-dev`: neither reads nor writes the other's keys, on a real Valkey. → Task 2 test `TestAccessRule_PrefixesDoNotOverlap`.
3. A delete interrupted after step 1 (keys too many for the time limit): the access stays listed, `off`, "Deletion not finished", Delete only; a second Delete finishes; Create of that name is refused until then. → Task 4 tests `TestDelete_InterruptedThenResumed`, `TestCreate_RefusesInterruptedDelete`.
4. A hand-made Valkey user with `~*`: listed as custom, New password refused (its rights untouched), Delete works. → Task 2 test `TestUsers_FlagsCustomRules`, Task 4 test `TestResetPassword_RefusesCustom`.
5. Postgres stopped: list, create, new password and delete still work (dates show "—", the date write failure is one log line). → Task 4 test `TestCreate_DateStoreDown`.

---

### Task 1: Remove the database coupling (engine, layout, units, uninstall)

**Files:**
- Delete: `internal/engine/cache.go` and its tests; Modify: `internal/engine/{credentials,engine,errors,names,projects}.go` and their tests
- Modify: `internal/units/layout.go`, `internal/units/units.go`, `internal/uninstall/uninstall.go`, `internal/install` (layout step) and tests
- Modify: `internal/console/run.go` (`WithCache` no longer touches engine settings), `cmd/basalith/main.go`

**Interfaces:**
- Removed: `engine.CacheAdmin`, `CreateOptions`, `Engine.AddCache/RemoveCache/ResetCachePassword`, `Settings.Cache/CachePort/CachePendingDir`, `Credentials.Cache/Warning` (cache part), `Project.Cache/CacheUnknown`, `ValidateCacheName`, `ErrCache*`, `units.CachePendingDeleteDir`. `engine.Create(ctx, name)` takes no options again; Delete/List never call Valkey.
- Layout: new constant `units.CacheLockPath = "/var/lib/basalith/cache.lock"`, a file owner `basalith`, group `basalith`, mode `0660`, created by the layout (root CLI and console both open it); console unit `ReadWritePaths=-/var/lib/basalith/cache.lock`. Install and uninstall remove `/var/lib/basalith/cache-pending-delete` if it exists; uninstall removes `cache.lock` (also with `--keep-data`: it holds nothing).
- Keep `engine.OutageLog` (used by Task 4). Remove `var _ engine.CacheAdmin` and the engine error references from `internal/cache/lazy.go`/`admin.go`, keeping the old methods compiling against local error values until Task 2 rewrites them.

- [ ] **Step 1: Failing tests:** `TestLayout_CacheLock` (units: path, owner, mode); `TestInstall_RemovesPendingDeleteDir` (fake files: dir present → removed); `TestUninstall_RemovesCacheLock`; engine `TestCreate_NeverTouchesCache` is no longer expressible — instead delete the cache tests and confirm `go vet ./internal/engine` passes with no `Cache` symbol left (`! grep -rn "Cache" internal/engine --include='*.go' | grep -v -i "tablecache\|tableCache\|countCache\|OutageLog"` → no output).
- [ ] **Step 2:** run them → FAIL.
- [ ] **Step 3: Implement** the removals and layout changes; the API and CLI that called the removed functions are rewritten in Tasks 5 and 6 — to keep the tree building, this task also deletes `internal/api/projects_cache.go` and its routes, and the `--cache` flag and `project cache` command from `internal/cli/project.go` (with their tests).
- [ ] **Step 4:** `go build ./... && go test -short ./...` → PASS; `go test ./internal/engine` (integration) → PASS.
- [ ] **Step 5: Commit** — `refactor: databases no longer carry a cache`

### Task 2: Valkey layer for accesses (`internal/cache`)

**Files:**
- Modify: `internal/cache/acl.go` (rename `ProjectRule` → `AccessRule`, package comment)
- Modify: `internal/cache/admin.go`, `internal/cache/lazy.go`, `internal/cache/watchdog.go` (only if it uses the dial options)
- Test: `internal/cache/admin_test.go` (+ existing integration tests renamed accordingly)

**Interfaces:**
- Consumes: `cacheaccess.ValidateName`, `cacheaccess.ErrInvalidName`, `cacheaccess.ErrUserSet`, `cacheaccess.ErrReplied`, `cacheaccess.User` (Task 4 defines them; create the minimal `internal/cacheaccess/errors.go` + `names.go` + `user.go` here first, Task 4 extends the package).
- Produces (on `*Admin`, mirrored on `*Lazy`, which implements `cacheaccess.Admin`):
  - `Users(ctx) ([]cacheaccess.User, error)` — `cacheaccess.User{Name string; On bool; Standard bool}`; skips `default` and `basalith-admin`; `Standard` = rule equals `AccessRule(name, *)` as read from `ACL GETUSER` (key patterns exactly `~<name>:*`, no channels, same commands/categories) and name passes `ValidateName`.
  - `ClientCounts(ctx) (map[string]int, error)` — one `CLIENT LIST`, counted by `user=`.
  - `CreateUser(ctx, name, password string) error` — `ACL SETUSER` + `ACL SAVE`; failure after SETUSER wraps `ErrUserSet`.
  - `ResetPassword(ctx, name, password string) error` — as today (SETUSER, SAVE, CLIENT KILL USER; partial → `ErrUserSet`).
  - `DisableUser(ctx, name string) error` — `ACL SETUSER <name> off resetpass`, `ACL SAVE`, `CLIENT KILL USER`.
  - `DeleteKeys(ctx, name string) error` — today's `deleteKeys`.
  - `RemoveUser(ctx, name string) error` — `ACL DELUSER` + `ACL SAVE`; a missing user is not an error.
  - The old `SetUser`/`DeleteUser`/`Users() map[string]bool` are removed.
- Dial options: `Dialer: net.Dialer{KeepAlive: -1}` in `dialWith` (no valkey-go background PING; defect 6 of the spec).

- [ ] **Step 1: Write the failing tests** (real Valkey, testcontainers, like the existing admin tests)
  - `TestAccessRule_PrefixesDoNotOverlap`: users `shop` and `shop-dev`; `shop` gets `NOPERM` on `GET shop-dev:x` and `SET shop-dev:y 1`; `shop-dev` gets `NOPERM` on `GET shop:x`.
  - `TestUsers_FlagsCustomRules`: after `CreateUser(shop)`, a hand-made `ACL SETUSER legacy on >pw ~* +@all` and `ACL SETUSER Bad_Name on >pw ~Bad_Name:*`: `Users` returns `shop{On:true,Standard:true}`, `legacy{On:true,Standard:false}`, `Bad_Name{On:true,Standard:false}`; neither `default` nor `basalith-admin`.
  - `TestDisableUser_CutsAndKeepsUser`: a connected client of `shop` is closed, a new AUTH fails, `Users` shows `shop{On:false}`, and the user survives a container restart (ACL SAVE).
  - `TestRemoveUser_Missing`: `RemoveUser(ctx,"nobody")` returns nil.
  - `TestClientCounts`: two clients as `shop`, one as `blog` → `{"shop":2,"blog":1}`.
  - `TestDial_NoBackgroundPing`: after dialing and idling 3 s, `INFO commandstats` shows `cmdstat_ping` calls ≤ 1 for the admin connection.
- [ ] **Step 2: Run them and see them fail** — `go test ./internal/cache -run 'AccessRule|Users_Flags|DisableUser|RemoveUser|ClientCounts|NoBackgroundPing' -v` → FAIL (undefined).
- [ ] **Step 3: Implement** the methods above in `admin.go`, the matching `Lazy` wrappers (same reply/outage handling as today's `call`), the rename, and `KeepAlive: -1`.
- [ ] **Step 4: Run** `go test ./internal/cache -v` → PASS (the whole package, existing watchdog/repair tests included).
- [ ] **Step 5: Commit** — `feat(cache): Valkey operations for accesses, no background ping`

### Task 3: Creation dates (`internal/store`)

**Files:**
- Modify: `internal/store/schema.sql` (append the table)
- Create: `internal/store/cacheaccess.go`
- Test: `internal/store/cacheaccess_test.go`

**Interfaces:**
- Produces (on `*store.Store`, implementing `cacheaccess.Dates`):
  - `RecordCacheAccess(ctx, name string) error` — `INSERT … ON CONFLICT (name) DO UPDATE SET created_at = now()`.
  - `CacheAccessDates(ctx) (map[string]time.Time, error)`
  - `ForgetCacheAccess(ctx, name string) error`
  - `PruneCacheAccesses(ctx, keep []string) error` — deletes rows whose name is not in `keep`.
- Schema: `CREATE TABLE IF NOT EXISTS cache_accesses (name text PRIMARY KEY, created_at timestamptz NOT NULL DEFAULT now());`

- [ ] **Step 1: Failing test** `TestCacheAccessDates` (same harness as `store/cache_test.go`): record `a`, `b`; dates has both; `ForgetCacheAccess(b)` → only `a`; `PruneCacheAccesses([]string{"c"})` → empty; recording `a` twice keeps one row.
- [ ] **Step 2:** `go test ./internal/store -run CacheAccess -v` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** same command → PASS; `go test ./internal/store` → PASS.
- [ ] **Step 5: Commit** — `feat(store): creation dates of cache accesses`

### Task 4: The service (`internal/cacheaccess`)

**Files:**
- Create: `internal/cacheaccess/{errors,names,user,service,lock}.go` (Task 2 created the first three minimally)
- Test: `internal/cacheaccess/service_test.go`, `internal/cacheaccess/lock_test.go`

**Interfaces:**
- Consumes: Task 2 `Admin` methods, Task 3 `Dates` methods.
- Produces:
  ```go
  type Admin interface {
      Users(ctx) ([]User, error); ClientCounts(ctx) (map[string]int, error)
      CreateUser(ctx, name, pw string) error; ResetPassword(ctx, name, pw string) error
      DisableUser(ctx, name string) error; DeleteKeys(ctx, name string) error; RemoveUser(ctx, name string) error
  }
  type Dates interface {
      RecordCacheAccess(ctx, name string) error; CacheAccessDates(ctx) (map[string]time.Time, error)
      ForgetCacheAccess(ctx, name string) error; PruneCacheAccesses(ctx, keep []string) error
  }
  type Settings struct { Host string; Port int; SelfSigned bool; CA func(ctx) []byte }
  type Service struct { /* Admin, Dates, Settings, Lock string (path), Log *slog.Logger, Now func() time.Time */ }
  func New(a Admin, d Dates, s Settings, lockPath string, log *slog.Logger) *Service
  type Access struct { Name string; Clients int; Created time.Time /* zero: unknown */; State State }
  type State string // "ok" | "deleting" | "custom"
  type Credentials struct { Name, Password, URL, KeyPrefix string; CA string; Warning string }
  func (s *Service) List(ctx) ([]Access, error)                       // sorted by name
  func (s *Service) Create(ctx, name string) (Credentials, error)
  func (s *Service) ResetPassword(ctx, name string) (Credentials, error)
  func (s *Service) Delete(ctx, name string) error
  func ValidateName(name string) error
  ```
  Errors (`errors.go`): `ErrInvalidName`, `ErrNameReserved`, `ErrExists`, `ErrNotFound`, `ErrCustom`, `ErrDeleting` (create/reset on an `off` user), `ErrUnavailable` (Valkey did not answer: 503), `ErrTimeout` (delete stopped by the time limit: 504), `ErrUserSet`, `ErrReplied`, `ErrOff` (module off, used by API/CLI when the service is nil).
- Rules (from the spec): every Valkey call bounded by 10 s; Create/Reset/Delete hold the `flock` (`syscall.Flock` `LOCK_EX`, wait at most 10 s, then `ErrUnavailable` with "another cache change is running"); Create: validate → `Users` (exists → `ErrExists`, or `ErrDeleting` if off) → `CreateUser` → `RecordCacheAccess` (failure: one `Warn` log line, success returned); Reset: refuse `custom` (`ErrCustom`) and `off` (`ErrDeleting`); Delete: missing → `ErrNotFound`; then the three steps of Global Constraints, step 2 timeout → `ErrTimeout`; `ForgetCacheAccess` failure is a log line only. List: `Users` + `ClientCounts` + `CacheAccessDates` (dates failure → zero dates, one log line per outage via the existing `engine.OutageLog` pattern, moved here as needed) + `PruneCacheAccesses(names)` best effort. Passwords: 32 chars from `crypto/rand` (reuse the engine's generator, moved or imported). Secrets scrubbed from every error text (today's `cacheCall` logic, moved here). `ErrUserSet` → credentials returned with `Warning` (texts from today's engine, adapted to "access").

- [ ] **Step 1: Failing tests** with fakes for `Admin` and `Dates`:
  - `TestValidateName`: `shop-production`, `a`, `x_1` ok; `Shop`, `1a`, `a:b`, `a*`, 49 chars → `ErrInvalidName`; `default`, `basalith-x` → `ErrNameReserved`.
  - `TestCreate_Credentials`: URL `rediss://shop:<pw>@db.example.com:6380`, prefix `shop:`, `len(pw)==32`, CA empty unless `SelfSigned`, date recorded.
  - `TestCreate_Exists` → `ErrExists`; `TestCreate_RefusesInterruptedDelete` (user `off`) → `ErrDeleting`.
  - `TestCreate_DateStoreDown`: `RecordCacheAccess` fails → credentials returned, no error, one log line.
  - `TestCreate_ConcurrentSameName`: two `Service` values on the same lock file and a fake Admin shared between them; run both Creates concurrently: one `ErrExists`, one success.
  - `TestResetPassword_RefusesCustom` → `ErrCustom`, fake Admin saw no `ResetPassword`.
  - `TestDelete_InterruptedThenResumed`: `DeleteKeys` fails with deadline once → `ErrTimeout`, user disabled, `List` shows `State:"deleting"`; second `Delete` → nil, user removed, date forgotten.
  - `TestDelete_NotFound` → `ErrNotFound`.
  - `TestList_SortedWithDatesAndCounts`: dates missing for one name → zero `Created`; prune called with the names.
  - `TestErrors_ScrubPassword`: a Valkey error carrying the password → text contains `***`, never the password.
- [ ] **Step 2:** `go test ./internal/cacheaccess -v` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** same → PASS (`-race`).
- [ ] **Step 5: Commit** — `feat(cacheaccess): cache accesses independent of the databases`

### Task 5: API (`internal/api`) and console wiring

**Files:**
- Create: `internal/api/cache_access.go`; Modify: `internal/api/{api,cache,errors,server}.go`
- Modify: `internal/console/run.go`
- Test: `internal/api/cache_access_test.go`

**Interfaces:**
- Consumes: `cacheaccess.Service` (Task 4), the existing `CacheSource` (latest sample) and `CertMode/CertPEM` deps.
- Produces (JSON, consumed by Task 7/8):
  - `GET /api/v1/cache` → `{"enabled":false}` or `{"enabled":true,"host":string,"port":int,"tls":"domain"|"selfsigned","ca"?:string,"valkey":{"usedBytes":int|null,"maxBytes":int|null,"evictedKeys":int|null,"clients":int|null,"authFailures10m":int|null,"startedAt":string|null},"accesses":[{"name":string,"clients":int,"createdAt":string|null,"state":"ok"|"deleting"|"custom"}],"accessesError"?:string}` — Valkey numbers come from the latest stored sample (as `/server` today); `accesses` from `Service.List` (Valkey unreachable → `accesses: []` and `accessesError` set, status 200).
  - `POST /api/v1/cache/accesses` `{"name"}` → 201 `{"name","url","keyPrefix","ca"?,"warning"?}` (password inside `url`).
  - `POST /api/v1/cache/accesses/{name}/password` → 200, same body.
  - `DELETE /api/v1/cache/accesses/{name}` `{"confirm":"<name>"}` → 204.
  - Errors: 400 `invalid_name`, 422 `cache_name_reserved`, 409 `cache_access_exists` | `cache_access_custom` | `cache_access_deleting` | `cache_off`, 404 `cache_access_not_found`, 400 `confirm_mismatch`, 503 `cache_unavailable`, 504 `cache_timeout`.
  - `authFailures10m` and `startedAt`: add them to the collector's stored sample only if already stored; otherwise return `null` (no new collection in this task).
  - Old routes `/api/v1/projects/{name}/cache*` and the `cache` field of project bodies are gone (Task 1); `GET /api/v1/server` keeps `cache`.
- Console wiring: `run.go` builds `cacheaccess.New(cache.NewLazy(socket, pw), store, Settings{Host: PublicHost, Port: CachePort, SelfSigned: certMode=="selfsigned", CA: certPEM}, units.CacheLockPath, log)` when the module is on, else nil.

- [ ] **Step 1: Failing tests** (`httptest`, fake service behind a small interface in the api package): each route's status and body for success and every error code above; `GET` with module off → `{"enabled":false}`; DELETE with a wrong `confirm` → 400 and no call; CSRF/session middleware applies (same harness as the existing project route tests).
- [ ] **Step 2:** `go test ./internal/api -run CacheAccess -v` → FAIL.
- [ ] **Step 3: Implement** handlers + wiring.
- [ ] **Step 4:** `go test ./internal/api ./internal/console` → PASS.
- [ ] **Step 5: Commit** — `feat(api): cache access routes`

### Task 6: CLI `basalith cache`

**Files:**
- Create: `internal/cli/cache.go`, `internal/cli/cache_test.go`; Modify: `internal/cli/root.go` (Deps), `cmd/basalith/main.go`
- Reference: commit `79a9e11` on branch `fix/cache-checklist` (`printCacheNotice`, `cacheCANotice`): bring its text and test over to the new command, adapted.

**Interfaces:**
- Consumes: `cacheaccess.Service` through `Deps.CacheAccess func(ctx) (CacheAccessService, func(), error)` (nil service + `cacheaccess.ErrOff` when the module is off). `cmd/basalith` opens the store (as `openStore` does) and a `cache.Lazy`; the date store being unreachable must not fail the command (Task 4 already tolerates it).
- Commands and exact output:
  - `cache list` → table `NAME  CLIENTS  CREATED  STATE` (`—` for unknown date; STATE blank, `deletion not finished` or `custom rules`).
  - `cache create <name>` / `cache password <name>` → stdout `REDIS_URL=…\nREDIS_KEY_PREFIX=<name>:\n`; stderr `Password shown only once: copy these lines into Vercel (Settings → Environment Variables), for the environment of this access. Every key must start with REDIS_KEY_PREFIX.` then, in self-signed mode, the REDIS_CA notice of 79a9e11; then `Warning: …` if any.
  - `cache delete <name> [--confirm <name>]` → asks `Type <name> to delete the access and all its keys:` on a terminal; prints `Access <name> deleted.`
  - Module off → exit 1, `The cache module is off. Turn it on first: sudo basalith module enable cache`.
  - Error texts for `ErrExists` (`… already exists. To change its password: sudo basalith cache password <name>`), `ErrDeleting` (`… deletion is not finished: run sudo basalith cache delete <name> again`), `ErrCustom`, `ErrNotFound`, `ErrUnavailable`, `ErrTimeout`.

- [ ] **Step 1: Failing tests** (`run(t, …)` harness of `project_test.go`, fake service): each command's stdout/stderr/exit code above, the self-signed REDIS_CA notice (IPv4 and IPv6 hosts) and its absence with a domain, `delete` without `--confirm` and no terminal → exit 1 with nothing deleted.
- [ ] **Step 2:** `go test ./internal/cli -run Cache -v` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** `go test ./internal/cli` → PASS; `go build ./cmd/basalith`.
- [ ] **Step 5: Commit** — `feat(cli): basalith cache list|create|password|delete`

### Task 7: Console — Cache page, sidebar, removals

**Files:**
- Create: `web/src/pages/cache/CachePage.tsx` (from the mockup, wired to the API), `web/src/pages/cache/CachePage.test.tsx`, `web/src/layout/cacheCount.ts` (+ test)
- Modify: `web/src/api-types.ts`, `web/src/routes.tsx`, `web/src/layout/Sidebar.tsx`, `web/src/layout/Shell.tsx` (read the count once), `web/src/connect/parts.tsx` (keep `CacheSection`; drop the per-database use), `web/src/connect/ConnectPanel.tsx`, `web/src/pages/NewDatabase.tsx`, `web/src/pages/base/Settings.tsx`, `web/src/pages/projects/BaseCard.tsx`, `web/src/pages/server/ServicesPage.tsx`, `web/src/pages/server/Domain.tsx`, `web/src/snippets.ts` (envFile without cache)
- Delete: `web/src/pages/base/CacheSettings.tsx`, `web/src/pages/server/CacheCard.tsx` (its metrics move into the Cache page) and their tests

**Interfaces:**
- Consumes: Task 5 JSON. Types in `api-types.ts`: `CacheView`, `CacheAccess`, `CacheCredentials` matching Task 5 exactly; remove `Project.cache/cacheUnknown`, `CreatedProject` cache part, `CacheConnection` stays for `CacheSection` (`{url,keyPrefix,passwordShown,ca?}`).
- Produces: route `/cache`; sidebar entry `{ label: "Cache", hint: "Cache (Valkey)", to: "/cache", icon: DatabaseZap, end: true }` first in `serverGroup.entries`; badge = number of accesses (hidden when the module is off or unknown); `publishCacheCount(n)` / `useCacheCount()` in `cacheCount.ts` (same pattern as `accountCount.ts`).
- Page behavior = mockup, plus: `state:"deleting"` rows show `<Pill tone="warn">Deletion not finished</Pill>` and only Delete; `state:"custom"` rows show `<Pill tone="mute">Custom rules</Pill>`, no `keys …:*`, only Delete; `accessesError` → `ErrorLine`-style message with Retry above the table; module off and empty states as in the mockup; secrets only in component state (never URL, storage or router state); errors of each action shown in the panel/dialog that sent it; Domain page note: `…copy the new REDIS_URL from the Cache page, and remove REDIS_CA.`

- [ ] **Step 1: Failing tests** (Vitest + Testing Library, fetch mocked as in the existing page tests):
  - renders the four accesses sorted, `keys shop-dev:*`, client dots, dates and `—` for null;
  - New access: invalid name, reserved name and existing name errors appear while typing; submit posts `{name}` and opens the credentials sheet with the URL from the response; clicking the veil does not close it; "I've copied it" closes it and the list is read again;
  - New password: confirm dialog → POST → credentials sheet with "disconnected" text;
  - Delete: button disabled until the exact name is typed; sends `{confirm}`; a 504 keeps the dialog with its message;
  - deleting/custom rows: only Delete in their menu, pill shown;
  - module off: command `sudo basalith module enable cache`, no New access button;
  - sidebar: `Cache 4` badge after the shell read; no badge when off;
  - NewDatabase has no "Add a Valkey cache"; database Settings has no Cache block; Services has no Valkey card.
- [ ] **Step 2:** `npx vitest run src/pages/cache src/layout` → FAIL.
- [ ] **Step 3: Implement** (start from the mockup file; keep its markup and classes).
- [ ] **Step 4:** from `web/`: `npm run lint && npx vitest run && npx tsc -b && npm run build` → PASS.
- [ ] **Step 5: Commit** — `feat(console): Cache page with independent accesses`

### Task 8: Demo (`web/src/demo`)

**Files:**
- Modify: `web/src/demo/server.ts` (or the file holding today's cache routes), `web/src/demo/projects.ts`, `web/src/demo/state.ts`, their tests

**Interfaces:**
- Consumes: Task 5 JSON shapes.
- Produces: the four routes of Task 5 in the demo, seeded with the mockup's accesses (`blog-production` 1 client Nov 28, `shop-dev` 0, `shop-preview` 1, `shop-production` 2, Dec 2), host `db.example.com`, `tls:"domain"`; `DELETE` idempotent per Task 5 (404 when absent); per-database cache routes and fields removed.

- [ ] **Step 1: Failing tests** in the demo test files: GET shape, create then list contains it, duplicate → 409 `cache_access_exists`, reserved → 422, password → new URL, delete → 204 then 404.
- [ ] **Step 2:** `npx vitest run src/demo` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** `npx vitest run && npm run build:demo` → PASS.
- [ ] **Step 5: Commit** — `feat(demo): cache accesses`

### Task 9: VPS defects 3, 4, 5

**Files:**
- Modify: `internal/install/install.go` (`offCacheCheck`), `internal/cli/cert.go` (lines printing `✓ PgBouncer reloaded it.`), `internal/install/module.go` (`removeCache`), and their tests

**Interfaces:** none new.

- [ ] **Step 1: Failing tests:**
  - `TestOffCacheCheck_FromFlag`: settings off only because of `--without cache` (saved `basalith.conf` still `on`) → Fix text is `Run the command again without --without cache. To remove the cache, run sudo basalith module disable cache, which asks for confirmation.` (the old "Put … back" text stays for a hand-edited file).
  - `TestCertRenew_SaysValkey`: cache module on → output has `✓ PgBouncer and Valkey reloaded it.`; off → unchanged `✓ PgBouncer reloaded it.` (both renew and the provided-certificate path).
  - `TestRemoveCache_CleansLeftovers`: fake files: after `removeCache`, `cachesetup.ConfPath`, the socket path under `cachesetup.SocketDir` and the `BASALITH_VALKEY_ADMIN_PASSWORD` line of `basalith.conf` are gone.
- [ ] **Step 2:** `go test ./internal/install ./internal/cli -run 'OffCacheCheck_FromFlag|CertRenew_SaysValkey|RemoveCache_CleansLeftovers' -v` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** `go test ./internal/install ./internal/cli` → PASS.
- [ ] **Step 5: Commit** — `fix(install): clearer cache refusal, Valkey in cert renew, full cleanup on disable`

### Task 10: Documentation

**Files:**
- Modify: `site/src/content/docs/docs/guides/valkey-cache.md`, the troubleshooting page(s) with cache entries, `README.md`, `CHANGELOG.md` (the "Valkey cache" entry under `[Unreleased]`), `docs/verify-modules.md` (Cache module checklist), `site/.../guides/alerts.md` if it names per-database caches

- [ ] **Step 1:** Rewrite for accesses: the Cache page, `sudo basalith cache …`, one access per app environment, interrupted delete, custom users, no link with databases. Checklist: replace items 6, 15–19 with access items (create, list with clients, new password, delete, interrupted delete resumed, custom user, concurrent create); item 21 becomes "fill the cache **and keep writing** for 30 minutes"; remove the per-database items.
- [ ] **Step 2:** `grep -rn "project cache\|--cache\|cache of a database\|database's cache" site/src README.md CHANGELOG.md docs/verify-modules.md` → no output.
- [ ] **Step 3:** from `site/`: `npm run build` → PASS.
- [ ] **Step 4: Commit** — `docs: cache accesses`
