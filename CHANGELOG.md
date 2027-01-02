# Changelog

This format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and the project follows [semantic versioning](https://semver.org/).

## [0.4.1] - 2027-01-02

### Security

- **PgBouncer 1.26.2 instead of 1.24.0.** Without a password, anyone who could
  reach the pooler port could crash or block it, which cuts every app
  (CVE-2026-6664, CVE-2026-6668, CVE-2026-19888, CVE-2026-145687). With one valid
  access, a client could run SQL as another user, in another database, in
  transaction mode (CVE-2026-145683). Every server up to 0.4.0 is concerned:
  those whose `updates` module is on (the default) install this version by
  themselves, the next night. The update recreates the PgBouncer container:
  connections are refused for a few seconds.

### Changed

- PgBouncer is compiled on the server from its release archive, whose checksum
  is verified: Alpine does not backport its security fixes. The compiler is
  removed in the same step; the update takes about a minute longer.

### Fixed

- **Replacing PgBouncer no longer waits for the apps to disconnect.** An update
  that changes its image, or a new pooler port, refused connections for about
  10 s: PgBouncer waited for clients that never leave, until Docker killed it.
  It now ends the transactions in progress, for 3 s at most, then stops. A
  connection left open through `DIRECT_URL`, or the `session` pool mode, makes
  it wait for those 3 s.

## [0.4.0] - 2026-12-26

### Security

- **A cache access can no longer start the script debugger.** `SCRIPT DEBUG` is
  refused to every access: it can hold the whole cache while a script is stepped
  through, and Valkey 9.2.1 had two memory errors in it. The accesses that
  already exist get the new rule during the update; their passwords and their
  connections do not change, and Lua scripts keep working.

### Added

- **`sudo basalith passwords rotate`** changes the passwords Basalith uses to
  administer the server: those of Postgres, PgBouncer and the cache. Use it when
  `/etc/basalith/basalith.conf` may have been read by someone else: the cache one
  works from the Internet. The databases and the cache accesses keep their
  passwords, and the console restarts. The command checks that the new passwords
  work and that the old ones are refused; on failure, it puts the old ones back.

### Fixed

- **The history says when an update was cut.** An update started from the console
  and killed halfway (power cut, for example) left no line on the Updates page.
  It now stays there as interrupted.
- **An emptied cache is always reported.** When the keys were copied but Valkey
  did not start again with them, the update now says that the cache was emptied.
- **A disk error is no longer blamed on Docker.** When the user file of the cache
  cannot be written, the message names that file.
- A copy of the cache keys left by an update that was cut is deleted at the next
  start of the server.

### Good to know

- After going back to 0.3.0 or earlier, the console shows the accesses with
  "Custom rules": the apps keep working, but their password cannot be changed
  until you update again.

## [0.3.0] - 2026-12-26

### Security

- **Valkey 9.2.2** (from 9.2.1) fixes several memory errors. Two of them are in
  the script debugger, which a cache access can start (CVE-2026-125939 and
  CVE-2026-125943). If the `cache` module is on, update.
- **Built with Go 1.27.5** (from 1.27.1), which fixes 17 known flaws in the
  standard library parts Basalith uses, mostly in its HTTP client and server.

### Added

- **Updates from the console.** The Updates page shows what a new version
  changes (Basalith, Postgres, PgBouncer, Valkey) and what the applications
  will see, installs it with one button, and follows it to the end. It is the
  same update as `sudo basalith upgrade`: signature checked, databases backed
  up first, previous version put back on failure. It never restarts the
  server. The button only installs the latest signed version.
- **`components.json`** in each release, signed: the exact versions and images
  of the services it brings.
- **A warning before the disk is full.** At 80% used on `/var/lib`
  (20% free), `doctor` shows a note (`status` points to it; it does not make
  `doctor` fail), the console bell shows "Disk filling up" (at 90%, "Disk almost
  full"), and one alert is sent. At 90% the problem stays as before:
  `doctor` fails and the alert is repeated every day.
- **An alert channel offer at the end of the installation.** When the alerts
  module is off, the summary ends with one line that says how to turn it on.
- **Ports page** in the console (Server group, after Services), read only: the
  ports open to the outside, those published by Docker and those that listen
  but are blocked by the firewall, with the command to copy. The console never
  opens or closes a port.
- **`basalith firewall`** lists the same three groups, and
  `sudo basalith firewall open|close <port>[/tcp|/udp]` changes one, with the
  usual safety net (rules removed if SSH stops answering within 2 minutes).
  Postgres and the console are never opened, and an SSH port sshd uses cannot
  be closed. With UFW, the commands add or remove only Basalith's own rule.
- **UDP ports** in `BASALITH_FIREWALL_EXTRA_PORTS` (`443,8080,51820/udp`).
- **Bans on the cache port.** With the `cache` and `protection` modules on,
  fail2ban bans an IP address after 5 failed logins on the cache in 10 minutes,
  for an hour, longer each time, from the cache port only. A wrong password on
  an existing access, or on one deleted less than 30 days ago, never counts:
  an app left with an old URL is reported by the alert, not cut. An app that
  uses the password without the user name logs in as `default` and gets banned
  (ioredis 4 does so unless the URL ends with `?allowUsernameInURI=true`).

### Changed

- **The cache keeps its keys during an update.** When Valkey has to be
  replaced or restarted, its keys are copied across, with their expiry: about a
  second without an answer, instead of an empty cache. When the copy is not
  possible, the cache starts empty as before and the update says why. A new
  memory or client limit no longer restarts Valkey.
- **Restarts need your consent.** The nightly updates no longer restart the
  server when Ubuntu asks for it, unless you allow it
  (`sudo basalith updates auto-reboot on`, or `--auto-reboot` at
  installation). Servers already installed switch to off. Without the option,
  Basalith warns in the console, `doctor`, `status` and alerts.
- **Backups no longer fill the disk.** A run deletes the expired backups
  first, then skips a dump that would leave less than 10% of the disk free
  (estimated from the last backup plus 20%). A skip counts as a failed
  backup, so `doctor` and alerts report it. The backup also runs at a low
  priority (it lowers the writing of the dump and the S3 upload, not
  Postgres reading the data).
- **`upgrade --allow-unhealthy` needs 10% of the disk free.** The backup
  before the update is skipped below that, so free up space first.
- **The install keeps open ports.** When Basalith's table starts filtering for
  the first time (first or resumed install, `module enable firewall`, module
  off then on, UFW turned off), every TCP and UDP port already listening on a
  non-loopback address stays open. You can close some (a text prompt, or a
  checklist in the interface); `--yes` keeps them all. This replaces the
  "will be closed, add it to the list?" question. An update never opens a
  port: if the table was only flushed, the saved lists are loaded back.
- **VPN and Docker networks**: traffic from `wg*`, `tailscale0`, `docker0` and
  `br-*` is always accepted by Basalith's nftables table, so containers and
  VPN peers reach every port. The limit on new connections to the cache port
  still applies. Not the case with UFW.
- **SSH port watch**: a new SSH port is added to the firewall within a few
  seconds of changing sshd's configuration (a path unit runs
  `sudo basalith firewall refresh`; on `ssh.socket` servers the drop-ins and
  generated files are read too). An old SSH port is never removed
  automatically: it is shown as "SSH, no longer used by sshd" with a close
  command.
- **nftables restart**: after `systemctl restart|reload nftables`, Basalith's
  table is loaded back right away, and at boot after nftables.
- **doctor**: new check "SSH in the firewall" (fix: `sudo basalith firewall refresh`);
  blocked ports are reported with the command that opens them.

- **Postgres memory** at a first install comes from the free memory, with
  `BASALITH_POSTGRES_MEMORY` to override it (see Good to know). An existing
  server keeps what it has.
- **Port 80** is closed on a server without a domain (see Fixed).

### Fixed

- **fail2ban follows a port change.** After `BASALITH_POOLER_PORT` changed,
  an address already banned, and every later ban, stayed on the old port until
  fail2ban restarted. The jail is now restarted, its bans kept.
- **psql and pg_dump commands with a domain.** The console's psql command
  (Connect, Direct view) and the pg_dump URL and command of restricted accounts
  now end with `&sslrootcert=system`: without it, libpq looks for
  `~/.postgresql/root.crt` and refuses `sslmode=verify-full`. Needs libpq 16 or
  later. `DATABASE_URL` and `DIRECT_URL` do not change.
- doctor says that a port published by Docker is reachable from outside and not
  filtered by Basalith, instead of listing it as closed.
- **Basalith installs next to what is already there.** A Postgres installed
  with apt is no longer refused: it keeps running, and Basalith's Postgres
  uses its own port (it asks for one when 5432 is taken, `--postgres-port`
  with `--yes`). A system account that holds ID 999 (`dnsmasq` on Ubuntu with
  `docker.io`) no longer stops the install: Postgres runs under another free
  ID, and its files belong to `basalith-postgres`, never to that account.
  Neither refusal asks for `userdel` or `apt-get purge` any more. A stopped
  apt Postgres set to Basalith's port whose service starts at boot counts as
  taking the port (another port is asked; refused with `--yes`), so the two
  never race for it after a restart.
- **apt is never left broken.** An existing Docker source
  (`download.docker.com`) is reused and no second one is written. When
  Basalith writes one and `apt-get update` then fails, the source and the key
  it wrote are removed. A Docker from your distribution that does not run is
  not replaced or removed, nor is the distribution's `containerd` or `runc`
  without Docker: the message names the package found.
- **Port 80 without a domain.** Basalith no longer opens port 80 on a server
  without a domain, and a program already on 80 is not a conflict. When an
  existing server is updated and a program such as nginx listens on 80, port 80
  stays open (kept in `BASALITH_FIREWALL_EXTRA_PORTS`) instead of being closed.
  `domain set` opens it for the Let's Encrypt test, and puts the rules back if
  the switch fails. `module enable certificate` on a server without a domain
  makes a self-signed certificate: it no longer refuses because of a program
  on 80, and never opens 80 or calls Let's Encrypt.
- **No advice that removes what Basalith did not install.** The messages no
  longer give `userdel`, `apt-get purge` or `apt-get remove` of something
  else, `docker image prune`, `sudo rm` or "stop it" for a program of yours:
  they say how to keep it, move a file aside (`sudo mv -T`) or choose another
  port. Uninstall names a package to remove only when Basalith recorded
  installing it.
- **`pgbouncer.log` is kept to the last 50 MiB**, cut by the log timer.
- **Old Postgres and Valkey images** that Basalith pinned in earlier versions
  are removed after an update, never the previous one and never one a
  container still uses.

### Good to know

- **Until this version is installed, v0.2.0 keeps its old rule.** If the
  nightly update installs this version, it is v0.2.0 that finishes the night,
  and it may still restart the server that one night if Ubuntu asks for it. To
  avoid it, run `sudo basalith upgrade` by hand before the night.
- **Going back to v0.2.0** brings back its automatic restart. With the option
  on, v0.2.0 refuses the unknown `BASALITH_UPDATES_REBOOT` key: run
  `sudo basalith updates auto-reboot off` first.
- **A disk alert already open may be sent once more.** The disk alert now
  has two levels; a server that has one open when it upgrades can get the
  "problem" message again.
- The first install sizes Postgres and the cache from the memory the server
  has free, not from its total (the summary prints `Postgres memory: ...`). A
  server installed earlier keeps its sizing. New setting
  `BASALITH_POSTGRES_MEMORY` (`2G`, `512M` or bytes, 256M at least) in
  `/etc/basalith/basalith.conf` sets it by hand; a value above the machine's
  memory is lowered to it.
- Going back to a version before 0.3.0 is refused, with nothing changed, when
  Postgres does not run as user ID 999: that version cannot start it. Servers
  installed by 0.2.0 or earlier use 999 and are not affected.
- The uninstall summary ends with `Left on this server:`, one line per item
  that stays (Docker, its apt source and key, recorded packages, kept data,
  locked accounts).

- A v0.2.0 binary refuses a `/udp` entry in `BASALITH_FIREWALL_EXTRA_PORTS`.
  If you roll back to v0.2.0 with a UDP port saved, remove that entry first.
- An update keeps open the UDP ports already listening, so it can save a
  `/udp` entry by itself. If that update then fails, the automatic rollback to
  v0.2.0 fails too. Remove the `/udp` entries from
  `BASALITH_FIREWALL_EXTRA_PORTS` in `/etc/basalith/basalith.conf`, then run
  `sudo basalith install`.

## [0.2.0] - 2026-12-08

### Added

- **Valkey cache** (opt-in `cache` module, **off by default**, also on
  upgrade: an update never opens a public port you did not ask for). Turn it on
  with `sudo basalith module enable cache` (or `install --with cache`), and
  open port 6380 at your hosting provider. One `basalith-valkey` container
  (official image pinned by digest, TLS only, no plain port) serves every app.
  Apps connect with **accesses**, created for themselves on the new **Cache**
  page of the console (first in the Server group) or with
  `sudo basalith cache list|create|password|delete`: one access per app
  environment, each a Valkey user that sees only the keys starting with
  `<name>:`, with a random 32-character password shown once. Accesses have no
  link with the Postgres databases: creating, deleting or restoring a database
  never touches the cache. `REDIS_URL` is
  `rediss://<name>:<password>@<host>:6380`, with `REDIS_KEY_PREFIX` beside it.
  The Cache page shows the memory, the connected clients, the evicted keys and
  the failed logins of the last 10 minutes, and the clients of each access. A
  delete turns the access off and cuts its clients, erases its keys, then
  removes its user; if it stops on the way, the access stays listed as
  "Deletion not finished" and Delete resumes it. Valkey users made by hand show
  as "Custom rules" and can only be deleted. API: `GET /api/v1/cache`,
  `POST /api/v1/cache/accesses`, `POST /api/v1/cache/accesses/{name}/password`,
  `DELETE /api/v1/cache/accesses/{name}`. The credentials give `ioredis` and
  `rate-limiter-flexible` code; without a domain they give `REDIS_CA` (never
  `rejectUnauthorized: false`). Memory is shared (`allkeys-lru`, 10% of the RAM
  by default, `BASALITH_CACHE_MAXMEMORY`); nothing is written to disk, so the
  cache is emptied when Valkey restarts or is updated. No Edge runtime, no
  client-side caching, no `INFO`, `KEYS`, `SCAN` or pub/sub for accesses.
  A Lua script that blocks for more than 1 second is stopped, and Valkey
  restarts empty if the script had already written. No IP banning for the
  cache; the nftables firewall limits new connections per IP address (30 per
  second, burst of 60), and alerts cover failed logins, a full cache, a stopped
  script and a restart. `doctor`, `status`, the demo and the uninstall cover
  it. Guide: "Add a Valkey cache". Turning the cache off is only done with
  `sudo basalith module disable cache` (typed confirmation `remove cache`);
  `install` refuses it.

### Fixed

- A database created after the installation no longer shows as failing in
  `sudo basalith doctor`, nor sends a backups alert, before its first nightly
  backup: doctor says `<name>: first backup tonight at 3:00`. The console and
  `sudo basalith project create` leave a `.created` marker in the database's
  backups folder, removed by its first backup. A database created again under
  the name of a deleted one is treated the same way: the old backups kept in
  its folder no longer count as its own.
- **Installer**: an empty field shows its whole example (`db.example.com`,
  `you@example.com`), dimmed. Only its first letter was shown, which looked
  like a typed character.

### Good to know

- **Going back to v0.1.0 with the cache on** (`upgrade` to an older binary, or
  an older binary installed over a server that has the cache) leaves the
  `basalith-valkey` container running and its port open: v0.1.0 does not know
  the cache module. Remove it with `docker rm -f basalith-valkey`, or turn the
  module off first (`sudo basalith module disable cache`) before going back.

## [0.1.0] - 2026-12-06

First public release.

### Added

- **Install without a domain**: `sudo basalith install` no longer needs
  `--domain`. The server uses its public IP address (`--ip <address>`, detected
  if missing; give it behind NAT; a private address works on a local network
  or VPN) and a self-signed certificate that Basalith
  makes (ECDSA P-256, 10 years, only the IP in its SAN). Connections are
  encrypted, but applications cannot verify the server (protects against
  eavesdropping, not against someone impersonating the server). The checks use
  an "Address" check instead of DNS and skip port 80. `doctor` pins the served
  certificate by fingerprint and shows a "Domain" note that never fails it,
  never blocks an update and never sends an alert; `status` shows the
  fingerprint.
- **Connect page without a domain**: each tool gets the `sslmode` that works
  with a self-signed certificate (Prisma 7 and Drizzle `no-verify`; Prisma 6
  and the others `require`), a warning while there is no domain, and a
  download of the server certificate (`basalith-server.pem`) for
  `sslmode=verify-full&sslrootcert=...`. Prisma's Rust engines (Prisma 6 client,
  migration engine of Prisma 6 and 7) do not verify the certificate even with
  `verify-full`. The values come from measures with each tool
  (`deploy/e2e/clients/RESULTS.md`).
