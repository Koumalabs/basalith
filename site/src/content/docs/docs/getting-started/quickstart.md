---
title: Quickstart
description: Install Basalith on a blank VPS, create a database and connect a Vercel app to it.
sidebar:
  order: 2
---

This page takes you from a blank VPS to a Vercel app connected to its own database. Before you start, check the [requirements](/docs/getting-started/requirements/): a supported system, a domain pointing to the server (recommended), and ports 80 and 6432 open at your hosting provider.

## Run the installer

Connect to the server over SSH and run:

```sh
curl -fsSL https://basalith.dev/install.sh | sh
```

The script starts the installer as root, through `sudo`: read it first if you want (`curl -fsSL https://basalith.dev/install.sh | less`). It downloads the binary of the latest version, verifies its signature before running anything, then runs `sudo basalith install`.

- It needs a terminal (the interface and the password are read there). Without one, it stops before downloading anything.
- It refuses a "latest version" older than its own, as protection against a rollback. `BASALITH_VERSION=X.Y.Z` installs an older version, with a warning.
- If `/tmp` forbids execution, run it again with `TMPDIR=<executable folder>`.

You can also download the binary by hand from the [releases page](https://github.com/Koumalabs/basalith/releases) and run `sudo basalith install` yourself.

### The checks

The interface asks for the domain (optional), the email address and an administrator password for the console (12 characters at minimum). Without a domain, it asks for the IP address instead, already filled with the one it detected: press Enter to keep it.

It then runs the checks and marks each one as passed, failed or pending:

- **The system**, the resources and the architecture.
- **Docker**: missing, it will be installed; older than version 24, install a recent one yourself (Basalith never removes yours).
- **Ports**: the ports Basalith is going to use are free. A Postgres installed with apt is not a conflict; if port 5432 is taken, the installer asks for another one for Basalith's Postgres.
- **DNS**: the domain points to this server. Without a domain, an **Address** check replaces it: the IP address is detected (or given with `--ip`), the public one first, otherwise the private one of the default route's interface. A private address (local network, VPN) is accepted: only that network can reach the server. Loopback and link-local addresses are refused. An address that is on no network interface of the server is normal behind NAT (AWS, GCP, floating IP) and does not fail the check.
- **Port 80, with a real test**: Let's Encrypt (test environment) reaches the server from the Internet. A test run from the server itself would not see your hosting provider's firewall. Without the `certificate` module, this test is replaced by the check of the certificate you provide ("Provided certificate"). Without a domain, port 80 is not needed and the line says so.
- **The pooler port, from your computer**: once the other checks pass, the installer listens on the port for 2 minutes and shows a command to run on your computer:

  ```sh
  nc -vz <address> 6432
  ```

  The connection marks the line as passed and the installation starts. This check is not blocking: `p` skips it. On a reinstall, PgBouncer already holds the port: the line says so, and Enter continues.

For each failure, the interface gives the cause and the action to take; Enter checks again. **Nothing is changed on the server until the blocking checks pass.** Each message is explained in [Before installation](/docs/troubleshooting/before-installation/).

### The installation

Eight steps follow, each with its duration and a line of detail (a key press shows the detailed log). A step that belongs to a disabled module is skipped, and says so.

1. **Docker** (from the official repository, key verified by fingerprint; an existing Docker source is reused and a new one is removed again if `apt-get update` fails), the system accounts and the folders.
2. **Firewall** (`firewall` module; nftables, or UFW if that is the one that is active): only 80 (when the `certificate` module is on and you give a domain), the pooler port and the ports you added are open to the public, and SSH stays as you configured it. An automatic rollback removes the rules if SSH stops answering.
3. **TLS certificate** (`certificate` module), requested from Let's Encrypt by Basalith itself. Without the module, Basalith verifies and uses the certificate you provide.
4. **Postgres 18**, in a container, sized from the memory the server has free. It runs under the `basalith-postgres` account, with ID 999 when that ID is free and another one otherwise. The summary shows `Postgres memory: … (shared buffers)`.
5. **Pooler** (PgBouncer, built on the server from sources embedded in the signed binary), with TLS 1.2 at minimum, superusers refused, and a copy of its log (`pgbouncer.log`, kept to the last 50 MiB).
6. **Protection against password guessing** (`protection` module; fail2ban on the pooler, and on the cache if you turn it on: 5 failures in 10 minutes, one-hour ban, progressive).
7. **Backups** (`backups` module): one dump per database every night, kept for 14 days, in `/var/lib/basalith/backups`; and the monitoring of the server.
8. **Console** (`console` module) and administrator account.

Each step is idempotent and its state is remembered: after a failure or a Ctrl+C, run `sudo basalith install` again and the steps already done are not redone. If a step fails, see [Installation steps](/docs/troubleshooting/installation-steps/).

### The end

A summary gives the SSH tunnel command, the address of the console and the location of the logs (`/var/log/basalith/install.log`). Without a domain, it also gives the fingerprint of the server's certificate.

## Open the console

The console listens on the server only. From your computer, open the SSH tunnel shown at the end of the installation:

```sh
ssh -L 7400:127.0.0.1:7400 <user>@<server>
```

Then open `http://localhost:7400` and sign in with the email address and the password you gave the installer. More in [The console](/docs/guides/console/).

## Create a database

1. In the console, click **New database** at the bottom of the sidebar.
2. **Name**: type the database name, for example `myapp` (lowercase letters, digits and `_`, starting with a letter, 41 characters at most). It is also the name of its role. Basalith creates the database, its role and a `myapp_migrate` alias for migrations.
3. **Your project**: pick what you connect with: Prisma 7, Prisma 6, Drizzle, or Other.
4. **Connection**: the page shows `DATABASE_URL` and `DIRECT_URL`, and the setup for your tool.

:::caution[The password is shown only once]
Copy both variables before you close the page (**Copy both in .env format**). Afterward, the URLs show `PASSWORD` in its place, and the only way to get a password is to regenerate it from the database's **Settings** page.
:::

## Add the variables to Vercel

In your Vercel project, open **Settings > Environment Variables** and add both:

| Name | Value |
|---|---|
| `DATABASE_URL` | the pooler in transaction mode, for the app |
| `DIRECT_URL` | the `_migrate` alias in session mode, for migrations at build time |

Put the same two lines in `.env` in your project, for local development. Variables apply to new deployments: redeploy after adding them.

Pick the Vercel region closest to your server: each query pays the round trip. The console's **Connect** panel names the recommended region.

Then follow the steps for your ORM (install, files, migrations) shown in the console, or in [Connect an app](/docs/guides/connect-an-app/#set-up-your-orm). With Prisma, run `prisma migrate deploy` against Basalith, not `prisma migrate dev`.

## Check that it works

From your computer, connect with `psql` (the **Direct** view of the Connect panel gives this command; the password is asked for at launch):

```sh
psql "postgresql://myapp@db.example.com:6432/myapp?sslmode=verify-full&sslrootcert=system"
```

`sslrootcert=system` makes psql verify the certificate with the system's certificates (psql 16 or later; with an older psql, use `sslmode=require`). Without a domain, the command has `sslmode=require` instead.

On the server, `sudo basalith project list` shows each database with its size, its open connections and its tables. Once your app is deployed and has run a query, its connections appear there.

## Install without the interface

To automate the installation (no terminal), give the options on the command line and the administrator password on the first line of standard input:

```sh
echo 'administrator password' | sudo basalith install --yes \
  --domain db.example.com --email you@example.com
```

| Option | Effect |
|---|---|
| `--domain <name>`, `--email <address>` | The database domain, and the email address for Let's Encrypt and the administrator account (taken from the installation already started if missing). `--email` is required without the interface. Without `--domain`, the server uses its IP address |
| `--ip <address>` | The server's IP address, used when there is no `--domain` (detected if missing: the public one first, otherwise the private one; give the public one behind NAT). A private address works when the applications are on the same local network or VPN. Not together with `--domain` |
| `--without <module>` | Disables a module; repeatable (`--without certificate --without firewall`) |
| `--cert <file>`, `--key <file>` | The full certificate (chain included) and its key, when the `certificate` module is disabled |
| `--open-ports <list>` | Ports to open in the firewall in addition, separated by commas (`443,8080`) |
| `--pooler-port`, `--postgres-port`, `--console-port` | The port of each component (6432, 5432 and 7400 by default) |
| `--tailscale`, `--no-tailscale` | The console also listens (or not) on the server's Tailscale address |
| `--yes` | No interface, and answers "yes" to the questions about ports |

The password is read from the first line of standard input **only if the console is on**: with `--without console`, it is neither asked for nor read.

### Standard input redirected, without `--yes`

As soon as standard input is not a terminal (a pipe, a file), `install` switches to text mode, with or without `--yes`. With `--without console` and without `--yes`, nothing reads a password; the only thing read from standard input is the answer to the questions about exposed ports (`firewall` module on), one per line.

:::caution[An unanswered question counts as "yes"]
A question left unanswered because standard input has ended counts as "yes": the port is added to the list of open ports and stays open. This matters for a script that redirects `/dev/null`: every port listening publicly that Basalith does not know (not SSH, not the pooler, not port 80 when the `certificate` module is on and you gave a domain, not the ones in `--open-ports`) is added to the list.
:::

To refuse a port, write `n` on its line. To have no question asked, list those ports in `--open-ports`, or install without the `firewall` module. With `--yes`, the answer is "yes" for every port, and the command writes it:

```text
Yes (--yes): added to BASALITH_FIREWALL_EXTRA_PORTS, it stays open.
```

## Next

- [Connect an app](/docs/guides/connect-an-app/): transaction mode, TLS, Prisma, Drizzle, node-postgres.
- [Restricted accounts](/docs/guides/restricted-accounts/): a read-only account for a dashboard or an external backup.
- [Install without a domain](/docs/guides/without-a-domain/) or [through a private network](/docs/guides/private-network/).
- Something failed: [Troubleshooting](/docs/troubleshooting/).
