---
title: Before installation
description: The messages you can see before Basalith changes anything on the server, and how to fix each one.
sidebar:
  order: 2
---

These messages appear before the installation changes anything: when you run the command, and during the checks. Each check is marked with a check mark (passed), a cross (failed) or a circle (pending). A cross blocks the installation and shows the cause ("Detail") and the action. Fix it, then press Enter in the interface to check again, or run `sudo basalith install` again. How to read these messages: [Troubleshooting](/docs/troubleshooting/).

## Before you start

### The command asks for sudo

```text
Run it with sudo: sudo basalith install
```

**Why.** These commands must run as root: `basalith install`, `upgrade`, `uninstall`, `status`, `doctor`, `module enable`, `module disable`, `alerts configure`, `alerts remove`, `alerts test`, `cert renew` and `cert reload`. `module list` does not need it.

**What to do.** Prefix the command with `sudo`.

### The installation was canceled

```text
Canceled: run "sudo basalith install" again to resume; the steps already done will not be redone.
```

**Why.** You interrupted the installer (Ctrl+C).

**What to do.** Run `sudo basalith install` again.

## System

### Unsupported system

```text
Detail: … is not supported (…)
Action: Reinstall the server with Ubuntu 24.04 or 26.04, or Debian 12 or 13.
```

**Why.** Basalith supports Ubuntu 24.04 and 26.04, and Debian 12 and 13.

**What to do.** Reinstall the server with one of these systems.

### Unsupported architecture

```text
Detail: architecture … is not supported (amd64, arm64)
Action: Use an amd64 or arm64 server.
```

**Why.** Basalith runs on amd64 and arm64 only.

**What to do.** Use an amd64 or arm64 server.

### Server too small

```text
Detail: server too small: it needs …
Action: Use a server with at least 1 core, 1 GB of RAM and 10 GB of free disk.
```

**Why.** The message lists what is missing: `at least 1 core`, `at least 1 GB of RAM (… GB detected)`, `at least 10 GB free (… GB detected)`.

**What to do.** Use a bigger server, or free disk space.

### Less than 2 GB of RAM

```text
warning: less than 2 GB of RAM, performance will be limited
```

**Why.** The server has between 1 and 2 GB of RAM. This is a warning, not an error: the installation goes through.

**What to do.** Nothing, or use a server with more memory.

## Docker

A missing Docker is not an error: the installer installs it at step 1.

### Docker too old (check)

```text
Detail: Docker … is installed; Basalith needs version 24 or later
Action: Install Docker 24 or later from Docker's repository (https://docs.docker.com/engine/install/), then press Enter.
```

**Why.** Basalith needs Docker 24 or later. It never removes a Docker that is already there.

**What to do.** Install a recent Docker by following Docker's documentation, then run the installation again.

### The Docker version is unreadable

```text
Detail: the Docker version is unreadable (docker --version)
Action: Check the Docker installation, then press Enter.
```

**Why.** `docker --version` did not give a version the installer can read.

**What to do.** Check the Docker installation, then press Enter.

## Ports and Postgres

Basalith lives alongside your other services: a program listening on another port, an Nginx on 443 or your Docker containers are not conflicts. The installer stops only if a program listens on **a port Basalith will use**:

- Postgres (5432) and the pooler (6432), always;
- the console (7400), if the `console` module is on;
- port 80, if the `certificate` module is on;
- the cache port (6380), if the `cache` module is on.

Port 80 counts only with a domain: on a server without a domain, a program on 80 is not a conflict.

One message can gather several conflicts, separated by `; `. To find which program holds a port: `sudo ss -ltnp`.

### A program is listening on port 80

```text
Detail: … is listening on 80, wanted by Let's Encrypt (certificate module)
Action: Find the program with sudo ss -ltnup. Let's Encrypt needs port 80 for the certificate: to keep your program on it, install without a domain (leave out --domain), or without the certificate module (--without certificate) with your own certificate (--cert, --key).
```

**Why.** A program, often an Nginx, holds port 80, which Let's Encrypt needs to issue the certificate. Basalith never asks you to stop it.

