---
name: basalith-migrate
description: Use when moving a Postgres database from another provider (Supabase, Neon, AWS RDS, Railway, Render, Heroku, DigitalOcean, Fly, a self-managed Postgres) to a Basalith server, or when planning that move, estimating its downtime, or fixing a pg_dump or pg_restore that fails against Basalith.
---

# Migrate a Postgres database to Basalith

Basalith exposes only its pooler (PgBouncer, port 6432, TLS). Postgres itself listens on `127.0.0.1`, and each project's role is the owner of its database, never a superuser. So a migration is a **dump and restore through the session alias** (`DIRECT_URL`, database `<name>_migrate`), with writes stopped on the source during the final copy. Logical replication from outside is not possible.

Docs: https://basalith.dev/docs/guides/connect-an-app/ and https://basalith.dev/llms-full.txt

## Before anything: check the blockers on the source

Run on the source (its direct URL, see the table below):

```sh
psql "$SOURCE_URL" -Atc "select version()"
psql "$SOURCE_URL" -Atc "select pg_size_pretty(pg_database_size(current_database()))"
psql "$SOURCE_URL" -Atc "select e.extname, n.nspname from pg_extension e join pg_namespace n on n.oid = e.extnamespace where e.extname <> 'plpgsql' order by 1"
psql "$SOURCE_URL" -Atc "show search_path"
psql "$SOURCE_URL" -Atc "select schemaname, tablename, policyname, roles from pg_policies order by 1, 2"
psql "$SOURCE_URL" -Atc "select event_object_schema, event_object_table, trigger_name from information_schema.triggers where event_object_schema not in ('public') order by 1, 2"
```

The server needs free disk for the restored data plus its indexes, and the nightly backup: compare the source size with `df -h /var/lib` on the server.

Compare the extensions with what Basalith accepts (Postgres 18, official image, owner role):

| Extension | On Basalith |
|---|---|
| `uuid-ossp`, `pgcrypto`, `pg_trgm`, `citext`, `hstore`, `ltree`, `unaccent`, `btree_gin`, `btree_gist`, `fuzzystrmatch`, `intarray`, `cube`, `isn`, `lo`, `seg`, `tablefunc`, `tcn`, `tsm_system_rows`, `tsm_system_time`, `dict_int` | yes: the project role creates them itself |
| `pg_stat_statements` | already installed by Basalith in `public` |
| `vector` (pgvector), `postgis`, `pg_cron`, `timescaledb`, `pg_graphql`, `pgsodium`, `pg_net`, `supabase_vault` | **no**: `extension "…" is not available` |
| `postgres_fdw`, `dblink` and other untrusted extensions | **no**: `Must be superuser to create this extension` |

**If the app uses an extension from the "no" rows, stop and tell the user before going further.** Do not drop the columns, indexes or functions that need it to make the restore pass: that silently loses data or features. Name the extension, the tables that use it, and let the user decide.

## Source connection: the direct one, never a transaction pooler

`pg_dump` needs a session. Use:

| Source | URL to dump from |
|---|---|
| Supabase | the direct connection (`db.<ref>.supabase.co:5432`, IPv6) or the **session** pooler (port 5432 on `pooler.supabase.com`); never port 6543 |
| Neon | the host **without** `-pooler` in its name |
| RDS, DigitalOcean, Render, Railway, Heroku, Fly | the external/public connection string they give |

The `pg_dump`/`pg_restore` client must be at least as new as the source server; version 18 (same as Basalith) works for every source. Without it locally: `docker run --rm -v "$PWD:/w" -w /w postgres:18 pg_dump …`.

## Target URL: what libpq needs

Take `DIRECT_URL` from the project's Connect panel (or `sudo basalith project create <name>` on the server). For `psql`, `pg_dump` and `pg_restore` (libpq):

- **server with a domain** (`sslmode=verify-full`): append `&sslrootcert=system` (libpq 16 or later; the pg_dump 18 above is). Without it, libpq fails with `root certificate file "~/.postgresql/root.crt" does not exist`.
- **server without a domain** (`sslmode=require`): use it as is.

Never use `DATABASE_URL` (transaction mode) for the restore.

## Steps

1. **Create a fresh project** for the target (`sudo basalith project create shop`, or **New database** in the console). Restore only into an empty project: to start over, delete it and create it again (or create `shop_try2`), never `DROP SCHEMA public CASCADE` (it hits `pg_stat_statements`, which the role does not own).
2. **Recreate the extensions in the same schemas as the source**, so that the dump's qualified names (`extensions.gin_trgm_ops`, `extensions.uuid_generate_v4()`) resolve:
   ```sh
   psql "$TARGET_DIRECT_URL" -v ON_ERROR_STOP=1 \
     -c 'create schema if not exists extensions' \
     -c 'create extension if not exists "uuid-ossp" with schema extensions' \
     -c 'create extension if not exists pg_trgm with schema extensions' \
     -c 'create extension if not exists citext with schema public'
   ```
