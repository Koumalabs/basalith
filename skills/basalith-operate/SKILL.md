---
name: basalith-operate
description: Use when running a Basalith server day to day - checking its health, creating or deleting databases, backing up or restoring a database, updating or rolling back Basalith, tuning the connection pool, opening a firewall port, adding a domain, setting up Telegram or Discord alerts, enabling the Valkey cache, or reading an error from `basalith doctor`.
---

# Operate a Basalith server

Everything runs on the server, as root, with the `basalith` binary. Each command explains its failures and gives the next action: read its output before trying something else.

Docs: https://basalith.dev/docs/reference/cli/ and https://basalith.dev/llms-full.txt

## Rules for an agent

- **Ask before any command that cuts connections or deletes data**: `restore --replace`, `project delete`, `project reset-password`, `uninstall`, `pool set --max-connections`, `module disable`. Say what it cuts and for how long.
- Never edit `/etc/basalith/basalith.conf` by hand when a command does the change; never delete it.
- Never `docker exec` into `basalith-postgres` to change roles, databases or `pg_hba`: Basalith keeps their state and `doctor` will report the drift.
- Passwords and connection URLs are printed once: hand them to the user, never write them to a file or a log.

## Health first

```sh
sudo basalith status     # short summary
sudo basalith doctor     # every check, with the fix for each failure
```

| Log | Where |
|---|---|
| install / upgrade | `/var/log/basalith/install.log`, `/var/log/basalith/upgrade.log` |
| console | `sudo journalctl -u basalith-console -n 50` |
| backups | `sudo journalctl -u basalith-backup -n 50` |
| Postgres, pooler | `sudo docker logs --tail 50 basalith-postgres` (or `basalith-pgbouncer`) |

## Databases

```sh
sudo basalith project list                    # size, open connections, tables
sudo basalith project create myapp            # prints DATABASE_URL and DIRECT_URL once
sudo basalith project reset-password myapp    # new URLs; cuts the old password's connections
sudo basalith project delete myapp            # asks to type the name (--confirm myapp skips it)
```

Names: lowercase letters, digits, `_`, starting with a letter, 41 characters max, not `pg_*` nor `*_migrate`. Restricted accounts (read-only, per table) are created in the console: database > **Accounts**.

## Backups and restore

Nightly at 03:00 (server time), one `pg_dump` per database, kept 14 days in `/var/lib/basalith/backups/<db>/`. `upgrade` also backs up everything first.

```sh
sudo basalith backup run                      # now
sudo basalith backup list [myapp]
sudo basalith restore myapp                   # latest backup -> NEW project myapp_restore_<today>, new password
sudo basalith restore myapp 20261203          # latest backup of that UTC day
sudo basalith restore myapp --into myapp_before_migration
sudo basalith restore myapp --replace         # in place, same password; typed confirmation; cuts connections
```

Default to a restore into a new project: it never touches the original. Use `--replace` only when the user asked to overwrite. A restore into a new project copies no restricted account.

Off-site copy: set `BASALITH_S3_ENDPOINT`, `BASALITH_S3_BUCKET`, `BASALITH_S3_ACCESS_KEY`, `BASALITH_S3_SECRET_KEY` (all four, or none) in `/etc/basalith/basalith.conf`. Retention: `BASALITH_BACKUP_RETENTION_DAYS`.

## Updates

```sh
tmux new -s upgrade        # an SSH drop does not stop the update, but you lose its output
sudo basalith upgrade      # verifies the signature, backs up, replaces, checks; rolls back if it does not start
```

- Refused with `Nothing was changed: first fix ...`: fix that, or `--allow-unhealthy` if the fix is in the new version.
- Roll back: `sudo basalith upgrade --version vX.Y.Z --allow-downgrade`.
- The rollback covers the binary and configuration, not data: the pre-update backup is the only recourse for data.
- Basalith installs its own security updates by itself once a day (module `updates`).
- The console has the same update behind a button (**Server > Updates**). Postgres, PgBouncer and Valkey are updated with Basalith, never on their own.
- It never restarts the server. A new Postgres makes requests through PgBouncer wait a few seconds (transaction mode) or cuts them off (session mode); a new PgBouncer closes the open connections; a new Valkey keeps its keys. Say so before running it.

## Connection pool

```sh
sudo basalith pool show
sudo basalith pool set --size 20 --reserve 10     # per database; reloaded, nobody is cut
sudo basalith pool set --clients 2000             # whole server
sudo basalith pool set --mode session             # whole server; one Postgres connection per client
sudo basalith pool set --max-connections 200      # restarts Postgres: ask first
```

Defaults: size 10, reserve 5, transaction mode, 1000 clients, Postgres max 100. `pool set` prints a before/after table and asks to confirm; it refuses, without changing anything, a change whose pools could open more connections than Postgres accepts, and says what to lower.

## Firewall, domain, modules

```sh
sudo basalith firewall                       # what is open, published by Docker, or blocked
sudo basalith firewall open 8080             # never opens Postgres or the console
sudo basalith firewall close 8080
sudo basalith domain set db.example.com      # server installed without a domain; needs port 80 and the A record
sudo basalith module list
sudo basalith module enable cache            # Valkey on 6380; open 6380 at the hosting provider too
sudo basalith module disable backups
```

Modules: `certificate`, `firewall`, `protection`, `backups`, `cache`, `console`, `alerts`, `updates`. Changing one never restarts PgBouncer. The hosting provider's firewall is separate: opening a port on the server does not open it there.

After `domain set`, apps on `sslmode=require` or `no-verify` keep working; apps pinned to `basalith-server.pem` stop connecting. Give every app the new URLs (domain, `sslmode=verify-full`) from the Connect panel.

## Alerts and cache

```sh
sudo basalith alerts configure telegram      # or discord; the token is asked for, never an argument
sudo basalith alerts test
sudo basalith cache create shop-production   # one access per app environment; prints REDIS_URL once
sudo basalith cache list
```

The cache is for caching and rate limiting only (no queues, no durable sessions). `REDIS_URL` uses `rediss://` (TLS); an access only sees keys that start with `<name>:`.

## Console

Never exposed to the Internet. From the user's computer: `ssh -L 7400:127.0.0.1:7400 <user>@<server>`, then http://localhost:7400. Lost administrator password: `sudo basalith admin reset-password <email>`.

## Internal passwords

```sh
sudo basalith passwords rotate    # administrators of Postgres, PgBouncer and the cache
```

For a leaked `basalith.conf` (the cache one works from the Internet). Prints no password; the console restarts; `DATABASE_URL`, `DIRECT_URL` and `REDIS_URL` do not change. Killed halfway: run it again.

## Uninstall

```sh
sudo basalith uninstall --keep-data      # keeps Postgres data and backups
sudo basalith uninstall --delete-data    # deletes everything: confirm with the user twice
```

Docker stays installed.
