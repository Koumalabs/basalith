# Installation troubleshooting

When the installer fails, it shows three things: **the cause**, **the action
to take** and the path of the full log (`/var/log/basalith/install.log`).
This page lists those messages, as the installer writes them, grouped by
moment of the installation, with what is behind them.

How to read this page:

- The "Message", "Detail" and "Action" lines copy the installer's text word
  for word. When part of a message changes from one machine to another (a
  name, a port, an address), it is replaced by "…".
- After a fix, **run `sudo basalith install` again**: the steps that are
  already done are not redone. In the interface, "Enter" checks again without
  quitting; outside the interface, `sudo basalith doctor` checks again.
- Nothing is changed on the server until the blocking checks (the first part)
  pass.

For everything else: the log (`/var/log/basalith/install.log`) holds the
output of the commands, with no password and no key.

## Before you start

### The command asks for sudo

- Message: `Run it with sudo: sudo basalith install`

`basalith install`, `upgrade`, `uninstall`, `status` and `doctor` must run as
root, and so must `module enable`, `module disable`,
`alerts configure|remove|test` and `cert renew|reload`. Prefix them with
`sudo` (`module list` does not need it).

### The installation was canceled

- Message: `Canceled: run "sudo basalith install" again to resume; the steps already done will not be redone.`

You interrupted the installer (Ctrl+C). Run it again.

## Checks before installation

Each check shows ✓, ✗ or ○ (pending). A ✗ blocks the installation and shows
the cause ("Detail") and the action.

### System

- Detail: `is not supported (`
- Action: `Reinstall the server with Ubuntu 24.04 or 26.04, or Debian 12 or 13.`

The supported systems are Ubuntu 24.04 and 26.04, Debian 12 and 13.

- Detail: `architecture … is not supported (amd64, arm64)`
- Action: `Use an amd64 or arm64 server.`

- Detail: `server too small: it needs `
- Action: `Use a server with at least 1 core, 1 GB of RAM and 10 GB of free disk.`

The message lists what is missing (`at least 1 core`, `at least 1 GB of RAM (… GB detected)`,
`at least 10 GB free (… GB detected)`). With less than 2 GB of RAM, the
installation goes through, but the installer warns you: `warning: less than 2 GB of RAM, performance will be limited`.

### Docker

Docker missing is not an error: the installer puts it in place at step 1.

- Detail: `is too old (24 minimum)`
- Action: `Remove the old Docker (sudo apt-get remove docker.io docker-doc docker-compose podman-docker containerd runc), then press Enter.`

- Detail: `the Docker version is unreadable (docker --version)`
- Action: `Check the Docker installation, then press Enter.`

### Ports and Postgres

Basalith lives alongside your other services: a program that listens on
another port, an Nginx on 443, your Docker containers are not conflicts. The
installer stops before any change only if a program listens on **a port that
Basalith will use**: Postgres (5432) and the pooler (6432) always, the console
(7400) if the `console` module is on, port 80 if the `certificate` module is
on. The message can gather several conflicts, separated by `; `.

- Detail: ` is listening on 80, wanted by Let's Encrypt (certificate module)`
- Action: `, or install without the certificate module (--without certificate) with your own certificate (--cert, --key).`

