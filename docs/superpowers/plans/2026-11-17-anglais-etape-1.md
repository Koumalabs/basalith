# Basalith in English, step 1: renames and migration — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Rename every French name that is stored on a server or exchanged between processes to its English name, and convert the existing install in one pass during `install`/`upgrade`.

**Architecture:** Each area renames its constants to the English names of the spec's table. A new package `internal/migrate` holds the French-to-English tables and the one-shot conversion (`migrate.Run`), called at the start of `install` (so `upgrade apply`, which runs the install reconcile, converts too). Readers also accept the French form until step 4, so a half-converted server still works. Displayed texts are not translated in this step, except where they quote a renamed command, path or unit.

**Tech Stack:** Go (cobra, systemd units, `system.Files`/`system.Runner` fakes), React/TS for `api-types.ts` and API call sites, Vitest.

**Spec:** `docs/superpowers/specs/2026-11-17-anglais-design.md` (sections « Migration du serveur existant », « Table des renommages », « Étape 1 »). The rename table there is binding: use its English names verbatim.

## Global Constraints

- English names: exactly those of the spec's tables (CLI, keys, units, files, stored data, API). A French identifier found outside the tables gets a simple English name of the same shape and is added to the spec table in the same commit.
- Conversion rule: the English name wins; if it is missing, the French one is read, written under the English name, and the French one removed. Running the conversion twice changes nothing the second time.
- Readers accept the French form until step 4 (keys, files, stored values, account markers); writers write only English.
- No user-visible text is translated in this step, except text that quotes a renamed command, flag, path or unit (it quotes the new name).
- Upgrade safety unchanged and required: preflight, backups, health check, automatic rollback, `StoppedOnRollback`, `ForgottenUnits`; existing upgrade tests stay green with the new names.
- Postgres must not be recreated or restarted by the conversion (its files do not change); PgBouncer restarts as on every version.
- Commit messages in English, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. `git add` file by file; never commit `docs/design/maquettes/config-compte-v1.html` or `.DS_Store`.
- No private server details (domain, IPs, SSH alias) in any file; examples use `vps-prod.exemple.fr`.
- Console rules unchanged: no `style=` in JSX, no emoji or Unicode pictogram, no em dash.
- Tests: `make test-short` and `cd web && npx vitest run && npx tsc -b` green after each task; tests are updated to check the new names, never loosened.

## Review Focus

- A `basalith.conf` edited by hand that carries both the French and the English key with different values: the English value wins and the French key is removed (test in Task 1).
- The conversion run a second time, or on a fresh server with nothing French: no change, no write, no unit touched (tests in Tasks 1, 3, 4, 5).
- `upgrade apply` from a French-named install: the settings digest changes once, the reconcile reapplies steps, and Postgres is neither recreated nor restarted (test in Task 7).
- The automatic update unit under its French name (`basalith-maj-auto.service`) is disabled without `--now`, like its English name, so the process doing the update is not killed (test in Task 3).
- `uninstall` after the conversion, with a leftover French unit or file: everything is removed (test in Task 3).

---

### Task 1: `internal/migrate` tables and configuration keys

**Files:**
- Create: `internal/migrate/migrate.go`, `internal/migrate/keys.go`, `internal/migrate/keys_test.go`
- Modify: `internal/config/settings.go` (key constants), `internal/modules/modules.go` (`Key()`), `internal/config/env.go` (`Load` reads converted file values), `internal/install/install.go` (`readConfFile` / `prepare`)
- Test: `internal/config/*_test.go`, `internal/modules/*_test.go`, `internal/install/*_test.go` (update names)

**Interfaces:**
- Produces: `migrate.Keys(vals map[string]string) (changed bool)` converts in place, using `migrate.KeyNames map[string]string` (French key to English key) from the spec table: `BASALITH_MAJ_HEURE`→`BASALITH_UPDATES_TIME`, `BASALITH_MAJ_RESEAU`→`BASALITH_UPDATES_NETWORK`, `BASALITH_POOL_TAILLE`→`BASALITH_POOL_SIZE`, `BASALITH_PG_MAX_CONNEXIONS`→`BASALITH_PG_MAX_CONNECTIONS`, `BASALITH_MODULE_CERTIFICAT`→`BASALITH_MODULE_CERTIFICATE`, `BASALITH_MODULE_PARE_FEU`→`BASALITH_MODULE_FIREWALL`, `BASALITH_MODULE_SAUVEGARDES`→`BASALITH_MODULE_BACKUPS`, `BASALITH_MODULE_ALERTES`→`BASALITH_MODULE_ALERTS`, `BASALITH_MODULE_MISES_A_JOUR`→`BASALITH_MODULE_UPDATES`, `BASALITH_ALERTES_API_URL`→`BASALITH_ALERTS_API_URL`, `BASALITH_INVENTAIRE_PATH`→`BASALITH_INVENTORY_PATH`.
- Produces: config constants `KeyUpdatesTime`, `KeyUpdatesNetwork`, `KeyPoolSize`, `KeyPGMaxConnections` (old Go names removed); `modules.Name.Key()` returns `BASALITH_MODULE_` + upper English name.

