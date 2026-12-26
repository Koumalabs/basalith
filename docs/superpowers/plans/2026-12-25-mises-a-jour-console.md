# Updates From the Console Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** one button on the Updates page installs the latest signed Basalith release, and with it its Postgres, PgBouncer and Valkey, without restarting the server and without emptying the cache.

**Architecture:** the console drops a request naming the version it shows; a root `.path` unit runs `basalith updates request`, which checks it against the state root itself verified, then runs the same `upgrade.Run` as the nightly update. A second signed file, `components.json`, says which images a release changes. `cachesetup.Ensure` copies the keys out of Valkey before it replaces the container and loads them back.

**Tech Stack:** Go, systemd (`.path` + oneshot), Docker, Valkey 9, React + Tailwind, Astro docs, Lima VM for the final proof.

**Spec:** `docs/superpowers/specs/2026-12-25-mises-a-jour-console-design.md`

## Global Constraints

- This path never restarts the server, even with `/var/run/reboot-required` and `BASALITH_UPDATES_REBOOT=on`.
- `release.json` keeps its exact fields: v0.2.0 refuses the whole file on an unknown one.
- `components.json` is read leniently; missing or bad, the version is still offered and its components are "unknown".
- Same image never means "does not restart": the console says `no new version`, never "unchanged".
- Requests: strict JSON, 2 minutes at most, unknown fields refused; never `--allow-unhealthy` nor `--allow-downgrade`.
- A console attempt never consumes the nightly one.
- Cache: 30 s to copy, 15 s to load, otherwise an empty cache. The cache never fails an update because of its copy.
- The copy is 0600 in a 0700 folder of `basalith-valkey`, erased in every case. The admin password is in no argument and no log.
- Console text, code, comments and docs in English. No emoji, no coloured side stroke, one strong point per screen.

## Review Focus

1. Console and nightly update at the same moment: one runs, the other changes nothing and loses no history (Task 6).
2. The server loses power during an update started from the console: the page says so and gives the command, instead of waiting forever (Tasks 5, 7, 8).
3. The page stays open while the console, then Postgres, restart: no error, no login screen, no request loop (Task 8).
4. A Valkey that no longer answers, is empty, or whose disk is full, at the time of the copy (Task 3).
5. Basalith stops between the copy and its removal: the next run erases the old copy before starting Valkey (Task 3).

---

### Task 1: `components.json`

**Files:** Create `internal/release/components.go`, `internal/components/components.go`, tests; Modify `internal/release/fetch.go`, `internal/release/manifest.go`, `internal/release/releasetest/server.go`, `deploy/release/manifest/main.go`, `deploy/release/prepare.sh`, `.goreleaser.yaml`, `.github/workflows/release.yml`

**Interfaces — Produces:**
```go
type Component struct { Version, Image string }        // json version, image
type Components map[string]Component                    // "postgres", "pgbouncer", "valkey"
func ParseComponents(raw []byte, signedVersion string) (Components, error)
func (f Fetcher) LatestWithComponents(ctx context.Context) (Manifest, Components, error) // Latest = this, without the components
func components.Embedded() release.Components           // the binary in place
func poolersetup.Version() string                       // read from the embedded Dockerfile
```

- [ ] Test `TestParseComponents`: `{"version":"v1.2.3","components":{…}}` gives the three; an unknown field and an unknown component are ignored; an entry with a bad version or image is dropped alone; another `version`, invalid JSON or no `components` is an error.
- [ ] Test `TestLatestWithComponents`: present; absent from `checksums.txt` (no request for it); wrong checksum; invalid. In the last three, the manifest is returned with nil components and no error.
- [ ] Test `TestManifest_V020Fields`: the `release.json` written by the manifest command decodes with `DisallowUnknownFields` into a frozen copy of v0.2.0's struct.
- [ ] The manifest command writes both files (`-components build/release/components.json`), read back by both parsers. Identities: `pgsetup.ImageDigest`, `poolersetup.ImageTag()`, `cachesetup.Image`. `readPgBouncer` moves to `poolersetup.Version`, used by both.
- [ ] Add the file to `checksum.extra_files`, `release.extra_files`, and the two loops of `release.yml`.
- [ ] `go test ./internal/release/... ./internal/components ./internal/poolersetup ./deploy/release/... -short`, `deploy/release/prepare.sh "" true`, commit.

### Task 2: What a version changes, in the state file

**Files:** Modify `internal/updates/{check,state,sanitize,attempts,apply}.go`, `internal/alerts/updates.go`, `cmd/basalith/updates.go`; Create `internal/updates/changes.go`; tests