**What to do.** Keep your program on port 80 and either install without a domain, or install without the `certificate` module and give your own certificate. See [Alongside other services](/docs/guides/alongside-other-services/#example-an-nginx-on-80-and-443).

### A program is listening on the Postgres port

```text
Detail: Port 5432 is used by <program>.
Action: Choose another port: sudo basalith install --postgres-port 5433
```

**Why.** Another program holds 5432 on `127.0.0.1` or on all addresses. The message names it ("a program" when it is unknown) and suggests the first free port after it. A program on another address, such as `::1` or a LAN address, does not count.

**What to do.** In the interface and in text mode, the installer asks: `Port 5432 is used by <program>. Postgres port for Basalith [5433]:`. Press Enter to take the suggestion, or type a port between 1 and 65535. With `--yes`, nothing is chosen for you: run the command in the action.

### A Postgres installed with apt

```text
A Postgres installed with apt is on port 5432: Basalith uses port 5433.
```

**Why.** Not an error. A Postgres installed with apt is left alone, and Basalith's Postgres lives next to it.

If a stopped apt Postgres is set to the port Basalith uses and its `postgresql` service is disabled, the installer warns: `A Postgres installed with apt is set to port 5432, the port Basalith uses: it cannot start while Basalith runs. To keep both, choose another port: sudo basalith install --postgres-port 5433`.

**What to do.** Nothing, or choose another port as the warning says.

### A stopped apt Postgres that starts at boot

```text
Detail: The Postgres installed with apt is configured on port 5432 and starts at boot.
Action: Choose another port: sudo basalith install --postgres-port 5433
```

**Why.** The apt Postgres is stopped, but it is set to the port Basalith uses and its `postgresql` service is enabled: after a restart of the server, both would race for the port.

**What to do.** As for a taken port: in the interface and in text mode, the installer asks `The Postgres installed with apt is configured on port 5432 and starts at boot. Postgres port for Basalith [5433]:`. With `--yes`, run the command in the action. Basalith never stops or disables your Postgres.

### A program is listening on the pooler or console port

```text
Detail: … is listening on 6432, wanted by the pooler
Action: Find the program with sudo ss -ltnup. To keep it, choose another port for the pooler (--pooler-port).
```

The same message exists for `the console` (`--console-port`).

**Why.** Another program holds a port that a Basalith component needs. The message names it ("a program" when it is unknown).

**What to do.** Give that component another port: `--pooler-port` or `--console-port`. Basalith never asks you to stop the program.

### A program is listening on the cache port

```text
Detail: … is listening on 6380, wanted by the cache (cache module)
Action: To keep it, choose another port for the cache (BASALITH_CACHE_PORT in /etc/basalith/basalith.conf).
```

**Why.** You enabled the `cache` module (`--with cache`, or the box checked in the interface), and another program, often a Redis or a Valkey of your own, holds its port.

**What to do.** Write another port in `BASALITH_CACHE_PORT` in `/etc/basalith/basalith.conf`, then run the installation again.

### Could not list the listening ports

```text
Detail: could not list the listening ports (ss): …
Action: Install iproute2 (sudo apt-get install iproute2), then press Enter.
```

**Why.** The `ss` command, from the `iproute2` package, is missing or failed.

**What to do.** Install `iproute2`, then press Enter.

## DNS

With a domain, its name must point to the public address of this server.

### No A record

```text
Detail: no A record for …
Action: Create this record at your registrar, then press Enter: A  …
```

**Why.** The domain has no A record.

**What to do.** Create the exact record the action gives. Allow a few minutes to a few hours for it to propagate.

### The domain points to another address

```text
Detail: … points to …, but this server is …
Action: Change the A record so that it points to …
```

**Why.** The A record points to another server.

**What to do.** Change the A record to this server's address, as the action says.

### An AAAA record points elsewhere

```text
Detail: the AAAA record of …
Action: Delete the AAAA record (or point it to this server), then press Enter.
```

**Why.** The domain has an IPv6 (AAAA) record that does not lead to this server.

**What to do.** Delete the AAAA record, or point it to this server.

### The domain goes through the Cloudflare proxy

```text
Detail: … goes through the Cloudflare proxy (orange cloud)
Action: Switch the record to "DNS only" (grey cloud), then press Enter.
```

**Why.** With the Cloudflare proxy, Let's Encrypt and your applications reach Cloudflare instead of your server: the certificate and the pooler do not work.

**What to do.** Switch the record to "DNS only" (grey cloud).

### The record is not a public address

```text
Detail: …, which is not a public address
Action: Point the A record to this server's public address, then press Enter.
```

**Why.** The A record points to an address that is not public.

**What to do.** Point it to this server's public address.

### The DNS resolution is not responding

```text
Detail: the DNS resolution of … is not responding (…)
Action: Check the server's connection and the DNS zone, then press Enter.
```

**Why.** The server could not resolve the domain.

**What to do.** Check the server's connection and the DNS zone.

## Address

When you install without a domain, this check replaces "DNS" and "Port 80". Nothing is resolved. "Port 80" shows `no domain: not needed`: Basalith makes the certificate itself and does not call Let's Encrypt. See [Without a domain](/docs/guides/without-a-domain/).

### The address is this server's public address

```text
Detail: 203.0.113.5 is this server's public address
```

**Why.** The address is on a network interface of this server. This is a pass.

**What to do.** Nothing.

### The address is not on any network interface

```text
Detail: 203.0.113.5 is not on any network interface: normal behind NAT. Nothing here proves it reaches this server: test a connection after the installation
```

The end of the installation repeats it:

```text
Nothing proves that <address> reaches this server (it is on no network interface, normal behind NAT): test a connection from your computer.
```

**Why.** This is not a failure. Behind NAT (AWS, GCP, floating IPs), the public address is not on the server's interfaces.

**What to do.** After the installation, connect from your computer to confirm that the address reaches this server.

### The address is private

```text
Detail: 192.168.1.20 is a private address: only machines on the same local network or VPN can reach this server
```

The end of the installation repeats it:

```text
Only machines on the same local network or VPN can connect: <address> is a private address.
```

**Why.** This is not a failure. A server at home, on an office network or behind a VPN (Tailscale, WireGuard) works this way, but applications on the Internet cannot reach it.

**What to do.** Nothing if your applications are on the same network. Otherwise, give the public address. See [Private network](/docs/guides/private-network/).

### The address cannot be reached from another machine (check)

```text
Detail: 127.0.0.1 cannot be reached from another machine (loopback, link-local or multicast address)
Action: Give this server's IP address, then press Enter.
```

**Why.** This one blocks: a loopback, link-local or multicast address only exists on this machine.

**What to do.** Give the address your applications will connect to. See [An address no other machine can reach](/docs/troubleshooting/installation-steps/#an-address-no-other-machine-can-reach).

## Port 80

This test runs only if the `certificate` module is on and you give a domain. Without the module, see [Provided certificate](#provided-certificate).

It is the test that counts the most: Let's Encrypt (its test environment) really reaches the server on port 80, from the Internet. A test run from the server itself would not see your hosting provider's firewall.

### Port 80 is unreachable from the Internet

```text
Detail: port 80 of this server is unreachable from the Internet
Action: Open 80/tcp in your hosting provider's firewall, then press Enter.
```

**Why.** Your hosting provider's firewall blocks port 80.

**What to do.** Open port 80 **in your hosting provider's firewall** (its web console, not on the server). Leave it open: renewal uses it too.

### Skipped: certificate valid until

```text
skipped: certificate valid until …
```

**Why.** Not an error. The Let's Encrypt certificate in place covers the domain for more than 30 days and the `certificate` module is already on, so a new installation does not run the test again (it costs a request to Let's Encrypt).

**What to do.** Nothing. Renewal still needs port 80.

### The domain name does not point to this server

```text
Detail: the domain name does not point to this server (domain not found or wrong IP address)
Action: Check at your registrar that the domain name has an A record pointing to this server's IP, wait for propagation, then press Enter.
```

**Why.** Let's Encrypt could not find the domain, or it leads to another address.

**What to do.** Check the A record at your registrar and wait for it to propagate.

### A CAA record forbids Let's Encrypt

```text
Detail: a CAA record forbids Let's Encrypt
Action: Allow letsencrypt.org in your domain's CAA record (or delete it), then press Enter.
```

**Why.** Your domain's CAA record allows other certificate authorities only.

**What to do.** Add `letsencrypt.org` to the CAA record, or delete the record.

### Let's Encrypt limits requests

```text
Detail: Let's Encrypt limits requests: try again in an hour
Action: Wait about an hour, then press Enter.
```

**Why.** Too many requests were made recently.

**What to do.** Wait about an hour.

### This server cannot reach Let's Encrypt

```text
Detail: this server cannot reach …
Action: Check this server's outgoing access: curl -sI …
```

**Why.** The server does not get out to Let's Encrypt: outgoing HTTPS is blocked, the server's DNS is down, or the authority is unavailable.

**What to do.** Run the `curl` command from the action to test outgoing access.

### The certificate request took too long

```text
Detail: The certificate request took too long
Action: Wait a moment, then run the command again; if it keeps happening, run sudo basalith doctor.
```

**Why.** Let's Encrypt did not answer in time.

**What to do.** Wait, then try again. If it keeps happening, run `sudo basalith doctor`.

### Let's Encrypt refused the request

```text
Detail: Let's Encrypt refused the request
Action: Run sudo basalith doctor and look at /var/log/basalith/install.log.
```

**Why.** Let's Encrypt refused for a reason other than those above.

**What to do.** Run `sudo basalith doctor` and read `/var/log/basalith/install.log`.

### A check command is not responding

```text
Detail: … is not responding (…
Action: Check that the server is not overloaded, then press Enter.
```

The message starts with the name of the command, for example `docker`.

**Why.** A check command (Docker, `ss`, and so on) did not answer within 10 seconds.

**What to do.** Check that the server is not overloaded, then press Enter.

## Provided certificate

When the `certificate` module is off, the installer checks the certificate and the key you give (`--cert`, `--key`) before any change. `sudo basalith cert reload` and `sudo basalith module disable certificate` run the same checks, in this order:

1. the files are readable;
2. the certificate is valid today;
3. it covers the domain;
4. the key matches it.

Only the first point that fails is shown. Nothing is changed, and your files are never modified. See [Alongside other services](/docs/guides/alongside-other-services/).

### Give an absolute path

```text
Give an absolute path, for example /etc/letsencrypt/live/db.example.com/privkey.pem.
```

**Why.** In the interface, the path of the key or of the certificate does not start with `/`.

**What to do.** Give the full path.

### No certificate is given

```text
Detail: The certificate module is disabled, but no certificate is given.
Action: Give the full certificate and its key (--cert and --key), then run again.
```

**Why.** Without the `certificate` module, Basalith serves your certificate, so it needs one.

**What to do.** Add `--cert` and `--key`.

### The provided certificate or key is unreadable

```text
Detail: The provided certificate (…) is unreadable: …
Detail: The provided key (…) is unreadable: …
Action: Check the path and the permissions (sudo ls -l …), then try again.
```

**Why.** The reason ends the message: `file not found`, `access denied`, `it is a folder`, `no PEM certificate` or `malformed PEM certificate`; for the key, the same reasons or `no PEM private key`.

**What to do.** Check the path and the permissions. Symbolic links are followed (certbot's `live` folders are made of them).

Give the full chain (`fullchain.pem`) if you can. Basalith checks only the first certificate (the server's), not the chain, and a certificate without its intermediates can be refused by some clients.

### The provided certificate has expired or is not valid yet

```text
Detail: The provided certificate expired on …
Detail: The provided certificate will only be valid from …
Action: Renew it (for example sudo certbot renew), then try again.
```

**Why.** The certificate is not valid today.

**What to do.** Renew it, then try again.

### The provided certificate does not cover the domain

```text
Detail: The provided certificate does not cover …
Action: Request a certificate for … (for example sudo certbot certonly --nginx -d …), then try again.
```

**Why.** The message lists the names the certificate covers (`it covers: …`). The domain given to `--domain` must be one of them.

**What to do.** Request a certificate for the domain, or give the domain the certificate covers.

### The key does not match the certificate

```text
Detail: The key … does not match the certificate …
Action: Provide the key of this certificate (privkey.pem in the same folder), then try again.
```

**Why.** The key belongs to another certificate.

**What to do.** Give the key of this certificate, usually `privkey.pem` in the same folder.

## Pooler port

This line appears once the other checks pass. The installer listens on the pooler port (6432 by default) for 2 minutes and waits for a connection from your computer: it proves that your hosting provider's firewall lets it through. It never blocks the installation.

### The cache port, when the cache module is on

```text
Detail: from your computer, run: nc -vz … 6432; for the cache: nc -vz … 6380
Action: Open 6432/tcp and 6380/tcp in your hosting provider's firewall (non blocking check).
```

**Why.** With the `cache` module, your applications also connect to the cache port. The installer only listens on the pooler port: the cache port is not tested for you.

**What to do.** Open both ports at your hosting provider. Once the installation is finished, run the second `nc` command from your computer: it must say that the connection succeeded.

### Waiting for a connection

```text
Detail: from your computer, run: nc -vz … 6432
Waiting for a connection: …, 2 min at most
```

**Why.** The installer wants to see a connection from outside.

**What to do.** Run the `nc` command **on your computer**, not on the server. The line turns to a check mark (`connection received from …`) and the installation starts. A connection from the server itself does not count. With a public address or a domain, only a connection from the Internet counts; with a private address, one from the local network or VPN does.

### No connection received in 2 min

```text
Detail: no connection received in 2 min: check 6432/tcp at your hosting provider (non-blocking)
```

**Why.** No connection reached the port: your hosting provider's firewall probably blocks it.

**What to do.** Open the port at your hosting provider, then press Enter to listen again. Press `p` to skip the check and install anyway.

### Port 6432 is already in use

```text
Detail: port 6432 is already in use (Basalith's pooler on a reinstall): if nc -vz … 6432 succeeds from your computer, press Enter
```

**Why.** Basalith is already installed, or a previous installation stopped after the pooler step. PgBouncer holds the port, so the installer cannot listen on it, and your `nc` reaches PgBouncer.

**What to do.** Run `nc` from your computer. If it succeeds, the port is open: press Enter to continue.
