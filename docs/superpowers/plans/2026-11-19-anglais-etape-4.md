# Basalith in English, step 4: documentation and cleanup (implementation plan)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Remove every piece of French-to-English conversion code, translate the documentation, the shell scripts and the last French leftovers, and add guards that fail when French comes back, without breaking an upgrade from step 3.

**Architecture:** First a permanent safety: install and upgrade refuse a server that still carries French names (it must go through the step-3 release first). Then the conversion code goes, area by area (Go server files and keys, the other Go readers, the console). Then the leftovers that need care (the `dernier/` certificate folder, the `" ; "` separators). Then scripts and docs, the guards, and the CHANGELOG.

**Tech Stack:** Go (cobra, testify), React 19 + Vitest, Bash (shellcheck), Markdown.

**Spec:** `docs/superpowers/specs/2026-11-17-anglais-design.md` (sections « Ton et forme de l'anglais », « Conversion », « Étape 4 »).

## Global Constraints

- Tone: American English, direct, second person, short sentences, plain verbs, sentence case. A translation keeps the exact meaning and the same caution; it never claims more than the French did. Same glossary as steps 2-3 (base → database, compte → account, sauvegarde → backup, mise à jour → update, pare-feu → firewall, réglage → setting, demande → request, requête SQL → query, hébergeur → hosting provider); the Go server's English wording is the reference for any shared term (grep `internal/`).
- No em dash in prose, no emoji or Unicode pictogram, no French spacing before `; : ? !`, 24 h times, en-US numbers.
- Owner decisions (2026-11-19): the certificate copy folder `/etc/basalith/acme/dernier/` is renamed `last/`, moved once at install; a server that still carries French names is refused by install and upgrade with a message telling to install the step-3 release first.
- Removing conversion code removes its tests too; every remaining reader reads English only. A test that proved a French name was accepted becomes a test that proves it is refused or ignored, where the code has a defined behavior for it.
- Doc examples use `vps-prod.exemple.fr`; never a real server name, domain, SSH alias or private detail. Never suggest `ufw allow 22/tcp`.
- Commits in English ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`; `git add` file by file; never commit `docs/design/maquettes/config-compte-v1.html` or `.DS_Store`.
- Archives keep their language: `docs/superpowers/**` (specs and plans) and `docs/design/maquettes/**` (mockups) are not translated and are excluded from the guards.
- Checks after each task: `go build ./... && go vet ./... && gofmt -l .` (empty), `go test -short ./...`, and from `web/`: `npm run lint && npx vitest run && npx tsc -b && npm run build`; `shellcheck -S warning` on every touched script.

## Review Focus

- A step-3 server upgraded to step 4 with old French text still in display-only state (`alerts-result.json` messages, `pool-result.json` messages, inventory journal lines, open alert titles in `alerts-state.json`): nothing crashes, the console shows the old text as-is, the next run rewrites it in English (test in Task 2: the readers accept any text value; only names and keys are English-only).
- A pre-step-1 server (any French file name, French config key, French unit) given the step-4 binary. `basalith install`: refused before any change, exact message, exit code 1. `basalith upgrade --file`: the upgrade is driven by the installed (old) binary, which takes its backups and then runs the candidate's `upgrade apply`; the step-4 `upgrade apply` refuses before any change, the old binary prints the message and rolls back to itself, and the server keeps running on its French names (tests in Task 1).
- Rollback from step 4 to step 3 (automatic, or `upgrade --file` back): the step-3 binary reads English state as before; the only loss is the certificate copy (step 3 looks in `dernier/`), which costs a new Let's Encrypt request only if the certificate module is re-enabled after a failure. The copy is refilled at the next obtained certificate, so no code handles this; Task 10 states it in the CHANGELOG.
- A doctor check already failing with two or more problems when the `" ; "` separator becomes `"; "`: an upgrade with `--allow-unhealthy` rolls back (as in step 3); consumers that split on the separator keep working for both the old and the new form during the upgrade itself (tests in Task 4).
- A broken link after the doc renames: every relative link in Markdown files resolves, and every doc path printed by Go or scripts exists (test in Task 9: a Go test walks the Markdown files and checks each relative link target exists).

---

### Task 1: refuse a server that still carries French names

**Files:**
- Create: `internal/install/leftovers.go`, `internal/install/leftovers_test.go`
- Modify: the install entry point (before the first change, next to the existing checks in `internal/install/checks.go`) and the `upgrade apply` entry point run by the old binary (`cmd/basalith/upgrade.go`, the `apply` subcommand, before it reconciles anything), with their tests. Not the old-binary-side `Preflight` hook of `internal/upgrade/upgrade.go`: a pre-step-1 server runs its own old binary there.

**Interfaces:**
- Produces: `func FrenchLeftovers(f system.Files, unitExists func(name string) bool, conf map[string]string) []string` in `internal/install/leftovers.go`: the sorted list of French names found (file paths, unit names, config keys). Its tables are a permanent, read-only copy of the old names (from `internal/migrate` `FileNames`, `ObsoleteDirs`, `KeyNames`, `ObsoleteUnits`), so Task 2 can delete `internal/migrate`. The account marker prefix `basalith-compte:v1:` is not checked here (step 1 converted files and markers in the same pass).
- Produces: the refusal message, exact: `This server still uses the French names of an older Basalith. Install the step-3 release first (see CHANGELOG.md), then this one. Found: <comma-separated names>.` Exit code 1. Nothing is changed before it.

- [ ] **Step 1:** Tests first: `TestFrenchLeftovers_None` (English-only host → empty); `TestFrenchLeftovers_FileKeyUnit` (one old file, one French key in `basalith.conf`, one old unit → the three names, sorted); `TestInstall_RefusesFrenchLeftovers` and `TestUpgradeApply_RefusesFrenchLeftovers` (with the existing fakes: the message exactly, exit code 1, no file written, no unit stopped or started, no Docker call). Run: `go test -short ./internal/install/ ./internal/upgrade/ -run 'FrenchLeftovers|RefusesFrench'`. Expected: FAIL (undefined).
- [ ] **Step 2:** Implement and wire the check; rerun. Expected: PASS. Full checks. Commit (`feat: refuse install and upgrade on a server with French names`).

### Task 2: remove the Go server conversion (`internal/migrate`)

**Files:** delete `internal/migrate/**`; modify every importer (`git grep -l 'internal/migrate"'`: cmd/basalith/{updates,alerts,upgrade}.go, internal/install/{reload,install,updates}.go, internal/upgrade/upgrade.go, internal/config/{env,settings}.go, internal/poolsettings/result.go, internal/cli/pool.go, internal/updates/{attempts,state,apply}.go, internal/units/units.go, internal/alerts/{check,request,channels}.go, internal/uninstall/uninstall.go, internal/api/inventory.go, internal/engine/accounts.go) and their tests; delete `internal/install/migrate_e2e_test.go` and the obsolete-unit tests that only cover French units.

**Interfaces:** Consumes Task 1's `FrenchLeftovers` (the only remaining list of old names).

- [ ] **Step 1:** For each importer, replace the call by the English-only behavior: `migrate.ReadPath(f, en)` → `en`; `migrate.Keys`/`ConvertKeys` → nothing (keys are read as they are); `migrate.Files`/`Values` steps removed from install; `migrate.KnownFailure(k)` → `k`; `migrate.ObsoleteUnits()` → removed (uninstall knows English units only); `migrate.English(table, v)` → `v`; `AlertKey` → the key as it is.
- [ ] **Step 2:** Remove the readers the spec lists that live outside `internal/migrate`: `frenchReasonPrefixes` (internal/updates/apply.go), `frenchGroups` (internal/api/inventory.go), the `majHour` fallback (internal/modules/view.go: the English `updatesTime` only), the v1 account marker reader (internal/engine/accounts.go `v1AccountCommentPrefix` and the French ready-made names), the French module names (`modules.go` `Certificate: "certificat"` and the others: `module enable certificat` now fails like any unknown module, test it).
- [ ] **Step 3:** Display-only state written in French before step 2 (`alerts-result.json`, `pool-result.json` messages, alert titles, inventory journal lines) is read as plain text: add `TestReaders_AcceptOldFrenchText` where each reader is fed a file with a French message value and returns it unchanged without error.
- [ ] **Step 4:** `git grep -nE 'migrate\.|frenchReasonPrefixes|frenchGroups|majHour|compte:v1|"certificat"|"pare-feu"|"sauvegardes"|"alertes"|"mises-a-jour"' -- ':!docs/superpowers' ':!internal/install/leftovers*.go'` returns nothing. Full checks. Commit per area.

### Task 3: certificate copy folder `dernier/` → `last/`

**Files:** `internal/install/steps.go:491-530` (`lastCertFile`, `lastCertKey`, `keepObtained`, `lastObtained`), the install step that runs before the certificate step, `internal/install/steps_test.go` (or the file that tests `lastObtained`), `internal/install/leftovers.go` (not a leftover: this folder is moved, never refused).

**Interfaces:** Produces `func moveCertCopy(f system.Files) error` in `internal/install/steps.go`: if `/etc/basalith/acme/dernier` exists and `/etc/basalith/acme/last` does not, rename the folder (same owner and mode `0700`, files `0600`); if both exist, remove `dernier`; if neither, nothing. A failure is logged, never fatal (the copy is only a saving). Comment: kept after step 4, it is the only code that moves this folder.

- [ ] **Step 1:** Tests first: old only → moved, contents byte-identical; both → old removed, new untouched; neither → no call; rename error → logged, install goes on. `lastObtained` reads `last/` only. Run, expect FAIL.
- [ ] **Step 2:** Implement, call `moveCertCopy` at install before the certificate step; rerun; full checks; commit.

### Task 4: `" ; "` separators become `"; "`

**Files:** `internal/install/health.go` (lines ~543, 598, 665, 673, 722, 871, 1284, 1493, 1544, 1548), `internal/install/updates.go` (~155, 160), `internal/poolsettings/validate.go` (~33), `web/src/pages/pool/settingsBudget.ts` (~49, mirrors the server), and every consumer that splits or matches on `" ; "` (find them: `git grep -n '" ; "\|" ;"\|"; "' -- internal cmd web/src`; known: internal/upgrade, internal/config, internal/install/updates.go), with their tests; `internal/install/testdata/fix-commands.json` if a fix text changes.

- [ ] **Step 1:** List every producer and consumer in the report before changing anything. A consumer that splits server text written by a previous binary (a file on disk, a detail recorded before the upgrade) must accept both `" ; "` and `"; "`; mark each such case with a test `…_AcceptsBothSeparators`. A consumer that only splits text produced in the same process switches to `"; "` only.
- [ ] **Step 2:** Change producers and consumers together; update the tests to the exact new text. The fix-commands Go test and `fix.test.ts` stay green.
- [ ] **Step 3:** Full checks. Commit. Note the rollback caveat for Task 10 (key `ID|Detail` of a check failing with two or more problems changes).

### Task 5: console cleanup and the CLI yes/no answers

**Files:** delete `web/src/storageMove.ts` and `storageMove.test.ts`; `web/src/main.tsx` (its call); `web/src/pages/NewDatabase.tsx` (`readChoice` mapping `"autre"`); `web/src/pages/server/ConfigPage.tsx` (`MOVED` map of old anchors); the consumer cross-pin tests added in step 3's final fix (keep their consumer half: each consumer reads its English key); `internal/cli/{pool,module,install}.go` and `internal/tui/prepare.go` (answers `o`, `oui`, `O`), with tests.

- [ ] **Step 1:** Remove the code; tests that set French keys or French answers now prove they are ignored (French key: the consumer shows its default; `o`/`oui`: treated as an unrecognized answer, with the prompt's existing behavior for one; `y`, `yes`, `Y`, Enter where it was accepted keep working).
- [ ] **Step 2:** `routes.test.tsx` keeps proving that old French URLs show "Page not found" (it builds them from segments: leave it, it is a test).
- [ ] **Step 3:** Full checks. Commit (web and Go separately).

### Task 6: shell scripts and the Makefile

**Files:** every tracked `*.sh` (`git ls-files '*.sh'`: deploy/install/install.sh, deploy/e2e/**, deploy/dev/**, deploy/release/**), `deploy/e2e/README.md`, `Makefile` (echo lines), `.github/workflows/*.yml` that call a renamed script, `deploy/install/install_test.go` (or wherever install.sh's messages are asserted).

**Interfaces:** Produces the script renames, used by Tasks 7-9 for links: `explorateur.sh` → `explorer.sh`, `etat-serveur.sh` → `server-status.sh`, `suivi-images.sh` → `image-watch.sh`, `passe-finale/` → `final-pass/`, and any other French script or folder name (list them all in the report as old → new).

- [ ] **Step 1:** Translate messages, comments and help texts; keep every command, flag, exit code and file path the same (except the renames above). Messages a test asserts change in the test too, exactly.
- [ ] **Step 2:** Rename files with `git mv`; update every reference (`git grep` for each old name, including workflows and docs that Tasks 7-9 will translate anyway).
- [ ] **Step 3:** `shellcheck -S warning` on every script (clean), install.sh's own tests pass, full checks. Commit.

### Task 7: project files

**Files:** `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md`, `CLA.md`, `.github/pull_request_template.md`, `.github/ISSUE_TEMPLATE/**`, `docs/design/assets/README.md`.

- [ ] **Step 1:** Translate. `CLA.md` is a legal text: translate it faithfully sentence by sentence, keep every obligation and its scope, add nothing; the report lists any sentence whose legal meaning could shift in English, for the owner to review. `CODE_OF_CONDUCT.md`: if it is a translation of the Contributor Covenant, replace it with the official English text of the same version and keep the project's contact.
- [ ] **Step 2:** Links point to the English doc names of Task 8 (`docs/troubleshooting.md` etc.). Commit.

### Task 8: documentation in `docs/`

**Files:** `docs/installation.md`, and the renames: `docs/depannage.md` → `docs/troubleshooting.md`, `docs/publication.md` → `docs/release.md`, `docs/verification-etat-serveur.md` → `docs/verify-server-status.md`, `docs/verification-explorateur.md` → `docs/verify-explorer.md`, `docs/verification-installeur.md` → `docs/verify-installer.md`, `docs/verification-mises-a-jour.md` → `docs/verify-updates.md`, `docs/verification-modules.md` → `docs/verify-modules.md`, `docs/verification-publication.md` → `docs/verify-release.md`; every reference to them (Go strings, scripts, README, CONTRIBUTING, SECURITY, deploy/e2e/README.md).

- [ ] **Step 1:** `git mv` first, then translate. Commands, outputs and messages quoted from Basalith are copied from the current English code (grep `internal/`), never translated by hand: a quoted message that no longer exists in the code is a finding to fix in the doc. Headings change, so in-page anchors change: update every `#anchor` link.
- [ ] **Step 2:** `docs/troubleshooting.md` keeps its role (CONTRIBUTING: "if you change an error message, update docs/troubleshooting.md"): each installer message it lists must match the code's English text.
- [ ] **Step 3:** Commit per file or pair of files (they are long: installation 826 lines, troubleshooting 905, verify-modules 736).

### Task 9: guards against French, and the link check

**Files:** Create `internal/frenchguard/frenchguard_test.go` (Go guard over the repository), `web/src/frenchGuard.test.ts` (web guard over `web/src` and `web/index.html`), `internal/frenchguard/links_test.go` (Markdown links).

**Interfaces:** Spec values, exact: French accented letters `é è ê à ù ç î ô û ë ï` (and their capitals), and the words `les`, `des`, `une`, `pour`, `avec`, `est`, `dans`, `sur`, `pas` as whole words inside string literals or comments (Go, TS/TSX, shell) or anywhere in prose (Markdown, YAML templates). Scope: tracked files outside tests (`*_test.go`, `*.test.ts(x)`, `testdata/`, `web/src/testkit/`), outside archives (`docs/superpowers/**`, `docs/design/maquettes/**`), outside `node_modules` and `CHANGELOG.md` sections older than step 1 if any are kept French (none: Task 10 translates them). Exceptions are listed in the guard with a reason each (proper nouns, a collation name, `exemple` in the placeholder domain, the routes test's old paths are in a test and need none).

- [ ] **Step 1:** Write each guard; run it on the tree. Every hit is either fixed in this task (a leftover the earlier tasks missed: list it) or an exception with its reason. Prove each guard by a temporary mutation (add `// à corriger` to a Go file, `"pour"` to a TS string, a French line to a doc): it must fail with the file and line.
- [ ] **Step 2:** Link test: every relative link and image in tracked Markdown (outside archives) resolves to a tracked file, and every `#anchor` to a heading of that file (GitHub slug rules). Prove by mutation.
- [ ] **Step 3:** Full checks. Commit.

### Task 10: CHANGELOG

**Files:** `CHANGELOG.md`.

- [ ] **Step 1:** Translate every past entry (keep dates, versions and the facts; the step 1-3 entries are already English).
- [ ] **Step 2:** Step 4 entry: conversion removed, so a server still on French names is refused (install the step-3 release first; the exact message); French module names and `o`/`oui` answers no longer accepted; the certificate copy moved from `dernier/` to `last/` once (rollback to step 3 loses only that copy: a new Let's Encrypt request if the certificate module is re-enabled after a failure); the `"; "` separator and its `--allow-unhealthy` rollback caveat; docs and scripts renamed (list); Postgres not touched, PgBouncer recreated as at every upgrade, the console restarts; reload open console tabs.
- [ ] **Step 3:** The guards and link test stay green. Commit.

## Deployment and checks on the VPS (after merge, with the owner's go)

Measured on 2026-11-19 before writing this plan: no French file, key or unit name on the VPS; `modules.json` has `updatesTime`; no role carries a `basalith-compte:v1:` marker (no marked account at all: roles `postgres`, `pgbouncer_auth`, the database owner and the explorer role); French text remains only in display-only values (`alerts-result.json`, `pool-result.json`, inventory journal lines), see Review Focus line 1. Account markers live on the server's roles, not in dumps, so restoring an old backup cannot bring a `v1` marker back.

- Before: record Postgres and PgBouncer `StartedAt`; `sudo ls /etc/basalith/acme` shows `dernier`.
- `sudo basalith upgrade --file <binary> --yes`; expected: not refused (the VPS has no French names), Postgres not restarted, PgBouncer recreated.
- After: `doctor` "Everything is in order"; `pool show` unchanged; the console recognizes the databases and accounts (the Accounts page of each database lists the same accounts as before the upgrade); `/etc/basalith/acme` shows `last` and no `dernier`; `sudo basalith module enable certificat` fails as an unknown module.