- **Add a domain later**: the Server > Domain page of the console (title
  "Domain and certificate") shows the DNS record to create, checks it and gets
  a Let's Encrypt certificate; `sudo basalith domain set <domain>` does the same
  from the server. PgBouncer reloads the certificate without cutting
  connections. Applications that use `sslmode=require` or `no-verify` keep
  working; applications that verify the server with `basalith-server.pem` stop
  connecting and need the new URL. It only adds a domain: changing one is not
  supported.
- **`upgrade` on a server without a domain** refuses, before any change, a
  target older than the first version that knows this mode (`--file` or
  `--version`). Only clean `vX.Y.Z` versions are compared: a build whose version
  is a hash, and a development build, are not checked. The automatic return to
  the previous binary after a failed update is not affected.
- **Console demo on the website**: basalith.dev/demo/ runs the real console
  with fictional data, in the browser only (no server, nothing sent). Each
  demo project has its own Postgres (PGlite) in which the Tables, Structure
  and SQL pages run, under the project's role as on a real server. Changes are
  lost on reload. Nothing of the demo is in the console Basalith ships.

### Changed

- **Missing email**: without the interface, `install` now says
  `The email is missing: sudo basalith install --email you@example.com`.

- **Connect panel and transaction mode**: a folded block, under the two URLs
  and under the Direct parameters, lists what `DATABASE_URL` does not keep
  between transactions (`SET`, `LISTEN`, session advisory locks, temporary
  tables, `WITH HOLD` cursors, SQL `PREPARE`) and sends those uses to
  `DIRECT_URL`. A line maps the two URLs to the transaction and session ports
  of other hosts. The `DATABASE_URL` tag now follows the pool mode: it said
  "transaction mode" even when the pool was in session mode, where the block
  is hidden. The installation guide has the same list.

