# Leave the user's server as it was: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Basalith installs next to an existing Postgres, Docker or fail2ban without refusing, breaking `apt`, or advising a destructive command, and leaves a clear, bounded footprint.

**Architecture:** Postgres's host uid becomes a resolved value (existing `basalith-postgres` account, else 999 if free, else a free system uid) passed to the container with `--user` only when it is not 999. Install state records what Basalith itself installed (per file, per package) and the memory base. Every user-facing fix text is reviewed for destructive advice.

**Tech Stack:** Go (internal/units, hostcheck, pgsetup, install, uninstall, guard, status, upgrade, firewall, config), apt/deb822, Docker, systemd; Astro docs.

**Spec:** docs/superpowers/specs/2026-12-11-ne-rien-abimer-design.md (French; section "Choix faits après la relecture du constructeur" is binding).

## Global Constraints

- User texts in English, plain, no emoji. Every fix text shown in the console stays listed in `internal/install/testdata/fix-commands.json` (TestFixCommands_TableMatchesSource).
- basalith.conf written only by `Settings.Put` under the common lock; a default value is never written; the digest (`Settings.Digest()`) of existing servers does not change.
- A server installed by v0.2.0 that updates sees no behaviour change: same Postgres uid (999), same container arguments (no recreation, no Postgres restart), same memory, same ports — except texts and port 80 in IP mode (Task 5).
- Never touch a file or package Basalith did not put there. Never print a command that removes something Basalith does not know it installed (`userdel`, `apt-get purge/remove`, `docker image prune`, `rm`).
- `apt` is never left broken: after Basalith writes an apt source, `apt-get update` must succeed or Basalith removes what it wrote.
- `go test ./internal/install/` takes ~4 min: `-timeout 9m`; do not run internal/engine (~8 min) alongside it.

## Review Focus

1. Ubuntu with `docker.io` installed (dnsmasq holds uid 999): install succeeds, Postgres runs as another uid, data files owned by `basalith-postgres`, never by dnsmasq. Test in Task 1.
2. `uninstall --keep-data` then reinstall on that server: the same uid is found from the kept account; Postgres starts on the kept data. Test in Task 1.
3. A server with `/etc/apt/sources.list.d/docker.list` (`signed-by=/etc/apt/keyrings/docker.gpg`) but `docker` not working: Basalith writes no second source; `apt-get update` still works. Test in Task 3.
4. v0.2.0 server updating: container args byte-identical, Tune input identical (total RAM), digest identical. Test in Tasks 1 and 4.
5. IP-mode server where the user's nginx listens on 80 and Basalith's rules opened 80: after update, 80 stays open (moved to kept ports), never closed. Test in Task 5.

---

### Task 1: Postgres uid that never steals another account

**Files:**
- Modify: `internal/units/users.go` (`reservePostgresUID` → resolve), `internal/hostcheck/conflicts.go` (`postgresUIDHeld` refusal removed), `internal/pgsetup/container.go` (`RunArgs`, `Ensure`), `internal/status/trim.go` (`trimOwner`), `internal/install/steps.go` (callers), every other user of `units.PostgresUID` (grep), `internal/upgrade/upgrade.go` (downgrade guard)
- Test: matching `_test.go`

**Interfaces:**
- Produces:
  - `func units.PostgresAccountUID(ctx context.Context, r system.Runner) (uid, gid int, err error)` — `basalith-postgres` exists → its uid/gid; else creates it with uid/gid 999 if 999 is free, else as a system account with a free uid (`useradd --system --no-create-home --shell /usr/sbin/nologin`, let the system choose, then read it back). Never `userdel`, never refuses because 999 is taken.
  - `EnsureUsers` returns the Postgres uid/gid too (extend the signature; update callers).
  - `pgsetup.RunArgs(confPath, dataDir, envFile string, shmMB, port, uid, gid int) []string` — adds `--user <uid>:<gid>` only when `uid != 999`; with 999 the slice is byte-identical to today.
  - `pgsetup.Ensure` detects a running container whose `--user` differs from the wanted uid and recreates it (only possible on new installs).
  - All `chown`/ownership checks that used 999 use the resolved uid (trim owner, data dir creation, backups/restore if any — grep `PostgresUID`, `999`, `postgres:postgres`).
  - `const upgrade.MinVersionCustomPostgresUID = "0.3.0"` (the next release; the release task updates it if the number differs); a downgrade below it is refused when `basalith-postgres` uid ≠ 999, message: `"This server's Postgres runs with a user id other than 999, which versions before 0.3.0 cannot start. Stay on this version."`.
