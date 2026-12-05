# End-to-end verification: server status (v3)

Run on 2026-11-12 on the `feat/etat-serveur` branch, HEAD `8bc9f87` (binaries
marked `8bc9f87-dirty`: only the e2e scripts were not committed yet, the code is
that of `8bc9f87`).

This is the record of a past run. The status page of the console was redesigned
since (it is now the "Server health" page, at `/server`): the labels and texts of
the page quoted below are those of that run, translated into English, except
where they still exist.

- **Development stack**: `make dev-stack` (Postgres 18.6 + PgBouncer,
  `jsonlog` settings from `deploy/dev/compose.yaml`), `make build`, console
  started on `127.0.0.1:7400`, log in a file. Project `etat9`
  (`basalith project create`), dedicated admin. `pg_stat_statements_reset()` run
  at the start: the dev database still held the statistics of v2.
- **Browser**: headless Chromium (playwright-core 1.63.0),
  `deploy/e2e/console.mjs` with `MODE=status`.
- **VM**: disposable Lima `basalith-e2e` (Ubuntu 24.04.5 aarch64, vz, 4 CPUs,
  4 GiB), Pebble, `203-0-113-10.nip.io`, client container, tunnel on
  `127.0.0.1:17400`. v2 (`main`, `e0af395`) built in a temporary worktree and
  installed (`install --yes`), project `e2eapp`, then the branch binary
  installed on top. VM, client container and worktree deleted at the end.

Reproducible steps: `deploy/e2e/server-status.sh` (see
`deploy/e2e/README.md`). Passwords are read from 0600 files in the disposable
folder, never passed as arguments.

## Summary

