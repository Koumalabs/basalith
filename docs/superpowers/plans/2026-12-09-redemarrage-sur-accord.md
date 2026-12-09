# No machine restart without consent — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The nightly updates never restart the server unless the user turned on a new "automatic restart" option, off by default; otherwise Basalith only warns.

**Architecture:** A new setting `BASALITH_UPDATES_REBOOT` (on/off, default off) in `/etc/basalith/basalith.conf`, parsed by `internal/config`. `updates.apply` reads it again right before step 2 (restart) and skips the restart when off. The installer sets it (flag or TUI question), a visible CLI subcommand changes it afterwards, the console only displays it. The existing warnings (doctor, status, alert `updates:reboot`, console notice `restart`) stay as they are.

**Tech Stack:** Go (cobra, bubbletea TUI), React + TypeScript console (vitest), Starlight docs.

**Spec:** `docs/superpowers/specs/2026-12-09-redemarrage-et-disque-design.md` (chantier 1 only).

## Global Constraints

- Default: **off**, for new installs and for servers already installed (the key absent means off).
- `Settings.Put` writes `BASALITH_UPDATES_REBOOT` only when it is `on` and deletes it otherwise: an older binary (v0.2.0) refuses an unknown key, and a rollback must be able to read the file (same rule as `BASALITH_UPDATES_NETWORK`).
- Any value other than `on` or `off` is a settings error (`BASALITH_UPDATES_REBOOT must be on or off`), and an unreadable settings file never leads to a restart (fail closed).
- All the existing safeguards of `reboot()` stay unchanged (minimum uptime, once a day, no loop, `stillOn`).
- The console never changes the option: it shows the state and the command to copy.
- User-facing text in English, like the rest of the interface. No emoji.
- Command: `sudo basalith updates auto-reboot [on|off]`.

## Review Focus

- A typo in the file (`BASALITH_UPDATES_REBOOT=yes`): no restart, doctor reports the setting error. Test in Task 1 and Task 2.
- The option turned off between the evening check and the night: read again right before the restart, no restart. Test in Task 2.
- The `updates` module off but the option on: no restart, no Basalith update (module wins). Test in Task 2.
- `install --yes` (text mode, stdin is the password): no question, option off unless `--auto-reboot`. Test in Task 4.
- Re-running `install` on a server where the user turned the option on: the value is kept (no flag, no question reset). Test in Task 4.

---

### Task 1: The setting

**Files:**
- Modify: `internal/config/settings.go` (keys around l.33, `Settings` around l.84, `DefaultSettings` l.94, parsing near l.181, `Put` l.425-470)
- Modify: `internal/config/env.go:180` (list of known keys)
- Test: `internal/config/settings_test.go`

**Interfaces:**
- Produces: `config.KeyUpdatesReboot = "BASALITH_UPDATES_REBOOT"`; field `Settings.UpdatesReboot bool` (default `false`).

- [ ] **Step 1: Write the failing tests** `TestSettings_UpdatesReboot`:
  - no key → `UpdatesReboot == false`;
  - `on` → `true`; `off` → `false`;
  - `yes` → error containing `BASALITH_UPDATES_REBOOT must be on or off`;
  - `Put` with `UpdatesReboot=true` writes `vals["BASALITH_UPDATES_REBOOT"] == "on"`; with `false`, the key is absent from `vals` even if it was there before.
- [ ] **Step 2: Run** `go test ./internal/config/ -run TestSettings_UpdatesReboot` — expected FAIL (undefined key).
- [ ] **Step 3: Implement** the key, the field, the on/off parsing (same shape as `KeyUpdatesNetwork`), the entry in the `Put` default-or-delete table (default `"off"`), and the key in the known-keys list of `env.go`. Check whether `Digest` must include it (it must change when the setting changes).
- [ ] **Step 4: Run** `go test ./internal/config/` — expected PASS.
- [ ] **Step 5: Commit** `feat(config): BASALITH_UPDATES_REBOOT, off by default`.

### Task 2: The nightly restart obeys the option

**Files:**
- Modify: `internal/updates/apply.go` (`ApplyDeps` near l.100, `reboot()` l.480)
- Modify: `cmd/basalith/updates.go` (`updatesApplyDeps`)
- Test: `internal/updates/apply_test.go`, `cmd/basalith/updates_test.go` if it exists for the wiring

**Interfaces:**
- Consumes: `config.Settings.UpdatesReboot` (Task 1).
- Produces: `ApplyDeps.AutoReboot func() (bool, error)` — read right before the restart; `nil` or an error means off.

