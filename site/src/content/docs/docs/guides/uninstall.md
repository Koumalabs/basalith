---
title: Uninstall
description: Remove Basalith from a server, keeping your databases and backups or deleting everything.
sidebar:
  order: 12
---

`basalith uninstall` removes Basalith from the server. You choose what happens to the data: keep Postgres 18 and the backups, so that a new installation finds them again, or delete everything.

## Run the uninstall

```sh
sudo basalith uninstall --keep-data      # keeps Postgres 18 and the backups
sudo basalith uninstall --delete-data    # deletes everything
```

Without either option, on a terminal, the command asks: `What should happen to the data (Postgres databases and backups)? Type "keep" or "delete": `. Without a terminal, one of the two options is required. They exclude each other.

The command then asks you to confirm by typing the server's domain name, or its IP address on a server without a domain (`To confirm, type db.example.com: `). Anything else stops it: `confirmation does not match: nothing was removed`. `--yes` skips this confirmation; without a terminal, `--yes` is required.

The uninstall does not run while an update or another Basalith command that changes the machine is running: wait for it to finish, then run it again.

## What is removed

The systemd units, the containers, the images Basalith pinned, the firewall rules Basalith set up, Basalith's fail2ban jail and filter, the configuration, the system accounts, then the binary. Packages and files that Basalith did not put on the server are never removed.

:::caution[The firewall]
With UFW, only Basalith's rules are removed (none if the SSH ports cannot be found: the message says so, and you remove them yourself). Without UFW, Basalith's own firewall (nftables) goes, and the server is left with no firewall at all. The command says so and gives the commands to put one back:

```sh
sudo apt-get install ufw
sudo ufw allow <SSH port>/tcp
sudo ufw enable
```
:::

An error on one item does not stop the others: they are all listed at the end.

## What stays

The command ends with a list, `Left on this server:`, with one line for each item below that applies.

- **Docker.** Basalith never removes it. The line depends on what Basalith knows:
  - Basalith installed Docker: `Basalith installed Docker. To remove it: sudo apt-get purge <the packages Basalith installed>`.
  - Docker was there before: `Docker was already there before Basalith: left as is.`
  - A server installed by an older version, where Basalith cannot tell: `Docker stays installed. If you installed it only for Basalith, you can remove it with your package manager.`
- **Docker's apt source and key** (`/etc/apt/sources.list.d/docker.sources` and `/etc/apt/keyrings/docker.asc`), when Basalith wrote them or cannot tell: `Docker apt source and key (...): kept: Docker needs them for its updates.` A source or key that was already there is yours and is not listed.
- **The packages Basalith installed** for the protection module (fail2ban, python3-systemd, nftables): `fail2ban, python3-systemd: installed by Basalith. To remove: sudo apt-get purge fail2ban python3-systemd`. The command names only packages Basalith recorded installing. On a server installed by an older version, it only says `<packages>: left installed. Basalith cannot tell whether it installed them.` and gives no command. A package that was already there is yours and is not listed. Only Basalith's jail and filter go.
- **What Basalith did not set up**: a certificate you provided (`Your certificate (...) was not touched.`), your own firewall rules, your containers. See [Uninstalling, with these modules](/docs/guides/alongside-other-services/#uninstalling-with-these-modules) for a server where modules were disabled, and for Basalith folders that are symbolic links.
- **With `--keep-data`**:
  - the Postgres data and the backups, listed at the end under `Data kept, with its configuration:`, followed by `sudo basalith install will pick them up as they are.`;
  - the configuration, kept next to the data (`/var/lib/basalith/basalith.conf.kept`);
  - the two accounts that own the kept data, `basalith-postgres` and `basalith`, locked and without a shell. Deleting them would free their identifier, which another account could take over. A new installation finds the same account, so Postgres starts again on the kept data.
- **With `--delete-data`**, a backups folder set outside `/var/lib/basalith` (`BASALITH_BACKUP_DIR`) is left in place, and the command says so: `Backups left in place, outside /var/lib/basalith: <folder>`.

## Install again later

After `--keep-data`, run the installation again on the same server: it finds the data and the configuration.

```sh
sudo basalith install
```

If something fails, see [Troubleshooting after the installation](/docs/troubleshooting/after-installation/).
