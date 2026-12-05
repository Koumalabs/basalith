---
title: Pool settings
description: Change the PgBouncer pool size, reserve, mode and client limit, and the Postgres connection maximum.
sidebar:
  order: 9
---

Five connection settings can be changed after installation: four PgBouncer settings, applied without cutting anyone off, and the Postgres maximum, which restarts Postgres. You change them from the console or with `basalith pool`.

## The settings

| Setting | Option | `basalith.conf` key | Default | Range | Applies to |
|---|---|---|---|---|---|
| Pool size | `--size` | `BASALITH_POOL_SIZE` | 10 | 1 to 500 | each database |
| Reserve | `--reserve` | `BASALITH_POOL_RESERVE` | 5 | 0 to 100 | each database |
| Mode | `--mode` | `BASALITH_POOL_MODE` | `transaction` | `transaction` or `session` | the whole server |
| Max clients | `--clients` | `BASALITH_POOL_CLIENTS` | 1000 | 10 to 3000 | the whole server |
| Postgres maximum | `--max-connections` | `BASALITH_PG_MAX_CONNECTIONS` | 100 | 20 to 1000 | the whole server |

- **Pool size**: the most connections a pool opens to Postgres. There is one pool per database and per account.
- **Reserve**: extra connections, opened when a client waits.
- **Mode**: `transaction` shares connections better; `session` keeps a server connection for each client as long as it stays connected, so the pool fills up faster. The migrations access (`DIRECT_URL`) stays in session mode.
- **Max clients**: the connections the pooler accepts, all databases together.
- **Postgres maximum**: Postgres's `max_connections`.

## What a change costs

| Change | Effect on your applications |
|---|---|
| Pool size, reserve, mode, max clients | none: PgBouncer reloads its configuration, nobody is cut off |
| Postgres maximum, in `transaction` mode | Postgres restarts; requests through PgBouncer wait a few seconds, none is refused |
| Postgres maximum, in `session` mode | Postgres restarts; all databases are cut off for a few seconds |

When you switch from `transaction` to `session` mode, the connections already open finish in transaction mode; new ones go to session mode.

## From the console

Open a database, then **Connection pool** (under **Access**). The **Pool settings** card shows the values in effect; the settings are the same for every database.

- **Edit** changes the pool size, the reserve, the mode and the max clients. Before you **Apply**, the card shows how many connections the pools could open compared with what Postgres accepts.
- **Change the maximum** changes the Postgres maximum, in a separate panel, because it restarts Postgres.

During the change, the page shows "Applying the change" or "Postgres is restarting", then the result: for a restart, how long requests waited, or how long Postgres was cut off. Each request from the console is applied by root, by `basalith-pool-request.service`. If the page says the server gave no reason, read its log:

```sh
sudo journalctl -u basalith-pool-request
```

## From the command line

Show the values in effect and where each one comes from, `(default)` or `(basalith.conf)` when the key is written there:

```sh
sudo basalith pool show
```

Change one or more settings:

```sh
sudo basalith pool set --size 20 --reserve 10
sudo basalith pool set --mode session
sudo basalith pool set --max-connections 200
```

`pool set` prints a before and after table, then asks `Continue? [y/N]`. With `--max-connections`, the question is preceded by a warning that matches the mode in force at the restart: `Postgres will restart: requests through PgBouncer wait a few seconds, none is refused.` in `transaction` mode, `Postgres will restart: all databases will be cut off for a few seconds.` in `session` mode. When you raise the maximum, Postgres restarts before PgBouncer takes a new mode; when you lower it, after. An empty answer cancels. `--yes` skips the question, for scripts.

### When a change is refused

A change is refused, without touching anything, if:

- the pools could open more connections than Postgres accepts, or PgBouncer would run out of file descriptors. The message gives the number and what to lower: lower the pool size or the reserve, or raise the Postgres maximum first;
- an installation or an update is running (shared lock);
- the settings were changed in the meantime, from the console: run the command again to see the new values.

### Where the values are kept

The new values are written to `/etc/basalith/basalith.conf` only once PgBouncer and Postgres are verified. A failure along the way leaves `basalith.conf` on the old values, and the message says what state PgBouncer and Postgres are in. The next `sudo basalith install` picks up what is written in `basalith.conf`.

Every change, from the console or the command, leaves a line in the system log:

```sh
sudo journalctl -t basalith-pool               # changes made with the command
sudo journalctl -u basalith-pool-request       # changes made from the console
```

## Going back to an earlier version

A Basalith version older than these settings ignores these five keys: its configuration step puts the default values back in PgBouncer and Postgres, even if `basalith.conf` says otherwise.

Back on the current version, `sudo basalith doctor` reports the difference with a **Connection pool settings** line, visible in `doctor` only, as needs attention and never blocking. It names the setting that PgBouncer or Postgres applies and the value in `basalith.conf`. Run the installation to put the values of `basalith.conf` back:

```sh
sudo basalith install
```
