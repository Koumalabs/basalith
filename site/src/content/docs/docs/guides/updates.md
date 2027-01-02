---
title: Updates
description: Update Basalith, Postgres and Valkey from the console or the command line, roll back, understand the interruption, and control the automatic security updates.
sidebar:
  order: 8
---

A new version of Basalith brings the new versions of Postgres, PgBouncer and Valkey with it: they are updated together. Install it with a button in the console, or with `sudo basalith upgrade` on the server: both back up first and roll back on failure. By default, the server also installs Basalith security updates by itself, in a nightly slot. It restarts the server only if you allowed it. This page covers all of it, and what an update costs your applications.

## Update from the console

Open **Server > Updates**. When a new version is out, the page says what it changes: the version of each service, before and after, and what your applications will see. Click **Install vX.Y.Z**, read the effects, confirm.

The page then follows the four steps: download and signature, backup of all the databases, installation, checks. You can leave it: the update runs on the server, not in your browser. The console restarts on the way; the page waits for it, then reloads.

| What changes | What your applications see |
|---|---|
| **Postgres**, pool in `transaction` mode (the default) | connections through PgBouncer are kept; requests, reads included, wait a few seconds |
| **Postgres**, pool in `session` mode | the databases are cut off for a few seconds |
| **PgBouncer** | open connections are closed, and new ones refused for a few seconds |
| **Valkey** | writes wait while the keys are copied, then the cache does not answer for about 1 second; the keys are kept (see [When the cache keeps its keys](/docs/guides/valkey-cache/#when-the-cache-keeps-its-keys)) |
| **Basalith** | the console restarts |

These times are those of a server that is not busy: 3 seconds for Postgres and under a second for the cache on a small virtual machine. On an overloaded server, starting a container takes longer, and so do the waits.

A service marked **no new version** is not restarted, with one exception: a version of Basalith that changes the settings of Postgres restarts it. A service marked **rebuilt** keeps its version but gets a new image, so it restarts too.

The button installs **the latest version, and only that one**. The console cannot run commands as root: it leaves a request with a version number, and the server accepts it only if it is the latest signed version it knows and is newer than the one in place. The download and its signature are then checked again. The button never:

- restarts the server;
- goes back to an older version;
- skips the checks before the update (`--allow-unhealthy`);
- moves Postgres to a new major version.

It does not depend on the `updates` module, which only controls the automatic updates. There is no button when the server has nothing to install, when `BASALITH_UPDATES_NETWORK` is `off`, when the settings cannot be read, or while another command changes the server: the page says why, and what to do.

An update started from the console appears in **Latest attempts** with the others. If it fails, the nightly update can still try the same version, when it is a security update.

## Update from the command line

On a remote server, start a `tmux` (or `screen`) session first, then run the update in it:

```sh
tmux new -s upgrade
sudo basalith upgrade
```

The command:

1. downloads the latest version and **verifies its signature before running anything**;
2. backs up all the databases (see [Backups and restore](/docs/guides/backups-and-restore/));
3. replaces the binary and reapplies the configuration;
4. checks the server again. If the new version does not start, the old binary and the old configuration are put back.

After an update, Basalith removes the Postgres and Valkey images it pinned in earlier versions, except the previous one, which is kept for a rollback and never when a container still uses it. Your own images are not touched.

The rollback covers only the binary and the configuration. If a version damaged data, the backup made just before the update is the only recourse.

Postgres stays on version 18: only its minor version changes.

The whole run is written to `/var/log/basalith/upgrade.log`.

### The checks before the update

Before changing anything, `upgrade` runs the `doctor` checks. If one of them fails (disk almost full, container stopped...), it refuses: `Nothing was changed: first fix ...`. Fix the problem, then run the update again. A systemd unit that only the new version installs (its file does not exist yet) does not block this check: it is required after the update.

If the fix for the failing check is precisely in the new version, use `--allow-unhealthy`:

```sh
sudo basalith upgrade --allow-unhealthy
```

The backup before the update needs at least 10% of the disk free: below that, free up space first.

What is compared before and after: the failing items that a check names (a container, a systemd unit, the backup of a database, the `/var/lib` disk, so its percentage can drop a bit during the update), and, for a check that names none (ports, certificate...), its exact message. An item that was already failing before the update no longer counts. Any other failing item, or the same message changing, causes a rollback.

### If the SSH connection drops

An SSH disconnection does not stop the update midway: once the replacement has started, it goes to the end or rolls back. Without `tmux`, you only lose what it prints. Read `/var/log/basalith/upgrade.log` to see how it ended.

If `sudo basalith status` or `sudo basalith doctor` shows an **Update** line that says "interrupted", run the update again. It first puts the old version back in place, then retries the update:

```sh
sudo basalith upgrade
```

### Options

| Option | What it does |
|---|---|
| `--version vX.Y.Z` | installs this version instead of the latest |
| `--allow-downgrade` | allows going back to an older version |
| `--allow-unhealthy` | updates despite checks that are already failing (see above) |
| `--file <binary>` | installs a local binary, **unsigned** (development, test VM). The command asks you to type `unsigned` |
| `--yes` | does not ask for the confirmation of an unsigned binary |

On a server without a domain, `--version` and `--file` refuse a target older than the first version that knows this mode (that version would ask Let's Encrypt for a certificate for an IP address): `This server has no domain: Basalith <version> cannot run it.` Only clean `vX.Y.Z` versions are compared: a build whose version is a hash, or a development build, is not checked. The automatic return to the previous binary after a failed update is not affected.

## Roll back to an earlier version

There is no separate rollback command: install the earlier version with `upgrade`.

```sh
sudo basalith upgrade --allow-downgrade --version vX.Y.Z
```

Before you go back to a version older than the automatic security updates, turn the `updates` module back on if you turned it off: such a binary refuses the module's `off` key.

```sh
sudo basalith module enable updates
```

A version before 0.3.0 cannot start Postgres when its user ID is not 999 (the ID is 999 when it was free at installation, and another one when another account held it). `upgrade` refuses before any change: `This server's Postgres runs with a user id other than 999, which versions before 0.3.0 cannot start. Stay on this version.` followed by `Nothing was changed.` Servers installed by 0.2.0 or earlier have ID 999 and are not affected.

A version older than the [pool settings](/docs/guides/pool-settings/) ignores them and puts the default values back; see [Going back to an earlier version](/docs/guides/pool-settings/#going-back-to-an-earlier-version).

### The update units after a rollback

A binary older than the automatic security updates does not know their units. After a return to such a version, manual or automatic (the **first** update to a version that has this feature fails, and `upgrade` puts the old binary back), `basalith-updates-check.timer` and `basalith-updates-auto.timer` stay active. Every day they run an `updates` command that the old binary does not have: their services fail, with no other effect. Remove them:

```sh
sudo systemctl disable --now basalith-updates-check.timer basalith-updates-auto.timer
sudo rm -f /etc/systemd/system/basalith-updates-check.service \
  /etc/systemd/system/basalith-updates-check.timer \
  /etc/systemd/system/basalith-updates-auto.service \
  /etc/systemd/system/basalith-updates-auto.timer
sudo systemctl daemon-reload
```

The next update to a version that has this feature creates them again.

A binary older than the console button leaves two more units in place, `basalith-updates-request.path` and `basalith-updates-request.service`. They do nothing: the console of that version never makes a request. To remove them:

```sh
sudo systemctl disable --now basalith-updates-request.path
sudo rm -f /etc/systemd/system/basalith-updates-request.path \
  /etc/systemd/system/basalith-updates-request.service
sudo systemctl daemon-reload
```

## What an update costs your applications

- **Postgres.** If the update changes the Postgres image (the case of every Postgres security update), the Postgres container is recreated, with its data kept. In the `transaction` pool mode (the default), PgBouncer pauses first: requests sent through the pooler wait instead of failing, and `upgrade` says how long (`requests through PgBouncer waited ..., no connection was refused.`). PgBouncer waits up to 30 seconds for the transactions in progress to finish; if they do not, Postgres is not restarted, the update fails (`Postgres was not restarted: transactions through PgBouncer did not finish within 30 s.`) and is rolled back. In `session` mode, there is no pause: a few seconds of downtime.
- **The pooler.** If the update changes the PgBouncer image, the pooler is recreated: a few seconds of refused connections (`the pooler was restarted: a few seconds of refused connections`). PgBouncer first lets the transactions in progress finish, for 3 seconds at most; a longer one is cut and rolled back. A connection left open through `DIRECT_URL`, or the `session` pool mode, makes it wait for those 3 seconds.
- **The cache.** If the update changes the Valkey image, Valkey is replaced and its keys are copied across: writes wait during the copy, then the cache does not answer for about a second (`The cache was restarted: its keys were kept, ... of downtime.`). When the copy is not possible, the update goes on and the cache starts empty (`The cache was restarted and emptied: ...`).
- **A server restart**, when Ubuntu asks for one, cuts everything for about a minute. Basalith does it only if you allowed it (see [The automatic restart](#the-automatic-restart)); otherwise you choose the moment.

Each automatic attempt records its measured duration in the history of the console's **Updates** page (**Latest attempts**) and in `/var/log/basalith/upgrade.log`. If the nightly slot is a bad time, move it or turn off the module (see below).

## Automatic security updates

The server watches its updates and, by default, installs by itself the ones that are **Basalith security updates**. Nothing else is installed without you.

### What it checks

Once a day, at a random time, and fifteen minutes after each boot, the timer `basalith-updates-check.timer` checks:

- the latest published version of Basalith, through its signed files (`checksums.txt`, its signature, `version.txt` and `release.json`). The binary is not downloaded, and an invalid signature gives "unable to check", never "up to date";
- the latest minor version of Postgres 18 published by the project, compared with the one Basalith embeds. This feed is not signed: it warns, it never triggers anything;
- the restart requested by Ubuntu (`/var/run/reboot-required`), which Basalith only reports unless you allowed automatic restarts;
- whether `unattended-upgrades` is enabled, and the number of pending Ubuntu security fixes. Basalith installs no Ubuntu package: that is the role of `unattended-upgrades`.

The result is in `/var/lib/basalith/updates.json`. It appears:

- in the console: as notices in the **Notifications** bell of the page header, and on the **Server > Updates** page;
- in `sudo basalith status` and `sudo basalith doctor`, always as needs attention, never as a failure (`doctor` does not block `upgrade`);
- in the alerts, if the `alerts` module is on.

### The addresses it contacts

Only two: the Basalith releases (GitHub, and its download redirects) and `www.postgresql.org`. The requests are plain GET requests, without cookies, without parameters, with `User-Agent: basalith` (no version and no identifier).

For a server without Internet access, turn the online checks off; the local checks (restart, Ubuntu) stay active:

```ini title="/etc/basalith/basalith.conf"
BASALITH_UPDATES_NETWORK=off
```

### What it installs

Only a Basalith version that is a **security update for your server**: when your version is older than the signed `securitySince` of the latest version. A normal version published after a security version therefore does not hide it. It runs `basalith upgrade --version <signed number>`, with everything `upgrade` does: signature verified, backup, rollback if the new version does not start.

It never installs by itself:

- a normal version: it is announced, and you install it when you decide, from the console or with `sudo basalith upgrade`;
- a version that asks for a typed confirmation (with no rollback possible);
- anything that needs `--allow-unhealthy`: the automatic update never passes it, so a server already in a bad state waits for a person;
- a new major version of Postgres.

### The slot

Every night at **04:00**, server time, by default. To change it, set the time in `/etc/basalith/basalith.conf`, then run the installation so that the timer follows:

```ini title="/etc/basalith/basalith.conf"
BASALITH_UPDATES_TIME=05:30
```

```sh
sudo basalith install
```

A time from 03:00 to 03:59 is refused: it is the backup window. A missed run (server off) is not caught up on wake-up, so that nothing is installed in the middle of the day.

### Turn the automatic installation off

```sh
sudo basalith module disable updates   # Basalith only warns
sudo basalith module enable updates    # back on
```

Without the module, or with `BASALITH_UPDATES_NETWORK=off`, neither installation nor restart is automatic: install the security updates yourself with `sudo basalith upgrade`, and do the restarts Ubuntu asks for (Basalith warns).

The restart has its own switch, off by default (see [The automatic restart](#the-automatic-restart)).

The module, `BASALITH_UPDATES_NETWORK` and `BASALITH_UPDATES_REBOOT` are read again right before the installation and right before the restart: turned off in the meantime, nothing is done that night. If `/etc/basalith/basalith.conf` cannot be read (invalid value), nothing is applied, the "Automatic update blocked" alert says "settings unreadable", and `sudo basalith doctor` shows the same error.

### The safeguards

The automatic update acts only if:

- the last check is less than 24 hours old (otherwise it runs it again first);
- no update is running or interrupted;
- with the `backups` module on, the last backup is less than 24 hours old. Otherwise it makes one first, and continues only if it succeeds. **A night when the backup is old, there are therefore two backups**: the one of the automatic update, then the one `upgrade` makes itself;
- it has not already failed for this version.

The attempt is recorded **as soon as the installation starts**. A refusal by `upgrade` before any change (state already failing, lock busy, network, signature refused) cancels it: the update is retried the following night, with an alert, repeated every day as long as this lasts. An installation that fails and then rolls back, or that is interrupted (service killed, power cut), counts as failed ("interrupted"): the version stays announced, with the failure, until a newer version or a manual installation (`sudo basalith upgrade`).

### The automatic restart

Basalith does **not** restart your server by itself unless you allow it. The option is off by default, including on servers installed before it existed. The nightly update still installs Basalith security updates; when Ubuntu asks for a restart (`/var/run/reboot-required`), Basalith only warns:

- in the console: in the **Notifications** bell, and on the **Server > Updates** page, in the **Automatic restart** row, with the command to copy;
- in `sudo basalith doctor` and `sudo basalith status`, whose fix line says "Restart the server when you can: sudo reboot. Automatic restart is off; to allow it: sudo basalith updates auto-reboot on.";
- with the "Restart pending" alert after 24 hours, if an alert channel is configured.

To allow it:

```sh
sudo basalith updates auto-reboot on    # allow
sudo basalith updates auto-reboot off   # back to the default
sudo basalith updates auto-reboot       # show the current state
```

The installer also asks "Restart the server by itself at night when Ubuntu asks for it?" on a new installation with the `updates` module on (default: No). To answer in advance, use `--auto-reboot` or `--no-auto-reboot`; `--yes` asks nothing and leaves it off. Installing again keeps the value you chose. The console only displays this setting: it never changes it.

**Coming from v0.2.0.** v0.2.0 restarts the server by itself when Ubuntu asks for it. If the nightly update installs the new version, it is v0.2.0 that finishes the night: it may still restart the server that one night. To avoid it, update by hand before the night with `sudo basalith upgrade`.

With the option on, `/etc/basalith/basalith.conf` holds `BASALITH_UPDATES_REBOOT=on` (the line is absent when off). Any other value is a settings error: a line written by hand such as `BASALITH_UPDATES_REBOOT=yes` means no restart, so fix it by hand or delete it. The setting is read again right before the restart; if it cannot be read, or the `updates` module is off, the server does not restart.

If Ubuntu asks for a restart, the option is on, and the Basalith update did not fail and was not blocked that night, the server restarts, with these rules:

- at most **one per day** (calendar day, server time);
- **never** if the server has been running for less than an hour;
- never during a backup;
- never twice in a row for the same package versions: if the requested restart comes back right after, the server warns instead of restarting again.

When the Basalith update was blocked or failed, or an update is running or interrupted, the restart waits. After 24 hours of waiting, the console notice ("Server restart pending since ...", in the **Notifications** bell) and the "Restart pending" alert say so.

### On Debian

The checks are written for Ubuntu, and the messages talk about Ubuntu. On Debian 12 or 13, they apply to the system, with three differences:

- **The requested restart is not seen.** Basalith reads `/var/run/reboot-required`, which Debian does not usually create (a package specific to Ubuntu writes it). The restart is therefore always "none requested", and the server **never restarts by itself**, whatever the option: after a kernel or libc update, restart it yourself (`sudo reboot`, for example when `needrestart` asks for it).
- **The pending security fixes are counted** without `apt-check` (absent from Debian), with an `apt-get -s upgrade` simulation limited to the `-security` origins: the number is correct. If it cannot be read, it appears as "cannot be counted".
- **`unattended-upgrades` is not installed by default.** Basalith then reports "Ubuntu automatic updates disabled". Install and enable it:

  ```sh
  sudo apt install unattended-upgrades
  sudo dpkg-reconfigure -plow unattended-upgrades
  ```

### What this does not guarantee

A hostile mirror, or a hacked GitHub account without the signing key, cannot get a version it fabricated installed: everything is signed. But it can serve an older version, **validly signed**, as the "latest", and so hide a more recent security version. It cannot get a version older than the one in place installed: that is never offered.

Signatures have no expiration date in this design. If a server always says "up to date" while the project has announced a security version, check by hand: run `sudo basalith upgrade`, or compare `sudo basalith version` with the [releases](https://github.com/Koumalabs/basalith/releases).

## Servers that still use French names

`install` and `upgrade` refuse a server that still carries the French names of an older Basalith (configuration keys, files, systemd units). They refuse before changing anything, print this message, and exit with code 1:

```text
This server still uses the French names of an older Basalith. Install the step-3 release first (see CHANGELOG.md), then this one. Found: <comma-separated names>.
```

No published version of Basalith uses these names: only a server installed from a development build, before the first release, can carry them. Each case is described in [The server still has French names](/docs/troubleshooting/installation-steps/#the-server-still-has-french-names).

## If an update fails

The messages of `upgrade`, the "interrupted" state and the rollback failures are listed in [Troubleshooting after the installation](/docs/troubleshooting/after-installation/).
