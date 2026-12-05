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

The systemd units, the containers, the images, the firewall rules Basalith set up, Basalith's fail2ban jail and filter, the configuration, the system accounts, then the binary.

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

- **Docker.** It is a system package you may use elsewhere. The final message gives the command to remove it:

  ```sh
  sudo apt-get purge docker-ce docker-ce-cli containerd.io docker-buildx-plugin
  ```

  (or `docker.io`, depending on how Docker was installed).
- **The fail2ban package**, installed by Basalith: only its jail and filter go. To remove the package: `sudo apt-get purge fail2ban`.
- **What Basalith did not set up**: a certificate you provided (`Your certificate (...) was not touched.`), your own firewall rules, your containers. See [Uninstalling, with these modules](/docs/guides/alongside-other-services/#uninstalling-with-these-modules) for a server where modules were disabled, and for Basalith folders that are symbolic links.
- **With `--keep-data`**:
  - the Postgres data and the backups, listed at the end under `Data kept, with its configuration:`;
  - the configuration, kept next to the data (`/var/lib/basalith/basalith.conf.kept`): `sudo basalith install` on the same server picks them up as they are;
  - the two accounts that own the kept data, `basalith-postgres` and `basalith`, locked and without a shell. Deleting them would free their identifier, which another account could take over.
- **With `--delete-data`**, a backups folder set outside `/var/lib/basalith` (`BASALITH_BACKUP_DIR`) is left in place, and the command says so: `Backups left in place, outside /var/lib/basalith: <folder>`.

## Install again later

After `--keep-data`, run the installation again on the same server: it finds the data and the configuration.

```sh
sudo basalith install
```

If something fails, see [Troubleshooting after the installation](/docs/troubleshooting/after-installation/).