- **Updates without refused connections**: the PgBouncer image is now named
  after the content of `deploy/pgbouncer`, not after the Basalith version. An
  update that does not change PgBouncer keeps its container: it only
  rereads its configuration. The first update with this change keeps the
  container too when the rebuilt image has the same layers and configuration;
  otherwise it recreates it once.
- **Postgres restarts with PgBouncer paused**: before Postgres is restarted
  or recreated (new image, setting that needs a restart), PgBouncer is
  paused. The queries in progress finish, the new ones wait, and they run
  once Postgres answers again: the applications see a few seconds of wait,
  no error. If a transaction (or a session-mode connection, such as an open
  migration) does not finish within 30 s, the pause is canceled, Postgres is
  not touched, its previous `basalith.conf` is kept, and the update stops
  and names the connections that held it. A new Postgres image is
  downloaded before the pause, so the applications only wait for the stop
  and the start. With `pool_mode = session`, there is no pause (the
  application pools never let go of their connections): Postgres restarts
  with a few seconds of refused connections, as before. A pause left by an
  update killed in the middle is released at the next `install` or update.
- Connections made straight to Postgres on 127.0.0.1 (console, engine,
  backups) can still fail during the restart.
- **Changing the Postgres maximum from the Pool page** (or with `sudo
  basalith pool set --max-connections`) pauses PgBouncer the same way, in
  transaction mode. The Pool page, its result and the update history say
  that the requests waited, instead of a cut; in session mode they still
  say the databases are cut off.
