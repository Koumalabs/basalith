---
title: Restricted accounts
description: Give a dashboard, an external backup or a contractor its own Postgres account, with only the privileges it needs.
sidebar:
  order: 2
---

Your application connects with the database's owner role. For any other use (an external backup, a dashboard, a contractor), create a restricted account instead of sharing those URLs. You need a database and access to [the console](/docs/guides/console/).

## Create an account

1. Open the database in the console, then **Accounts** (under **Access** in the sidebar).
2. Click **New account**.
3. **Account name**: lowercase letters, digits and `_`, starting with a letter, 21 characters at most. The Postgres role is `<database>.<name>`, for example `myapp.backup`.
4. Choose the privileges:

   | Choice | What the account can do |
   |---|---|
   | **Read-only** | Read all tables and views, including ones created later |
   | **Read and write data** | Read, add, edit and delete rows in all tables, never the structure |
   | **Custom** | Table by table, four privileges to choose from: Read, Add, Edit, Delete. A table created later is not included |

5. **Connection limit**: a whole number from 1 to 20 (2 by default).
6. Click **Create**.

The account connects through the pooler, over TLS, like the application.

:::caution[Shown once]
The password and the URLs are shown only at creation and at regeneration. Copy them before you close the panel.
:::

The credentials panel gives:

- **Password**;
- **Application URL**: the pooler in transaction mode (database `<database>`);
- **pg_dump URL (session)**: the `<database>_migrate` alias, in session mode, which `pg_dump` needs;
- **pg_dump command**: a backup command ready to copy.

## Manage an account

The **Accounts** page lists the accounts with their open connections. The menu of each account offers **Edit**, **Regenerate password** and **Delete**.

- **Edit**: the privileges are removed then granted again, in a single transaction.
- **Regenerate password**: a new password replaces the old one, and the open connections of the account are cut.
- **Delete**: type the account's role to confirm. Its open connections are cut, its privileges removed, then the role disappears. The application and the other accounts stay connected.

The privileges are read again from Postgres each time the page is shown.

## Example: an external backup

A **Read-only** account (for example `myapp.backup`) and the session alias `<database>_migrate` are enough for a full `pg_dump`. The panel gives the command; it looks like this:

```sh
pg_dump --format=custom --file=myapp.dump \
  "postgresql://myapp.backup:<password>@db.example.com:6432/myapp_migrate?sslmode=verify-full&sslrootcert=system"
```

`sslrootcert=system` makes pg_dump verify the server with the system's certificates (pg_dump 16 or later). The **pg_dump URL** and the **pg_dump command** of the panel have it; the **Application URL** does not.

On a server without a domain, the URL uses `sslmode=require` instead (see [TLS and certificate verification](/docs/guides/connect-an-app/#tls-and-certificate-verification)).

:::note
A table with row-level security makes this dump fail. The **Accounts** page warns you: "pg_dump will fail: table ... has row-level security enabled".
:::

## Good to know

### `SECURITY DEFINER` functions and `PUBLIC` privileges

When an account is created or changed, Basalith removes from `PUBLIC` the right to call the `SECURITY DEFINER` functions that do not belong to a superuser. An indirect call by another account (view, column default, policy) can then fail. The application (the owner role) is not affected.

The page also reports the `SECURITY DEFINER` functions created afterward, and the privileges granted to everyone (`PUBLIC`) on tables, schemas, the database and large objects (the latter combined in a single line). They are removed only if you click **Restrict**. Beyond 200 lines of the same kind, a last line counts the others: restrict the first ones to see the next ones.

### Accounts changed by hand

- **Login removed by hand.** An account whose login was removed by hand (`NOLOGIN`, `CONNECT` privilege removed, a password expiration date, `CONNECTION LIMIT 0`) can be neither changed nor regenerated: the console would give the login back. The page marks it "Login removed by hand" and offers only **Delete**. Delete it, then create it again to reopen it.
- **Changed outside the console.** Editing such an account starts from its effective privileges, shown as **Custom**; saving replaces them. A table whose schema it no longer had is not picked up, and neither is "add" on a table whose sequence it no longer had. An account changed in a way Basalith does not repair can only be deleted.

### Deleting a database

Deleting a database deletes its accounts. An account that owns objects in another database blocks the deletion until you sort that out by hand. A superuser account blocks it too, until you set it back to `NOSUPERUSER` by hand. The `<database>.*` roles without Basalith's mark are never touched.

### Restoring a database

`sudo basalith restore <database> --replace` reapplies the accounts' privileges, never wider than before:

- an account changed by hand comes back with its real privileges;
- an account whose login was removed by hand (same cases as above) is not reapplied, and neither is an account with dangerous attributes (superuser, `BYPASSRLS`, membership in another role, and so on);
- the tables that disappeared are listed; a **Custom** account whose tables all disappeared keeps only the right to connect.

A restore into a new database copies no account. See [Backups and restore](/docs/guides/backups-and-restore/).
