# Console demo Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `basalith.dev/demo/` serves the real console, signed in, on a fictional server whose API runs in the browser, with real SQL through PGlite.

**Architecture:** a second Vite entry (`web/demo.html`, `web/src/demo/`) installs a `fetch` interceptor for `/api/v1/...` before importing the normal app with `BrowserRouter basename="/demo"`. A small router dispatches each request to typed handlers (one module per domain) that keep state in memory. Explorer endpoints run against one PGlite database per project. The site build runs the demo build into `site/public/demo/`.

**Tech Stack:** React 19, Vite 7, TypeScript 5.9, Vitest 3 (web/); `@electric-sql/pglite` 0.6.1 (already installed, exact); Astro site on Vercel.

**Spec:** docs/superpowers/specs/2026-12-05-demo-console-design.md

## Global Constraints

- The production console build (`web/vite.config.ts` -> `internal/console/dist`) must not change and must not contain PGlite or anything under `src/demo/`.
- Every response body is typed with the types of `web/src/api-types.ts` (or the type the calling page declares); `tsc -b` must pass with `src/demo/` included.
- Response shapes, status codes, error codes and English messages come from the Go handlers in `internal/api/*.go` (and `internal/explorer/*.go` for the explorer). Error body: `{"error": {"code": "...", "message": "..."}}`, as `internal/api/errors.go` writes it.
- Fictional data in English only (`go test ./internal/frenchguard/` and `web/src/frenchGuard.test.ts` must pass). No emoji or Unicode pictograms anywhere.
- No network request leaves the browser for `/api/`. Everything resets on reload. Data is deterministic (seeded), except times, which are relative to `Date.now()`.
- Fictional server: domain `db.example.com`, IP `203.0.113.10`, Basalith `v0.4.2` with `v0.4.3` available, Postgres 18, projects `shop`, `blog`, `analytics` (plus the system database if the Go lists it).
- Files: all demo code under `web/src/demo/`; tests next to the code (`*.test.ts`), run by the existing `npm test` (vitest, jsdom).
- Commit messages end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Never commit `docs/design/maquettes/config-compte-v1.html` or `.DS_Store`.

## Review Focus

- A page that polls (`useVisiblePoll`) must get a fresh, consistent answer each time: no growing memory, no error loop.
- Deep links: opening `/demo/projects/shop/tables/public/orders` directly works (Vercel rewrite + basename).
- An action that the real server refuses (duplicate name, invalid name, wrong confirmation) is refused with the same code and message.
- SQL errors from PGlite come back in the shape the editor expects (position, SQLSTATE, message), not as a crash.
- First paint of the demo does not wait for PGlite: only explorer routes await it.

---

### Task 1: Demo entry, request router, session, build and site wiring

**Files:**
- Create: `web/demo.html`, `web/vite.demo.config.ts`, `web/src/demo/main.tsx`, `web/src/demo/router.ts`, `web/src/demo/router.test.ts`, `web/src/demo/session.ts`, `web/src/demo/Banner.tsx`, `web/src/demo/build.test.ts`
- Modify: `web/package.json` (script `build:demo`), `web/tsconfig*.json` if needed so `src/demo` and `vite.demo.config.ts` type-check, `site/package.json` (`build` runs the demo build first), `site/vercel.json` (rewrite), `.gitignore` (`site/public/demo/`), `site/src/components/Nav.astro` and `site/src/components/Hero.astro` (link "Demo" / "Try the demo" to `/demo/`), `site/src/config.ts` (`DEMO_URL = "/demo/"`)

**Interfaces:**
- Produces `web/src/demo/router.ts`:
  - `type Handler = (req: DemoRequest) => Promise<DemoResponse> | DemoResponse`
  - `type DemoRequest = { method: string; path: string; params: Record<string,string>; query: URLSearchParams; body: unknown }`
  - `type DemoResponse = { status: number; body?: unknown; headers?: Record<string,string> }`
  - `route(method: string, pattern: string, h: Handler): void` with `{name}`-style params, same syntax as Go's ServeMux patterns used in `internal/api`.
  - `ok(body)`, `noContent()`, `fail(status, code, message, headers?)` helpers.
  - `dispatch(method, url, body): Promise<Response>`; unknown route -> 404 `{"error":{"code":"not_found","message":"Not found."}}` (check the Go text in internal/api/errors.go).
  - `installFetch(): void` wraps `window.fetch`: paths starting with `/api/` go to `dispatch` after a small random delay (40-160 ms) so loading states show; everything else goes to the real fetch.
