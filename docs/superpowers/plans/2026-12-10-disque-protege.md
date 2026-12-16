# Protect the disk: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Basalith's backups never fill the disk, and the owner learns early that the disk is filling up (doctor, console bell, alerts), even without an alert channel.

**Architecture:** The backup pass prunes first, then checks the free space before each database dump and skips (as a failure with a clear message) a dump that would leave less than 10 % free. The backup unit runs at low priority. The disk health check gains a non-blocking warning level at 80 % used; alerts send it once and escalate at 90 %. The console bell shows a disk notice from the server info it already loads. The end of the install offers an alert channel in one line.

**Tech Stack:** Go (internal/backup, internal/install, internal/alerts, internal/units, internal/cli, internal/tui), gopsutil `disk.Usage`, React/TypeScript (web/src/layout), Astro Starlight docs (site/).

**Spec:** docs/superpowers/specs/2026-12-09-redemarrage-et-disque-design.md, section "Chantier 2 : disque".

## Global Constraints

- Thresholds: warning at 80 % used (20 % free), problem at 90 % used (10 % free), aligned with the console Health/Status page (internal/status/verdict.go, `level(..., 80, 90)`).
- Backup skip rule: skip a database when writing its dump would leave less than 10 % free on the filesystem holding the backup directory. A database with no previous backup is attempted when more than 10 % is free.
- Estimate of the space a dump needs: size of the last backup of that database + 20 %.
- Prune before dumping; always keep the most recent backup of each database that still exists.
- Alerts: 80 % → alert once (no reminder); 90 % → alert and daily reminder (`RemindEvery`); going from 80 % to 90 % sends a new "problem" message.
- Doctor: 90 % used fails (blocking, as today); 80 % used is a non-blocking note (⚠), doctor still exits 0.
- All user texts in English, plain; no emoji; never a coloured stripe on an element's side edge.
- The console never changes anything here (display only).
- No new key in /etc/basalith/basalith.conf (rollback to v0.2.0 refuses unknown keys).
- Rulings: free space unreadable before a dump → the dump is attempted (the existing ENOSPC handling still removes the partial file and reports "disk full"); cost if wrong: one backup pass may fill the disk on a host whose statfs fails, which was already the case.

## Review Focus

1. Backup directory on another filesystem than /var/lib: the skip rule measures the filesystem of the backup directory, not /var/lib. Test with a fake `Space` keyed by path.
2. A database recreated with the same name while its folder still holds a `.deleted` marker: pruning before the dump must not delete its most recent backup. Test in Task 1.
3. Exactly at the threshold (free after dump = 10 % of total): attempted (skip only when strictly below). Test in Task 2.
4. Disk alert going 80 → 90 → 80 → below 80: one message at 80, a new one at 90, reminders while at 90, none when back to 80, resolved below 80. Test in Task 3.
5. Server info without `diskPercent` (null: older server or unreadable): no disk notice in the bell. Test in Task 4.

---

### Task 1: Prune before dumping, low priority

**Files:**
- Modify: `internal/backup/job.go` (`Job.Run`), `internal/backup/backup.go` (`Prune`)
- Modify: `internal/units/units.go` (`BackupUnits`), `internal/units/testdata/basalith-backup.service`
- Test: `internal/backup/job_test.go`, `internal/backup/backup_test.go`, `internal/units/units_test.go`

**Interfaces:**
- Produces: `func PruneKeeping(dir string, retention time.Duration, now time.Time, live []string) ([]string, error)`. `Prune(dir, retention, now)` becomes `PruneKeeping(dir, retention, now, nil)` (other callers unchanged). For a database named in `live`, a `.deleted` marker is ignored: its most recent backup is kept and the folder is not removed.

