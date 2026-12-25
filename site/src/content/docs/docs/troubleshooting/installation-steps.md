---
title: Installation steps
description: The messages you can see once the installation starts, step by step, and how to fix each one.
sidebar:
  order: 3
---

These messages appear once the checks have passed and the installation starts. After a fix, run `sudo basalith install` again: the steps already done are not redone. Each message shows its action and the path of the log, `/var/log/basalith/install.log`. How to read these messages: [Troubleshooting](/docs/troubleshooting/).

## When the installation starts

### The server still has French names

```text
This server still uses the French names of an older Basalith. Install the step-3 release first (see CHANGELOG.md), then this one. Found: …
```

**Why.** `sudo basalith install` and `upgrade apply` (which `sudo basalith upgrade` runs) refuse a server that still carries French names left by an older Basalith, and exit with code 1. Nothing is changed. The message ends with the names found, separated by commas. French module names are no longer accepted either.

**What to do.** It depends on the kind of name:

- **An old file** under `/etc/basalith` or `/var/lib/basalith`, **an old systemd unit name**, or **an old key in `/etc/basalith/basalith.conf`**: no published version of Basalith uses these names: only a server installed from a development build, before the first release, can carry them. That build's own `upgrade` converts them; if it is no longer available, [open an issue](https://github.com/Koumalabs/basalith/issues) with the names the message lists.
- **An old key in `/var/lib/basalith/basalith.conf.kept`**, the copy left by `sudo basalith uninstall --keep-data`. It is reported only when `/etc/basalith/basalith.conf` is missing and Postgres data exist, the case where `install` takes this copy back. Either install the step-3 release first, which takes the copy back and converts its keys, or rename the keys in the copy by hand with the table below, then run the command again. **Do not delete this copy**: it holds the Postgres passwords of the kept data.

| Old key | New key |
| --- | --- |
| `BASALITH_MAJ_HEURE` | `BASALITH_UPDATES_TIME` |
| `BASALITH_MAJ_RESEAU` | `BASALITH_UPDATES_NETWORK` |
| `BASALITH_POOL_TAILLE` | `BASALITH_POOL_SIZE` |
| `BASALITH_PG_MAX_CONNEXIONS` | `BASALITH_PG_MAX_CONNECTIONS` |
| `BASALITH_MODULE_CERTIFICAT` | `BASALITH_MODULE_CERTIFICATE` |
| `BASALITH_MODULE_PARE_FEU` | `BASALITH_MODULE_FIREWALL` |
| `BASALITH_MODULE_SAUVEGARDES` | `BASALITH_MODULE_BACKUPS` |
| `BASALITH_MODULE_ALERTES` | `BASALITH_MODULE_ALERTS` |
| `BASALITH_MODULE_MISES_A_JOUR` | `BASALITH_MODULE_UPDATES` |
| `BASALITH_ALERTES_API_URL` | `BASALITH_ALERTS_API_URL` |
| `BASALITH_INVENTAIRE_PATH` | `BASALITH_INVENTORY_PATH` |

