# Installer verification (spec section 10)

A list to run through on a disposable machine before every release: an Ubuntu
24.04 / 26.04 or Debian 12 / 13 VM with systemd and a real kernel (not a
container), and a test subdomain. Each step gives the command, the expected
result and a checkbox.

- **With a provided VM** (reinstalled VPS, cloud VM): Let's Encrypt staging,
  then production.
- **Otherwise**: a local VM (Lima), Pebble as the ACME authority and a test DNS.
  The scripts and how to use them are in [`deploy/e2e/`](../deploy/e2e/README.md).

In the commands: `<domain>` is the test domain, `<ip>` the address of the VM
reachable from the computer.

## The list

### 1. Copy and launch

`make build-linux`, copy the binary (`scp bin/basalith-linux-<arch>`), then
`sudo ./basalith install` in a real terminal.

- [ ] Expected: the interface opens, in color, cursor in the first field; the
  domain, the email and the password (twice) can be typed.

### 2. Checks

- [ ] **Port 80 closed** at the hosting provider (with Pebble:
  `deploy/e2e/block80.sh on`) gives `✗ Port 80` with the cause and the `Fix` "Open
  80/tcp …". Open it again, Enter gives `✓`.
- [ ] **ACME authority unreachable** (Pebble stopped) gives `✗` with a message.
- [ ] **Pooler port**: `nc -vz <domain> 6432` from the computer gives `✓` (a
  connection from a private address does not count; `p` skips it).