- [ ] **Step 1: Write the failing tests**
  - `TestRun_PrunesBeforeDumping`: a folder with a backup older than retention and a newer one; a fake runner whose `pg_dump` call fails. Assert the old file is gone and the newer one is kept (so pruning happened although the dump failed), and `Report.Pruned` lists the old path.
  - `TestRun_PruneOrder`: with a fake runner recording calls and a Dir with an expired backup, assert the expired file is already absent when the runner sees the `pg_dump` call (check inside the fake's handler).
  - `TestPruneKeeping_LiveIgnoresDeletedMarker`: folder `app` with `.deleted` marker and two expired backups; `PruneKeeping(dir, 14d, now, []string{"app"})` keeps the most recent, deletes the other, keeps the folder and the marker. Same folder with `live=nil` keeps nothing (existing behaviour).
  - Units golden: `basalith-backup.service` contains `Nice=10`, `IOSchedulingClass=best-effort`, `IOSchedulingPriority=7` in `[Service]`; the other root services (cert-renew, updates) are unchanged.
- [ ] **Step 2: Run** `go test ./internal/backup/ ./internal/units/` — Expected: FAIL (new tests, golden).
- [ ] **Step 3: Implement**
  - In `Job.Run`, call `PruneKeeping(j.Dir, j.Retention, now, dbs)` right after taking the lock, before `runOpen`; remove the call after the dumps. Keep logging each prune failure as today.
  - Add the three priority lines to the backup service string only (not to the shared `rootHardening`). Edit the golden file by hand.
  - Comment the unit lines: pg_dump itself runs inside the Postgres container, so these settings lower the priority of writing the dump file and of the upload, not of Postgres reading the data.
- [ ] **Step 4: Run** `go test ./internal/backup/ ./internal/units/ ./internal/install/ ./cmd/basalith/` — Expected: PASS.
- [ ] **Step 5: Commit** `fix(backup): prune old backups before dumping, at low priority`

### Task 2: Skip a dump that would fill the disk

**Files:**
- Modify: `internal/backup/backup.go` (`Dumper`, `runOpen`), `internal/backup/job.go` if wiring needs it
- Modify: `cmd/basalith/main.go` (~150, `backup.Job{Dumper: ...}`)
- Test: `internal/backup/backup_test.go`, `internal/backup/export_test.go` if a hook is needed

**Interfaces:**
- Consumes: `Latest(dir, db string) (Backup, bool, error)` (backup.go:405) for the last backup and its file size.
- Produces:
  - `Dumper.Space func(path string) (free, total uint64, err error)`; nil means gopsutil `disk.Usage(path)` (`Free`, `Total`).
  - `type NoSpaceError struct{ Dir string; Need, Free, Total uint64 }` with `Error()` exactly:
    `not enough disk space: this backup needs about <Need>, <Free> free on <Dir>, and 10% of the disk must stay free. Free up space or grow the disk, then run sudo basalith backup run.`
    Sizes formatted like the rest of the CLI (reuse the existing human-size helper if one exists in internal/backup or internal/cli; otherwise one decimal with B/KB/MB/GB/TB, 1000-based). `errors.As(err, *NoSpaceError)` works through the `*Failure` wrapper.

- [ ] **Step 1: Write the failing tests** (fake `Space`, fake runner)
  - `TestRunOpen_SkipsWhenDumpWouldFillDisk`: total 100 GB, free 12 GB, last backup of `app` 5 GB → need 6 GB, free after 6 GB < 10 GB → no `pg_dump` call for `app`, a `*Failure{DB:"app"}` wrapping `*NoSpaceError{Need: 6e9, Free: 12e9, Total: 100e9}`; the other database `small` (last 1 MB) is dumped.
  - `TestRunOpen_AtThresholdIsAttempted`: total 100 GB, free 16 GB, last 5 GB → need 6 GB, free after = 10 GB = 10 % → dumped.
  - `TestRunOpen_FirstBackupAttemptedAbove10Percent`: no previous backup, free 11 % → dumped; free 9 % → skipped with `Need: 0`.
  - `TestRunOpen_SpaceUnreadableAttempts`: `Space` returns an error → dumped.
  - `TestRunOpen_SpaceMeasuresBackupDir`: `Space` records its `path` argument; assert it is the backup directory.
  - `TestNoSpaceError_Message`: exact text for Need 6 GB, Free 12 GB, Dir `/var/lib/basalith/backups`.
- [ ] **Step 2: Run** `go test ./internal/backup/` — Expected: FAIL.
- [ ] **Step 3: Implement** the check in `runOpen`, before `dumpOne` for each database: need = last size + last size/5 (0 without a previous backup); skip when `free < need` or `(free-need)*100 < total*10` (integers, no float rounding). Measure once per database (earlier dumps consume space). Wire `Space` in cmd/basalith/main.go with gopsutil `disk.Usage`.
- [ ] **Step 4: Run** `go test ./internal/backup/ ./internal/cli/ ./cmd/basalith/` and `go vet ./...` — Expected: PASS. A skipped database makes `backup run` exit 1 and prints `backup of app failed: not enough disk space: ...` (check internal/cli/backup.go prints it; add a cli test if the wording reaches the user another way).
- [ ] **Step 5: Commit** `fix(backup): skip a backup that would fill the disk`

### Task 3: Two disk levels in doctor and alerts

**Files:**
- Modify: `internal/install/health.go` (`Thresholds`, `DoctorThresholds`, `AlertThresholds`, `checkDisk`)
- Modify: `internal/alerts/detect.go` (~100), `internal/alerts/plan.go` (`stageRank`, stage constants)
- Test: `internal/install/health_test.go`, `internal/alerts/detect_test.go`, `internal/alerts/plan_test.go`

**Interfaces:**
- Produces: `Thresholds.DiskWarnFreePercent float64` (20 in both threshold sets; turn the two literals into keyed literals). `checkDisk` returns, for 10 ≤ free < 20: `Status: Failed, Blocking: false`, Detail `"%.0f%% free on /var/lib: the disk is filling up"`, same Fix as the blocking case. Below 10: unchanged (blocking). `const StageDiskFilling = "disk-80"`, `StageDiskFull = "disk-90"` in plan.go, ranked 1 and 2 by `stageRank`.

- [ ] **Step 1: Write the failing tests**
  - health: free 25 → OK; free 15 → Failed, not blocking, exact detail; free 9 → Failed, blocking, existing detail. Doctor (internal/cli doctor test if one covers notes): 15 % free → exit 0 with "non-blocking note".
  - detect: blocking disk → `Problem{Key:"disk", Stage: StageDiskFull, Repeat: RemindEvery}`; non-blocking → `Problem{Key:"disk", Stage: StageDiskFilling, Repeat: 0}`.
  - plan sequence (Review Focus 4): 80 % → 1 "problem"; 25 h later still 80 % → nothing; 90 % → new "problem"; 25 h later → "reminder"; back to 80 % → nothing; below 80 % for `ResolveAfter` passes → "resolved".
- [ ] **Step 2: Run** `go test ./internal/install/ ./internal/alerts/` — Expected: FAIL.
- [ ] **Step 3: Implement.** Check every caller that treats a disk failure as blocking (upgrade's `failedBlocking`, install preflight at internal/cli/install.go:384, TUI checks) still behaves the same for the blocking case and ignores the note.
- [ ] **Step 4: Run** `go test ./internal/install/ ./internal/alerts/ ./internal/cli/ ./internal/upgrade/ ./internal/tui/` — Expected: PASS (regenerate any golden that shows the disk line, and say which).
- [ ] **Step 5: Commit** `feat(alerts): warn once at 80% disk, remind daily at 90%`

### Task 4: Disk notice in the console bell

**Files:**
- Modify: `web/src/layout/notices.ts` (`NoticeKind`, `buildNotices`), `web/src/layout/useNotices.ts`, `web/src/layout/Shell.tsx:193`, `web/src/layout/Notifications.tsx` if a kind needs an icon
- Test: `web/src/layout/notices.test.ts`, `web/src/layout/useNotices.test.tsx`

**Interfaces:**
- Consumes: `ServerInfo.diskPercent: number | null` (web/src/api-types.ts), already loaded by `useServerInfo()` in Shell.
- Produces: `NoticeKind` gains `"disk"`; `buildNotices(r, backupsOff, now, diskPercent: number | null)`; `useNotices(backupsOff, diskPercent)`.

- [ ] **Step 1: Write the failing tests**
  - `Math.round(diskPercent)` ≥ 90 → notice `{kind:"disk", key:"disk", title:"Disk almost full", text:"<n>% of the disk is used. Backups stop when less than 10% is free. Free up space or grow the disk."}`.
  - 80–89 → `{kind:"disk", key:"disk", title:"Disk filling up", text:"<n>% of the disk is used. Free up space or grow the disk before it fills up."}`.
  - < 80 or null → no disk notice.
  - `to` points to the page that shows disk use (find the route of the Status/Health page in the router and use it); `actionable: true`.
  - Order: the disk notice comes before the update notices (most serious first) — or follow the existing ordering rule in notices.ts if there is one, and say which in the report.
- [ ] **Step 2: Run** `cd web && npx vitest run src/layout` — Expected: FAIL.
- [ ] **Step 3: Implement**, reusing an existing icon from the app's icon set for the kind (no emoji, no side stripe). The demo (web/src/demo) keeps working: if it serves `diskPercent`, leave its value below 80.
- [ ] **Step 4: Run** `cd web && npx vitest run && npm run lint && npx tsc --noEmit` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(console): show a disk notice in the bell`

### Task 5: Offer an alert channel at the end of the install

**Files:**
- Modify: `internal/install/install.go` (`Summary`), the run that fills `Summary` (steps.go/install.go), `internal/cli/install.go` (`printSummary`), `internal/tui/done.go` (`viewDone`)
- Test: `internal/cli/install_test.go`, `internal/tui/model_test.go` and goldens in `internal/tui/testdata/`

**Interfaces:**
- Produces: `Summary.AlertsOff bool` (true when the alerts module is off at the end of the run), `const install.AlertsOffer = "Get told when something breaks: sudo basalith alerts configure telegram (or discord), then sudo basalith module enable alerts."`

- [ ] **Step 1: Write the failing tests:** text summary and TUI done view end with the `AlertsOffer` line when `AlertsOff`; absent when the alerts module is on. Nothing is asked: it is one printed line, so `--yes` and the TUI flow are unchanged.
- [ ] **Step 2: Run** `go test ./internal/cli/ ./internal/tui/` — Expected: FAIL.
- [ ] **Step 3: Implement**; TUI line in the dim style of the neighbouring lines; regenerate the done goldens.
- [ ] **Step 4: Run** `go test ./internal/cli/ ./internal/tui/ ./internal/install/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(install): offer an alert channel at the end`

### Task 6: Docs and changelog

**Files:**
- Modify: `site/src/content/docs/docs/guides/backups-and-restore.md` (new subsection under "The automatic backups": order prune → check → dump, the 10 % rule and the message, low priority, what to do), `site/src/content/docs/docs/guides/alerts.md` ("What triggers an alert": 80 % once, 90 % daily), `site/src/content/docs/docs/getting-started/quickstart.md` if it quotes the end-of-install output, `CHANGELOG.md` `[Unreleased]` (`### Added`: disk notice, 80 % warning, alert offer; `### Changed`: backups prune first, skip when the disk would fill, low priority).
- Grep the docs for "10% free", "disk" claims and fix any that the code now contradicts. Do not edit `reference/cli.md` by hand.

- [ ] **Step 1:** Write the docs; English, plain, no emoji.
- [ ] **Step 2: Run** `cd site && npm run check && npm test && npm run build`, `go test -short ./...`, `cd web && npx vitest run` — Expected: PASS.
- [ ] **Step 3: Commit** `docs: backups protect the disk, two disk levels`
