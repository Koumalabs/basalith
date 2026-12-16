---
title: Install without a domain
description: Install Basalith on a server's IP address, with a self-signed certificate, and connect your apps to it.
sidebar:
  order: 4
---

You can install Basalith without a domain name: applications connect to the server's IP address, over TLS, with a certificate the server makes itself. You need a server that meets the [requirements](/docs/getting-started/requirements/). You can [add a domain](/docs/guides/add-a-domain/) at any time later.

## Install with the IP address

In the installation interface, leave the **Domain** field empty. The **IP address** field is filled in with the address Basalith detected; check it, or type another one.

Without the interface, leave out `--domain`:

```sh
echo 'administrator password' | sudo basalith install --yes \
  --email you@example.com
```

The email address is still required, with or without a domain: it is the console administrator's account.

### How the address is detected

Without `--ip`, the installer takes the server's public address. If it finds none, it takes the private address of the interface that carries the default route. Docker and other container interfaces (such as `docker0`) are left out.

Behind NAT (AWS, GCP, a floating IP), the server does not see its public address: it only sees a private one, and the installer proposes it and says it is private. Give the public address with `--ip`, or type it in the interface, otherwise applications on the Internet cannot connect:

```sh
echo 'administrator password' | sudo basalith install --yes \
  --email you@example.com --ip 203.0.113.10
```

The **Address** check then reads `203.0.113.10 is not on any network interface: normal behind NAT. Nothing here proves it reaches this server: test a connection after the installation`. This is not a failure. After the installation, connect from your computer to confirm that the address reaches this server.

`--domain` and `--ip` exclude each other (`Give --domain or --ip, not both`). IPv6 addresses can be given with or without brackets, for example `--ip 2001:db8::5`.

### Private addresses

A private address is accepted: `10.x`, `172.16-31.x`, `192.168.x`, `100.64-127.x` (Tailscale) and IPv6 `fd00::/8`. Use one for a server at home, on an office network, behind WireGuard or Tailscale, or a test virtual machine. Only machines on that network can connect, and the end of the installation says so: `Only machines on the same local network or VPN can connect: <address> is a private address.` For a server reached only through a VPN, follow [Install on a private network](/docs/guides/private-network/).

Loopback (`127.0.0.1`, `::1`), link-local (`169.254.x.x`, `fe80::`), unspecified (`0.0.0.0`) and multicast addresses are refused: they only exist on the server itself.

### What changes during the installation

- The **Address** check replaces the **DNS** and **Port 80** checks. Nothing is resolved, and **Port 80** shows `no domain: not needed`.
- Port 80 is not opened and not used. A web server already on port 80 is not a conflict.
- Basalith does not call Let's Encrypt. Step 3 makes a self-signed certificate: ECDSA P-256, valid for 10 years, naming only the IP address (step detail: `self-signed for <address> (valid until <date>)`).
- The summary screen says `1. No DNS record needed: applications connect to <address>`, followed by `Behind a NAT, check that this address reaches this server.`

Older versions opened port 80 even without a domain. When you update such a server, Basalith closes it, unless a program is listening on it (an Nginx, for example): then port 80 stays open, and the install log says `Port 80 stays open: nginx is listening on it (kept open; close it with sudo basalith firewall close 80/tcp).` The port is added to `BASALITH_FIREWALL_EXTRA_PORTS`. A server with nothing on port 80 ends with it closed. When you later add a domain with `sudo basalith domain set`, Basalith opens port 80 for the Let's Encrypt test.

Running the installation again, or an update, keeps the same certificate as long as it covers the address and has more than 30 days left, so its fingerprint does not change. The renewal timer stays installed (it is used once you add a domain), but it never calls Let's Encrypt for this certificate: `sudo basalith cert renew` prints `Self-signed certificate: nothing to renew.`

## What the certificate protects

Connections to the pooler must still use TLS: the server never accepts plain text (`sslmode=disable` gets `FATAL: SSL required`).

- **The connection is encrypted.** Someone listening on the network sees nothing.
- **The server is not verified.** An application cannot check that it talks to your server: someone between the application and the server who presents another certificate would be accepted by applications that do not verify.