- [ ] **Step 1: Failing tests:** uid free → 999, RunArgs identical to the current golden; uid 999 held by `dnsmasq` → account created with system-chosen uid (fake `useradd` + `id -u`), RunArgs contains `--user 998:998`, no conflict reported by hostcheck, no text contains `userdel`; account already exists with uid 997 (keep-data reinstall) → 997 reused (Review Focus 2); trim uses the resolved owner; downgrade guard refuses with the exact text and allows when uid is 999 (Review Focus 1, 4).
- [ ] **Step 2: Run** `go test ./internal/units/ ./internal/hostcheck/ ./internal/pgsetup/ ./internal/status/ ./internal/upgrade/` — FAIL.
- [ ] **Step 3: Implement.** The postgres image accepts an arbitrary `--user` when the data dir is owned by it; make sure the socket dir/run dir the container needs is writable (test the args; verify with a Docker test if the repo already runs Docker-backed pgsetup tests).
- [ ] **Step 4: Run** the same plus `go test -timeout 9m ./internal/install/` — PASS.
- [ ] **Step 5: Commit** `fix(install): run Postgres under a free user id instead of refusing`

### Task 2: Living next to an apt Postgres

**Files:**
- Modify: `internal/hostcheck/conflicts.go` (`existingPostgres` no longer a conflict), `internal/install/checks.go` (port check), `internal/cli/install.go` (question/flag), `internal/tui/prepare.go`
- Test: matching tests and TUI goldens

**Interfaces:**
- Produces: install refuses only when Basalith's Postgres port is taken on 127.0.0.1 or 0.0.0.0. Text mode asks `"Port 5432 is used by <program>. Postgres port for Basalith [5433]:"` (suggest the next free port); TUI shows the same as an input; `--yes` / non-interactive refuses with cause `"Port 5432 is used by <program>."` and fix `"Choose another port: sudo basalith install --postgres-port 5433"` (use the existing flag name if one exists; otherwise add `--postgres-port`). A found apt Postgres gives an info line `"A Postgres installed with apt is on port 5432: Basalith uses port 5433."`. The `apt-get purge 'postgresql*'` text is gone.
- [ ] **Step 1: Failing tests:** postgresql-16 installed, port free (Basalith set to 5433) → no refusal; port 5432 taken by postgres + Basalith default 5432 → interactive asks, `--yes` refuses with exact texts; no text anywhere contains `purge`.
- [ ] **Step 2–4:** `go test ./internal/hostcheck/ ./internal/cli/ ./internal/tui/ && go test -timeout 9m ./internal/install/` — FAIL then PASS.
- [ ] **Step 5: Commit** `fix(install): install next to an existing Postgres instead of asking to purge it`

### Task 3: Docker's apt source never breaks apt

**Files:**
- Modify: `internal/units/docker.go`, `internal/install/state.go` (record), `internal/install/steps.go` (caller)
- Test: `internal/units/docker_test.go`, install state test

