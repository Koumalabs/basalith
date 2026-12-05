# Basalith in English, step 2: Go texts and identifiers — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every text the Go binary prints, returns or logs, every Go comment and every remaining French Go identifier is in English, without changing any behaviour on the installed server.

**Architecture:** First the mechanical renames (packages, files, identifiers) with no text change. Then the six places where behaviour depends on wording are made independent of it, each with a test. Only then are texts and comments translated, area by area, each task updating the Go tests to assert the new English sentences. The console is not translated in this step (step 3), except the two places that read server text.

**Tech Stack:** Go (cobra, testify, `system.Files`/`system.Runner` fakes, golden files in `testdata`), React/TS for two console call sites, Vitest.

**Spec:** `docs/superpowers/specs/2026-11-17-anglais-design.md` (sections « Ton et forme de l'anglais », « Code », « Étape 2 »).

## Global Constraints

- Tone: American English, direct, second person ("you"), short sentences, plain verbs. Sentence case for titles and labels. No em dash, no emoji or Unicode pictogram (the existing `✓` `✗` status marks stay, they are not pictograms added by this step).
- A translation keeps the exact meaning and the same caution as the French: never claims more than the original ("the console always says what really happened").
- Formats: `en-US` numbers and sizes (1,000; 1.4 s; MB, GB), 24 h times.
- Glossary, used identically by every task: base → database; compte → account; sauvegarde → backup; restauration → restore; mise à jour → update; pare-feu → firewall; réglage → setting; demande → request; relevé (inventaire) → inventory; certificat → certificate; alerte → alert; journal → log; programmation → schedule; pool de connexions → connection pool; contrôle (doctor) → check; hébergeur → hosting provider; créneau (mises à jour automatiques) → slot; tentative → attempt; redémarrage → restart; coupure (indisponibilité) → downtime; bouclage → loopback; « sudo basalith doctor » stays as is. Terms chosen later: relevé (metrics) → sample, and "measurement" in user texts; tranche → slice; sondage → poll; bootstrap, swap, marker, ceiling, login, old copy, detour path (kept as is, in English code and texts); explorer role (the engine's read role for the explorer); impossible (a calque of the French) → "failed" or "could not ...". A term missing here: pick the plain word, add it to this list in the same commit.
- Stays French on purpose: everything `internal/migrate` reads (old keys, files, units, values; its comments are translated), test fixtures that test the French-to-English conversion (`internal/alertes/state_english_test.go` fixture, `internal/migrate/*_test.go` fixtures), `deploy/e2e/explorateur.sh`'s `"Tâble"` identifier. Also French on purpose: `frenchReasonPrefixes` in `internal/updates/apply.go` and its tests, multibyte "é" fixtures ("Mon Schéma", "Zoé"), legacy module names (`certificat`, `pare-feu`) and v1 account markers, old-JSON fixtures in `internal/api/english_test.go` and `internal/poolsettings/paths_test.go`, the `internal/pgsetup` oldHeader and `internal/upgrade` known-failures fixtures, `internal/install` migrate/obsolete fixtures, `internal/cli/command_names_test.go` old names, `/projets/pilote` routes, the server path `.../dernier/`, and the assertions on French `deploy/install/install.sh` messages in `deploy/install/install_test.go` (install.sh is step 4).
- Postgres must not restart during the upgrade to this version (Task 2 makes this hold despite the translated config header).
- Commits in English, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. `git add` file by file; never commit `docs/design/maquettes/config-compte-v1.html` or `.DS_Store`.
- No private server details in any file; examples use `vps-prod.exemple.fr`.
- Tests: `make test-short`, `go vet ./...` and `cd web && npm run lint && npx vitest run && npx tsc -b` green after each task. A test that asserted a French sentence now asserts its English translation, exactly as strict; never replaced by a looser match.
- Out of scope: `docs/*.md`, README and other docs (step 4); console texts (step 3); web test fixtures that copy French server messages, except those of Task 2.

## Review Focus

- Upgrade from the current version (step 1, French texts) with an already-failing check and `--allow-unhealthy`: rolls back, because failure keys keep the exact message (ruling 2026-11-18, safety kept); the CHANGELOG says to fix the check first (Task 8).
- Upgrade over a Postgres `basalith.conf` whose only difference is the translated header comment: file rewritten, Postgres not restarted (test in Task 2).
- A reboot refusal or a held reboot recorded in French in `updates-attempts.json` before the upgrade: still recognised, no second `updates:blocked` alert (test in Task 2).
- A never-backed-up database older than 26 h: the console tile still turns red with an English reason (test in Task 2).
- A string assembled from pieces in two packages (a `%w` wrap, a prefix trimmed by another package, a detail embedded in a sentence): the result reads as one English sentence, no French fragment left (grep in Task 8).

---

### Task 1: package, file and identifier renames

**Files:**
- Move: `internal/alertes` → `internal/alerts`, `internal/inventaire` → `internal/inventory`, `internal/maj` → `internal/updates` (package clauses and every import).
- Rename files: `cmd/basalith/{alertes,inventaire,maj}*.go`, `internal/api/{alertes,inventaire,maj}*.go`, `internal/cli/{alertes,alertes_demande,inventaire,maj,maj_apply}*.go`, `internal/console/maj_test.go`, `internal/install/{maj,demande,pool_demande}*.go`, `internal/alertes/{demande,maj}*.go`, any other `*demande*`, `*maj*`, `*releve*` Go file: same name with the English word (`alerts`, `inventory`, `updates`, `request`).
- Modify: every Go file with a French identifier (the spec's « Code » list: `Certificat`, `PareFeu`, `Sauvegardes`, `MisesAJour`, `Deps.Alertes`, `PoolDemandes`, `MajVerify`, `KeyPoolTaille`, `LevelAlerte`, `frenchList`, plus any other French identifier found).
- Modify: `internal/alertes/plan.go` `Message.Kind` values `"problème"`, `"rappel"`, `"résolu"` → `"problem"`, `"reminder"`, `"resolved"` (in-memory only, `Held` is `json:"-"`; also printed at `check.go:262`).
- Modify: the spec's « Code » table, adding each identifier renamed outside the list.

**Interfaces:**
- Produces: the new package paths `internal/alerts`, `internal/inventory`, `internal/updates`, and renamed identifiers every later task uses. `internal/migrate` keeps its name.

- [ ] **Step 1:** `git mv` the three packages and the files; rewrite package clauses and import paths; `gofmt -l .` empty.
- [ ] **Step 2:** Rename identifiers with `gopls rename` (or `gofmt -r` for unexported ones), one identifier at a time; no string literal changes except the `Kind` values.
- [ ] **Step 3:** Run `go build ./... && go vet ./... && make test-short`. Expected: PASS, same test count as before the task (`go test -list . ./... | grep -c ^Test` before and after).
- [ ] **Step 4:** `grep -rnE '\b(Alertes|Inventaire|Maj|PareFeu|Certificat|Sauvegarde|Demande|Releve)[A-Z_a-z]*' --include='*.go' . | grep -v internal/migrate` returns only string literals and comments.
- [ ] **Step 5:** Commit (`refactor: English package, file and identifier names`).

### Task 2: behaviour that depends on wording

**Files:**
- Modify: `internal/pgsetup/container.go` (≈ lines 149, 201), `internal/pgsetup/max.go` (`confIs`, ≈ line 104); test `internal/pgsetup/container_test.go`
- Modify: `internal/upgrade/upgrade.go` (`failureKeys` ≈ 988, `isKnown` ≈ 1040, `regressions` ≈ 1080, `stillKnown` ≈ 1121); test `internal/upgrade/upgrade_test.go`
- Modify: `internal/updates/apply.go` (reason prefixes ≈ 35-44, uses ≈ 281, 555, 564), `internal/updates/attempts.go` (`RebootRefused` ≈ 251); tests in the same package
- Modify: `internal/status/basejudge.go` (`backupProblem`, the `backup` cause ≈ 295), `web/src/pages/Project.tsx` (`NO_BACKUP_REASON`), `web/src/pages/projects/sentence.ts` (`slowReasonTail`); tests `internal/status/basejudge_test.go`, `internal/api/projects_test.go`, `web/src/pages/Project.test.tsx`, `web/src/pages/projects/sentence.test.ts`
- Modify: `internal/cli/install.go:455`, `internal/tui/progress.go:306`, `internal/install/install.go:903` (`"déjà fait"` compared as text)

**Interfaces:**
- Produces: `pgsetup.settingsOnly(conf []byte) []byte` (drops lines whose first non-blank character is `#`, and blank lines); cause code `"backup-unreadable"` next to `"backup"`; `install.DetailAlreadyDone` constant used by the two comparisons.

- [ ] **Step 1: Postgres conf.** Test `TestEnsure_HeaderOnlyChange_NoRestart`: existing conf = current `Tuning.Conf()` with its first line replaced by the old French header; run the ensure step on a fake runner with the container running. Assert: conf file written with the new content, no `docker restart` call, `res.Changed` empty. Same test for `confIs`: true when only comments differ. Watch it fail; implement by comparing `settingsOnly(old)` with `settingsOnly(conf)` for the restart decision (the file is still rewritten when bytes differ). Pass.
- [ ] **Step 2: upgrade known failures.** Dropped (ruling 2026-11-18): keying by ID alone weakened rollback on a change of meaning. Keys stay `ID|Detail` and `ID/element`.
- [ ] **Step 3: attempt reasons.** Test: an attempts file written with the French prefixes (`"redémarrage impossible : …"`, `"remis à plus tard : …"`, `"le redémarrage n'a pas suffi : …"`, `"versions des paquets illisibles : …"`, `"réglages illisibles : …"`) is recognised exactly like the English ones by `RebootRefused`, the settings-unreadable once-per-night check and `recordOnce`. Implement with a `hasReason(reason string, prefixes ...string) bool` helper and a `frenchReasonPrefixes` table marked `// Removed in step 4.`; add the table to the spec's step-4 removal list. Translate the five prefixes and `corruptReason` here (English: `"the restart did not help: "`, `"package versions unreadable: "`, `"restart failed: "`, `"postponed: "`, `"settings unreadable: "`, `"attempt history unreadable"`).
- [ ] **Step 4: backup tile.** `backupProblem` returns the code too: `"backup-unreadable"` for unreadable backups, `"backup"` for stale. Add `"backup-unreadable"` to `reasonOrder`/`causeOrder` right after `"backup"`. Console `Facts`: `late` uses `project.statusCause === "backup"` instead of the text; delete `NO_BACKUP_REASON`. Tests: the API returns `statusCause: "backup"` for a never-backed-up database older than 26 h and `"backup-unreadable"` for unreadable backups; `Project.test.tsx` turns the tile red from the cause with an English reason ("No backup for more than 26 h.") and leaves it neutral for `"backup-unreadable"`.
- [ ] **Step 5: slow reason.** Server reason becomes `"Slow for %s: %s instead of %s."`; `slowReasonTail` cuts at the first `": "`. Update `sentence.test.ts` with the English reason ("Slow for 2 h: 310 ms instead of 4 ms." gives "310 ms instead of 4 ms").
- [ ] **Step 6: "déjà fait".** Introduce `install.DetailAlreadyDone = "already done"`, used by the emitter and both comparisons; update their tests.
- [ ] **Step 7:** Full checks (Global Constraints). Commit per step or per area (`fix: <area> no longer depends on message wording`).

### Task 3: install, upgrade and uninstall texts

**Files:** `internal/install/**`, `internal/upgrade/**`, `internal/uninstall/**`, `internal/cli/uninstall.go`, their tests; `deploy/e2e/passe-finale/n2b.sh` (greps `^Installation`).

**Interfaces:** Consumes Task 1 names and Task 2's `DetailAlreadyDone`.

- [ ] **Step 1:** Translate every string literal and comment in these files (glossary). The uninstall confirmation word `"désinstaller"` becomes `"uninstall"`, with its prompt text.
- [ ] **Step 2:** Update every test assertion and golden file that checks these texts to the exact English sentence. Tests in other packages that assert these texts (`internal/cli/install_test.go`, `upgrade_test.go`, `health_test.go`, `restore*_test.go`, `module_test.go`, `pool_test.go`, `internal/tui/model_test.go`, `internal/uninstall/uninstall_test.go`, `internal/updates/apply_test.go`, `internal/firewall/apply_test.go`, `internal/pgsetup/container_test.go`, `internal/poolersetup/container_test.go`, `internal/units/docker_test.go`, `internal/api/poolsettings_test.go`) are updated in this same task.
- [ ] **Step 3:** Update the e2e script greps to the new output; `shellcheck deploy/e2e/*.sh` clean.
- [ ] **Step 4:** `grep -nE '[éèêàùçîôûÉ]' $(git ls-files 'internal/install/*' 'internal/upgrade/*' 'internal/uninstall/*' | grep '\.go$')` returns nothing outside migration fixtures. Full checks. Commit.

### Task 4: system setup texts

**Files:** `internal/units/**` (testdata unit files included), `internal/pgsetup/**`, `internal/poolersetup/**`, `internal/guard/**`, `internal/firewall/**`, `internal/system/**`, `internal/hostcheck/**`, `internal/hostinfo/**`, `internal/tlsprobe/**`, `internal/acme/**`, `internal/certfile/**`, `internal/release/**`, `internal/config/**`, `internal/modules/**`, `internal/testenv/**`; comments only in `internal/migrate/**`.

- [ ] **Step 1:** Translate strings and comments, including systemd `Description=` lines, the tmpfiles comment, the fail2ban header, the PgBouncer aliases header and the Postgres conf header (safe after Task 2).
- [ ] **Step 2:** Update tests and golden files (`internal/units/testdata`, `internal/poolsettings/testdata` if it holds these headers) to the English text; cross-package assertions on these texts are updated here.
- [ ] **Step 3:** Accent grep over these packages, excluding `internal/migrate` string literals. Full checks. Commit.

### Task 5: CLI, TUI and command entry points

**Files:** `internal/cli/**` (except files done in Task 3), `internal/tui/**` (testdata included), `cmd/basalith/**`.

- [ ] **Step 1:** Translate strings, cobra `Short`/`Long`/`Example` texts, flag help and comments.
- [ ] **Step 2:** Update tests and `internal/tui/testdata` golden files (also used by `internal/cli/install_test.go`).
- [ ] **Step 3:** `go run ./cmd/basalith --help` and `go run ./cmd/basalith <each command> --help` contain no French (accent grep and the word list `les des une pour avec est dans sur pas`). Full checks. Commit.

### Task 6: status, API, console server and explorer

**Files:** `internal/status/**`, `internal/store/**`, `internal/api/**`, `internal/console/**`, `internal/auth/**`, `internal/explorer/**`; `deploy/e2e/etat-serveur.sh` (greps `'Console sur http'`).

- [ ] **Step 1:** Translate strings and comments. `explorer.ErrBadQuery` and `api.badQueryPrefix` change together (`"invalid query"`, `"invalid query: "`, wrap format `"%w: %s"`); a test asserts the console receives the message without the prefix.
- [ ] **Step 2:** Update tests (`internal/api/projects_test.go` reasons included, `internal/store/health_test.go`).
- [ ] **Step 3:** Update the e2e grep; accent grep; full checks. Commit.

### Task 7: engine

**Files:** `internal/engine/**`.

- [ ] **Step 1:** Translate strings and comments. Matches on PgBouncer/pgx output (`engine/pooler.go`, `engine.go:374`) stay as they are: that output is English already.
- [ ] **Step 2:** Update tests, including `internal/api/accounts_test.go` assertions on engine errors. `go test -race -timeout 25m ./internal/engine` green.
- [ ] **Step 3:** Accent grep; full checks. Commit.

### Task 8: alerts, updates, inventory, backup, pool settings; final sweep

**Files:** `internal/alerts/**`, `internal/updates/**`, `internal/inventory/**`, `internal/backup/**`, `internal/poolsettings/**`; `deploy/e2e/alertes-mock.py` if it matches texts; `CHANGELOG.md`.

- [ ] **Step 1:** Translate strings and comments (alert titles, details, fixes; inventory and update details; backup messages; pool request results). Update tests (`internal/units/demande_test.go`, `internal/poolsettings/result_test.go` included).
- [ ] **Step 2:** Whole-repo sweep: `git ls-files '*.go' | xargs grep -nE '[éèêàùçîôûÉÈÀ]|"[^"]*\b(les|des|une|pour|avec|est|dans|sur|pas)\b[^"]*"|//.*\b(les|des|une|pour|avec|dans|pas)\b'` returns only the « stays French » items of the Global Constraints. Every other hit is translated here.
- [ ] **Step 3:** CHANGELOG entry: server, CLI and API messages are in English; the uninstall confirmation word is now `uninstall`; before upgrading to this version, fix any failing `doctor` check (with `--allow-unhealthy`, an already-failing check whose message is now in English counts as new and the upgrade rolls back); alert episodes open before the upgrade keep their French title until they close; a pool request pending during the upgrade may be refused as stale and must be sent again; the console stays French until step 3.
- [ ] **Step 4:** Full checks plus `go test -race -timeout 25m ./...`. Commit.

## Deployment and checks on the VPS (after merge, with the porteur's go)

- Record Postgres `StartedAt`, then `sudo basalith upgrade --file <binary> --yes`.
- `doctor` in order, in English; `pool show` values unchanged; Postgres `StartedAt` unchanged; units active with the same schedules.
- Console: databases and accounts still recognised; a never-backed-up tile behaves as before; server messages appear in English inside French console sentences (expected until step 3).
- `sudo basalith alerts test` only after asking (it sends a real message).
- Rollback note: rolling back to the step-1 binary (or any later `upgrade --file` back to it) restarts Postgres for a few seconds, because the step-2 apply already wrote `basalith.conf` with the English header and the step-1 binary compares the file byte for byte and runs `docker restart basalith-postgres`.