- [ ] **Step 1: Failing tests** in `keys_test.go`:
  - `TestKeys_FrenchOnly`: `{"BASALITH_POOL_TAILLE":"12","BASALITH_PG_MAX_CONNEXIONS":"120","BASALITH_MAJ_HEURE":"05:00","BASALITH_MODULE_SAUVEGARDES":"off"}` becomes `{"BASALITH_POOL_SIZE":"12","BASALITH_PG_MAX_CONNECTIONS":"120","BASALITH_UPDATES_TIME":"05:00","BASALITH_MODULE_BACKUPS":"off"}`, `changed == true`.
  - `TestKeys_EnglishWins`: `{"BASALITH_POOL_TAILLE":"12","BASALITH_POOL_SIZE":"20"}` becomes `{"BASALITH_POOL_SIZE":"20"}`, `changed == true`.
  - `TestKeys_NothingFrench`: English-only map unchanged, `changed == false`.
  - `TestKeyNames_CoverSpecTable`: the 11 pairs above, exactly.
  - In `internal/config`: `ParseSettings` of the English keys gives pool size 12, max 120, hour `05:00`, backups off; `Settings.Put` writes only English keys.
  - In `internal/modules`: `modules.Sauvegardes.Key() == "BASALITH_MODULE_BACKUPS"` (rename of the Go identifier itself is step 2).
- [ ] **Step 2:** `go test -short ./internal/migrate ./internal/config ./internal/modules` fails.
- [ ] **Step 3: Implement.** `migrate.Keys`; English constants in `config`; `Key()` from the English name; `config.Load` applies `migrate.Keys` to the parsed file before `get` (environment variables: English name, then French name, read once); `install` applies `migrate.Keys` to `r.conf` in `prepare` right after `readConf`, so `writeConf` writes the converted file. `ConfKeptPath` contents go through `migrate.Keys` too.
- [ ] **Step 4:** same command green, then `make test-short`.
- [ ] **Step 5: Commit** `feat(migrate): English configuration keys, French keys converted on install`.

### Task 2: CLI commands and flags

**Files:**
- Modify: `internal/cli/alertes.go`, `internal/cli/alertes_demande.go`, `internal/cli/maj.go`, `internal/cli/inventaire.go`, `internal/cli/pool.go`, `internal/cli/install.go`, `internal/cli/module.go`, and every message that quotes these commands (`rootMsg`, fixes, `docs/installation.md` command lines)
- Test: the matching `internal/cli/*_test.go`, `cmd/basalith/*_test.go`

**Interfaces:**
- Produces commands: `alerts` (`configure`, `remove`, `check`, `request`, `test`), `updates` (`check`, `apply`), `inventory`, `pool request`. Flags: `--now`, `--without`, `--cert`, `--key`, `--open-ports`, `--size`, `--max-connections` (`--reserve` unchanged). Module names on the command line: English, French still accepted until step 4 (`modules.Parse` unchanged).

- [ ] **Step 1: Failing tests:** each new command path resolves (`root.Find([]string{"alerts","configure"})` etc.) and each old one does not; `pool set --size 12 --max-connections 120` parses; `install --without backups --open-ports 8080` parses; a text that quoted `sudo basalith pool demande` now quotes `sudo basalith pool request`.
- [ ] **Step 2:** `go test -short ./internal/cli ./cmd/...` fails.
- [ ] **Step 3: Implement** the renames; hidden commands stay hidden.
- [ ] **Step 4:** green, then `make test-short`.
- [ ] **Step 5: Commit** `feat(cli): English command and flag names`.

### Task 3: systemd units, tmpfiles, removal of obsolete units