- The measured wait now starts at the pause (the new requests already wait
  while the transactions in progress finish). A connection that blocks the
  pause is named with the time of its last request, not the time it
  connected. The update summary no longer says that no connection was
  refused when PgBouncer was recreated in the same update.
- Going back to an older version recreates PgBouncer once: that version
  only knows the image named after it.
- The summary at the end of an update is printed by the binary that was
  installed before: the new wording ("requests through PgBouncer waited 6s,
  no connection was refused") appears from the update after this one.
- **Postgres 18.7**: the embedded image moves from `postgres:18.6` to
  `postgres:18.7`, pinned by the digest of its multi-architecture index. An
  upgrade recreates the Postgres container once (a few seconds of refused
  connections); the data files are kept (same major, same `postgres` uid 999).

### Fixed

- **Installer, Pooler port on a reinstall**: PgBouncer already holds the port,
  so the installer cannot listen on it; the screen stayed on "○ Pooler port"
  and "Enter" did nothing (only `p` went on). The line now says the port is
  already in use, and "Enter" continues.
- **README banner and link preview** are in English.
- **Server page, Updates card**: a binary built from a commit (not a published
  version) showed "Installed: unknown". It now shows the commit, for example
  "Installed: 9d28bb9 (not a published version)". Nothing is compared to it.
- **Services page, request services**: the `basalith-*-request.service` units
  that a `.path` unit starts when the console sends a request are inactive
  between two requests, by design. They showed a red "Stopped" badge; they are
  now shown like the services a timer starts.
- **Backup time in the browser's time**: the console showed the nightly backup
  time in server time next to backup dates in browser time, so a visitor in
  another time zone saw two clocks on one page. `GET /api/v1/server` now
  gives `utcOffsetMinutes`, and the console shows "04:00 your time (03:00
  server time)" when the clocks differ. Security updates still say
  "(server time)".
- **Narrow screens**: the Accounts table scrolls instead of breaking names
  mid-word, and the Domain page wraps its values instead of cutting them.

### Changed (Basalith in English, step 4)

The conversion code from steps 1 to 3 is removed. Basalith reads English names
only. The documentation and the scripts are in English too.