- [ ] **Step 1: Write the failing tests** in `apply_test.go`, reusing the existing fixtures that reach a restart (reboot required, uptime above `MinUptime`, versions readable):
  - `TestApply_NoRestartWhenAutoRebootOff`: `AutoReboot` returns `false` → `Reboot` never called; no attempt `ResultRebooted` nor `ResultBlocked` recorded for the restart; the output says the automatic restart is off and gives `sudo reboot`.
  - `TestApply_NoRestartWhenAutoRebootUnreadable`: returns an error → same as off, output mentions the settings.
  - `TestApply_RestartWhenAutoRebootOn`: returns `true` → behaves exactly as today (`Reboot` called once, `ResultRebooted`).
  - `TestApply_AutoRebootTurnedOffBeforeRestart`: `true` at the start of the night, `false` at the second call → no restart (read again just before).
  - `TestApply_ModuleOffAutoRebootOn`: updates module off → no restart.
- [ ] **Step 2: Run** `go test ./internal/updates/ -run 'TestApply_.*AutoReboot|TestApply_ModuleOffAutoRebootOn'` — expected FAIL.
- [ ] **Step 3: Implement** the field and its check in `reboot()`, after `rb.Required` is confirmed and before the uptime check, so that no attempt is recorded when off (the existing alert `updates:reboot`, after 24 h, already tells the user). Message, one line: `Restart requested by Ubuntu (<packages>): automatic restart is off. Restart when you can: sudo reboot.` Wire it in `cmd/basalith/updates.go` from `readSettings(files)` (`s.UpdatesReboot`). Update the existing restart tests so they pass `AutoReboot` returning `true`.
- [ ] **Step 4: Run** `go test ./internal/updates/ ./cmd/basalith/` — expected PASS.
- [ ] **Step 5: Commit** `fix(updates): no server restart unless automatic restart is on`.

### Task 3: Module text and warnings say the truth

**Files:**
- Modify: `internal/modules/modules.go:153`
- Modify: `internal/install/updates.go:121-135` (doctor/status line of a pending restart)
- Test: `internal/modules/modules_test.go`, `internal/install/updates_test.go` (or the test that covers `updates.go`)

- [ ] **Step 1: Write the failing tests**:
  - `DescribeAt(Updates, "04:00").WhenOn == "installs Basalith security updates by itself every night at 04:00; never restarts the server unless you allow it"`, and contains no `reboots if Ubuntu`.
  - the pending-restart fix line of doctor ends with the hint `(automatic restart is off: sudo basalith updates auto-reboot on to allow it)` when the option is off, and keeps today's text when on.
- [ ] **Step 2: Run** the two tests — expected FAIL.
- [ ] **Step 3: Implement** the new texts; the doctor side reads `UpdatesReboot` from the settings it already has (`d.Config` or equivalent).
- [ ] **Step 4: Run** `go test ./internal/modules/ ./internal/install/` — expected PASS (update any golden text the change breaks, e.g. `internal/install/testdata`).
- [ ] **Step 5: Commit** `fix(updates): module and doctor texts tell that restarts need consent`.

### Task 4: The installer asks, flags decide

**Files:**
- Modify: `internal/cli/install.go` (flags near l.59-102)
- Modify: `internal/install/install.go` (settings from the input; keep the existing value on re-install, like `KeyUpdatesNetwork` at l.474)
- Modify: `internal/tui/model.go`, `internal/tui/prepare.go`, `internal/tui/done.go` (question and summary line)
- Test: `internal/cli/install_test.go`, `internal/install/install_test.go`, `internal/tui/model_test.go`

**Interfaces:**
- Consumes: `Settings.UpdatesReboot` (Task 1).
- Produces: flags `--auto-reboot` and `--no-auto-reboot` (mutually exclusive, error `Choose --auto-reboot or --no-auto-reboot, not both.`); install input field `AutoReboot *bool` (nil: keep the existing value, or off on a new install).

- [ ] **Step 1: Write the failing tests**:
  - CLI: both flags → that error; `--auto-reboot` → input `AutoReboot` points to `true`.
  - install: new install without choice → `UpdatesReboot=false`; re-install over a file with `BASALITH_UPDATES_REBOOT=on` and no choice → stays `true`; `--no-auto-reboot` over it → `false`.
  - TUI: new install with the updates module on and no flag shows the question `Restart the server by itself at night when Ubuntu asks for it?` with **No** selected by default; with a flag, or with the updates module off, or on a re-install, no question. The final summary has the line `Automatic restart  off · Basalith tells you when Ubuntu asks for one` (or `on · at night, after the security updates`).
  - `--yes` mode: no question asked, option off unless `--auto-reboot`.
