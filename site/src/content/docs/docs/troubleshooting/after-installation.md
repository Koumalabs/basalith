---
title: After installation
description: The messages of doctor, of settings and module changes, of adding a domain, of alerts, of a provided certificate, of the console and of updates, and how to fix each one.
sidebar:
  order: 4
---

These messages appear once Basalith is installed: in `sudo basalith doctor` and at the end of the installation, when you change a setting or a module, add a domain, set up alerts, reload your own certificate, open the console or update. How to read these messages: [Troubleshooting](/docs/troubleshooting/).

## Checks of basalith doctor and of the end of the installation

`sudo basalith doctor` checks the whole installation again and tells you what to fix. Its lines show the name of the check, then the detail (for example `Certificate` then `expired since …`).

### Certificate

#### The certificate is unreadable, expired or was not renewed

> Detail: certificate unreadable in …\
> Detail: expired since …\
> Detail: …: the automatic renewal did not work\
> Action: Run sudo basalith cert renew --force.

**Why.** The Let's Encrypt certificate managed by Basalith cannot be read, has expired, or the automatic renewal failed.

**What to do.** Run `sudo basalith cert renew --force`. `--force` always requests a new certificate, and Let's Encrypt limits repeated requests: do not run it several times in a row. If the renewal fails, the cause is one of the [Port 80](/docs/troubleshooting/before-installation/#port-80) causes.

#### PgBouncer reloaded the certificate that was already renewed

```text
PgBouncer reloaded the certificate that was already renewed, valid until …
```

`cert renew` prints this line after a check mark.

**Why.** Not an error. An earlier renewal had written the new certificate, but PgBouncer had not reloaded it. This run only redid the reload. Until then, the certificate alert follows the certificate PgBouncer really serves.

**What to do.** Nothing.

#### The certificate was renewed, but PgBouncer still serves the old one

```text
cert renew: The certificate is renewed, but PgBouncer did not reload it: …
doctor: Certificate · the certificate was renewed, but PgBouncer still serves the old one
Action: Run sudo basalith cert renew: it redoes the reload without cutting connections.
```

**Why.** The new certificate is on disk, but PgBouncer did not take it.