**Files:**
- Modify: `internal/units/units.go` (constants, `Names()`, unit bodies, tmpfiles name, `RemoveUnits` exception), `internal/units/testdata/*` (rename golden files), `internal/upgrade/upgrade.go` (`ForgottenUnits`, `StoppedOnRollback`, `rollbackUnits`, known-failures translation), `internal/install/*` (call the obsolete-units removal), `internal/install/uninstall*.go` or wherever `units.Remove` is called
- Create: `internal/migrate/units.go`, `internal/migrate/units_test.go`

**Interfaces:**
- Consumes: Task 2 command names (unit `ExecStart` lines call `basalith alerts check`, `basalith alerts request`, `basalith inventory`, `basalith updates check`, `basalith updates apply`, `basalith pool request`).
- Produces: unit constants for `basalith-alerts.{service,timer}`, `basalith-alerts-request.{path,service}`, `basalith-inventory.{service,timer}`, `basalith-updates-check.{service,timer}`, `basalith-updates-auto.{service,timer}`, `basalith-pool-request.{path,service}`; tmpfiles `/etc/tmpfiles.d/basalith-requests.conf`.
- Produces: `migrate.UnitNames map[string]string` (French unit or tmpfiles name to English) and `migrate.ObsoleteUnits() []string` (the 12 French unit names); `migrate.Units(ctx, r system.Runner, f system.Files) error` removes the French units and the French tmpfiles file through `units.RemoveUnits` (no-op when none exists).
- Produces: `units.Names()` returns English names only; `units.Remove` removes `Names()` plus `migrate.ObsoleteUnits()` until step 4.

- [ ] **Step 1: Failing tests:**
  - Golden files for every renamed unit, with the new `ExecStart` commands and unchanged schedules (`OnCalendar` of `basalith-updates-auto.timer` still from `BASALITH_UPDATES_TIME`, default `04:00`).
  - `TestMigrateUnits_RemovesFrench`: fake files with the 12 French units and `/etc/tmpfiles.d/basalith-alertes.conf`; after `migrate.Units`, none remains, `systemctl disable --now` was run for each except `basalith-maj-auto.service`, which got `disable` without `--now`; `daemon-reload` ran once.
  - `TestMigrateUnits_NothingToDo`: no French file, no `systemctl` call.
  - `TestRemove_LeftoverFrench`: `units.Remove` with one leftover French unit removes it too.
  - `TestKnownFailures_FrenchUnitNames`: a known-failures value from an old parent naming `basalith-alertes.service` matches the child's failure on `basalith-alerts.service` (translation through `migrate.UnitNames`).
- [ ] **Step 2:** `go test -short ./internal/units ./internal/migrate ./internal/upgrade ./internal/install` fails.
- [ ] **Step 3: Implement.** `RemoveUnits` treats `basalith-maj-auto.service` like `units.UpdatesAutoService` (disable without `--now`). Install calls `migrate.Units` in the units step, before writing and enabling the new units. Upgrade translates French unit names in `KnownFailuresEnv` before comparing.
- [ ] **Step 4:** green, then `make test-short`.
- [ ] **Step 5: Commit** `feat(units): English unit names, French units removed on install`.

### Task 4: server files and directories

**Files:**
- Modify: `internal/alertes/channels.go`, `internal/alertes/check.go`, `internal/alertes/demande.go`, `internal/poolsettings/request.go`, `internal/units/units.go` (spool dirs, inventory path), `internal/maj/state.go`, `internal/maj/attempts.go`, `internal/install/maj.go`, `internal/console/run.go` (`BASALITH_INVENTORY_PATH`), every reader of these paths
- Create: `internal/migrate/files.go`, `internal/migrate/files_test.go`

**Interfaces:**
- Produces: paths of the spec table (`/etc/basalith/alerts.conf`, `/var/lib/basalith/alerts-state.json`, `alerts-state.lock`, `alerts-result.json`, `pool-result.json`, `inventory.json`, `updates.json`, `updates-attempts.json`, `updates-notice`, `/run/basalith/alerts`, `/run/basalith/alerts/requests`, `/run/basalith/pool/requests`).
- Produces: `migrate.FileNames map[string]string` and `migrate.Files(f system.Files) (moved []string, err error)`: for each pair, when the English file is missing and the French one exists, it is moved (rename, same mode and owner); when both exist, the French one is removed. `alerts.conf` contents go through `migrate.Keys`. Old empty `/run/basalith/alertes/demandes`, `/run/basalith/alertes`, `/run/basalith/pool/demandes` are removed when empty.