| # | Check | Result |
|---|---|---|
| 1a | verdict `ok` after 3 min, 1 h series with at least 2 points | dev: failed (environment: the Mac's disk at 95%); VM: OK |
| 1b | 200 × `SELECT 1/0` gives group `22012` | OK (exactly +200) |
| 1c | 5 × `pg_sleep(0.3)` at the top of the slow queries | OK |
| 1d | `pgbench -S` 2 min, queries/s within 20% | OK (gap +0.007%) |
| 2a | status page 20 s: at most 4 requests, then nothing before 60 s | OK (4, then 3 at +60.1 s) |
| 2b | home page: v2 count + 2 at most | OK (5 to 7) |
| 2c | no CSP violation | OK (0) |
| 2d | the chart is drawn | OK (6 SVGs drawn); failed for the tables: stacked headers |
| 3a | `basalith-pooler-log` active | OK after a full install; failed on an update (see 3f) |
| 3b | 3 wrong passwords give 3 `pooler` errors | failed: 6 (2 lines per failure) |
| 3c | fail2ban bans on the 5th attempt | OK |
| 3d | `systemctl restart` without duplicates | OK; failed with `systemctl kill -s KILL` (8 lines replayed) |
| 3e | permissions of `/var/lib/basalith/logs` | OK |
| 3f | rerunning `install` on a v2 | **postponed to plan 4** (measured: failed, every step "already done", nothing is put in place) |
| 4a | console log without `1/0`, `pg_sleep`, password, IP | OK (dev and VM) |
| 4b | no `ALTER ROLE … PASSWORD` after regeneration | OK; failed on an update: the `CREATE ROLE … PASSWORD 'SCRAM…'` of v2 remain |

## 1. Development stack

- [ ] **Verdict after 3 min** (`server-status.sh verdict`, 2 min 05 after the
  start, then at each pass): `alert`, only reason `disk`, "Disk 95% full. Delete
  old backups or grow the disk before it fills up." Measure: the Mac's `df -h`,
  `/System/Volumes/Data` at 96% (832 GiB / 926 GiB); the collector reads 95.0%,
  95.2%, 95.4%. The verdict is right: the failure comes from the test machine, not
  from the code. Series: 3 points from 2 min (the first one without CPU,
  computed against the previous call). On the VM (disk at 21%): `ok`, 2 points, no
  reason: OK.
- [x] **200 × `SELECT 1/0`** (`server-status.sh errors 200`): psql counts 200
  "division by zero"; group `22012` "division by zero" 1 to 201 (+200; the 1 came
  from a manual try just before); `pg_errors` reading = 200 in the pass that
  follows. Hourly file `postgresql-Thu-15.json`: 2,010 to 87,581 bytes (~430 bytes
  per error), `log_rotation_size` = 0: OK.
- [x] **5 × `pg_sleep(0.3)`** (`server-status.sh slow 5`): top of the sort by
  mean `etat9 | select pg_sleep($1) | 5 calls | 303 ms`: OK.
- [x] **`pgbench -S`** (`server-status.sh pgbench 120`, 4 clients, pooler
  transaction mode): 420,816 transactions, 3,507 tps. Sum of `queries_per_sec` ×
  actual duration of the readings covering the run: 420,844 (gap +0.007%). Slices:
  3,672.7 and 3,286.7 queries/s, then 54.9: OK.

## 2. Browser

`PW=… MODE=status PROJECT=- node deploy/e2e/console.mjs`: login, `/server` 70 s
with no action, then the home page 20 s. Requests counted by path and parameters,
timestamped.

- [x] **Status page** (dev and VM, same numbers): on opening `session`,
  `status?range=1h`, `status/slow-queries?order=mean`, `status/errors` (4 in the
  first 20 seconds), nothing after that, then the 3 routes at +60.1 s: OK.
- [x] **Home page**: v2 (`main`, console on port 7401, same stack) 5 requests
  in 20 s (`session`, `server`, `projects`, then `server` + `projects` at +15 s);
  v3 7 requests (+ `status/projects?range=24h` and `status?range=1h` on load). Over
  65 s: the 2 new ones come back at +60.1 s only; tab hidden for 65 s: 0 requests: OK.
- [x] **CSP**: 0 violations (`securitypolicyviolation` listener), on the status
  page and the home page. One console error: `401` from `GET /api/v1/session`
  before login (login page, like v2): expected.
- [x] **Charts**: 6 SVGs with a line (CPU, memory, disk, connections, queries/s,
  errors), 0 "No readings yet." The reset of `pg_stat_statements` splits the
  queries/s curve into two segments: intended.
- [ ] **Visual defect**: in the three tables (slow queries, error groups, recent
  errors), the headers are displayed one under the other, each on its own line,
  above the data. Cause: `.lab { display: block }` (`web/src/styles.css:30`)
  applied to the `<th className="lab">` (`web/src/pages/status/Status.tsx:199-200`,
  `237`, `260`), which lose `display: table-cell`. jsdom does not see the layout.

## 3. Lima VM

### Update from v2 to v3 (last point of step 3): postponed to plan 4

This check is removed from the v3 plan and **postponed to plan 4** (update path,
table (a)-(f) of "Reports au plan 4" in
`docs/superpowers/plans/2026-11-12-etat-serveur.md`). The measurements below
remain the basis for that work.

- [ ] `sudo ./basalith-v3 install --yes …` on the v2 installation: 7.6 s, the 8
  steps "already done". Only the binary is replaced. Measurements:
  `logging_collector` = off, `pg_stat_statements.track_utility` = on, no
  `basalith-pooler-log` unit, no `/var/lib/basalith/logs`, Postgres not restarted
  (StartedAt unchanged, 0 Docker events). The console keeps running on the old
  binary (`/proc/<pid>/exe -> … (deleted)`): the collector does not start. Causes:
  `internal/install/install.go:351-355` skips every step marked done in
  `install-state.json`, and nothing reapplies `pgsetup.Ensure` (`steps.go:249`),
  `EnsureLayout` (`steps.go:115-128`) or `WriteUnits` (`steps.go:302`);
  `EnableNow` (`internal/units/units.go:213`, `enable --now`) does not restart a
  console that is already active.
- Experiment (for the fixes, outside the procedure): steps 4 to 8 removed from
  the state by hand, then rerun. The settings are applied, and Postgres is
  restarted **only once** (`docker restart`, a single `restart` event). But the
  copy service loops on failure: `status=209/STDOUT`, "Failed to set up standard
  output", restarted every 5 s with no limit (8 failures before the fix), because
  `/var/lib/basalith/logs` is created at step 1. With step 1 removed too: folder
  created, service active, Postgres not restarted a second time (settings
  unchanged). The console stays on the old binary until a manual
  `systemctl restart basalith-console`, done for the rest. The PgBouncer container
  keeps the image `e0af395` although the image `8bc9f87-dirty` is built.

### Pooler log copy

- [x] **Service active**: `ActiveState=active`, `SubState=running`.
- [ ] **3 wrong passwords** (client container, source 192.168.64.1): 3
  `SASL authentication failed` failures, fail2ban "Total failed 3". Page: **6**
  pooler errors (slice 17:11: 6), because PgBouncer writes two lines per failure,
  `ERROR … password authentication failed` and `WARNING … pooler error: SASL
  authentication failed`, and both are kept. Cause:
  `internal/status/poolerlog.go:137` keeps `WARNING|ERROR|FATAL` without
  deduplicating the failure. Correct database and role, IP absent from the
  message: OK.
- Other pooler "errors": `WARNING tls_sbufio_recv …` (2) at each rerun of
  `install` (TLS probe of the port), and `TLS handshake error …` (1) at each
  `basalith doctor` (its TLS handshake): the diagnostic itself raises the counter.
- [x] **fail2ban**: 4th failure "Currently banned 0", 5th "Currently banned 1",
  `192.168.64.1`; 6432 closed, SSH open; unbanned afterwards: OK.
- [x] **`systemctl restart basalith-pooler-log`**: 48 to 48 lines, 0 duplicates
  (`sort | uniq -d`). Then 3 real connections and a restart: no line replayed: OK.
- [ ] **`systemctl kill -s KILL`**: 3 connections after the last clean stop, then
  SIGKILL: 53 to 61 to **69** lines, 8 lines replayed as duplicates. With a wrong
  password before the SIGKILL: the page counts 7 + 7 errors for 6 real failures
  (fail2ban: 6). **Answer to the open point**: `journalctl --follow --cursor-file`
  writes the cursor only at stop (file absent after 3 min of running, written at
  17:12:53 at the first restart); after a hard stop (OOM, SIGKILL, power loss),
  everything copied since the last clean stop is replayed, with no bound. Cause:
  `internal/units/units.go:91`.
- **First start without a cursor**: 10 old lines replayed (default of
  `journalctl --follow`), out of 21 in the journal; they are ingested, including
  1 `WARNING` from before the service.
- [x] **Permissions**: `/var/lib/basalith/logs` `drwxr-x--- root:basalith`,
  `pgbouncer.log` `-rw-rw---- basalith-logs:basalith`; StateDirectory
  `/var/lib/basalith-pooler-log` `drwxr-xr-x basalith-logs:basalith-logs`, cursor
  `-rw-r-----`; `append:` and StateDirectory work under `ProtectSystem=strict`;
  console: `User=basalith`, no extra group, `CapabilityBoundingSet=` empty,
  `ReadWritePaths` + `/var/lib/basalith/logs`: OK.
- [x] **Emptying beyond 16 MiB**: 17,838,307 bytes added as root (`LOG` lines).
  Reading at 4 MiB per pass: 5 passes; at the 5th (16:20:31) the file goes to 310
  bytes, the writer continues at the start, `pooler` position = 0, owner and mode
  unchanged: OK.
- [x] **`basalith doctor`**: the "Core services" line lists the pooler log copy
  among the active units (the text of the run was "pooler log copy active"; the
  current text is "pooler log copy, metrics collection, log cleanup, server
  inventory, update check and console requests active"). (The TLS failure comes
  from the bench: Pebble's root is missing from the VM's store.)

## 4. Security

- [x] **Console log**: dev (80 lines) and VM (102 lines,
  `journalctl -u basalith-console`): 0 occurrences of `1/0`, `pg_sleep`,
  `division by zero`, of the wrong password, of `192.168.64.1`, `SASL`,
  `password authentication`; the only IPv4: `127.0.0.1` of the "Console on …"
  line: OK.
- [x] **`pg_stat_statements` after `project reset-password`**: no `ALTER ROLE`, 0
  new entries; `track_utility` = off. A project created in v3 (`e2eapp3`) leaves no
  role statement there: OK.
- [ ] **Update**: on the VM that came from v2, `pg_stat_statements` keeps
  `CREATE ROLE "e2eapp" WITH LOGIN PASSWORD 'SCRAM-SHA-256$4096:…'`, same for
  `basalith_x_e2eapp` and `pgbouncer_auth` (recorded by v2, where `track_utility`
  was on); they survive the restart. Readable by the superuser only, not shown by
  the page (database `postgres`). No `pg_stat_statements_reset()` at the update.

## Separate findings (production cost)

1. **Console queries counted as the projects' queries.** At each pass,
   `engine.List` (`internal/status/collector.go:306`) opens a superuser
   connection per project (`internal/engine/projects.go:386`, `408`) and runs
   `SELECT current_user, session_user` (`internal/engine/engine.go:136`) and the
   table count. Measured: 2 queries per project per minute (8/min for 4 projects,
   0.13 query/s on an idle server), visible in "Queries/s", in the slow queries and
   in the projects' activity: `e2eapp` with no client shows 5 transactions per
   minute (0.08 to 0.2/s on the card). Cost: N connections (fork of a backend and
   authentication) per minute for N projects, plus one per open home page tab every
   15 s (`/api/v1/projects`, existing in v2).
2. **Error rate above 100%.** A failed statement does not enter
   `pg_stat_statements`; the rate = errors ÷ successful queries
   (`internal/store/metrics.go:166`, `internal/status/verdict.go:121`). Idle VM, 20
   `1/0`: banner "ALERT: 83% of queries fail over the last 15 min" (level "Alert",
   the current verdict text is "83% of queries fail over the last 15 min. Check
   the recent errors."), chart "Error rate: 181.8%".
3. **Copy service in a failure loop** when its file is missing: a failed launch
   every 5 s (`Restart=always`, limit never reached), 3 journal lines each time.
4. **Canceled requests logged as internal errors** (existing): a page change during
   `GET /api/v1/projects` gives `level=ERROR msg="internal error" err="listing
   projects: context canceled"` and a 500.
5. Each pass writes ~4 `LOG` lines from `pgbouncer_admin` (SHOW POOLS) in the
   pooler log, copied then read back.

## Fixes after the final review

Made after this verification (commits that follow `5d5dde2`), each pinned by a
test; not rechecked on a VM.

- **Error rate** (finding 2): rate = errors ÷ (errors + successful calls), in
  `Series` and in `Judge`, over the readings whose throughput is known only;
  `PgErrors` now counts only the `ERROR`s of the projects' databases (the `FATAL`s
  and the other databases stay in the listed errors). 20 errors for 11 calls: 64.5%
  instead of 181.8%. The page says which slice the rate is from ("Error rate (last
  minute)" over 1 h). A slice only has a rate if the 15 min ending with it hold at
  least 200 queries (the verdict's rule); otherwise the page gives the number of
  errors ("N failing, too few queries for a rate").
- **Console queries** (finding 1): the collector reads the projects through
  `engine.Stats` (one query, no connection to the projects' databases);
  `callsSQL` and the slow queries ignore the superuser roles; per-project activity
  is the call throughput ("Activity over 24 h: maximum … queries/s"), plus the
  transactions of `pg_stat_database`.
- **Pooler, 3b**: one error per failure (only the `pooler error:` message of a
  client connection is kept); loopback connections (the TLS probes of install and
  doctor) are dropped. Still counted: a `WARNING` without a connection prefix (for
  example `tls_sbufio_recv`, if PgBouncer writes it that way).
- **Replay after a hard stop, 3d+ and 3d++**: high-water mark `pooler#at`
  (maximum ingested timestamp) saved with the position; lines already read, lines
  older than 7 days and, on the first pass, lines from before the first reading are
  dropped.
- **Failure loop of the copy service** (finding 3): `StartLimitIntervalSec=300`,
  `StartLimitBurst=5`.
- **Canceled requests** (finding 4): 499 with no log; an internal error now logs
  only the step and the SQLSTATE.
- **Table headers, 2d**: `.tbl th.lab { display: table-cell; }`.
- A defect in reading a log no longer takes down the reading (`pg_log_panic`,
  `pooler_log_panic`).
