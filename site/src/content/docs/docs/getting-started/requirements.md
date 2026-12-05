---
title: Requirements
description: The server, the domain, the ports and the accesses to prepare before you install Basalith.
sidebar:
  order: 1
---

Before you run the installer, check the server and prepare a domain, the ports at your hosting provider and a way back in. Before it changes anything, the installer checks the system, the resources, the ports, Docker and the DNS again, and explains each failure.

## The server

| | |
|---|---|
| **System** | Ubuntu 24.04 or 26.04, Debian 12 or 13, with systemd (not a container) |
| **Architecture** | amd64 or arm64 |
| **Resources** | 1 core, 1 GB of RAM, 10 GB of free disk at minimum. With less than 2 GB of RAM, the installation goes through but performance is limited: 2 GB is recommended |
| **Access** | root (`sudo`) over SSH |

A blank VPS is best, but Basalith can run alongside other services. The installer stops before changing anything if:

- a program listens on a port Basalith is going to use: 5432 (Postgres), 6432 (the pooler), 7400 if the console is on, and 80 if the `certificate` module is on, with or without a domain (on a server without a domain that already runs a web server on port 80, install with `--without certificate`);
- Postgres is already installed.

A program on another port, and existing Docker containers, are not conflicts. If Docker is missing, the installer installs it; if Docker is older than version 24, remove it first.

## The modules

Each component is a module you can disable: `certificate`, `firewall`, `protection` (against password guessing), `backups`, `console`, `updates` (security updates) and `alerts`. By default, everything is on except alerts. Postgres and the pooler are always installed.

Disable a module when the server already does that job, for example an Nginx that holds ports 80 and 443. See [Alongside other services](/docs/guides/alongside-other-services/).

## Prepare before you start

### A domain name (optional, recommended)

A domain for the database server, for example `db.example.com`. With a domain, applications can verify that they talk to your server (`sslmode=verify-full`).

Without one, the server uses its IP address, detected automatically: the public one, otherwise the private one, so a local network, a VPN or a test virtual machine work too. Basalith then makes its own certificate: connections are encrypted, but applications cannot verify the server. You can add a domain later, from the console (**Server > Domain**) or with `sudo basalith domain set <domain>`. See [Install without a domain](/docs/guides/without-a-domain/) and [Add a domain](/docs/guides/add-a-domain/).

### The DNS record (with a domain)

Create an `A` record (and an `AAAA` record if the server has an IPv6 address) that points the domain to the server's public IP.

:::caution[Cloudflare]
Set the record to "DNS only" (gray cloud). The orange proxy sends the traffic through Cloudflare, and neither the certificate nor the pooler works.
:::

### The ports in your hosting provider's firewall

Open them in your hosting provider's dashboard, not only on the server:

| Port | Why | When |
|---|---|---|
| **80/tcp** | Let's Encrypt certificate creation and renewal | With a domain and the `certificate` module on. Leave it open: renewal needs it. Without a domain, or without this module, there is nothing to open |
| **6432/tcp** | The pooler, where your applications connect | Always, unless you connect only through a VPN (see [Private network](/docs/guides/private-network/)). You can change the port with `--pooler-port` |
| **443** | Nothing | Keep it closed: the console is never exposed to the Internet |

### A way in if SSH fails

Note how to reach your hosting provider's console ("serial" or "VNC" access). The installer changes the firewall; if you ever lose SSH, this is how you regain control.

### An email address

It is used for Let's Encrypt and for the console's administrator account.

### A terminal

The install script reads the interface and the administrator password from a terminal: run it from an interactive SSH session. To install from a script, see [Install without the interface](/docs/getting-started/quickstart/#install-without-the-interface).

## Next

Go to the [Quickstart](/docs/getting-started/quickstart/). If a check fails before the installation, see [Before installation](/docs/troubleshooting/before-installation/).