- [ ] **Step 1: Failing tests:**
  - `TestFiles_MovesWithMode`: French `pool-resultat.json` 0640 root:basalith becomes `pool-result.json` with the same mode and owner; French gone.
  - `TestFiles_EnglishWins`: both exist, English kept unchanged, French removed.
  - `TestFiles_AlertsConfKeys`: `alertes.conf` with `BASALITH_ALERTES_API_URL` and the Telegram token becomes `alerts.conf` with `BASALITH_ALERTS_API_URL` and the same token, mode 0600 kept.
  - `TestFiles_NothingToDo`: no French file, no write.
  - Readers (`ReadState`, `ReadAttempts`, alerts state, pool result, inventory) read the English path; spool writers (`api` deposit) and the `.path` units use the English directories (golden files).
- [ ] **Step 2:** `go test -short ./internal/migrate ./internal/alertes ./internal/maj ./internal/poolsettings ./internal/units ./internal/api ./internal/console` fails.
- [ ] **Step 3: Implement.** Install calls `migrate.Files` in `prepare`, before any step reads these files. Readers fall back to the French path when the English one is missing, until step 4 (for the console, which runs before an install converts nothing).
- [ ] **Step 4:** green, then `make test-short`.
- [ ] **Step 5: Commit** `feat(migrate): English server file names, French files moved on install`.

### Task 5: stored values and account markers

**Files:**
- Modify: `internal/install/reload.go` (`tls/source` values), `internal/install/steps.go` (readers of them), `internal/maj/state.go`, `internal/maj/attempts.go` (status and result values), `internal/inventaire/*` (group ids `server`, `backups`, `certificate`, `firewall`; check id `updates-auto`), `internal/install/health.go` (`maj-auto` check id), `internal/engine/accounts.go` (markers, presets, the `LIKE` filter), `internal/config/env.go` and `internal/api/api.go` (certificate mode `provided`, `none`)
- Create: `internal/migrate/values.go`, `internal/migrate/values_test.go`

**Interfaces:**
- Produces stored values of the spec table: `tls/source` `provided`, `provided-reload`, `acme-reload` (`acme` unchanged); updates status `warning`, `error`, `not-configured`, `disabled`; attempt result `installed`, `failed`, `blocked`, `restarted`, `announced`; presets `read`, `write`, `custom`; markers `basalith-account:v2:<db>:<preset>`, `basalith-account-deletion:v2:<db>`, `basalith-account-removed:v2`.
- Produces: `migrate.Values(f system.Files) error` converts `tls/source`, `updates.json`, `updates-attempts.json` in place (no write when already English); `engine.MigrateAccountMarkers(ctx) (n int, err error)` rewrites every `v1` marker as `v2` in one transaction (`COMMENT ON ROLE`), called by install in the engine/bootstrap step.
- Readers accept both forms until step 4 (`parseAccountComment` accepts `v1` French presets and `v2`; the role query matches both prefixes).

- [ ] **Step 1: Failing tests:**
  - `TestValues_TLSSource`: `fourni-a-recharger` becomes `provided-reload`; `acme` unchanged; already-English file not rewritten.
  - `TestValues_UpdatesState`: status `non-configure` becomes `not-configured`; attempts `installee`, `redemarre` become `installed`, `restarted`, other fields byte-identical in meaning (versions, dates).
  - `TestParseAccountComment_BothForms`: `basalith-compte:v1:boutique:lecture` and `basalith-account:v2:boutique:read` both give base `boutique`, preset read; `accountComment` writes `v2`.
  - Integration (Docker, not `-short`): `TestMigrateAccountMarkers_Integration`: two roles with `v1` markers (one read, one being deleted) become `v2`; a second run returns `n == 0`; the accounts list still shows both.
  - The certificate flow reloads PgBouncer when `tls/source` is `acme-reload` (existing test, renamed values).
- [ ] **Step 2:** `go test -short ./internal/migrate ./internal/install ./internal/maj ./internal/engine ./internal/inventaire` fails.
- [ ] **Step 3: Implement.** Install calls `migrate.Values` in `prepare` and `MigrateAccountMarkers` once the engine is reachable.
- [ ] **Step 4:** green, then `make test-short`, then `go test -race -run 'Account' ./internal/engine` (integration).
- [ ] **Step 5: Commit** `feat(migrate): English stored values and account markers`.

### Task 6: API routes, error codes, JSON fields and the console calls

**Files:**
- Modify: `internal/api/alertes.go`, `internal/api/inventaire.go`, `internal/api/maj.go`, `internal/api/poolsettings.go`, `internal/api/projects.go`, `internal/poolsettings/values.go`, `request.go`, `result.go`, `internal/alertes/demande.go`, `internal/status/verdict.go`, `web/src/api-types.ts`, every `web/src` call site and test fixture of these routes, fields and values
- Test: `internal/api/*_test.go`, `internal/poolsettings/*_test.go`, `web/src/**/*.test.ts(x)`