- **Install step 3 first**: the conversion of French names is gone. A server
  that still has French names (any old file, unit or setting key, or a kept
  configuration copy `/var/lib/basalith/basalith.conf.kept` with French keys
  when `basalith.conf` is missing and Postgres data exist) is refused by
  `basalith install` and by the upgrade, before any change, with exit code 1
  and: "This server still uses the French names of an older Basalith. Install
  the step-3 release first (see CHANGELOG.md), then this one. Found:
  <comma-separated names>." The step-3 release is commit `5e5908d` (its
  version tag once published): install it first, it converts the old files,
  units and keys, the kept copy included. You can also rename the keys of the
  kept copy by hand (see "The server still has French names" in
  [the troubleshooting pages](https://basalith.dev/docs/troubleshooting/installation-steps/#the-server-still-has-french-names)).
  The old console request folders under `/run/basalith` do not block. During
  `basalith upgrade --file`, the old binary takes its backups, the new one
  refuses, and the old binary rolls back to itself: the server keeps running.
- **Old answers and names no longer accepted**: the French module names
  (`certificat`, `pare-feu`, `sauvegardes`, `alertes`, `mises-a-jour`) are
  refused like any unknown module, so `basalith module enable certificat`
  fails. The answers `o` and `oui` at the CLI and TUI prompts are refused too:
  use `y` or `yes`. An unrecognized answer cancels "Continue?" questions. At
  the CLI question about an exposed port ("Add it to the list? [Y/n]", in
  `basalith install` and `basalith module enable firewall`), an unrecognized
  answer such as `o` counts as no, with no new question: the port is not added
  to the list, so the firewall closes it. The TUI ignores the key and waits.
- **Certificate copy moved**: the copy of the last Let's Encrypt certificate
  moves once from `/etc/basalith/acme/dernier/` to `/etc/basalith/acme/last/`,
  at install and at upgrade. A rollback to step 3 loses only that copy (step 3
  looks in `dernier/`): if you re-enable the certificate module after a
  failure, Basalith makes a new Let's Encrypt request.
- **Server texts**: they join several problems with "; " instead of " ; ".
  An upgrade run with `--allow-unhealthy` reads a check that already failed
  before it with either separator, so a check already failing with two or more
  problems stays known.
- **Console, old browser data**: the one-time move of browser preferences to
  English names (added in step 3) is removed. A browser that has not opened the
  step-3 console since the step-3 upgrade keeps its old French keys, which are
  now ignored: home view (list or cards), sidebar state, ORM choice, hidden
  banners, SQL editor sharing, SQL tabs and saved queries fall back to their
  defaults. To keep them, open the console once on step 3 in each browser
  before you upgrade. The old French anchors of the Configuration page
  (`#srv-updates` and the like) no longer redirect, and the stored ORM value
  `autre` is no longer read.
- **Documentation and scripts in English**: the docs are renamed
  `depannage.md` to `troubleshooting.md`, `publication.md` to `release.md`,
  `verification-etat-serveur.md` to `verify-server-status.md`,
  `verification-explorateur.md` to `verify-explorer.md`,
  `verification-installeur.md` to `verify-installer.md`,
  `verification-mises-a-jour.md` to `verify-updates.md`,
  `verification-modules.md` to `verify-modules.md`, and
  `verification-publication.md` to `verify-release.md`. The scripts are
  renamed: `deploy/e2e/explorateur.sh` to `explorer.sh`, `etat-serveur.sh` to
  `server-status.sh`, `passe-finale/` to `final-pass/`, `alertes-mock.py` to
  `alerts-mock.py`, `deploy/release/suivi-images.sh` to `image-watch.sh`, the
  workflow `suivi-images.yml` to `image-watch.yml` (bot branches
  `image-watch/...`, environment variables `IMAGE_WATCH_*`),
  `deploy/e2e/console.mjs` `MODE=etat` to `MODE=status`, and
  `docs/design/assets/generer.py` to `generate.py`. The issue template
  `idee.yml` is now `idea.yml` (GitHub label "idea").
- **Guards**: a Go test and a web test fail when a source file outside tests
  and archives contains French accented letters or common French words. A test
  checks that every relative link in the Markdown files resolves.
- **Upgrade**: Postgres is not touched. PgBouncer is recreated on its new
  image, as at every upgrade (a few seconds of refused connections), and the
  console restarts. Reload every open console tab after the upgrade.


### Changed (Basalith in English, step 3)

The web console is now in English: every text, title, button, message and
code comment. The server texts it shows (API messages, inventory labels,
reasons, warnings) were already English since step 2 and are unchanged. The
page says `lang="en"`.

- **Formats**: dates and numbers follow `en-US` (`Nov 11, 2026`, `1,000`,
  `1.4`, `5%`), sizes use `B`, `KB`, `MB`, `GB`, `TB`, and times are on a 24 h
  clock (`03:12`), never AM/PM. Counts follow the English plural (`1 database`,
  `2 databases`).
- **Addresses changed**: old French links now show "Page not found", and the
  old redirects are gone. Update your bookmarks:
  `/connexion` is `/login`, `/nouvelle-base` is `/new-database`,
  `/serveur` is `/server` (`/serveur/mises-a-jour` is `/server/updates`,
  `/serveur/alertes` is `/server/alerts`, `/serveur/configuration` is
  `/server/configuration`, `modules` and `services` keep their names),
  `/projets/<name>` is `/projects/<name>` with `sauvegardes` is `backups`,
  `sante` is `health`, `comptes` is `accounts`, `reglages` is `settings`,
  `structure/index` is `structure/indexes`, `structure/fonctions` is
  `structure/functions`, `structure/declencheurs` is `structure/triggers`
  (`tables`, `sql`, `pool` and the other structure pages keep their names).
  The query parameters are `?next=` (it was `?suite=`) and `?period=` (it was
  `?periode=`).
- **Anchors changed**: `#mot-de-passe` is `#password` (settings), `#erreurs`
  is `#errors` and `#requetes` is `#queries` (health). An old bookmark with an
  anchor opens the page without scrolling to the section.
- **Your browser data is kept**: preferences (home view, sidebar state, the
  new-database ORM choice, hidden update notices, SQL split) and the SQL tabs
  and saved queries are moved once from the old French browser keys to English
  keys at the first load; the old keys are then removed. SQL drafts and history
  were already stored under English keys and stay as they are. Nothing to do.
  The compatibility code goes in step 4.
- **Server page, doctor fixes**: the Server page shows the copyable commands of
  a doctor fix again. Step 2 had dropped them, because the console looked for
  the French « » quotes around the command; it now reads the English sentences.
- **Before you upgrade**: fix any failing `doctor` check first, as for step 2.
  The detail of the listening-sockets check changed (the " ; " separator
  between problems became "; "). If that check already reports more than one
  problem (the separator only appears with two or more), an upgrade run with
  `--allow-unhealthy` counts it as new and rolls back. Postgres is not
  touched. PgBouncer is recreated on its new image, as at every upgrade (a few
  seconds of refused connections), and the console restarts. Reload every open console
  tab after the upgrade: a tab still on the old version keeps writing the old
  keys, and its later edits are lost.
- **Updates fix**: the fix now reads "(run `sudo basalith upgrade` to install
  it right now)".
- **Narrow screens**: tables scroll inside their own box instead of widening
  the page (home, accounts, extensions).

### Changed (Basalith in English, step 2)

Every text the server, the CLI and the API produce is now in English: command
output, flag help, errors, `doctor` checks, alert messages, installer
screens, log lines and the texts of the systemd units. The web console stays
French until step 3, so a French console sentence can show an English server
message for now.

- **Typed confirmations**: the word to type to uninstall is now `uninstall`
  (it was `désinstaller`), and `unsigned` replaces `non signé` for an
  unsigned binary given to `upgrade --file`. Yes/no prompts now read
  `[Y/n]` and `[y/N]`; `o` and `oui` are still accepted.
- **Placeholder**: `MOT_DE_PASSE` in the generated files is now `PASSWORD`.
- **Before you upgrade**: fix any failing `doctor` check first. The upgrade
  compares the checks before and after, and their messages are now in
  English. With `--allow-unhealthy`, a check that was already failing counts
  as new after the upgrade (its message changed), so the upgrade rolls back.
  Rolling back to the previous version (or any later `upgrade --file` back to
  a step-1 binary) restarts Postgres for a few seconds, because this upgrade
  already rewrote its `basalith.conf` header in English and the old binary
  sees a changed file.
- **Alerts**: an alert episode that is open during the upgrade keeps its
  French title until it closes; new episodes use the English title. The
  alert messages sent to Discord and Telegram are in English.
- **Pool settings**: a request still pending during the upgrade may be
  refused as stale. Send it again from the console.
- **Automatic updates timer**: the upgrade restarts the update timer once
  (its description changed), without running it.
- **Console**: unchanged, still French (step 3).

### Changed (Basalith in English, step 1)

Every name stored on the server or exchanged between processes is now in
English. Displayed texts are unchanged for now (steps 2 and 3), except those
that quote a renamed command, flag, path or unit.

- **Commands and flags**: `alerts` (`configure`, `remove`, `check`, `request`,
  `test`), `updates` (`check`, `apply`), `inventory`, `pool request`; `--now`,
  `--without`, `--cert`, `--key`, `--open-ports`, `--size`,
  `--max-connections`. Module names `certificate`, `firewall`, `backups`,
  `alerts`, `updates` (the French names are still accepted until step 4).
- **Configuration keys**: `BASALITH_UPDATES_TIME`, `BASALITH_UPDATES_NETWORK`,
  `BASALITH_POOL_SIZE`, `BASALITH_PG_MAX_CONNECTIONS`,
  `BASALITH_MODULE_CERTIFICATE` / `FIREWALL` / `BACKUPS` / `ALERTS` /
  `UPDATES`, `BASALITH_INVENTORY_PATH`; `/etc/basalith/alertes.conf` becomes
  `/etc/basalith/alerts.conf`, with `BASALITH_ALERTS_API_URL`.
- **systemd units**: `basalith-alerts`, `basalith-alerts-request`,
  `basalith-inventory`, `basalith-updates-check`, `basalith-updates-auto`,
  `basalith-pool-request`, and `/etc/tmpfiles.d/basalith-requests.conf`.
- **Server files**: `alerts-state.json` (and `.lock`), `alerts-result.json`,
  `pool-result.json`, `inventory.json`, `updates.json`,
  `updates-attempts.json`, `updates-notice` in `/var/lib/basalith`;
  `/run/basalith/alerts/requests` and `/run/basalith/pool/requests`. Modes and
  owners are unchanged.
- **Stored values**: account markers `basalith-account:v2:<db>:read|write|custom`,
  `tls/source` (`provided`, `provided-reload`, `acme-reload`), statuses and
  results in `updates.json` and `updates-attempts.json`, alert state keys
  (`updates:*`, certificate stages `14d`, `3d`, `expired`, `unreadable`), the
  `updates` check id, the `maj-auto` check id (now `updates-auto`), the
  quarantined `updates-attempts.json.corrompu` (now `.corrupt`), and the
  `majHour` field of `/etc/basalith/modules.json` (now `updatesTime`).
- **API between the console and the server**: `/api/v1/server/alerts`,
  `/api/v1/server/inventory`, `/api/v1/server/updates`, English error codes
  and JSON fields. A console tab opened before the upgrade gets 404 on the old
  routes: reload it.
- **Upgrade of an existing server**: `sudo basalith upgrade` (and
  `sudo basalith install`) converts an existing installation once. Each
  French key, file and value is read, rewritten under its English name, and
  the French one removed (the English name wins if both exist); French units
  and the old tmpfiles rule are stopped, disabled and removed before the
  English units are enabled, with the same schedule. Settings (pool, updates
  time, modules) are kept as they were; Postgres is neither recreated nor
  restarted. A second run changes nothing. The conversion code is removed in
  step 4.
- **If this upgrade rolls back**: the previous binary cannot run any more.
  The new `upgrade apply` has already rewritten `basalith.conf` with the
  English `BASALITH_MODULE_*` keys, which the previous version refuses
  (« module inconnu »), so its `doctor`, backups and `upgrade` all fail.
  Download the new binary first and upgrade from that file, keeping it:
  `sudo basalith upgrade --file <new binary>` (type `non signé` when asked,
  or add `--yes`). If it rolls back, put the new binary in place by hand and
  run the install, which converts what is left (the English name wins) and
  changes nothing else:
  `sudo install -m 0755 <new binary> /usr/local/bin/basalith && sudo basalith install`.
  The unit list printed by the previous version during its rollback is
  wrong (French names that no longer exist); the real units are
  `basalith-inventory.timer`, `basalith-updates-check.timer`,
  `basalith-updates-auto.timer`, `basalith-alerts-request.path`,
  `basalith-pool-request.path` and `basalith-alerts.timer`.


### Added

- **English module names**: `certificate`, `firewall`, `protection`, `backups`, `console`, `alerts`, `updates`, in `module enable|disable|list`, `--without` and the console. The old French names were accepted until step 4.
- **Security updates**: every day the server checks Basalith, Postgres and Ubuntu, warns you (console, `status`, `doctor`, alerts) and installs Basalith's security updates by itself every night at 04:00, then restarts if Ubuntu asks for it. Module `updates`, on by default. Each release publishes a signed `release.json` (cumulative security flag, Postgres and PgBouncer versions); PgBouncer is pinned to an exact version; a daily workflow (`image-watch`) opens a pull request when Postgres or the Alpine image has a new version.
- **Installer** (`basalith install`): checks before any change (system,
  resources, Docker, ports, DNS, port 80 tested from the Internet with Let's
  Encrypt), then eight resumable steps: Docker, firewall, TLS certificate,
  Postgres 18 tuned to the RAM, PgBouncer with TLS, protection against
  password guessing (fail2ban), nightly backups, console and administrator
  account. Terminal interface, or text mode with `--yes`. Every failure gives
  the cause, the action to take and the path of the log.
- **Web console** (listens on 127.0.0.1, or on Tailscale if you choose):
  login, project list, database creation, "Connect" screen (`DATABASE_URL`,
  `DIRECT_URL` and ready-to-paste code for Prisma, Drizzle and node-postgres),
  password regeneration, database deletion.
- **Data explorer**: grid with filters, sorting and cell editing, row
  insertion, table structure, SQL editor.
- **Server status**: CPU, RAM, disk, connections, queries per second, slow
  queries, recent errors and error rate (`basalith status`).
- **Reworked console**: a collapsible sidebar changes with where you are.
  Outside a database, it leads to the projects, to "New database" and to the
  server status; inside a database, it groups that database's pages (Home,
  Tables, SQL; Connect, Backups; Activity, Errors, Slow queries; Settings) and
  a selector lets you switch from one database to another without going back
  to the list. A database's home summarizes its health on three levels
  (healthy, needs attention, alert, with the reason), its key figures and its
  charts over 1 h, 24 h or 7 d. Each page of a database has its own screen:
  Connect (URL and code to paste), Backups, Activity, Errors, Slow queries and
  Settings. The project list shows the same three-level status, with the
  reason shown on hover, and the command palette (`⌘K` or `Ctrl K`) offers the
  pages of the current database ("Backups of monapp", "Errors of monapp"...).
