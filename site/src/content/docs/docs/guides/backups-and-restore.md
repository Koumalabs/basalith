---
title: Backups and restore
description: How the nightly backups work, how to run one by hand, and how to restore a database into a new project or in place.
sidebar:
  order: 7
---

Basalith backs up every database each night, keeps the backups for 14 days, and can restore any of them into a new project or in place of the original database. This page covers the `backups` module, which is on by default.

## The automatic backups

Every night at 03:00 (server time, with up to 30 minutes of random delay), the timer `basalith-backup.timer` runs `basalith backup run`. It backs up:

- every project database;
- the `basalith` database, which holds the console's data.

Each backup is a `pg_dump` custom-format dump, written to `/var/lib/basalith/backups/<database>/<database>-<YYYYMMDDTHHMMSSZ>.dump`. The time in the file name is in UTC.

At the start of each run, the backups older than the retention period are deleted, database by database. The most recent backup of each database is always kept, however old it is, except for a project deleted from the console: see [When a database is deleted](#when-a-database-is-deleted).

The console shows the schedule on each database's **Backups** page (under **Monitor**): `Every night at 03:00 · kept 14 days`. Right after the installation, it says `No backups yet. The first one runs tonight at 03:00.`

`sudo basalith upgrade` also backs up all the databases before it changes anything (see [Updates](/docs/guides/updates/)).

### Backups and disk space

A nightly run does three things in this order:

1. It deletes the backups older than the retention period, keeping the most recent backup of each database.
2. Before each dump, it checks the free space of the disk that holds the backup folder. A dump needs about the size of the last backup of that database, plus 20%.
3. It writes the dump, unless it would leave less than 10% of the disk free. A database with no backup yet is backed up when at least 10% of the disk is free.

When a dump is skipped, the run fails, so `sudo basalith doctor` and the alerts tell you. The message reads like this:

```text
Backup of myapp failed: not enough disk space: this backup needs about 1.2 GB, 900 MB free on /var/lib/basalith/backups, and 10% of the disk must stay free. Free up space or grow the disk, then try again.
```

What to do: free up space or enlarge the disk, then run `sudo basalith backup run`. A shorter retention (`BASALITH_BACKUP_RETENTION_DAYS`) also frees space at the next run.

The backup runs at a low priority (`Nice=10`, best-effort I/O class, priority 7), so it gives way to your applications for the processor, and for the disk where the I/O scheduler supports priorities. `pg_dump` runs inside the Postgres container: the lower priority applies to writing the dump file and to the S3 upload, not to Postgres reading the data.

### Settings

These keys go in `/etc/basalith/basalith.conf`:

| Key | Default | What it does |
|---|---|---|
| `BASALITH_BACKUP_DIR` | `/var/lib/basalith/backups` | folder of the backups |
| `BASALITH_BACKUP_RETENTION_DAYS` | `14` | days a backup is kept; an integer of at least 1 |

### A copy to S3-compatible storage

Each backup can also be sent to an S3-compatible bucket after it is written. Set these keys in `/etc/basalith/basalith.conf`:

| Key | Required |
|---|---|
| `BASALITH_S3_ENDPOINT` | yes: `host`, `host:port` or `https://host`; `http://` turns TLS off |
| `BASALITH_S3_BUCKET` | yes |
| `BASALITH_S3_ACCESS_KEY` | yes |
| `BASALITH_S3_SECRET_KEY` | yes |
| `BASALITH_S3_REGION` | no |
| `BASALITH_S3_PREFIX` | no |

Give all four required keys or none: otherwise the configuration is refused with `incomplete S3 configuration, missing: ...`. Objects are named `<prefix>/<database>/<file>`. The rotation applies to the local folder only.

A failed upload makes the backup run fail (`Sending <database> to S3 failed: ...`), and also stops `basalith upgrade` before it changes anything.

## Run a backup now

```sh
sudo basalith backup run
```

For each database, the command prints the file written and its size, followed by `, sent to S3` when the copy is configured:

```text
Backup of myapp: /var/lib/basalith/backups/myapp/myapp-20261205T101500Z.dump (1.2 MB)
```

If a backup is already running (the nightly one, for example), the command refuses with `A backup is already running.`: wait for it to finish (`systemctl status basalith-backup`), then run it again. When a database fails, the others are still backed up; the command exits with an error and points to the log:

```sh
sudo journalctl -u basalith-backup
```

## List the backups

```sh
sudo basalith backup list          # all databases
sudo basalith backup list myapp    # one database
```

```text
DATABASE  DATE              SIZE
myapp     2026-12-05 03:14  1.2 MB
```

The date is shown in the server's time zone.

In the console, each database's **Backups** page lists its backups with their date and size, and the restore command to copy for each one.

## Restore into a new project

By default, a restore never touches the original database: it creates a new project next to it.

```sh
sudo basalith restore myapp
```

This restores the most recent backup of `myapp` into a new project `myapp_restore_<YYYYMMDD>`, where the date is today's date (the day you restore, in UTC), not the date of the backup. The new project gets its own password, shown only once with its connection URLs.

To choose the backup, add a second argument:

```sh
sudo basalith restore myapp 20261203                            # the most recent backup of that day (UTC)
sudo basalith restore myapp myapp-20261203T030512Z.dump         # one file, by its name
```

A file is given by its name alone, without a folder: it must be in the database's backups folder, owned by root, and not writable by the group or others. Before any change, the command checks that the file really is a dump of this database.

To name the new project yourself, use `--into`:

```sh
sudo basalith restore myapp --into myapp_before_migration
```

`--into` is also how you get around a default name that is too long for a project name, or a project that already exists (`project myapp_restore_20261205 already exists.`).

No account of the database is copied into the new project: `No account is copied: create them again on the Accounts page.` (see [Restoring a database](/docs/guides/restricted-accounts/#restoring-a-database)).

If the restore fails, the half-restored project is deleted, and the message gives the cause.

## Replace a database with a backup

`--replace` puts a backup in place of the project's database. The project keeps its name, its role and its password, so applications reconnect with their current URL.

```sh
sudo basalith restore myapp --replace
sudo basalith restore myapp 20261203 --replace
```

The command asks you to type the database name to confirm: `Type myapp to replace the myapp database with the backup of <date>: `. Anything else cancels: `Canceled: nothing was changed.`

What happens:

1. The backup is restored into a temporary database. If this fails, the temporary database is dropped and `myapp` still holds its original data.
2. The connections to `myapp` are cut (in PgBouncer and in Postgres), then, in one transaction, the old database is renamed `myapp_rold` and the restored one takes the name `myapp`. The project is never left without a database.
3. PgBouncer resumes.
4. The permissions of the database's restricted accounts are applied again on the restored database, and the command lists them (`Account permissions reapplied: ...`). Tables that are not in the backup are removed from the accounts that had them.
5. The old copy is deleted. If the accounts could not be read before the swap, `myapp_rold` is kept instead, and the message says how to drop it.

During the whole replacement, creating and deleting projects is blocked. At the end, the command prints `Database myapp replaced with the backup of <date>.` and the connection URLs, with `PASSWORD` in place of the password, which did not change (`sudo basalith project reset-password myapp` generates a new one).

`--into` and `--replace` exclude each other.

:::caution[Applications are disconnected]
Step 2 cuts every open connection to the database. Plan the replacement for a moment when your applications can reconnect.
:::

When a step after the swap fails (an account whose permissions could not be set again, an old copy that could not be deleted, PgBouncer still paused), the message says what is true of each database and the command to run. Follow it, then check the server with `sudo basalith doctor`.

## When a database is deleted

Deleting a database from the console offers to **Keep the backups** for the retention period, in `/var/lib/basalith/backups/<database>`. Unchecked, the folder is deleted with the database. While they are kept, you can restore them into a new project with `sudo basalith restore <database>`.

When the console deletes a project and keeps its backups, it marks their folder. The nightly rotation then deletes them as they pass the retention period, the most recent one included, and removes the empty folder. Until then, `sudo basalith doctor` lists the folder under **Old backups** (`folders without a project (project deleted?)`). A project created again under the same name takes the folder back at its next backup.

`sudo basalith project delete` does not mark the folder: its backups follow the usual rotation, which always keeps the most recent one. Delete the folder yourself when you no longer need it.

## Turn the backups off

```sh
sudo basalith module disable backups
```

Without the module, there is no nightly backup: back up yourself, if you want to. `doctor`, `status` and the console show "backups disabled", and the Backups page gives the command to turn them back on:

```sh
sudo basalith module enable backups
```

## How backups are watched

- `sudo basalith doctor` reports a database with no backup, or whose last backup is too old, with the action to run `sudo basalith backup run`, then read `sudo journalctl -u basalith-backup -n 50`.
- A database created since the last night is not reported: doctor shows `<name>: first backup tonight at 3:00` until its first backup. To back it up right away, run `sudo basalith backup run`.
- With the `alerts` module, no successful backup for 36 hours sends an alert (see [Alerts](/docs/guides/alerts/)).
