---
title: Add a domain
description: Give a domain and a Let's Encrypt certificate to a server installed with its IP address, so that applications can verify it.
sidebar:
  order: 6
---

A server [installed without a domain](/docs/guides/without-a-domain/) can get one at any time, from the console or from the command line. Basalith checks the DNS record, gets a Let's Encrypt certificate and makes PgBouncer reload it without cutting connections. Applications can then verify the server (`sslmode=verify-full`).

You need a server installed without a domain, with the `certificate` module on, and a domain name whose DNS you control.

## Before you start

1. **Create the DNS record.** At your registrar, point an `A` record from the domain to the server's address, for example `db.example.com` to `203.0.113.10`. For a server installed with an IPv6 address, use an `AAAA` record. The record is compared with the address the server was installed with (`BASALITH_PUBLIC_HOST`), not with the addresses of its network interfaces: behind NAT, use the public address. Wait for the record to propagate.
2. **With Cloudflare, set the record to "DNS only"** (grey cloud). The proxy would answer in place of the server, and the pooler would not work.
3. **Open port 80 in your hosting provider's firewall** (its console, not on the server), and leave it open: Let's Encrypt uses it to issue the certificate, and every renewal uses it again.

## From the console

Open **Server > Domain** (the page is titled "Domain and certificate"). The page shows the DNS record to create, checks it, then gets the certificate when you click **Get the certificate**.

The console does not change the server itself: it drops a request, and `basalith-domain-request.service` runs the same steps as `basalith domain set`, as root. Its progress goes to the service's log:

```sh
sudo journalctl -u basalith-domain-request
```

Only one request runs at a time. If another Basalith operation (installation, update, setting change) is running, the page answers `busy: ...`: wait for it to finish, then click **Get the certificate** again.

## From the command line

```sh
sudo basalith domain set db.example.com
```

The command:

1. checks the DNS record;
2. tests port 80 for real (Let's Encrypt reaches the server from the Internet);
3. obtains the Let's Encrypt certificate;
4. installs it and makes PgBouncer reload it, without cutting connections;
5. writes the domain to `basalith.conf`, and restarts the console so that it shows the new address.

A failure before the certificate is installed changes nothing: those messages end with `The server keeps its IP address: nothing changed.` Once the certificate is in place, running the same command again finishes the change without asking Let's Encrypt again. Ctrl+C during the checks or the certificate request prints `Interrupted: nothing was changed.`

The command only adds a domain. It refuses:

- a server that already has one: `This server already has a domain (<domain>). Changing it is not supported.`;
- a server whose `certificate` module is off: `The certificate module is off: your certificate is managed outside Basalith.` Turn it on first with `sudo basalith module enable certificate`.

Each message and its fix is listed in [Troubleshooting after the installation](/docs/troubleshooting/after-installation/).

## What happens to your applications

Before the checks start, the command warns: `Applications that verify the server with basalith-server.pem will stop connecting when the certificate changes.`

| How the application connects | After the change |
|---|---|
| `sslmode=require` or `sslmode=no-verify`, with the IP address | keeps working: encrypted, not verified |
| `sslmode=verify-full` with `sslrootcert=basalith-server.pem` | stops connecting: the server now presents the Let's Encrypt certificate |
| the new URL, with the domain and `sslmode=verify-full` | connects and verifies the server with the system certificates |

To get the protection of a domain, copy the new `DATABASE_URL` and `DIRECT_URL` from the Connect page of the console into each application. Do it right away for applications pinned to `basalith-server.pem`.

## Renewal

The certificate renews itself: the systemd timer `basalith-cert-renew.timer` runs `basalith cert renew` twice a day, and the command renews the certificate when it has less than 30 days left. PgBouncer reloads the new certificate without cutting connections. Renewal needs port 80 open from the Internet, every time.

To renew by hand:

```sh
sudo basalith cert renew
```

`--force` renews even if more than 30 days are left. It always requests a new certificate, and Let's Encrypt limits repeated requests: do not run it several times in a row.

If the `alerts` module is on, a certificate about to expire sends an alert (see [Alerts](/docs/guides/alerts/)).

## Next

- [Connect an app](/docs/guides/connect-an-app/) with the new URLs.
- If the command fails: [Troubleshooting after the installation](/docs/troubleshooting/after-installation/).