- [ ] **Step 2: Run** `go test ./internal/cli/ ./internal/install/ ./internal/tui/` — expected FAIL on the new tests.
- [ ] **Step 3: Implement**, following the `--tailscale` / `--no-tailscale` / `askTailscale` pattern end to end.
- [ ] **Step 4: Run** the same packages — expected PASS.
- [ ] **Step 5: Commit** `feat(install): ask before allowing automatic restarts`.

### Task 5: `basalith updates auto-reboot`

**Files:**
- Modify: `internal/cli/updates.go` (the `updates` group becomes visible with Short `Automatic updates settings`; `check` and `apply` stay hidden)
- Create: the subcommand in `internal/cli/updates_reboot.go`
- Test: `internal/cli/updates_reboot_test.go`
- Regenerate: `site/src/content/docs/docs/reference/cli.md` with `UPDATE_CLI_DOC=1 go test ./internal/clidoc/`

**Interfaces:**
- Consumes: `config.KeyUpdatesReboot`; the way `pool set` reads and writes `basalith.conf` under the common lock (`takeLock`) — reuse it, do not write a second file writer.

- [ ] **Step 1: Write the failing tests** `TestUpdatesAutoReboot`:
  - not root → exit 1 with the usual root message;
  - no argument → prints `Automatic restart: off` (or `on`), changes nothing;
  - `on` → file has `BASALITH_UPDATES_REBOOT=on`, prints `Automatic restart: on. The server restarts at night, after the security updates, when Ubuntu asks for it.`;
  - `off` → key removed from the file, prints `Automatic restart: off. Basalith tells you when Ubuntu asks for a restart.`;
  - `maybe` → exit 1, `Use on or off.`;
  - the lock is taken (a held lock → the usual "busy" refusal).
- [ ] **Step 2: Run** `go test ./internal/cli/ -run TestUpdatesAutoReboot` — expected FAIL.
- [ ] **Step 3: Implement**. No unit restart is needed: `updates apply` reads the file each night.
- [ ] **Step 4: Run** `go test ./internal/cli/ ./internal/clidoc/` after regenerating the CLI doc — expected PASS, and `cli.md` lists `basalith updates auto-reboot` without `check`/`apply`.
- [ ] **Step 5: Commit** `feat(cli): basalith updates auto-reboot on|off`.

### Task 6: The console shows it, read-only

**Files:**
- Modify: `internal/api/updates.go:32` (`UpdatesSettings.AutoReboot bool`, JSON `autoReboot`), `internal/console/run.go:227`
- Modify: `web/src/pages/server/UpdatesPage.tsx` (and its parse helper / types)
- Test: `internal/api/updates_test.go`, `web/src/pages/server/UpdatesPage.test.tsx`

- [ ] **Step 1: Write the failing tests**: API returns `autoReboot`; the Updates page shows a row `Automatic restart` with `Off` and the command `sudo basalith updates auto-reboot on` in a copy block (existing `CommandBlock`), or `On` and `sudo basalith updates auto-reboot off`; there is no toggle, button or form control for it.
- [ ] **Step 2: Run** `go test ./internal/api/` and `cd web && npx vitest run src/pages/server/UpdatesPage.test.tsx` — expected FAIL.
- [ ] **Step 3: Implement**, matching the density and styles of the existing rows of the page; no coloured side stripe.
- [ ] **Step 4: Run** the same — expected PASS; then `cd web && npm run lint && npx tsc --noEmit`.
- [ ] **Step 5: Commit** `feat(console): show the automatic restart setting`.

### Task 7: Docs and changelog

**Files:**
- Modify: `site/src/content/docs/docs/guides/updates.md` (what it does, the safeguards, "Turn the automatic installation off" — add "Allow automatic restarts")
- Modify: `CHANGELOG.md` (`[Unreleased]`)
- Modify: the demo if it mirrors the Updates settings (`grep -rn "UpdatesSettings\|updates/settings" web/src/demo`)

- [ ] **Step 1:** Update the guide: restarts happen only with `sudo basalith updates auto-reboot on` (or `--auto-reboot` at install); otherwise Basalith warns in the console, doctor, status and alerts. Remove every sentence that says it restarts by itself.
- [ ] **Step 2:** CHANGELOG `### Changed`: "The nightly updates no longer restart the server when Ubuntu asks for it, unless you allow it (`sudo basalith updates auto-reboot on`, or `--auto-reboot` at installation). Servers already installed switch to off." `### Good to know`: going back to v0.2.0 brings back its automatic restart; with the option on, v0.2.0 refuses the unknown key until you run `sudo basalith updates auto-reboot off` first.
- [ ] **Step 3: Run** `cd site && npm run check && npm test && npm run build`, `cd web && npm test`, and `go test ./...` (long packages: `go test -short ./...` locally, the full suite runs in CI) — expected PASS.
- [ ] **Step 4: Commit** `docs: restarts need consent`.