With a domain and a Let's Encrypt certificate, applications verify the server (`sslmode=verify-full`). See [Add a domain](/docs/guides/add-a-domain/).

## Connect your applications

Because the certificate is self-signed, a client that verifies the server by default refuses it. Each tool needs its own `sslmode`. The **Connect** page of the console gives the right connection strings: its Variables view asks for your tool (Prisma 7, Prisma 6, Drizzle, Other) and gives both URLs, and warns while the server has no domain. **Other** gives `sslmode=require`: a plain node-postgres (`pg`) app needs `sslmode=no-verify` instead (see [TLS and certificate verification](/docs/guides/connect-an-app/#tls-and-certificate-verification)).

| Tool | `sslmode` in the URL |
|---|---|
| psql, pg_dump (libpq) | `require` |
| postgres.js | `require` |
| node-postgres (`pg`) | `no-verify` |
| Prisma 7 | `no-verify` |
| Prisma 6 | `require` |
| Drizzle, drizzle-kit | `no-verify` |

These values were measured with each tool. The same value applies to `DATABASE_URL` and `DIRECT_URL`.

:::caution[`sslmode=require` is not enough for every tool]
node-postgres treats `require` as `verify-full`. With `sslmode=require` alone, node-postgres, the Prisma 7 adapter and Drizzle fail with `self-signed certificate`. Use `no-verify` for them.
:::

The errors each tool gives with the wrong value are listed in [Connecting to a server without a domain](/docs/troubleshooting/installation-steps/#connecting-to-a-server-without-a-domain).

### Verify the server anyway

You can make a client verify the self-signed certificate itself:

1. Download `basalith-server.pem` from the **Connect** page (**Download the server certificate**).
2. Check that its fingerprint matches the one the server shows. `sudo basalith status` and the end of the installation show `Certificate: self-signed, fingerprint <SHA-256>`; the console shows it as **Fingerprint (SHA-256)**, with a copy button, on the Connect page and in the **Current address** card of **Server > Domain**.
3. Use `sslmode=verify-full&sslrootcert=<path to basalith-server.pem>`.

This is the standard libpq way (psql, pg_dump). It was not measured for every tool: each driver has its own way to take a root certificate.

:::caution[Prisma does not verify]
Prisma's Rust engines (the Prisma 6 client, and the migration engine of Prisma 6 and 7) do not verify the certificate, even with `verify-full`. For Prisma, `verify-full` gives no protection against impersonation: it protects against eavesdropping only, as `require` does.
:::

## How the server reports it

- `sudo basalith status` shows `Domain  none (connections encrypted, server not verified)` and the certificate fingerprint.
- `sudo basalith doctor` shows a **Domain** note: `none: connections are encrypted, but applications cannot verify this server`, with the action `Add a domain: console, Server > Domain, or sudo basalith domain set <domain>.` On such a server, `doctor` checks the address (**Address**) instead of the DNS record.

This is a note, not an error: it never fails `doctor`, never blocks an update and never sends an alert.

## Change the IP address

Running the installation again with `--ip` and another address is refused with `The installation started is for <current address>.`, followed by `Run sudo basalith install --ip <current address> again. To change the address, edit BASALITH_PUBLIC_HOST in /etc/basalith/basalith.conf, then run sudo basalith install.` (the message shows the address already installed). To move a server without a domain to a new address, for example `203.0.113.20`:

1. Edit `/etc/basalith/basalith.conf` and set the address:

   ```ini title="/etc/basalith/basalith.conf"
   BASALITH_PUBLIC_HOST="203.0.113.20"
   ```

2. Run the installation with no option. It reads the address from the file, redoes the steps already done and makes a new self-signed certificate for the new address.

   ```sh
   sudo basalith install
   ```

3. Update your applications. The app URLs name the address: copy them again from the console. The certificate and its fingerprint change too: applications that verify the server with `basalith-server.pem` must download it again from the Connect page.

## Next

- [Add a domain](/docs/guides/add-a-domain/) so that applications can verify the server.
- [Install on a private network](/docs/guides/private-network/) to keep the server off the Internet.
