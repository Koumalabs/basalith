# End-to-end verification: modules and alerts (plan 5)

Run during the night of November 13 to 14, 2026 (Paris time, CET, unless
stated otherwise) on the `feat/modules` branch, base `f2dfde8`.

This is the record of a past run, made when the program still used French
names: commands, module names, files and messages are written here with their
current English names and text, and the measured results (times, counts,
hashes) are those of the run.

- **VM**: disposable Lima `basalith-e2e`, Ubuntu 26.04.1 LTS aarch64, kernel
  7.0.0-38 (vz, 4 CPUs, 4 GiB, 20 GiB, `vzNAT` network: the VM is reachable at
  `192.168.64.2`), created by
  `limactl create --name basalith-e2e --vm-type vz --cpus 4 --memory 4 --disk 20 --network vzNAT template:ubuntu-26.04`,
  prepared by `deploy/e2e/prepare-vm.sh` (Pebble `803e83d`, dummy address
  `203.0.113.10`, domain `203-0-113-10.nip.io`). Pebble's root and the test
  authority added to the VM's store. **Deleted at the end** (`limactl delete`),
  with the client container.
- **VM software**: Docker 29.1.3 (Ubuntu's `docker.io` package, installed before
  Basalith for the foreign container), ufw 0.36.2, nftables 1.1.6, OpenSSL 3.5.5.
- **Binaries** (arm64, `CGO_ENABLED=0`, interface built):
  - HEAD, version `v0.5.0` (`make build-linux VERSION=v0.5.0`), then the same
    thing as `v0.5.1` for step 6; rebuilt after each of the two fixes (`8efff1c`,
    `d64ddda`);
  - `v0.5.2`: built to verify `af0e5e0` (D4, `upgrade` v0.5.1 to v0.5.2, point 3).
    The exact commit of the build is not recorded;
  - `v0.5.3`: the one of point 4 (TUI). The exact commit of the build is not
    recorded;
  - the binary of the D5 verification (point 2): built from an **uncommitted**
    tree, before `8c69ee2`. That commit is dated 02:45:53, in the middle of the
    ssh session of point 2 (02:42:59 to 02:46:29): what ran on the VM is not
    proven identical to `8c69ee2`;
  - before plan 5: `df42fbf` (= `main`), version `v0.4.0`, built in a temporary
    worktree.
- **Client**: `deploy/e2e/client.sh` (alpine container on the Mac, going out
  through the host: the VM sees `192.168.64.1`), plus `curl`.
- **Application**: `deploy/e2e/modules.sh app` (container `e2e-app` on the VM,
  Postgres image, host network, talks to the pooler through the domain and
  `sslmode=verify-full`).
- **Alerts**: `deploy/e2e/alerts-mock.py` on `127.0.0.1:18089`,
  `BASALITH_ALERTS_API_URL` added by hand in `/etc/basalith/alerts.conf`.
  Fake token, chat ID and webhook, written to 0600 root files on the VM and
  passed through standard input; they appear neither in a command line nor in
  this document.

No password in an argument: `~/mot-de-passe` (0600) on standard input, project URL
in `~/e2eapp.env`, application environment in `/var/lib/e2e-app/env` (0600). Two
caveats, noted on review:

- during the verification, `modules.sh app start` passed this file through
  `docker run --env-file`: `PGPASSWORD` was therefore copied into the `e2e-app`
  container's configuration, readable with `docker inspect`. Test database and
  disposable VM, but it was not "never". Since `ed717d8`, the file is mounted and
  read inside the container;
- `~/e2eapp.env` was created by a redirection of the user's shell, with its
  umask: the README did not guarantee 0600, and the actual mode is not recorded.
  The README requires `umask 077` since `ed717d8`.

## What is recorded, what is only asserted

The VM is deleted, and the raw outputs were not kept. This document therefore
cannot be completed after the fact; nothing was added to it from memory.

- **Recorded**: the outputs copied into the "Obtained" columns (quoted messages,
  return codes, `ufw status numbered` in (a)), and the counts of the tables.
- **Only asserted**, without the output that proves it:
  - step 5, the central measurement: the **13 readings** of `modules.sh count`
    (01:02:36 to 02:02:39) are not reproduced, only their total is. The script
    that made them, `watch.sh`, **is missing from the repository**: its commands
    are recorded nowhere, it cannot be faithfully reconstructed. The figures "during
    the hour" (`NRestarts`, 114 journal lines, load) come from the same script and
    have the same status;
  - step 2: "fingerprints … back to those from before the switch" is asserted
    without the fingerprints;
  - step 3 and point 2: "`ssh` answers" and "no gap longer than 2 s" are asserted
    without output;
  - point 2: D5 was verified with a binary built from an uncommitted tree (see
    "Binaries").
- **To redo**: the lines marked that way below. They verified D2 and D5 with a
  port read from `pgbouncer.ini`. But step 5 writes that file before restarting
  PgBouncer: after an interrupted step 5, the resume fell back into D2 and D5.
  `e8bb62b` now reads the port in service from `ss`, filtered on the container's
  PID, and `ccd50e8` does the same for `cert reload` and `cert renew`. This code
  has not run on a VM. Redone in "Final pass (HEAD 9a26fc3)", further down.

## 1. Coexistence (§ 9.1)

Setup: `modules.sh web on` (python3 `http.server` on 80 and 443),
`modules.sh foreign on` (`autre-app`, busybox), `modules.sh certs`.

| Command | Expected | Obtained |
|---|---|---|
| `sudo basalith install --yes --domain … --email … --acme-directory … --acme-ca-cert …` (`certificate` and `firewall` on) | refusal, "is listening on 80"; `/etc/basalith` absent; `docker ps -a`: `autre-app` only | OK `✗ Ports and Postgres a program is listening on 80, wanted by Let's Encrypt (certificate module)`, code 1, "Nothing was changed"; `/etc/basalith` absent; `autre-app Up` only |
| `sudo basalith install --yes --without certificate --without firewall --cert /opt/e2e/fourni/valide/fullchain.pem --key …/privkey.pem …` | success | OK in 19 s, "TLS certificate: provided certificate (…), valid until Dec 3, 2026" |
| `docker ps -a` | `autre-app` still running | OK `autre-app Up`, `StartedAt` unchanged |
| from the client: `curl http://203-0-113-10.nip.io:443/` | the fake service answers | OK `faux service` (and `200` on 80) |
| `sudo basalith doctor` | code 0 | OK code 0, "Everything is in order, with 1 non-blocking note(s)" (`✗ Other ports … 80, 443`, see finding C3) |
| `basalith module list` (user, no sudo) | `certificate` and `firewall` disabled | OK `certificate   disabled    to do: get and renew the domain's certificate yourself (for example with certbot), and add basalith cert reload to its renewal`, `firewall      disabled    to do: open the pooler port (6432) and SSH yourself in your firewall or your hosting provider's` |

Findings:

- **C1 (bench and real machine): Ubuntu's `docker.io` blocks the installation.**
  `apt-get install docker.io` (with the recommended packages) pulls in `ubuntu-fan`
  then `dnsmasq-base`, which creates the `dnsmasq` account with ID 999. The first
  try therefore also failed on "the system account dnsmasq has ID 999, the one
  Postgres uses in its container". The check is intended (plan 1) and says what to
  do (`sudo userdel dnsmasq`); that is what was done. Worth knowing for
  coexistence: a server that already has Ubuntu's Docker will hit this refusal. Not
  fixed (outside plan 5).
- **C2: the "Port 80" test queries Let's Encrypt although port 80 is already
  taken.** The same run also displays `✗ Port 80 Let's Encrypt refused the request
  → Run sudo basalith doctor and look at /var/log/basalith/install.log.`: the
  request goes to Let's Encrypt's test environment (here Pebble) although the
  "Ports" check already knows port 80 is held, and `doctor` cannot say anything on
  a machine that is not installed yet. Cost: one more failed validation per
  install attempt (test environment, wide limits). Not fixed; to review in the
  final review.
- **C3: `doctor` puts a cross on the user's web server.** In coexistence (Basalith
  firewall disabled), `✗ Other ports … 80, 443` stays a non-blocking note (code 0).
  It triggers no alert (measured in step 5: a port 9000 outside the list,
  `✗ Other ports`, alert state empty after the verification).

## 2. Switching `certificate` (§ 9.2)