**Interfaces — Consumes:** Task 1. **Produces:**
```go
CheckDeps.Latest func(ctx) (release.Manifest, release.Components, error)
BasalithCheck.Components release.Components // json "components,omitempty", those of Latest
type Change struct { Name, Installed, Latest, Kind string } // Kind: "new" | "rebuilt" | "none" | "unknown"
func Changes(installed, latest release.Components, cacheOn bool) []Change // postgres, pgbouncer, valkey
Attempt.Source string // json "source,omitempty": SourceConsole = "console", empty for the night
Attempt.Cache string  // json "cache,omitempty": "kept" | "emptied"
```

- [ ] Test `TestChanges`: other version → `new`; same version, other image → `rebuilt`; same image → `none`; latest nil → `unknown`; Valkey absent when the module is off.
- [ ] Test: components are carried over a failed check only with their version; `Sanitized` drops a bad entry; a security version without components stays `Security`.
- [ ] Test `TestApply_ConsoleFailureDoesNotConsume`: history holds a failed console attempt of `v1.2.3`; the night still installs it.
- [ ] Alerts: `updates:failed`, `updates:blocked`, `updates:installed` and the reason of `updates:security` ignore console attempts (someone was looking at the page); a console install still lifts `updates:blocked`.
- [ ] `go test ./internal/updates ./internal/alerts ./cmd/basalith -short`, commit.

### Task 3: Keep the cache keys

**Files:** Create `internal/cachesetup/keys.go`, `internal/cachesetup/keys_test.go`, `internal/cachesetup/keys_integration_test.go`, `internal/cache/live.go`; Modify `internal/cachesetup/{config,container}.go`, `internal/install/{install,steps}.go`

**Interfaces — Produces:**
```go
type Result struct { Changed, Tuned bool; Keys, Why string; Downtime time.Duration } // Keys: "" | KeysKept "kept" | KeysEmptied "emptied"
func Ensure(ctx, r, f, c Config, adminPassword string) (Result, error)
const KeysFile = ACLDir + "/cache-keys.rdb"
// cache.Admin, and the Admin interface of cachesetup:
SetConfig(ctx, key, val string) error; Size(ctx) (keys, bytes int64, err error)
PauseWrites(ctx, d time.Duration) error; ResumeWrites(ctx) error
```

- [ ] Unit tests, with the fake runner and admin:
  - `maxmemory` or `maxclients` differ → `CONFIG SET`, no restart, `Tuned`; refused by Valkey → restart with copy.
  - new image → pause, `repl-diskless-sync-delay 0`, copy, stop, rm, run, load, erase, in that order; `Keys = kept`.
  - `tls-port` differs → copy then `docker restart`.
  - each of: Valkey not answering, not enough space (less than its memory + 1 GiB free), copy in error, copy past 30 s → writes resumed, file erased, container replaced, `emptied` with its reason.
  - container `restarting`/`exited`, or not ready 15 s after the start → file erased, `docker restart`, the normal 30 s wait begins there, `emptied`.
  - no key → no copy, `Keys = ""`. A file left by an interrupted run is erased before anything else.
  - the password is in no `Args` and every command carries it in `Secrets`.
- [ ] Implement. Copy: `docker exec -e VALKEYCLI_AUTH basalith-valkey sh -c 'umask 077; exec timeout 30 valkey-cli -s <Socket> --user basalith-admin --rdb <KeysFile>'`, value through `Cmd.Env`. Writes paused for 45 s, never resumed after a good copy: a write accepted after it would be lost. `valkey.conf` gains `dir <ACLDir>` and `dbfilename cache-keys.rdb`; golden file updated.
- [ ] Integration test on real containers: 50 000 keys with lifetimes, a reader during the copy that never fails, `Ensure` with a changed port → same number of keys, `TTL` within 60 s, file gone; the same with an unreadable copy → Valkey answers, empty.
- [ ] `go test ./internal/cachesetup ./internal/cache`, `go test ./internal/install -run Cache -short`, commit.

### Task 4: Say what happened, and where the update is

**Files:** Modify `internal/install/install.go`, `internal/install/steps.go`, `internal/upgrade/upgrade.go`, `internal/updates/apply.go`, `internal/cli/updates.go`; tests

**Interfaces — Consumes:** Task 3. **Produces:**
```go
Summary / upgrade.Report: CacheKeys string; CacheWhy string; CacheDowntime time.Duration // json cacheKeys, cacheWhy, cacheDowntime, omitempty
updates.Outcome: Cache string; CacheWhy string; CacheDowntime time.Duration
upgrade.Deps.OnStep func(step string) // StepDownload, StepBackup, StepInstall, StepVerify, StepRollback
```

