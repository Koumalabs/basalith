# End-to-end verification: release (plan 4)

Run on 2026-11-12 (night of the 12th to the 13th, times in UTC unless noted)
on the `feat/publication` branch, base `9e7f55f`. This is the record of a past
run: the outputs quoted in the "Got" columns are the program's current English
messages (copied from the code), not the French text printed at the time. The
installer's `--acme-directory` flags and the module names are unchanged.

- **VM**: disposable Lima `basalith-e2e`, Ubuntu 26.04.1 LTS aarch64 (vz, 4
  CPUs, 4 GiB, 20 GiB, `vzNAT` network in addition to the user network: the VM
  is reachable at `192.168.64.2`), created by
  `limactl create --name basalith-e2e --vm-type vz --cpus 4 --memory 4 --disk 20 template:ubuntu-26.04`
  then `limactl edit basalith-e2e --network vzNAT`, prepared by
  `deploy/e2e/prepare-vm.sh` (Pebble `803e83d`, dummy address `203.0.113.10`,
  domain `203-0-113-10.nip.io`). Pebble's root added to the VM's store.
  **Deleted at the end** (`limactl delete`), with the client container and the
  host's HTTP server.
- **Binaries** (arm64, `CGO_ENABLED=0`, web interface built):
  - v2: `e0af395`, extracted with `git archive` (no merge commit in the
    history: the branches were integrated by fast-forward; `e0af395` is the
    reference v2 of `docs/verify-server-status.md`);
  - HEAD `9e7f55f` (`make build-linux`), then `9e7f55f-b` (same code, another
    version, to get a different binary);
  - after the fix: `96b35ae-fix` and `96b35ae-fix-b` (working tree = `96b35ae`
    + the changes of commit `77c17a6`, not yet committed at the time).
- **Release**: `make release-snapshot` (goreleaser v2.20.2, syft built from
  source), `dist/checksums.txt` signed with a test key
  (`cosign v2.6.5 generate-key-pair`, `sign-blob --key … --tlog-upload=false
  --output-signature`), redone at `77c17a6` for step 5.
- **Browser**: headless Chromium (playwright-core 1.63.0),
  `deploy/e2e/console.mjs` through the tunnel `127.0.0.1:17400`.

Scripts: `deploy/e2e/upgrade.sh` (steps 1 and 2), `deploy/e2e/uninstall.sh`
(step 6), `deploy/e2e/server-status.sh` (step 3). No password as an argument:
0600 files, standard input.

## Summary

| # | Check | Result |
|---|---|---|
| 1 | v2 to HEAD: a single Postgres restart, log copy active, console on the new binary, `pg_stat_statements` without SCRAM, data, `BASALITH_EXPLORER_PASSWORD` | Pass |
| 2a | fake binary (`apply` fails): old binary back, console `active`, state `rolled-back` | Pass |
| 2b | `kill -9` of `apply` alone: rollback by the parent | Pass |
| 2c | `kill -9` of the parent and of `apply`, then run again: "an interrupted update was canceled" | Pass for the cancellation; **fail, then fixed**: the update run again right after, then its rollback, failed (`start-limit-hit`), inconsistent configuration, fixed in `96b35ae` |
| 3a | 3 wrong passwords gives 3 entries | Pass |
| 3b | `systemctl kill -s KILL basalith-pooler-log` gives no replay counted | Pass (the file gets duplicate lines, the console does not count them again) |
| 3c | 20 × `SELECT 1/0` at rest gives rate ≤ 100% | Pass (100%) |
| 3d | project with no client gives 0 queries/s | Pass |
| 3e | 310 MiB flood gives `log/` under 256 MiB, no sparse file, rotation before truncation | Pass |
| 3f | home page open for 2 min: requests per URL, superuser connections | Pass (21 requests, about 1 superuser connection in 2 min) |
| 3g | `basalith-log-trim.service` under its hardening | Pass |
| 4 | TLS probes: exact lines, no longer counted | **Fail, then fixed** in `77c17a6` |
| 5a | `curl … \| sh` with a terminal, test signature: the installer starts (interface) | Pass, full installation in 44 s |
| 5b | without a terminal: "no terminal" message | Pass |
| 5c | altered signature: refusal, no binary downloaded or run | Pass |
| 6a | `uninstall --keep-data`: units, containers, ports, firewall removed, data kept | Pass |
| 6b | reinstall on the kept data: project database found again | Pass (same credentials) |
| 6c | `uninstall --delete-data`: `/var/lib/basalith` absent | Pass |
| 6d | UFW: only Basalith's rules removed, SSH allowed, open ssh session kept | Pass |
| T3 | image pruning: PgBouncer by tag, Postgres by digest | Pass |