`basalith project create e2eapp > ~/e2eapp.env`, then
`sudo PROJECT_ENV=~/e2eapp.env modules.sh app start` (roots accepted by the
application: the test authority and Pebble's root). `StartedAt` of
`basalith-pgbouncer` read before: `2026-11-13T23:50:23.331155707Z`.

| Command | Expected | Obtained |
|---|---|---|
| `modules.sh web off`, then `sudo basalith module enable certificate --yes --acme-directory … --acme-ca-cert …` | Let's Encrypt (Pebble) replaces the certificate, reloaded with no cut | OK "PgBouncer reloads it without cutting connections" (`The Let's Encrypt certificate replaces yours; PgBouncer reloads it without cutting connections.`), code 0; `openssl s_client -starttls postgres`: `issuer=CN=Pebble Intermediate CA …`; timer `enabled`; `BASALITH_MODULE_CERTIFICATE="on"` |
| `sudo basalith module disable certificate --yes --cert …/valide/fullchain.pem --key …/valide/privkey.pem` | provided certificate reloaded with no cut | OK code 0; `issuer=CN=Autorite de test e2e`; fingerprints of `/etc/basalith/tls/*` back to those from before the switch (fingerprints not recorded); timer `not-found` |
| `modules.sh app report` after both switches (42 s of application) | 0 errors on the persistent connection, 0 failures of new connections | OK 398 successful queries, 0 error lines; 41 new connections, 0 failures |
| `docker inspect -f '{{.State.StartedAt}}' basalith-pgbouncer` | unchanged | OK `2026-11-13T23:50:23.331155707Z` |
| `module enable certificate` (Pebble), then `module disable certificate … --cert …/expire/…` | refusal, nothing changed | OK `Error: The provided certificate expired on Feb 1, 2025.`, code 1 |
| same with `…/domaine/…` | refusal, nothing changed | OK `Error: The provided certificate does not cover 203-0-113-10.nip.io (it covers: db.exemple.com).`, code 1 |
| same with `…/cle/…` | refusal, nothing changed | OK `Error: The key /opt/e2e/fourni/cle/privkey.pem does not match the certificate ….`, code 1 |
| after each of the three refusals: `sha256sum /etc/basalith/tls/*`, `systemctl is-enabled basalith-cert-renew.timer`, `grep MODULE_CERT`, `stat -c %Y basalith.conf` | same as before | OK empty `diff` three times (Pebble's certificate, `enabled`, `on`) |
| `app report` after the refusals (59 s) | 0 errors | OK 562 queries, 0 errors; 58 new connections, 0 failures; `StartedAt` unchanged |

## 3. `firewall` (§ 9.3)

Before: the user's UFW rules for `22/tcp` (SSH) and `80/tcp`, then `ufw --force
enable` (install of steps 1 and 2, `firewall` disabled, `certificate` disabled). Then
`BASALITH_FIREWALL_EXTRA_PORTS="8443"` written by hand.

| Command | Expected | Obtained |
|---|---|---|
| `sudo basalith module enable firewall --yes` right after the manual edit | none | intended refusal: "basalith.conf was modified since the last installation. First run sudo basalith install again to apply it, then run this command again." |
| `sudo basalith install --yes` | success | **FAILED then fixed**: refusal `a program is listening on 5432, wanted by Postgres; … 6432 … ; … 7400 …` on Basalith's own ports (defect D1), fixed in `8efff1c`; OK afterwards ("no other Postgres; 5432, 6432, 7400 free or already Basalith's") |
| `modules.sh listen 8443`, `listen 9000`, `module enable firewall --yes` | none | `a program is listening on 9000: this port will be closed. Add it to the list? Yes (--yes): added to BASALITH_FIREWALL_EXTRA_PORTS, it stays open.`: with `--yes`, a listening port is added to the list (intended, see `docs/troubleshooting.md`). To test a port outside the list, 9000 was started **after** the activation (next lines) |
| `listen 9000` stopped, list reset to `8443`, `install --yes`, `module enable firewall --yes`, then `listen 9000` | none | OK "UFW, open ports: 6432, 8443; SSH stays with your UFW rules" |
| from the client: `nc -vz -w 3 203-0-113-10.nip.io 8443`, `9000` | 8443 reachable, 9000 not | OK `8443 open`; `9000 Operation timed out` (and a local `curl` on 9000 answers: the service is running) |
| `ufw status numbered` | user's rules intact, Basalith's rules commented | OK see (a) below |
| `module disable firewall` in tmux, typing `firewall` | only the `# basalith` lines disappear; `80/tcp` stays; ssh answers | OK `Type "firewall" to confirm: firewall` then `✓ Module firewall disabled.`, code 0; see (b); `ssh` from the client: answer (output not recorded) |
| without UFW (`ufw --force disable`), same run: `module enable firewall --yes` (9000 stopped), `listen 9000` | 8443 reachable, 9000 not | OK table `inet basalith`: `tcp dport 22 accept`, `tcp dport { 6432, 8443 } accept`, policy `drop`; `8443 open`, `9000 timed out`, `6432 open`, `22 open` |
| `module disable firewall --yes` | `nft list table inet basalith` absent; ssh answers | OK `Error: No such file or directory`; remaining tables: Docker's only; `ssh` answers (output not recorded) |

(a) after `module enable firewall` (UFW):

```
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 80/tcp                     ALLOW IN    Anywhere
[ 3] 6432/tcp                   ALLOW IN    Anywhere                   # basalith
[ 4] 8443/tcp                   ALLOW IN    Anywhere                   # basalith
[ 5] 22/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 6] 80/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 7] 6432/tcp (v6)              ALLOW IN    Anywhere (v6)              # basalith
[ 8] 8443/tcp (v6)              ALLOW IN    Anywhere (v6)              # basalith
```

(b) after `module disable firewall`: exactly the four rules from before (`22/tcp`,
`80/tcp`, and their `(v6)`).

Note: with UFW active but no rule for the pooler, the pooler is no longer
reachable from outside (`6432 timed out`) as soon as `firewall` is disabled. That is
what the displayed instruction says ("open the pooler port (6432) and SSH
yourself in your firewall or your hosting provider's").

## 4. Postgres never public (§ 9.4)

`firewall` disabled, UFW disabled: no filtering on the VM.

| Command | Expected | Obtained |
|---|---|---|
| from the client: `nc -vz -w 3 203-0-113-10.nip.io 5432` | failure | OK code 1; `nmap -Pn`: `5432/tcp closed` |
| `ss -ltn` | `127.0.0.1:5432` only | OK `127.0.0.1:5432` |
| `BASALITH_POSTGRES_PORT="5433"` by hand, `sudo basalith install --yes` | success, Postgres on `127.0.0.1:5433` | OK "1 migration aliases repointed to port 5433"; `ss`: `127.0.0.1:5433` only; `BASALITH_BACKEND_PORT="5433"`; `pgbouncer.ini`: `* = host=127.0.0.1 port=5433` |
| from the client: `5432`, `5433` | failure | OK `nmap`: `5432/tcp closed`, `5433/tcp closed`, `6432/tcp open` |
| `upgrade.sh seed` (through `DIRECT_URL`, the migration alias) | answers | OK `1000 rows, md5 5aa14879…` (first try, 12 s after the Postgres restart: `server login has been failing`, see below) |
| `sudo basalith backup run` | success | OK `basalith` (12 KB) and `e2eapp` (24 KB), code 0 |
| application during the change | none | persistent connection: 0 errors; new connections: **12 failures in 12 s** (`timeout expired`, then `server login has been failing, cached error`) |

The 12 s of failures of new connections come from the Postgres restart (changing
its port requires it) and from PgBouncer's `server_login_retry` (15 s by default).
Expected for a Postgres port change; the persistent connection waited with no
error.

## Point 1 of the previous tasks: changing `BASALITH_POOLER_PORT`

`BASALITH_POOLER_PORT="6433"` by hand, then `sudo basalith install --yes`.

| Command | Expected | Obtained |
|---|---|---|
| `sudo basalith install --yes` | success | **FAILED then fixed**: stop at step 3, `The certificate is renewed, but PgBouncer did not reload it: … dial tcp 127.0.0.1:6433: connect: connection refused` (defect D2), fixed in `d64ddda`; OK afterwards: "PgBouncer restarted to listen on port 6433", 12 s. **To redo** with `e8bb62b`: this OK holds for `d64ddda`, which read the port from `pgbouncer.ini`; also to redo after an interrupted step 5 (ini at the new port, PgBouncer still on the old one) |
| `ss -ltnp` | PgBouncer on 6433, no longer on 6432 | OK `0.0.0.0:6433` and `[::]:6433` (`pgbouncer`), nothing on 6432 |
| `sudo basalith doctor` | in order | OK `TLS 1.3 · certificate valid for 203-0-113-10.nip.io`, `pooler open on port 6433`, `fail2ban the basalith-pgbouncer jail watches port 6433` |
| application restarted with the URL on port 6433 (`sed s/:6432\//:6433\//` on `~/e2eapp.env`) | answers | OK 95 queries, 0 errors; 10 new connections, 0 failures |
| from the client: `psql` in `verify-full` on the URL on port 6433; `nc` 6432 | answers; 6432 closed | OK `e2eapp|5433`; 6432 refused, 6433 `open` |

On the old port, the persistent connection is cut when PgBouncer restarts (`SSL
error: unexpected eof`, then `connection to server was lost`) and new connections
fail (20 in 20 s): expected, the application must change its URL.

**Defect D3 (left open)**: `docs/installation.md` says "the installer says so
before applying" (the URLs change; Postgres will restart). After a **manual** edit
of `basalith.conf`, it says nothing: 0 lines "app URLs" or "will restart" in the
outputs of both runs (`grep -c` = 0). `Preview` (`internal/install/install.go`)
compares the file with itself: the warning only appears with `--pooler-port` or
`--postgres-port`. Possible fix: compare with the applied port (the port where
PgBouncer really listens, `poolersetup.RunningPorts`, and not `listen_port` of
`pgbouncer.ini`, written before the restart; Postgres port in service); it touches
the computation of `Preview`'s changes, left to the final review.

## 5. Alerts (§ 9.5), measured over time

`modules.sh mock start`; `alerts configure telegram` and `discord`, values read
from `/root/e2e-telegram` and `/root/e2e-discord` (0600) through standard input;
`BASALITH_ALERTS_API_URL="http://127.0.0.1:18089"` added to `alerts.conf` (still
0600 root); `sudo basalith module enable alerts --yes`.

| Command | Expected | Obtained |
|---|---|---|
| `sudo basalith alerts test` | 2 requests | OK `✓ Telegram: test message sent`, `✓ Discord: …`; `count`: 1 `test` per channel |
| check run at activation, with `✗ Other ports … 9000` (non-blocking note) | no alert | OK 0 requests, state `{"Entries": {}}` |
| `docker stop basalith-pgbouncer` at 01:02:20, then `modules.sh count` every 5 min for **60 real minutes** (`watch.sh`: 13 readings, 01:02:36 to 02:02:39; readings not reproduced and script missing from the repository, see "What is recorded") | exactly 1 request per channel over the hour | OK 2 requests in all: 1 `problem` per channel in slice 1 (check of 01:06:42, `service:basalith-pgbouncer`), then 0 in the 11 following slices |
| `sudo basalith alerts check --now 2026-11-15T00:11:42Z` (first send + 24 h 05) | 1 reminder per channel | OK `alerts: reminder "service:basalith-pgbouncer" sent on telegram` / `discord`; `count`: 1 `reminder` per channel |
| `docker start basalith-pgbouncer` at 02:03:02 | 0 requests at the next check, then 1 `resolved` per channel on the second | OK 02:07:48: nothing; 02:12:48: `resolved` on telegram and discord; `count`: 1 `resolved` per channel |
| fake service stopped, problem created (provided certificate replaced by one valid for 2 days, `sudo basalith cert reload`); check of 02:18:28 | journal: "failed" | OK `alerts: send telegram failed: network unreachable (new attempt in 5 min)`, same for discord |
| `grep -F -f <token, webhook, and their secret parts>` on `journalctl -u basalith-alerts -o cat`, `/var/log/basalith` (recursive) and the whole journal | nothing | OK 0, 0 files, 0 (pattern control: 2 lines found in `alerts.conf`) |
| `systemctl is-failed basalith-alerts.service` | `inactive` | OK `inactive` |
| console and pooler | active | OK `active`, `running` |
| fake service restarted at 02:18:44 | the message goes out at the next check | OK 02:23:47: `alerts: problem "cert" sent on telegram` / `discord`; `count`: 1 `problem` per channel |

During the hour (readings of `watch.sh`, not reproduced; only asserted):

- no unit restarted (`NRestarts=0` for `basalith-pooler-log`, `-collector`,
  `-console`, `-alerts`, `-log-trim`); 12 alert checks, about 5 s each;
- 114 `basalith-*` journal lines in 60 min: 36 for the alerts (3 per check), 9 for
  `basalith-log-trim`, and **one line per minute** from the collector (`collector:
  step failed step=pooler_waiting cause=other`) as long as the pooler is stopped.
  Bounded (1/min), no restart: acceptable, noted for the review of the journal
  cost;
- VM load: `load average` ≤ 0.13.

Finding C5: the text of the certificate alert says "in 1 days" (`the provided
certificate expires on Nov 16, 2026 (in 1 days)`). Plural to fix; not fixed here.
(Since this run, `FormatDays` writes "1 day".)

Finding C6: `alerts check --now` writes future dates into the state (`Sent` and
`LastSeen` on November 15); the following checks, at real time, still gave the right
result (0, then `resolved`). A bench effect, not normal use.

## 6. Upgrade with disabled modules (§ 9.6)

`certificate`, `console` and `backups` disabled (`module disable … --yes`),
`alerts` active. `BASALITH_MODULE_*` saved beforehand in `~/modules-avant.txt`.

| Command | Expected | Obtained |
|---|---|---|
| `sudo basalith upgrade --file ~/basalith-v051 --yes` | "up to date" | OK code 0, `Basalith v0.5.0 → v0.5.1: up to date`, "Installation verified." |
| `grep -cE 'basalith-cert-renew.timer\|basalith-console.service\|basalith-backup.timer'` on the output | 0 | OK 0 |
| `/var/lib/basalith/upgrade-state.json` | `applied` | OK `{"from":"v0.5.0","to":"v0.5.1","phase":"applied",…}` |
| `diff` of the `BASALITH_MODULE_*` before and after | identical | OK empty |

Worth knowing: `upgrade` backs up all the databases before changing the binary,
even with the `backups` module disabled (two `.dump` files written to
`/var/lib/basalith/backups`); and "the pooler was restarted" (new image
`basalith/pgbouncer:v0.5.1`), as before plan 5.

## 7. Collection without the console

`console` disabled since step 6 (`basalith-console`: `inactive`,
`basalith-collector`: `active`).

| Command | Expected | Obtained |
|---|---|---|
| `SELECT count(*) FROM metrics WHERE at > now() - interval '5 min'` at 02:25:05 | between 4 and 6 | OK 6 (one reading per minute, plus one reading at the collector restart by `upgrade`) |
| same query at 02:30:40 | between 4 and 6 | OK 5; `NRestarts=0` |
| `sudo basalith status` | works without the console (the spec, § 4, asks that it keeps working, not that it shows the measurements) | OK modules, containers, console "disabled", fail2ban, firewall, certificate, backups "disabled", projects. `status` shows no measurements, neither before plan 5 (`df42fbf`) nor after: that is not asked. The measurements are in the database; reading them takes the console or `psql` |

## Point 3 of the previous tasks: pre-plan-5 binary put back by hand

Install as v0.5.1 (`alerts` active), then
`sudo install -m0755 ~/basalith-v040 /usr/local/bin/basalith` (`df42fbf`), then
`systemctl restart basalith-collector basalith-pooler-log` (like a machine
reboot).

| Command | Expected (docs/troubleshooting.md) | Obtained |
|---|---|---|
| state of `basalith-collector.service` after 40 s | `failed`, 5 tries, then stop | OK `failed`, `NRestarts=5`, 5 × `Error: unknown command "collect"`, then `Start request repeated too quickly` |
| `basalith-alerts.service` at the next check | (not said) | **fails every 5 min, with no limit**: `Error: unknown command "alerts"`, `Failed with result 'exit-code'`; the timer starts it again endlessly (288 failures a day) and no alert goes out |
| written remedy: `systemctl disable --now basalith-collector` and `… basalith-alerts.timer` | "clear the failure" | **FAILED**: codes 0, timer `inactive disabled`, but `systemctl --failed` still lists `basalith-alerts.service` and `basalith-collector.service`, `systemctl status basalith-collector`: `failed` |
| `systemctl reset-failed basalith-collector basalith-alerts.service` | none | OK `systemctl --failed` empty, `inactive (dead)` |
| "put back in place when you install a version that knows the modules (`sudo basalith upgrade`)": `sudo basalith upgrade --file ~/basalith-v051 --yes` run by v0.4.0 | success | **FAILED**: refusal, "first fix Firewall (the inet basalith table is missing: the server is not filtered)" (v0.4.0 does not know the modules) |
| same command with `--allow-unhealthy` | success, units back | OK `Basalith v0.4.0 → v0.5.1: up to date`; `basalith-collector` and `basalith-alerts.timer` `active enabled`; `BASALITH_MODULE_*` identical; no `inet basalith` table (firewall still disabled) |

`docs/troubleshooting.md` and `CHANGELOG.md` corrected accordingly (`f60b2b9`):
`reset-failed`, repeated failure of the alerts service, `--allow-unhealthy`.

Measured in passing (defect D4): after the `upgrade` of step 6, all the
`basalith*` units were `NeedDaemonReload=yes` ("changed on disk"): step 8 rewrites
the unit files, and without the console nothing runs `daemon-reload`. Fixed
(`af0e5e0`); verified by `upgrade` v0.5.1 to v0.5.2: `NeedDaemonReload=no` for the
six units.

## Point 2 of the previous tasks: a real run with UFW

Machine uninstalled (`uninstall --delete-data`, 0 failures in
`uninstall.sh check delete`, `autre-app` and the provided certificate kept), then
UFW reset with three user rules. An ssh session opened from the client for the
whole run (`while :; do date +%T; sleep 1; done`). Install with `certificate`
(Pebble) and `firewall` on.

| Step | `ufw status numbered` (IPv4 rules; the `(v6)` ones follow the same thing) |
|---|---|
| 0. before the install | `22/tcp`, `80/tcp`, `5000/tcp # mon-app` |
| 1. after `install --yes` | the same, plus `6432/tcp # basalith`. No `80/tcp # basalith`: the user's `80/tcp` rule already covers port 80, Basalith neither duplicated nor modified it |
| 2. `BASALITH_POOLER_PORT="6433"`, `install --yes` | **FAILED then fixed**: `pgbouncer is listening on 6432: this port will be closed. Add it to the list? Yes (--yes): added to BASALITH_FIREWALL_EXTRA_PORTS, it stays open.`, which gave `BASALITH_FIREWALL_EXTRA_PORTS="6432"` and rules `6432/tcp # basalith` **and** `6433/tcp # basalith` (defect D5), fixed in `8c69ee2`. After the fix (list reset to empty, port changed to 6434): `22/tcp`, `80/tcp`, `5000/tcp # mon-app`, `6434/tcp # basalith`; no question; 6433 closed, 6434 reachable from the client. Binary built from an uncommitted tree, before `8c69ee2`. **To redo** with `e8bb62b` (port read from `ss`, no longer from `pgbouncer.ini`), including after an interrupted step 5 |
| 3. `module disable firewall --yes` | `22/tcp`, `80/tcp`, `5000/tcp # mon-app`: same as step 0 (empty `diff`) |
| 4. `uninstall --delete-data --yes` | same as step 0 (empty `diff`) |

ssh session: 204 lines from 02:42:59 to 02:46:29, no gap longer than 2 s
(asserted, output not recorded).
The SSH rule and the user's rules never moved; only the `# basalith` rules
changed.

Finding C2 bis (cost): `install` rerun to apply a setting redoes the "Port 80"
test (a real request to the authority). Without `--acme-directory`, run 2 queried
Let's Encrypt's test environment from the VM (`✗ Port 80 the domain name does not
point to this server (domain not found or wrong IP address)`, code 1, nothing
modified). Each port change therefore costs an ACME request, even when nothing
touches the certificate.

## Point 4 of the previous tasks: TUI, certificate fields

`tui.sh start` (blank machine, v0.5.3), domain and email typed, `Space` on
`certificate`, `Enter`.

| Action | Expected | Obtained (`capture-pane`, `tui.sh cursor`) |
|---|---|---|
| after `Enter` on the modules | cursor on the certificate field | OK `cursor x=37 y=13 visible=1`; screen line 14: `Full certificate (fullchain.pem) /`, column 37 is the start of the input |
| `fourni/valide/fullchain.pem` (relative), `Enter` | refusal in place | OK `Give an absolute path, for example /etc/letsencrypt/live/db.example.com/fullchain.pem.`; cursor `x=64 y=13` (end of the input, same field) |
| absolute path, `Enter` | cursor on the key | OK `cursor x=20 y=14`; line 15: `Key (privkey.pem) /` |
| `privkey.pem` (relative), `Enter` | refusal in place | OK same message, cursor `x=31 y=14` (same field) |
| absolute path, `Enter` | password | OK `Password`, cursor on its line; `C-c`: `Canceled: nothing was changed.`, `/etc/basalith` absent |

Finding C7: on the **key** field, the example of the refusal cites
`…/fullchain.pem`; `…/privkey.pem` would be right. Finding C8: on the first screen,
the domain field shows a grey `d` (the start of the example `db.exemple.com`,
cut off). Not fixed (cosmetic). (Since this run, the refusal of the key field cites
`privkey.pem`.)

## Defects found

| # | Defect | Measure | Outcome |
|---|---|---|---|
| D1 | Ubuntu 26.04's `ss` pads its lines with spaces: no process is attributed to the ports, and rerunning `install` on a running installation fails on 5432, 6432 and 7400 | step 3 | fixed `8efff1c` (test `TestConflicts_ResumedOwnPortsOK_PaddedSS`), verified on the VM |
| D2 | changing `BASALITH_POOLER_PORT` with a provided certificate: `install` stops at step 3 (RELOAD on the new port, `connection refused`) | point 1 | fixed `d64ddda` (`TestStepCert_ProvidedReloadUsesRunningPoolerPort`), verified on the VM; the resume after an interrupted step 5 redid it (port read from `pgbouncer.ini`), fixed in `e8bb62b` and `ccd50e8` (port read from `ss`); redone on the VM in the final pass (point 1, with a provided certificate): OK |
| D3 | after a manual edit of `basalith.conf`, `install` warns neither of the URL change nor of the Postgres restart, unlike `docs/installation.md` | step 4, point 1 | fixed `3d2ba90` (I-4); the URL warning verified in the final pass (point 1); the Postgres restart one not rechecked on a VM |
| D4 | without the console, the units stay `NeedDaemonReload=yes` after `install` or `upgrade` | point 3 | fixed `af0e5e0` (`TestStepConsole_OffReloadsUnits`), verified on the VM |
| D5 | changing the pooler port with `firewall` on and `--yes`: the old port is added to the list and stays open | point 2 | fixed `8c69ee2` (`TestInstallerExposed_OldPoolerPortNotOffered`), verified on the VM with an uncommitted tree; the resume after an interrupted step 5 redid it, fixed in `e8bb62b`; redone on the VM in the final pass (point 1, nftables; under UFW the question no longer exists since C-1): OK |
| D6 | remedy of `docs/troubleshooting.md` for a pre-modules binary: does not clear the failure, does not mention the repeated failure of the alerts nor `--allow-unhealthy` | point 3 | fixed `f60b2b9` (documentation) |
| F-1 | during a pooler port change, every project creation fails from step 1 to step 5 (admin DSN already at the new port); the console answers "Internal error" with no cause in its log | final pass, point 7 (10.4 s, 19 failures out of 19) | known limit, documented; the console now says "The pooler is not answering, maybe because it is changing port: try again in a few seconds. If it lasts, run "sudo basalith doctor"." (503, `pooler_unavailable`); the failure itself remains |

## Summary

| # | Check | Result |
|---|---|---|
| 1 | coexistence: refusal with `certificate`, success without `certificate` or `firewall`, `autre-app` intact, 443 served, `doctor` 0, `module list` without sudo | OK (C1, C2, C3) |
| 2 | `certificate` switch under load: 0 errors, PgBouncer never restarted; three invalid certificates refused without changing anything | OK |
| 3 | `firewall`: 8443 reachable, 9000 not, only the `# basalith` rules removed, `80/tcp` kept, ssh; same with nftables | OK (after D1) |
| 4 | Postgres never public, port 5433, `DIRECT_URL`, `backup run` | OK (D3 open) |
| 5 | alerts: 1 message per channel over 60 real minutes, 1 reminder at +24 h 05, 0 then 1 `resolved`, failed send with no secret and no blocking, resend after the service returns | OK (C5, C6) |
| 6 | `upgrade` with disabled modules | OK |
| 7 | collection without the console: 6 then 5 readings; `status` works | OK |
| P1 | pooler port changed | OK after D2 (D3 open); redone with `e8bb62b` in the final pass: OK |
| P2 | real UFW run | OK after D5 (uncommitted tree); redone with `e8bb62b` in the final pass: OK |
| P3 | pre-plan-5 binary | wrong remedy, fixed (D6); D4 fixed |
| P4 | TUI: cursor on the certificate and the key, relative path refused in place | OK (C7, C8) |

Deviation from the plan: during the hour of step 5, no other step was run on the VM
(the remaining steps touched the pooler, the modules or the binary, and would have
changed what the alerts check measured). The hour was spent writing this document
and running the tests.

## Final pass (HEAD 9a26fc3)

Run on November 14, 2026 between 06:05 and 06:19 (Paris time), on `feat/modules`
at `9a26fc3`, to redo the "to redo" lines (I-6) and to verify on a machine the
fixes of the final review (C-1, I-1, N-1, I-2, I-3, I-5, N-2).

- **VM**: new Lima `basalith-e2e`, Ubuntu 26.04.1 LTS aarch64, kernel 7.0.0-38,
  created by
  `limactl create --name basalith-e2e --vm-type vz --cpus 4 --memory 4 --disk 20 --network vzNAT --tty=false template:ubuntu-26.04`,
  prepared by `deploy/e2e/prepare-vm.sh` (Pebble `803e83d`). Pebble's root and
  `pebble.minica.pem` added to the VM's store. **Deleted at the end**
  (`limactl delete basalith-e2e`), with the client container.
- **Software**: Docker 29.9.3 (installed by Basalith, no preinstalled
  `docker.io`), ufw 0.36.2, nftables 1.1.6.
- **Binary**: `make build-linux VERSION=v0.6.0` on the clean tree of `9a26fc3`
  (sha256 `afebc4a4038fe7e8…`). For the "before" measurement of I-5, a binary built
  the same way from `3d2ba90` (the parent of `5fabd0c`, sha256 `06f805b16024ee39…`),
  in a temporary worktree deleted afterwards.
- **Secrets**: password in `~/mot-de-passe` (0600); fake token, chat and webhook
  drawn at random in `/root/e2e-telegram` and `/root/e2e-discord` (0600), passed
  through standard input; project URLs in `~/e2eapp*.env` files created under
  `umask 077`. In the outputs below, the VM account's name is replaced by
  `<user>` and the DSNs' password by `***` (masked when read, never displayed).
- **Bench scripts**: `deploy/e2e/final-pass/` (`kill5.sh`, `n2b.sh`, `n2c.sh`,
  `console_create.py`), copied as they ran, into the VM's `/tmp` (Lima paths:
  `/home/<user>.guest`).
- **Count of the ACME requests**: `calling handler` lines of Pebble's journal
  (`journalctl -u e2e-pebble`), one per request received.

First thing verified: M-18 did fix step 7 of the first pass (`6f78f8f`). The
`status` line expects "works without the console", and the summary says OK
without "deviation".

### Setup

UFW active with two user rules, and a service on `0.0.0.0:6379` with no UFW rule
(`modules.sh listen 6379`):

```
$ # the user's own SSH rule (22/tcp) is added first, then:
$ sudo ufw allow 80/tcp; sudo ufw --force enable; sudo /opt/e2e/modules.sh listen 6379
$ ss -ltn | grep 6379
LISTEN 0      5            0.0.0.0:6379       0.0.0.0:*
$ sudo ufw status numbered          # ~/ufw-0.txt
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 80/tcp                     ALLOW IN    Anywhere
[ 3] 22/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 4] 80/tcp (v6)                ALLOW IN    Anywhere (v6)
```

New install, `certificate` (Pebble) on, `firewall` disabled:
`sudo ./basalith install --yes --without firewall --domain 203-0-113-10.nip.io --email toi@exemple.com --acme-directory https://localhost:14000/dir --acme-ca-cert /opt/e2e/pebble/certs/pebble.minica.pem < ~/mot-de-passe`
gave code 0, `✓ Basalith is installed.  38 s` (44.26 s measured by `time`),
Pebble from 1 to 24 requests, `ufw status numbered` identical to `~/ufw-0.txt`.
Then `(umask 077; sudo basalith project create e2eapp > ~/e2eapp.env)` and
`modules.sh app start` (persistent connection and a new connection per second,
`verify-full`).

### 1. I-6: pooler port, in nftables mode

Done in nftables mode (UFW disabled, `module enable firewall --yes`, 6379 service
stopped): since C-1, the "this port will be closed" question no longer exists under
UFW, so D5 can only happen with nftables.

| Command | Expected | Obtained |
|---|---|---|
| `BASALITH_POOLER_PORT="6433"` by hand (`sed`), then `sudo basalith install --yes …` | URL warning, PgBouncer restarted on 6433 | OK code 0, 12.83 s. First line: `The pooler port changes from 6432 to 6433: the app URLs change (DATABASE_URL and DIRECT_URL). Copy them again from the console once the installation is finished.` Step 5: `│ PgBouncer restarted to listen on port 6433`, `✓ Pooler and its log copy: TLS on port 6433, mode transaction + migrations access (10 s)`. No question about an exposed port |
| `ss -ltnp \| grep -E ":643[234] "` | pgbouncer on 6433 only | OK `0.0.0.0:6433 … users:(("pgbouncer",pid=45777,fd=6))`, `[::]:6433 … pid=45777,fd=7`; nothing on 6432 |
| `nft list table inet basalith \| grep "tcp dport"`; `grep EXTRA_PORTS basalith.conf` | 6433 open, 6432 not; empty list | OK `tcp dport 22 accept`, `tcp dport { 80, 6433 } accept`; `BASALITH_FIREWALL_EXTRA_PORTS=""` |
| application restarted with the URL on port 6433 (`sed s/:6432\//:6433\//`), `app report` after 10 s | 0 errors | OK `persistent connection: 95 successful queries, 0 error lines`; `new connections: 10 succeeded, 0 failed` |
| from the client: `nc -vz -w 3 203-0-113-10.nip.io 6432`, `6433` | 6432 closed, 6433 open | OK `6432: Operation timed out`; `6433 open` |
| `BASALITH_POOLER_PORT="6434"`, `install --yes` killed (SIGKILL on the whole group) as soon as `pgbouncer.ini` carries `listen_port = 6434` (script `kill5.sh`, polled every 10 ms) | ini at the new port, PgBouncer still on the old one | OK `killed at 06:12:51.448 (ini: listen_port = 6434)`, code 137; the output stops at `│ PgBouncer image and container`; `StartedAt` unchanged (`2026-11-14T05:12:11.832438344Z`); `listen_port = 6434`; `ss`: pgbouncer (pid 45777) on 6433; admin DSN `…@127.0.0.1:6434/pgbouncer`; `tcp dport { 80, 6434 } accept` |
| in that state: `sudo basalith cert renew --force --acme-directory … --acme-ca-cert …` | RELOAD on the port in service (6433) | OK `✓ Certificate renewed, valid until Feb 12, 2027.` / `✓ PgBouncer reloaded it.`, code 0; marker `acme`; certificate served on 6433 = copy on disk (`serial=4900E21AB5180938` on both sides) |
| resume: `sudo basalith install --yes …` | success, no question, list unchanged | OK code 0, 13.01 s; `│ PgBouncer restarted to listen on port 6434`; `grep -c "listening on 6433"` = 0; `ss`: pgbouncer (pid 48909) on `0.0.0.0:6434` and `[::]:6434`, nothing on 6432 or 6433; `BASALITH_FIREWALL_EXTRA_PORTS=""`; `tcp dport { 80, 6434 } accept` |
| same with a **provided certificate** (exact D2): `module disable certificate --yes --cert …/valide/fullchain.pem --key …/valide/privkey.pem`, port 6435 by hand, `install` killed the same way | ini and DSN at 6435, PgBouncer on 6434 | OK `killed at 06:13:35.956 (ini: listen_port = 6435)`, code 137; `ss`: pgbouncer (pid 48909) on 6434; DSN `…@127.0.0.1:6435/pgbouncer` |
| in that state: new provided certificate (same key, `certs bientot`), `sudo basalith cert reload`; then original certificate put back, `cert reload` | RELOAD on 6434 | OK `✓ Provided certificate copied, valid until Nov 16, 2026.` / `✓ PgBouncer reloaded it.`, code 0, served: `notAfter=Nov 16 05:13:44 2026 GMT`; then `… Dec 4, 2026.` / `✓ PgBouncer reloaded it.`, served: `notAfter=Dec  4 05:13:34 2026 GMT` |
| resume: `sudo basalith install --yes` | step 3 reloads the provided certificate (D2), success | OK code 0; `│ PgBouncer is reloading the provided certificate`, `✓ TLS certificate: unchanged (0 s)`, `│ PgBouncer restarted to listen on port 6435`; `ss`: pid 52120 on 6435; `BASALITH_FIREWALL_EXTRA_PORTS=""`; `tcp dport 6435 accept` |
| application on 6435, then from the client `nc` 6433, 6434, 6435 | answers; only 6435 open | OK `96 successful queries, 0 error lines`, `10 succeeded, 0 failed`; `6433: Operation timed out`, `6434: Operation timed out`, `6435 open` |
| `docker inspect -f '{{.State.Pid}}' basalith-pgbouncer` then `ss -ltnpH \| grep -E "pid=$P[,)]"`; `HostConfig.NetworkMode`; `ps -p $P` | the container's PID is the one listening | OK `State.Pid=31349`; `LISTEN 0 128 0.0.0.0:6432 0.0.0.0:* users:(("pgbouncer",pid=31349,fd=6))` and `[::]:6432 … pid=31349,fd=7`; `host`; `31349 pgbouncer pgbouncer /etc/pgbouncer/pgbouncer.ini`. Same agreement at each following reading (45777, 48909, 52120) |

Notes:

- On the old port, the application's persistent connection is cut at the restart
  (`SSL error: unexpected eof while reading`, then `connection to server was
  lost`) and new connections are refused (18 failures in 213 s of application, all
  `port 6432 failed: Connection refused`): expected, the application must change
  its URL. PgBouncer first closes its listening port, then keeps the clients until
  Docker's forced stop (10 s): that is the duration of step 5 (10 s) when an
  application is connected, 1 s with no client.
- **Deviation (minor)**: the resume after the killed step 5 does not repeat the URL
  warning (`The pooler port changes from 6433 to 6434` absent from the second run).
  `Preview` compares with the admin DSN's port, already rewritten by the killed run
  (known deviation, `final-fix-report.md`, I-4). The first run had displayed it.
- Between step 2 and step 5 of a killed run, the firewall only opens the new port
  while PgBouncer still listens on the old one: the pooler is no longer reachable
  from outside until the resume. Expected consequence of an interruption; the resume
  fixes it.

### 2. C-1: UFW and a listening port with no rule

| Command | Expected | Obtained |
|---|---|---|
| new install (`--without firewall`, see "Setup") | no question about 6379 | OK no "listening on 6379" line; `✓ Ports and Postgres no Postgres, no service on 80, 5432, 6432, 7400` |
| `sudo basalith module enable firewall --yes` | no 6379 rule | OK code 0: `UFW is active: your other ports stay managed by your UFW rules.` / `Firewall: UFW, open ports: 80, 6432; SSH stays with your UFW rules · console local only`; `BASALITH_FIREWALL_EXTRA_PORTS=""` |
| `sudo ufw status numbered` after (`~/ufw-A2.txt`) | only `6432/tcp # basalith` added | OK see (c) |
| `sudo basalith install --yes …` rerun | no 6379 rule | OK code 0; `ufw status numbered` identical to `~/ufw-A2.txt` (empty `diff`) |
| from the client: `nc -vz -w 3 203-0-113-10.nip.io 6379`, `6432`; in the VM: `curl http://127.0.0.1:6379/` | 6379 unreachable, the service runs | OK `nc: 203-0-113-10.nip.io (192.168.64.2:6379): Operation timed out`, code 1; `6432 open`; `curl`: `port 6379` |

(c) after `module enable firewall`:

```
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 80/tcp                     ALLOW IN    Anywhere
[ 3] 6432/tcp                   ALLOW IN    Anywhere                   # basalith
[ 4] 22/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 5] 80/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 6] 6432/tcp (v6)              ALLOW IN    Anywhere (v6)              # basalith
```

`80/tcp # basalith` is not added: the user's `80/tcp` rule already covers it.

### 3. I-1 and N-1: disabling `firewall` under UFW with no user rule

Starting state: (c) above, the only pooler rule is `6432/tcp # basalith`. After
each refusal: `ufw status numbered` compared with `~/ufw-A2.txt`,
`BASALITH_MODULE_FIREWALL`, date of `basalith.conf`.

| Command | Expected | Obtained |
|---|---|---|
| `sudo basalith module disable firewall --yes` | refusal with `sudo ufw allow 6432/tcp`, nothing changed | OK code 1: `Error: UFW is active and none of your UFW rules opens port 6432: without the firewall module, Basalith removes its rules and UFW would close it right away.` / `First run sudo ufw allow 6432/tcp, then run sudo basalith module disable firewall again.`; `ufw: identical`, `BASALITH_MODULE_FIREWALL="on"`, `mtime 1794632920` unchanged |
| `sudo basalith install --without firewall --yes` | same | OK code 1: `Setting changed: BASALITH_MODULE_FIREWALL on → off`, checks, then `✗ Preparation` / `UFW is active and none of your UFW rules opens port 6432: … ` / `→ First run sudo ufw allow 6432/tcp, then run sudo basalith install again.`; `ufw: identical`, `"on"`, `mtime` unchanged; Pebble: 0 requests (36 before, 36 after) |
| `BASALITH_MODULE_FIREWALL="off"` by hand, `sudo basalith install --yes` | same | OK code 1, same `✗ Preparation` and same command; `ufw: identical`. The file is put back to `"on"` by hand afterwards |
| TUI (`tui.sh start …`), `Enter`, `Enter`, `Down`, `Space` (`› [ ] firewall`), `Enter`, `p` ("skip" the manual port test) | refusal, nothing changed | OK screen: `✗ Preparation` / `UFW is active and none of your UFW rules opens port 6432: without the firewall module,` / `Basalith removes its rules and UFW would close it right away.` / `→ First run sudo ufw allow 6432/tcp, then run sudo basalith install again.` / `[e2e] exit code: 1`; `ufw: identical`, `"on"` |
| `app report` after the four refusals (62 s of application) | 0 errors | OK `persistent connection: 593 successful queries, 0 error lines`; `new connections: 60 succeeded, 0 failed` |
| `sudo ufw allow 6432/tcp`, then `sudo basalith module disable firewall --yes` | success | OK `Rule updated` (×2); code 0, `✓ Module firewall disabled.`; see (d) |
| `app report` (68 s); from the client: `nc … 6432`; `ssh <user>@203-0-113-10.nip.io 'echo ssh-ok; uptime'` | the app and SSH answer | OK `644 successful queries, 0 error lines`, `65 succeeded, 0 failed`; `6432 open`; `ssh-ok` / ` 06:10:00 up 4 min,  2 users,  load average: 0.17, 0.15, 0.06`, code 0 |

(d) after the deactivation: the user's rule stays, Basalith's is gone.

```
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 80/tcp                     ALLOW IN    Anywhere
[ 3] 6432/tcp                   ALLOW IN    Anywhere
[ 4] 22/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 5] 80/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 6] 6432/tcp (v6)              ALLOW IN    Anywhere (v6)
```

Notes:

- `ufw allow 6432/tcp` on an existing `6432/tcp # basalith` rule answers
  `Rule updated`: UFW replaces the rule (the comment disappears). That is why (d)
  keeps `6432/tcp` with no comment.
- The first `ssh` try failed on `REMOTE HOST IDENTIFICATION HAS CHANGED`: host key
  of the previous VM left in the bench's working folder `known_hosts`. File
  removed, second try above.
- Manual edit: unlike `--without firewall`, no line `Setting changed:
  BASALITH_MODULE_FIREWALL on → off` is displayed (I-4 only compares the ports).
  The refusal, however, is the same.

### 4. I-2: RELOAD failed after a renewal

PgBouncer made unreachable for the RELOAD only, without stopping it (otherwise its
restart would read the new certificate by itself): a separate nftables rule rejects
local connections to `127.0.0.1:6432`, the admin DSN's address. The application and
`doctor`'s handshake go through `203.0.113.10` and are not affected.

| Command | Expected | Obtained |
|---|---|---|
| before: certificate served (`openssl s_client -starttls postgres -connect 203-0-113-10.nip.io:6432`), copy on disk, marker | identical, `acme` | `serial=3C65B6956CD9B9B2 notAfter=Feb 12 05:07:32 2027 GMT` on both sides; `acme` |
| `nft add table inet e2e_block` … `ip daddr 127.0.0.1 tcp dport 6432 reject with tcp reset`; `sudo basalith cert renew --force --acme-directory … --acme-ca-cert …` | RELOAD fails | OK code 1: `` ✗ The certificate is renewed, but PgBouncer did not reload it: PgBouncer console: failed to connect to `user=pgbouncer_admin database=pgbouncer`: 127.0.0.1:6432 (127.0.0.1): dial error: dial tcp 127.0.0.1:6432: connect: connection refused. `` / `→ Run sudo basalith cert renew: it redoes the reload without cutting connections.` (the action of the run was "Run sudo docker restart basalith-pgbouncer: it will read the new certificate."); Pebble: 36 to 48 requests (one full request) |
| `cat /etc/basalith/tls/source`; served; disk | `acme-reload`; served = old | OK `acme-reload`; served `serial=3C65B6956CD9B9B2`; disk `serial=271982D0A21C67A8 notAfter=Feb 12 05:11:04 2027 GMT` |
| `sudo basalith doctor` | reports it | OK code 1: `✗ Certificate       the certificate was renewed, but PgBouncer still serves the old one (until Feb 12, 2027)` / `→ Run sudo basalith cert renew: it redoes the reload without cutting connections.` (the action of the run was "Run sudo docker restart basalith-pgbouncer: it will read the new certificate."); `1 check(s) failed` (the other cross, `✗ Other ports … 6379`, is the non-blocking note of the test service) |
| `systemctl start basalith-alerts.service`; `modules.sh count` | none | 0 requests to the fake service: the alert follows the date of the served certificate (Feb 12, 2027, 89 days), not the result of `doctor`; intended by the code (`certProblemFrom`) |
| rule removed (`nft delete table inet e2e_block`); timer pass: `sudo systemctl start basalith-cert-renew.service` (`ExecStart=/usr/local/bin/basalith cert renew`, without `--force` or a test directory) | RELOAD redone, no ACME request | OK journal: `✓ PgBouncer reloaded the certificate that was already renewed, valid until Feb 12, 2027.`; `Result=success`, `ExecMainStatus=0`; Pebble: 48 to 48 |
| marker; certificate served; PgBouncer's `StartedAt`; `doctor` | `acme`; new; PgBouncer never restarted | OK `acme`; `serial=271982D0A21C67A8 notAfter=Feb 12 05:11:04 2027 GMT`; `2026-11-14T05:07:45.176032188Z` (the install's); `✓ Certificate       valid until Feb 12, 2027 (89 days)` |
| `app report` (164 s, the whole run) | 0 errors | OK `1551 successful queries, 0 error lines`; `157 succeeded, 0 failed` |

Not verified on the VM: the "14j" alert when the **served** certificate expires
soon while the copy is new (Pebble issues 90-day certificates). The path is covered
by `TestDetect_CertServedOlderThanCopy`.

Note: the action displayed by `cert renew` and `doctor` was `sudo docker restart
basalith-pgbouncer`, which cuts the current connections, whereas `sudo basalith
cert renew` (or the next timer) redoes the RELOAD with no cut (measured above).
Not fixed: a wording choice to settle. (Since this run, the displayed action is
`sudo basalith cert renew`.)

### 5. I-3: common lock during an open install interface

Setup: fake alerts service, `alerts configure telegram` and `discord` through
standard input, `BASALITH_ALERTS_API_URL` added by hand, `module enable alerts
--yes`, `alerts test` (`✓ Telegram: test message sent`, `✓ Discord: …`; `count`: 1
`test` per channel), then `module disable backups --yes` (so that `enable` has
something to do).

| Command | Expected | Obtained |
|---|---|---|
| `tui.sh start …` (first screen: `Domain name  203-0-113-10.nip.io`), then `sudo basalith module enable backups --yes` | refusal, lock message | OK code 1: `Basalith enables the backups module: every night around 3:00.` / `Error: Another Basalith command (installation, update, uninstall, module, certificate or alerts) is already running (lock /var/lib/basalith/upgrade.lock): wait for it to finish, then run again.`; `BASALITH_MODULE_BACKUPS="off"` |
| `sudo systemctl start basalith-alerts.service`; `journalctl -u basalith-alerts.service --since …`; `systemctl show -p Result -p ExecMainStatus` | run skipped, code 0 | OK `basalith[42432]: Run skipped: another Basalith command is running (lock /var/lib/basalith/upgrade.lock); the next timer run will do the work.` / `Deactivated successfully.`; `Result=success`, `ExecMainStatus=0` |
| TUI closed (`C-c`: `Canceled: nothing was changed.`, code 130), same service restarted; `module enable backups --yes` | normal run; activation | OK code 0, no "skipped" line; `✓ Module backups enabled.`, code 0 |

Over the whole session, the alerts service's journal counts 3 skipped runs:
06:10:30 (above), 06:10:33 (timer, TUI still open), 06:17:06 (timer, during a
reinstall). No other send than the two test messages (`count`: `total: 2 requests`).

### 6. I-5: ACME test skipped when the certificate is valid for more than 30 days

| Command | Expected | Obtained |
|---|---|---|
| `sudo basalith install --yes --acme-directory … --acme-ca-cert …` with nothing changed, `certificate` on, Pebble certificate valid for 90 days | no. 5 "skipped", 0 requests | OK code 0: `✓ Port 80           skipped: certificate valid until Feb 12, 2027`; every step `already done`; `duration 0.14 s`; Pebble: 24 to 24 |
| before the fix: same command with the `3d2ba90` binary (without `5fabd0c`) | none | code 0: `✓ Port 80           reachable from the Internet (real test with Let's Encrypt)`; `duration 6.28 s`; Pebble: 24 to 36, one full request: `GET /dir`, `HEAD /nonce-plz`, `POST /sign-me-up`, `POST /order-plz`, `POST /authZ/` (×3), `POST /chalZ/`, `POST /finalize-order/`, `POST /my-order/` (×2), `POST /certZ/` |
| HEAD put back (`sudo ~/basalith install --yes …`, see below) | same as the first reading | OK `skipped: certificate valid until Feb 12, 2027`, `duration 0.14 s`, Pebble 36 to 36 |

Cost avoided per `install` rerun: 12 requests to the authority, a new ACME account
and a certificate issued then thrown away; 6.1 s.

Worth knowing for the bench: `install` run from another path copies itself to
`/usr/local/bin/basalith`. The run with the old binary therefore replaced it
(`06f805b16024ee39`); the rerun through `~/basalith` (HEAD) put it back
(`afebc4a4038fe7e8`, verified by `sha256sum`).

### 7. N-2: lock of `projects.ini`

| Command | Expected | Obtained |
|---|---|---|
| `sudo find / -xdev -name .projects.lock -exec stat -c '%n %a %U:%G' {} \;` | 0600, the console's owner | OK `/etc/basalith/pgbouncer/aliases/.projects.lock 600 basalith:basalith` (`aliases` folder: `2775 basalith:basalith-pgbouncer`). The real path is under `/etc/basalith/pgbouncer`, not under `/var/lib/basalith` |
| `install --yes` redoing all the steps without changing the port (`BASALITH_FIREWALL_EXTRA_PORTS="8443"` by hand, `n2b.sh`), during 40 creations through the console API (same requests as the browser: `POST /api/v1/session`, then `POST /api/v1/projects`) and 10 through `sudo basalith project create`, chained with no pause | both succeed | OK `install` 06:15:51.181 to 06:15:53.730, code 0; `cli: 10 created, 0 failures` (06:15:51.188 to 06:15:52.528); console: `cb1` to `cb29` created (201), then `Connection refused`: step 8 restarts the console (`Stopping basalith-console.service` … `Console on http://127.0.0.1:7400` at 06:15:53.779); the 39 aliases created are in `projects.ini` |
| **`install --yes` after `BASALITH_POOLER_PORT` changed by hand** (6432 to 6433, application connected), one creation per second through the console and one through the command line for 25 s (`n2c.sh`) | both succeed | **FAILED** `install` 06:17:24.770 to 06:17:37.327, code 0, PgBouncer restarted at 06:17:35.35 (`StartedAt`). All the creations in between fail: command line `k4` to `k12` (06:17:25.174 to 06:17:34.466, 9 out of 9): `Error: creating project k4: adding the PgBouncer alias: reloading PgBouncer: PgBouncer console: failed to connect to …`; console `w4` to `w13` (06:17:25 to 06:17:36, 10 out of 10): `500 {'code': 'internal', 'message': 'Internal error, see the console log.'}`; then `w14` refused (console restart). Before (`k1`-`k3`, `w1`-`w3`) and after (`k13`-`k25`, `w15`-`w25`): all succeeded |
| after that run: databases, roles and aliases of the failed creations; recreate `k4` | nothing left behind; recreation possible | OK `0`, `0`, `0`; `k4 recreated: ok` |

**Defect F-1 (left open)**: during a pooler port change, every project creation
fails from step 1 (the admin DSN is rewritten at the new port) until PgBouncer's
restart at step 5: **10.4 s measured** with an application connected (PgBouncer
waits 10 s for its clients before the forced stop), 19 failed creations out of 19
in the window. The failure is clean (nothing left behind, recreation works), the
command line gives the cause, but the console answers "Internal error" and its log
only has `msg="internal error" … step=engine`, without the cause. It is not the
lock (N-2, verified by the previous line): it is the same defect as D2 for the
projects engine. The D2 fix (port read from `ss` according to the container's PID)
cannot be reused as is: the console runs as user `basalith`, with no `docker
inspect` nor `ss -p` on a process of another account. Leads: rewrite the admin DSN
at step 5 only, or retry the RELOAD on the old port. Outside the "small and safe"
fixes of this pass.

### 8. Uninstall under UFW

Back to UFW mode: `module disable firewall --yes` (nftables), user rule
`ufw allow 5000/tcp comment mon-app`, `ufw --force enable`,
`module enable firewall --yes` (`Firewall: UFW, open ports: 6432, 8443; SSH stays
with your UFW rules`). ssh session held from the client for the whole uninstall
(`while :; do date +%T; sleep 1; done`).

| Command | Expected | Obtained |
|---|---|---|
| `sudo ufw status numbered` before (`/root/ufw-U0.txt`) | none | see (e) |
| `sudo basalith uninstall --keep-data --yes` | user's rules and SSH intact, only the `# basalith` rule removed | OK for the firewall: `Basalith UFW rules removed: 8443/tcp. Your own UFW rules were not touched.`; `Firewall rules: removed`. **Code 1** for another reason: `Image postgres:18.6: the command "docker rmi postgres:18.6@sha256:e3d24f69…" failed (code 1): Error response from daemon: conflict: unable to delete e3d24f6906d0 (cannot be forced) - image is being used by running container 4847d2d2b727` |
| `ufw status numbered` after, compared with (e) without the numbers and without the `# basalith` lines | identical | OK empty `diff`; see (f) |
| `uninstall.sh check keep` | none | `OK` everywhere (units, `basalith-*` containers, ports, `inet basalith` table absent, fail2ban, accounts, binary, data kept 627M) except `FAIL  1 images left` (`postgres <none> … e3d24f6906d0`) |
| ssh session | no gap | OK 20 lines, 06:16:18 to 06:16:37, one per second with no gap (uninstall 06:16:21 to 06:16:25) |
| `docker ps`; `modules.sh app stop`, then `sudo ~/basalith uninstall --keep-data --yes` | none | `4847d2d2b727 e2e-app postgres:18.6`: this is the bench's `e2e-app` container, started on Postgres's image. Stopped, the second uninstall exits with code 0 (`Image postgres:18.6: removed`); `check keep` without `FAIL`; UFW unchanged |

(e) before:

```
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 80/tcp                     ALLOW IN    Anywhere
[ 3] 6432/tcp                   ALLOW IN    Anywhere
[ 4] 5000/tcp                   ALLOW IN    Anywhere                   # mon-app
[ 5] 8443/tcp                   ALLOW IN    Anywhere                   # basalith
[ 6] 22/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 7] 80/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 8] 6432/tcp (v6)              ALLOW IN    Anywhere (v6)
[ 9] 5000/tcp (v6)              ALLOW IN    Anywhere (v6)              # mon-app
[10] 8443/tcp (v6)              ALLOW IN    Anywhere (v6)              # basalith
```

(f) after:

```
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 80/tcp                     ALLOW IN    Anywhere
[ 3] 6432/tcp                   ALLOW IN    Anywhere
[ 4] 5000/tcp                   ALLOW IN    Anywhere                   # mon-app
[ 5] 22/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 6] 80/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 7] 6432/tcp (v6)              ALLOW IN    Anywhere (v6)
[ 8] 5000/tcp (v6)              ALLOW IN    Anywhere (v6)              # mon-app
```

**Deviation (left open, to settle)**: a Postgres image used by a user's container
makes `uninstall` exit with code 1 ("incomplete"), although everything else is done
and keeping the image is the only possible thing. Here the container is the
bench's; on a real machine, it can be another service on the same official image.
Saying "kept: used by the container …" would be more accurate than an error.
(Since this run, `uninstall` keeps such an image and says `image postgres:18.6
kept: another container uses it`.)

### Off-topic measurements

- At rest, after the reinstall (`--keep-data`): **0 lines** of `basalith*` journal
  in 20 s; `NRestarts=0` for `basalith-console`, `-collector`, `-pooler-log`;
  `RestartCount=0` for both containers; `load average: 0.14, 0.22, 0.15`.
- Fake alerts service over the whole session (06:10 to 06:18): 2 requests, the two
  test messages.
- ACME requests counted: 23 requests to Pebble for the new install (the port 80 test
  then the certificate), 12 for the run with the pre-I-5 binary, 12 for the
  `cert renew --force` of point 4; the one of point 1, intended too, was not counted.
  None for an `install` rerun at HEAD (three readings), none for the timer.

### Summary of the final pass

| # | Check | Result |
|---|---|---|
| 1 | I-6: port changed by hand (warning, `ss`, app); resume after a killed step 5, with Let's Encrypt and with a provided certificate; `State.Pid` in `ss` in `host` network | OK (minor deviation: warning not repeated at the resume) |
| 2 | C-1: no 6379 rule from `install --yes` nor `module enable firewall --yes`; 6379 unreachable | OK |
| 3 | I-1, N-1: four identical refusals, nothing changed, app with no errors; success after `ufw allow 6432/tcp`, app and SSH | OK |
| 4 | I-2: `acme-reload`, `doctor` reports it, RELOAD redone by the timer with no ACME request, new certificate served | OK ("14j" alert of the served one not verifiable with Pebble) |
| 5 | I-3: refusal of `module enable` and skipped alerts run (code 0) during an open TUI | OK |
| 6 | I-5: no. 5 skipped, 0 requests, 0.14 s against 6.28 s and 12 requests before | OK |
| 7 | N-2: `.projects.lock` 0600 `basalith:basalith`; creations during `install` | OK for the lock; **FAILED F-1** during a pooler port change (open) |
| 8 | uninstall: user's UFW rules and SSH intact | OK (code 1 caused by the image held by the bench's container: open deviation) |

The "to redo" lines of points 1 and 2 of the first pass (D2 and D5 with `e8bb62b`
and `ccd50e8`) are redone in point 1 above.

## Cache module: manual checklist (Valkey)

**Partly run** on December 7, 2026 (results at the end of this section). This
is the list to follow on a real Linux server (a disposable VM) before the cache
ships. Write the date, the commit and the result of each
line when you run it. Use the doc example names (`vps-prod.exemple.fr`,
`203.0.113.0/24`) in anything you copy out of here. Never paste a cache
password into this file.

Items 6 and 15 to 19 were rewritten for the cache accesses (one per app
environment, independent of the databases), which replaced the cache of each
database; item 21 now asks to keep writing.

### Enable

1. On a server where the module is off (a fresh install, then an `upgrade`
   of an existing server): `sudo basalith module list` shows `cache` off, port
   6380 is not listening (`ss -ltn`), no `basalith-valkey` container.
2. `sudo basalith module enable cache`: the container `basalith-valkey` runs,
   `ss -ltnp` shows `valkey-server` only on 6380, no plain port 6379.
3. The installer shows `nc -vz <address> 6380` and waits; open the port at the
   hosting provider, run the command from a laptop: the connection succeeds.
4. `sudo basalith doctor`: the `Cache` line is green.
5. With nftables, `sudo nft list ruleset` has the per-IP new-connection limit
   (30 per second, burst 60) on 6380, IPv4 and IPv6. With UFW, only the allow
   rule, and the installer says there is no limit.

### Connect from a laptop

6. Create an access: **Cache**, **New access**, name `myapp` (or
   `sudo basalith cache create myapp`). The credentials are shown once
   (`REDIS_URL`, the prefix `myapp:`, and `REDIS_CA` without a domain); the
   command line prints `REDIS_URL=` and `REDIS_KEY_PREFIX=` on the standard
   output and the reminders on the error output. Refused: `MyApp`, `my:app`,
   `default`, `basalith-x`, a 49-character name, and `myapp` again. Two creates
   of the same new name at once (console and command line): one succeeds, the
   other says the access already exists; two different names at once both
   succeed.
7. `redis-cli --tls -u "rediss://myapp:<password>@<address>:6380" PING` answers
   `PONG` (add `--cacert <file>` with the certificate from the Connect panel
   when the server has no domain).
8. `SET myapp:a 1`, `GET myapp:a`, `INCR myapp:n`, `EXPIRE myapp:n 60`: all
   work.
9. Refused with `NOPERM`: `SET other:a 1` (another prefix), `KEYS *`, `SCAN 0`,
   `FLUSHDB`, `FLUSHALL`, `INFO`, `DBSIZE`, `SELECT 1`, `PUBLISH c m`.
10. `CLIENT TRACKING ON BCAST` is refused (`NOPERM`).
11. `EVAL "return redis.call('get','other:a')" 0` is refused (`NOPERM`).
12. A Lua `while true do end` through `EVAL` is killed within about 2 seconds
    after the 1-second threshold, even with Postgres stopped
    (`EVAL "while true do end" 0` returns an error, other accesses keep
    answering), and the `Cache` alert "a Lua script ran for more than 1
    second…" arrives within a few minutes.
13. With an ioredis app (`keyPrefix`, `enableReadyCheck: false`) and
    `rate-limiter-flexible`: no warning on connection, the 6th `consume` of 5
    points is rejected, the keys are under `myapp:rl:`.
14. Without a domain: the same app without `REDIS_CA` fails with a certificate
    error; with `tls: { ca: process.env.REDIS_CA }` it works.

### Console

15. The unix socket `/run/basalith/valkey/valkey.sock` is reachable by the
    console on a real Linux host: the **Cache** page shows the Valkey card
    (memory used out of the limit, connected clients, evicted keys, failed
    logins of the last 10 minutes) and the accesses with their connected
    clients (an app connected on `myapp` counts there) and their creation
    date; the sidebar entry shows the number of accesses.
    `sudo basalith cache list` shows the same names and clients. With the
    module off, the page explains the command to run
    (`sudo basalith module enable cache`) and `cache create` refuses with it.
16. **New password** on `myapp` (or `sudo basalith cache password myapp`): the
    old password stops working at once (clients cut), the new one works, the
    keys stay. No Postgres password changes.
17. Create `myapp-dev` too: `myapp` cannot read `myapp-dev:a` and the reverse.
    Delete `myapp-dev` (typed name, or `sudo basalith cache delete myapp-dev
    --confirm myapp-dev`): its clients are cut, its keys are gone, its login
    is refused, the keys of `myapp` are untouched. Creating, deleting and
    restoring a database do not change the accesses or their keys.
18. Interrupted delete: fill an access with many keys, start its delete and
    pause Valkey during the erase (`sudo docker pause basalith-valkey`, then
    `unpause` once the delete has failed). The access stays listed with
    **Deletion not finished** (`deletion not finished` in `cache list`), its
    login is refused, **New password** and creating the same name are refused;
    **Delete** again finishes it.
    Also measure the delete time on an access with millions of keys (fill it
    with a pipelined loop of `SET`): each attempt erases keys from a scan that
    restarts from the start of the keyspace, within 10 s, so note how many
    attempts it takes and the time of each.
19. A user made by hand through the admin socket with other rules (for example
    `ACL SETUSER handmade on >… ~handmade:* ~other:* +@all`) shows with
    **Custom rules** (`custom rules` in `cache list`), with only **Delete**;
    `cache password handmade` is refused; delete removes it.

### Operations

20. `sudo basalith cert renew --force` (or a domain change): Valkey serves the
    new certificate without restart, `doctor` stays green.
21. Fill the memory **and keep writing** (`SET` large values in a loop) for 30
    minutes: keys are evicted, the **Cache** page shows the evictions; after 30
    minutes full with evictions going on, the `Cache` alert "more than 95% of
    the cache memory used…" (it needs evictions all along: a cache that fills
    once and stops being written does not raise it).
22. Failed logins above 100 in 10 minutes: the `Cache` alert "N failed logins
    on the cache…".
23. `sudo docker restart basalith-valkey`: the accesses and their passwords
    survive, the cache is empty, apps reconnect.
24. `sudo basalith install --without cache` and `sudo basalith upgrade` with the
    module hand-edited off: both refuse, nothing changes.

### Disable

25. `sudo basalith module disable cache`: asks for `remove cache`; the container,
    the accesses, the port rule and the limit rule are gone; the databases
    and their data are untouched; the apps' `REDIS_URL` fails;
    `/etc/basalith/valkey`, the socket `/run/basalith/valkey/valkey.sock` and
    `BASALITH_VALKEY_ADMIN_PASSWORD` in `basalith.conf` are gone.
    `BASALITH_VALKEY_ADMIN_PASSWORD` reappears in `basalith.conf` after a later
    install or upgrade: by design, `loadConf` generates it (a new value) even with
    the cache off.
26. `sudo basalith uninstall`: no `basalith-valkey` container, image, user, or
    `/etc/basalith/valkey` and `/var/lib/basalith/valkey-acl` left.

### Run of December 7, 2026 (cache accesses, `64ca530`)

Run on December 7, 2026 between 02:51 and 03:50 (Paris time), on `main` at
`64ca530`.

- **Server**: the owner's production server (not a disposable VM), Ubuntu
  26.04.1 LTS x86_64, kernel 7.0.0-44, Docker 29.10.0, UFW 0.36.2, domain with a
  public certificate (written `vps-prod.exemple.fr` here). Upgraded with
  `sudo basalith upgrade --file` from `v0.1.0-29-gae60853` (the cache of each
  database) to `v0.1.0-52-g64ca530`. That server had no cache user before the
  upgrade, so the takeover of old users was not seen.
- **Client**: `valkey-cli` 9.2.1 (the pinned image) on the server itself, through
  the public name and port 6380 in TLS, with the system CA bundle. Port 6380 is
  not open at the hosting provider yet: nothing was tried from outside.
- **Secrets**: credentials written to `/tmp` files read by the client, never
  displayed (passwords masked as `***`), deleted at the end.
- **Cleanup**: every test access deleted (Valkey back to `basalith-admin` and
  `default`, 0 keys), test files and backup folders of the test databases
  removed; the owner's databases untouched.

| # | Result |
|---|---|
| 1–5 | not rerun (module already on; run on December 6) |
| 6 | OK: stdout `REDIS_URL=` and `REDIS_KEY_PREFIX=myapp:`, reminder on stderr, no `REDIS_CA` (domain); `MyApp`, `my:app`, `default`, `basalith-x`, 49 characters and `myapp` again refused with their messages. Three processes creating `race` at once: 1 success, 2 "already exists"; `par-a` and `par-b` at once: both succeed. Console side not tried (no session), the `basalith` user takes the lock (`flock -n`) |
| 7–11 | OK: `PONG`; `SET`, `GET`, `INCR`, `EXPIRE` work; `NOPERM` on `SET other:a`, `KEYS`, `SCAN`, `FLUSHDB`, `FLUSHALL`, `INFO`, `DBSIZE`, `SELECT 1`, `PUBLISH`, `CLIENT TRACKING ON BCAST`; `EVAL` reading `other:a`: "ACL failure in script" |
| 12–14 | not rerun (rule and watchdog unchanged; run on December 6) |
| 15 | OK on the command line: a client blocked in `BLPOP` counts 1 in `cache list`; the console page not seen (to do by the owner) |
| 16 | OK: `cache password myapp` cuts the connected client, the old password gets `WRONGPASS`, the new one `PONG`, `myapp:a` kept |
| 17 | OK: `myapp` and `myapp-dev` get `NOPERM` on each other's keys; deleting `myapp-dev` cuts its client, refuses its login, erases `myapp-dev:a` (`EXISTS` 0), keeps `myapp:*`; creating and deleting a database leaves the Valkey users and keys as they were (restore not tried) |
| 18 | OK: 2 million keys in `bulk`, Valkey paused 0.6 s after the delete started: "Valkey took too long to delete the keys of bulk…" after 13 s, 890,966 keys left, `deletion not finished`, login refused, `cache password` and `cache create bulk` refused; `cache delete` again: done in 0.6 s, 0 keys left. Uninterrupted delete of 2 million keys: 1.1 s, in one attempt |
| 19 | OK: `handmade` (`~handmade:* ~other:* +@all`) listed `custom rules` without a date, `cache password` refused, delete removes the user and `handmade:k`, `other:k` kept |
| 20 | OK: `cert renew --force` prints "PgBouncer and Valkey reloaded it."; port 6380 serves the new certificate (`notBefore` of the renewal) without a restart; `doctor` green |
| 21 | OK: 1 KB values written for 40 minutes (4.7 million keys, 4.1 million evicted), memory at the 785 MB limit from about 02:58; the "cache-full" alert sent on Discord at 03:31 |
| 22 | OK: 120 `AUTH` with a wrong password; "cache-auth" sent on Discord at 02:59, resolved at 03:15 |
| 23 | OK: after `docker restart basalith-valkey` the accesses and their passwords work, `myapp:a` is gone |
| 24 | OK for `install --without cache --yes`: refused with "Run the command again without --without cache (or with the cache box checked)…", `basalith.conf` unchanged (same checksum), container still running. Upgrade with the module hand-edited off not rerun |
| 25–26 | not run: they remove the module or Basalith from a production server |

