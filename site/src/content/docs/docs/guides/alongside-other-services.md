---
title: Alongside other services
description: Run Basalith on a server that already hosts a web server, a firewall or your own certificate.
sidebar:
  order: 11
---

Basalith does not need a server to itself. Each of its components is a **module** you can disable: Basalith then does not set it up, does not touch it, and tells you what you take on in its place. This page shows how to install next to an existing Nginx, keep your own certificate and firewall, and change these choices later. Read [Requirements](/docs/getting-started/requirements/) first.

The core, Postgres and the pooler, is always installed. **Docker is not a module**: if it is missing, the installer installs it; if it is present, it is used as is, its configuration is not changed, and your containers do not block the installation. A Postgres installed with apt, or a system account that already has ID 999, does not block it either. Basalith touches only its own containers, `basalith-postgres` and `basalith-pgbouncer`.

## The modules

| Module | `basalith.conf` key | Default | When disabled, what you do |
|---|---|---|---|
| `certificate` | `BASALITH_MODULE_CERTIFICATE` | on | Get and renew the certificate of the database domain yourself (for example with certbot), and add `basalith cert reload` to its renewal. Basalith never opens port 80. |
| `firewall` | `BASALITH_MODULE_FIREWALL` | on | Open the pooler port and SSH in your own firewall and in your hosting provider's. Basalith sets up and changes no rule. |
| `protection` | `BASALITH_MODULE_PROTECTION` | on | Nothing: the pooler and the cache are no longer protected against repeated password guessing (no fail2ban). |
| `backups` | `BASALITH_MODULE_BACKUPS` | on | Back up yourself, if you want to. `doctor`, `status` and the console show "backups disabled". |
| `console` | `BASALITH_MODULE_CONSOLE` | on | Nothing: there is no web interface, everything goes through the command line. |
| `updates` | `BASALITH_MODULE_UPDATES` | on | Install the security updates yourself (`sudo basalith upgrade`): Basalith only warns. See [Updates](/docs/guides/updates/). |
| `alerts` | `BASALITH_MODULE_ALERTS` | **off** (it needs a channel) | See [Alerts](/docs/guides/alerts/). |