A program (often an Nginx) holds port 80, which Let's Encrypt needs. There
are two solutions: stop it, or install without the `certificate` module and
give your own certificate (see
[`installation.md`](installation.md#6-alongside-other-services)).

- Detail: ` is listening on 5432, wanted by Postgres` (the same for `the pooler` and `the console`)
- Action: `, or choose another port for Postgres (--postgres-port).`

The message names the program ("a program" if it is unknown), and the action
offers to stop it, or to change the port of that component with
`--postgres-port`, `--pooler-port` or `--console-port`. To find the program:
`sudo ss -ltnp`.

- Detail: `Postgres is already installed (`
- Action: `Use a clean server, or remove it after backing up your data (sudo apt-get purge 'postgresql*'), then press Enter.`

- Detail: `could not list the listening ports (ss): `
- Action: `Install iproute2 (sudo apt-get install iproute2), then press Enter.`

- Detail: `the system account … has ID 999, the one Postgres uses in its container: it would have access to the database files`
- Action: `Use a clean server, or delete this account if it is not needed (sudo userdel …), then press Enter.`

A system account (created by other software, for example) has the ID that
Postgres uses in its container: it could read the database files. The
installer offers `sudo userdel <account>` when the account is not needed.

### DNS

The domain name must point to the public address of this server.

- Detail: `no A record for `
- Action: `Create this record at your registrar, then press Enter: A  `…

The action gives the exact record to create. Allow a few minutes to a few
hours for propagation.

- Detail: ` points to …, but this server is `
- Action: `Change the A record so that it points to `

- Detail: `the AAAA record of `
- Action: `Delete the AAAA record (or point it to this server), then press Enter.`

- Detail: ` goes through the Cloudflare proxy (orange cloud)`
- Action: `Switch the record to "DNS only" (grey cloud), then press Enter.`

With the Cloudflare proxy, Let's Encrypt and your applications reach
Cloudflare instead of your server: the certificate and the pooler do not work.

- Detail: `, which is not a public address`
- Action: `Point the A record to this server's public address, then press Enter.`

- Detail: `the DNS resolution of … is not responding (`
- Action: `Check the server's connection and the DNS zone, then press Enter.`

### Address

This check replaces "DNS" and "Port 80" when you install without a domain
(see "No IP address found" below). Nothing is resolved.

- Detail: `203.0.113.5 is this server's public address`: the address is on a
  network interface of this server.
- Detail: `203.0.113.5 is not on any network interface: normal behind NAT. Nothing here proves it reaches this server: test a connection after the installation`.
  This is not a failure (AWS, GCP and floating IPs work this way). After the
  installation, connect from your computer to confirm that the address reaches
  this server.
  The end of the installation repeats it:
  `Nothing proves that <address> reaches this server (it is on no network interface, normal behind NAT): test a connection from your computer.`
- Detail: `192.168.1.20 is a private address: only machines on the same local network or VPN can reach this server`.
  This is not a failure: a server at home, on an office network or behind a
  VPN (Tailscale, WireGuard) works this way. Applications on the Internet
  cannot reach it. The end of the installation repeats it:
  `Only machines on the same local network or VPN can connect: <address> is a private address.`
- Detail: `127.0.0.1 cannot be reached from another machine (loopback, link-local or multicast address)` (blocking).
  Action: `Give this server's IP address, then press Enter.`

In this mode "Port 80" shows `no domain: not needed`: Basalith makes the
certificate itself and does not call Let's Encrypt.

### Port 80

This test only runs if the `certificate` module is on and you give a domain
(without the module, see "Provided certificate" below). It is the test that counts the most: Let's
Encrypt (test environment) really reaches the server on port 80, from the
Internet. A test run from the server would not see your hosting provider's
firewall.

- Detail: `port 80 of this server is unreachable from the Internet`
- Action: `Open 80/tcp in your hosting provider's firewall, then press Enter.`

Open port 80 **in your hosting provider's firewall** (its console, not on the
server). Leave it open: it is also used for renewal.

- Result: `skipped: certificate valid until `

Not an error: when the Let's Encrypt certificate in place covers the domain
for more than 30 days and the `certificate` module is already on, a new
installation does not run the test again (it costs a request to Let's
Encrypt). Renewal, for its part, always needs port 80.

- Detail: `the domain name does not point to this server (domain not found or wrong IP address)`
- Action: `Check at your registrar that the domain name has an A record pointing to this server's IP, wait for propagation, then press Enter.`

- Detail: `a CAA record forbids Let's Encrypt`
- Action: `Allow letsencrypt.org in your domain's CAA record (or delete it), then press Enter.`

- Detail: `Let's Encrypt limits requests: try again in an hour`
- Action: `Wait about an hour, then press Enter.`

- Detail: `this server cannot reach `
- Action: `Check this server's outgoing access: curl -sI `

The server does not get out to Let's Encrypt: outgoing HTTPS connection
blocked, the server's DNS down, or the authority unavailable.

- Detail: `The certificate request took too long`
- Action: `Wait a moment, then run the command again; if it keeps happening, run sudo basalith doctor.`

- Detail: `Let's Encrypt refused the request`
- Action: `Run sudo basalith doctor and look at /var/log/basalith/install.log.`

- Detail: ` is not responding (` (preceded by the name of the command, for example `docker`)
- Action: `Check that the server is not overloaded, then press Enter.`

A check command (Docker, `ss`…) did not answer within 10 seconds.

### Provided certificate

- Message (interface): `Give an absolute path, for example /etc/letsencrypt/live/db.example.com/privkey.pem.`

The path of the key (like the one of the certificate) must start with `/`.

When the `certificate` module is off, the installer checks the certificate
and the key you give (`--cert`, `--key`) before any change.
`sudo basalith cert reload` and `sudo basalith module disable certificate` do
the same checks, in this order: files readable, certificate valid today,
domain covered, key that matches. Only the first point that fails is shown.
Nothing is changed, and your files are never modified.

- Detail: `The certificate module is disabled, but no certificate is given.`
- Action: `Give the full certificate and its key (--cert and --key), then run again.`

- Detail: `The provided certificate (…) is unreadable: …` (the reason: `file not found`, `access denied`, `it is a folder`, `no PEM certificate` or `malformed PEM certificate`)
- Detail: `The provided key (…) is unreadable: …` (same reasons, or `no PEM private key`)
- Action: `Check the path and the permissions (sudo ls -l …), then try again.`

Symbolic links are followed (certbot's `live` folders are made of them). Give
the full chain (`fullchain.pem`) if you can: Basalith only checks the first
certificate (the server's), not the chain, and a certificate without its
intermediates can be refused by some clients.

- Detail: `The provided certificate expired on …`
- Detail: `The provided certificate will only be valid from …`
- Action: `Renew it (for example sudo certbot renew), then try again.`

- Detail: `The provided certificate does not cover …`
- Action: `Request a certificate for … (for example sudo certbot certonly --nginx -d …), then try again.`

The message lists the names the certificate covers (`it covers: …`): the
domain given to `--domain` must be one of them.

- Detail: `The key … does not match the certificate …`
- Action: `Provide the key of this certificate (privkey.pem in the same folder), then try again.`

### Pooler port

This line appears once the other checks pass. The installer listens on the
pooler port (6432 by default) for 2 minutes and waits for a connection from
your computer: it proves that your hosting provider's firewall lets it
through. It is never blocking.

- Detail: `from your computer, run: nc -vz … 6432`, with
  `Waiting for a connection: …, 2 min at most` below. Run the command on your
  computer, not on the server: the line turns ✓
  (`connection received from …`) and the installation starts. A connection
  from the server itself does not count. With a public address or a domain,
  only a connection from the Internet counts; with a private address, one from
  the local network or VPN does.
- Detail: `no connection received in 2 min: check 6432/tcp at your hosting provider (non-blocking)`.
  Open the port at your hosting provider, then "Enter" listens again; `p`
  skips the check and installs anyway.
- Detail: `port 6432 is already in use (Basalith's pooler on a reinstall): if nc -vz … 6432 succeeds from your computer, press Enter`.
  Basalith is already installed (or a previous installation stopped after the
  pooler step): PgBouncer holds the port, so the installer cannot listen on
  it, and your `nc` reaches PgBouncer. If `nc` succeeds, the port is open:
  "Enter" continues.

## When the installation starts

### The server still has French names

- Message: `This server still uses the French names of an older Basalith. Install the step-3 release first (see CHANGELOG.md), then this one. Found: …`

`sudo basalith install` and `upgrade apply` (which `sudo basalith upgrade`
runs) refuse a server that still carries French names left by an older
Basalith, and exit with code 1. Nothing is changed. The message ends with the
names found, separated by commas. What to do depends on the kind of name:

- An old file under `/etc/basalith` or `/var/lib/basalith`, an old systemd
  unit name, or an old key in `/etc/basalith/basalith.conf`: install the
  step-3 release first (commit `5e5908d`; its version tag once published). It
  converts them. Then install this one.
- An old key in `/var/lib/basalith/basalith.conf.kept`, the copy left by
  `sudo basalith uninstall --keep-data`. It is reported only when
  `/etc/basalith/basalith.conf` is missing and Postgres data exist, the case
  where install takes this copy back. Either install the step-3 release first:
  it takes the copy back and converts its keys. Or rename the keys in the copy
  by hand with the table below, then run the command again. Do not delete
  this copy: it holds the Postgres passwords of the data kept.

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

The old console request folders under `/run/basalith` do not block: they
vanish at reboot. French module names are no longer accepted. See
[`CHANGELOG.md`](../CHANGELOG.md).

### No IP address found

- Message: `No IP address found on this server: give it with --ip <address>, or give a domain with --domain`
- Cause (step 1): `No IP address found on this server.`
- Action: `Give it with --ip <address>, or give a domain with --domain.`

Without `--ip`, the installer takes the server's public address, otherwise its
private address on the interface of the default route (container interfaces
such as `docker0` are skipped). This message means it found neither. Run
`sudo basalith install --ip 203.0.113.5 --email you@example.com` with the
address of the server, or give a domain with `--domain`.

Behind NAT (AWS, GCP, floating IP), the server only sees its private address:
the installer proposes it and says it is private. Give the public address with
`--ip` instead, otherwise applications on the Internet cannot connect.

### An invalid IP address

- Message: `invalid IP address: "<text>" (for example 203.0.113.5)`

What follows `--ip` is not an IP address. Give the address in the usual form,
for example `--ip 203.0.113.5` or `--ip 2001:db8::5`, without brackets.

### An address no other machine can reach

- Message: `127.0.0.1 cannot be reached from another machine (loopback, link-local or multicast address). Give this server's IP address`

Loopback (`127.0.0.1`, `::1`), link-local (`169.254.x.x`, `fe80::`),
unspecified (`0.0.0.0`) and multicast addresses only exist on this machine.
Give the address applications will connect to with `--ip`: the public one, or
a private one (`10.x`, `172.16-31.x`, `192.168.x`, `100.64-127.x`, `fd00::/8`)
when the applications are on the same local network or VPN.

### The email is missing

- Message: `The email is missing: sudo basalith install --email you@example.com`

Without the interface, the email address (Let's Encrypt and the administrator
account) is required, with or without a domain. Add `--email`.

### Both a domain and an IP address

- Message: `Give --domain or --ip, not both`

With a domain, applications connect through the domain. Give only one of the two.

### An earlier installation with other choices

- Message: `The installation started is for `
- Action: `Run sudo basalith install --domain `

An interrupted installation is resumed with the same domain. Run it again with
the domain shown, or start everything over (see below).

On a server without a domain, the installation started is for an IP address:

- Message: `The installation started is for `
- Action: `Run sudo basalith install --ip <address> again. To change the address, edit BASALITH_PUBLIC_HOST in /etc/basalith/basalith.conf, then run sudo basalith install.`

### Changing the IP address of a server without a domain

`--ip` with another address is refused (see above). To move a server without a
domain to a new IP address (for example `203.0.113.20`):

1. Edit `/etc/basalith/basalith.conf` and set
   `BASALITH_PUBLIC_HOST="203.0.113.20"`.
2. Run `sudo basalith install` with no option. It reads the address from the
   file, redoes the steps already done and makes a new self-signed certificate
   for the new address.

The certificate changes, and so does its fingerprint: applications that verify
the server with `basalith-server.pem` must download it again from the Connect
page. The app URLs name the address: copy them again from the console.

A different pooler port is not refused: the installer's preview warns
`The pooler port changes from … to …: the app URLs change (DATABASE_URL and DIRECT_URL). Copy them again from the console once the installation is finished.`

### The installation state is unreadable

- Action: `Delete … to start over from the beginning (the steps are redone without duplicating anything), then run sudo basalith install again.`

The file to delete is `/var/lib/basalith/install-state.json`, which the action
names.

### Tailscale requested but missing

- Message: `Tailscale is not running on this server.`
- Action: `Run sudo tailscale up, or run again without --tailscale.`

### The configuration has disappeared

- Message: `basalith.conf has disappeared while Postgres is already installed: its passwords are lost.`
- Message: `while Postgres is already installed: this password is lost.`
- Action: `Put … back from a backup of /etc/basalith (or from …, left by sudo basalith uninstall --keep-data), then run sudo basalith install again; without a backup, you have to start over from a blank server (sudo basalith uninstall --delete-data resets the machine).`

Postgres kept the passwords that Basalith had generated; Basalith cannot guess
them. Never delete `/etc/basalith/basalith.conf`.

- Message: `/var/lib/basalith/basalith.conf.kept is not trustworthy: …`
- Action: `Check it (it must belong to root, in 0600, without a link), or put … back from a backup, then run sudo basalith install again.`

- Action: `Check … (format KEY="value") and the disk space, then run sudo basalith install again.`

### No space left

- Message: `Cannot create `
- Action: `Check the disk space (df -h), then run sudo basalith install again.`

## Step 1: Docker

### System without automatic installation

- Message: `Docker is not installed automatically on `
- Message: `or later is not available for `
- Action: `Install Docker by hand (https://docs.docker.com/engine/install/), then run sudo basalith install again.`

### Docker too old

- Message: `, but Basalith needs Docker `
- Action: `Remove the old Docker (sudo apt-get remove docker.io docker-doc docker-compose podman-docker containerd runc), then run sudo basalith install again.`

### Docker installed but silent

- Message: `Docker is installed but does not answer.`
- Action: `Run "sudo systemctl status docker" and "sudo journalctl -u docker -n 50", then run sudo basalith install again.`

### Package manager busy

- Message: `The package manager is busy: automatic updates are running.`
- Action: `Wait a few minutes (sudo systemctl status unattended-upgrades), then run sudo basalith install again.`

On a new server, `unattended-upgrades` often runs right after boot. Wait for
it to finish. The same message exists for the other packages: `Wait a few minutes, then run sudo basalith install again.`

### The Docker installation fails

- Message: `The Docker installation failed.`
- Action: `Look at the log (/var/log/basalith/install.log) and run "sudo apt-get update" to see the error, then run sudo basalith install again.`

- Message: `Could not fetch the Docker repository key.`
- Action: `Check that download.docker.com answers (curl -I https://download.docker.com/linux/`

- Message: `The Docker repository key does not match the published fingerprint`
- Action: `Check the fingerprint at https://docs.docker.com/engine/install/; if Docker changed its key, update Basalith.`

The installer compares the Docker repository key to a known fingerprint. A
mismatch can be an attack on the network or a change of key by Docker; do not
work around the message.

### System accounts and folders

- Message: `Could not create the system account `
- Action: `Run "sudo useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin `

- Message: `Could not prepare `
- Action: `Check the disk space (df -h) and that the basalith accounts exist (id basalith), then run sudo basalith install again.`

## Step 2: Firewall

This step only runs if the `firewall` module is on: otherwise Basalith touches
no rule. The firewall (nftables, or UFW with rules commented `basalith`) is
loaded with an automatic rollback: if SSH no longer answers after activation,
the rules are removed.

- Information line: `UFW is active: your other ports stay managed by your UFW rules.`

With UFW, Basalith only adds its own openings and closes nothing else: no
question about the listening ports, nothing is added on its own.

- Information line: ` is listening on …: port published by a Docker container, which the Basalith firewall does not close: nothing to add.` (preceded by `docker-proxy`)

With nftables, a port published by one of your Docker containers is not
offered: its traffic does not go through Basalith's table.

- Step detail: `: refused by your UFW rule (DENY or REJECT), placed before Basalith's: this port stays closed` (preceded by the port)

One of your UFW `DENY` or `REJECT` rules comes before Basalith's: UFW applies
the first one that matches, so the port stays closed. Remove your rule
(`sudo ufw status numbered`, then `sudo ufw delete <number>`) if this port
must be open.

- Message: `Could not write `
- Action: `Check the disk space (df -h /etc) and look at /var/log/basalith/install.log.`

- Message: `Cannot install …: `
- Action: `Check the disk space (df -h /usr/local), then run sudo basalith install again.`

- Message: `nftables is not installed and its installation failed.`
- Action: `Run "sudo apt-get update && sudo apt-get install nftables", then run sudo basalith install again.`

- Message: `nftables is not installed: the package manager is busy (automatic updates).`
- Action: `Wait a few minutes, then run sudo basalith install again.`

- Message: `nftables refused the firewall rules: nothing was applied.`
- Action: `Look at the log for the nft message (/var/log/basalith/install.log), then run sudo basalith install again.`

- Message: `After the firewall was enabled, SSH no longer answered on port `
- Action: `Check the SSH port (sudo ss -tlnp | grep sshd), then run sudo basalith install again.`

The installer removed the firewall itself: your SSH session is not lost. Check
that `sshd` really listens on the port the installer detected.

- Message: `The automatic firewall rollback could not be scheduled: the Basalith rules were removed and the server is not filtered until sudo basalith install has succeeded.`
- Action: `Check that systemd works (systemctl status), then run sudo basalith install again.`

- Message: `The firewall rollback could not be canceled: the rules were removed as a precaution.`
- Action: `Run sudo basalith install again.`

- Message: `The firewall rollback could not be canceled, and removing the rules failed: they will be removed automatically in 2 minutes.`
- Action: `Run sudo basalith install again once the removal has gone through (sudo nft list tables).`

- Message: `The firewall is active, but will not be reloaded at reboot: writing `
- Action: `Check the disk space (df -h /etc) and look at /var/log/basalith/install.log.`

## Step 3: TLS certificate

With the `certificate` module, Basalith itself requests the certificate from
Let's Encrypt (HTTP-01 challenge on port 80). Without it, the step uses the
provided certificate (see "Provided certificate"). The step's message starts
with `The certificate was not obtained: `, followed by one of the causes of the
"Port 80" section above (with the same action), for example:

- Message: `The certificate was not obtained: `

- Message: `The certificate could not be written to `
- Action: `Check the disk space (df -h /etc), then run sudo basalith install again.`

Let's Encrypt limits the number of requests. If you have tried several times,
wait an hour before you run it again.

- Step detail: `Let's Encrypt certificate already obtained, reused`

Not an error: an installation run again after a failure further on takes the
certificate already obtained instead of requesting a new one.

### Self-signed certificate (no domain)

With an IP address and no domain, Basalith makes the certificate itself instead
of asking Let's Encrypt: ECDSA P-256, valid for 10 years, naming only the IP
address. Running the installation again, or an update, keeps the same
certificate as long as it covers the address and has more than 30 days left, so
its fingerprint does not change. The renewal timer stays installed (it is useful
once a domain is added), but it never calls Let's Encrypt for this certificate.

- Step detail: `self-signed for <address> (valid until <date>)`

- Message: `The server address <address> is not an IP address.`
- Action: `Run sudo basalith install again with --ip <address> or --domain <domain>.`

- Message: `The self-signed certificate could not be made: `
- Action: `Run sudo basalith install again. If it fails again, see /var/log/basalith/.`

- Message: `The self-signed certificate is in place, but PgBouncer did not reload it: `
- Action: `Check that PgBouncer is running (sudo docker logs basalith-pgbouncer), then run the command again: the certificate will be reloaded.`

- Step detail: `PgBouncer is reloading the new certificate`: PgBouncer takes
  the new certificate without cutting connections.
- `sudo basalith cert renew` prints `Self-signed certificate: nothing to renew.`
  This is not an error.
- `sudo basalith status` and the end of the installation show
  `Certificate: self-signed, fingerprint <SHA-256>`. Applications that pin the
  certificate compare this fingerprint.
- The console shows the same fingerprint, labeled `Fingerprint (SHA-256)`,
  with a copy button: under "Download the server certificate" on the Connect
  page, and in the "Current address" card of Server > Domain.
- On the Connect page, the Variables view asks for the tool (Prisma 7,
  Prisma 6, Drizzle, Other) and gives both URLs with the `sslmode` that tool
  needs (see "Connecting to a server without a domain" below).
- The "Download the server certificate" button of the Connect page uses
  `/api/v1/server/certificate.pem`, which answers
  `No self-signed certificate on this server.` (404) on a server with a
  domain, or when the file cannot be read: with a domain, the certificate is
  signed by Let's Encrypt and applications need no file.

In the installation interface, these hints sit under the fields:

- Domain: `Optional. With a domain, applications can verify this server. Without one, connections are encrypted with a certificate made by this server, and you can add a domain later from the console.`
- IP address: `Detected on this server. Behind NAT (AWS, GCP, floating IP), type the public IP address instead. On a local network or VPN, a private address works: only that network reaches the server.`

On the summary screen, without a domain: `1. No DNS record needed: applications connect to <address>`, then `Behind a NAT, check that this address reaches this server.` With a domain: `At Cloudflare: gray cloud (DNS only), otherwise the pooler will not work.`

### Connecting to a server without a domain

The certificate is self-signed, so a client that verifies the server by
default refuses it. This is expected: use the query string of your tool
(console, Connect page; the table is in
[`installation.md`](installation.md#installing-without-a-domain)).

- node-postgres (`pg`) and tools built on it (Prisma 7 with the pg adapter,
  Drizzle, drizzle-kit), with `sslmode=require` alone:
  `Error: self-signed certificate` (Node 24 adds `; if the root CA is
  installed locally, try running Node.js with --use-system-ca`), with
  `code: 'DEPTH_ZERO_SELF_SIGNED_CERT'`. pg treats `require` as `verify-full`.
  Action: use `sslmode=no-verify`. Prisma 7 shows the same text wrapped:
  `PrismaClientKnownRequestError: Error opening a TLS connection: self-signed
  certificate`.
- psql or pg_dump with `sslmode=verify-full` and no certificate file:
  `root certificate file "~/.postgresql/root.crt" does not exist`. Action:
  download `basalith-server.pem` from the console and pass it
  (`sslrootcert=/path/to/basalith-server.pem`), or use `sslmode=require`.
- psql or pg_dump with `sslmode=no-verify`, `uselibpqcompat` or `sslaccept`:
  `invalid sslmode value: "no-verify"` or `invalid URI query parameter`. libpq
  only knows the standard values: use `sslmode=require`.
- postgres.js with `uselibpqcompat` or `sslaccept`:
  `PostgresError: unsupported startup parameter: uselibpqcompat`. Remove the
  parameter and use `sslmode=require`. With no query string:
  `PostgresError: SSL required`.
- Any client with `sslmode=disable`: `FATAL: SSL required`. The server never
  accepts plain text.
- Prisma 6 (client and migration engine) and the migration engine of
  Prisma 7 connect even with `sslmode=verify-full` and no certificate: their
  Rust engines do not verify the certificate whatever `sslmode` says. This
  protects against eavesdropping, not against impersonation, as with
  `require`.

## Step 4: Postgres

- Message: `The container did not start.`
- Action: `Run "sudo docker logs …", then look at "sudo ls …" to see the cause.`

When the container runs long enough to write logs, the action adds the last
Postgres errors after `Last Postgres errors: `.

- Message: `The container did not start: the disk is full`
- Action: `Free at least 5 GB, for example: sudo journalctl --vacuum-size=200M`

## Step 5: Pooler

- Message: `The container did not start.`
- Action: `Run "sudo docker logs …" to see the cause.`

- Message: `The container did not start: the disk is full.`
- Message: `PgBouncer could not be configured: the disk is full.`
- Action: `Free some space, for example: sudo journalctl --vacuum-size=200M`

- Message: `Port … is already used by another program.`
- Action: `Run "sudo ss -ltnp | grep :`

- Message: `PgBouncer could not read the TLS certificate or its key.`
- Action: `Check that … and … exist and are readable by the … group. `

- Message: `PgBouncer does not have read permission on its configuration.`
- Action: `Check the permissions of `

- Message: `PgBouncer answers but does not serve TLS.`
- Action: `Check … and …, then run "sudo docker logs …".`

- Message: ` is not a regular file (symbolic link or special file): Basalith did not create it that way and refuses to open it.`
- Action: `Look at what put it there (ls -l `

## Step 6: Protection against password guessing

- Message: `fail2ban is not installed and its installation failed.`
- Action: `Run "sudo apt-get update && sudo apt-get install fail2ban python3-systemd nftables", then run sudo basalith install again.`

- Message: `fail2ban is not installed: the package manager is busy (automatic updates).`
- Action: `Wait a few minutes, then run sudo basalith install again.`

- Message: `fail2ban refused the new configuration.`
- Action: `Run "sudo fail2ban-client -t" to see the error, then run sudo basalith install again.`

- Message: `fail2ban could not start.`
- Action: `Run "sudo systemctl status fail2ban" and "sudo journalctl -u fail2ban -n 50", then run sudo basalith install again.`

- Message: `fail2ban is not watching the pooler.`
- Action: `Run "sudo fail2ban-client status `

- Message: `Could not query systemd about the state of fail2ban.`
- Action: `Check that systemd works (systemctl status), then run sudo basalith install again.`

On Debian 12 and Ubuntu 24.04, the jail can be slow to start. If
`fail2ban is not watching the pooler.` comes back, run it once more before you
dig deeper.

## Steps 7 and 8: backups, console

These steps put systemd units in place.

- Message: `systemd did not reload its units.`
- Action: `Run "sudo systemctl daemon-reload" to see the error, then run sudo basalith install again.`

- Message: `systemd could not enable `
- Action: `Look at "sudo journalctl -u `

- Message: `systemd could not restart `
- Action: `Look at "sudo journalctl -u `

- Message: `Cannot write `
- Action: `Check the disk space (df -h /etc) and the permissions of `

## Checks of `basalith doctor` and of the end of the installation

`sudo basalith doctor` checks the whole installation again and tells you what
to fix.

### Certificate

- Detail: `certificate unreadable in `
- Detail: `expired since `
- Detail: `: the automatic renewal did not work`
- Action: `Run sudo basalith cert renew --force.`

`--force` always requests a new certificate: Let's Encrypt limits repeated
requests, so do not run it several times in a row.

- `cert renew`: `✓ PgBouncer reloaded the certificate that was already renewed, valid until `

Not an error: an earlier renewal had written the new certificate, but
PgBouncer had not reloaded it. The next run only redoes the reload. Until
then, the certificate alert follows the one PgBouncer really serves.

- `cert renew`: `The certificate is renewed, but PgBouncer did not reload it: `
- `doctor`: `Certificate` · `the certificate was renewed, but PgBouncer still serves the old one`
- Action: `Run sudo basalith cert renew: it redoes the reload without cutting connections.`

Do not run `docker restart basalith-pgbouncer`: it cuts the connections in
progress. `cert renew` only redoes the reload (no new request to Let's
Encrypt) and cuts nothing. `cert reload`, for its part, is only for a provided
certificate.

### Server without a domain

- `doctor`: `Domain` · `none: connections are encrypted, but applications cannot verify this server`
- Action: `Add a domain: console, Server > Domain, or sudo basalith domain set <domain>.`

A note, not an error: it never fails `doctor`, never blocks an update and
never sends an alert. `status` shows it as `Domain  none (connections
encrypted, server not verified)`. On such a server `doctor` checks the
address (`Address`) instead of the DNS record.

- `doctor`: `TLS` · `PgBouncer serves another certificate than /etc/basalith/tls/fullchain.pem`
- `doctor`: `Certificate` · `the certificate was renewed, but PgBouncer still serves the old one`
- Action: `Run sudo basalith cert renew.`

The self-signed certificate on disk is not the one PgBouncer serves (a
regenerated certificate whose reload did not happen). `cert renew` redoes the
reload without cutting connections and never calls Let's Encrypt; `cert
reload` refuses while the certificate module is on.

- `doctor`: `TLS` · `PgBouncer serves another certificate than /etc/basalith/tls/fullchain.pem`
- Action: `Run sudo basalith domain set vps-prod.exemple.fr again to finish.`
- Action: `Run sudo basalith domain set <domain> again, with the same domain as before, to finish.`

`sudo basalith domain set` stopped after it installed the Let's Encrypt
certificate and before it wrote the domain to basalith.conf: the server is
still in IP mode, so `cert renew` does nothing here. Running the same command
again finishes the change without a new certificate request. The domain is
read from the certificate on disk; when it cannot be, use the domain you gave
the first time. The same action replaces `cert renew` for `Certificate` ·
`the certificate was renewed, but PgBouncer still serves the old one` in this
state.

### Pooler port

- Detail: `TLS request refused by `
- Detail: ` does not answer the TLS request: `
- Detail: `cannot connect to `
- Action: `Check that port `
- Action: ` is open at your host and that PgBouncer is running (sudo docker ps).`

The pooler port (6432 by default) must also be open **in your hosting
provider's firewall**, like port 80.

- Console: `The pooler is not answering, maybe because it is changing port: try again in a few seconds. If it lasts, run "sudo basalith doctor".`

Known limit: while the pooler port changes (`BASALITH_POOLER_PORT` edited,
then `sudo basalith install`), creating a project fails, in the console as on
the command line, from step 1 (the admin DSN is rewritten to the new port)
until PgBouncer restarts at step 5. Allow about 10 s: PgBouncer waits for its
connected clients before it stops. The failure is clean: no database, role or
alias is left behind, and the creation resumes by itself once `install` is
finished. The console shows the message above (code `pooler_unavailable`,
status 503); it also appears when PgBouncer is stopped. In that case,
`sudo basalith doctor` tells you why (`sudo docker ps`).

## Settings and modules

### basalith.conf is invalid

- Message: `basalith.conf is invalid: `
- Action: `Fix /etc/basalith/basalith.conf, then run sudo basalith install again.`

Every command that reads the file refuses it with the causes, gathered and
separated by `; `, before changing anything. The causes:

- `BASALITH_CONSOLE_PORT must be an integer between 1 and 65535` (the same for `BASALITH_POOLER_PORT` and `BASALITH_POSTGRES_PORT`): a port out of range, or that is not a number;
- `… and … are both …: each component needs its own port`: two components (Postgres, pooler, console) on the same port;
- `… is 80, which the certificate module uses for Let's Encrypt: choose another port or disable the certificate module`;
- `BASALITH_POOLER_PORT is 443, reserved: choose another port`;
- `the certificate module is disabled: BASALITH_TLS_CERT_FILE and BASALITH_TLS_KEY_FILE must give the full certificate (chain included) and its key`;
- `BASALITH_TLS_CERT_FILE must be an absolute path` (the same for `BASALITH_TLS_KEY_FILE`);
- `BASALITH_FIREWALL_EXTRA_PORTS must be a list of ports between 1 and 65535, separated by commas`;
- `BASALITH_FIREWALL_EXTRA_PORTS contains …, the Postgres port: Postgres is never opened to the Internet`;
- `BASALITH_FIREWALL_EXTRA_PORTS contains …, the console port: the console is never opened to the Internet`;
- `unknown module: … (modules: …)` (the message lists the known modules): a `BASALITH_MODULE_…` key that Basalith does not know;
- `… must be on or off`: a module or `BASALITH_CONSOLE_TAILSCALE` with another value.

The messages give the key at fault and never quote a secret. Fix the file,
then run `sudo basalith install`: it applies to the machine what the file
says. `sudo basalith module list` shows a warning as long as the file was
changed without being applied:
`basalith.conf changed since the last install: run "sudo basalith install" to apply it.`

### A module change is refused

`sudo basalith module enable|disable <module>` checks everything before it
changes anything: a refusal changes nothing.

- Message: `basalith.conf was modified since the last installation.`
- Message: `The last module or settings change did not finish.`
- Action: `First run sudo basalith install again to apply it, then run this command again.`

The steps of a single module are only replayed on a machine that matches the
file: otherwise the rest would be applied halfway.

- Message: `This change would make basalith.conf invalid: `
- Action: `Fix the setting in question in /etc/basalith/basalith.conf, apply it with sudo basalith install, then run this command again.`

The cause is one of the list in the previous section.

- Message: `Without the certificate module, Basalith serves your own certificate: you must provide it, with its key.`
- Action: `Run again with --cert (full certificate, chain included) and --key, for example: sudo basalith module disable certificate --cert /etc/letsencrypt/live/vps-prod.exemple.fr/fullchain.pem --key /etc/letsencrypt/live/vps-prod.exemple.fr/privkey.pem`

(`disable certificate`.) The certificate is then checked as in "Provided
certificate".

- Message: ` is listening on 80: Let's Encrypt needs it for the certificate module.`
- Action: `Stop that program or make it listen on another port, then run sudo basalith module enable certificate again.`

(`enable certificate`.) An Nginx holds port 80. If the module cannot be turned
back on, keep the provided certificate.

- Message: `Let's Encrypt cannot reach this server on port 80: `
- Message: ` The certificate module stays disabled: nothing changed.`

(`enable certificate`.) Port 80 was opened for the test, then everything was
put back as before. Open port 80 at your hosting provider (see "Port 80"),
then run it again.

- Message: ` The old setting could not be put back in place: `
- Action: `Run sudo basalith install again to bring the machine back in line with /etc/basalith/basalith.conf.`

The change failed, then its cancellation failed too. The file says what is
wanted: `sudo basalith install` puts the machine back in line with it.

- Message: `The SSH ports of this server cannot be found: the Basalith firewall could cut SSH.`
- Action: `Check that sshd is running (sudo systemctl status ssh) and that sudo sshd -T gives its port, then run again.`

(`enable firewall`.) Basalith refuses to put a firewall in place without
knowing the SSH port.

- Message: `UFW is active and none of your UFW rules opens port 6432: without the firewall module, Basalith removes its rules and UFW would close it right away.`
- Message: `UFW is active and none of your UFW rules opens ports 80, 6432: without the firewall module, Basalith removes its rules and UFW would close them right away.`
- Action: `First run sudo ufw allow 6432/tcp, then run sudo basalith module disable firewall again.`
- Action: `First run sudo ufw allow 80/tcp and sudo ufw allow 6432/tcp, then run sudo basalith module disable firewall again.`

(`disable firewall`, even with `--yes`.) Without the module, Basalith removes
its `basalith` rules; UFW would then close the pooler (and port 80 of the
certificate, and the ports of `BASALITH_FIREWALL_EXTRA_PORTS`). Open them
first with your own rules, as the action says, then run it again.

The same refusal, with the same cause, stops `sudo basalith install` before
step 1 when the `firewall` module goes from on to off (`--without firewall`,
box unchecked in the interface, or `BASALITH_MODULE_FIREWALL="off"` written by
hand), and `sudo basalith upgrade` before any backup; nothing is changed. Only
the command to run again differs:

- Action: `First run sudo ufw allow 6432/tcp, then run sudo basalith install again.`
- Action: `First run sudo ufw allow 6432/tcp, then run sudo basalith upgrade again.`

- Message: `No alert channel is configured.`
- Action: `Run sudo basalith alerts configure telegram (or discord), then run again.`

(`enable alerts`.)

Other answers from the command, which are not errors:

- `Canceled: nothing was changed.`: you did not confirm (or you mistyped `firewall`);
- `Interrupted: run "sudo basalith install" to bring everything back in line with /etc/basalith/basalith.conf.`: Ctrl+C during the change;
- `Another Basalith command (installation, update, uninstall, module, certificate or alerts) is already running`: see "An update fails".

### Adding a domain is refused or fails

`sudo basalith domain set <domain>` gives a domain to a server installed with
its IP address only. It checks the DNS record, does the real port 80 test,
obtains the certificate, and only then installs it: a failure up to that point
changes nothing, and every message that ends with
`The server keeps its IP address: nothing changed.` says so. Once the
certificate is in place, the same command, run again, finishes the change
without asking Let's Encrypt again.

- Message: `"<domain>" is not a valid domain name.`
- Action: `Give the full domain name, for example sudo basalith domain set db.example.com.`

A domain name is made of letters, digits and hyphens, in labels separated by
dots (63 characters at most a label, 253 in all). An internationalized domain
is given in its `xn--` form. Underscores, `*`, quotes and other signs are
refused.

- Message: `This server already has a domain (<domain>). Changing it is not supported.`
- Action: `Keep <domain>, or install Basalith again on a blank server with the new domain.`

The command only adds a domain to a server that has none.

- Message: `The certificate module is off: your certificate is managed outside Basalith.`
- Action: `Adding a domain from Basalith needs the certificate module: sudo basalith module enable certificate.`

- Message: `The DNS record of <domain> is not ready: `
- Action: `Point the A record of <domain> to <address>, then check again.`
- Action: `Point the AAAA record of <domain> to <address>, then check again.`
- Action: `Delete the AAAA record of <domain> (or point it to this server), then check again.`
- Action: `Switch the record to "DNS only" (grey cloud), then check again.`
- Action: `Check the server's connection and the DNS zone, then check again.`
- Action: `Check the DNS zone and the server's connection, then check again.`

The record is compared with the address stored in `BASALITH_PUBLIC_HOST`, not
with the addresses of the network interfaces: behind a NAT, the public address
is on none of them. For example, on a server installed with `203.0.113.10`,
create `A  vps-prod.exemple.fr → 203.0.113.10` at your registrar, wait for it
to propagate, then run the command again. With Cloudflare, the record must be
"DNS only": the proxy would answer in place of the server.

- Message: `Let's Encrypt cannot reach this server on port 80: `
- Message: `The certificate was not obtained: `

Followed by one of the causes of "Port 80" above. The action is the same, with
`try again` in place of `press Enter`, for example
`Open 80/tcp in your hosting provider's firewall, then try again.` or
`Wait about an hour, then try again.`

- Message: `Docker is not responding: `
- Action: `Check Docker (sudo systemctl status docker), then try again.`

- Progress lines printed by `domain set` (not errors):
  `Adding the domain <domain> to this server.`,
  `Certificate: already in place for <domain> (valid until <date>)`,
  `Certificate: Let's Encrypt certificate already obtained, reused`,
  `Certificate: request to Let's Encrypt`,
  `Certificate: installed for <domain> (valid until <date>)` and
  `console restarted: it shows the new address`.
- `Error: could not read <file>: ...` and `Error: domain change is not available`: only for the hidden test options; they do not occur in normal use.
- `cannot put back <file>: <reason>` in `/var/log/basalith/`: the self-signed
  certificate could not be restored after a failure. Check the disk space
  (`df -h /etc`), then run `sudo basalith domain set <domain>` again.

- Message: `The certificate could not be written to /etc/basalith/tls.`
- Action: `Check the disk space (df -h /etc), then try again.`

The self-signed certificate is put back: the server keeps its IP address.

- Message: `The domain is set and its certificate is in place, but PgBouncer did not reload it: `
- Action: `Run sudo basalith cert renew: it redoes the reload without cutting connections.`

basalith.conf already has the domain; PgBouncer still serves the self-signed
certificate until the reload. Applications that use the IP address keep
working; the new URLs that verify the server fail until then. Running
`sudo basalith domain set <domain>` again redoes the reload too.

- Message: `The certificate for <domain> is in place, but basalith.conf could not be written: `
- Action: `Check the disk space (df -h /etc), then run sudo basalith domain set <domain> again: it finishes the change without a new certificate request.`

- Message: `The domain <domain> is written to basalith.conf, but the install state could not be saved: `
- Action: `Run sudo basalith install: it applies the new address. Until then, sudo basalith pool set and sudo basalith module refuse.`

- Message: `The domain is set, but the console did not restart: it still shows the IP address.`
- Action: `Run sudo systemctl restart basalith-console.service.`

The other refusals (`basalith.conf was modified since the last installation.`,
`The last module or settings change did not finish.`, the installation not
finished, the lock held by another command) are those of "A module change is
refused".

Answers that are not errors:

- `The server already uses <domain>.`: the command was run again with the same domain; it only redoes a reload left pending and restarts the console;
- `Applications that verify the server with basalith-server.pem will stop connecting when the certificate changes.`: printed before the checks start. An application that pins the self-signed certificate (`sslmode=verify-full&sslrootcert=basalith-server.pem`, offered by the Connect page on a server without a domain) is refused once PgBouncer serves the Let's Encrypt certificate: give it the new URL right after the change;
- `Interrupted: nothing was changed.`: Ctrl+C during the DNS check, the port 80 test or the certificate request, before anything was written;
- `Interrupted: run "sudo basalith domain set <domain>" again to finish.`: Ctrl+C once the certificate was being installed;
- after a success, `Applications using sslmode=require or sslmode=no-verify keep working (encrypted, not verified).`, `Applications that verify the server with basalith-server.pem stop connecting: give them the new URL.` and `Update DATABASE_URL and DIRECT_URL in each application to verify the server (console, Connect page).`: the old URLs with the IP address and `sslmode=require` keep working; those pinned to `basalith-server.pem` no longer match the served certificate; the new ones, with the domain and `verify-full`, verify the server.

### Adding a domain from the console

The Domain page (sidebar: Server > Domain; its title is "Domain and certificate") does what
`sudo basalith domain set <domain>` does: the console drops a request, and
`basalith-domain-request.service`, as root, runs the same steps under the
common lock. The page shows the same messages and actions as above. Its
progress goes to `sudo journalctl -u basalith-domain-request`. Messages of the
page itself:

- Message: `busy: another Basalith operation (install, update or setting) is running, try again in a few minutes`
- Action: wait for the other operation to finish, then click "Get the certificate" again.

- Message: `Basalith's common lock could not be taken, nothing was done: see "sudo journalctl -u basalith-domain-request"`
- Action: read the log; the lock file is `/var/lib/basalith/upgrade.lock`.

- `sudo basalith domain request` is the command that
  `basalith-domain-request.service` runs; do not run it by hand. Its messages:
  `Error: run the command with sudo: sudo basalith domain request`,
  `Error: console requests are not available` and
  `Error: the result of a request could not be written to <file>` (check the
  disk space and the owner of the folder `/run/basalith/domain`). In the
  journal: `Common lock not taken: <reason>`,
  `Request <id>: too old (more than 2 minutes), ignored`,
  `Request <id>: installer not available: <reason>`,
  `Request <id>: adding the domain <domain>`,
  `Request <id>: the server now uses <domain>` (success),
  `Request <id>: the server now uses <domain>, but the console did not restart`,
  `Error: result of request <id> not written: <reason>` and
  `request unreadable: invalid JSON, unknown field or extra text` (a file put
  in the folder by something other than the console: delete it).

- Message: `Basalith could not add the domain.`
- Action: `Look at sudo journalctl -u basalith-domain-request, then try again.`

An error that is not one of Basalith's own messages: its text goes to the
service's log only, never to the page.

- Message: `The change was interrupted: nothing was changed.`
- Action: `Try again.`

- Message: `The change was interrupted.`
- Action: `Run sudo basalith domain set <domain> to finish it.`

The service was stopped (timeout of 10 minutes, or a restart) while it was
working.

- Message (on a success): `The domain is set. Restart the console to finish: sudo systemctl restart basalith-console`

Everything succeeded (certificate, PgBouncer, basalith.conf) except the
console restart: the console still shows the IP address until it restarts.
The page shows the success with this note; run the command on the server. The
note goes away once the console runs with the domain.

- Message (added to the note above): ` PgBouncer still serves the previous certificate: run sudo basalith cert renew.`

PgBouncer did not reload the new certificate either: `sudo basalith cert renew`
redoes the reload without cutting connections.

- Message: `not a valid domain name: give the full name, for example db.example.com`
- Message: `Give the full domain name, for example db.example.com.`

The name typed in the page is not a domain name (an IP address, a name without
a dot, a URL, a sign other than letters, digits, hyphens and dots).

- Message: `A request is already in progress: wait for its result.`

Only one request at a time; the page follows the one in progress.

- Message: `The change stopped before the end: look at "sudo journalctl -u basalith-domain-request"`

The service stopped without writing its result (stopped by systemd, server
restarted). Read the log, then run `sudo basalith domain set <domain>`: it
finishes the change, or starts it again if nothing was written.

- Message: `No answer from the server: look at "sudo journalctl -u basalith-domain-request"`

The request was not picked up within 2 minutes: `basalith-domain-request.path`
is not running. `sudo basalith doctor` says why (Services line).

- Message (doctor, Console line): `requests folder refused: /run/basalith/domain is not a 1730 root:basalith folder; the Domain page cannot apply anything`
- Action: the one given by doctor (`ls -ld`, delete what is not a folder of root, `sudo systemd-tmpfiles --create /etc/tmpfiles.d/basalith-requests.conf`).

### Alerts are not sent

`sudo basalith alerts test` sends a test message on each configured channel
and writes, per channel, `✓ …: test message sent` or `✗ …: ` followed by the
reason. Neither the token nor the webhook URL appears there, or in the logs:
only the channel and the reason are written.

- `network unreachable`: the server does not get out to Telegram or Discord (outgoing HTTPS blocked, the server's DNS down);
- `timeout exceeded`: no answer within 10 seconds;
- `token or webhook refused (HTTP 401)` (or 403, 404): the bot token is wrong, the bot is not in the chat, or the webhook was deleted. Set it up again: `sudo basalith alerts configure telegram` (or `discord`);
- `too many messages (HTTP 429)`: the channel limits sends; Basalith tries again at the next check (5 minutes);
- `invalid webhook`: the saved URL is not a Discord webhook's; set it up again;
- `HTTP …`: another code returned by the service.

A send that fails is written to the log, with no secret, then tried again at
the next check; it blocks nothing else.

- Message: `No alert channel is configured.`
- Action: `Run "sudo basalith alerts configure telegram" (or discord), then try again.`

- Message: `Unknown channel: choose telegram or discord.`
- Message: `Values are never given as arguments: the command asks for them (one per line on the standard input, without a terminal).`

The token and the URL are typed when the command asks for them, never on the
command line (they would stay in the shell history). Without a terminal:
`printf '%s\n%s\n' "$TOKEN" "$CHAT_ID" | sudo basalith alerts configure telegram`.

- Message: `A value is missing on the standard input: `

Without a terminal, the command reads one value per line: the bot token, then
the chat ID (Telegram); the webhook URL (Discord).

- Message: `the Telegram token must look like 123456789:AAH… (the one @BotFather gives you)`
- Message: `the Telegram chat ID must be a number (for example -1001234567890) or a channel name (@mychannel)`

- Message: `No channel left: disable the module (sudo basalith module disable alerts) or set up a channel.`

You removed the last channel while the `alerts` module is still on: it would
send nothing.

### The provided certificate is not reloaded

After a renewal on your side (certbot…), PgBouncer still serves the old
certificate until Basalith has reloaded the new one.

- `doctor`: `Certificate` · `your certificate was renewed, but PgBouncer still serves the old one`
- Action: `Run sudo basalith cert reload, and add it to the renewal: certbot renew --deploy-hook "basalith cert reload".`

The line to add to the renewal is
`certbot renew --deploy-hook "basalith cert reload"`, or a script
`/etc/letsencrypt/renewal-hooks/deploy/basalith` that runs
`/usr/local/bin/basalith cert reload`.

- `doctor`: `Certificate` · `the provided certificate expires on … (in …)`
- Action: `Renew it (for example sudo certbot renew), then run sudo basalith cert reload.`

`sudo basalith cert reload` can refuse:

- Message: `The certificate module is active: Basalith manages the certificate itself.`
- Action: `To renew it: sudo basalith cert renew --force.`

`cert reload` is only for the provided certificate.

- Message: `The provided certificate could not be copied to `
- Action: `Check the disk space (df -h /etc), then run sudo basalith cert reload again.`

- Message: `The provided certificate is copied, but PgBouncer did not reload it: `
- Action: `Run sudo basalith cert reload again, or run sudo docker restart …: it will read the new certificate.`

A refused certificate leaves the old one in place, and the command exits with
a non-zero code: a certbot hook (`--deploy-hook`) sees it as a failure. The
refusal is also written, timestamped, to the log.

**Another command holds the lock.** `cert reload` waits up to 2 minutes for
another Basalith command (an update, an installation, an installation
interface left open…) to finish. After that, it refuses with the message
"Another Basalith command (installation, update, uninstall, module,
certificate or alerts) is already running…" (see "An update fails"). certbot
does not run its hook again: the new certificate is on disk, but PgBouncer
still serves the old one, and `doctor` says so (`your certificate was
renewed, but PgBouncer still serves the old one`). Once the other command is
finished, run `sudo basalith cert reload` yourself. Without that, the
certificate alert only fires as the old one gets close to expiry.

- Message: `Interrupted: the served certificate may not have been reloaded; run "sudo basalith cert reload" again.`

`cert reload` was stopped (Ctrl+C, or a stop signal from systemd or certbot),
while it waited for the lock or during the reload: run it again.

## After the installation

### The console does not open

The console listens on the server's `127.0.0.1:7400` and is never exposed to
the Internet. From your computer, open an SSH tunnel (the exact command is
shown at the end of the installation):

```sh
ssh -L 7400:127.0.0.1:7400 <user>@<server>
```

then open <http://localhost:7400>. If the server has Tailscale and you chose
`--tailscale`, the Tailscale address is also shown.

- `doctor`: `Console` · `basalith-console.service restarting in a loop (…)`
  or `… restarted during the check (…)`

`doctor` reads the state of the services again 5 s later: a service that
crashes at startup and that systemd restarts ("active" for a few
milliseconds, then "activating") is not counted as healthy. The cause is in
`sudo journalctl -u basalith-console.service -n 50`; often, another program
already holds port 7400 (`sudo ss -ltnp | grep 7400`).

- `doctor`: `Containers` · `basalith-postgres: restarting in a loop (…)` or
  `basalith-postgres: restarted during the check (…)` (the same for `basalith-pgbouncer`)

The same rule applies to containers: Docker restarts a container that stops,
and it can be read as "running" for a moment. `doctor` compares its restart
count and its start time 5 s apart. The cause is in
`sudo docker logs --tail 50 <container>`.

### Forgot the administrator password

```sh
sudo basalith admin reset-password <email>
```

### An update fails

`sudo basalith upgrade` backs up all the databases, then replaces the binary;
if the new version does not start, it goes back to the old one. The log is in
`/var/log/basalith/upgrade.log`. The backups are in the backups folder
(`sudo basalith backup list`).

- Message: `Nothing was changed: first fix … (details: sudo basalith doctor), then run sudo basalith upgrade again.`

Before it touches anything, `upgrade` runs the `doctor` checks. A problem that
is already there (disk almost full, container stopped, unknown open ports…)
would make the update fail after 90 s, after a backup and two restarts for
nothing. Fix it, then run it again. If the fix is precisely in the new
version, run again with `--allow-unhealthy`. What is compared: the failing
items that the check names (a container, a systemd unit, the backup of a
database, the /var/lib disk, so its percentage can drop a little during the
update), and for a check that names none (ports, certificate…), its exact
message. An item that was already failing before the update no longer counts;
any other failing item, or the same message changing, makes it roll back.

- Message: `This server has no domain: Basalith <version> cannot run it. Add a domain first (console, Server > Domain).`

`upgrade` refuses, before any change, to install a version older than the first
one that knows IP mode (`--file` with an old binary, or `--version`) on a server
that runs without a domain: that version would ask Let's Encrypt for an IP
address, or reject the configuration. Add a domain first (console, Server >
Domain, or `sudo basalith domain set vps-prod.exemple.fr`), then run it again.
A server with a domain is not affected. The automatic return to the previous
binary after a failed update is not affected either. A version that cannot be
read (development build) is not checked.

- Message: `Basalith … does not know the modules, and `
- Message: `: it would turn back on everything you disabled (port 80, firewall…). Nothing was changed. First enable these modules again (`

`upgrade` refuses to move to a version that does not know the modules when one
of them is disabled: it would turn back on what you disabled (port 80, the
firewall…). The message names the modules and gives the commands:
`sudo basalith module enable <module>`. Turn them back on, then run it again,
or stay on this version. Alerts do not count in this check (a version without
modules does not have them). If all the other modules are on, going back to an
older version goes through: `upgrade` first removes the units that this
version cannot run (`basalith-collector.service`, `basalith-alerts.service`
and `basalith-alerts.timer`) and says so.

- Message: `Basalith … does not know the modules, and the state of the modules could not be read (`
- Message: `could not be run to find out whether it knows the modules: `

Same refusal when `basalith.conf` is unreadable (fix it: `sudo basalith
doctor`), or when the new binary cannot be tried: `/var/lib/basalith` must
allow running a program (`noexec` option), then run it again. Nothing was
changed.

- Message: `Another Basalith command (installation, update, uninstall, module, certificate or alerts) is already running (lock /var/lib/basalith/upgrade.lock): wait for it to finish, then run again.`

Another command that changes the machine is already running: `install`,
`upgrade`, `uninstall`, `module enable|disable`, `cert renew`, `cert reload`
or `alerts configure|remove`. Wait for it to finish. The lock is released when
the process ends, even if it was killed: there is no file to delete by hand.
`cert reload` (run by the certbot hook) waits up to 2 minutes before it
refuses.

- Timer log: `Run skipped: another Basalith command is running (lock /var/lib/basalith/upgrade.lock); the next timer run will do the work.`

Started by their systemd timer, `cert renew` and the alerts check skip their
turn when the lock is held, with code 0: this is not a failure. Started by
hand, they refuse with the message above.

**Known limit: an installation interface left open holds the lock.**
`sudo basalith install` takes the lock as soon as it starts, before the
questions. As long as its interface stays open (forgotten in `tmux`, for
example), the alerts checks and `cert renew` each skip their runs: no alert
is sent, no renewal is done, and only the line above is written to the log
every 5 minutes (`journalctl -u basalith-alerts.service`). Close the
interface (Ctrl+C) or finish the installation: the next run picks up again.

- Message: `Another alerts check has been running for more than 2 minutes: wait for it to finish, then run again.`

Two alerts checks (the timer and a `sudo basalith alerts check` started by
hand, for example) never read and write the state at the same time; the
second one waits 2 minutes at most.

- Message: `projects.ini is locked by another Basalith command for more than 30 seconds: try again in a moment`

The console (creating or deleting a project) and `install` (step 5) never
change `projects.ini` at the same time: the second one waits 30 seconds at
most. Try again once the other one is finished.

- `doctor` or `status`: `Update` · `interrupted (Basalith … → …): the new binary may be running with the old one's configuration`
- Action: `run "sudo basalith upgrade" again: it first puts Basalith … back in place and reapplies its configuration, then retries the update`
- Message at the next run: `An update to Basalith … did not complete: going back to Basalith ….`

The update was cut between the replacement of the binary and the end of the
return to a consistent state (process killed, machine stopped): the new
binary can be running with the old one's configuration. Run
`sudo basalith upgrade` again. To keep an SSH disconnection from making you
lose the rest on screen, run the update in `tmux` or `screen`.

- `doctor` or `status`: `Update` · `another Basalith command (install, update, uninstall, module, certificate or alerts) is running`

An update (started from another terminal, or still rolling back), or another
Basalith command, holds the lock right now: this is not a failure. The other
lines can fail while it restarts the services. Wait for the end (log:
`/var/log/basalith/upgrade.log`), then run `sudo basalith doctor` again.

- Message: `Checks are still failing after 90 s: …`
  or `Not stable after 90 s: … restarted during the check …`

The new version is in place, but a `doctor` check still fails 90 s later, or
a service keeps restarting (the update is only declared verified after 10 s of
clean readings in which no service restarted): the old version was put back.
The end of the message says which; the detail is in
`/var/log/basalith/upgrade.log`.

- Message: `The configuration is inconsistent: going back to Basalith … failed (…).`

The update failed, then the rollback failed too. The message lists the backups
made just before. Run `sudo basalith doctor` to see what to fix; the detail of
both failures is in `/var/log/basalith/upgrade.log`.

### An old binary put back by hand: `basalith-collector.service` fails

To go back to a version, use `sudo basalith upgrade --version vX.Y.Z
--allow-downgrade`: it removes the new version's units itself. If you copied
by hand a binary from **before the modules** to `/usr/local/bin/basalith`,
these units stay, and `sudo systemctl status basalith-collector` shows
`failed`: the old binary does not know the `collect` command. The unit tries 5
times in 300 s (`StartLimitBurst`), then systemd stops by itself. If the
`alerts` module was on, `basalith-alerts.service` fails too
(`unknown command "alerts"`), and it starts again every 5 minutes: its timer
runs it again endlessly, and no alert is sent. To stop these units and clear
the failure:

```sh
sudo systemctl disable --now basalith-collector
sudo systemctl reset-failed basalith-collector
# Only if the alerts module was on (otherwise these units do not exist,
# and systemctl answers with an error):
sudo systemctl disable --now basalith-alerts.timer
sudo systemctl reset-failed basalith-alerts.service
```

`disable --now` alone is not enough: the units stay `failed` in
`systemctl status` and `systemctl --failed` until `reset-failed`.

These units are installed again and enabled again when you put back a version
that knows the modules. The old binary does not know the modules: its check
before the update refuses a disabled module (for example "the inet basalith
table is missing" without the `firewall` module). Run it again with
`--allow-unhealthy`: `sudo basalith upgrade --allow-unhealthy` (or
`--file <binary> --allow-unhealthy`). The modules keep their state.

### Start over from the beginning

To start again an installation that fails for no explainable reason:
`sudo basalith uninstall --delete-data` resets the machine (all data is
deleted), then `sudo basalith install`.