- **Table editor**: typed headers, columns sized to their content, a jump to
  the row linked by a foreign key, a side panel to read a row or enter a new
  one, insertion of several rows in a row, row duplication, copying a row as
  JSON and CSV export. The CSV export is protected against formula injection:
  a text cell that starts with `=`, `+`, `-` or `@` is prefixed with an
  apostrophe so that a spreadsheet does not run it (numbers stay numbers).
- **Certificate**: built-in ACME client, automatic renewal
  (`basalith cert renew`) and pooler reload.
- **Backups and restore**: one dump per database every night, kept for 14
  days, optional upload to S3-compatible storage (`basalith backup run`,
  `backup list`, `restore`).
- **Other commands**: `basalith project`, `basalith admin`,
  `basalith doctor`, `basalith version`.
- **Update** (`basalith upgrade`): download of a signed release, signature
  check before anything runs, backup of every database, rollback of the binary
  and of the configuration if the new version does not start.
- **Uninstall** (`basalith uninstall --keep-data` or `--delete-data`): removes
  everything Basalith put in place; Docker stays installed.
- **Postgres logs capped** by a timer (`basalith logs trim`).
- **Signed releases** (GoReleaser and cosign, SBOM) and an install script that
  checks the signature before it runs anything.
- **Modules you can turn off**: the certificate, the firewall, the protection,
  the backups and the console can be turned off one by one (`basalith install
  --without <module>`, `basalith module list|enable|disable`). Basalith lives
  next to your other services: only the ports it uses must be free, existing
  Docker containers no longer block the install, and the Postgres, pooler and
  console ports are configurable (`--postgres-port`, `--pooler-port`,
  `--console-port`). Postgres stays on 127.0.0.1 whatever the modules.