The values are `on` and `off`. Module names and `basalith.conf` keys are English only. The French module names of older versions (`certificat`, `pare-feu`, `sauvegardes`, `alertes`, `mises-a-jour`) are no longer accepted by `module` and `--without`, and a server that still carries the old French keys is refused (see [The server still has French names](/docs/troubleshooting/installation-steps/#the-server-still-has-french-names)).

To see the state of each module and, for the disabled ones, what you have taken on:

```sh
sudo basalith module list
```

`module list` does not need root privileges; the other `module` commands do.

Postgres **always** listens on `127.0.0.1` only, whatever the modules: disabling `firewall` does not expose it.

### Choosing modules at installation

The installation interface lists the seven modules. All are checked except `alerts`, which cannot be checked there and is set up afterward. Without the interface, pass `--without <module>` once per module to disable; it gives the same result.

## Example: an Nginx on 80 and 443

An Nginx already holds ports 80 and 443, and certbot manages the certificate for `db.example.com`. Basalith must neither touch Nginx nor request its own certificate:

```sh
sudo basalith install --without certificate --without firewall \
  --cert /etc/letsencrypt/live/db.example.com/fullchain.pem \
  --key /etc/letsencrypt/live/db.example.com/privkey.pem \
  --domain db.example.com --email you@example.com
```

Before it changes anything, the installer checks the certificate you provide. It refuses, with the cause and the action, if one of these four points fails:

1. the files are readable;
2. the certificate is valid today;
3. it covers the database domain;
4. the key matches it.

The paths must be absolute. Give the full chain (`fullchain.pem`). The files in `/etc/letsencrypt` stay yours: Basalith reads them, and never modifies or deletes them, uninstalling included.

Here, nothing listens on 80 or 443 for Basalith: Nginx keeps them. The pooler listens on its own port, 6432 by default, which you open in your firewall and in your hosting provider's.

If the installer refuses the certificate, see [Provided certificate](/docs/troubleshooting/before-installation/#provided-certificate).

## Reloading the certificate after each renewal

PgBouncer reads a **copy** of your certificate. When certbot renews yours, tell Basalith, otherwise the pooler keeps serving the old one:

```sh
sudo basalith cert reload
```

The command runs the four checks again, copies the certificate to where PgBouncer reads it, then makes PgBouncer reload it **without cutting connections**. If a check fails, it keeps the old certificate, exits with a non-zero code and writes the refusal to the log.

Make it automatic by adding it to certbot's renewal:

```sh
certbot renew --deploy-hook "basalith cert reload"
```

Or, if you prefer a script, create `/etc/letsencrypt/renewal-hooks/deploy/basalith`, executable, that runs `/usr/local/bin/basalith cert reload`.

The installer prints these lines at the end, and `sudo basalith doctor` reports a certificate that was renewed but not yet reloaded. If the reload fails, see [The provided certificate is not reloaded](/docs/troubleshooting/after-installation/#the-provided-certificate-is-not-reloaded).

## The firewall: UFW, and the extra ports to open

The `firewall` module works in one of two modes, depending on whether UFW is active.

### When UFW is active

Basalith adds its rules to UFW instead of setting up its own nftables table. **Each rule it adds carries the comment `basalith`** (for example `ufw allow 6432/tcp comment basalith`), and Basalith removes only those. A rule you set up yourself, such as `allow 80/tcp`, is never touched, even if it is identical. To see the rules:

```sh
sudo ufw status numbered
```

With UFW, Basalith only adds its own openings and closes nothing: your other ports stay as your UFW rules say. No question is asked about listening ports, and nothing is kept open for you. The installer and `module enable firewall` say so in one line:

```text
UFW is active: your other ports stay managed by your UFW rules.
```

A `DENY` or `REJECT` rule of yours placed before Basalith's wins: the firewall step reports it (see [Step 2: Firewall](/docs/troubleshooting/installation-steps/#step-2-firewall)).

### When UFW is not active (nftables)

With nftables and the `firewall` module on, everything that is not open is closed. So that this does not cut your running services, **Basalith keeps open every port that is already listening** when its table starts filtering for the first time. That covers a first installation, an installation that was interrupted and resumed, `module enable firewall`, a module turned off then on again, and UFW turned off since the installation. Both TCP and UDP ports count, on any address that is not `127.0.0.1`: public, wildcard or private. The ports Basalith already opens (SSH, pooler, cache, port 80 with the `certificate` module and a domain, Tailscale's UDP port 41641 when Tailscale runs), the DHCP client ports, mDNS (5353/udp) and LLMNR (5355), and the ports published by Docker are left out; Postgres and the console are never opened.

The installer shows what it keeps and lets you close some:

```text
These ports stay open: 443/tcp (nginx), 5000/tcp (app), 51820/udp
Type the ports to close (for example 8080/tcp 51820/udp), or press Enter to keep them all:
```

In the installation interface, the same list is a checklist: uncheck a port to close it. `--yes` keeps them all. The kept ports are written to `BASALITH_FIREWALL_EXTRA_PORTS` (TCP) and the same list with `/udp` for UDP:

```sh
BASALITH_FIREWALL_EXTRA_PORTS=443,8080,51820/udp
```

You can also write it yourself, or pass `--open-ports 443,8080`. `/tcp` is accepted and not written back. The Postgres and console ports are refused in this list.

**An update never opens a port.** When Basalith was already filtering and its table was only flushed (for example by another tool), it loads back the lists it saved and adds nothing.

:::caution[Rolling back to v0.2.0]
A v0.2.0 binary does not know UDP: it refuses a `/udp` entry in `BASALITH_FIREWALL_EXTRA_PORTS`. If a UDP port is saved and you put v0.2.0 back, the check fails until you remove that entry from the file.

An update keeps open the UDP ports already listening, so it can save a `/udp` entry by itself. If that update fails, its automatic rollback to v0.2.0 fails too: remove the `/udp` entries from `BASALITH_FIREWALL_EXTRA_PORTS` in `/etc/basalith/basalith.conf`, then run `sudo basalith install`.
:::

#### Containers and VPN peers

Traffic that comes in through `wg*` (WireGuard), `tailscale0`, `docker0` and `br-*` (Docker networks) is always accepted. Your containers and your VPN peers reach every port of the server, including a service that listens only on a private address. The limit on new connections to the cache port still applies to them. This does not apply with UFW: Basalith then only adds its own `basalith` rules.

A port published by one of your Docker containers is not filtered by Basalith's table, in either direction: it stays reachable from outside as Docker set it up. To keep it local, publish it on `127.0.0.1`.

### See, open and close ports

```sh
sudo basalith firewall
```

lists three groups: the ports open to the outside (with who opened them: SSH, Basalith, kept open, your UFW rule), the ports published by Docker, and the ports that listen but are blocked by the firewall. Under each port is the command that changes it. The lists show what is loaded, not only what is configured: if Basalith's table is not loaded (nftables emptied it and the reload failed), nothing is filtered, every listening port is shown as open, and a note gives `sudo systemctl restart basalith-firewall.service` to load it. To change one:

```sh
sudo basalith firewall open 8080/tcp
sudo basalith firewall close 51820/udp
```

Without `/tcp` or `/udp`, TCP is meant. The rules are reloaded with a safety net: if SSH no longer answers within 2 minutes, they go back to what they were. The commands refuse in these cases:

- the Postgres port or the console port (`open`): `… is the Postgres port: Postgres is never opened to the Internet.` and `… is the console port: the console is never opened to the Internet.`
- an SSH port sshd uses now (`close`): `… is an SSH port in use: closing it would cut your access.`
- a saved SSH port while the SSH ports cannot be detected (`close`): `… may be your SSH port: the SSH ports could not be detected, so it stays open.`
- a port Basalith itself uses (`close`): `Basalith uses ….`
- the `firewall` module is off: `The firewall is managed outside Basalith. To let Basalith manage it: sudo basalith module enable firewall`
- the table is not loaded: `The Basalith firewall is not loaded: loading it now would close the services already running.` Run `sudo basalith install` first, it keeps every open port.

With UFW active, `open` and `close` add or remove Basalith's own UFW rule (commented `basalith`) and nothing else. An SSH port that UFW blocks is not opened by Basalith: the command says `… is an SSH port: in UFW mode, SSH stays with your UFW rules.` and gives `sudo ufw allow <port>/tcp`. If one of your own `DENY` or `REJECT` rules comes first, it wins: Basalith records the port and tells you it stays closed.

The console shows the same three groups on its **Ports** page, read only. See [The console](/docs/guides/console/#the-ports-page).

### When you change the SSH port

If you change the port in sshd's configuration, Basalith adds the new port to the firewall within a few seconds, before you restart sshd. A path unit watches the configuration and runs `sudo basalith firewall refresh`. On servers where `ssh.socket` listens (Ubuntu), the drop-in files and the generated socket files are read too. So `sed … && systemctl restart ssh` in one go is safe: your open sessions survive, and the new port follows within about 3 seconds.

The old port is **never removed automatically**. It stays open and is listed as `SSH, no longer used by sshd`, with the command to close it (`sudo basalith firewall close 22`). Closing a port sshd still uses is refused.

### When nftables restarts

`systemctl restart nftables`, `reload`, or a stop then start empties every rule, Basalith's table included. A unit (`basalith-firewall-nftables.service`) loads Basalith's table back right after, and at boot after nftables.

## Changing state or port after installation

### Enable or disable a module

```sh
sudo basalith module list
sudo basalith module disable firewall
sudo basalith module enable firewall
sudo basalith module disable certificate --cert /etc/letsencrypt/live/db.example.com/fullchain.pem --key /etc/letsencrypt/live/db.example.com/privkey.pem
sudo basalith module enable certificate
```

The command checks the prerequisites (the provided certificate is valid, port 80 is free and reachable, SSH is detected, and so on), shows what it is going to do, then asks for confirmation. `--yes` skips the confirmation, except for disabling `firewall`: on a terminal, you confirm it by typing its name, even with `--yes`.

Only the steps of that module are redone. The apps stay connected: PgBouncer is reloaded, not restarted. Running the same command again changes nothing and says so. If the command refuses, see [A module change is refused](/docs/troubleshooting/after-installation/#a-module-change-is-refused).

:::caution[Disabling the firewall with UFW active]
Disabling `firewall` removes the `basalith` UFW rules, so UFW would immediately close the pooler (and port 80 of the certificate, and the extra ports you added). The command therefore refuses, even with `--yes`, as long as none of your own UFW rules opens these ports, and gives you the command to run first, for example `sudo ufw allow 6432/tcp`.

The same refusal stops `install` (`--without firewall`, box unchecked, or `BASALITH_MODULE_FIREWALL="off"` written by hand) and `upgrade` when the module goes from on to off, before any change.
:::

### Change a setting in basalith.conf

For a setting in `/etc/basalith/basalith.conf` (a port, the list of open ports, a module), edit the file, then run:

```sh
sudo basalith install
```

It brings the machine back in line with the file. An invalid value is refused with a clear message before any change (see [basalith.conf is invalid](/docs/troubleshooting/after-installation/#basalithconf-is-invalid)).

When the Let's Encrypt certificate in place covers the domain for more than 30 days, the port 80 check is not redone (`skipped: certificate valid until …`): a setting applies even if Let's Encrypt is unreachable.

The `install` options `--pooler-port`, `--postgres-port`, `--console-port` and `--open-ports` write their value to the file and override the old one, saying so.

### Changing a port

**Changing the pooler port changes the applications' URLs** (`DATABASE_URL` and `DIRECT_URL`). The installer says so before it applies the change, whether you used `--pooler-port` or edited `basalith.conf` by hand, and the console shows the new URLs to copy into your applications. Open the new pooler port at your hosting provider too.

Changing the Postgres port restarts Postgres: connections are refused for a few seconds.

### One command at a time

The commands that change the machine take the same lock: `install`, `upgrade`, `uninstall`, `module`, `cert renew`, `cert reload`, `alerts configure` and `alerts remove`. Only one runs at a time; the others refuse. Runs started by a timer (`cert renew`, the alerts check) skip their turn when the lock is held. `cert reload`, run by certbot, waits up to 2 minutes.

## Uninstalling, with these modules

`sudo basalith uninstall` removes only what Basalith set up. It never removes the certificate you provide, your firewall rules, Docker or your containers. See [Uninstall](/docs/guides/uninstall/) for the options.

**A Basalith folder that is a symbolic link** (for example `/var/lib/basalith` pointing to another disk) is walked only if Basalith can prove that its target is dedicated to it: the name of the target folder contains "basalith", and it is neither `/` nor a system folder. Otherwise **nothing is deleted in the target**, the link itself is removed, and the command says so at the end:

```text
… is a link to …: nothing was deleted there. Delete what belongs to Basalith yourself.
```

With `--keep-data`, a link behind which the kept data lives is **kept** with it ("kept, with your data"). The same goes when the target contains your certificate or your key: its other files are never deleted.

## If something fails

The installer's messages, with their causes and actions, are in [Troubleshooting](/docs/troubleshooting/).
