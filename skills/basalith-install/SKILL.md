---
name: basalith-install
description: Use when installing Basalith on a VPS, choosing between a domain and an IP address, preparing a server (ports, DNS, firewall at the hosting provider), installing next to Nginx or other services, scripting an unattended install, or when the Basalith installer stops on a failed check.
---

# Install Basalith on a server

Basalith turns a VPS into a Postgres 18 server for serverless apps: PgBouncer pooler with TLS on port 6432, nightly backups, a web console reached through an SSH tunnel. One signed binary, `basalith`, installs everything and checks the server before it changes anything.

Docs: https://basalith.dev/docs/getting-started/requirements/ and https://basalith.dev/llms-full.txt

## Requirements to check with the user first

| Item | Needed |
|---|---|
| System | Ubuntu 24.04 or 26.04, Debian 12 or 13; amd64 or arm64; systemd (not a container) |
| Resources | 1 GB RAM minimum (2 GB recommended), 10 GB free disk |
| Access | root or sudo over SSH, and the hosting provider's console as a fallback |
| Port 6432 | open **at the hosting provider's firewall**, not only on the server |
| Port 80 | open at the provider, only with a domain (Let's Encrypt and its renewal) |
| Domain (optional, recommended) | DNS `A` record to the server's public IP; on Cloudflare, "DNS only" (gray cloud) |
| Existing Postgres | must not be the one Basalith would replace; an apt Postgres on 5432 is fine (Basalith asks for another port) |

**Domain or not:** with a domain, apps verify the server (`sslmode=verify-full`). Without one, Basalith uses the IP and a self-signed certificate: encrypted, but apps cannot verify the server, and each tool needs its own `sslmode`. A domain can be added later with `sudo basalith domain set <domain>`.

## Install

On the server, in an SSH session with a terminal:

```sh
curl -fsSL https://basalith.dev/install.sh | sh
```

The script verifies the binary's signature, then runs `sudo basalith install`. It asks for the domain (or the IP), an email and a console password (12 characters minimum), runs the checks, then installs in 8 steps. Read it first if the user asks: `curl -fsSL https://basalith.dev/install.sh | less`.

During the checks, the installer listens on 6432 and shows `nc -vz <address> 6432`: **the user runs it on their own computer**, not on the server. It proves the provider's firewall lets the pooler through.

A failed or interrupted install is resumed by running `sudo basalith install` again: finished steps are not redone.

## Unattended install (no terminal)

`install.sh` needs a terminal and stops before downloading anything without one. For automation, download `basalith_linux_amd64` or `basalith_linux_arm64` from https://github.com/Koumalabs/basalith/releases/latest, check its SHA-256 against `checksums.txt`, `chmod +x` it, then run it (the install copies it to `/usr/local/bin/basalith`):

```sh
echo 'console password' | sudo ./basalith_linux_amd64 install --yes \
  --domain db.example.com --email you@example.com
```

| Option | Use |
|---|---|
| `--ip <address>` | no domain; the public IP (give it explicitly behind NAT) |
| `--without <module>` | repeatable: `certificate`, `firewall`, `protection`, `backups`, `console`, `alerts`, `updates` |
| `--with cache` | enable the Valkey cache (port 6380, off by default) |
| `--cert <file> --key <file>` | your own certificate, with `--without certificate` |
| `--open-ports 443,8080` | extra ports to keep open in the firewall |
| `--pooler-port`, `--postgres-port`, `--console-port` | change 6432, 5432, 7400 |

With `--yes`, every publicly listening port Basalith does not know is **kept open** and added to the firewall list. List them in `--open-ports` to be explicit.

## Server that already runs something

Keep an Nginx on 80/443 by disabling the certificate and firewall modules and giving the existing certificate:

```sh
sudo basalith install --without certificate --without firewall \
  --cert /etc/letsencrypt/live/db.example.com/fullchain.pem \
  --key /etc/letsencrypt/live/db.example.com/privkey.pem
```

Then renew with `certbot renew --deploy-hook "basalith cert reload"`. Basalith never takes a port another program listens on: the checks stop first.

## Private network only

Install on the server's Tailscale/WireGuard address (`--ip 100.x.y.z`) and keep 6432 closed at the provider. Only machines on that network connect: Vercel, Netlify, Cloudflare Workers and Lambda cannot.

## After the install

```sh
ssh -L 7400:127.0.0.1:7400 <user>@<server>    # on the user's computer, then open http://localhost:7400
sudo basalith doctor                          # on the server: every check, with the fix
sudo basalith project create myapp            # prints DATABASE_URL and DIRECT_URL once
```

The console is never exposed to the Internet. Next: the `basalith-connect` skill.

## When a check fails

The installer prints the cause, the action, and `/var/log/basalith/install.log`. Search the exact message in https://basalith.dev/docs/troubleshooting/before-installation/ or `installation-steps/`. Never delete `/etc/basalith/basalith.conf`: it holds passwords Postgres keeps.

| Symptom | Usual cause |
|---|---|
| `nc -vz` times out from the computer | 6432 closed at the hosting provider |
| Port 80 check fails with a domain | 80 closed at the provider, Cloudflare proxy on, or another program on 80 |
| DNS check fails | `A` record missing, not propagated, or proxied |
| `install.sh` stops before downloading | no terminal: use the unattended form |