3. **Copy the source `search_path`** if it is not `"$user", public` (Supabase has `extensions` in it). Set it before the app connects: the pooler keeps idle server connections up to 60 s with the old value.
   ```sh
   psql "$TARGET_DIRECT_URL" -c 'alter database <database> set search_path = "$user", public, extensions'
   ```
4. **Dump** (custom format; select schemas with `--schema` when the source holds provider schemas):
   ```sh
   pg_dump "$SOURCE_URL" --format=custom --file=app.dump              # Neon, RDS, plain Postgres
   pg_dump "$SOURCE_URL" --format=custom --schema=public --file=app.dump   # Supabase: add --schema=<yours> for each schema of your own
   ```
   With `--schema`, **no extension is dumped**: step 2 is what creates them.
5. **Filter the list**, so the restore does not try to create the schemas that already exist:
   ```sh
   pg_restore --list app.dump | grep -v -E 'SCHEMA - (public|extensions) |COMMENT - SCHEMA public|EXTENSION - |COMMENT - EXTENSION ' > app.list
   ```
6. **Restore** through the session alias, without owners and grants (the source's roles do not exist here):
   ```sh
   pg_restore --no-owner --no-privileges --use-list=app.list --jobs=4 --dbname="$TARGET_DIRECT_URL" app.dump
   ```
   Do not add `--exit-on-error`: read every printed `ERROR:` instead (with `--jobs`, the final `errors ignored on restore: N` can count one error twice). Each one must be explained to the user; none is "harmless" by default. Keep `--jobs` at 4 or less (one pool per database of 10 connections + 5 in reserve by default).
7. **Check** on both sides: exact `count(*)` of the main tables, `last_value` of each sequence against `max(id)`, a query that uses each extension, and `\dx`.
8. **Run `sudo basalith backup run`** on the server once the data is in, so a first backup exists before the switch.

## Supabase: what does not come with you

| Source object | On Basalith | What to do |
|---|---|---|
| roles `anon`, `authenticated`, `service_role` | do not exist; the project role cannot create roles | policies `TO authenticated`/`anon` fail with `role "authenticated" does not exist`. These errors are expected: list each failed policy for the user, with its `USING` expression, as the authorization the app must now enforce itself. Do not create stub roles or a stub `auth.uid()` without the user's decision |
| `auth.uid()`, `auth.jwt()`, JWT claims | nothing sets `request.jwt.claim.*` | authorization moves into the app (or a function reading `current_setting('app.user_id', true)`, set with `SET LOCAL` in each transaction: transaction mode keeps no session state) |
| RLS | the app connects as the **owner**, which bypasses RLS unless `FORCE ROW LEVEL SECURITY` | say so explicitly: RLS that protected data from the browser no longer protects anything by itself |
| triggers on `auth.users` (often `handle_new_user`, which fills `public.profiles`) | not carried: they live on a table of the `auth` schema | from the trigger query above, tell the user which ones the app must replace |
| `auth.users` and the Auth service, `storage`, realtime, edge functions | not part of Postgres here | if tables reference `auth.users`, copy that table in a second dump (`--table` cancels `--schema` in one `pg_dump`), restored first: see below. Plan the auth replacement separately |

When foreign keys point to `auth.users`, copy it after step 3 and before step 6:

```sh
psql "$TARGET_DIRECT_URL" -c 'create schema if not exists auth'
pg_dump "$SOURCE_URL" --format=custom --table=auth.users --file=users.dump
pg_restore --no-owner --no-privileges --dbname="$TARGET_DIRECT_URL" users.dump
```

Supabase's `auth.users` has more columns, triggers and defaults than the app needs; read the errors of this restore the same way.

## Downtime

The copy is not live: between the final dump and the switch of `DATABASE_URL`, writes on the source are lost. Do a full rehearsal into a throwaway project first and time it (dump + restore + checks). For the final run: stop writes (maintenance mode, or `alter database … set default_transaction_read_only = on` on the source and end the sessions), dump, restore, check, switch the variables in the hosting platform, redeploy. Keep the source read-only for a while as the way back.

## After the switch

- Set `DATABASE_URL` (app) and `DIRECT_URL` (migrations) in the hosting platform; with Prisma, `migrate deploy` only. See the `basalith-connect` skill.
- Pick the app region closest to the server: every query pays the round trip.
- Apps that used `LISTEN`, session locks or `SET` outside a transaction need `DIRECT_URL` or changes (transaction mode).

## Common mistakes

| Mistake | Symptom |
|---|---|
| Dumping through a transaction pooler (Supabase 6543, Neon `-pooler`) | `pg_dump` errors or hangs on prepared statements / `SET` |
| `verify-full` without `sslrootcert=system` with libpq | `root certificate file … does not exist` |
| Restoring through `DATABASE_URL` | session-level commands of `pg_restore` break |
| Extensions not created first, or in another schema | `type "public.citext" does not exist`, `operator class "extensions.gin_trgm_ops" does not exist` |
| `search_path` not copied | app errors `operator does not exist: text % unknown`, `function uuid_generate_v4() does not exist` |
| Silently dropping a pgvector or PostGIS column | data lost: stop and ask instead |