**Interfaces:**
- Produces:
  - `type units.DockerReport struct{ Status string; Packages []string; WroteSource, WroteKey bool }`; `EnsureDocker(ctx, r, f, osID, codename) (DockerReport, error)` (Status keeps today's strings).
  - Existing source detection: any `.list`/`.sources` in `/etc/apt/sources.list.d` or `/etc/apt/sources.list` mentioning `download.docker.com` → write nothing, use it.
  - Key: `/etc/apt/keyrings/docker.asc` already present → never rewritten nor removed; right fingerprint → reused (`WroteKey=false`); wrong → stop with cause `"/etc/apt/keyrings/docker.asc exists and is not Docker's signing key."`, fix `"Check that file, then run sudo basalith install again."`.
  - After writing a source: `apt-get update` fails → remove what Basalith wrote (source, key if WroteKey) and stop; also on install failure after writing.
  - Distro `docker.io`/`containerd`/`runc` installed while `docker` does not work → no install over it, nothing removed; cause `"Docker from your distribution is installed but not running."` fix `"Start it (sudo systemctl start docker) or fix it, then run sudo basalith install again."`.
  - Docker too old: the `apt-get remove docker.io … containerd runc` text replaced by cause `"Docker <found> is installed; Basalith needs version 24 or later."` fix `"Update Docker with your package manager, then run sudo basalith install again."`.
  - `State.Installed *Installed` (json `installed,omitempty`) with `type Installed struct{ DockerPackages []string; DockerSource, DockerKey bool; Packages []string; MemoryBase uint64 }` — Packages and MemoryBase are filled by Tasks 4 and 7; existing states have nil (unknown). The docker.io fallback records `docker.io` in DockerPackages.
- [ ] **Step 1: Failing tests:** Review Focus 3 (docker.list with another signed-by → no write, apt-get update called, install proceeds); key present right → reused, not recorded; key wrong → stop, untouched; apt-get update fails after write → source and key removed; distro docker.io not running → stop, no remove/purge command run or printed; report recorded in state.
- [ ] **Step 2–4:** `go test ./internal/units/ && go test -timeout 9m ./internal/install/` — FAIL then PASS.
- [ ] **Step 5: Commit** `fix(install): reuse an existing Docker apt source, never leave apt broken`

### Task 4: Postgres memory from what is free

**Files:**
- Modify: `internal/install/install.go` (`ram` → memory base), `internal/install/steps.go` (~874 Tune, ~1265 cache), `internal/install/pool.go` (~135), `internal/config/settings.go` (new key), installer summary texts
- Test: matching tests

**Interfaces:**
- Consumes: `State.Installed.MemoryBase` (Task 3).
- Produces:
  - `config.KeyPostgresMemory = "BASALITH_POSTGRES_MEMORY"`, `Settings.PostgresMemory int64` (bytes; 0 = unset; accepts `512M`, `2G`; minimum 256M; written only when set).
  - `func (i *Installer) memoryBase(st State, set config.Settings) (uint64, error)`: setting set → it; `st.Installed.MemoryBase > 0` → it; state has no Installed (existing server) → total RAM (today); first install → total RAM if MemAvailable ≥ 80 % of total, else max(MemAvailable, 512 MiB), recorded in state.
  - Tune, pool re-tune and `CacheMaxMemoryFor` all use the base.
  - Installer summary shows both amounts: `"Postgres memory: 1.0 GB (shared buffers), cache: 410 MB"` style, reusing existing Summary formatting.
- [ ] **Step 1: Failing tests:** existing state (no Installed) → Tune input == total RAM, cache == today, digest unchanged (Review Focus 4); first install with 8 GB total / 2 GB available → base 2 GB recorded, shared_buffers 512 MB, cache 10 % of 2 GB; dedicated machine → total; setting `2G` → base 2 GB; setting invalid → refused with a clear message.
- [ ] **Step 2–4:** `go test ./internal/config/ ./internal/pgsetup/ && go test -timeout 9m ./internal/install/` — FAIL then PASS.
- [ ] **Step 5: Commit** `fix(install): size Postgres and the cache from the memory left free`

### Task 5: Port 80 closed in IP mode, without closing the user's site

**Files:**
- Modify: `internal/install/steps.go` (~246 CloseHTTP), `internal/install/module.go` (~274), `internal/ports/ports.go` (`SpecOf` CloseHTTP), `internal/install/health.go` (port 80 check ~1209/1281), `internal/install/checks.go`
- Test: matching tests

**Interfaces:**
- Produces: `CloseHTTP = !certificate || IsIPHost(publicHost)` everywhere it is computed (one helper `install.closesHTTP(settings) bool` shared, and the same rule in `ports.SpecOf`). Doctor never reports a foreign program on 80 in IP mode and the `port80Fix` "Free port 80" text is never shown when Basalith does not need 80. Update of an IP-mode server already filtering: if a non-Basalith program listens publicly on 80/tcp at that moment, 80 is added to the kept TCP ports (`ExtraPorts`, via `Settings.Put` under the lock, logged) before the rules lose it — never closed under a running site.
- [ ] **Step 1: Failing tests:** IP mode fresh → no 80 in rules; domain mode → 80 as today; Review Focus 5 (nginx on 0.0.0.0:80, IP mode, firewall.json present → after Reconcile 80 in ExtraPorts and in rules); IP mode, nothing on 80 → 80 gone; doctor IP mode + nginx on 80 → no failure.
- [ ] **Step 2–4:** `go test ./internal/ports/ ./internal/firewall/ && go test -timeout 9m ./internal/install/` — FAIL then PASS.
- [ ] **Step 5: Commit** `fix(firewall): no port 80 without a domain, keep a site already on it`

### Task 6: Advice that never breaks anything

**Files:**
- Modify: `internal/install/health.go` (disk fix ~1865, `sudo rm` ~750, ports "stop it" ~1379), `internal/uninstall/uninstall.go` (~1224 Docker advice), any other text found by grep; `internal/install/testdata/fix-commands.json`; web fix parser tests if a command shape changes
- Test: `internal/install/health_test.go`, `internal/uninstall/uninstall_test.go`, a repo-wide guard test

**Interfaces:**
- Consumes: `State.Installed` (Task 3) for the uninstall Docker line.
- Produces:
  - Disk fix: no `docker image prune`; use a Basalith command or exact Basalith image names; `journalctl --vacuum-size` kept only with the words "for the whole system journal".
  - Ports text: `"Find the program with sudo ss -ltnup. If you do not need it reachable from the Internet, close its port: sudo basalith firewall close <port>."` (no "stop it").
  - `sudo rm` text replaced by a precise path list or a Basalith command.
  - Uninstall Docker line: Installed.DockerPackages non-empty → `"Basalith installed Docker. To remove it: sudo apt-get purge <exact packages>"`; Installed present and empty → `"Docker was already there before Basalith: left as is."`; Installed nil → `"Docker stays installed. If you installed it only for Basalith, you can remove it with your package manager."`.
  - `TestNoDestructiveAdvice`: scans user-facing strings (fix-commands.json plus the Go string literals in internal/install, uninstall, hostcheck, units, guard, cli) for `userdel`, `apt-get purge`, `apt-get remove`, `docker image prune`, `docker system prune`, `rm -rf`, `sudo rm`; allowed only in the exact uninstall line conditioned on Installed.DockerPackages (allow-list with reason).
- [ ] **Step 1–4:** failing tests for each text and the guard; `go test ./internal/uninstall/ ./internal/cli/ && go test -timeout 9m ./internal/install/`, `cd web && npx vitest run src/pages/server` — FAIL then PASS.
- [ ] **Step 5: Commit** `fix: no advice that removes what Basalith did not install`

### Task 7: Bounded files and a clear footprint

**Files:**
- Modify: `internal/status/trim.go` + `cmd/basalith/main.go` trim (pgbouncer.log), `internal/guard/fail2ban.go` (`Ensure` returns installed packages), `internal/install/steps.go` (record), `internal/uninstall/uninstall.go` (leftover list, Docker source/key), `internal/poolersetup/container.go` or upgrade (old Postgres/Valkey images)
- Test: matching tests

**Interfaces:**
- Consumes: `State.Installed` (Task 3).
- Produces:
  - `/var/lib/basalith/logs/pgbouncer.log` capped at 50 MiB by the existing trim timer, keeping the last 50 MiB (cut at a line boundary).
  - `guard.Ensure(ctx, r, f, poolerPort) ([]string, error)` returns the packages it installed; recorded in `Installed.Packages`.
  - Uninstall ends with a "Left on this server" list, one line each: Docker (Task 6 line), Docker apt source and key (`"kept: Docker needs them for its updates"` when present; never removed while Docker stays), packages Basalith installed (`"fail2ban, python3-systemd: installed by Basalith. To remove: sudo apt-get purge fail2ban python3-systemd"` only for recorded ones; unknown → listed without a command), kept data when `--keep-data`. Add the exact purge line to the Task 6 allow-list.
  - On update, Basalith's old Postgres and Valkey images no longer used by any container are removed (same rule as `pruneImages` for PgBouncer: keep current and previous; never an image used by a non-Basalith container).
- [ ] **Step 1–4:** failing tests: 60 MiB log → 50 MiB tail; Ensure records only missing packages; uninstall list for recorded / unknown cases; old images pruned, image used by another container kept. `go test ./internal/status/ ./internal/guard/ ./internal/uninstall/ ./internal/poolersetup/ ./internal/upgrade/ ./cmd/basalith/ && go test -timeout 9m ./internal/install/` — FAIL then PASS.
- [ ] **Step 5: Commit** `fix: cap the pooler log, say what stays after uninstall`

### Task 8: Docs and changelog

**Files:** site docs (installation requirements: apt Postgres and uid 999 no longer refused; memory and `BASALITH_POSTGRES_MEMORY`; port 80 in IP mode; uninstall "what stays"; troubleshooting texts changed), `CHANGELOG.md` `[Unreleased]` (Fixed / Changed / Good to know: rollback below 0.3.0 refused when Postgres uid ≠ 999). Quote messages exactly as in the code. Do not edit `reference/cli.md` by hand (regenerate if a flag was added).

- [ ] **Step 1:** Write.
- [ ] **Step 2: Run** `cd site && npm run check && npm test && npm run build`, `go test -short ./...`, `cd web && npx vitest run` — PASS.
- [ ] **Step 3: Commit** `docs: Basalith leaves the rest of the server alone`
