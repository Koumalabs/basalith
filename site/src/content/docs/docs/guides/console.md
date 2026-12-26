---
title: The console
description: Reach the web console through an SSH tunnel, find your way around it, and manage its administrator accounts.
sidebar:
  order: 3
---

The console is where you create databases, copy connection URLs, explore data and watch the server. It is never exposed to the Internet: it listens on `127.0.0.1:7400` of the server. This page shows how to reach it, how it is organized, and how to manage who can sign in.

## Open the console

### Through an SSH tunnel

This is the default. From your computer, open a tunnel to the server (the end of the installation shows the exact command):

```sh
ssh -L 7400:127.0.0.1:7400 <user>@<server>
```

Keep this session open, then go to `http://localhost:7400`.

### Through Tailscale

If Tailscale runs on the server and you chose it at installation (`--tailscale`), the console also listens on the server's Tailscale address, shown at the end of the installation. The `firewall` module then accepts all traffic that comes in through `tailscale0`. See [Private network](/docs/guides/private-network/).

### Sign in

Sign in with the email address and the password you gave the installer.

Lost the password? On the server:

```sh
sudo basalith admin reset-password you@example.com
```

## Finding your way around

The sidebar follows where you are, and it collapses.

### Outside a database

The sidebar has **Home**, then the **Server** group, and **New database** at the bottom.

**Home** opens on a sentence about the state of the server and the database that needs the most attention, with the reason and a link. Below, **Databases** is a list (cards or table) with a search box and a **Connect** button for each database.

The **Server** group has one page per topic:

| Page | What it is for |
|---|---|
| **Cache** (`/cache`) | the Valkey cache and its accesses; with the `cache` module off, the command that turns it on ([Add a Valkey cache](/docs/guides/valkey-cache/)) |
| **Server health** (`/server`) | the state of the server |
| **Modules** | which modules are on or off ([Alongside other services](/docs/guides/alongside-other-services/)) |
| **Services** | the services Basalith runs |
| **Ports** (`/server/ports`) | the ports open to the outside, those published by Docker and those that listen but are blocked, with the command to copy ([Alongside other services](/docs/guides/alongside-other-services/#see-open-and-close-ports)) |
| **Updates** | the versions of Basalith, Postgres, PgBouncer and Valkey, and the button that installs the new ones ([Updates](/docs/guides/updates/#update-from-the-console)) |
| **Alerts** | Telegram and Discord alerts ([Alerts](/docs/guides/alerts/)) |
| **Configuration** (`/server/configuration`) | the server configuration |
| **Domain** | the domain and the certificate ([Add a domain](/docs/guides/add-a-domain/)) |

### The Ports page

**Ports** lists three groups: **Open to the outside**, **Published by Docker** and **Listening, blocked by the firewall**. Each port shows its program and who opened it. Under a blocked port, the command to open it (for example `sudo basalith firewall open 8080/tcp`) comes with a copy button. The page is read only: **the console never opens or closes a port**. Run the command on the server.

### Inside a database

Inside a database (for example `myapp`), the database switcher is at the top of the sidebar: it changes database without going back through the list. The pages are grouped:

- **Overview**, **Tables** (data explorer) and **SQL editor**;
- **Structure**: **Schema**, **Indexes**, **Functions**, **Triggers**, **Types** and **Extensions**;
- **Monitor**: **Health** and **Backups**;
- **Access**: **Connect** (the connection URLs, see [Connect an app](/docs/guides/connect-an-app/)), **Connection pool** ([Pool settings](/docs/guides/pool-settings/)), **Accounts** ([Restricted accounts](/docs/guides/restricted-accounts/)) and **Settings** (password regeneration, deletion);
- at the bottom: **All projects**, back to Home.

### The command palette

Press `Cmd K` on a Mac or `Ctrl K` elsewhere. The palette goes straight to a page ("Backups of myapp"), to a table, to another database, to a server page, or to **New database**.

## Administrator accounts

The installer creates the first administrator with the email address and password you gave it. Add others, or change a password, from the server.

### Create an administrator

```sh
sudo basalith admin create alice@example.com
```

On a terminal, the command asks for the password twice, without echo (12 characters at minimum). From a script, it reads the password from the first line of standard input:

```sh
echo 'a long password' | sudo basalith admin create alice@example.com
```

```text
Account alice@example.com created.
```

### Change a password

```sh
sudo basalith admin reset-password alice@example.com
```

It reads the new password the same way, and signs out the account's open sessions:

```text
Password of alice@example.com changed; their sessions were signed out.
```

A password shorter than 12 characters is refused: `Password too short: 12 characters minimum.`

## If it fails

If the tunnel opens but the page does not load, or you cannot sign in, see [After installation](/docs/troubleshooting/after-installation/).