The old console request folders under `/run/basalith` do not block: they vanish at reboot. The `CHANGELOG.md` file of the [repository](https://github.com/Koumalabs/basalith) describes the release.

### No IP address found

```text
No IP address found on this server: give it with --ip <address>, or give a domain with --domain
```

At step 1, the same problem shows as:

```text
Message: No IP address found on this server.
Action: Give it with --ip <address>, or give a domain with --domain.
```

**Why.** Without `--ip`, the installer takes the server's public address, otherwise its private address on the interface of the default route (container interfaces such as `docker0` are skipped). It found neither.

**What to do.** Give the address of the server, or a domain with `--domain`:

```sh
sudo basalith install --ip 203.0.113.5 --email you@example.com
```

Behind NAT (AWS, GCP, floating IP), the server only sees its private address: the installer proposes it and says it is private. Give the public address with `--ip` instead, otherwise applications on the Internet cannot connect.

### An invalid IP address

```text
invalid IP address: "<text>" (for example 203.0.113.5)
```

**Why.** What follows `--ip` is not an IP address.

**What to do.** Give the address in the usual form, for example `--ip 203.0.113.5` or `--ip 2001:db8::5`, without brackets.

### An address no other machine can reach

```text
127.0.0.1 cannot be reached from another machine (loopback, link-local or multicast address). Give this server's IP address
```

**Why.** Loopback (`127.0.0.1`, `::1`), link-local (`169.254.x.x`, `fe80::`), unspecified (`0.0.0.0`) and multicast addresses only exist on this machine.

**What to do.** Give with `--ip` the address your applications will connect to: the public one, or a private one (`10.x`, `172.16-31.x`, `192.168.x`, `100.64-127.x`, `fd00::/8`) when the applications are on the same local network or VPN.

### The email is missing

```text
The email is missing: sudo basalith install --email you@example.com
```

**Why.** Without the interface, the email address (for Let's Encrypt and the administrator account) is required, with or without a domain.

**What to do.** Add `--email`.

### Both a domain and an IP address

```text
Give --domain or --ip, not both
```

**Why.** With a domain, applications connect through the domain.

**What to do.** Give only one of the two.

### An earlier installation with other choices

With a domain:

```text
Message: The installation started is for …
Action: Run sudo basalith install --domain …
```

Without a domain, the installation started is for an IP address:

```text
Message: The installation started is for …
Action: Run sudo basalith install --ip <address> again. To change the address, edit BASALITH_PUBLIC_HOST in /etc/basalith/basalith.conf, then run sudo basalith install.
```

**Why.** An interrupted installation is resumed with the same domain or address.

**What to do.** Run it again with the domain or address shown, or [start everything over](/docs/troubleshooting/after-installation/#start-over-from-the-beginning). To move a server without a domain to another address, see the next entry.

### Changing the IP address of a server without a domain

**What you see.** `--ip` with another address is refused (see the entry above).

**Why.** The address is stored in `/etc/basalith/basalith.conf`; the command line does not override it.

**What to do.** To move the server to a new address, for example `203.0.113.20`:

1. Edit `/etc/basalith/basalith.conf` and set `BASALITH_PUBLIC_HOST="203.0.113.20"`.
2. Run `sudo basalith install` with no option. It reads the address from the file, redoes the steps already done and makes a new self-signed certificate for the new address.

The certificate changes, and so does its fingerprint: applications that verify the server with `basalith-server.pem` must download it again from the Connect page. The app URLs name the address: copy them again from the console.

A different pooler port is not refused. The installer's preview warns:

```text
The pooler port changes from … to …: the app URLs change (DATABASE_URL and DIRECT_URL). Copy them again from the console once the installation is finished.
```

### The installation state is unreadable

```text
Action: Delete … to start over from the beginning (the steps are redone without duplicating anything), then run sudo basalith install again.
```

**Why.** The file that records the steps already done cannot be read.

**What to do.** Delete the file the action names, `/var/lib/basalith/install-state.json`, then run `sudo basalith install` again.

### Tailscale requested but missing

```text
Message: Tailscale is not running on this server.
Action: Run sudo tailscale up, or run again without --tailscale.
```

**Why.** You asked for `--tailscale`, but Tailscale is not running.

**What to do.** Run `sudo tailscale up`, or run the installation again without `--tailscale`.

### The configuration has disappeared

```text
Message: basalith.conf has disappeared while Postgres is already installed: its passwords are lost.
Message: … while Postgres is already installed: this password is lost.
Action: Put … back from a backup of /etc/basalith (or from …, left by sudo basalith uninstall --keep-data), then run sudo basalith install again; without a backup, you have to start over from a blank server (sudo basalith uninstall --delete-data resets the machine).
```

**Why.** Postgres kept the passwords that Basalith had generated, and Basalith cannot guess them.

**What to do.** Put the file back from a backup, as the action says. Without a backup, start over from a blank server. **Never delete `/etc/basalith/basalith.conf`.**

### The cache password has disappeared

```text
Message: basalith.conf no longer contains BASALITH_VALKEY_ADMIN_PASSWORD while the cache is installed: Valkey would refuse a new one.
Action: Put BASALITH_VALKEY_ADMIN_PASSWORD back in /etc/basalith/basalith.conf from a backup of /etc/basalith, then run sudo basalith install again. Without a backup, delete /var/lib/basalith/valkey-acl/users.acl (every cache user is lost; Valkey starts over empty), then run sudo basalith install again.
```

**Why.** The cache users file of Valkey (`/var/lib/basalith/valkey-acl/users.acl`) holds the admin password that Basalith generated. Basalith cannot guess it, and Valkey would refuse a new one. Nothing was changed.

**What to do.** Put the line back from a backup. Without a backup, delete the users file as the action says: the installation writes a new one and restarts Valkey on it, and each cache access must then be created again, with new passwords.

### The kept configuration is not trustworthy

```text
Message: /var/lib/basalith/basalith.conf.kept is not trustworthy: …
Action: Check it (it must belong to root, in 0600, without a link), or put … back from a backup, then run sudo basalith install again.
```

**Why.** The copy left by `uninstall --keep-data` does not have the expected owner, mode or type.

**What to do.** Check it as the action says, or put the configuration back from a backup.

### basalith.conf cannot be read or written

```text
Action: Check … (format KEY="value") and the disk space, then run sudo basalith install again.
```

**Why.** `/etc/basalith/basalith.conf` could not be read or written: the file is malformed, or the disk is full. The cause comes before the action.

**What to do.** Check the file's format (`KEY="value"`) and the disk space.

### No space left

```text
Message: Cannot create …
Action: Check the disk space (df -h), then run sudo basalith install again.
```

**Why.** The disk is full.

**What to do.** Free space (`df -h` shows it), then run the installation again.

## Step 1: Docker

### System without automatic installation

```text
Message: Docker is not installed automatically on …
Message: … or later is not available for …
Action: Install Docker by hand (https://docs.docker.com/engine/install/), then run sudo basalith install again.
```

**Why.** Basalith cannot install Docker on this system, or no recent enough Docker is available for it.

**What to do.** Install Docker by hand, following Docker's documentation.

### Docker too old

```text
Message: Docker … is installed; Basalith needs version 24 or later.
Action: Install Docker 24 or later from Docker's repository (https://docs.docker.com/engine/install/), then run sudo basalith install again.
```

**Why.** The Docker on the server is older than the version Basalith needs. Basalith never removes a Docker that is already there.

**What to do.** Install a recent Docker by following Docker's documentation, then run the installation again.

### Docker from your distribution is not running

```text
Message: Docker from your distribution is installed but not running.
Action: Start it (sudo systemctl start docker) or fix it, then run sudo basalith install again.
```

**Why.** The `docker` command is there and the `docker.io`, `containerd` or `runc` package of your distribution is installed, but the service does not answer. Basalith does not install Docker's own packages next to it and does not remove yours.

**What to do.** Start Docker or fix it, then run the installation again.

### containerd or runc from your distribution, without Docker

```text
Message: The packages containerd and runc from your distribution are installed, without Docker: Basalith does not install Docker over them, Docker's packages would replace them.
Action: Install Docker 24 or later yourself, then run sudo basalith install again.
```

The message names the packages it found (`containerd`, `runc`, or both).

**Why.** There is no `docker` command, but the distribution's `containerd` or `runc` is installed, often for another container tool. Docker's packages (`containerd.io`) would replace it, so Basalith installs nothing and removes nothing.

**What to do.** Install Docker 24 or later in a way that suits the tools that use these packages, then run the installation again.

### Docker installed but silent

```text
Message: Docker is installed but does not answer.
Action: Run "sudo systemctl status docker" and "sudo journalctl -u docker -n 50", then run sudo basalith install again.
```

**Why.** The Docker service is not running or not responding.

**What to do.** Read its status and its log with the commands in the action.

### Package manager busy

```text
Message: The package manager is busy: automatic updates are running.
Action: Wait a few minutes (sudo systemctl status unattended-upgrades), then run sudo basalith install again.
```

The same message exists for the other packages, with the action `Wait a few minutes, then run sudo basalith install again.`

**Why.** On a new server, `unattended-upgrades` often runs right after boot.

**What to do.** Wait for it to finish, then run the installation again.

### The Docker installation fails

```text
Message: The Docker installation failed.
Action: Look at the log (/var/log/basalith/install.log) and run "sudo apt-get update" to see the error, then run sudo basalith install again.
```

```text
Message: Could not fetch the Docker repository key.
Action: Check that download.docker.com answers (curl -I https://download.docker.com/linux/…
```

**Why.** The packages or the Docker repository key could not be fetched.

**What to do.** Follow the action: read the log, run `sudo apt-get update`, or test access to `download.docker.com`.

### apt fails after Docker's source was added

```text
Message: apt-get update failed with the Docker source Basalith added: Basalith removed it, apt is as before.
Action: Look at the log (/var/log/basalith/install.log) to see the error, then run sudo basalith install again.
```

**Why.** Basalith wrote Docker's apt source and `apt-get update` then failed because of it. Basalith removed the source and the key it had written, so apt works as before. If an `apt-get update` already failed before, because of another repository, Basalith goes on and says so in the log.

**What to do.** Read the log, fix the error, then run the installation again. If Basalith could not remove a file it wrote, the message names it: remove it by hand.

### apt fails with a Docker source that was already there

```text
Message: apt-get update fails, with the Docker source already in <file>.
Action: Run sudo apt-get update to see the error and fix it, then run sudo basalith install again.
```

**Why.** The server already has a Docker source (`download.docker.com`, for example in `/etc/apt/sources.list.d/docker.list`). Basalith uses it, writes no second one, and does not change it.

**What to do.** Run `sudo apt-get update`, fix the error, then run the installation again.

### The Docker repository key does not match

```text
Message: The Docker repository key does not match the published fingerprint
Action: Check the fingerprint at https://docs.docker.com/engine/install/; if Docker changed its key, update Basalith.
```

**Why.** The installer compares the Docker repository key to a known fingerprint. A mismatch can be an attack on the network, or a change of key by Docker.

**What to do.** Check the fingerprint on Docker's site. **Do not work around the message.** If Docker changed its key, update Basalith.

### System accounts and folders

```text
Message: Could not create the system account …
Action: Run "sudo useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin …
```

> Message: Could not prepare …\
> Action: Check the disk space (df -h) and that the basalith accounts exist (id basalith), then run sudo basalith install again.

**Why.** Basalith could not create its system accounts or its folders.

**What to do.** Run the `useradd` command from the action to see the error, or check the disk space and the accounts (`id basalith`).

## Step 2: Firewall

This step runs only if the `firewall` module is on; otherwise Basalith touches no rule. The firewall (nftables, or UFW with rules commented `basalith`) is loaded with an automatic rollback: if SSH no longer answers after activation, the rules are removed. See [The firewall: UFW, and the extra ports to open](/docs/guides/alongside-other-services/#the-firewall-ufw-and-the-extra-ports-to-open).

### UFW is active

```text
UFW is active: your other ports stay managed by your UFW rules.
```

**Why.** An information line, not an error. With UFW, Basalith adds only its own openings and closes nothing else: no question about listening ports, and nothing is added on its own.

**What to do.** Nothing.

### These ports stay open

```text
These ports stay open: 443/tcp (nginx), 5000/tcp (app), 51820/udp
Type the ports to close (for example 8080/tcp 51820/udp), or press Enter to keep them all:
```

**Why.** An information line and a question, not an error. When Basalith's firewall starts filtering for the first time, every port already listening on a non-loopback address (TCP and UDP) stays open, so your services keep working. In the interface it is a checklist; with `--yes` all are kept. An update never adds a port.

**What to do.** Press Enter to keep them all, or type the ports to close. You can change it later with `sudo basalith firewall close <port>/<tcp|udp>`.

### Cannot list the ports to keep open

```text
Cannot list the ports to keep open: …
Action: Check that ss (iproute2) and nft work (sudo ss -ltnup, sudo nft list tables), then run again.
```

**Why.** Basalith could not read the listening ports or the firewall state. Nothing was changed.

**What to do.** Run the two commands from the action to see the error, then run the installation again.

### A port is reserved

```text
node is listening on 7400: this port will be closed (port reserved for the Basalith console).
```

**Why.** An information line. A program listens on the Postgres port or the console port, which Basalith never opens to the Internet. The firewall closes it.

**What to do.** Move that program to another port if it must be reachable.

### Port published by a Docker container

```text
docker-proxy is listening on …: port published by a Docker container, which the Basalith firewall does not close: nothing to add.
```

**Why.** An information line. With nftables, a port published by one of your Docker containers is not offered: its traffic does not go through Basalith's table.

**What to do.** Nothing.

### No limit per IP address on the cache port with UFW

```text
cache port 6380: no limit of new connections per IP address with UFW (only with the Basalith nftables rules)
```

**Why.** An information line, at the end of the firewall detail, when the `cache` module is on and UFW is active. In nftables mode, Basalith drops the new connections to the cache port past 30 per second (bursts of 60) from one address. With UFW, it only adds `ufw allow 6380/tcp comment basalith`.

**What to do.** Nothing is required. To get the limit, use the Basalith nftables rules instead of UFW (disable UFW, then run `sudo basalith install` again).

### The cache port is refused by the firewall

```text
Message: The cache port 70000 is invalid: it must be between 1 and 65535.
Message: The cache port cannot be 5432: it is the Postgres one, which Basalith never opens.
Message: The cache port cannot be 7400: it is the console one, which Basalith never opens.
Message: The cache port cannot be 443: Basalith never opens it.
Message: The cache port (6432) is also the pooler port.
Message: The cache port (22) is also an SSH port.
Action: Choose another BASALITH_CACHE_PORT in /etc/basalith/basalith.conf, then run sudo basalith install again.
```

**Why.** `BASALITH_CACHE_PORT` names a port that another component, or SSH, already uses. Nothing was applied.

**What to do.** Write a free port in `BASALITH_CACHE_PORT` (6380 by default), then run the installation again.

### Refused by your UFW rule

```text
…: refused by your UFW rule (DENY or REJECT), placed before Basalith's: this port stays closed
```

The line starts with the port.

**Why.** One of your UFW `DENY` or `REJECT` rules comes before Basalith's. UFW applies the first rule that matches, so the port stays closed.

**What to do.** If this port must be open, remove your rule: `sudo ufw status numbered`, then `sudo ufw delete <number>`.

### The firewall files cannot be written

```text
Message: Could not write …
Action: Check the disk space (df -h /etc) and look at /var/log/basalith/install.log.
```

```text
Message: Cannot install …: …
Action: Check the disk space (df -h /usr/local), then run sudo basalith install again.
```

**Why.** Usually a full disk.

**What to do.** Check the disk space with the command in the action.

### nftables is not installed

```text
Message: nftables is not installed and its installation failed.
Action: Run "sudo apt-get update && sudo apt-get install nftables", then run sudo basalith install again.
```

```text
Message: nftables is not installed: the package manager is busy (automatic updates).
Action: Wait a few minutes, then run sudo basalith install again.
```

**Why.** The `nftables` package could not be installed, or the package manager is busy with automatic updates.

**What to do.** Install it by hand, or wait a few minutes.

### nftables refused the firewall rules

```text
Message: nftables refused the firewall rules: nothing was applied.
Action: Look at the log for the nft message (/var/log/basalith/install.log), then run sudo basalith install again.
```

**Why.** `nft` rejected the rules; nothing was applied.

**What to do.** Read the `nft` message in the log.

### SSH no longer answered after the firewall was enabled

```text
Message: After the firewall was enabled, SSH no longer answered on port …
Action: Check the SSH port (sudo ss -tlnp | grep sshd), then run sudo basalith install again.
```

**Why.** The installer removed the firewall itself: your SSH session is not lost. The SSH port it detected is probably not the one `sshd` uses.

**What to do.** Check that `sshd` really listens on the port the installer detected.

### The firewall rollback could not be scheduled or canceled

```text
Message: The automatic firewall rollback could not be scheduled: the Basalith rules were removed and the server is not filtered until sudo basalith install has succeeded.
Action: Check that systemd works (systemctl status), then run sudo basalith install again.
```

```text
Message: The firewall rollback could not be canceled: the rules were removed as a precaution.
Action: Run sudo basalith install again.
```

```text
Message: The firewall rollback could not be canceled, and removing the rules failed: they will be removed automatically in 2 minutes.
Action: Run sudo basalith install again once the removal has gone through (sudo nft list tables).
```

**Why.** The safety net around the firewall did not work as planned, so Basalith removed its rules, or will in 2 minutes.

**What to do.** Follow the action, then run the installation again.

### The firewall will not be reloaded at reboot

```text
Message: The firewall is active, but will not be reloaded at reboot: writing …
Action: Check the disk space (df -h /etc) and look at /var/log/basalith/install.log.
```

**Why.** The rules are active, but the file that restores them at boot could not be written.

**What to do.** Check the disk space and the log, then run the installation again.

## Step 3: TLS certificate

With the `certificate` module, Basalith requests the certificate from Let's Encrypt itself (HTTP-01 challenge on port 80). Without it, the step uses the provided certificate (see [Provided certificate](/docs/troubleshooting/before-installation/#provided-certificate)). Without a domain, Basalith makes a self-signed certificate (see [below](#self-signed-certificate-no-domain)).

### The certificate was not obtained

```text
Message: The certificate was not obtained: …
```

**Why.** The message continues with one of the causes of the [Port 80](/docs/troubleshooting/before-installation/#port-80) checks, with the same action.

**What to do.** Follow the action. Let's Encrypt limits the number of requests: if you have tried several times, wait an hour before you run it again.

### The certificate could not be written

```text
Message: The certificate could not be written to …
Action: Check the disk space (df -h /etc), then run sudo basalith install again.
```

**Why.** Usually a full disk.

**What to do.** Check the disk space.

### Let's Encrypt certificate already obtained, reused

```text
Let's Encrypt certificate already obtained, reused
```

**Why.** Not an error. An installation run again after a failure further on takes the certificate already obtained instead of requesting a new one.

**What to do.** Nothing.

### Self-signed certificate (no domain)

With an IP address and no domain, Basalith makes the certificate itself instead of asking Let's Encrypt: ECDSA P-256, valid for 10 years, naming only the IP address. Running the installation again, or an update, keeps the same certificate as long as it covers the address and has more than 30 days left, so its fingerprint does not change. The renewal timer stays installed (it is useful once a domain is added), but it never calls Let's Encrypt for this certificate.

What you see when it works:

- the step detail `self-signed for <address> (valid until <date>)`;
- the step detail `PgBouncer is reloading the new certificate`: PgBouncer takes the new certificate without cutting connections;
- `sudo basalith cert renew` prints `Self-signed certificate: nothing to renew.` This is not an error;
- `sudo basalith status` and the end of the installation show `Certificate: self-signed, fingerprint <SHA-256>`. Applications that pin the certificate compare this fingerprint;
- the console shows the same fingerprint, labeled `Fingerprint (SHA-256)`, with a copy button: under "Download the server certificate" on the Connect page, and in the "Current address" card of Server > Domain;
- on the Connect page, the Variables view asks for the tool (Prisma 7, Prisma 6, Drizzle, Other) and gives both URLs with the `sslmode` that tool needs (see [Connecting to a server without a domain](#connecting-to-a-server-without-a-domain));
- the "Download the server certificate" button uses `/api/v1/server/certificate.pem`, which answers `No self-signed certificate on this server.` (404) on a server with a domain, or when the file cannot be read. With a domain, Let's Encrypt signs the certificate and applications need no file.

In the installation interface, these hints sit under the fields:

- Domain: `Optional. With a domain, applications can verify this server. Without one, connections are encrypted with a certificate made by this server, and you can add a domain later from the console.`
- IP address: `Detected on this server. Behind NAT (AWS, GCP, floating IP), type the public IP address instead. On a local network or VPN, a private address works: only that network reaches the server.`

On the summary screen, without a domain: `1. No DNS record needed: applications connect to <address>`, then `Behind a NAT, check that this address reaches this server.` With a domain: `At Cloudflare: gray cloud (DNS only), otherwise the pooler will not work.`

### The server address is not an IP address

```text
Message: The server address <address> is not an IP address.
Action: Run sudo basalith install again with --ip <address> or --domain <domain>.
```

**Why.** Without a domain, the stored server address must be an IP address.

**What to do.** Run the installation again with `--ip` or `--domain`.

### The self-signed certificate could not be made

```text
Message: The self-signed certificate could not be made: …
Action: Run sudo basalith install again. If it fails again, see /var/log/basalith/.
```

**Why.** Generating or writing the certificate failed; the end of the message gives the reason.

**What to do.** Run the installation again. If it fails again, read the logs in `/var/log/basalith/`.

### The self-signed certificate is in place, but PgBouncer did not reload it

```text
Message: The self-signed certificate is in place, but PgBouncer did not reload it: …
Action: Check that PgBouncer is running (sudo docker logs basalith-pgbouncer), then run the command again: the certificate will be reloaded.
```

**Why.** PgBouncer is probably not running.

**What to do.** Check its log, then run the command again.

### The certificate is in place, but the cache did not reload it

```text
Message: The self-signed certificate is in place, but the cache (Valkey) did not reload it: …
Message: The Let's Encrypt certificate is in place, but the cache (Valkey) did not reload it: …
Action: Check that Valkey is running (sudo docker logs basalith-valkey), then run the command again: the certificate will be reloaded.
Message: The provided certificate is copied, but the cache (Valkey) did not reload it: …
Action: Check that Valkey is running (sudo docker logs basalith-valkey), then run sudo basalith install again.
```

**Why.** With the `cache` module on, Valkey serves the same certificate as PgBouncer and must reload it too. Valkey runs, but did not answer the reload on its socket. Until it does, new cache connections get the old certificate; open connections are not cut.

**What to do.** Read the container's log, then run the command again: Basalith redoes both reloads.

### Connecting to a server without a domain

The certificate is self-signed, so a client that verifies the server by default refuses it. This is expected: use the query string the console's Connect page gives for your tool (the table is in [Without a domain](/docs/guides/without-a-domain/)). What each client shows, and what to do:

| Client and setting | What you see | What to do |
|---|---|---|
| node-postgres (`pg`) and tools built on it (Prisma 7 with the pg adapter, Drizzle, drizzle-kit), with `sslmode=require` alone | `Error: self-signed certificate`, with `code: 'DEPTH_ZERO_SELF_SIGNED_CERT'`. Node 24 adds `; if the root CA is installed locally, try running Node.js with --use-system-ca`. Prisma 7 wraps it: `PrismaClientKnownRequestError: Error opening a TLS connection: self-signed certificate` | pg treats `require` as `verify-full`. Use `sslmode=no-verify`. |
| psql or pg_dump with `sslmode=verify-full` and no certificate file | `root certificate file "~/.postgresql/root.crt" does not exist` | Download `basalith-server.pem` from the console and pass it (`sslrootcert=/path/to/basalith-server.pem`), or use `sslmode=require`. |
| psql or pg_dump with `sslmode=no-verify`, `uselibpqcompat` or `sslaccept` | `invalid sslmode value: "no-verify"` or `invalid URI query parameter` | libpq only knows the standard values: use `sslmode=require`. |
| postgres.js with `uselibpqcompat` or `sslaccept` | `PostgresError: unsupported startup parameter: uselibpqcompat` | Remove the parameter and use `sslmode=require`. |
| postgres.js with no query string | `PostgresError: SSL required` | Use `sslmode=require`. |
| Any client with `sslmode=disable` | `FATAL: SSL required` | The server never accepts plain text: use the URL from the console. |

Prisma 6 (client and migration engine) and the migration engine of Prisma 7 connect even with `sslmode=verify-full` and no certificate: their Rust engines do not verify the certificate, whatever `sslmode` says. As with `require`, this protects against eavesdropping, not against impersonation.

## Step 4: Postgres

### The Postgres container did not start

```text
Message: The container did not start.
Action: Run "sudo docker logs …", then look at "sudo ls …" to see the cause.
```

**Why.** When the container runs long enough to write logs, the action adds the last Postgres errors after `Last Postgres errors: `.

**What to do.** Read the container's log and the folder the action names.

### The Postgres container did not start: the disk is full

```text
Message: The container did not start: the disk is full
Action: Free at least 5 GB, for example: sudo journalctl --vacuum-size=200M for the whole system journal.
```

**Why.** Postgres needs free space to start.

**What to do.** Free at least 5 GB, for example by shrinking the system journal.

## Step 5: Pooler

### The pooler container did not start

```text
Message: The container did not start.
Action: Run "sudo docker logs …" to see the cause.
```

**Why.** PgBouncer stopped at startup.

**What to do.** Read its log with the command in the action.

### The disk is full

```text
Message: The container did not start: the disk is full.
Message: PgBouncer could not be configured: the disk is full.
Action: Free some space, for example: sudo journalctl --vacuum-size=200M for the whole system journal.
```

**Why.** No space left on the disk.

**What to do.** Free some space.

### The pooler port is already used

```text
Message: Port … is already used by another program.
Action: Run "sudo ss -ltnp | grep :…" to find it. To keep it, choose another port for the pooler (BASALITH_POOLER_PORT in /etc/basalith/basalith.conf), then run sudo basalith install again.
```

**Why.** Another program took the pooler port.

**What to do.** Find it with `sudo ss -ltnp`, then choose another pooler port (`BASALITH_POOLER_PORT`, or `--pooler-port`). Basalith never asks you to stop the program.

### PgBouncer could not read the TLS certificate or its key

```text
Message: PgBouncer could not read the TLS certificate or its key.
Action: Check that … and … exist and are readable by the … group.
```

**Why.** The certificate files are missing or have the wrong permissions.

**What to do.** Check the files and group the action names.

### PgBouncer does not have read permission on its configuration

```text
Message: PgBouncer does not have read permission on its configuration.
Action: Check the permissions of …
```

**Why.** The configuration file has the wrong permissions.

**What to do.** Check the permissions of the file the action names.

### PgBouncer answers but does not serve TLS

```text
Message: PgBouncer answers but does not serve TLS.
Action: Check … and …, then run "sudo docker logs …".
```

**Why.** PgBouncer started without its TLS settings or certificate.

**What to do.** Check the files the action names, then read the container's log.

### Not a regular file

```text
Message: … is not a regular file (symbolic link or special file): Basalith did not create it that way and refuses to open it.
Action: Look at what put it there (ls -l …
```

**Why.** A file Basalith manages was replaced by a link or a special file, which Basalith refuses to open.

**What to do.** Find out what put it there (`ls -l`) before you go on.

## Step 6: Protection against password guessing

This step sets up fail2ban for the pooler, and for the cache when the `cache` module is on (the `protection` module).

### fail2ban is not installed

```text
Message: fail2ban is not installed and its installation failed.
Action: Run "sudo apt-get update && sudo apt-get install fail2ban python3-systemd nftables", then run sudo basalith install again.
```

```text
Message: fail2ban is not installed: the package manager is busy (automatic updates).
Action: Wait a few minutes, then run sudo basalith install again.
```

**Why.** The packages could not be installed, or the package manager is busy with automatic updates.

**What to do.** Install them by hand, or wait a few minutes.

### fail2ban refused the new configuration

```text
Message: fail2ban refused the new configuration.
Action: Run "sudo fail2ban-client -t" to see the error, then run sudo basalith install again.
```

**Why.** fail2ban's configuration test failed.

**What to do.** Run `sudo fail2ban-client -t` to see the error.

### fail2ban could not start

```text
Message: fail2ban could not start.
Action: Run "sudo systemctl status fail2ban" and "sudo journalctl -u fail2ban -n 50", then run sudo basalith install again.
```

**Why.** The fail2ban service failed to start.

**What to do.** Read its status and its log.

### fail2ban is not watching the pooler, or the cache

```text
Message: fail2ban is not watching the pooler.
Action: Run "sudo fail2ban-client status …
```

```text
Message: fail2ban is not watching the cache.
Action: Run "sudo fail2ban-client status …
```

**Why.** On Debian 12 and Ubuntu 24.04, the jail can be slow to start.

**What to do.** Run the installation once more before you dig deeper. If it comes back, check the jail with the command in the action.

### fail2ban did not move the jail to its new port

```text
Message: fail2ban did not move the basalith-valkey jail to its new port.
Action: Run "sudo systemctl restart fail2ban", then run sudo basalith install again.
```

**Why.** You changed the port of the pooler or of the cache, and fail2ban still bans on the old one.

**What to do.** Restart fail2ban: it reads the new port. The bans in progress are kept.

### Could not query systemd about the state of fail2ban

```text
Message: Could not query systemd about the state of fail2ban.
Action: Check that systemd works (systemctl status), then run sudo basalith install again.
```

**Why.** systemd did not answer.

**What to do.** Check that systemd works.

## Steps 7 and 8: backups, console

These steps put systemd units in place.

### systemd did not reload its units

```text
Message: systemd did not reload its units.
Action: Run "sudo systemctl daemon-reload" to see the error, then run sudo basalith install again.
```

**Why.** `systemctl daemon-reload` failed.

**What to do.** Run it by hand to see the error.

### systemd could not enable or restart a unit

```text
Message: systemd could not enable …
Action: Look at "sudo journalctl -u …
```

```text
Message: systemd could not restart …
Action: Look at "sudo journalctl -u …
```

**Why.** A Basalith unit failed to enable or to start.

**What to do.** Read that unit's log with `sudo journalctl -u <unit>`.

### Cannot write a unit file

```text
Message: Cannot write …
Action: Check the disk space (df -h /etc) and the permissions of …
```

**Why.** Usually a full disk, or wrong permissions.

**What to do.** Check the disk space and the permissions the action names.

## Step 9: Cache

This step runs only if the `cache` module is on (`--with cache`, or `sudo basalith module enable cache`); otherwise its line says `skipped: module off` and Docker is not asked anything. It starts Valkey (container `basalith-valkey`), over TLS with the pooler's certificate, with its memory limit and its maximum number of clients.

### Measuring the RAM failed

```text
Message: The RAM could not be measured to size the cache: …
Action: Write a size in bytes in BASALITH_CACHE_MAXMEMORY in /etc/basalith/basalith.conf (for example 268435456 for 256 MiB), then run sudo basalith install again. The log: /var/log/basalith/install.log.
```

**Why.** Without `BASALITH_CACHE_MAXMEMORY`, the memory of the cache is a tenth of the RAM (64 MiB at least), and the RAM could not be read.

**What to do.** Write a size in bytes in `BASALITH_CACHE_MAXMEMORY`, as the action says, then run the installation again. The log gives the exact error.

### The Valkey image cannot be downloaded

```text
Message: The Valkey image could not be downloaded.
Action: Check that the server reaches the Docker registry (sudo docker pull valkey/valkey:…@sha256:…), then run sudo basalith install again.
```

**Why.** The server does not reach Docker Hub (network, DNS, registry limit).

**What to do.** Run the `docker pull` command the action shows, fix what it reports, then run the installation again.

### The system accounts are missing or wrong

```text
Message: The system account basalith-valkey or the groups basalith and basalith-pgbouncer cannot be found: …
Message: Valkey would run as root: the IDs of basalith-valkey and of the groups basalith and basalith-pgbouncer must be strictly positive.
Action: Run "id basalith-valkey" and "getent group basalith basalith-pgbouncer" …, then run sudo basalith install again.
```

**Why.** Valkey runs as `basalith-valkey`, never as root, and reads the TLS key through the `basalith-pgbouncer` group. One of these accounts is missing or has the ID 0.

**What to do.** Look at the accounts with the commands the action shows, fix the one that is wrong, and run the installation again, which creates the missing ones.

### The ACL file is not a regular file

```text
Message: /var/lib/basalith/valkey-acl/users.acl is not a regular file (symbolic link or special file): Basalith did not create it that way and refuses to open it.
Action: Look at what put it there (ls -l /var/lib/basalith/valkey-acl/users.acl), move it aside (sudo mv -T /var/lib/basalith/valkey-acl/users.acl /var/lib/basalith/valkey-acl/users.acl.old), then run sudo basalith install again, which recreates it.
```

**Why.** The file that holds the cache users (password hashes only) was replaced by a link or a special file. Basalith never follows it.

**What to do.** Follow the action. Moving the file aside loses the cache accesses: the **Cache** page can create them again, with new passwords.

### Valkey does not start

```text
Message: The container did not start: the disk is full.
Message: Port 6380 is already used by another program.
Message: Valkey could not read the TLS certificate or its key.
Message: Valkey does not have permission on its configuration, its ACL file or its socket folder.
Message: The container did not start or does not answer.
Action: …, or Run "sudo docker logs basalith-valkey" to see the cause.
```

**Why.** Docker started the container, but Valkey stopped or does not answer on its admin socket within 30 seconds. The message names the likeliest cause, read from the container's last log lines.

**What to do.**

- **Disk full**: free some space, for example `sudo journalctl --vacuum-size=200M` for the whole system journal.
- **Port used**: `sudo ss -ltnp | grep :6380` finds the program. To keep it, choose another port for the cache (`BASALITH_CACHE_PORT` in `/etc/basalith/basalith.conf`), then run the installation again.
- **Certificate**: check that `/etc/basalith/tls/fullchain.pem` and `privkey.pem` exist and that the `basalith-pgbouncer` group can read them.
- **Permission**: check the permissions of `/etc/basalith/valkey`, `/var/lib/basalith/valkey-acl` (0700, owner `basalith-valkey`) and `/run/basalith/valkey`.
- **Other**: read `sudo docker logs basalith-valkey`, then run the installation again.

### Valkey refuses the admin password

```text
Message: Valkey refuses the password of basalith-admin: the ACL file holds another one.
Action: Put back the old BASALITH_VALKEY_ADMIN_PASSWORD in /etc/basalith/basalith.conf, or, if the cache may be emptied, delete /var/lib/basalith/valkey-acl/users.acl and run sudo basalith install again.
```

**Why.** `basalith.conf` and the ACL file no longer match (one of them was restored from an older copy, or edited).

**What to do.** Restore the matching password. If you can lose the cache users, delete the ACL file: the installation recreates it with the password in `basalith.conf` and restarts Valkey on it, and each cache access must be created again (new passwords to copy into your apps).

### Valkey is not safe to share

```text
Message: The Valkey ACL file is not safe (…) and could not be repaired: …
Message: Valkey is running but is not safe to share: …
Message: Valkey runs but its setting <name> cannot be read: …
Action: Check /etc/basalith/valkey/valkey.conf and /var/lib/basalith/valkey-acl/users.acl, run "sudo docker logs basalith-valkey", then run sudo basalith install again.
```

**Why.** After start, Basalith checks through the admin socket that the `default` user is off, `basalith-admin` exists, the memory is limited and no plain port listens. It repairs the ACL file once; if the check still fails, it stops rather than leave a cache open.

**What to do.** Follow the action. The message never contains a password.

### The disk is full

```text
Message: Valkey could not be configured: the disk is full.
Action: Free some space, for example: sudo journalctl --vacuum-size=200M for the whole system journal.
```

**Why.** The configuration or the ACL file could not be written.

**What to do.** Free some space, then run the installation again.