**What to do.** Run `sudo basalith cert renew`. It only redoes the reload (no new request to Let's Encrypt) and cuts nothing. **Do not run `docker restart basalith-pgbouncer`**: it cuts the connections in progress. `cert reload` is only for a provided certificate (see [The provided certificate is not reloaded](#the-provided-certificate-is-not-reloaded)).

#### The certificate was renewed, but the cache still serves the old one

```text
cert renew: The certificate is renewed, but the cache (Valkey) did not reload it: …
Action: Run sudo basalith cert renew: it redoes the reload without cutting connections.
```

**Why.** With the `cache` module on, Valkey serves the same certificate as PgBouncer. The new certificate is on disk and PgBouncer took it, but Valkey did not answer the reload.

**What to do.** Run `sudo basalith cert renew`. It redoes both reloads (no new request to Let's Encrypt) and cuts nothing. If it fails again, read `sudo docker logs basalith-valkey`.

### Server without a domain

#### Domain: none

```text
doctor: Domain · none: connections are encrypted, but applications cannot verify this server
Action: Add a domain: console, Server > Domain, or sudo basalith domain set <domain>.
```

`status` shows it as `Domain  none (connections encrypted, server not verified)`.

**Why.** A note, not an error: the server was installed with its IP address only. It never fails `doctor`, never blocks an update and never sends an alert. On such a server, `doctor` checks the address (`Address`) instead of the DNS record.

**What to do.** Nothing, or [add a domain](/docs/guides/add-a-domain/).

#### PgBouncer serves another certificate (self-signed)

```text
doctor: TLS · PgBouncer serves another certificate than /etc/basalith/tls/fullchain.pem
doctor: Certificate · the certificate was renewed, but PgBouncer still serves the old one
Action: Run sudo basalith cert renew.
```

**Why.** The self-signed certificate on disk is not the one PgBouncer serves: a regenerated certificate whose reload did not happen.

**What to do.** Run `sudo basalith cert renew`. It redoes the reload without cutting connections and never calls Let's Encrypt. `cert reload` refuses while the `certificate` module is on.

#### PgBouncer serves another certificate (domain set did not finish)

```text
doctor: TLS · PgBouncer serves another certificate than /etc/basalith/tls/fullchain.pem
Action: Run sudo basalith domain set … again to finish.
Action: Run sudo basalith domain set <domain> again, with the same domain as before, to finish.
```

**Why.** `sudo basalith domain set` stopped after it installed the Let's Encrypt certificate and before it wrote the domain to `basalith.conf`. The server is still in IP mode, so `cert renew` does nothing here. The domain is read from the certificate on disk; when it cannot be, the action asks for the domain you gave the first time. In this state, the same action replaces `cert renew` for `Certificate · the certificate was renewed, but PgBouncer still serves the old one`.

**What to do.** Run the same `domain set` command again, with the same domain. It finishes the change without a new certificate request.

### Pooler port

#### The pooler does not answer the TLS request

```text
Detail: TLS request refused by …
Detail: … does not answer the TLS request: …
Detail: cannot connect to …
Action: Check that port … is open at your host and that PgBouncer is running (sudo docker ps).
```

**Why.** The pooler port (6432 by default) is closed somewhere, or PgBouncer is stopped.

**What to do.** Open the pooler port **in your hosting provider's firewall**, like port 80, and check that PgBouncer runs (`sudo docker ps`).

#### The pooler is not answering, maybe because it is changing port

```text
The pooler is not answering, maybe because it is changing port: try again in a few seconds. If it lasts, run "sudo basalith doctor".
```

The console shows this message (code `pooler_unavailable`, status 503).

**Why.** A known limit. While the pooler port changes (`BASALITH_POOLER_PORT` edited, then `sudo basalith install`), creating a project fails, in the console as on the command line, from step 1 (the admin connection is rewritten to the new port) until PgBouncer restarts at step 5. PgBouncer waits for its connected clients before it stops, so allow about 10 seconds. The failure is clean: no database, role or alias is left behind. The message also appears when PgBouncer is stopped.

**What to do.** Try again once `install` is finished. If it lasts, `sudo basalith doctor` tells you why (`sudo docker ps`).

### Other ports and SSH in the firewall

`sudo basalith doctor` has an `Other ports` line and an `SSH in the firewall` line. `Other ports` never blocks an update; `SSH in the firewall` does.

#### A port is blocked by the firewall

```text
doctor: Other ports · 8080/tcp (node): blocked by the firewall
Action: To let it in from outside, run sudo basalith firewall open 8080/tcp.
```

**Why.** A program listens on this port, but Basalith's firewall (or UFW) does not let it in from the Internet. It may be what you want.

**What to do.** If it must be reachable, run the command from the action. Otherwise nothing: the port stays closed. `sudo basalith firewall` lists every blocked port.

#### A port is published by Docker

```text
doctor: Other ports · 5432/tcp (docker-proxy): published by Docker, reachable from outside, not filtered by Basalith
Action: A port Docker publishes is reachable from outside: publish it on 127.0.0.1 if it must stay local.
```

**Why.** Docker opens its published ports itself, ahead of Basalith's table. Basalith does not filter them, and neither does UFW.

**What to do.** Publish the container's port on `127.0.0.1` (`-p 127.0.0.1:5432:5432`) if it must stay local.

#### With the firewall module off

```text
doctor: Other ports · 9000/tcp (node): not filtered by Basalith
Action: Find the program with sudo ss -ltnup. If you do not need it reachable from the Internet, close its port in your firewall: the Basalith firewall module is off.
```

**Why.** The `firewall` module is off: Basalith filters nothing and tells you about listening ports it does not know. The program is yours: Basalith never asks you to stop it.

#### SSH is not let in

```text
doctor: SSH in the firewall · sshd listens on 2222, which the firewall does not let in
Action: Run sudo basalith firewall refresh.
```

**Why.** sshd listens on a port that Basalith's table does not open, for example after a change of the SSH port while the watch was not running. A new connection on that port would be refused.

**What to do.** Run `sudo basalith firewall refresh`. It prints `SSH port 2222 added to the firewall.` An old SSH port that sshd no longer uses is not removed: close it with `sudo basalith firewall close <port>` once you are sure.

### Cache

With the `cache` module on, `sudo basalith doctor` has a `Cache` line. It makes a TLS handshake with Valkey on the public address, like an app would, looks for a Valkey that listens without TLS, and asks Valkey through its admin socket whether it is safe (the `default` user off, `basalith-admin` present, memory limited). When everything is right, it reads for example `Valkey 9 on port 6380 · default user off, memory limited, no port in clear`.

#### Valkey answers without TLS

```text
doctor: Cache · Valkey answers without TLS on <address>:6380
Action: Run sudo basalith install again: it rewrites /etc/basalith/valkey/valkey.conf (tls-port 6380) and restarts Valkey.
doctor: Cache · Valkey listens without TLS on <address>
Action: Run sudo basalith install again: it rewrites /etc/basalith/valkey/valkey.conf (port 0) and restarts Valkey.
```

**Why.** The cache port answers in clear, or Valkey listens on a plain port. The configuration was edited by hand, or the container was recreated with other options. Nothing should ever be readable without TLS.

**What to do.** Run `sudo basalith install` again, as the action says. It rewrites the configuration and restarts Valkey.

#### The TLS handshake with the cache fails

```text
doctor: Cache · cannot connect to <address>:6380: …
Action: Check that port 6380 is open at your host and that Valkey is running (sudo docker ps).
doctor: Cache · TLS handshake with <address>:6380 refused: …
Action: If the certificate is the cause, run sudo basalith cert renew --force; otherwise look at sudo docker logs --tail 50 basalith-valkey.
doctor: Cache · certificate unreadable in /etc/basalith/tls/fullchain.pem
```

**Why.** The first line: nothing answers on the cache port (Valkey is stopped, the firewall of your host blocks the port, or the address is wrong). The second: Valkey answers but the certificate it serves is refused (expired, or not valid for the domain). The third: the certificate file on the server cannot be read or parsed.

**What to do.** Follow the action. For a stopped container, `sudo docker logs basalith-valkey` gives the cause; an alert also tells you when the service stops.

#### Valkey serves another certificate

```text
doctor: Cache · Valkey serves another certificate than /etc/basalith/tls/fullchain.pem
Action: Run sudo basalith cert reload: Valkey reads the certificate again.
```

**Why.** Without a domain, doctor compares the certificate Valkey serves with the one on disk. They differ: the certificate changed on disk and Valkey did not read it again.

**What to do.** Run `sudo basalith cert reload`. In applications, update `REDIS_CA` if the certificate is self-signed and has changed.

#### Valkey is not safe, or cannot be checked

```text
doctor: Cache · Valkey maxmemory is 0: the cache could use all the server's memory
doctor: Cache · cannot check Valkey through its admin socket: …
Action: Look at sudo docker logs --tail 50 basalith-valkey, then run sudo basalith install again.
```

**Why.** The first line: no memory limit, so the cache could take the RAM Postgres needs. Another message names the unsafe point (the `default` user is on, `basalith-admin` is missing). The second: the admin socket (`/run/basalith/valkey/valkey.sock`) does not answer or refuses the password.

**What to do.** Run `sudo basalith install` again: it puts the limit, the `default` user and `basalith-admin` back, and keeps the cache accesses. If the socket does not answer, read the container's log first.

## Settings and modules

### basalith.conf is invalid

```text
Message: basalith.conf is invalid: …
Action: Fix /etc/basalith/basalith.conf, then run sudo basalith install again.
```

**Why.** Every command that reads the file refuses it before changing anything. The causes are gathered and separated by `; `:

- `BASALITH_CONSOLE_PORT must be an integer between 1 and 65535` (the same for `BASALITH_POOLER_PORT` and `BASALITH_POSTGRES_PORT`): a port out of range, or not a number;
- `… and … are both …: each component needs its own port`: two components (Postgres, pooler, console) on the same port;
- `… is 80, which the certificate module uses for Let's Encrypt: choose another port or disable the certificate module`;
- `BASALITH_POOLER_PORT is 443, reserved: choose another port`;
- `the certificate module is disabled: BASALITH_TLS_CERT_FILE and BASALITH_TLS_KEY_FILE must give the full certificate (chain included) and its key`;
- `BASALITH_TLS_CERT_FILE must be an absolute path` (the same for `BASALITH_TLS_KEY_FILE`);
- `BASALITH_FIREWALL_EXTRA_PORTS must be a list of ports between 1 and 65535, separated by commas`;
- `BASALITH_FIREWALL_EXTRA_PORTS contains …, the Postgres port: Postgres is never opened to the Internet`;
- `BASALITH_FIREWALL_EXTRA_PORTS contains …, the console port: the console is never opened to the Internet`;
- `unknown module: … (modules: …)`: a `BASALITH_MODULE_…` key that Basalith does not know (the message lists the known modules);
- `… must be on or off`: a module or `BASALITH_CONSOLE_TAILSCALE` with another value.

The messages name the key at fault and never quote a secret.

**What to do.** Fix the file, then run `sudo basalith install`: it applies to the machine what the file says. As long as the file was changed without being applied, `sudo basalith module list` warns:

```text
basalith.conf changed since the last install: run "sudo basalith install" to apply it.
```

### A module change is refused

`sudo basalith module enable <module>` and `sudo basalith module disable <module>` check everything before they change anything: a refusal changes nothing. See [Changing state or port after installation](/docs/guides/alongside-other-services/#changing-state-or-port-after-installation).

#### basalith.conf was modified since the last installation

```text
Message: basalith.conf was modified since the last installation.
Message: The last module or settings change did not finish.
Action: First run sudo basalith install again to apply it, then run this command again.
```

**Why.** The steps of a single module are only replayed on a machine that matches the file; otherwise the rest would be applied halfway.

**What to do.** Run `sudo basalith install`, then the `module` command again.

#### This change would make basalith.conf invalid

> Message: This change would make basalith.conf invalid: …\
> Action: Fix the setting in question in /etc/basalith/basalith.conf, apply it with sudo basalith install, then run this command again.

**Why.** The cause is one of those listed in [basalith.conf is invalid](#basalithconf-is-invalid).

**What to do.** Fix the setting, apply it with `sudo basalith install`, then run the command again.

#### Without the certificate module, you must provide a certificate

```text
Message: Without the certificate module, Basalith serves your own certificate: you must provide it, with its key.
Action: Run again with --cert (full certificate, chain included) and --key, for example: sudo basalith module disable certificate --cert /etc/letsencrypt/live/db.example.com/fullchain.pem --key /etc/letsencrypt/live/db.example.com/privkey.pem
```

**Why.** You ran `module disable certificate` without `--cert` and `--key`.

**What to do.** Run it again with both. The certificate is then checked as in [Provided certificate](/docs/troubleshooting/before-installation/#provided-certificate).

#### A program is listening on 80: Let's Encrypt needs it

```text
Message: … is listening on 80, wanted by Let's Encrypt (certificate module).
Action: Let's Encrypt needs port 80 for the certificate: to keep your program on it, leave the certificate module off; Basalith goes on serving your own certificate (--cert, --key).
```

**Why.** You ran `module enable certificate` on a server with a domain, and a program, often an Nginx, holds port 80. On a server without a domain, the module makes a self-signed certificate: port 80 is not used and this refusal never happens.

**What to do.** Nothing, if your program must keep port 80: the module stays off and Basalith goes on serving the certificate you provide. Basalith never asks you to stop your program.

#### Let's Encrypt cannot reach this server on port 80 (module)

```text
Message: Let's Encrypt cannot reach this server on port 80: …
Message: … The certificate module stays disabled: nothing changed.
```

**Why.** You ran `module enable certificate`. Port 80 was opened for the test, then everything was put back as before.

**What to do.** Open port 80 at your hosting provider (see [Port 80](/docs/troubleshooting/before-installation/#port-80)), then run the command again.

#### The old setting could not be put back in place

```text
Message: … The old setting could not be put back in place: …
Action: Run sudo basalith install again to bring the machine back in line with /etc/basalith/basalith.conf.
```

**Why.** The change failed, then its cancellation failed too.

**What to do.** Run `sudo basalith install`. The file says what is wanted, and `install` puts the machine back in line with it.

#### The SSH ports of this server cannot be found

```text
Message: The SSH ports of this server cannot be found: the Basalith firewall could cut SSH.
Action: Check that sshd is running (sudo systemctl status ssh) and that sudo sshd -T gives its port, then run again.
```

**Why.** You ran `module enable firewall`. Basalith refuses to put a firewall in place without knowing the SSH port.

**What to do.** Check that `sshd` runs and that `sudo sshd -T` gives its port.

#### UFW is active and none of your UFW rules opens the port

```text
Message: UFW is active and none of your UFW rules opens port 6432: without the firewall module, Basalith removes its rules and UFW would close it right away.
Message: UFW is active and none of your UFW rules opens ports 80, 6432: without the firewall module, Basalith removes its rules and UFW would close them right away.
Action: First run sudo ufw allow 6432/tcp, then run sudo basalith module disable firewall again.
Action: First run sudo ufw allow 80/tcp and sudo ufw allow 6432/tcp, then run sudo basalith module disable firewall again.
```

**Why.** You ran `module disable firewall`; this refusal holds even with `--yes`. Without the module, Basalith removes its `basalith` rules, and UFW would then close the pooler (and port 80 of the certificate, and the ports of `BASALITH_FIREWALL_EXTRA_PORTS`).

**What to do.** Open these ports first with your own UFW rules, as the action says, then run the command again.

The same refusal, with the same cause, stops `sudo basalith install` before step 1 when the `firewall` module goes from on to off (`--without firewall`, box unchecked in the interface, or `BASALITH_MODULE_FIREWALL="off"` written by hand), and `sudo basalith upgrade` before any backup. Nothing is changed. Only the command to run again differs:

```text
Action: First run sudo ufw allow 6432/tcp, then run sudo basalith install again.
Action: First run sudo ufw allow 6432/tcp, then run sudo basalith upgrade again.
```

#### A program is listening on the cache port (module)

```text
Message: … is listening on 6380: the cache needs this port.
Action: To keep it, choose another port for the cache (BASALITH_CACHE_PORT in /etc/basalith/basalith.conf) and apply it with sudo basalith install, then run sudo basalith module enable cache again.
```

**Why.** You ran `module enable cache`, and another program, often a Redis or a Valkey of your own, holds the cache port.

**What to do.** Choose another port for the cache and apply it, then run the command again. Your program keeps its port.

#### Disabling the cache must be confirmed

```text
Message: Disabling the cache deletes Valkey and every cache user: it must be confirmed.
Action: Run sudo basalith module disable cache again and type "remove cache" when asked.
```

**Why.** `module disable cache` removes the Valkey container and every cache user: the applications lose their cache and their `REDIS_URL` stops working. It is typed in full, like disabling the firewall. In a script (no terminal), `--yes` confirms.

**What to do.** Run the command again and type `remove cache`.

#### Valkey could not be removed

```text
Message: The Valkey container could not be removed: … The cache module stays enabled.
Action: Check Docker (sudo systemctl status docker), then run sudo basalith module disable cache again.
Message: Valkey is removed, but its users could not be deleted (/var/lib/basalith/valkey-acl): … The cache module stays enabled.
Action: Check the disk and the permissions of /var/lib/basalith/valkey-acl, then run sudo basalith module disable cache again.
Message: Valkey is removed, but its configuration could not be deleted (/etc/basalith/valkey): … The cache module stays enabled.
Action: Check the disk and the permissions of /etc/basalith/valkey, then run sudo basalith module disable cache again.
Message: Valkey is removed, but its socket could not be deleted (/run/basalith/valkey/valkey.sock): … The cache module stays enabled.
Action: Check the permissions of /run/basalith/valkey, then run sudo basalith module disable cache again.
Message: Valkey is removed, but its admin password could not be deleted from /etc/basalith/basalith.conf: … The cache module stays enabled.
Action: Check the disk space (df -h /etc), then run sudo basalith module disable cache again.
```

**Why.** You ran `module disable cache`. Docker refused to remove the container, or what Valkey leaves behind (its users, its configuration, its socket, its admin password in `basalith.conf`) could not be deleted. The module is put back on, so nothing is left half done.

**What to do.** Fix the cause the action names, then run `sudo basalith module disable cache` again: it removes what is left.

#### The cache cannot be turned off from install

```text
Message: The cache module would go from on to off: install does not remove Valkey and its users, which would stay reachable.
Action: Run the command again without --without cache (or with the cache box checked). To remove the cache, run sudo basalith module disable cache, which asks for confirmation.
```

When `basalith.conf` was edited by hand (the module set to `off`, or the line removed), the action is instead:

```text
Action: Put BASALITH_MODULE_CACHE="on" back in /etc/basalith/basalith.conf (or check the cache box again), then run sudo basalith module disable cache, which asks for confirmation and removes Valkey and its users. To keep the cache, just run sudo basalith install again with the module on.
```

**Why.** `sudo basalith install` (with `--without cache`, the box unchecked in the interface, or `BASALITH_MODULE_CACHE` removed by hand) or `sudo basalith upgrade` would turn the `cache` module off. Without the module, install does not touch Valkey: it would keep running, with every cache user still valid. Removing them is confirmed only by `module disable cache`. Nothing was changed. After `sudo basalith upgrade`, the action names `sudo basalith upgrade` instead.

The first action appears when `basalith.conf` still has the module on: only `--without cache` or the unchecked box turns it off, so there is nothing to put back. The second appears when the file itself turns it off.

**What to do.** Run the command again without `--without cache` (or with the box checked), or put the module back on in `basalith.conf` if you edited it. To remove the cache, run `sudo basalith module disable cache`.

#### No alert channel is configured (module)

```text
Message: No alert channel is configured.
Action: Run sudo basalith alerts configure telegram (or discord), then run again.
```

**Why.** You ran `module enable alerts` without a channel.

**What to do.** Set up a channel first (see [Alerts](/docs/guides/alerts/)).

#### Answers that are not errors

- `Canceled: nothing was changed.`: you did not confirm, or you mistyped `firewall` (or `remove cache`).
- `Interrupted: run "sudo basalith install" to bring everything back in line with /etc/basalith/basalith.conf.`: you pressed Ctrl+C during the change. Run `sudo basalith install`.
- `Another Basalith command (installation, update, uninstall, module, certificate or alerts) is already running`: see [Another Basalith command is already running](#another-basalith-command-is-already-running).

### Adding a domain is refused or fails

`sudo basalith domain set <domain>` gives a domain to a server installed with its IP address only. It checks the DNS record, runs the real port 80 test, obtains the certificate, and only then installs it. A failure up to that point changes nothing, and every message that ends with `The server keeps its IP address: nothing changed.` says so. Once the certificate is in place, the same command, run again, finishes the change without asking Let's Encrypt again. See [Add a domain](/docs/guides/add-a-domain/).

#### Not a valid domain name

```text
Message: "<domain>" is not a valid domain name.
Action: Give the full domain name, for example sudo basalith domain set db.example.com.
```

**Why.** A domain name is made of letters, digits and hyphens, in labels separated by dots (63 characters at most per label, 253 in all). Underscores, `*`, quotes and other signs are refused.

**What to do.** Give the full name. Give an internationalized domain in its `xn--` form.

#### This server already has a domain

```text
Message: This server already has a domain (<domain>). Changing it is not supported.
Action: Keep <domain>, or install Basalith again on a blank server with the new domain.
```

**Why.** The command only adds a domain to a server that has none.

**What to do.** Keep the domain, or install Basalith again on a blank server.

#### The certificate module is off

```text
Message: The certificate module is off: your certificate is managed outside Basalith.
Action: Adding a domain from Basalith needs the certificate module: sudo basalith module enable certificate.
```

**Why.** Basalith needs its `certificate` module to obtain the certificate for the new domain.

**What to do.** Turn the module on with `sudo basalith module enable certificate`.

#### The DNS record is not ready

```text
Message: The DNS record of <domain> is not ready: …
Action: Point the A record of <domain> to <address>, then check again.
Action: Point the AAAA record of <domain> to <address>, then check again.
Action: Delete the AAAA record of <domain> (or point it to this server), then check again.
Action: Switch the record to "DNS only" (grey cloud), then check again.
Action: Check the server's connection and the DNS zone, then check again.
Action: Check the DNS zone and the server's connection, then check again.
```

**Why.** The record is compared with the address stored in `BASALITH_PUBLIC_HOST`, not with the addresses of the network interfaces: behind NAT, the public address is on none of them. With Cloudflare, the record must be "DNS only": the proxy would answer in place of the server.

**What to do.** Fix the record as the action says. For example, on a server installed with `203.0.113.10`, create an A record for `db.example.com` with the value `203.0.113.10` at your registrar, wait for it to propagate, then run the command again.

#### Let's Encrypt cannot reach this server on port 80 (domain)

```text
Message: Let's Encrypt cannot reach this server on port 80: …
Message: The certificate was not obtained: …
```

**Why.** The message continues with one of the [Port 80](/docs/troubleshooting/before-installation/#port-80) causes.

**What to do.** The action is the same, with `try again` in place of `press Enter`, for example `Open 80/tcp in your hosting provider's firewall, then try again.` or `Wait about an hour, then try again.`

#### Docker is not responding

```text
Message: Docker is not responding: …
Action: Check Docker (sudo systemctl status docker), then try again.
```

**Why.** The Docker service does not answer.

**What to do.** Check it with `sudo systemctl status docker`, then try again.

#### The certificate could not be written to /etc/basalith/tls

```text
Message: The certificate could not be written to /etc/basalith/tls.
Action: Check the disk space (df -h /etc), then try again.
```

**Why.** Usually a full disk. The self-signed certificate is put back: the server keeps its IP address.

**What to do.** Check the disk space, then try again.

#### Cannot put back the self-signed certificate

**What you see.** `cannot put back <file>: <reason>` in `/var/log/basalith/`.

**Why.** The self-signed certificate could not be restored after a failure.

**What to do.** Check the disk space (`df -h /etc`), then run `sudo basalith domain set <domain>` again.

#### The domain is set, but PgBouncer did not reload the certificate

```text
Message: The domain is set and its certificate is in place, but PgBouncer did not reload it: …
Action: Run sudo basalith cert renew: it redoes the reload without cutting connections.
```

**Why.** `basalith.conf` already has the domain, but PgBouncer still serves the self-signed certificate until the reload. Applications that use the IP address keep working; the new URLs that verify the server fail until then.

**What to do.** Run `sudo basalith cert renew`. Running `sudo basalith domain set <domain>` again redoes the reload too.

#### basalith.conf could not be written

```text
Message: The certificate for <domain> is in place, but basalith.conf could not be written: …
Action: Check the disk space (df -h /etc), then run sudo basalith domain set <domain> again: it finishes the change without a new certificate request.
```

**Why.** Usually a full disk.

**What to do.** Free space, then run the same command again.

#### The install state could not be saved

```text
Message: The domain <domain> is written to basalith.conf, but the install state could not be saved: …
Action: Run sudo basalith install: it applies the new address. Until then, sudo basalith pool set and sudo basalith module refuse.
```

**Why.** The domain is in the configuration, but the record of the installation is not up to date.

**What to do.** Run `sudo basalith install`.

#### The console did not restart

```text
Message: The domain is set, but the console did not restart: it still shows the IP address.
Action: Run sudo systemctl restart basalith-console.service.
```

**Why.** Everything else succeeded; only the console restart failed.

**What to do.** Restart it with the command in the action.

#### Other refusals

`basalith.conf was modified since the last installation.`, `The last module or settings change did not finish.`, an installation that is not finished, and the lock held by another command are the refusals of [A module change is refused](#a-module-change-is-refused).

#### Progress lines and answers that are not errors

Progress lines printed by `domain set`:

```text
Adding the domain <domain> to this server.
Certificate: already in place for <domain> (valid until <date>)
Certificate: Let's Encrypt certificate already obtained, reused
Certificate: request to Let's Encrypt
Certificate: installed for <domain> (valid until <date>)
console restarted: it shows the new address
```

Other answers:

- `The server already uses <domain>.`: the command was run again with the same domain. It only redoes a reload left pending and restarts the console.
- `Applications that verify the server with basalith-server.pem will stop connecting when the certificate changes.`: printed before the checks start. An application that pins the self-signed certificate (`sslmode=verify-full&sslrootcert=basalith-server.pem`, offered by the Connect page on a server without a domain) is refused once PgBouncer serves the Let's Encrypt certificate: give it the new URL right after the change.
- `Interrupted: nothing was changed.`: Ctrl+C during the DNS check, the port 80 test or the certificate request, before anything was written.
- `Interrupted: run "sudo basalith domain set <domain>" again to finish.`: Ctrl+C while the certificate was being installed. Run the command again.
- After a success: `Applications using sslmode=require or sslmode=no-verify keep working (encrypted, not verified).`, `Applications that verify the server with basalith-server.pem stop connecting: give them the new URL.` and `Update DATABASE_URL and DIRECT_URL in each application to verify the server (console, Connect page).` The old URLs with the IP address and `sslmode=require` keep working; those pinned to `basalith-server.pem` no longer match the served certificate; the new ones, with the domain and `verify-full`, verify the server.
- `Error: could not read <file>: ...` and `Error: domain change is not available`: only for hidden test options; they do not occur in normal use.

### Adding a domain from the console

The Domain page (sidebar: Server > Domain; its title is "Domain and certificate") does what `sudo basalith domain set <domain>` does. The console drops a request, and `basalith-domain-request.service`, as root, runs the same steps under the common lock. The page shows the same messages and actions as [above](#adding-a-domain-is-refused-or-fails). Its progress goes to:

```sh
sudo journalctl -u basalith-domain-request
```

The messages of the page itself follow.

#### busy: another Basalith operation is running

```text
busy: another Basalith operation (install, update or setting) is running, try again in a few minutes
```

**Why.** Another command holds the common lock.

**What to do.** Wait for the other operation to finish, then click **Get the certificate** again.

#### Basalith's common lock could not be taken

```text
Basalith's common lock could not be taken, nothing was done: see "sudo journalctl -u basalith-domain-request"
```

**Why.** The service could not take the lock file, `/var/lib/basalith/upgrade.lock`.

**What to do.** Read the log.

#### Basalith could not add the domain

```text
Message: Basalith could not add the domain.
Action: Look at sudo journalctl -u basalith-domain-request, then try again.
```

**Why.** An error that is not one of Basalith's own messages. Its text goes to the service's log only, never to the page.

**What to do.** Read the log, then try again.

#### The change was interrupted

```text
Message: The change was interrupted: nothing was changed.
Action: Try again.
```

```text
Message: The change was interrupted.
Action: Run sudo basalith domain set <domain> to finish it.
```

**Why.** The service was stopped (timeout of 10 minutes, or a restart) while it was working.

**What to do.** Try again, or finish with `sudo basalith domain set <domain>`, as the action says.

#### The domain is set. Restart the console to finish

```text
The domain is set. Restart the console to finish: sudo systemctl restart basalith-console
```

The note can end with:

```text
 PgBouncer still serves the previous certificate: run sudo basalith cert renew.
```

**Why.** Everything succeeded (certificate, PgBouncer, `basalith.conf`) except the console restart: the console still shows the IP address until it restarts. The page shows the success with this note. With the second sentence, PgBouncer did not reload the new certificate either.

**What to do.** Run `sudo systemctl restart basalith-console` on the server; the note goes away once the console runs with the domain. If the note mentions PgBouncer, also run `sudo basalith cert renew`: it redoes the reload without cutting connections.

#### Not a valid domain name (console)

```text
not a valid domain name: give the full name, for example db.example.com
Give the full domain name, for example db.example.com.
```

**Why.** The name typed in the page is not a domain name: an IP address, a name without a dot, a URL, or a sign other than letters, digits, hyphens and dots.

**What to do.** Type the full domain name.

#### A request is already in progress

```text
A request is already in progress: wait for its result.
```

**Why.** Only one request runs at a time; the page follows the one in progress.

**What to do.** Wait for its result.

#### The change stopped before the end

```text
The change stopped before the end: look at "sudo journalctl -u basalith-domain-request"
```

**Why.** The service stopped without writing its result (stopped by systemd, or the server restarted).

**What to do.** Read the log, then run `sudo basalith domain set <domain>`: it finishes the change, or starts it again if nothing was written.

#### No answer from the server (domain)

```text
No answer from the server: look at "sudo journalctl -u basalith-domain-request"
```

**Why.** The request was not picked up within 2 minutes: `basalith-domain-request.path` is not running.

**What to do.** Run `sudo basalith doctor`: its Services line says why.

#### Requests folder refused

```text
doctor: Console · requests folder refused: /run/basalith/domain is not a 1730 root:basalith folder; the Domain page cannot apply anything
```

**Why.** The folder the console drops its requests in does not have the expected type, owner or mode.

**What to do.** Follow the action `doctor` gives: `ls -ld`, then `sudo systemd-tmpfiles --create /etc/tmpfiles.d/basalith-requests.conf`, which resets the owner and mode of a folder of root and creates a missing one. Only a link, a file or a folder of another account is moved aside first (`sudo mv -T <path> <path>.old`, never deleted for you): `doctor` names it.

#### The domain request command

The hidden command sudo basalith domain request is the command that `basalith-domain-request.service` runs; do not run it by hand. Its messages:

- Error: run the command with sudo: sudo basalith domain request;
- `Error: console requests are not available`;
- `Error: the result of a request could not be written to <file>`: check the disk space and the owner of the folder `/run/basalith/domain`.

In the journal:

- `Common lock not taken: <reason>`;
- `Request <id>: too old (more than 2 minutes), ignored`;
- `Request <id>: installer not available: <reason>`;
- `Request <id>: adding the domain <domain>`;
- `Request <id>: the server now uses <domain>` (success);
- `Request <id>: the server now uses <domain>, but the console did not restart`;
- `Error: result of request <id> not written: <reason>`;
- `request unreadable: invalid JSON, unknown field or extra text`: a file put in the folder by something other than the console. Delete it.

### Alerts are not sent

`sudo basalith alerts test` sends a test message on each configured channel and writes, for each channel, `…: test message sent` after a check mark, or a cross followed by `…: ` and the reason. Neither the token nor the webhook URL appears there or in the logs: only the channel and the reason. See [Alerts](/docs/guides/alerts/).

#### The reasons alerts test gives

| Reason | Why | What to do |
|---|---|---|
| `network unreachable` | The server does not get out to Telegram or Discord (outgoing HTTPS blocked, the server's DNS down). | Check outgoing HTTPS and the server's DNS. |
| `timeout exceeded` | No answer within 10 seconds. | Try again; check outgoing access. |
| `token or webhook refused (HTTP 401)` (or 403, 404) | The bot token is wrong, the bot is not in the chat, or the webhook was deleted. | Set the channel up again: `sudo basalith alerts configure telegram` (or `discord`). |
| `too many messages (HTTP 429)` | The channel limits sends. | Nothing: Basalith tries again at the next check (5 minutes). |
| `invalid webhook` | The saved URL is not a Discord webhook's. | Set the channel up again. |
| `HTTP …` | Another code returned by the service. | Check the channel on the Telegram or Discord side. |

A send that fails is written to the log, with no secret, then tried again at the next check; it blocks nothing else.

#### No alert channel is configured

```text
Message: No alert channel is configured.
Action: Run "sudo basalith alerts configure telegram" (or discord), then try again.
```

**Why.** `alerts test` has no channel to send to.

**What to do.** Set up a channel first.

#### Unknown channel

```text
Unknown channel: choose telegram or discord.
```

**Why.** The channel name is neither `telegram` nor `discord`.

**What to do.** Use one of the two.

#### Values are never given as arguments

```text
Values are never given as arguments: the command asks for them (one per line on the standard input, without a terminal).
```

**Why.** The token and the URL are typed when the command asks for them, never on the command line, where they would stay in the shell history.

**What to do.** Run the command without the value. Without a terminal, pass the values on standard input:

```sh
printf '%s\n%s\n' "$TOKEN" "$CHAT_ID" | sudo basalith alerts configure telegram
```

#### A value is missing on the standard input

```text
A value is missing on the standard input: …
```

**Why.** Without a terminal, the command reads one value per line: the bot token, then the chat ID (Telegram); the webhook URL (Discord).

**What to do.** Give every value, one per line.

#### The Telegram token or chat ID is malformed

```text
the Telegram token must look like 123456789:AAH… (the one @BotFather gives you)
the Telegram chat ID must be a number (for example -1001234567890) or a channel name (@mychannel)
```

**Why.** The value does not have the expected form.

**What to do.** Copy the token from @BotFather again, and give the chat ID as a number or a channel name.

#### No channel left

```text
No channel left: disable the module (sudo basalith module disable alerts) or set up a channel.
```

**Why.** You removed the last channel while the `alerts` module is still on: it would send nothing.

**What to do.** Disable the module, or set up a channel.

### The cache alerts

With the `cache` module and the `alerts` module on, four alerts watch the cache. They arrive like the others (see [Alerts](/docs/guides/alerts/)), all titled `Cache`: the message tells them apart.

| Title | Message | What to do |
|---|---|---|
| Cache | `N failed logins on the cache in 10 minutes (more than 100): someone is trying passwords, or an app uses an old one` | Compare the `REDIS_URL` of your apps with the accesses of the **Cache** page: a new password stops the old one at once. An app in this case is never banned; an address that tries unknown names is, after 5 failures (see [Bans](/docs/guides/valkey-cache/#bans)). If no app of yours is failing, close the cache port at your hosting provider to the addresses that do not need it. The passwords are 32 random characters: guessing one is hopeless. |
| Cache | `more than 95% of the cache memory used for 30 minutes, and keys keep being evicted` | Rate limiting is only best effort while the cache is full. Raise `BASALITH_CACHE_MAXMEMORY` (bytes) in `/etc/basalith/basalith.conf`, then run `sudo basalith install` again; or shorten the lifetime of the keys of the app that fills it. |
| Cache | `a Lua script ran for more than 1 second and blocked the cache for every access; Basalith stopped it (SCRIPT KILL) at HH:MM UTC` | Find the app whose Lua script (`EVAL`) loops and fix it. Nothing was lost. Basalith stops such a script within about 2 seconds after its first second. |
| Cache | `a Lua script that had already written blocked the cache for every access; Basalith restarted Valkey at HH:MM UTC and the cache is empty since` | Same fix. A script that already wrote cannot be stopped, so Basalith restarts Valkey (`SHUTDOWN NOSAVE`); Docker starts it again and the cache is empty. |

A stopped or restarting `basalith-valkey` container raises the usual "service" alert.

### The provided certificate is not reloaded

After a renewal on your side (certbot, for example), PgBouncer still serves the old certificate until Basalith has reloaded the new one. See [Reloading the certificate after each renewal](/docs/guides/alongside-other-services/#reloading-the-certificate-after-each-renewal).

#### Your certificate was renewed, but PgBouncer still serves the old one

> doctor: Certificate · your certificate was renewed, but PgBouncer still serves the old one\
> Action: Run sudo basalith cert reload, and add it to the renewal: certbot renew --deploy-hook "basalith cert reload".

**Why.** Nobody told Basalith about the renewal.

**What to do.** Run `sudo basalith cert reload`, and add it to the renewal: `certbot renew --deploy-hook "basalith cert reload"`, or a script `/etc/letsencrypt/renewal-hooks/deploy/basalith` that runs `/usr/local/bin/basalith cert reload`.

#### The provided certificate expires soon

```text
doctor: Certificate · the provided certificate expires on … (in …)
Action: Renew it (for example sudo certbot renew), then run sudo basalith cert reload.
```

**Why.** Your certificate is close to its end date.

**What to do.** Renew it, then run `sudo basalith cert reload`.

#### The certificate module is active

> Message: The certificate module is active: Basalith manages the certificate itself.\
> Action: To renew it: sudo basalith cert renew --force.

**Why.** `cert reload` is only for a provided certificate.

**What to do.** To renew the certificate Basalith manages, use `sudo basalith cert renew --force`.

#### The provided certificate could not be copied

```text
Message: The provided certificate could not be copied to …
Action: Check the disk space (df -h /etc), then run sudo basalith cert reload again.
```

**Why.** Usually a full disk.

**What to do.** Check the disk space, then run `cert reload` again.

#### The provided certificate is copied, but PgBouncer did not reload it

```text
Message: The provided certificate is copied, but PgBouncer did not reload it: …
Action: Run sudo basalith cert reload again, or run sudo docker restart …: it will read the new certificate.
```

**Why.** PgBouncer did not take the new copy.

**What to do.** Run `cert reload` again. Restarting the container also works, but cuts the connections in progress.

#### The provided certificate is copied, but the cache did not reload it

```text
Message: The provided certificate is copied, but the cache (Valkey) did not reload it: …
Action: Run sudo basalith cert reload again: it reloads the certificate without cutting connections.
```

**Why.** With the `cache` module on, Valkey serves the same certificate as PgBouncer. PgBouncer took the new copy, Valkey did not answer the reload.

**What to do.** Run `cert reload` again: it redoes both reloads. If it fails again, read `sudo docker logs basalith-valkey`.

A refused certificate leaves the old one in place, and the command exits with a non-zero code: a certbot hook (`--deploy-hook`) sees it as a failure. The refusal is also written, timestamped, to the log. The checks are those of [Provided certificate](/docs/troubleshooting/before-installation/#provided-certificate).

#### Another command holds the lock

**What you see.** After certbot's renewal, `doctor` says `your certificate was renewed, but PgBouncer still serves the old one`, and the log shows `cert reload` refused with `Another Basalith command (installation, update, uninstall, module, certificate or alerts) is already running…`.

**Why.** `cert reload` waits up to 2 minutes for another Basalith command (an update, an installation, an installation interface left open, and so on) to finish, then refuses (see [Another Basalith command is already running](#another-basalith-command-is-already-running)). certbot does not run its hook again: the new certificate is on disk, but PgBouncer still serves the old one. Without a reload, the certificate alert only fires as the old certificate gets close to expiry.

**What to do.** Once the other command is finished, run `sudo basalith cert reload` yourself.

#### Interrupted: the served certificate may not have been reloaded

```text
Interrupted: the served certificate may not have been reloaded; run "sudo basalith cert reload" again.
```

**Why.** `cert reload` was stopped (Ctrl+C, or a stop signal from systemd or certbot) while it waited for the lock or during the reload.

**What to do.** Run it again.

### Cache accesses

These messages come from the **Cache** page of the console and from `sudo basalith cache`. The command line adds the command to run where the console has a button. See [Add a Valkey cache](/docs/guides/valkey-cache/).

#### The cache module is off

```text
The cache module is off. Turn it on first: sudo basalith module enable cache
```

**Why.** You asked for an access while the module is off. Nothing was created.

**What to do.** Run the command, open the cache port at your hosting provider, then try again.

#### The name is refused

```text
<name> is not a valid access name: 1 to 48 characters (lowercase letters, digits, - and _), starting with a letter.
<name> is reserved: the name default and the names starting with basalith belong to Valkey and Basalith.
An access named <name> already exists.
```

**Why.** The name has another character (an uppercase letter, a `:`, a space…), is too long, or does not start with a letter; or it would collide with a Valkey or Basalith user; or an access already has it. The name is also the key prefix, which is why `:` is not allowed. Nothing was created.

**What to do.** Choose another name. If the access exists and you lost its password, give it a new one: **New password**, or `sudo basalith cache password <name>`.

#### No access with this name

```text
No access named <name>.
```

**Why.** The access was deleted meanwhile, or the name is mistyped.

**What to do.** Reload the page, or run `sudo basalith cache list`.

#### The deletion is not finished

```text
The deletion of <name> is not finished: delete it again to finish.
Valkey took too long to delete the keys of <name>: the access is disabled; delete it again to finish.
```

**Why.** A delete stopped on the way: Valkey did not answer, or erasing the keys took too long. The access is turned off (no app can log in with it) and stays in the list with **Deletion not finished**. Some of its keys may remain. New password, and creating an access with this name, are refused until it ends.

**What to do.** Click **Delete** again, or run `sudo basalith cache delete <name>` again: it picks up where it stopped.

#### The access has custom rules

```text
<name> has custom rules set by hand in Valkey: Basalith can only delete it.
```

**Why.** This Valkey user was made by hand, with other rules than the ones Basalith gives (other keys, other commands). Basalith does not change its rules or its password.

**What to do.** Change it by hand in Valkey, or delete it and create a standard access in its place.

#### The cache did not answer

```text
The cache did not answer, or another cache change is under way: try again in a few seconds. If it lasts, run "sudo basalith doctor".
Valkey refused the change: run sudo basalith doctor.
```

**Why.** The first line: Valkey is stopped, restarting, or was refused its admin socket; or another change to an access (from the console or the command line) holds the cache lock. The second: Valkey answered with an error. No password appears in these messages or in the logs.

**What to do.** Wait a few seconds and try again. Then `sudo basalith doctor` (the `Cache` line) and `sudo docker logs basalith-valkey`.

#### The access works, but a step after the change failed

```text
The access works with this password, but Valkey could not save its user file: it may be gone after a Valkey restart. Run sudo basalith doctor.
The access works with this password, but Valkey could not save its user file: it may come back with the old password after a Valkey restart. Run sudo basalith doctor.
The access works with this password, but the clients connected with the old password could not be disconnected: they stay connected until they reconnect. Run sudo basalith doctor.
```

**Why.** Valkey took the new access or the new password, then failed to save its user file (`/var/lib/basalith/valkey-acl/users.acl`) or to close the old connections. The credentials shown with the message are the ones that work.

**What to do.** Copy the credentials shown. Then run `sudo basalith doctor` (the `Cache` line) and `sudo docker logs basalith-valkey`. Once Valkey saves again, the next change to an access saves this one too; until then, a restart of Valkey would lose it, and you would need to create the access again or give it a new password.

## After the installation

### The console does not open

**What you see.** The console does not load in your browser.

**Why.** The console listens on the server's `127.0.0.1:7400` and is never exposed to the Internet.

**What to do.** From your computer, open an SSH tunnel (the exact command is shown at the end of the installation), then open `http://localhost:7400`:

```sh
ssh -L 7400:127.0.0.1:7400 alice@203.0.113.10
```

If the server has Tailscale and you chose `--tailscale`, the Tailscale address is also shown. See [The console](/docs/guides/console/).

#### The console restarts in a loop

```text
doctor: Console · basalith-console.service restarting in a loop (…)
doctor: Console · … restarted during the check (…)
```

**Why.** `doctor` reads the state of the services again 5 seconds later: a service that crashes at startup and that systemd restarts ("active" for a few milliseconds, then "activating") is not counted as healthy. Often, another program already holds port 7400.

**What to do.** Read the cause in `sudo journalctl -u basalith-console.service -n 50`, and check the port with `sudo ss -ltnp | grep 7400`.

#### A container restarts in a loop

```text
doctor: Containers · basalith-postgres: restarting in a loop (…)
doctor: Containers · basalith-postgres: restarted during the check (…)
```

The same exists for `basalith-pgbouncer`.

**Why.** Docker restarts a container that stops, and it can be read as "running" for a moment. `doctor` compares its restart count and its start time 5 seconds apart.

**What to do.** Read the cause in `sudo docker logs --tail 50 <container>`.

### Forgot the administrator password

**What you see.** You cannot sign in to the console.

**Why.** The administrator password is lost.

**What to do.** Set a new one on the server:

```sh
sudo basalith admin reset-password <email>
```

### basalith.conf may have been read by someone else

**What you see.** A copy of `/etc/basalith/basalith.conf` was sent, shared or left somewhere it should not be.

**Why.** This file holds the passwords of the administrators of Postgres, PgBouncer and the cache. The first two only open from the server itself. The third also opens from the Internet if the `cache` module is on: whoever has it can read, change and empty the whole cache.

**What to do.** Change them:

```sh
sudo basalith passwords rotate
```

Nothing is printed. The databases and the cache accesses keep their passwords, so `DATABASE_URL`, `DIRECT_URL` and `REDIS_URL` do not change. The console restarts, and connections opened with the old administrator password of the cache are closed. If you keep a copy of `basalith.conf`, make a new one.

- The command applies the configuration again, as an update does. If the memory of the server changed since the last update, Postgres restarts to follow it, and the command says so.
- It refuses to start during a backup, a restore with `--replace`, or the creation or deletion of a database. A nightly backup that starts while it runs is skipped: run `sudo basalith backup run` afterwards.
- `BASALITH_AUTH_PASSWORD` and `BASALITH_EXPLORER_PASSWORD` do not change: they only open from the server.
- The file also holds your S3 keys if you copy the backups off the server. Change those at your storage provider, then in `basalith.conf`.

#### The old passwords are back

```text
Error: … The old passwords are back.
```

**Why.** A step or a check failed with the new passwords, so Basalith put the old ones back and checked the server again.

**What to do.** Fix the cause given at the start of the message, then run the command again.

#### The old passwords could not be put back everywhere

```text
Error: … The old passwords could not be put back everywhere: …
```

**Why.** The server cannot apply its configuration at all: Docker is stopped or the disk is full, for example.

**What to do.** Read `sudo basalith doctor`, fix what it reports, then run `sudo basalith passwords rotate` again. It does not need the current passwords, so it also repairs a server where the command was killed halfway. `sudo basalith install` repairs it too, with the passwords of `basalith.conf`.

#### A database is being created, deleted or changed, or a restore is running

```text
Error: A database is being created, deleted or changed, or a restore is running. Nothing was changed.
```

**Why.** These operations keep the password they read when they started, and need it at the end.

**What to do.** Wait for the operation to finish, then run the command again.

### An update fails

`sudo basalith upgrade` backs up all the databases, then replaces the binary; if the new version does not start, it goes back to the old one. The log is in `/var/log/basalith/upgrade.log`. The backups are in the backups folder (`sudo basalith backup list`). See [Updates](/docs/guides/updates/).

#### Nothing was changed: first fix

```text
Nothing was changed: first fix … (details: sudo basalith doctor), then run sudo basalith upgrade again.
```

**Why.** Before it touches anything, `upgrade` runs the `doctor` checks. A problem that is already there (disk almost full, container stopped, unknown open ports, and so on) would make the update fail after 90 seconds, after a backup and two restarts for nothing.

**What to do.** Fix the problem, then run the update again. If the fix is precisely in the new version, run it with `--allow-unhealthy`. What is compared then: the failing items the check names (a container, a systemd unit, the backup of a database, the `/var/lib` disk, whose percentage may drop a little during the update), and, for a check that names none (ports, certificate, and so on), its exact message. An item that was already failing before the update no longer counts; any other failing item, or the same message changing, makes the update roll back.

#### This server has no domain: Basalith cannot run it

```text
This server has no domain: Basalith <version> cannot run it. Add a domain first (console, Server > Domain).
```

**Why.** `upgrade` refuses, before any change, to install a version older than the first one that knows IP mode (`--file` with an old binary, or `--version`) on a server that runs without a domain. That version would ask Let's Encrypt for an IP address, or reject the configuration. A server with a domain is not affected, nor is the automatic return to the previous binary after a failed update. A version that cannot be read (development build) is not checked.

**What to do.** Add a domain first (console, Server > Domain, or `sudo basalith domain set db.example.com`), then run the update again.

#### Postgres runs with another user ID

```text
This server's Postgres runs with a user id other than 999, which versions before 0.3.0 cannot start. Stay on this version.
Nothing was changed.
```

**Why.** You asked `upgrade` to go back to a version before 0.3.0, and the `basalith-postgres` account on this server does not have ID 999 (another account held it at installation). That version would start Postgres as 999, which does not own the data.

**What to do.** Stay on this version. A server installed by 0.2.0 or earlier has ID 999 and can go back.

#### Basalith does not know the modules

```text
Basalith … does not know the modules, and …: it would turn back on everything you disabled (port 80, firewall…). Nothing was changed. First enable these modules again (…
```

**Why.** `upgrade` refuses to move to a version that does not know the modules while one of them is disabled: it would turn back on what you disabled (port 80, the firewall, and so on). The message names the modules and gives the commands. Alerts do not count in this check (a version without modules does not have them).

**What to do.** Turn the modules back on with `sudo basalith module enable <module>`, then run the update again, or stay on this version. If all the other modules are on, going back to an older version goes through: `upgrade` first removes the units that version cannot run (`basalith-collector.service`, `basalith-alerts.service` and `basalith-alerts.timer`) and says so.

#### The state of the modules could not be read

```text
Basalith … does not know the modules, and the state of the modules could not be read (…
… could not be run to find out whether it knows the modules: …
```

**Why.** Same refusal as above, when `basalith.conf` is unreadable, or when the new binary cannot be tried. Nothing was changed.

**What to do.** Fix `basalith.conf` (`sudo basalith doctor` says what is wrong). For the binary, `/var/lib/basalith` must allow running a program (no `noexec` mount option). Then run the update again.

#### Another Basalith command is already running

```text
Another Basalith command (installation, update, uninstall, module, certificate or alerts) is already running (lock /var/lib/basalith/upgrade.lock): wait for it to finish, then run again.
```

**Why.** Another command that changes the machine is running: `install`, `upgrade`, `uninstall`, `module enable`, `module disable`, `cert renew`, `cert reload`, `alerts configure` or `alerts remove`. `cert reload` (run by the certbot hook) waits up to 2 minutes before it refuses.

**What to do.** Wait for it to finish, then run your command again. The lock is released when the process ends, even if it was killed: there is no file to delete by hand.

#### Run skipped: another Basalith command is running

```text
Run skipped: another Basalith command is running (lock /var/lib/basalith/upgrade.lock); the next timer run will do the work.
```

**Why.** Started by their systemd timer, `cert renew` and the alerts check skip their turn when the lock is held, with code 0: this is not a failure. Started by hand, they refuse with the message of the previous entry.

**Known limit: an installation interface left open holds the lock.** `sudo basalith install` takes the lock as soon as it starts, before the questions. As long as its interface stays open (forgotten in `tmux`, for example), the alerts checks and `cert renew` skip their runs: no alert is sent, no renewal is done, and only this line is written to the log every 5 minutes (`journalctl -u basalith-alerts.service`).

**What to do.** Close the interface (Ctrl+C) or finish the installation: the next run picks up again.

#### Another alerts check has been running for more than 2 minutes

```text
Another alerts check has been running for more than 2 minutes: wait for it to finish, then run again.
```

**Why.** Two alerts checks (the timer and an alerts check started by hand with the hidden command sudo basalith alerts check, for example) never read and write the state at the same time; the second waits 2 minutes at most.

**What to do.** Wait, then run it again.

#### projects.ini is locked by another Basalith command

```text
projects.ini is locked by another Basalith command for more than 30 seconds: try again in a moment
```

**Why.** The console (creating or deleting a project) and `install` (step 5) never change `projects.ini` at the same time: the second one waits 30 seconds at most.

**What to do.** Try again once the other one is finished.

#### Update interrupted

```text
doctor or status: Update · interrupted (Basalith …): the new binary may be running with the old one's configuration
Action: run "sudo basalith upgrade" again: it first puts Basalith … back in place and reapplies its configuration, then retries the update
```

At the next run:

```text
An update to Basalith … did not complete: going back to Basalith ….
```

**Why.** The update was cut between the replacement of the binary and the end of the return to a consistent state (process killed, machine stopped). The new binary can be running with the old one's configuration. The `interrupted` line names the two versions.

**What to do.** Run `sudo basalith upgrade` again. Run updates in `tmux` or `screen`, so that an SSH disconnection does not make you lose the rest of the output.

#### Another Basalith command is running (doctor)

```text
doctor or status: Update · another Basalith command (install, update, uninstall, module, certificate or alerts) is running
```

**Why.** An update (started from another terminal, or still rolling back) or another Basalith command holds the lock right now: this is not a failure. The other lines can fail while it restarts the services.

**What to do.** Wait for the end (log: `/var/log/basalith/upgrade.log`), then run `sudo basalith doctor` again.

#### Checks are still failing after 90 s

```text
Checks are still failing after 90 s: …
Not stable after 90 s: … restarted during the check …
```

**Why.** The new version is in place, but a `doctor` check still fails 90 seconds later, or a service keeps restarting. The update is only declared verified after 10 seconds of clean readings in which no service restarted. The old version was put back. The end of the message says which check or service failed.

**What to do.** Read the detail in `/var/log/basalith/upgrade.log`.

#### The configuration is inconsistent

```text
The configuration is inconsistent: going back to Basalith … failed (…).
```

**Why.** The update failed, then the rollback failed too. The message lists the backups made just before.

**What to do.** Run `sudo basalith doctor` to see what to fix. The detail of both failures is in `/var/log/basalith/upgrade.log`.

### An update started from the console

The **Updates** page shows how the update ended. The full log is the same as on the command line, `/var/log/basalith/upgrade.log`; what the server did with the request is in `sudo journalctl -u basalith-updates-request`.

#### Was not installed: nothing was changed

```text
Basalith … was not installed: nothing was changed
```

**Why.** The server refused the request before touching anything. The line below the title gives the reason:

- `First fix …`: a check of `doctor` already fails (see [Nothing was changed: first fix](#nothing-was-changed-first-fix)).
- `An automatic update is running` or `Another update is in progress or was interrupted`: another command holds the server.
- `The version in place cannot roll back automatically`: this binary was installed by hand, and the server would not know how to put it back.
- a network or signature error: the version could not be downloaded or verified.

**What to do.** Fix the cause, or wait for the other command to finish, then click the button again. For a version that cannot roll back automatically, run `sudo basalith upgrade` on the server.

#### Was not installed: the previous version was put back

```text
Basalith … was not installed: the previous version was put back
```

**Why.** The new version was in place but did not pass its checks (see [Checks are still failing after 90 s](#checks-are-still-failing-after-90-s)), or Postgres could not be restarted: a transaction through PgBouncer lasted more than 30 seconds, or a direct connection (a migration) stayed open.

**What to do.** Close the long transaction or the migration connection, and install again at a quieter time. Otherwise, read `/var/log/basalith/upgrade.log`.

#### No answer from the server, nothing was done

```text
No answer from the server, nothing was done
```

**Why.** The console left the request, and the service that reads it did not answer. A request older than 2 minutes is never carried out, so nothing can start later by surprise.

**What to do.** Read why, and check that the unit that watches for requests is active. If it is not, `sudo basalith install` puts it back.

```sh
sudo journalctl -u basalith-updates-request -n 50
systemctl is-active basalith-updates-request.path
```

### An old binary put back by hand: basalith-collector.service fails

**What you see.** `sudo systemctl status basalith-collector` shows `failed`. If the `alerts` module was on, `basalith-alerts.service` fails too, with `unknown command "alerts"`.

**Why.** You copied by hand a binary from **before the modules** to `/usr/local/bin/basalith`. The new version's units stay, and the old binary does not know the `collect` command. The collector unit tries 5 times in 300 seconds (`StartLimitBurst`), then systemd stops it. The alerts service starts again every 5 minutes, because its timer runs it endlessly, and no alert is sent.

**What to do.** To go back to a version, use `upgrade` instead: it removes the new version's units itself.

```sh
sudo basalith upgrade --version vX.Y.Z --allow-downgrade
```

If you already put the old binary back by hand, stop these units and clear the failure:

```sh
sudo systemctl disable --now basalith-collector
sudo systemctl reset-failed basalith-collector
# Only if the alerts module was on (otherwise these units do not exist,
# and systemctl answers with an error):
sudo systemctl disable --now basalith-alerts.timer
sudo systemctl reset-failed basalith-alerts.service
```

`disable --now` alone is not enough: the units stay `failed` in `systemctl status` and `systemctl --failed` until `reset-failed`.

These units are installed and enabled again when you put back a version that knows the modules. The old binary does not know the modules, so its check before the update refuses a disabled module (for example "the inet basalith table is missing" without the `firewall` module). Run the update with `--allow-unhealthy`:

```sh
sudo basalith upgrade --allow-unhealthy
```

Or, with a local binary, `sudo basalith upgrade --file <binary> --allow-unhealthy`. The modules keep their state.

### Start over from the beginning

**What you see.** An installation that fails for no explainable reason.

**What to do.** Reset the machine, which **deletes all data**, then install again:

```sh
sudo basalith uninstall --delete-data
sudo basalith install
```