## 1. Update from v2

v2 installation: `sudo ./basalith-v2 install --yes --domain 203-0-113-10.nip.io
--email admin@example.com --acme-directory … --acme-ca-cert … < admin.pw`:
code 0, 58 s. Project `e2eapp` (`basalith project create`), table written
through `DIRECT_URL`: `upgrade.sh seed` prints `1000 rows, md5 5aa14879f8bb492bd62f332c5310d7c1`.

v2 state (`upgrade.sh snap`): console started 23:40:14 (CET), no
`basalith-pooler-log`, Postgres `postgres:18.6` (tag), PgBouncer
`basalith/pgbouncer:e0af395`, `track_utility` = `on`.

v2 does not know `upgrade`: the command is run by the new binary, which gives
itself as `--file` (`upgrade.sh run <binary>`).

| Measure | Command | Expected | Got |
|---|---|---|---|
| Run | `basalith-head upgrade --file basalith-head --yes` | code 0 | code 0, 6 s; "Versions cannot be compared (e0af395 → 9e7f55f): no check of going back to an older version.", warning "Warning: the old version cannot roll back automatically: if it fails, you will have to run sudo basalith install again with the old binary.", backup of the 2 databases, 8 steps, "Postgres was recreated on its new image (data kept): a few seconds of downtime.", "the pooler was restarted: a few seconds of refused connections" |
| Postgres restarts | `docker events --since … --filter container=basalith-postgres` | only one | `kill stop die destroy create start`: **one** start (recreated on `postgres:18.6@sha256:e3d24f69…`, the image pinned by digest) |
| Pooler log copy | `systemctl is-active basalith-pooler-log` | active | active, `enabled` |
| Console on the new binary | `systemctl show -p ExecMainStartTimestamp`, `/proc/<pid>/exe` | restarted | 23:40:14 to 23:41:51; `/proc/<pid>/exe` = `/usr/local/bin/basalith` (9e7f55f), not `(deleted)` |
| `pg_stat_statements` | `select count(*) … where query like '%SCRAM-SHA-256$%'` (database `basalith`) | 0 | 0; `track_utility` = off, `lc_messages` = C, `logging_collector` = on; the only query containing "password": `SELECT rolpassword FROM pg_authid WHERE rolname = $1` (pgbouncer_auth, no secret) |
| Data | `upgrade.sh data` | unchanged | `1000 rows, md5 5aa14879…` |
| `BASALITH_EXPLORER_PASSWORD` | `grep` in `/etc/basalith/basalith.conf` | present | present |
| Units | `systemctl is-enabled/is-active` | all active | `log-trim.timer`, `pooler-log`, `console`, `backup.timer`, `cert-renew.timer`: enabled, active |
| State | `/var/lib/basalith/upgrade-state.json` | applied | `{"from":"e0af395","to":"9e7f55f","phase":"applied"}` |

Gap: the number of SCRAM entries **before** the update could not be read: in
v2, the `pg_stat_statements` extension exists neither in `postgres` nor in
`basalith` ("relation does not exist").

## 2. Rollback

Fake binary: `upgrade.sh fake` (answers `basalith v99.0.0` to `version`, exits
with 3 on `upgrade apply`).

| Measure | Command | Expected | Got |
|---|---|---|---|
| Fake binary | `basalith upgrade --file fake --yes` | old binary, console active, `rolled-back` | code 1: "failed (code 3)", "Basalith 9e7f55f was put back in place and its configuration reapplied.", 4 s; `basalith version` = 9e7f55f; `is-active basalith-console` = active; `phase: rolled-back`; 0 Docker events; data intact |
| `kill -9` of `apply` alone | `DELAY=0.5 upgrade.sh kill child basalith-head-b` | rollback by the parent | "failed (code -1)", back to 9e7f55f, `rolled-back`, console active |
| `kill -9` of the parent and of `apply` | `upgrade.sh kill all basalith-head-b` | state `staged` left behind | code 137, `phase: staged`, binary 9e7f55f-b in place, console on `(deleted)` |
| Run again | `basalith upgrade --file basalith-head-b --yes` | "an interrupted update was canceled" | "An update to Basalith 9e7f55f-b did not complete: going back to Basalith 9e7f55f." then "Basalith 9e7f55f put back in place: an interrupted update was canceled." (Pass) |