**Interfaces:**
- Produces routes `/api/v1/server/alerts`, `/api/v1/server/alerts/requests`, `/api/v1/server/inventory`, `/api/v1/server/inventory/logs/{id}`, `/api/v1/server/updates`; codes `invalid_request`, `request_pending`, `settings_refused`; JSON fields `size`, `maxConnections`, `values`, `digests`, `before`, `after`, `downtimeSeconds`, `startedAt`, `watch`; values `applied`, `refused`, `failed`, `running`, `interrupted`, `command`, `configure`, `remove`, `test`, `watch`, `healthy`, `warning`, `alert`, `provided`, `none`, `read`, `write`, `custom`, inventory groups `server`, `backups`, `certificate`, `firewall`.
- `pool-result.json` and `alerts-result.json` are written with the English fields; a result file still in the French form (written before the conversion) is read as `interrupted`/absent rather than misread (Task 4 moved it; its content is old).

- [ ] **Step 1: Failing tests:** Go handler tests hit the new routes and get 404 on the old ones; a pool POST body with `values`/`digests` is accepted and one with `valeurs` is refused `invalid_request`; result JSON has `before`, `after`, `state: "applied"`. Console tests: fixtures and assertions use the new fields and values, and the pool, alerts, updates, inventory and projects pages still render the same French text from them.
- [ ] **Step 2:** `go test -short ./internal/api ./internal/poolsettings ./internal/alertes ./internal/status` and `cd web && npx vitest run` fail.
- [ ] **Step 3: Implement** the renames on both sides together.
- [ ] **Step 4:** `make test-short`, `cd web && npx vitest run && npx tsc -b && npm run build` green.
- [ ] **Step 5: Commit** `feat(api): English routes, error codes and JSON fields`.

### Task 7: end-to-end conversion through `upgrade apply`

**Files:**
- Create: `internal/install/migrate_e2e_test.go` (fakes, `-short` friendly)
- Modify: `docs/installation.md` (names quoted), `CHANGELOG.md` (English entry for step 1)

**Interfaces:**
- Consumes: `migrate.Keys`, `migrate.Units`, `migrate.Files`, `migrate.Values`, `engine.MigrateAccountMarkers` from Tasks 1, 3, 4, 5.

- [ ] **Step 1: Failing test** `TestReconcile_FrenchInstallConverted`: a fake server as deployed today (French keys with pool 12 and max 120, hour `05:00`, backups off; French state files; French units; `tls/source` `fourni`; previous settings digest) goes through the reconcile path that `upgrade apply` uses. Assert: `pool show` values identical (12, 120); hour `05:00`; backups module off; every French key, file and unit gone; English units enabled; no `docker` command that recreates or restarts `basalith-postgres`; a second reconcile performs no write and no `systemctl` call.
- [ ] **Step 2:** run it, fails.
- [ ] **Step 3:** fix the order of calls in `prepare` if needed (keys, files, values before any step; units in the units step; markers in the engine step).
- [ ] **Step 4:** `make test-short` green; `go test -race ./internal/install ./internal/upgrade ./internal/engine` (with integration) green.
- [ ] **Step 5: Commit** `test(install): a French-named install is converted once, settings kept`.

### Final verification

- [ ] `go vet ./...`, `gofmt -l internal cmd` (only the pre-existing `internal/modules/modules_test.go`), `go test -race ./...`, `cd web && npx vitest run && npx tsc -b && npm run build`.
- [ ] `rg -n "alertes|inventaire|maj-|mises-a-jour|demandes|resultat|POOL_TAILLE|CONNEXIONS|basalith-compte" internal cmd web/src -g '!*_test.go' -g '!*.test.*'`: every remaining hit is a displayed text (step 2 or 3), a French fallback reader marked for step 4, or a `migrate` table.
- [ ] On the VPS after `basalith upgrade` (manual, with the user's consent): `doctor` all good; `pool show` unchanged; `grep -c 'MAJ_\|TAILLE\|CONNEXIONS\|_ALERTES\|SAUVEGARDES' /etc/basalith/basalith.conf` is 0; `systemctl list-unit-files 'basalith-*'` shows no French name; accounts still listed in the console; a pool request and an alerts test handled by the new units; `journalctl -u basalith-pool-request.service --since -15min | grep -c Starting` is 0 at rest.