- [ ] Test: `upgrade` prints `the cache was restarted: about 1 s of downtime, its keys were kept`, or `the cache was emptied: <reason>`; nothing when Valkey did not restart; an older candidate's report without these fields prints nothing.
- [ ] Test `TestRun_Steps`: `download, backup, install, verify` on success, then `rollback` on a failed apply. `verify` is seen on the line `CheckingLine` that `Apply` prints; a candidate that prints another text leaves `install`.
- [ ] `go test ./internal/upgrade ./internal/updates ./internal/cli ./internal/install -short`, commit.

### Task 5: The request and its result

**Files:** Create `internal/updates/install.go`, `internal/updates/install_test.go`

**Interfaces — Produces:**
```go
const RequestTempDir = "/run/basalith/updates"; RequestDir = RequestTempDir + "/requests"
const RunPath = "/var/lib/basalith/updates-install.json" // 0640 root:basalith
const MaxRequestSize = 1024; MaxRequestAge = 2 * time.Minute
type InstallRequest struct { ID string; At time.Time; Version string }
func ParseInstallRequest(raw []byte, now time.Time) (InstallRequest, error)
func CheckInstall(s State, installed, want string, network bool) error // nil: may be installed
type Run struct { ID, From, Version, State, Step, Message string; DowntimeSeconds int; Held bool; Cache, CacheWhy string; Started, At time.Time }
// State: "running" | "installed" | "refused" | "failed"; "interrupted" is only ever computed
func (r Run) Seen(serviceActive bool) Run // running and service stopped → interrupted
func ReadRun(f Reader) (Run, bool, error); func WriteRun(f FS, r Run) error
```

- [ ] Test `ParseInstallRequest`: good; unknown field, trailing text, over 1 KiB, older than 2 min, more than 5 s in the future, bad ID, version not `vX.Y.Z`: refused, without quoting the content.
- [ ] Test `CheckInstall`: refused when the network check is off, `installed` is not published, `want` is not `Latest`, or `want` is not newer than `installed`.
- [ ] Test `Run`: round trip, message cleaned and cut at 600 characters, unknown state ignored, link or oversized file refused; no time limit on `running`.
- [ ] `go test ./internal/updates`, commit.

### Task 6: Root applies the request

**Files:** Create `internal/cli/updates_request.go`, `internal/cli/updates_request_test.go`; Modify `internal/cli/{updates,root}.go`, `internal/units/{units,spool}.go`, `internal/install/{steps,health}.go`, `internal/upgrade/upgrade.go`, `cmd/basalith/{main,updates}.go`; tests of `units`, `install`, `upgrade`

**Interfaces — Consumes:** Tasks 2, 4, 5. **Produces:** `units.UpdatesRequestPath`, `units.UpdatesRequestService`, `units.UpdatesSpool`, `UpdatesRequestUnits() (path, service []byte)`, hidden command `basalith updates request`, `Deps.UpdatesLock func() (func(), error)` (`flock` on `/var/lib/basalith/updates-apply.lock`, no wait).

- [ ] Command tests:
  - good request → `running` written before `Upgrade`, steps written as they come, then `installed` with the wait; `Attempt{Source: console, Consumed: false}` appended.
  - `ErrNothingChanged` → `refused`, message ends with `Nothing was changed.`; another error → `failed`.
  - refused without calling `Upgrade`: `CheckInstall` error, update running or interrupted, `SupportsApply` false, nightly lock held, unreadable request with a readable ID.
  - an unreadable history is left as it is; the result is still written.
  - no path reaches `Reboot`: `reboot-required` present and `auto-reboot` on, the runner sees no `systemctl reboot`.
  - after an install, the folder is not read again by this (old) binary.
- [ ] `updates apply` takes the same lock for its whole run; held → one line, code 0, nothing written.
- [ ] Units: `.path` as the pool's; service with `rootHardening` only, no `TimeoutStartSec`, as `basalith-updates-auto.service`. Console unit: `ReadWritePaths=-/run/basalith/updates`. `Names`, labels, spools, `EnableNow` in step 7, doctor and its fix.
- [ ] `RemoveUnits` disables `UpdatesRequestService` without `--now`, like `UpdatesAutoService`: test on the commands run. Add both units to `ForgottenUnits` and the `.path` to `StoppedOnRollback`.
- [ ] `go test ./internal/cli ./internal/units ./internal/install ./internal/upgrade ./internal/uninstall ./cmd/basalith -short`, commit.

### Task 7: The console API

**Files:** Modify `internal/inventory/inventory.go`, `internal/inventory/collect.go`, `cmd/basalith/inventory.go`, `internal/api/updates.go`, `internal/api/api.go`, `internal/console/run.go`; tests