**Defect found (2c)**: the same command then goes on with the requested update.
It failed ("systemd could not restart basalith-pooler-log.service."), then its
rollback failed too ("systemd could not enable basalith-console.service,
basalith-pooler-log.service, …."): "The configuration is inconsistent", log copy
in `failed`, console left on the deleted binary. Measure: `systemctl show
basalith-pooler-log` gives `Result=start-limit-hit`, `StartLimitBurst=5`,
`StartLimitIntervalUSec=5min`; journal: 5 starts requested between 23:41:51 and
23:43:09, then "Start request repeated too quickly". Reproduced by hand: 4
`systemctl restart` pass, the 5th and the 6th fail; with `systemctl
reset-failed` before each `restart`, 7 out of 7 pass. In production: two update
attempts within 5 minutes (a failure and its rerun) are enough.

Fix `96b35ae`: `units.Restart` and `units.EnableNow` run `systemctl
reset-failed <units>` first (best effort). Verified on the VM with the fixed
binaries: `kill all`, run again: cancellation then successful update (`phase:
applied`, `Result=success`), data intact; then 5 fake binaries in a row: 5
successful rollbacks, **8** starts of `basalith-pooler-log` in 5 minutes, 0
`start-limit-hit`.

Note: "failed (code -1)" for an `apply` killed by a signal; the message could
name the signal (not fixed, cosmetic).

## 3. Recheck of v3

Through the tunnel (`BASE=http://127.0.0.1:17400`), installed binary
`96b35ae-fix-b` unless noted.

| Measure | Command | Expected | Got |
|---|---|---|---|
| 3 wrong passwords | `server-status.sh badpw 3` then `pooler` | 3 entries | 3 × `FATAL: SASL authentication failed` on the client side; API: group "pooler error: SASL authentication failed" = 3, slice 00:09 `poolerErrors` = 3, database and role `e2eapp`, no address. (The script's "FAIL 19 pooler errors instead of 3" comes from the argument: it compares all recent errors, including 16 earlier TLS probe lines, see 4.) |
| SIGKILL of the log copy | `vm-dup kill` | n/a | file: 211 to 219 to **227** lines, 8 duplicate lines in `pgbouncer.log` (journalctl replays, this is known: the cursor is only written on a clean stop) |
| No replay counted | 1 wrong password, reading, `systemctl kill -s KILL basalith-pooler-log`, 2 readings | +1 | SASL group: 3 to 4 to **4** to 4; file 240 to 247 lines, the SASL line is duplicated in it; `NRestarts=1`, service active |
| Clean restart | `vm-dup restart` | no duplicate | 227 to 233 to 233 |
| 20 × `SELECT 1/0` | `psql -f` of 20 statements through `DATABASE_URL` | rate ≤ 100% | 20 × `division by zero`; slice 00:13: `pgErrors` = 21 (20 + 1 from a first try as a single string), `errorRate` = **1** (100%); verdict "alert": "78% of queries fail over the last 15 min. Check the recent errors.", then 100% |
| Project with no client | `basalith project create vide`, 4 readings, `/api/v1/status/projects` | 0 | `"vide":[null,0]` |
| Home page open 2 min | `console.mjs` (`PROJECT=-`, `WINDOW_MS=120000`) | a few requests per link, no loop | visible 120 s: **21** `/api/v1` requests: 8 × `GET /server`, 8 × `GET /projects` (every 15 s), 2 × `GET /status/projects`, 2 × `GET /status`, 1 × `GET /session`; hidden 120 s: **0** |
| Superuser connections | `pg_stat_database.sessions` every 10 s for 400 s (`basalith`, `postgres`, `e2eapp`, `vide`) | about 0.2/min per project (task 9) | without a page (2 min): `postgres` +1 per sample (the probe itself), nothing else; page visible (2 min): `postgres` +1 and `basalith` +1 more (connection), `e2eapp` and `vide` +1 each at 00:25:14 (tables cache renewal, once); page hidden: nothing |

### Postgres logs (task 8)

| Measure | Command | Expected | Got |
|---|---|---|---|
| Flood | `DO … RAISE WARNING` × 38,400 lines of 8,000 bytes | > 300 MiB | `postgresql-Thu-23.json`: 325,173,793 bytes in 2 s |
| Hardened service | `systemctl start basalith-log-trim.service` | starts, `docker exec … psql` passes | `Result=success`, `status=0`, 2.65 s, "Log emptied: postgresql-Thu-23.json"; `CapabilityBoundingSet=cap_dac_override`, `PrivateNetwork=yes`, `ProtectSystem=strict`, `RestrictAddressFamilies=AF_UNIX`; timer ran 4 times before without error |
| Folder size | `du -sb …/docker/log` | < 256 MiB | 325,178,305 to **4,981** bytes |
| Sparse files | `stat -c %s` / `du -k` / `stat -c %b`, each file, after one line written | size ≈ blocks | current: 469 B, 4 KiB, 8 blocks; the other 3: 4351 B/8 KiB, 161 B/4 KiB, 0/0 |
| Rotation before truncation | first line of the current file after the truncation | written at the start | `{"timestamp":"2026-11-12 23:28:27.357 UTC",…"message":"apres-troncature-e2e"` at byte 0; 0 `inondation-e2e` lines left |
| Real delay of `pg_rotate_logfile()` | syslogger descriptor (`/proc/<pid>/fdinfo`) read again every 5 ms | < 2 s | new descriptor (flags `02001`, O_APPEND) 60 to 98 ms after the request, of which 41 to 80 ms for `docker exec`: the reopening takes ≤ 20 ms; the 2 s wait has a margin of ×100 |
| Reading | `log-trim.json`, `/api/v1/status` `.ingest` | loss counted | `[{"file":"postgresql-Thu-23.json","bytes":325173793}]`; `lostBytes` = 325,173,793 at the next reading, `lagSeconds` 0 |

Note: on the host, the files in the log folder belong to the group
`systemd-journal` (the container's gid, 999, which is that group on Ubuntu
26.04). No effect (folder 0700, files 0600), but misleading when reading.

## 4. TLS probes

Exact lines read in `/var/lib/basalith/logs/pgbouncer.log` (PgBouncer 1.24.0,
OpenSSL 3.5.9), without the `C-0x…` prefix or address:

```
2026-11-12 22:51:20.763 UTC [1] WARNING tls_sbufio_recv: read failed: error:0A000126:SSL routines::unexpected eof while reading
2026-11-12 22:52:21.975 UTC [1] WARNING TLS handshake error: handshake failed: error:0A000412:SSL routines::ssl/tls alert bad certificate
```

- The first comes from **every** successful probe: `basalith doctor`
  (`install.checkTLS`) and every `install`/`upgrade apply`
  (`poolersetup.checkTLS`). Before the fix: 14 lines in an hour of updates, all
  counted as pooler errors on the page.
- The second comes from `doctor` when the certificate does not verify (root
  missing from the store): it is the client refusing the certificate.

Test with a probe in the VM (same SSLRequest and handshake), one log line per
try:

| End of the probe | Lines written by PgBouncer |
|---|---|
| TCP close (current code) | `WARNING tls_sbufio_recv: … unexpected eof while reading` |
| `tls.Conn.Close()` (close_notify) | none |
| close_notify then wait for the close | none |
| certificate refused (with or without close_notify) | `WARNING TLS handshake error: … alert bad certificate` |

Fix `77c17a6`: both probes send close_notify; the line `tls_sbufio_recv …
unexpected eof while reading` is also dropped when reading (fixtures in
`poolerlog_test.go`). Verified on the VM: one update (00:01) and 4 `basalith
doctor`: **0** lines added to the log. The "bad certificate" line is still
counted (a real outage seen by the applications, which `doctor` also reports).

## 5. Install script

Files served from the host (`python3 -m http.server`, reached from the VM
through `host.lima.internal`) at the paths `install.sh` expects:
`/latest/download/{checksums.txt,checksums.txt.sig,version.txt,…}` and
`/download/v0.0.0/basalith_linux_arm64`. Copy of the script with the test key
in place of the heredoc's (`MIN_VERSION='0.0.0'`, substituted by the
snapshot). VM reset (`reset-vm.sh`: Docker, fail2ban, accounts removed), UFW
enabled with `22/tcp` and a user rule `8080/tcp`.

| Measure | Command | Expected | Got |
|---|---|---|---|
| Without a terminal | `limactl shell … sh -c 'curl … \| BASALITH_BASE_URL=… sh' < /dev/null` | refusal | "basalith: no terminal: run "sh install.sh" from an interactive session, or "basalith install --yes --domain ... --email ..." (password on the first line of standard input).", code 1; only `install-test.sh` downloaded |
| Altered signature | one character of `checksums.txt.sig` changed, in tmux (real terminal) | refusal, nothing run | "basalith: invalid signature: checksums.txt is not signed by the Basalith key. Nothing was executed.", code 1; downloaded: `install-test.sh`, `checksums.txt`, `checksums.txt.sig` only; temporary folder deleted |
| Repository key against the test release | original `install.sh` | refusal | same refusal |
| Valid signature | `curl … \| BASALITH_BASE_URL=… sh -s -- --acme-directory … --acme-ca-cert …` in tmux 110×45 | the interface starts | downloaded in order: `checksums.txt`, `.sig`, `version.txt`, `download/v0.0.0/basalith_linux_arm64`; interface "step 1/3 · preparation"; domain, email, password and confirmation typed on the keyboard; "Pooler port" skipped (`p`: UFW still closed 6432, this is the check from the computer); "✓ Basalith is installed.", 44 s, "basalith: signature verified, installing v0.0.0.", code 0; `/usr/local/bin/basalith version` = v0.0.0; temporary folder deleted; `doctor` all ✓ ("UFW active, SSH and 6432 open") |

## 6. Uninstall

Real ssh session opened from the client container to the VM before the first
uninstall (`ssh … 'date +%T' in a loop`): 00:30:09 to 00:35:28, 316 lines, no
gap longer than 3 s, through the two uninstalls, the reinstall, `reset-vm.sh`,
the UFW activation, the install by the script and the uninstall under UFW.

### Installation that came from the update (nftables)

| Measure | Command | Expected | Got |
|---|---|---|---|
| `--keep-data` | `basalith uninstall --keep-data --yes` | code 0 | code 0; each item "removed"; data kept: `postgres/18` (78.9 MiB), `basalith.conf.kept`, `backups` |
| Checks | `uninstall.sh check keep` | n/a | no unit or unit file, no container, no image (`postgres:18.6@sha256:…` removed by its digest), `ss -lnt` without 5432/6432/7400, table `inet basalith` absent, fail2ban jail absent, binary absent; `basalith` and `basalith-postgres` kept, locked, `/usr/sbin/nologin` (they own the kept files); Docker active (decision 4) |
| Reinstall | `basalith-fix install --yes …` | database found again | code 0, 29 s; "admin@example.com · account already exists, password unchanged"; `project list`: `e2eapp` (1 table) and `vide`; `upgrade.sh data` with the old credentials file: `1000 rows, md5 5aa14879…` |
| `--delete-data` | `basalith uninstall --delete-data --yes` | `/var/lib/basalith` absent | code 0; `check delete`: all OK, `/var/lib/basalith`, `/var/lib/basalith-pooler-log` and `/etc/basalith` absent, the 4 accounts removed |

### Installation by the script (UFW)

`ufw status numbered`:

| Before the install | After the install | After the uninstall |
|---|---|---|
| 22/tcp, 8080/tcp (user rule), and v6 | 22/tcp, 8080/tcp, **80/tcp, 6432/tcp**, and v6 | 22/tcp, 8080/tcp, and v6: identical to "before" (empty `diff`) |

`basalith uninstall --delete-data --yes`: "Basalith UFW rules removed: 80/tcp,
6432/tcp. Your own UFW rules were not touched."; `check delete`: all OK. SSH
allowed at every step.

## Image pruning (task 3)

| Moment | `basalith/pgbouncer` images |
|---|---|
| v2 | `e0af395` |
| after v2 to 9e7f55f | `9e7f55f` (current), `e0af395` (kept: the one of the replaced container) |
| after 9e7f55f to 9e7f55f-b (then canceled) | `9e7f55f`, `9e7f55f-b`: `e0af395` removed |
| after to 96b35ae-fix | `96b35ae-fix`, `9e7f55f`: `9e7f55f-b` removed |

PgBouncer pruning goes by tag (images built on the server, no digest): the
current one and the previous one stay. The Postgres image, referenced by digest
(`postgres:18.6@sha256:…`), is indeed removed by `uninstall` (`docker images`
empty afterwards).

## Separate findings

1. **Update run again within 5 minutes: failure, then rollback failure**
   (fixed in `96b35ae`). Cost in production: an inconsistent configuration (log
   copy stopped, console on a deleted binary) after two attempts close
   together, a common case when an update fails and is run again.
2. **Every `doctor`, `install` and `upgrade` added a pooler error** (fixed in
   `77c17a6`). Cost: a false error visible on the page, which raises the
   counter at the very moment you are diagnosing.
3. **Verdict "alert" at rest**: 21 errors on a server with no traffic give
   "78% of queries fail", then 100%. The rate is bounded as planned, but a
   handful of errors with no successful queries is enough for the alert. Fixed
   after this verification: under 200 queries (errors and successful calls) in
   15 min, the verdict goes to "attention" and gives the count ("21 failed
   queries in the last 15 min, out of too few queries for a rate. Check the
   recent errors."), with no percentage. Case to run again on a VM.
4. **Home page**: 21 requests in 2 min with the tab visible, 0 with the tab
   hidden; about 1 superuser connection in 2 min due to the page, and one per
   project at the tables cache renewal. No loop.