- [ ] No stray line (a library's log) is printed on the screen.

### 3. Full installation

- [ ] The 9 steps pass (the Cache step says `skipped: module off` without `--with cache`); the final screen gives the `ssh -L` tunnel, the console
  address and the account.
- [ ] Total time noted. Goal: under 5 min excluding DNS.
- [ ] The database files (`/var/lib/basalith/postgres/18/docker`) are readable
  neither by `basalith` (console) nor by `basalith-pgbouncer`:
  `sudo -u basalith ls …` gives denied.
- [ ] No secret in `ps` during the installation, nor in `install.log`, nor in
  the system journal.

### 4. Interruption and resume

- [ ] Ctrl-C during step 4 gives "Canceled: run "sudo basalith install" again to
  resume; the steps already done will not be redone.", steps 1 to 3 kept in
  `/var/lib/basalith/install-state.json`.
- [ ] `sudo basalith install` gives steps 1 to 3 "already done", step 4 finishes
  with no duplicate (container already created), secrets unchanged.

### 5. From the computer

- [ ] The `ssh -L` tunnel shown opens the console.
- [ ] Sign in, create a project.
- [ ] `psql "<DATABASE_URL>"` and `psql "<DIRECT_URL>"` (`sslmode=verify-full`)
  work from outside, over TLS 1.2 or later.
- [ ] A Prisma app (the "Prisma 7" tab of the console) runs its migrations on
  `DIRECT_URL` and its queries on `DATABASE_URL`.

### 6. From outside

- [ ] `nmap -Pn -p 1-10000 <domain>`: only 22 (or the SSH port), 80 and 6432
  are reachable.
- [ ] `psql` to 5432 fails.
- [ ] A superuser (`postgres`) through the pooler is refused.
- [ ] `pgbouncer_admin` (and `pgbouncer_auth`) through the pooler are refused.
- [ ] Without TLS (`sslmode=disable`), refused.

### 7. Password attempts

- [ ] Six wrong passwords from one IP gives it is banned
  (`sudo fail2ban-client status basalith-pgbouncer`) at the 5th failure within
  10 min; SSH stays reachable. `sudo fail2ban-client set basalith-pgbouncer unbanip <ip>`
  gives connections work again.

### 8. Reboot

- [ ] After a reboot: containers restarted, table `inet basalith` present,
  `sudo basalith doctor` gives "Everything is in order.", the URLs work.

### 9. Backup and restore

- [ ] `sudo systemctl start basalith-backup.service` gives one dump per database
  (and `basalith`), `0640 root:basalith`, visible in the console ("Last backup").
- [ ] `sudo basalith restore <database>` gives new database
  `<database>_restore_<YYYYMMDD>` with the data, new password shown once.
- [ ] `sudo basalith restore <database> --replace` (name typed again):
  database replaced, the old password still works.

### 10. Certificate

- [ ] `sudo basalith cert renew --force` gives new certificate served by the pooler
  (serial number changed), a connection opened before keeps working after.

### 11. Console

- [ ] Project list, `/api/v1` requests over 20 s: tab visible at most 4 (+
  `session` at load), tab hidden 0.

### 12. Update from a version without the explorer

- [ ] New key `BASALITH_EXPLORER_PASSWORD` in `/etc/basalith/basalith.conf`:
  after replacing the binary, run `sudo basalith install` again, which
  generates it and creates the roles `basalith_x_<project>`. Without it,
  `cert renew` and `doctor` work, but the console and the `project`, `restore`
  and `backup run` commands refuse to open the projects, saying so: the night's
  backup then copies only the `basalith` database and exits with an error
  (visible in `systemctl status basalith-backup`), with the instruction to run
  `install` again.

### 13. Without a domain

On a disposable VM, `sudo ./basalith install --yes --email <address>` with no
`--domain` (`--ip <ip>` behind NAT).

- [ ] Checks: "Address" replaces "DNS", "Port 80" says `no domain: not needed`,
  and nothing calls Let's Encrypt.
- [ ] The end of the installation and `sudo basalith status` give
  `Certificate: self-signed, fingerprint <SHA-256>` and `Domain  none`. The
  fingerprint equals `openssl s_client -connect <ip>:6432 -starttls postgres`
  piped to `openssl x509 -noout -fingerprint -sha256`.
- [ ] `sudo basalith doctor` shows a "Domain" note and still says "Everything
  is in order."
- [ ] Per tool, the query string of the Connect page connects: psql
  `sslmode=require`, node-postgres, Prisma 7 and Drizzle `sslmode=no-verify`,
  Prisma 6 and postgres.js `sslmode=require`. `sslmode=disable` is refused.
- [ ] With `basalith-server.pem`, psql `sslmode=verify-full&sslrootcert=...`
  connects.
- [ ] `sudo basalith install` run again keeps the same fingerprint.
- [ ] `sudo basalith domain set <domain>` (DNS record created, port 80 open)
  gives the domain; `doctor` loses the note; a connection opened before keeps
  working; a client with `sslmode=require` still connects; a client that pins
  `basalith-server.pem` no longer does.
- [ ] The same from the console (Server > Domain).
- [ ] `sudo basalith upgrade --file <binary older than the first version that
  knows this mode>` on the server before the domain is added gives "This server
  has no domain" and changes nothing.

## Run of 2026-11-11 (task 16)

Machine: Lima VM `basalith-e2e`, Ubuntu 24.04.5 aarch64 (vz, 4 CPUs, 4 GiB,
20 GiB), Pebble (commit `5caaab3`) in the VM, domain `203-0-113-10.nip.io`.
Mode: full-screen interface, driven in tmux (110×45, `xterm-256color`),
screenshots with ANSI colors. Two installations:

- **Pass 1**: binary `ebdeba6` up to the Ctrl-C of step 4, then resume with
  `239c193` (acme and cli fixes). Steps 5 to 11 on this installation.
- **Pass 2**: after `deploy/e2e/reset-vm.sh` (Docker, fail2ban, accounts,
  folders removed, apt cache emptied), full installation with `2394f5d` (uid
  fix), then 3, 5, 8 and 11 done again.

| # | Result | Evidence |
|---|---|---|
| 1 | Pass | 256 colors, real cursor in the field (x=18, y=2); gap: the field's example is truncated to "d" |
| 2 port 80 closed | Pass | `✗ Port 80 … unreachable` + Fix; unblocked, Enter gives `✓` in 6 s |
| 2 ACME unreachable | Pass with a gap | same "port 80 unreachable" message although it is the ACME directory that does not answer |
| 2 pooler port | Pass with a gap | `nc` from the computer (source 192.168.64.1, private) ignored, line stayed `…` for 10 s; `✓` with a public source; `p` skips it |
| 2 clean screen | Fail, then pass | lego `level=INFO` lines over the screen gives fixed (`9f22963`), clean afterwards |
| 3 | Pass | pass 2: 31 s of installation (Docker and images downloaded), 4 s of checks |
| 3 database files | Fail, then pass | pass 1: `basalith` = uid 999 = the image's postgres, it read `pg_control` gives fixed (`2394f5d`); pass 2: `basalith-postgres` = 999, `basalith` denied |
| 3 secrets | Pass | 26,339 `ps` samples (every 0.2 s), `install.log`, journal: 0 occurrences of the 4 secrets |
| 4 | Pass | Ctrl-C at step 4, state 1-3 kept; resume: 1-3 "already done", 4 in 0 s, done in 9 s |
| 5 | Pass | tunnel gives console, sign-in, project created (201); `psql` verify-full TLS 1.3 on both URLs; Prisma 7.0.0: `migrate deploy` 2.2 s, app (transaction + 20 parallel queries) OK |
| 6 | Pass | nmap: 22 open, 80 closed (accepted, nothing listens), 6432 open, 9,997 filtered; 5432 timeout; `postgres` "no such user"; `pgbouncer_admin`/`pgbouncer_auth` "login rejected"; without TLS refused |
| 7 | Pass | banned at the 5th failure (3 from point 6 + 2), `f2b-table` rule on 6432, SSH open; unbanned gives connection OK |
| 8 | Pass | passes 1 and 2: table reloaded by `basalith-firewall.service`, containers restarted, `doctor` "Everything is in order." |
| 9 | Pass | 2 dumps (0.9 s) visible (`lastBackupAt`); restore gives `e2eapp_restore_20261111` with the 2 rows; `--replace` gives 3 rows back to 2, old password OK |
| 10 | Pass after a fix | `cert renew` did not accept the test authority gives `239c193`; serial 5B67… to 4494…, connection opened before continued after |
| 11 | Pass with a gap | visible: 5 requests (`session`, `server`, `projects` at load, `server`+`projects` at 15 s); hidden: 0 (passes 1 and 2) |

### Gaps noted (not blocking)

1. **Private DNS refused**: the DNS check rightly refuses a domain that points
   to a private address (192.168.64.2). Nothing exists for tests: the VM gets a
   "public" documentation address (203.0.113.10, TEST-NET-3) on a dummy
   interface, and the domain `203-0-113-10.nip.io`. The code is not modified.
   From the computer, the domain resolves to 192.168.64.2 (`--add-host` of the
   client container).
2. **Pooler port**: impossible to get `✓` from the computer on a local network
   (private source, this is intended); only with a public source or `p`.
3. **ACME unreachable** shown as "port 80 unreachable", and the raw cause is
   not written to `install.log`: the diagnosis of a server with no outbound
   access to Let's Encrypt would be misleading.
4. **Truncated example** in the input fields ("d" instead of
   "db.exemple.com"): `textinput` with no width shows only the first character
   of the example text.
5. **Installed binary not updated**: running `install` again with a newer
   binary does not replace `/usr/local/bin/basalith` (copied at step 1), while
   the PgBouncer image takes the new version (`ebdeba6` installed, image
   `239c193`).
6. **`basalith restore`** prints the commands it runs (`$ docker exec …`,
   `durée …`) on the terminal's error output.
7. **Console**: 5 requests instead of "4 at most" over 20 s after a full load;
   the 5th is `GET /api/v1/session`, once at load. Then, 2 requests every 15 s,
   no loop.
8. **`doctor`**: the French message "la table inet basalith actif" had an
   agreement slip (French wording only), and the column is too narrow for
   "Listening ports".
9. **fail2ban**: a warning at startup (`'allowipv6' not defined`), and Ubuntu
   also enables its `sshd` jail by default.
10. **Pebble**: `cert renew` reused the authorization that was still valid; the
    HTTP-01 challenge was not replayed. Pebble runs in the VM: its HTTP-01
    validations arrive through `lo` (accepted), never through the firewall's
    "80" rule; it is nmap (80 "closed", so accepted) that shows port 80 passes
    the firewall.
11. **Test bench limit**: on macOS, the "Local Network" privacy setting denies
    the agent's processes access to 192.168.64.2 (`No route to host`). The
    "from the computer" tests go through a Docker Desktop container on the Mac
    (`deploy/e2e/client.sh`): the VM sees the same source (192.168.64.1). The
    browser (Playwright's headless Chromium) runs on the Mac, through the tunnel
    published on `127.0.0.1:17400`. In headless mode, switching tabs does not
    hide the page: the hidden tab is emulated (`visibilityState = hidden` +
    `visibilitychange`).