- **Provided certificate** (module `certificate` turned off, for example behind
  Nginx and certbot): `--cert` and `--key`, four checks before any change,
  then `basalith cert reload` to reload PgBouncer without dropping connections
  after each renewal.
- **Firewall next to others**: extra ports to open (`--open-ports`,
  `BASALITH_FIREWALL_EXTRA_PORTS`), and UFW rules commented `basalith`, the
  only ones Basalith removes. With UFW, Basalith adds only its own openings
  and asks no question about the other ports; `module disable firewall`
  refuses as long as no user rule opens the pooler port. A user `DENY` rule
  placed before Basalith's is reported.
- **One change at a time**: `install`, `upgrade`, `uninstall`, `module`,
  `cert renew|reload` and `alerts configure|remove` take the same lock; the
  timers skip their run while it is held.
- **Telegram and Discord alerts** (`basalith alerts configure|remove|test`,
  `basalith module enable alerts`): a check every 5 minutes, one message per
  problem, one reminder per day, a "resolved" message. The token and the
  webhook URL are readable by root only and appear in no log.
- **Open source repository**: AGPL-3.0 license, contributor license agreement
  (CLA), contributing guide, security policy, code of conduct, issue
  templates, installation, troubleshooting and release documentation.
- **Alerts from the console** (Server, Alerts): save or remove Discord and
  Telegram, send a test message on a channel, turn the monitoring on or off,
  with the result in plain words and the last test of each channel. Secrets
  are never shown again: the console files a request, applied by root
  (`basalith-alerts-request.service`), and the values stay in
  `/etc/basalith/alerts.conf`, readable by root only.