- `web/src/demo/session.ts`: `GET /api/v1/session` returns a signed-in session (admin email `admin@example.com`, a csrf token), `POST` (login) succeeds, `DELETE` (logout) answers 204 and the demo reloads to `/demo/` signed in again. Read `web/src/session.tsx` and `internal/api/session.go` for shapes.
- Domain modules register themselves by import side effect from `web/src/demo/main.tsx` (`import "./session"`, later `import "./server"`, ...).

- [ ] **Step 1:** Write `router.test.ts`: pattern params (`/api/v1/projects/{name}/db/tables/{schema}/{table}/rows`), query parsing, JSON body, unknown route 404 body, `fail()` body shape, `installFetch` passes non-API URLs to the original fetch.
- [ ] **Step 2:** Run `npx vitest run src/demo` - fails.
- [ ] **Step 3:** Implement router, session, `main.tsx` (call `installFetch()` before rendering; render `<BrowserRouter basename="/demo"><SessionProvider><Banner/><AppRoutes/></SessionProvider></BrowserRouter>` with the same CSS/font imports as `src/main.tsx`), `Banner.tsx` (one line above the console: "Demo: fictional data, reset when you reload." and a link "Install Basalith" to `/docs/getting-started/quickstart/`; uses the console's tokens; check that the console layout, which may be full-height, still fits: adjust with a CSS variable rather than editing console components).
- [ ] **Step 4:** `vite.demo.config.ts`: `base: "/demo/"`, input `demo.html`, `outDir: "../site/public/demo"`, `emptyOutDir: true`, no `keepGitkeep`; `optimizeDeps.exclude: ["@electric-sql/pglite"]`. `npm run build:demo` = `tsc -b && vite build -c vite.demo.config.ts`.
- [ ] **Step 5:** `build.test.ts` (or a script run by the test): after `vite build` of the production config into a temp dir, no output file contains `pglite` or `installFetch`. If building inside vitest is too slow, make it a node script `web/scripts/check-prod-bundle.mjs` and run it from CI's web job (`.github/workflows/ci.yml`) after the existing build.
- [ ] **Step 6:** Site: `site/package.json` `"build": "npm --prefix ../web ci && npm --prefix ../web run build:demo && astro build"`; keep a `build:site` script with only `astro build` for local use; `vercel.json` add `{"source": "/demo/:path*", "destination": "/demo/index.html"}` under `rewrites` (keep `/demo/assets/*` served as files: put the rewrite so files that exist win - Vercel serves the filesystem first). Nav link "Demo" before "Docs"; Hero secondary link "Try the demo". Site tests (`site/src/**/*.test.ts`) updated if they pin the nav.
- [ ] **Step 7:** Run `cd web && npm test && npm run build && npm run build:demo`, `cd site && npm run check && npm test && npm run build`. Open the built demo with `npx astro preview` from site/ and Playwright: `/demo/` shows the console shell signed in (other pages may show API errors at this stage).
- [ ] **Step 8:** Commit.

### Task 2: Server-level API

**Files:** Create `web/src/demo/data/clock.ts` (deterministic series), `web/src/demo/server.ts` (+ `server.test.ts`), `web/src/demo/state.ts` (shared in-memory state: server info, projects list, modules, alerts, domain, updates, pool settings).

Endpoints (Go handler file in brackets; reproduce shapes, codes, messages):
- `GET /api/v1/server` [server.go], `GET /api/v1/server/inventory`, `GET /api/v1/server/inventory/logs/{id}` [inventory.go], `GET /api/v1/server/updates` [updates.go], `GET /api/v1/server/alerts`, `POST /api/v1/server/alerts/requests` [alerts.go, spool.go: requests are asynchronous on the real server; the demo moves them from pending to done after ~2 s], `GET /api/v1/server/domain`, `POST /api/v1/server/domain/check`, `POST /api/v1/server/domain` [domain.go: the demo server has a domain; also make the "no domain" state reachable? No: keep db.example.com], `GET /api/v1/server/certificate.pem` [certificate.go: a fixed PEM text], `GET/POST /api/v1/pool/settings` [poolsettings.go: POST goes through applying -> applied in ~3 s, with the held/downtime result], `GET /api/v1/status` (?range=1h|24h|7d...), `GET /api/v1/status/period`, `GET /api/v1/status/projects`, `GET /api/v1/status/errors`, `GET /api/v1/status/slow-queries` [status.go, health.go].

- [ ] Tests first for: series determinism and length per range; alert request lifecycle; pool settings validation refusals (reuse the Go limits: see internal/poolsettings); status shapes type-check.
- [ ] Implement; every page under `/server/*` and `/` renders with Playwright without an error banner (check console errors too).
- [ ] Commit.

### Task 3: Project-level API (no SQL)

**Files:** Create `web/src/demo/projects.ts`, `web/src/demo/accounts.ts`, `web/src/demo/backups.ts` (+ tests).

Endpoints: `GET/POST /api/v1/projects`, `GET/DELETE /api/v1/projects/{name}`, `POST /api/v1/projects/{name}/reset-password`, `GET /api/v1/projects/{name}/connection`, `GET /api/v1/projects/{name}/backups`, `GET /api/v1/projects/{name}/pool`, `GET /api/v1/status/bases/{name}`, `GET /api/v1/status/bases/{name}/now`, accounts routes from internal/api/accounts.go (`GET/POST .../accounts`, `POST .../accounts/restrict`, `PUT/DELETE .../accounts/{account}`, `POST .../accounts/{account}/reset-password`). Names validated with the Go rules (engine name rules: see internal/engine), duplicate -> same code/message; delete requires `confirm`; passwords random, shown once; connection URLs with `db.example.com:6432`.

Creating a project must also create its PGlite database lazily (Task 4 provides `ensureDatabase(name)`; until then, keep a hook `onProjectCreated`/`onProjectDeleted` in state.ts that Task 4 subscribes to).

- [ ] Tests first: create/duplicate/invalid/delete with wrong confirm; accounts create/restrict/delete; connection URL shape.
- [ ] Implement; every `/projects/:name/*` page that does not need SQL renders without error.
- [ ] Commit.

### Task 4: PGlite engine, seed data, explorer reads

**Files:** Create `web/src/demo/pg.ts` (lazy `import("@electric-sql/pglite")`, one PGlite instance per project, `ensureDatabase(name)`, `dropDatabase(name)`), `web/src/demo/seed/*.sql` or `.ts` (shop: customers, products, orders, order_items with FKs, an enum type, a view, a function, a trigger, indexes, ~2000 orders generated with generate_series and setseed for determinism; blog: authors, posts, comments; analytics: events with a jsonb column, 20000 rows), `web/src/demo/explorer.ts` (+ tests).

Endpoints, ported from internal/explorer (catalog.go, structure.go, rows.go read path) and internal/api/explorer.go: `GET .../db/schemas`, `.../db/tables?schema=`, `.../db/catalog`, `.../db/relations`, `.../db/indexes`, `.../db/functions`, `.../db/triggers`, `.../db/types`, `.../db/extensions`, `GET .../db/tables/{schema}/{table}/structure`, `POST .../db/tables/{schema}/{table}/rows/query`. Reuse the Go SQL text where it runs on PGlite (catalog queries); keep the same limits (page sizes, truncation of long values, counts) and the same response fields.

- [ ] Tests first (vitest can run PGlite in Node): schemas/tables of the shop seed; structure of `orders` (columns, PK, FKs, indexes); rows query with sort, filter and pagination; truncation flag on a long text value.
- [ ] Implement; Tables, Structure pages render with Playwright; measure demo first load: PGlite not requested on `/demo/` or `/demo/server`.
- [ ] Commit.

### Task 5: Explorer writes and the SQL editor

**Files:** Modify `web/src/demo/explorer.ts` (+ tests).

Endpoints: `POST/PATCH/DELETE .../db/tables/{schema}/{table}/rows` (mutate.go), `POST .../db/query` (sql.go: statements, results per statement, row limits, notices, durations, error with SQLSTATE and position, read-only vs write handling as the Go does).

- [ ] Tests first: insert/update/delete a row by primary key; a table without PK refused as in Go; query with two statements; syntax error shape with position; a long result truncated at the Go limit.
- [ ] Implement; SQL editor runs `select * from orders limit 10` and an error query in Playwright.
- [ ] Commit.

### Task 6: Whole-demo pass

- [ ] Playwright script `web/scripts/demo-tour.mjs` (not part of npm test): visits every route of `routes.tsx` under `/demo/` (projects shop/blog/analytics), records console errors, failed requests, horizontal scroll, and counts requests per URL over 15 s on `/demo/` and on `/demo/projects/shop` (must stay bounded: no growth beyond the console's polling of in-page fetches, and zero network requests to /api/).
- [ ] Fix what it finds; screenshots of each page reviewed.
- [ ] Commit.