**Interfaces — Consumes:** Tasks 2, 5, 6. **Produces:**
```go
Snapshot.Upgrade *Upgrade // {Phase: "running"|"interrupted"|"unknown", From, To}; nil: none
GET  /api/v1/server/updates  adds components []Change, poolMode, install {ready, why}, run (with elapsedSeconds), pending
POST /api/v1/server/updates/install {"version":"v0.3.1"} → 202 {"id"}; 400 invalid_request; 409 request_pending | update_unavailable
// why: "" | "none" | "unpublished" | "network" | "running" | "interrupted"
```

- [ ] GET tests: one per `why`; inventory missing or from an older binary → not blocked (root checks again); `components` present without any available version; Valkey only with the module; `run` interrupted when the service is stopped.
- [ ] POST tests: request file content and mode, no session 401, no CSRF 403, unknown field, other version than the latest, second request while one waits 409, a request never picked up is forgotten after 2 min 15 s.
- [ ] `go test ./internal/inventory ./internal/api ./internal/console ./cmd/basalith -short`, commit.

### Task 8: The Updates page

**Files:** Create `web/src/pages/server/{UpdatePanel,InstallDialog,UpdateRun}.tsx`, `web/src/pages/server/useInstall.ts`, tests; Modify `UpdatesCard.tsx`, `web/src/updates.ts`, `web/src/api-types.ts`

**Interfaces — Consumes:** Task 7. **Produces:** `useInstall(r, onRead)` with phases `idle | sending | running | lost`; `effects(changes, poolMode)`, the sentences of the dialog.

- [ ] Before drawing: study one very finished update screen (release row, version pairs, progress) for its level of detail.
- [ ] `effects` test: every cell of the table in spec § 6, plus `unknown` → `may restart`, `rebuilt` → `restarts`.
- [ ] Panel: version, summary, one primary button `Install v0.3.1`, four rows `installed → latest` with what applications see; the SSH command as secondary text. No version available: four installed versions, no button. The rest of the page stays (Postgres warnings, automatic restart, slot, attempts).
- [ ] Dialog: effects, `All databases are backed up first.`, `The server is not restarted.`, `Cancel` / `Install v0.3.1`; nothing to type.
- [ ] Running: step, elapsed time from the server; reads every 2 s, one after the other, with `poll`; read errors shown as `The console is restarting`. No request at all for 135 s after sending while reads work → `lost`. Installed in this tab → one `location.reload()`.
- [ ] After: installed with the measured wait and the cache; refused, `nothing was changed` and why; failed, `the previous version was put back` and why; interrupted, the command. History rows say `from the console`; `securityLine` no longer calls a console failure automatic.
- [ ] Tests for each state, hidden tab (no read), unmount (no read), and the count of reads over 20 s: 1 at rest, 10 or fewer while running.
- [ ] `npm test`, `npx tsc --noEmit`, screenshots in light and dark, wide and 390 px, looked at one by one; commit.

### Task 9: The demo

**Files:** Modify `web/src/demo/{server,state}.ts`, `server.test.ts`

- [ ] `v0.4.3` offered with a new Postgres; `POST` plays the steps in about 12 s, then shows `installed`; nothing is really installed and a reload starts over.
- [ ] `npm test -- demo`, demo build, commit.

### Task 10: Documentation

**Files:** `site/src/content/docs/docs/guides/{updates,valkey-cache,console}.md`, troubleshooting pages for the new messages, `docs/release.md`, `docs/verify-updates.md`, `skills/basalith-operate/SKILL.md`, `CHANGELOG.md`

- [ ] Updates: the button, what it installs, what it never does, the table of effects, the unit left by a rollback to v0.2.0. Cache: "nothing is written to disk" corrected, when keys are kept, the copy and its removal. Release: `components.json`.
- [ ] Site tests and build, `internal/clidoc` tests, commit.

### Task 11: Proof on a real server

**Files:** none in the repository except results in `docs/verify-updates.md`

- [ ] Lima VM, Ubuntu 24.04, disposable. Two binaries built with `go build -overlay` (test key and local release address), served by a local signed source: A in place, B with another Postgres image digest, another Valkey tag and one Postgres setting changed.
- [ ] v0.2.0's real reader (`git archive v0.2.0`) reads B's published files, and the state and history files written by this version.
- [ ] From the console's API: install B with `reboot-required` present and `auto-reboot` on. During it: one client reading through PgBouncer every 50 ms and one Valkey reader. Expected: no failed Postgres read, longest wait recorded, same number of keys, same boot ID.
- [ ] A version C whose `doctor` fails: rolled back, `failed` shown, the `.path` unit active again, keys present or the emptying reported.
- [ ] Power cut during an install (`limactl stop -f`): the page says interrupted and gives the command, which repairs.
- [ ] Browser on the real page: requests counted over 20 s at rest and during an install.
- [ ] Whole-branch review by a fresh reviewer, fixes, full test suite.