- **Server page**: the server configuration, the six modules and what they do,
  each service with its state in plain words and its recent log, and the
  items to fix with the command to copy. Read-only: a root timer takes a
  reading every minute, secrets masked; the console gains no right.
- **Accounts of a database**: an Accounts page to create restricted roles
  (read-only, read-write on the data, or tables and privileges you choose),
  reachable through the pooler; a Read-only account allows a full `pg_dump`
  through the session alias.
- **Editable pool settings**: on the Connection pool page, "Edit" changes the
  pool size, the reserve, the mode and the maximum number of clients
  (PgBouncer rereads its configuration, nobody is cut off), with the
  connection budget recomputed as you type; "Change the maximum" changes the
  Postgres maximum in a separate window, which names the databases that will
  be cut off and asks for the server's hostname before it restarts Postgres.
  The console files a request, a root service applies it, and the page shows
  "Applied", the refusal or the failure with its cause. The values are kept
  in `basalith.conf`: `install`, `upgrade` and the reconciliation take them
  back. Same work on the command line: `sudo basalith pool set` and
  `sudo basalith pool show`.

### Changed

- **Server pages in the sidebar**: a Server group (Health, Modules, Services,
  Updates, Alerts, Configuration) replaces the two tabs of the Server page; the
  old anchors of the Configuration page lead to their page.
- **Projects and creation redesigned**: the list sorts the databases (the ones to look at first, then all of them, with search and a direct link to the connection); the sidebar groups a database's pages (Monitor: Health, Backups; Configure: Connect, Settings) and carries the database selector; "Server status" and "Server" become one page with two tabs (Health, Configuration), and the old status address redirects to the Server page; a new database is created in three steps (Name, Your project, Connect) down to the `.env` ready for Prisma 7, Prisma 6, Drizzle or other, the password being shown on that page only. The `/api/v1/projects` API gains `statusCause`, the cause of a database's status.
- **Database health**: one page per database replaces Activity, Errors and Slow queries: a one-line verdict ("Everything is in order", "It has been slow since 14:20"), running queries and locks live, causes ranked from the most likely to the least likely, queries and errors over the chosen period. The server status follows the same logic and ranks the databases from the worst off to the best off.
- Console: new design system, with distinct surfaces and role-based buttons (primary, secondary, quiet, danger) that react to hover, press and keyboard; the database deletion window lists what will be lost, says the name to type exactly as shown (no forced capitals) and offers "Copy the name".
- Console: in the Connect panel, "Regenerate it in Settings" is a button that closes the panel and puts the focus on "Regenerate the password".
- **Connect** opens a side panel: variables to copy, Prisma 7, Prisma 6 and
  Drizzle guides, direct settings.
- **Metrics collection**: it runs in the `basalith-collector.service`
  service, which no longer depends on the console.
- **Uninstall**: a Basalith folder that is a symbolic link is walked only if
  its target is dedicated to it; otherwise only the link is handled and the
  command says so. The provided certificate is never deleted.

### Fixed

- `basalith doctor` (and the check after an install or an update) counts a UFW rule that accepts SSH on one interface only (`ufw allow in on tailscale0 to any port 22`, in IPv4 or IPv6, by port or OpenSSH profile): it no longer advises `sudo ufw allow 22/tcp`, which would open SSH to the whole Internet.
- Installer: when UFW is active and closes port 80, the port 80 test says so (instead of blaming the hosting provider's firewall) and gives the command to run, reminding you that Basalith opens it itself at the Firewall step, after this test.
- Installer: the wait on the pooler port says what it expects and since when, stops after 2 min (non-blocking check), then `[Enter]` listens again and `[p]` skips.
- Installer: the SSH tunnel command to the console no longer uses the public IP when UFW does not open SSH there: it takes the Tailscale IP if SSH is open only on `tailscale0`, the destination address of the rule, otherwise `<your-ssh-access>` to replace.
- Database health: a database that has never been measured shows "No reading yet" instead of a "Last reading ... ago" borrowed from the server.

### Good to know

- **Going back to an earlier version of Basalith** puts the pool's default
  values (10, 5, transaction, 1,000, 100) back at the next reconciliation;
  `basalith doctor` reports it once you are back on that version.

- **Going back to a binary without modules with configured ports**: `upgrade`
  refuses to go back to a version that does not know the modules only if a
  module is turned off. With a Postgres, pooler or console port other than the
  default, or ports in `BASALITH_FIREWALL_EXTRA_PORTS`, the old version would
  put the default ports back (broken migration aliases) and a firewall without
  the added ports. This only concerns development versions; put the default
  ports back and empty the list before such a rollback.

- **Going back by hand to a binary from before the modules** leaves
  `basalith-collector.service` failed (the old binary does not know the
  `collect` command). It stops by itself, thanks to systemd's start limit;
  `basalith-alertes.service`, however, fails every 5 minutes if alerts were
  active. Remove them with `sudo systemctl disable --now basalith-collector`
  then `sudo systemctl reset-failed basalith-collector`; if alerts were
  active, and only then (otherwise these units do not exist), add
  `sudo systemctl disable --now basalith-alertes.timer` then
  `sudo systemctl reset-failed basalith-alertes.service`. Or go back with
  `sudo basalith upgrade --version vX.Y.Z --allow-downgrade`, which removes
  these units itself. To put a version that knows the modules back from the
  old binary: `sudo basalith upgrade --allow-unhealthy`. Details in
  [the troubleshooting pages](https://basalith.dev/docs/troubleshooting/).
