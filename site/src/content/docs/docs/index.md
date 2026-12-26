---
title: Introduction
description: What Basalith is, how it is built, and where to start in this documentation.
---

Basalith turns a blank VPS into a Postgres server ready for your applications, with a web console to create databases, copy connection URLs, explore data and monitor the server.

Any Postgres client connects to it: serverless platforms (Vercel, Netlify, Cloudflare Workers, AWS Lambda), an app on another server or in a container, or your own computer. The built-in pooler keeps the many short connections of serverless functions from exhausting Postgres, and every connection is encrypted with TLS.

One command installs it:

```sh
curl -fsSL https://basalith.dev/install.sh | sh
```

The [Quickstart](/docs/getting-started/quickstart/) takes you from a blank server to a Vercel app connected to its database.

## Who it is for

Basalith is for developers who build serverless apps (Vercel, Prisma, Drizzle) and want their Postgres on a server they own, without running Postgres, PgBouncer, certificates and backups by hand. You need a VPS with root access over SSH; the installer does the rest and checks everything before it changes anything.

## How it is built

Basalith is a single signed binary, `basalith`. The installer sets up these parts, each one checked and remembered so that running it again finishes what is missing:

| Part | What it is |
|---|---|
| **Postgres 18** | Runs in a Docker container, sized from the memory the server has free when you install. It listens on `127.0.0.1` only (port 5432 by default). |
| **Pooler** | PgBouncer, built on the server from sources embedded in the signed binary. It is the only way in from outside (port 6432 by default), with TLS 1.2 at minimum, and it refuses superusers. |
| **TLS certificate** | With a domain, a Let's Encrypt certificate that Basalith requests and renews itself; applications can verify the server. Without a domain, a certificate Basalith makes for the IP address: connections are encrypted, but applications cannot verify the server. You can also bring your own certificate. |
| **Firewall** | nftables, or UFW if that is the one that is active. Only the pooler port, port 80 (for the certificate, only with a domain) and the ports you add are open to the public; SSH stays as you configured it. |
| **Protection against password guessing** | fail2ban on the pooler, and on the cache if you turn it on: 5 failures in 10 minutes give a one-hour ban, progressive. |
| **Backups** | One dump per database every night, kept for 14 days, in `/var/lib/basalith/backups`, and the monitoring of the server. |
| **Console** | A web console that listens on `127.0.0.1:7400` of the server, never on the Internet. You reach it through an SSH tunnel. |
| **Security updates** | Basalith checks for new versions once a day and, by default, installs by itself the ones that are Basalith security updates. Nothing else is installed without you. |
| **Alerts** | Telegram or Discord messages when something needs your attention. Off by default. |

Each of these parts, except Postgres and the pooler, is a **module** you can turn off, for example to keep an Nginx that already holds ports 80 and 443. See [Alongside other services](/docs/guides/alongside-other-services/).

Each database you create gets its own role, a `DATABASE_URL` for your app (transaction mode) and a `DIRECT_URL` for migrations (session mode), both through the pooler. See [Connect an app](/docs/guides/connect-an-app/).

## What it does not do

- **It does not expose the console.** The console is only reachable through an SSH tunnel, or on the server's Tailscale address if you choose it. Port 443 stays closed.
- **It does not verify the server without a domain.** Without a domain, connections are encrypted, but an application cannot check that it talks to your server. Add a domain for that, at installation or later.
- **It does not make a private network reachable from serverless platforms.** If you install Basalith on a VPN address, only machines on that network can connect; Vercel, Netlify, Cloudflare Workers and AWS Lambda cannot.
- **It does not install on top of an existing Postgres**, and it does not take a port another program already listens on. The installer stops before changing anything.
- **It does not run in a container.** It needs a real system with systemd.

## Update and uninstall

```sh
sudo basalith upgrade                   # latest version, signed; rollback if it does not start
sudo basalith uninstall --keep-data     # removes Basalith, keeps Postgres and the backups
sudo basalith uninstall --delete-data   # removes everything, data included
```

`upgrade` backs up every database before it replaces the binary. `uninstall` leaves Docker installed. See [Updates](/docs/guides/updates/) and [Uninstall](/docs/guides/uninstall/).

## Where to go next

- [Requirements](/docs/getting-started/requirements/): the server, the domain, the ports to open at your hosting provider.
- [Quickstart](/docs/getting-started/quickstart/): from a blank VPS to a connected app.
- [Connect an app](/docs/guides/connect-an-app/): the connection URLs, transaction mode, Prisma, Drizzle and node-postgres.
- [The console](/docs/guides/console/): the SSH tunnel and how to find your way around.
- [Install without a domain](/docs/guides/without-a-domain/) and [Private network](/docs/guides/private-network/): servers reached by IP address or through a VPN.
- [Updates](/docs/guides/updates/), [Backups and restore](/docs/guides/backups-and-restore/), [Add a domain](/docs/guides/add-a-domain/).
- [Troubleshooting](/docs/troubleshooting/): every message of the installer and what to do.

Basalith is open source under the AGPL-3.0 license: [github.com/Koumalabs/basalith](https://github.com/Koumalabs/basalith).
