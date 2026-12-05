# Installation

Basalith turns a blank server into a Postgres server (Postgres 18, PgBouncer
over TLS, a Let's Encrypt certificate, a firewall, protection against password
guessing, backups) with a web console. This page explains what to prepare,
what the installer does, and how to manage the server afterward.

## 1. What you need

| | |
|---|---|
| **System** | Ubuntu 24.04 or 26.04, Debian 12 or 13, with systemd (not a container) |
| **Architecture** | amd64 or arm64 |
| **Resources** | 1 core, 1 GB of RAM, 10 GB of free disk at minimum. With less than 2 GB of RAM, the installation goes through but performance is limited |
| **Modules** | Each component (certificate, firewall, protection, backups, console, security updates, alerts) is a module you can disable: see [Alongside other services](#6-alongside-other-services). By default, everything is on except alerts. The installer stops before changing anything if a program listens on a port Basalith is going to use (5432, 6432, 7400 if the console is on, 80 if the certificate module is on and you give a domain), or if Postgres is already installed. A program on another port, and existing Docker containers, are not conflicts |
| **Access** | root (`sudo`) over SSH |

### Prepare before you start

1. **A domain name** for the database server, for example
   `vps-prod.exemple.fr`. It is optional and recommended: with a domain,
   applications can verify that they talk to your server. Without one, the
   server uses its IP address, and you can add a domain later (see
   [Installing without a domain](#installing-without-a-domain)).
2. **The DNS record** (with a domain): an `A` record (and an `AAAA` record if
   the server has an IPv6 address) pointing to the server's public IP. On
   Cloudflare, set it to "DNS only" (gray cloud): the orange proxy sends the
   traffic through Cloudflare, and neither the certificate nor the pooler
   works.
3. **The ports in your hosting provider's firewall** (its dashboard, not the
   server):
   - **80/tcp**: certificate creation and renewal (`certificate` module on,
     with a domain). Leave it open; without a domain, or without this module,
     there is nothing to open;
   - **6432/tcp**: the pooler (you can change the port with `--pooler-port`);
   - **443 stays closed**: the console is never exposed to the Internet.
4. **A way in if SSH fails**: your hosting provider's console ("serial" or
   "VNC" access), in case you lose SSH.
5. **An email address**, for Let's Encrypt and the administrator account.

## 2. Run the installation

```sh
curl -fsSL https://basalith.dev/install.sh | sh
```

The script downloads the binary of the latest version, verifies its signature
before running anything, then runs `sudo basalith install`. You can also
download the binary by hand from the repository's releases page and run
`sudo basalith install` yourself.

The script needs a terminal (the interface and the password are read there):
without one, it stops before downloading anything. It also refuses a "latest
version" older than its own (protection against a rollback);
`BASALITH_VERSION=X.Y.Z` lets you install an older version, with a warning. If
`/tmp` forbids execution, run it again with `TMPDIR=<executable folder>`.

### Step 1: the checks

The interface (in the terminal) asks for the domain (optional), the email
address and an administrator password (12 characters at minimum), then runs the checks and
shows each one with ✓, ✗ or a pending marker (○). Without a domain, it asks
for the IP address instead, already filled with the one it detected: press
"Enter" to keep it.

- the system, the resources and the architecture;
- Docker (missing: it will be installed; older than version 24: remove it);
- no conflict: the ports Basalith is going to use are free and no Postgres is
  installed ("Ports and Postgres");
- DNS: the domain points to this server. Without a domain, an "Address" check
  replaces it: the IP address is detected (or given with `--ip`), the public
  one first, otherwise the private one of the default route's interface. A
  private address (local network, VPN) is accepted: only that network can
  reach the server. Loopback and link-local addresses are refused. An address that is on no network interface of the server is
  normal behind NAT (AWS, GCP, floating IP) and does not fail the check;
- **port 80, with a real test**: Let's Encrypt (test environment) reaches the
  server from the Internet. A test run from the server would not see your
  hosting provider's firewall. Without the `certificate` module, this test is
  replaced by the check of the certificate you provide ("Provided
  certificate"). Without a domain, port 80 is not needed and the line says so;
- **the pooler port, from your computer**: once the other checks pass, the
  installer listens on the port for 2 minutes and shows a command to run on
  your computer (`nc -vz <address> 6432`). The connection turns the line ✓
  and the installation starts. This check is not blocking: `p` skips it. On
  a reinstall, PgBouncer already holds the port: the line says so, and
  "Enter" continues.

For each failure, you read the cause and the action to take; "Enter" checks
again. **Nothing is changed on the server until the blocking checks pass.**
Each message is explained in [`troubleshooting.md`](troubleshooting.md).

### Step 2: the installation

Eight steps, each with its duration and a line of detail (a key press shows the
detailed log). The steps that belong to a module are skipped, and say so, when
the module is disabled:

1. **Docker** (from the official repository, key verified by fingerprint), the
   system accounts and the folders;
2. **Firewall** (`firewall` module; nftables, or UFW if that is the one that is
   active): only 80 (`certificate` module on), the pooler port and the ports
   you added are open to the public, and SSH stays as you configured it. An
   automatic rollback removes the rules if SSH stops answering;
3. **TLS certificate** (`certificate` module), requested from Let's Encrypt by
   Basalith itself; without the module, Basalith verifies and uses the
   certificate you provide;
4. **Postgres 18**, in a container, tuned to the RAM;
5. **Pooler** (PgBouncer, built on the server from sources embedded in the
   signed binary), with TLS 1.2 at minimum, superusers refused, and a copy of
   its log;
6. **Protection against password guessing** (`protection` module; fail2ban:
   5 failures in 10 minutes, one-hour ban, progressive);
7. **Backups** (`backups` module): one dump per database every night, kept for
   14 days, in `/var/lib/basalith/backups`; and the monitoring of the server;
8. **Console** (`console` module) **and administrator account**.

Each step is idempotent and its state is remembered: after a failure or a
Ctrl+C, run `sudo basalith install` again and the steps already done are not
redone.

### Step 3: the end

A summary gives the SSH tunnel command, the address of the console and the
location of the logs (`/var/log/basalith/install.log`). Without a domain, it
also gives the fingerprint of the server's certificate.

### Without the interface

To automate (no terminal):

```sh
echo 'administrator password' | sudo basalith install --yes \
  --domain db.exemple.com --email toi@exemple.com
```

Useful options:

| Option | Effect |
|---|---|
| `--domain <name>`, `--email <address>` | the database domain and the email address for Let's Encrypt and the administrator account (taken from the installation already started if missing). `--email` is required without the interface. Without `--domain`, the server uses its IP address |
| `--ip <address>` | the server's IP address, used when there is no `--domain` (detected if missing: the public one first, otherwise the private one; give the public one behind NAT). A private address works when the applications are on the same local network or VPN. Not together with `--domain` |
| `--without <module>` | disables a module; repeatable (`--without certificate --without firewall`) |
| `--cert <file>`, `--key <file>` | the full certificate (chain included) and its key, when the `certificate` module is disabled |
| `--open-ports <list>` | ports to open in the firewall in addition, separated by commas (`443,8080`) |
| `--pooler-port`, `--postgres-port`, `--console-port` | the port of each component (6432, 5432 and 7400 by default) |
| `--tailscale`, `--no-tailscale` | the console also listens (or not) on the server's Tailscale address |
| `--yes` | no interface, and answers "yes" to the questions about ports |

The password is read from the first line of standard input, **only if the
console is on**: with `--without console`, it is neither asked for nor read.

**Standard input redirected, without `--yes`.** As soon as standard input is
not a terminal (a pipe, a file), `install` switches to text mode, with or
without `--yes`. With `--without console` and without `--yes`, nothing reads a
password; the only thing read from standard input is the answer to the
questions about exposed ports (`firewall` module on), one per line.
**A question left unanswered, because standard input has ended, counts as
"yes"**: the port is added to the list of open ports and stays open. This
matters for a script that redirects `/dev/null`: every port listening publicly
that Basalith does not know (not SSH, not the pooler, not port 80 when the
`certificate` module is on, not the ones in `--open-ports`) is added to the
list. To refuse one, write `n` on its line; to have no question asked, list
those ports in `--open-ports` or install without the `firewall` module. With
`--yes`, the answer is "yes" for every port, and the command writes it ("Yes
(--yes): added to BASALITH_FIREWALL_EXTRA_PORTS, it stays open.").

### Installing without a domain

Leave the domain empty in the interface, or leave out `--domain`:

```sh
echo 'administrator password' | sudo basalith install --yes \
  --email you@example.com
# behind NAT (AWS, GCP, floating IP), give the public address:
#   --ip 203.0.113.5
```

The IP address is detected: the public one first, otherwise the private one
of the interface that carries the default route (Docker and other container
interfaces are left out). Behind NAT (AWS, GCP, floating IP) the server does
not see its public address: give it with `--ip`, or type it in the
interface.

**On a local network or a VPN.** A private address (`192.168.…`, `10.…`,
`172.16–31.…`, `100.64.…` for Tailscale, IPv6 `fd…`) is accepted: a server
at home, on an office network, behind WireGuard or Tailscale, or a test
virtual machine. Only machines on that network can connect, and the end of
the installation says so. Loopback and link-local addresses are refused. For
a server reached only through a VPN, see
[Through Tailscale or another VPN](#through-tailscale-or-another-vpn).

Basalith then makes its own certificate (ECDSA P-256, valid for 10 years,
naming only the IP address) instead of asking Let's Encrypt. Connections to
the pooler are still required to use TLS.

**What this protects, and what it does not.** The connection is encrypted:
someone listening on the network sees nothing. But an application cannot
check that it talks to your server: someone who sits between the application
and the server, and presents another certificate, would be accepted by
applications that do not verify. With a domain and a Let's Encrypt
certificate, applications verify the server (`sslmode=verify-full`).

Because the certificate is self-signed, each tool needs its own query string
(the Connect page of the console shows the right one, and warns while the
server has no domain):

| Tool | `sslmode` in the URL |
|---|---|
| psql, pg_dump (libpq) | `require` |
| postgres.js | `require` |
| node-postgres (`pg`) | `no-verify` |
| Prisma 7 | `no-verify` |
| Prisma 6 | `require` |
| Drizzle, drizzle-kit | `no-verify` |

These values were measured with each tool (see
[`deploy/e2e/clients/RESULTS.md`](../deploy/e2e/clients/RESULTS.md)). The
same string applies to `DATABASE_URL` and `DIRECT_URL`. With `sslmode=require`
alone, node-postgres, the Prisma 7 adapter and Drizzle fail with
`self-signed certificate`.

**To verify the server anyway**, download `basalith-server.pem` from the
Connect page and use `sslmode=verify-full&sslrootcert=<path to
basalith-server.pem>`. Check that its fingerprint matches the one in
`sudo basalith status`. This was not measured for every tool: it is the
standard libpq way (psql, pg_dump), and each driver has its own way to take a
root certificate. It gives nothing with Prisma: its Rust engines (Prisma 6 client,
migration engine of Prisma 6 and 7) do not verify the certificate even with
`verify-full`, so for Prisma `verify-full` gives no protection against
impersonation.

`sudo basalith status` shows `Domain  none (connections encrypted, server not
verified)` and the certificate fingerprint; `sudo basalith doctor` shows a
"Domain" note. It is a note, not an error: it never fails `doctor`, never
blocks an update and never sends an alert.

### Through Tailscale or another VPN

Instead of exposing Postgres to the Internet, you can make the server
reachable only through a private network: Tailscale, Headscale, NetBird,
ZeroTier, or WireGuard you set up yourself. Your applications and your
computer join that network, and nobody else even sees the pooler port.

1. **Install the VPN on the server** first, and note its address there: with
   Tailscale, `tailscale ip -4` (an address in `100.64.0.0/10`); with
   WireGuard, the address of the `wg0` interface.
2. **Install Basalith without a domain, with that address.** The installer
   detects the address of the default route, which is the public one: give
   the VPN address yourself.

   ```sh
   echo 'administrator password' | sudo basalith install --yes \
     --email you@example.com --ip 100.101.102.103
   ```

   In the interface, leave the domain empty and replace the IP address that
   is filled in. The "Address" check reads `… is a private address`: that is
   expected. The certificate Basalith makes names this address, and the
   connection URLs use it.
3. **Test the pooler port through the VPN**: from your computer, connected
   to the same network, run the `nc -vz <VPN address> 6432` command shown by
   the installer. A connection that comes through the VPN is accepted.
4. **Keep 6432/tcp closed in your hosting provider's firewall.** The
   `firewall` module opens the pooler port on every interface of the server,
   the public one included: it is the hosting provider's firewall that keeps
   it off the Internet. Without a domain, port 80 does not need to be open
   either. Keep SSH reachable, or reach it through the VPN.
5. **The console** stays behind the SSH tunnel. With Tailscale, `--tailscale`
   also makes it listen on the Tailscale address (the address is shown at the
   end), and the `firewall` module then accepts all traffic that comes in
   through `tailscale0`.

Only machines on the VPN can connect: another server, a container that runs
the VPN client, your computer. A serverless platform (Vercel, Netlify,
Cloudflare Workers, AWS Lambda) is not on your private network and cannot
reach the server this way.

If the VPN address changes (a new Tailscale node, for example), follow
[Changing the IP address of a server without a domain](troubleshooting.md#changing-the-ip-address-of-a-server-without-a-domain).

## 3. Open the console

The console listens on `127.0.0.1:7400` of the server, never on the Internet.
There are two ways to reach it:

- **SSH tunnel** (the default). From your computer:

  ```sh
  ssh -L 7400:127.0.0.1:7400 <user>@<server>
  ```

  then <http://localhost:7400>;
- **Tailscale**: if Tailscale runs on the server and you chose it, the console
  is also on the Tailscale address (shown at the end).

Sign in with the email address and the password from the installation. Lost
the password: `sudo basalith admin reset-password <email>`.

### Finding your way around

The sidebar follows where you are (it collapses). Outside a database, it has
**Home**, then the **Server** group, and **New database** at the bottom.

**Home** opens on a sentence about the state of the server and the database
that needs the most attention, with the reason and a link. Then **Databases** is
a list (cards or table) with a search box and a **Connect** button for each
database.

Inside a database (for example `monapp`), the database switcher is at the top
of the sidebar: it changes database without going back through the list. The
pages are grouped:

- **Overview**, **Tables** (data explorer) and **SQL editor**;
- **Structure**: **Schema**, **Indexes**, **Functions**, **Triggers**,
  **Types** and **Extensions**;
- **Monitor**: **Health** and **Backups**;
- **Access**: **Connect** (the "Connect" screen of the next section),
  **Connection pool**, **Accounts** and **Settings**;
- at the bottom: **All projects**.

The **Server** group of the sidebar has one page per topic: **Server health**
(`/server`), **Modules**, **Services**, **Updates**, **Alerts** and
**Configuration** (`/server/configuration`).

The command palette (`⌘K` or `Ctrl K`) goes straight to a page ("Backups of
monapp"), to a table or to another database.

## 4. Create a database and connect it

In the console, "+ New database" opens a page in three steps (Name, Your
project, Connection): it creates a dedicated role, a database, and an alias for
migrations, then ends on the `.env` and the setup for Prisma 7, Prisma 6,
Drizzle or another tool. The database's "Connect" page (the "Connect" screen)
then gives two URLs:

- `DATABASE_URL`: the pooler in transaction mode, for the application;
- `DIRECT_URL`: the pooler, `_migrate` alias, session mode, for the migrations
  run at build time.

They use `sslmode=verify-full` (on a server without a domain, the query string
of your tool: see [Installing without a domain](#installing-without-a-domain)),
with code ready to paste for Prisma, Drizzle
and node-postgres. **The password is shown only on the creation page**:
afterward you have to regenerate it, from the "Settings" page.
Host your application as close to the server as you can (on a serverless
platform, pick the region nearest to it): each query pays the round trip.

### What transaction mode does not keep

Any Postgres driver connects to the pooler as it would to Postgres: same
protocol, port 6432, TLS required from outside (`sslmode=verify-full` is in
both URLs; node-postgres reads it from the URL). One port serves both modes:
the database name picks it. Hosts that give two ports (one for the
transaction pooler, one for the session pooler or a direct connection) match
`DATABASE_URL` and `DIRECT_URL` here.

Between two transactions, an app on `DATABASE_URL` may get another Postgres
connection, so session state does not follow:

- `SET` outside a transaction (use `SET LOCAL`, or the option in the URL);
- `LISTEN` (`NOTIFY` works);
- `pg_advisory_lock` (use `pg_advisory_xact_lock`);
- temporary tables after the transaction, `WITH HOLD` cursors, `PREPARE`
  written in SQL.

Use `DIRECT_URL` for migration tools (they often take a session lock) and for
a connection that listens. With `--mode session` (see [The pool settings](#the-pool-settings)),
everything works on both URLs, at the cost of one Postgres connection per
connected client; the "Connect" panel then says "session mode" and hides this
list.

On the command line: `sudo basalith project create <name>`, `project list`,
`project delete <name>`.

### Restricted accounts for a database

The application uses the database's owner role. For another use (external
backup, dashboard, contractor), create a restricted account: "Accounts" page of
the database. Each account is a role `<database>.<name>`, with a choice of
"Read-only", "Read and write data" or "Custom" (tables and privileges to
choose). It connects through the pooler, over TLS. **The password and the URLs
are shown only at creation and at regeneration.**

**External backup.** A "Read-only" account (for example `monapp.backup`) and
the session alias `<database>_migrate` are enough for a full `pg_dump`:

```bash
pg_dump --format=custom --file=monapp.dump \
  "postgresql://monapp.backup:<password>@<host>:<port>/monapp_migrate?sslmode=require"
```

A table with row-level security makes this dump fail: the "Accounts" page warns
you.

Good to know:

- When an account is created or changed, Basalith removes from `PUBLIC` the
  right to call the `SECURITY DEFINER` functions that do not belong to a
  superuser. An indirect call by another account (view, column default, policy)
  can then fail. The application (the owner role) is not affected.
- The page also reports the `SECURITY DEFINER` functions created afterward, and
  the privileges granted to everyone (`PUBLIC`) on tables, schemas, the
  database and large objects (the latter combined in a single line). They are
  removed only if you click "Restrict". Beyond 200 lines of the same kind, a
  last line counts the others: restrict the first ones to see the next ones.
- An account whose login was removed by hand (`NOLOGIN`, `CONNECT` privilege
  removed, password expiration date, `CONNECTION LIMIT 0`) can be neither
  changed nor regenerated: the console would give the login back. The page
  reports it ("Login removed by hand") and offers only "Delete"; delete it,
  then create it again to reopen it.
- Changing an account that was changed by hand starts from its effective
  privileges: a table whose schema it no longer had is not picked up, and
  neither is "add" on a table whose sequence it no longer had.
- Deleting a database deletes its accounts. An account that owns objects in
  another database blocks its deletion, until you sort that out by hand. A
  superuser account blocks it too, until you set it back to `NOSUPERUSER` by
  hand. The `<database>.*` roles without Basalith's mark are never touched.
- `restore --replace` reapplies the accounts' privileges, never wider than
  before. An account changed by hand comes back with its real privileges. An
  account whose login was removed by hand (same cases as above) is not
  reapplied, and neither is an account with dangerous attributes (superuser,
  `BYPASSRLS`, membership in another role…). The tables that disappeared are
  listed; a "Custom" account whose tables all disappeared keeps only the right
  to connect. A restore into a new database copies no account.

## 5. Living with the server

| Command | What it does |
|---|---|
| `sudo basalith status` | summary of the state of the server |
| `sudo basalith doctor` | checks the whole installation again and says what to fix |
| `sudo basalith backup list [<database>]` | lists the backups |
| `sudo basalith restore <database> [<file or YYYYMMDD date>]` | restores into a new database `<database>_restore_<date>`; `--replace` replaces the original database after a typed confirmation |
| `sudo basalith cert renew` | renews the certificate (also run twice a day by systemd, if less than 30 days remain) |
| `sudo basalith admin create <email>` | creates another console administrator |
| `sudo basalith pool show` | the pool settings in effect, and where they come from |
| `sudo basalith pool set` | changes the pool settings (see below) |
| `sudo basalith version` | installed version |

### The pool settings

Five settings can be changed after installation, from the Connection pool page
of the console or with the command:

```sh
sudo basalith pool show
sudo basalith pool set [--size N] [--reserve N] [--mode transaction|session] \
                       [--clients N] [--max-connections N] [--yes]
```

`pool show` gives each value in effect and where it comes from: `(default)`, or
`(basalith.conf)` when the key is written there.

| Option | `basalith.conf` key | Default | Range | What a change costs |
|---|---|---|---|---|
| `--size` | `BASALITH_POOL_SIZE` | 10 | 1 to 500 | no interruption: PgBouncer rereads its settings |
| `--reserve` | `BASALITH_POOL_RESERVE` | 5 | 0 to 100 | no interruption |
| `--mode` | `BASALITH_POOL_MODE` | transaction | transaction or session | no interruption; in session mode, each client keeps its connection and the pool fills faster |
| `--clients` | `BASALITH_POOL_CLIENTS` | 1000 | 10 to 3000 | no interruption |
| `--max-connections` | `BASALITH_PG_MAX_CONNECTIONS` | 100 | 20 to 1000 | **Postgres restarts: all databases are cut off for a few seconds** |

The size and the reserve apply to each database; the clients and the Postgres
maximum apply to the whole server. A change is refused, without touching
anything, if the pools could open more connections than Postgres accepts, or if
PgBouncer would run out of file descriptors: the message gives the number and
what to lower.

**The confirmation.** `pool set` prints a before and after table, then asks
`Continue? [y/N]`; with `--max-connections`, the question is preceded by
"Postgres will restart: all databases will be cut off for a few seconds." An
empty answer cancels. `--yes` skips the question (scripts). The command waits
until no installation or update is running (shared lock); otherwise it refuses
without changing anything. If the settings were changed in the meantime (by the
console), it refuses too: run it again to see the new values. Every change,
whether it comes from the console or from the command, leaves a line in the
system log (`journalctl -t basalith-pool` for the command, `journalctl -u
basalith-pool-request` for the console).

The new values are written to `basalith.conf` only once PgBouncer and Postgres
are verified: a failure along the way leaves `basalith.conf` on the old values,
and the message says what state PgBouncer and Postgres are in. The next
`sudo basalith install` picks up what is written in `basalith.conf`.

**Going back to an earlier version of Basalith.** A version older than these
settings ignores these five keys: its reconciliation puts the default values
back in PgBouncer and Postgres, even if `basalith.conf` says otherwise. Back on
the current version, `sudo basalith doctor` reports the difference (a "Connection
pool settings" line, visible in `doctor` only, as needs attention, never
blocking: it names the setting that PgBouncer or Postgres applies and the value
in `basalith.conf`), and `sudo basalith install` puts the values of
`basalith.conf` back.

### Updating

```sh
sudo basalith upgrade
```

Downloads the latest version, **verifies its signature before running anything**,
backs up all the databases, replaces the binary and reapplies the
configuration. If the new version does not start, the old binary and the old
configuration are put back. The rollback covers only the binary and the
configuration: if a version damaged data, the backup made just before is the
only recourse.

Before changing anything, `upgrade` runs the `doctor` checks. If one of them
fails (disk almost full, container stopped…), it refuses: "Nothing was changed:
first fix …". Fix it, then run it again. A systemd unit that only the new
version installs (its file does not exist yet) does not block this check: it is
required after the update.

**On a remote server, run the update in `tmux` or `screen`** (`tmux new -s
upgrade`, then `sudo basalith upgrade`). An SSH disconnection does not stop it
midway: once the replacement has started, it goes to the end or rolls back, and
everything is written to `/var/log/basalith/upgrade.log`. But without `tmux`,
you no longer see what follows. If `sudo basalith status` or `doctor` shows an
"Update" line that says "interrupted", run `sudo basalith upgrade` again: it
first puts the old version back in place, then retries the update.

Options: `--version vX.Y.Z` (a specific version), `--allow-downgrade`.
`--allow-unhealthy` updates despite checks that are already failing, for the
case where the fix for the problem is precisely in the new version. What is
compared: the failing items that the check names (a container, a systemd unit,
the backup of a database, the /var/lib disk (so its percentage can drop a bit
during the update)), and for a check that names none (ports, certificate…), its
exact message. An item that was already failing before the update no longer
counts; any other failing item, or the same message changing, causes a
rollback. On a server without a domain, `--file` and `--version` refuse a
target older than the first version that knows this mode (that version would
ask Let's Encrypt for an IP address): "This server has no domain: Basalith
<version> cannot run it." Only clean `vX.Y.Z` versions are compared: a build
whose version is a hash, or a development build, is not checked. The
automatic return to the previous binary after a failed update is not
affected. `--file <binary>` installs a local binary that is **unsigned**
(development): the tool asks you to type `unsigned`, except with `--yes`.

Postgres stays on version 18; only the minor version changes.

#### Servers that still use French names

`install` and `upgrade` refuse a server that still carries the French names of
an older Basalith (configuration keys, files, systemd units). They refuse
before changing anything, print the message below, and exit with code 1:

```text
This server still uses the French names of an older Basalith. Install the step-3 release first (see CHANGELOG.md), then this one. Found: <comma-separated names>.
```

Install the step-3 release first (commit `5e5908d`; its version tag once
published): it converts the old names. See
[The server still has French names](troubleshooting.md#the-server-still-has-french-names)
for each case, and [`CHANGELOG.md`](../CHANGELOG.md).

### Add a domain later

A server installed without a domain can get one at any time, from the console
(Server > Domain: the page shows the DNS record to create, checks it, then
gets a Let's Encrypt certificate) or on the server:

```sh
sudo basalith domain set vps-prod.exemple.fr
```

Create the `A` record (`vps-prod.exemple.fr` to the server's IP) first, and
open port 80 in your hosting provider's firewall: the command checks the
record, tests port 80 for real, obtains the certificate, makes PgBouncer
reload it without cutting connections, then writes the domain to
`basalith.conf`. A failure before the certificate is installed changes
nothing. The command only adds a domain: it refuses a server that already has
one, and a server whose `certificate` module is off.

What happens to your applications:

- Applications that use `sslmode=require` or `sslmode=no-verify` keep working
  (encrypted, not verified).
- Applications that verify the server with `basalith-server.pem` stop
  connecting, because the server now presents the Let's Encrypt certificate.
  Give them the new URL (Connect page), which verifies with the system
  certificates.
- To get the protection of a domain, move each application to the new
  `DATABASE_URL` and `DIRECT_URL` (`sslmode=verify-full`).

Messages and fixes: [`troubleshooting.md`](troubleshooting.md#adding-a-domain-is-refused-or-fails).

### Security updates

The server watches its updates and, by default, installs by itself the ones
that are **Basalith security updates**. Nothing else is installed without you.

**What it checks**, once a day (at a random time) and fifteen minutes after
each boot, with the command `sudo basalith updates check` (the unit
`basalith-updates-check.timer`):

- the latest published version of Basalith, through its signed files
  (`checksums.txt`, its signature, `version.txt` and `release.json`): the
  binary is not downloaded, and an invalid signature gives "unable to check",
  never "up to date";
- the latest minor version of Postgres 18 published by the project, compared
  with the one that Basalith embeds (this feed is not signed: it warns, it
  never triggers anything);
- the restart requested by Ubuntu (`/var/run/reboot-required`);
- `unattended-upgrades` (enabled?) and the number of pending Ubuntu security
  fixes. Basalith installs no Ubuntu package: that is the role of
  `unattended-upgrades`.

The result is in `/var/lib/basalith/updates.json`. It appears in the console
(as notices in the "Notifications" bell of the page header, and on the
"Updates" page of the Server group),
in `sudo basalith status` and `sudo basalith doctor` (always as needs attention,
never as a failure: `doctor` does not block `upgrade`), and in the alerts if
the `alerts` module is on.

**The only two addresses contacted** are the one of the Basalith releases
(GitHub, and its download redirects) and `www.postgresql.org`, with simple GET
requests, without cookies, without parameters, with `User-Agent: basalith` (no
version and no identifier). For a server without Internet access, set
`BASALITH_UPDATES_NETWORK=off` in `/etc/basalith/basalith.conf`: no more
online checks; the local checks (restart, Ubuntu) stay active.

**What it installs by itself**, and only in the slot: a Basalith version that
is a **security update for your server**, that is, when your version is older
than the signed `securitySince` of the latest version (a normal version
published after a security version therefore does not hide it). It runs
`basalith upgrade --version <signed number>`, with everything `upgrade` already
does (signature verified, backup, rollback if the new version does not start).
A normal version is never installed by itself: it is announced, and you run
`sudo basalith upgrade` when you decide. The same goes for a version that asks
for a typed confirmation (with no rollback possible). The automatic update
never passes `--allow-unhealthy`: a server that is already in a bad state waits
for a person. It never touches the major version of Postgres.

**The slot**: every night at **04:00** (server time), by default. Change it with
`BASALITH_UPDATES_TIME=HH:MM` in `/etc/basalith/basalith.conf`, then
`sudo basalith install` so that the timer follows. A time from 03:00 to 03:59 is
refused: it is the backup window. A missed run (server off) is not caught up on
wake-up, so that nothing is installed in the middle of the day.
`sudo basalith module disable updates` turns off the automatic installation
(Basalith only warns), `sudo basalith module enable updates` turns it back on.

**The safeguards.** The automatic update acts only if:

- the last check is less than 24 hours old (otherwise it runs it again first);
- no update is running or interrupted;
- with the `backups` module on, the last backup is less than 24 hours old.
  Otherwise it makes one first and continues only if it succeeds. **A night
  when the backup is old, there are therefore two backups**: the one of the
  automatic update, then the one that `upgrade` makes itself;
- it has not already failed for this version. The attempt is recorded **as soon
  as the installation starts**. A refusal by `upgrade` before any change
  (state already failing, lock busy, network, signature refused) cancels it:
  the update is retried the following night, with an alert, repeated every day
  as long as this lasts. An installation that fails and then rolls back, or
  that is interrupted (service killed, power cut), counts as failed
  ("interrupted"): the version stays announced, with the failure, until a newer
  version or a manual installation (`sudo basalith upgrade`).

**The automatic restart.** If Ubuntu asks for a restart and the Basalith update
did not fail or was not blocked tonight, the server restarts, with these rules:
at most **one per day** (calendar day, server time); **never** if the server
has been running for less than an hour; never during a backup; and never twice
in a row for the same package versions (if the requested restart comes back
right after, the server warns instead of starting again). When the Basalith
update was blocked or failed, or an update is running or interrupted, the
restart waits: after 24 hours of waiting, the console notice ("Server reboot pending since …", in the
"Notifications" bell) and the "Restart pending" alert say so.

The module and `BASALITH_UPDATES_NETWORK` are reread right before the
installation and right before the restart: turned off in the meantime, nothing
is done that night. If `/etc/basalith/basalith.conf` cannot be read (invalid
value), nothing is applied, and the "Automatic update blocked" alert says
"settings unreadable"; `sudo basalith doctor` shows the same error.

**Without the module, or with `BASALITH_UPDATES_NETWORK=off`, neither
installation nor restart is automatic**: the restarts requested by Ubuntu are
yours to do (Basalith warns).

**The interruption.** A Basalith update restarts the pooler: a few seconds of
refused connections. If it changes the Postgres image (the case of every
Postgres security update), the Postgres container is recreated: the
interruption lasts as long as it takes to stop and restart Postgres, longer
than the pooler's. Each attempt records its measured duration in the history of
the "Updates" page and in `/var/log/basalith/upgrade.log`. A server restart
cuts everything, for about a minute. If that is a bad time, move the slot or
turn off the module.

**Going back to an old version.** A binary older than this feature refuses the
module's `off` key. Before a manual rollback
(`sudo basalith upgrade --allow-downgrade --version …`) to a version older
than the security updates, turn the module back on:
`sudo basalith module enable updates`.

Such a binary does not know the units of the updates either. After a return to
an older version, manual or automatic (the **first** update to a version that
has this feature fails, and `upgrade` puts the old binary back in place),
`basalith-updates-check.timer` and `basalith-updates-auto.timer` stay active and
run every day a `basalith updates` command that the old binary does not have:
their services fail, with no other effect. Remove them:

```sh
sudo systemctl disable --now basalith-updates-check.timer basalith-updates-auto.timer
sudo rm -f /etc/systemd/system/basalith-updates-check.service \
  /etc/systemd/system/basalith-updates-check.timer \
  /etc/systemd/system/basalith-updates-auto.service \
  /etc/systemd/system/basalith-updates-auto.timer
sudo systemctl daemon-reload
```

The next update to a version that has this feature creates them again.

**On Debian.** The checks are written for Ubuntu, and the messages talk about
Ubuntu; on Debian 12 or 13, they apply to the system:

- **the requested restart is not seen.** Basalith reads
  `/var/run/reboot-required`, which Debian does not usually create (a package
  specific to Ubuntu writes it). The restart is therefore always "none
  requested", and the server **never restarts by itself**: after a kernel or
  libc update, restart it yourself (`sudo reboot`, for example when
  `needrestart` asks for it);
- **the pending security fixes are counted** without `apt-check` (absent from
  Debian), with an `apt-get -s upgrade` simulation limited to the `-security`
  origins: the number is correct. If it cannot be read, it appears as "cannot
  be counted";
- **`unattended-upgrades` is not installed by default** on Debian: Basalith
  then reports "Ubuntu automatic updates disabled". Install it and enable it
  (`sudo apt install unattended-upgrades`, then
  `sudo dpkg-reconfigure -plow unattended-upgrades`).

**What this does not guarantee.** A hostile mirror (or a hacked GitHub account
without the signing key) cannot get a version it fabricated installed:
everything is signed. But it can serve an older version, **validly signed**, as
the "latest" and so hide a more recent security version; it cannot get a version
older than the one in place installed (it is never offered). Signatures have no
expiration date in this design: a server that always sees "up to date" while the
project has announced a security version must be checked by hand
(`sudo basalith upgrade`, or compare `sudo basalith version` with the
releases).

### Uninstalling

```sh
sudo basalith uninstall --keep-data      # keeps Postgres 18 and the backups
sudo basalith uninstall --delete-data    # deletes everything
```

The command asks you to type the domain name, except with `--yes`. It removes
the units, the containers, the images, the firewall, fail2ban, the
configuration, the system accounts, then the binary. With `--keep-data`, the
two accounts that own the kept data (`basalith-postgres` and `basalith`) stay,
locked and without a shell: deleting them would free their identifier, which
another account could take over. **Docker stays installed** (it is a system
package you may use elsewhere): the final message gives the command to remove
it. With `--keep-data`, the configuration is kept next to the data: a new
installation on the same server finds them again.

## 6. Alongside other services

Basalith does not require a server to itself. Each component is a **module**
you can disable: Basalith does not set it up, does not touch it, and says what
you take on in its place. The core (Postgres and the pooler) is always
installed. **Docker is not a module**: if it is missing, the installer installs
it; if it is present, it is used as is, without its configuration changing, and
your containers do not block the installation. Basalith touches only its own
(`basalith-postgres`, `basalith-pgbouncer`).

### The modules

| Module | `basalith.conf` key | Default | Disabled: what you do |
|---|---|---|---|
| `certificate` | `BASALITH_MODULE_CERTIFICATE` | on | get and renew the certificate of the database domain yourself (for example with certbot), and add `basalith cert reload` to its renewal. Basalith never opens port 80 |
| `firewall` | `BASALITH_MODULE_FIREWALL` | on | open the pooler port and SSH in your firewall or your hosting provider's. Basalith sets up and changes no rule |
| `protection` | `BASALITH_MODULE_PROTECTION` | on | nothing: the pooler is no longer protected against repeated password guessing (no fail2ban) |
| `backups` | `BASALITH_MODULE_BACKUPS` | on | back up yourself, if you want to. `doctor`, `status` and the console show "backups disabled" |
| `console` | `BASALITH_MODULE_CONSOLE` | on | nothing: no web interface, everything goes through the command line |
| `updates` | `BASALITH_MODULE_UPDATES` | on | install the security updates yourself (`sudo basalith upgrade`): Basalith only warns. See [Security updates](#security-updates) |
| `alerts` | `BASALITH_MODULE_ALERTS` | **off** (a channel is needed) | see [Alerts](#alerts) |

Module names and `basalith.conf` keys are English only. The French module names
of older versions (`certificat`, `pare-feu`, `sauvegardes`, `alertes`,
`mises-a-jour`) are no longer accepted by `module` and `--without`, and a
server that still carries the old French keys is refused (see
[Servers that still use French names](#servers-that-still-use-french-names)).

The possible values are `on` and `off`. `sudo basalith module list` (without
special privileges) shows the state of each module and, for the ones that are
disabled, what you have taken on. Postgres **always** listens on `127.0.0.1`
only, whatever the modules: disabling `firewall` does not expose it.

At installation, the interface offers the list of the seven modules: all
checked except alerts, which cannot be checked there and are configured
afterward (see below). Without the interface, `--without <module>` (repeatable)
gives the same result.

### Example: an Nginx on 80 and 443

An Nginx already holds 80 and 443, and the certificate for `db.exemple.com` is
managed by certbot: Basalith has neither to touch it nor to request its own.

```sh
sudo basalith install --without certificate --without firewall \
  --cert /etc/letsencrypt/live/db.exemple.com/fullchain.pem \
  --key /etc/letsencrypt/live/db.exemple.com/privkey.pem \
  --domain db.exemple.com --email toi@exemple.com
```

Before changing anything, the installer verifies the certificate you provide.
It refuses, with the cause and the action, if one of four points fails: the
files are readable, the certificate is valid today, it covers the database
domain, and the key matches it. The paths must be absolute. The files in
`/etc/letsencrypt` stay yours: Basalith reads them, and never modifies or
deletes them (uninstalling does not either).

Here, nothing listens on 80 and 443 for Basalith: Nginx can keep them. The
pooler, for its part, listens on its port (6432), which you need to open in
your firewall and in your hosting provider's.

### Reloading the certificate after each renewal

PgBouncer reads a **copy** of the certificate. When certbot renews yours, you
have to tell Basalith, otherwise the pooler keeps serving the old one:

```sh
sudo basalith cert reload
```

The command runs the four checks again, copies the certificate to where
PgBouncer reads it, then makes it reload **without cutting connections**. If a
point fails, it keeps the old certificate, exits with a non-zero code and
writes it to the log. The exact line to add to certbot's renewal
(`DeployHookLine`) is:

```sh
certbot renew --deploy-hook "basalith cert reload"
```

or, if you prefer a script, `/etc/letsencrypt/renewal-hooks/deploy/basalith`
(`DeployHookScript`), executable, which runs `/usr/local/bin/basalith cert reload`.
The installer prints these lines at the end, and `doctor` reports a certificate
that was renewed but not yet reloaded.

### The firewall: UFW, and the extra ports to open

If UFW is active, Basalith adds its rules there instead of setting up its
nftables table. **Each rule it adds carries the comment `basalith`** (a rule
`ufw allow 6432/tcp comment basalith`), and Basalith removes only those: an
`allow 80/tcp` rule that you set up yourself is never touched, even if it is
identical. To see them: `sudo ufw status numbered`.

With UFW, Basalith adds only its own openings and closes nothing: your other
ports stay as your UFW rules say. No question is asked about the listening
ports, and nothing is added by default; `module enable firewall` says so in one
line ("UFW is active: your other ports stay managed by your UFW rules."). A
`DENY` or `REJECT` rule of yours placed before Basalith's wins: step 2 reports
it.

With nftables and the `firewall` module on, everything that is not open is
closed, **including your Nginx**. The ports to keep open are declared in
`BASALITH_FIREWALL_EXTRA_PORTS` (a list of ports separated by commas), or with
`--open-ports 443,8080` at installation. The Postgres and console ports are
refused there: they are never opened to the Internet.

To help you, in nftables mode, the installer (and `module enable firewall`)
lists the programs that listen publicly on a port that the firewall would
close, and asks for each one: "nginx is listening on 443: this port will be
closed. Add it to the list?". **Enter means yes.** Without a terminal, it is the
same question, and the end of standard input also means "yes" (see "Without the
interface"). A port published by one of your Docker containers
(`docker-proxy`) is not offered: its traffic does not go through Basalith's
table, which does not close it; a line says so.

### Changing state or port after installation

```sh
sudo basalith module list
sudo basalith module disable firewall
sudo basalith module enable firewall
sudo basalith module disable certificate --cert <fullchain.pem> --key <privkey.pem>
sudo basalith module enable certificate
```

The command checks the prerequisites (the provided certificate is valid, port 80
is free and reachable, SSH is detected…), shows what it is going to do, then asks
for confirmation (`--yes` removes it; disabling `firewall` is confirmed by
typing its name when the output is a terminal, even with `--yes`). During the
change, the apps stay connected: PgBouncer is reloaded, not restarted. Running
the same command again changes nothing and says so.

**Disabling `firewall` with UFW active** removes the `basalith` rules: UFW would
immediately close the pooler (and the certificate's port 80, and your added
ports). The command therefore refuses, even with `--yes`, as long as none of
your UFW rules opens these ports, and gives the command to run first, for
example `sudo ufw allow 6432/tcp`. The same refusal stops `install`
(`--without firewall`, unchecked box, or `BASALITH_MODULE_FIREWALL="off"`
written by hand) and `upgrade` when the module goes from on to disabled, before
any change.

The commands that change the machine (`install`, `upgrade`, `uninstall`,
`module`, `cert renew`, `cert reload`, `alerts configure|remove`) take the same
lock: only one runs at a time, the others refuse. The timer runs (`cert renew`,
the alerts check) skip their turn when the lock is held; `cert reload`, run by
certbot, waits up to 2 minutes.

For a `basalith.conf` setting (a port, the list of open ports, a module), edit
the file, then run `sudo basalith install`: it brings the machine back in line.
An invalid value is refused with a clear message before any change. When the
Let's Encrypt certificate in place covers the domain for more than 30 days, the
port 80 check is not redone ("skipped: certificate valid until …"): a setting
applies even if Let's Encrypt is unreachable. The options of `install`
(`--pooler-port`, `--postgres-port`, `--console-port`, `--open-ports`) write
their value to the file and override the old one, saying so.

**Changing the pooler port changes the applications' URLs** (`DATABASE_URL` and
`DIRECT_URL`): the installer says so before applying, whether the port was
changed by `--pooler-port` or by hand in `basalith.conf`, and the console shows
the new URLs, to copy into your applications. Changing the Postgres port
restarts it (a few seconds of refused connections). Remember also to open the
new pooler port at your hosting provider.

### Alerts

The `alerts` module warns you on **Telegram**, on **Discord**, or on both, when
something needs your attention: it is the safety net of the disabled modules (a
certificate that expires with nobody renewing it, for example).

```sh
sudo basalith alerts configure telegram   # asks for the bot token, then the chat ID
sudo basalith alerts configure discord    # asks for the channel's webhook URL
sudo basalith alerts test                  # sends a test message on each channel
sudo basalith module enable alerts         # starts the check every 5 minutes
sudo basalith alerts remove telegram      # removes a channel
```

- The values are never given as arguments: the command asks for them (without
  echo on a terminal, one per line on standard input otherwise).
- **The Telegram bot token and the Discord webhook URL are kept in a file
  readable by root only** (`/etc/basalith/alerts.conf`, mode `0600`). They never
  appear in the logs, in an alert message or in a console URL, and `module list`
  shows only "configured" or "not configured".
- `alerts test` says, for each channel, whether it worked, and if not why.
- **From the console** (Server → Alerts), you can also save or remove a channel,
  send a test message, and turn the monitoring on or off. The secrets stay in
  the same place, in `/etc/basalith/alerts.conf`, readable by root only: the
  console never touches this file and never shows a secret again (a saved
  channel shows only "configured"; to change a value, paste a new one). Each
  request from the console is applied by root, by the service
  `basalith-alerts-request.service`. If the page says it has no answer, nothing
  was done: look at `sudo journalctl -u basalith-alerts-request`.
- A check runs every 5 minutes (`basalith-alerts.timer`). A problem that
  appears sends a message; as long as it lasts, a reminder goes out every
  24 hours; when it disappears (after two clean checks in a row), a "resolved"
  message announces it. A problem that comes back in less than an hour is
  reopened without a new message. At most 4 messages per problem, per channel
  and per 24 hours. The state already notified is kept on disk: a restart
  resends nothing. The certificate follows its own rhythm: one message at
  14 days, another at 3 days, then every day once it has expired.
- What triggers an alert: a certificate about to expire (Let's Encrypt or
  provided); no successful backup for 36 hours (`backups` module on); a disk
  with less than 10% free on `/var/lib`; a service that is stopped or restarting
  in a loop (Postgres, pooler, console if it is on); an update that rolled back;
  memory above 90% for more than 10 minutes.
- Only outgoing HTTPS requests to Telegram and Discord are made: no port is
  opened.
- If a first update to this version is canceled (rollback), then the old binary
  uninstalls Basalith, delete `/etc/tmpfiles.d/basalith-requests.conf` by hand
  (`sudo rm /etc/tmpfiles.d/basalith-requests.conf`): otherwise
  `systemd-tmpfiles-setup` fails at boot.

### Uninstalling, with these modules

`basalith uninstall` removes only what Basalith set up: never the certificate
you provide, your firewall rules, Docker or your containers.

**A Basalith folder that is a symbolic link** (for example `/var/lib/basalith`
pointing to another disk) is walked only if Basalith can prove that its target
is dedicated to it: the name of the target folder contains "basalith", and it
is neither `/` nor a system folder. Otherwise, **nothing is deleted in the
target**, and the command writes it at the end: "… is a link to …: nothing was
deleted there. Delete what belongs to Basalith yourself." In that case, the link
itself is removed. With `--keep-data`, a link behind which the kept data lives
is **kept** with it ("kept, with your data"). The same goes if the target
contains your certificate or your key: its other files are never deleted.

If the installation fails: [`troubleshooting.md`](troubleshooting.md).
