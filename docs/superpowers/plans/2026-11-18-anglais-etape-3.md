# Basalith in English, step 3: console texts, routes and browser keys (implementation plan)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every text of the React console (`web/src`) is in English, with `en-US` formats, English routes, query parameters, anchors and browser storage keys, and `<html lang="en">`, without losing a user's saved SQL work or preferences.

**Architecture:** First, screenshots of the main screens in French (the "before" set). Then the shared pieces that every page uses: one `en-US` formatting module, the English routes, and the browser key move. Then texts are translated area by area, each task updating its tests to assert the new English sentences. Last, a sweep, the "after" screenshots compared at 1440 and 390 px, and the CHANGELOG.

**Tech Stack:** React 19, React Router, Vite, Tailwind v4, Vitest + Testing Library, TypeScript. Screenshots with Playwright run through `npx` (not added to `package.json`).

**Spec:** `docs/superpowers/specs/2026-11-17-anglais-design.md` (sections « Ton et forme de l'anglais », « Console », « Étape 3 »).

## Global Constraints

- Tone: American English, direct, second person ("you"; French "tu" becomes "you"), short sentences, plain verbs. Sentence case for titles, buttons and labels ("Apply changes", not "Apply Changes").
- A translation keeps the exact meaning and the same caution. The console always says what really happened, and never claims more than the French did.
- Console rules unchanged: no em dash in prose, no emoji or Unicode pictogram, no spaced capitals, no `style=` in JSX, no colored side stroke for a state. The existing guards in `web/src/ui/source.test.ts` stay green. The `—` glyph used alone as an empty-value placeholder stays as it is (it is not prose).
- Formats: `en-US`, through `web/src/format.ts` only (Task 2). Numbers: `1,000` and `1.4`. Percent: `5%`, no space. Sizes: `B, KB, MB, GB, TB`, the same rule as Go `formatSize` (`internal/cli/project.go`). Times: 24 h (`03:12`, `00:30`), never AM/PM. Dates: `Nov 11, 2026` / `Nov 11, 03:12`.
- English plural: `n === 1 ? singular : plural` (so `0 databases`, `1 database`, `2 databases`). French used `n > 1`. Every count sentence uses the English rule.
- Glossary, the same one as the Go step: base → database; compte → account; sauvegarde → backup; restauration → restore; mise à jour → update; pare-feu → firewall; réglage → setting; demande → request; inventaire → inventory; certificat → certificate; alerte → alert; journal → log; programmation → schedule; pool de connexions → connection pool; hébergeur → hosting provider; requête (SQL) → query; requête (HTTP / console request to the server) → request. The server's English texts are the reference for any shared term: before choosing a word, grep `internal/` for how the server says it. A term not listed here gets the plain word, and is added to this list in the same commit.
- Server-produced text (API messages, inventory labels, reasons, warnings) is already English and shown as it is. Code that reads server text is pinned: inventory labels (`internal/inventory/console_labels_test.go`), status cause codes, and the slow reason cut at its first `": "` (`web/src/pages/projects/sentence.ts`). None of these changes.
- Web test fixtures that copy server messages use the server's current English text (grep `internal/` for the exact string), never an invented one.
- Commits in English, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. `git add` file by file; never commit `docs/design/maquettes/config-compte-v1.html` or `.DS_Store`.
- No private server details in any file; examples use `vps-prod.exemple.fr`.
- Checks after each task: `cd web && npm run lint && npx vitest run && npx tsc -b && npm run build`, plus `go test ./internal/console/...` when routes change. A test that asserted a French sentence or accessible name now asserts its English translation, exactly as strict. A `not` / `queryBy… toBeNull` assertion must target text that the English code can really produce.
- Out of scope: Go code (step 2, done); docs, README and the removal of compatibility code (step 4).

## Review Focus

- Counts of 0 and 1 in every count sentence: "0 databases", "1 account", never "1 accounts" or "0 database" (tests in Tasks 5 to 9, one per count helper).
- A server reason inserted into a console sentence: the console lowercases its first letter (`tail()` in `sentence.ts`, and the same pattern elsewhere). A reason that starts with a proper noun or acronym ("PgBouncer…", "TLS…", "Postgres…") must keep its capital (test in Task 6).
- A browser that holds both the old and the new storage key, or only the old one, or blocked storage (private window): new key wins, old one removed, no crash, a second run changes nothing (tests in Task 4).
- A saved link with an old French URL or `?suite=`: the "Page not found" page, in English, with a way back to the home page; no crash and no redirect loop (test in Task 3).
- A long English label at 390 px (sidebar, buttons, table headers, dialog titles): no text cut or overflowing (Task 10 screenshots).

---

### Task 1: "before" screenshots

**Files:**
- Create (not committed, under the git-ignored `.superpowers/`): `.superpowers/screens/shoot.mjs`, `.superpowers/screens/before/*.png`

**Interfaces:**
- Produces: `node .superpowers/screens/shoot.mjs <out-dir> <route-list-file>` that logs in to a local console and saves one PNG per route and width (1440×900 and 390×844), named `<route-slug>-<width>.png`. Also the route list `.superpowers/screens/routes-fr.txt`. Task 10 reruns the script with `routes-en.txt`.

- [ ] **Step 1:** Start the dev stack (`make dev-stack`, then the exports it prints), create an administrator (`go run ./cmd/basalith admin create`), create one database with a few tables, then run the console (`go run ./cmd/basalith console`) on the built web assets (`cd web && npm run build` first).
- [ ] **Step 2:** Write `shoot.mjs` with Playwright through `npx -y playwright@1.49.1` (install Chromium with `npx -y playwright@1.49.1 install chromium`). It logs in, then for each route waits until the network is idle (if it never becomes idle, record that route as an anomaly in the report and count requests by URL over 10 s, do not switch to a weaker wait), and shoots at both widths.
- [ ] **Step 3:** The route list covers: login, home (list and cards view), new database, server overview, modules, services, updates, alerts, configuration, database overview, tables (list and one table), SQL editor, structure schema, indexes, functions, triggers, types, extensions, pool, backups, health, accounts, settings, the not-found page.
- [ ] **Step 4:** Run it; check every PNG opens and shows the page (not the login page). Note in the report any page that shows an empty state because the local machine lacks server files (server pages); that is expected.
- [ ] **Step 5:** No commit (nothing in the repository changes). Write the list of produced files in the report.

### Task 2: `en-US` formatting module

**Files:**
- Modify: `web/src/format.ts`, `web/src/format.test.ts`; every call site of `toLocaleString("fr-FR")` / `toLocaleDateString("fr-FR")` (`charts/Axes.tsx`, `updates.ts`, `pages/Project.tsx`, `pages/health/ErrorList.tsx`, `QueryList.tsx`, `Tiles.tsx`, `pages/explorer/complete.ts`, `HistoryList.tsx`, `Indexes.tsx`, `TableList.tsx`, `pages/status/Status.tsx`, `pages/structure/IndexesPage.tsx`, `SchemaPlan.tsx`, `findings.ts`, `pages/pool/num.ts`, `SettingsOutcome.tsx`, `pages/base/Health.tsx`) and their tests.

**Interfaces:**
- Produces, in `web/src/format.ts`: `LOCALE = "en-US"`; `formatInt(n: number): string` ("1,234"); `formatNumber(n: number): string` (one decimal at most, point: "1.5"); `formatPercent(n)` ("5%", "—" for null); `formatRatio(ratio)` ("5%"); `formatSize(bytes)` (same algorithm, units `B KB MB GB TB`, decimal point: "1.5 MB"); `formatAgo(iso, now)` ("just now", "5 min ago", "3 h ago", "2 d ago"); `formatBackupDate(iso)` ("Nov 11, 03:12"); `formatDay(iso)` ("Nov 11"); `formatDateTime(at: number)` (short date and time with seconds, 24 h); the existing duration helper with decimal point ("0.03 ms", "1.2 s", "1.7 min"). Every later task formats numbers and dates only through these.

- [ ] **Step 1:** Update `format.test.ts` first: each helper's exact English output, including `formatSize(0) === "0 B"`, `formatSize(1536) === "1.5 KB"`, `formatSize(10 * 1024 ** 2) === "10 MB"`, `formatPercent(5) === "5%"`, `formatInt(1234567) === "1,234,567"`, `formatBackupDate` at 00:30 gives `"…, 00:30"` (24 h, `hourCycle: "h23"`). Run: `npx vitest run src/format.test.ts`. Expected: FAIL.
- [ ] **Step 2:** Implement in `format.ts`; then replace every `fr-FR` call site with the helper of the same meaning (no other text change in those files). `grep -rn '"fr-FR"\|fr-FR' web/src` returns nothing.
- [ ] **Step 3:** Update the tests of the touched call sites to the new number and date forms. Full checks. Commit (`feat(web): en-US formats in one module`).

### Task 3: English routes, query parameters, anchors and section ids

**Files:**
- Modify: `web/src/main.tsx` (route table), every `to=`, `navigate(`, `<Navigate`, `href` and path constant in `web/src`, `web/src/session.tsx`, `layout/Shell.tsx`, `pages/Login.tsx` (`?suite=` → `?next=`, `safeSuite` → `safeNext`, same validation), `pages/base/Health.tsx` (`?periode=` → `?period=`), and the `id=` / `#hash` values listed below; their tests; `internal/console/console_test.go` (paths `/projets/pilote…` → `/projects/pilote…`).
- Modify: the spec's « Console » table, adding the routes below that it does not list.

**Interfaces:**
- Produces the route table, used by every later task:
  - `/login`, `/`, `/new-database`
  - `/server`, `/server/modules`, `/server/services`, `/server/updates`, `/server/alerts`, `/server/configuration`
  - `/projects/:name`, `/projects/:name/connect`, `/projects/:name/tables`, `/projects/:name/tables/:schema/:table`, `/projects/:name/sql`
  - `/projects/:name/structure/schema`, `…/structure/indexes`, `…/structure/functions`, `…/structure/triggers`, `…/structure/types`, `…/structure/extensions`
  - `/projects/:name/pool`, `/projects/:name/backups`, `/projects/:name/health`, `/projects/:name/accounts`, `/projects/:name/settings`
  - Removed: `/etat`, `/projets/:name/activite`, `/erreurs`, `/requetes-lentes` redirects (and `ToHealth` if nothing else uses it).
- Anchors and ids: `#erreurs` → `#errors`, `#requetes` → `#queries`, `#mot-de-passe` → `#password`, `srv-maj` → `srv-updates`; ids `erreurs` → `errors`, `erreurs-courbe` → `errors-chart`, `requetes` → `queries`, `requetes-s` → `queries-s`, `connexions` → `connections`, `maintenant` → `now`, `temps` → `time`, `alr-canaux` → `alr-channels`. Each id keeps every reference (`aria-labelledby`, `href`, `getElementById`, tests) in step with it.

- [ ] **Step 1:** Write the failing tests: a router test that renders each English path and finds its page heading; `/projets/x` and `/connexion` render the not-found page with a link to `/`; login with `?next=/projects/x` lands on `/projects/x`, and `?next=https://evil.example` lands on `/` (the existing `safeSuite` cases, renamed). Run: `npx vitest run`. Expected: FAIL.
- [ ] **Step 2:** Implement. `grep -rnE '/(connexion|nouvelle-base|serveur|projets|sauvegardes|sante|comptes|reglages|fonctions|declencheurs|mises-a-jour|alertes|activite|erreurs|requetes)|suite=|periode=|mot-de-passe' web/src` returns nothing.
- [ ] **Step 3:** Update `internal/console/console_test.go` paths; `go test ./internal/console/...` passes. Full checks. Commit (`feat(web): English routes, query parameters and anchors`).

### Task 4: browser storage keys, notice kinds and `lang="en"`

**Files:**
- Create: `web/src/storageMove.ts`, `web/src/storageMove.test.ts`
- Modify: `web/src/main.tsx` (call `moveStorageKeys` once before the first render), `layout/notices.ts`, `layout/Sidebar.tsx`, `pages/Projects.tsx`, `pages/NewDatabase.tsx`, `pages/explorer/workspace.ts`, `pages/explorer/history.ts`, their tests; `web/index.html` (`lang="en"`).

**Interfaces:**
- Produces: `moveStorageKeys(storage: Storage | null): void` in `storageMove.ts`, with a comment `// Removed in step 4.` Moves, when the new key is missing: `basalith.maj.info.<v>` → `basalith.updates.info.<v>` (every key with that prefix); `basalith.maj.securite.masquee` → `basalith.updates.security.hidden`; `basalith.nouvelle-base.orm` → `basalith.new-database.orm`; `basalith.accueil.vue` → `basalith.home.view` with value `liste` → `list`, `cartes` → `cards`; `basalith.sql.partage` → `basalith.sql.share`; `basalith.sidebar` value `replie` → `collapsed`, `deplie` → `expanded` (same key). The old key is always removed. `basalith.deconnexion` → `basalith.logout` needs no move (it carries only a timestamp signal). The keys `basalith.sql.onglets.*` and `basalith.sql.gardees.*` named in the spec do not exist in the code (tabs use `basalith:explorer-tabs:<project>`, already English): nothing to move; say so in the spec table.
- `NoticeKind` values: `securite` → `security`, `redemarrage` → `restart`, `sauvegardes` → `backups`, `installee` → `installed` (`ubuntu` stays), with the notice keys built from them (`installed-<version>`).

- [ ] **Step 1:** Write `storageMove.test.ts`: old key only → moved, value mapped, old removed; old and new both present → new kept as it is, old removed; nothing French → no write at all (spy on `setItem`); second run → no change; `moveStorageKeys(null)` and a storage whose `getItem` throws → no exception. Run. Expected: FAIL.
- [ ] **Step 2:** Implement `moveStorageKeys` with `storage.key(i)` iteration over a copied key list (so removals don't skip entries); wrap every access in try/catch. Call it in `main.tsx` with the result of a guarded `localStorage` read.
- [ ] **Step 3:** Rename the key constants and values in the listed files, and `NoticeKind`; update their tests. Set `lang="en"` in `index.html`.
- [ ] **Step 4:** Full checks. Commit (`feat(web): English browser keys, moved once from the French ones`).

### Task 5: shared texts: ui, layout, charts, connect, top-level modules

**Files:** `web/src/ui/**` (including the guard test names and messages in `source.test.ts`), `web/src/layout/**`, `web/src/charts/**`, `web/src/connect/**`, `web/src/testkit/**`, and the top-level `web/src/*.ts(x)` (`api.ts` fallback error texts, `session.tsx`, `snippets.ts`, `updates.ts`, `useActivity.ts`, `useCopy.ts`, `useVisiblePoll.ts`, `regions.ts`, `main.tsx`), with their tests.

**Interfaces:** Consumes Task 2 formats, Task 3 routes, Task 4 keys.

- [ ] **Step 1:** Translate every string literal, JSX text, `aria-label`, `title`, `alt`, placeholder and comment in these files (glossary). Sidebar labels, page titles in the shell, notices, dialogs, toasts, copy buttons, connection snippets' comments.
- [ ] **Step 2:** Update tests to the exact English text and accessible names. Add a count test for each count helper here (0, 1, 2).
- [ ] **Step 3:** Accent grep over these files returns only allowed fixtures (multibyte identifiers); also grep the unaccented words `les des une pour avec dans pas sans mais aucun toujours jamais encore depuis base compte serveur`. Full checks. Commit per directory.

### Task 6: top-level pages, projects, status and health

**Files:** `web/src/pages/*.tsx` / `*.ts` at the top of `pages/` (Projects, Project, Login, NewDatabase, Placeholder and others), `web/src/pages/projects/**`, `web/src/pages/status/**`, `web/src/pages/health/**`, their tests.

- [ ] **Step 1:** Translate (glossary). The home sentence (`sentence.ts`): English sentence shapes for every cause (`VERBS`), the server lead (`LEADS`, `SERVER`), the calm sentence ("All good: 3 databases, none needs attention."), with English plurals.
- [ ] **Step 2:** `tail(text)` in `sentence.ts` (the only place that lowercases a server reason) keeps the first letter when the reason starts with a name the server uses: `Postgres`, `PgBouncer`, `TLS`, `Docker`, `UFW`, `Basalith`, or any word whose second letter is uppercase. Otherwise it lowercases the first letter, as today. Test `tail keeps a leading proper noun`: `homeSentence` with `statusReason: "PgBouncer is not responding"` contains `"PgBouncer is not responding."`; and `"Slow for 2 h: 310 ms instead of 4 ms."` gives `"slow for 2 h: 310 ms instead of 4 ms."`.
- [ ] **Step 3:** Add the step 2 carried case: `homeSentence` for `statusCause: "backup-unreadable"` gives its exact English sentence (no `VERBS` entry: the generic verb, and the server reason "Backups unreadable.").
- [ ] **Step 4:** Update tests; accent and word grep; full checks. Commit.

### Task 7: database pages and pool

**Files:** `web/src/pages/base/**`, `web/src/pages/pool/**`, their tests (including `settingsBudget.ts`, which builds French refusal messages client-side: translate them, and make each match the server's wording for the same refusal when the server has one, grep `internal/poolsettings`).

- [ ] **Step 1:** Translate (glossary). Destructive confirmations (delete a database, regenerate a password, restart the pooler) keep their full caution and the exact word the user must type, if any.
- [ ] **Step 2:** Update tests; count tests; accent and word grep; full checks. Commit.

### Task 8: server pages and structure

**Files:** `web/src/pages/server/**`, `web/src/pages/structure/**`, their tests.

- [ ] **Step 1:** Translate (glossary). `ConfigPage.tsx` keeps its English server label lookups unchanged ("Public address", "End date"); its own labels around them are translated.
- [ ] **Step 2:** Update tests; accent and word grep; full checks. Commit.

### Task 9: SQL explorer

**Files:** `web/src/pages/explorer/**`, their tests.

- [ ] **Step 1:** Translate (glossary: requête SQL → query). Autocomplete info texts ("~1,200 rows estimated"), history list, data grid, mutation confirmations, errors shown around server messages.
- [ ] **Step 2:** Update tests; count tests; accent and word grep; full checks. Commit.

### Task 10: sweep, "after" screenshots, CHANGELOG

**Files:** any `web/src` file the sweep hits; `CHANGELOG.md`; the spec's « Console » table if a name changed.

- [ ] **Step 1:** Sweep: `git ls-files 'web/src/*' 'web/index.html' | xargs grep -nE '[éèêàùçîôûëïÉÈÀ]'` and `… | xargs grep -nwiE 'les|des|une|pour|avec|dans|pas|sans|mais|aucun|aucune|toujours|jamais|encore|depuis|est|sur|tu|ton|ta|tes'`. Paste the literal commands and full output in the report; every remaining hit is an allowed fixture (multibyte identifiers such as "é", "Mon Schéma", or a fixture proving that the French storage keys move), with its reason.
- [ ] **Step 2:** Scan every negative assertion in `web/src` tests (`not.toBeInTheDocument`, `queryBy… toBeNull`, `not.toContain`, `not.toMatch`) for a French target the English code can no longer produce; retarget each and prove it can fail by a temporary mutation.
- [ ] **Step 3:** Run `shoot.mjs` with `routes-en.txt` (same pages, English paths) into `.superpowers/screens/after/`. Compare each pair (before / after, both widths) by viewing the images: no text cut, wrapped badly or overflowing its box, no button whose label no longer fits. Fix each problem found (layout classes only, no `style=`), reshoot, and list each fix in the report with its before/after file names.
- [ ] **Step 4:** CHANGELOG entry for step 3: the console is in English; addresses changed (old French links show "Page not found"; list the main ones); preferences and SQL work are kept (moved once from the old browser keys); `lang="en"`; dates and numbers in `en-US`, times in 24 h.
- [ ] **Step 5:** Full checks plus `go test ./internal/console/...`. Commit.

## Deployment and checks on the VPS (after merge, with the porteur's go)

- `sudo basalith upgrade --file <binary> --yes`; Postgres `StartedAt` unchanged; PgBouncer is recreated on its new image as at every upgrade (its image tag carries the Basalith version), and the console restarts. Go changes are small and touch only text: `internal/install/health.go` (the listening-sockets detail joins problems with "; " instead of " ; ", and the firewall OK detail says "; ... limited by your rule") and `internal/install/updates.go` (the security fix now reads "run sudo basalith upgrade to install it right now"). Caveat: the sockets detail is the key of the check, so an upgrade run with `--allow-unhealthy` on a host whose sockets check already reports two or more problems sees it as new and rolls back. Fix the check first.
- In the browser, before reloading: note the home view (list or cards), the sidebar state and an SQL draft. After reloading: the same view, sidebar state and draft; old French URL shows "Page not found".
- Reload each main page: English everywhere, no empty field; the Server page shows the public address and the certificate end date.
