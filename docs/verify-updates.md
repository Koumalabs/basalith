# End-to-end verification: security updates

To be run **on a real server** (Ubuntu LTS, systemd, Docker), after the first
release published with `release.json`. Automated tests see neither the
systemd units' sandbox, nor apt, nor a real reboot. Fill in the "Result"
column (pass, fail and what was seen) as you go; a fail is not "harmless"
until it is explained.

Prerequisites:

- a server installed by `install.sh` from a published release **older** than
  the latest (so there is something to install), with the releases address
  really filled in (no more `OWNER`);
- the `updates` module on (the default): `sudo basalith module list`;
- backups on, a test database existing;
- the examples: `myapp`, `exemple.fr`, `203.0.113.10`. Note no private
  identifier here (host name, the owner's address).

## 0. First run from a version without this feature

To do once, on a server installed from a published release **without** the
security updates (no `basalith-updates-*` unit, no
`/var/lib/basalith/updates-notice`), with `BASALITH_MODULE_UPDATES` absent from
`/etc/basalith/basalith.conf`.

| # | Check | Expected | Result |
|---|---|---|---|
| 0a | before: `systemctl list-unit-files 'basalith-updates-*'`; `ls /var/lib/basalith/updates-notice` | no unit; file absent | |
| 0b | `sudo basalith upgrade` to the release that has this feature | succeeds; the output contains, **once**, "Automatic security updates are on, every night at 04:00; to turn them off, run sudo basalith module disable updates." | |
| 0c | `systemctl list-unit-files 'basalith-updates-*'` | the four units `basalith-updates-check.service`, `basalith-updates-check.timer`, `basalith-updates-auto.service`, `basalith-updates-auto.timer`; both timers `enabled` | |
| 0d | `sudo journalctl -u basalith-updates-check --since '10 min ago' --no-pager`; `sudo ls -l /var/lib/basalith/updates.json` | the first check started right after the update (without waiting for the timer) and wrote the state file | |
| 0e | `ls -l /var/lib/basalith/updates-notice` | present, `-rw-r--r--`, `root:root`, written **after** the announcement | |
| 0f | run `sudo basalith upgrade` (or `sudo basalith install`) again | the announcement is **not** repeated | |
| 0g | **forced failure**: on another server in the state of 0a, make the first update fail (for example `docker stop basalith-pgbouncer` during the check of `upgrade apply`, or a trial release that does not start) | `upgrade` puts the old binary back (`sudo basalith version`); the announcement was not marked done (`updates-notice` absent); **what stays**: the four `basalith-updates-*` units in `/etc/systemd/system`, both timers active, whose services fail (`journalctl -u basalith-updates-check`: the old binary does not know the `updates` command). Cleanup (docs/installation.md, "Going back to an old version"): `sudo systemctl disable --now basalith-updates-check.timer basalith-updates-auto.timer`, `sudo rm -f /etc/systemd/system/basalith-updates-{check,auto}.{service,timer}`, `sudo systemctl daemon-reload`; then `systemctl list-unit-files 'basalith-updates-*'` lists nothing and `sudo basalith doctor` is green | |

## 1. The check (`basalith-updates-check`)

| # | Command | Expected | Result |
|---|---|---|---|
| 1a | `sudo systemctl start basalith-updates-check.service` | returns, code 0; `systemctl status basalith-updates-check.service`: `Active: inactive (dead)`, `status=0/SUCCESS` | |
| 1b | `sudo cat /var/lib/basalith/updates.json` | readable JSON: state of Basalith, Postgres, the restart and Ubuntu, date of the last success recent; no secret | |
| 1c | `ls -l /var/lib/basalith/updates.json` | `-rw-r-----`, owner `root`, group `basalith` (the unit's `CAP_CHOWN` is enough) | |
| 1d | `sudo journalctl -u basalith-updates-check --since '10 min ago' --no-pager` | no "Permission denied", "Operation not permitted" or "Read-only file system" line | |
| 1e | same for the sandbox's tools: in the journal, no failing `apt-check`, `apt-config`, `dpkg-query` or `systemctl is-enabled` | | |
| 1f | `systemctl cat basalith-updates-check.service` | `ProtectSystem=strict`, `ReadWritePaths=/var/lib/basalith`, `CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE`, `SystemCallFilter=@system-service` present | |

### The sandbox lets the four tools work

The service runs with `ProtectSystem=strict`, `PrivateTmp`, a reduced list of
capabilities and `MemoryDenyWriteExecute`. Check what the check could really
do, without relying on the exit code alone:

| # | Check | Expected | Result |
|---|---|---|---|
| 1g | `apt-check`: `/usr/lib/update-notifier/apt-check` exists; in the JSON, the number of Ubuntu security fixes is a number (not "cannot be counted") | the same number as `sudo /usr/lib/update-notifier/apt-check 2>&1` run by hand ("N;M", M = security) | |
| 1h | `apt-config`: `apt-config dump APT::Periodic::Unattended-Upgrade` | the JSON says whether automatic updates are on, in agreement with this command | |
| 1i | `dpkg-query`: `dpkg-query -W -f='${Package} ${Version}\n' linux-image-generic` (or a package from `/var/run/reboot-required.pkgs` if it exists) | the JSON lists the packages of the requested restart with their versions, or a restart "not requested" | |
| 1j | `systemctl is-enabled unattended-upgrades` | the JSON says "enabled" or "disabled" in agreement with this command; turn off `unattended-upgrades` (`sudo systemctl disable --now unattended-upgrades`), run 1a again: the state goes to "needs attention", then **turn it back on** | |
| 1k | a fake `/var/run/reboot-required` (`sudo touch /var/run/reboot-required`), run 1a again | "restart pending since …" in the JSON, `status` and `doctor`; **remove** the file afterwards, run 1a again | |

If one of these checks fails only under the service (the same command works by
hand), the sandbox is too strict: note the exact journal line and the directive
to loosen in `internal/units/units.go` (`UpdatesVerifUnits`).

## 2. The check timer

| # | Command | Expected | Result |
|---|---|---|---|
| 2a | `systemctl list-timers 'basalith-updates-*'` | `basalith-updates-check.timer`: next run within 24 h (offset up to 6 h); `basalith-updates-auto.timer`: next run at 04:00 (or `BASALITH_UPDATES_TIME`) | |
| 2b | reboot the server, wait 20 min | `journalctl -u basalith-updates-check` shows a run about 15 min after boot | |
| 2c | `sudo basalith status` and `sudo basalith doctor` | an "Updates" line; as "needs attention" only, never as a failure | |
| 2d | console (tunnel or Tailscale) | a bell notice only if there is something to know; the "Updates" page of the Server group; no colored side stroke; no outgoing request to the Internet from the console | |

## 3. The check's network traffic

| # | Command | Expected | Result |
|---|---|---|---|
| 3a | `sudo basalith updates check` with `sudo ss -tnp` or `sudo tcpdump -ni any 'tcp[tcpflags] & tcp-syn != 0'` during the run | only the Basalith releases address (GitHub, download redirects) and `www.postgresql.org`, plus DNS | |
| 3b | `BASALITH_UPDATES_NETWORK=off` in `/etc/basalith/basalith.conf`, then `sudo basalith updates check` | no outgoing connection; the state says "network check turned off"; the local checks (restart, Ubuntu) stay up to date. With a `reboot-required` present at the slot: **neither automatic installation nor restart** (journal of `basalith-updates-auto`: "nothing to do"), Basalith only warns. **Then remove the line.** | |

## 4. The automatic application (`basalith-updates-auto`)

This unit runs with only `NoNewPrivileges=yes` and `PrivateTmp=yes` (like the
backups): it must be able to reach Docker, write `/usr/local/bin`, start the
backups and restart the server. To do on a server whose version is older than
the `securitySince` of the latest release (so a real security update), or,
failing that, on a trial published release marked "security".

| # | Check | Expected | Result |
|---|---|---|---|
| 4a | in the JSON, the latest release is marked "security" for this server; `sudo basalith status` and `doctor`: "security: vX.Y.Z available, installed tonight at 04:00 (server time)", with the action "Nothing to do: it installs itself (run sudo basalith upgrade to install it right now)." and not "Run sudo basalith upgrade." alone | | |
| 4b | move the slot to 10 minutes from now: `BASALITH_UPDATES_TIME=HH:MM` (never between 03:00 and 03:59), then `sudo basalith install`; `systemctl list-timers basalith-updates-auto.timer` | the next run is right; `install` restarts the collector (and the console), not the database or the pooler | |
| 4c | wait for the slot; `sudo journalctl -u basalith-updates-auto -f` | the sequence, in English: recent check, backup (see 4e), "Security update: installing Basalith vX.Y.Z…", result | |
| 4d | access to Docker, from the service: in the journal, the pooler is stopped and started again, the Postgres container is recreated if its image changes; `docker ps` afterwards | `basalith-postgres` and `basalith-pgbouncer` healthy; **no** "permission denied" error on `/var/run/docker.sock` | |
| 4e | a night when the last backup is more than 24 h old: `sudo basalith backup list` before and after | **two** backups dated that night (the automatic update's, then `upgrade`'s) | |
| 4f | writing `/usr/local/bin`: `ls -l /usr/local/bin/basalith`; `sudo basalith version` | the new binary, expected version, permissions unchanged; the old one is no longer there under a temporary name | |
| 4g | `/var/log/basalith/upgrade.log` and the "Updates" page of the console | the attempt is there (date, targeted version, result, pooler and Postgres downtime); `status`: "up to date" | |
| 4h | "Security update installed" alert received, if the `alerts` module is on | only once | |
| 4i | the next night | no new attempt for the same version | |

### The automatic restart

To do with `/var/run/reboot-required` present (`sudo touch
/var/run/reboot-required`, or a real kernel pending) at the time of the slot:

| # | Check | Expected | Result |
|---|---|---|---|
| 4j | the service runs `systemctl reboot` from the unit (`NoNewPrivileges` does not prevent it) | the server restarts; about 1 minute of downtime; `last -x reboot \| head -3` | |
| 4k | server started less than an hour ago, `reboot-required` present, run `sudo systemctl start basalith-updates-auto.service` in the slot | refusal ("The server has been up for less than an hour: no restart."), reason written in the journal and the history: never a restart within an hour of uptime | |
| 4l | a second run the same day | no second restart (at most one per calendar day, server time) | |
| 4m | `reboot-required` comes back right after the automatic restart, for the same packages | the server warns (bell notice, `status`) instead of starting again | |
| 4n | a backup running (`sudo systemctl start basalith-backup.service`) during the slot | no restart during the backup | |
| 4n bis | `reboot-required` present and the Basalith update blocked tonight (6a), or an interrupted update (6c bis) | no restart; a "postponed: …" entry in the history, **only one** even after several nights; after 24 h of request, the console's bell notice and the "Restart pending" alert | |
| 4n ter | while the service waits for its backup (4e), `sudo basalith module disable updates` (or `BASALITH_UPDATES_NETWORK=off`) | the journal says "Updates module turned off in the meantime: nothing is done before HH:MM." (or the network variant): neither installation nor restart, nothing consumed in the history; **turn it back on afterwards** | |
| 4o | **Remove the fake `reboot-required`** if one was put there | | |

## 5. The automatic timer and running services

| # | Check | Expected | Result |
|---|---|---|---|
| 5a | while `basalith-updates-auto.service` runs (start the update, then in another terminal) `sudo systemctl restart basalith-updates-auto.timer` | the **running service is not stopped**: `systemctl status basalith-updates-auto.service` stays `active (running)` until the end; the timer resumes with the right next run | |
| 5b | `sudo basalith install` during a run of the service (change of `BASALITH_UPDATES_TIME`) | `install` does not kill the update; it waits or refuses (shared lock), never both operations at once | |
| 5c | a server off at the slot time, powered on during the day | the update is **not caught up** at power-on (`Persistent=false`); it happens the next night | |

## 6. Refusal before any change, failure, rollback

| # | Check | Expected | Result |
|---|---|---|---|
| 6a | a stopped container (`docker stop basalith-pgbouncer`), then the slot | refusal **before any change** (`doctor` failing), "Automatic update blocked" alert repeated every day as long as it lasts, the attempt is canceled; **put the container back** (`docker start basalith-pgbouncer`); the next night, the update goes through | |
| 6b | `updates` module turned off (`sudo basalith module disable updates`), then the slot | nothing is installed **and no automatic restart**, even with `reboot-required` present (Basalith warns); bell notice and "Security update available" alert, repeated every day as long as it lasts; `sudo basalith module enable updates` afterwards | |
| 6c | a trial published release that does not start, marked "security" | `upgrade` goes back to the old version; the failure is in the history with the version; **no new attempt** for this version; it stays announced with the failure | |
| 6c bis | **service killed during the installation**: run `sudo systemctl start basalith-updates-auto.service` in the slot, then `sudo systemctl kill -s KILL basalith-updates-auto.service` in the middle of `upgrade` (or cut the VM) | the attempt is recorded from the start of the installation: it counts as failed ("interrupted", log `/var/log/basalith/upgrade.log`); `status`: the "Update" line says "interrupted (Basalith A → B): …"; nothing is retried on its own; install by hand (`sudo basalith upgrade`) | |
| 6c ter | an invalid value in `/etc/basalith/basalith.conf` (for example `BASALITH_UPDATES_TIME=25:00`), then `sudo systemctl start basalith-updates-auto.service` | code 0; nothing is applied; a "blocked" entry "settings unreadable: …" in the history (at most one per night); "Automatic update blocked" alert; **put the value back** | |
| 6d | a normal release (no "security" mark, `securitySince` older than the binary in place) | only announced, never installed on its own | |
| 6e | a release published after a security release, on a server older than `securitySince` | installed (security is cumulative) | |
| 6f | manual rollback `sudo basalith upgrade --allow-downgrade --version vA.B.C` to a version **older than the security updates** | **turn the module back on first**: `sudo basalith module enable updates`; without it, the old binary refuses the `off` key of `basalith.conf` | |

## 7. An update started from the console

On a server that already runs a release with the button, with a newer release
published. Keep a client reading through PgBouncer, and another one reading the
cache, during the whole section.

Run on 2026-12-26 on a disposable VM (Lima, Ubuntu 24.04 arm64, 3 CPUs, 3 GB),
without a domain, with four trial versions signed by a test key: A (Postgres
18.6, Valkey 9.2.1), B (18.7, 9.2.2, one more Postgres setting), C (Valkey
9.1.4, a check that always fails) and D (one more Postgres setting). Still to
do on a real server with published releases.

| # | Check | Expected | Result |
|---|---|---|---|
| 7a | **Server > Updates**: the versions shown, compared with `components.json` of the release | each service with its version before and after; the effects match the pool mode | pass (A to B, B to C) |
| 7b | with `/var/run/reboot-required` present and `sudo basalith updates auto-reboot on`, click **Install**, confirm | the four steps go by, the console restarts, the page reloads by itself; the server is **not** restarted (`uptime`) | pass, 93 s; same boot ID. The reload was only seen in the demo and the tests: the browser run was C, which fails |
| 7c | the two clients | no failed read through PgBouncer in `transaction` mode, the longest wait measured; the cache keys and their expiry are still there | pass: 0 failure on a kept connection and on a new one every 250 ms, longest wait 3.1 s and 5.4 s; 100,000 keys of 100,000 with their expiry; cache unreachable 0.4 s for reads, 0.6 s for writes. On an overloaded host: 14 s and 15 s, 12 of them spent by Docker creating and starting the container |
| 7d | `systemctl status basalith-updates-request.service` during the update, then after | it runs to its end although the update rewrites and reloads its unit; `.path` active afterwards | pass, rollback included |
| 7e | a release that does not start | the previous version is back, the page says so, the nightly attempt is not used up | pass (C): previous version back, keys kept both ways. The nightly attempt: automated tests only |
| 7f | power cut during the installation (`limactl stop -f`), the new binary already in place | the page says "interrupted" and gives `sudo basalith upgrade`, which puts the server back in order, then installs | pass (D): said by the first answer, 23 s after power-on; the command repaired, then installed. The cache was empty, as after any restart of the server |
| 7g | a request written by hand in `/run/basalith/updates/requests` with another version number | refused, nothing is changed | not run on the VM (automated tests) |
| 7h | requests of the page in the browser's network tab: 20 s at rest, then during an update | one read when it opens, then none; one every 2 s during the update; none once it is over | pass: 0 in 20 s at rest, 179 in 541 s during C; no login screen, no loop |

## 8. Uninstall

| # | Check | Expected | Result |
|---|---|---|---|
| 8a | `sudo basalith uninstall --keep-data --yes`, then `systemctl list-unit-files 'basalith-updates-*'` | no `basalith-updates-*` unit or unit file in `/etc/systemd/system`; `/var/lib/basalith/updates.json` kept with `--keep-data` (like the rest of `/var/lib/basalith`), absent without | |

## To note at the end

- The version run, the system (Ubuntu; on Debian, see docs/installation.md,
  "On Debian": 1g, 1k and the automatic restart do not apply there), the date,
  the times in UTC.
- For each fail: the cause, and what was fixed (commit) or opened.
- The measured pooler downtime, and that of the recreated Postgres, for
  `docs/installation.md` ("The interruption").
- Put the server back in its original state: slot, `BASALITH_UPDATES_NETWORK`,
  `unattended-upgrades`, fake `reboot-required`, containers.
