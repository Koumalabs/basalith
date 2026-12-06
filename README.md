<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/design/assets/readme/banniere-sombre.svg">
  <img src="docs/design/assets/readme/banniere-clair.svg" alt="Basalith: a blank VPS becomes a Postgres server ready for serverless">
</picture>

# Basalith

Basalith turns a blank VPS into a Postgres server ready for your applications, with a web console to create databases, copy connection URLs, explore data and monitor the server.

Any Postgres client connects to it: serverless platforms (Vercel, Netlify, Cloudflare Workers, AWS Lambda), an app on another server or in a container, or your own computer. The built-in pooler (PgBouncer) keeps the many short connections of serverless functions from exhausting Postgres, and every connection is encrypted with TLS.

```sh
curl -fsSL https://basalith.dev/install.sh | sh
```

The script downloads the `basalith` binary, checks its signature, then starts the installer. It runs as root: read it before you run it (`curl -fsSL https://basalith.dev/install.sh | less`).

## Before you start

- **A VPS** (preferably blank; Basalith can run alongside your other services, see below): Ubuntu 24.04 or 26.04, Debian 12 or 13, amd64 or arm64, at least 1 GB of RAM and 10 GB of free disk (2 GB of RAM recommended).
- **A domain name** (optional, recommended), for example `vps-prod.exemple.fr`, with a DNS `A` record pointing to the server's public IP. On Cloudflare, leave it as "DNS only" (gray cloud). Without a domain, the server uses its IP address, detected automatically (the public one, otherwise the private one: a local network, a VPN or a test virtual machine work too), and a certificate it makes itself: connections are encrypted, but applications cannot verify that they talk to your server. You can add a domain later from the console (Server > Domain) or with `sudo basalith domain set <domain>`.
- **Port 6432 open in your hosting provider's firewall** (not only on the server) for the connection pooler (keep it closed if you connect only through a VPN, see below), and **port 80** if you use a domain: it is used for the Let's Encrypt certificate and its renewal.
- **Port 6380 open in your hosting provider's firewall**, only if you turn on the optional Valkey cache (`sudo basalith module enable cache`, or `--with cache` at installation): it is off by default. See [Add a Valkey cache](https://basalith.dev/docs/guides/valkey-cache/).
- **A fallback access**: your hosting provider's console, in case you need to regain control without SSH.

The installer checks all of this before it changes anything, and explains each failure. It even tests the pooler port from your computer: it shows an `nc -vz <address> 6432` command to run, and waits for the connection. Details: [requirements](https://basalith.dev/docs/getting-started/requirements/), and [installing without a domain](https://basalith.dev/docs/guides/without-a-domain/).

**Only through a private network?** Install with the server's Tailscale (or WireGuard, NetBird…) address and keep the pooler port closed at your hosting provider: only machines on that network can connect. See ["Private network"](https://basalith.dev/docs/guides/private-network/).

**A server that already does something else?** Each component (`certificate`, `firewall`, `protection`, `backups`, `console`) is a module you can disable, and the `cache` module (a Valkey cache for your apps) is a module you can enable: `sudo basalith install --without certificate --without firewall --cert <fullchain.pem> --key <privkey.pem>` leaves an Nginx on 80 and 443. Telegram or Discord alerts monitor what you take charge of. See ["Alongside other services"](https://basalith.dev/docs/guides/alongside-other-services/).

## Open the console

The console is never exposed to the Internet: it listens on the server, on `127.0.0.1:7400`. From your computer, open an SSH tunnel (the exact command is shown at the end of the installation):

```sh
ssh -L 7400:127.0.0.1:7400 <user>@<server>
```

then go to <http://localhost:7400> and sign in with the account created during the installation.

In a database (`myapp`, for example), the sidebar leads to its overview (health, figures, charts), its tables and the SQL editor, the connection and backups, the activity, errors and slow queries, then the settings. `⌘K` (or `Ctrl K`) opens a palette to go to a page, a table or another database.

## Update, uninstall

```sh
sudo basalith upgrade                       # latest version, signed; rollback if it does not start
sudo basalith uninstall --keep-data         # removes Basalith, keeps Postgres and the backups
sudo basalith uninstall --delete-data       # removes everything, data included
```

`upgrade` backs up every database before it replaces the binary. `uninstall` leaves Docker installed.

## Documentation

The documentation is at [basalith.dev/docs](https://basalith.dev/docs/):

- [Quickstart](https://basalith.dev/docs/getting-started/quickstart/): from a blank VPS to a connected app
- [Guides](https://basalith.dev/docs/guides/connect-an-app/), [CLI reference](https://basalith.dev/docs/reference/cli/)
- [Troubleshooting](https://basalith.dev/docs/troubleshooting/): the installer's messages and what to do

For the project itself:

- [Contributing](CONTRIBUTING.md), [Security](SECURITY.md), [Code of conduct](CODE_OF_CONDUCT.md)
- [Changelog](CHANGELOG.md)

## License

[AGPL-3.0](LICENSE). External contributions go through a contributor agreement: [`CLA.md`](CLA.md).
