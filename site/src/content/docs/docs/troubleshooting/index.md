---
title: Troubleshooting
description: How to read Basalith's error messages, check a server with doctor, find the logs and report a bug.
sidebar:
  order: 1
  label: Overview
---

When something fails, Basalith tells you why and what to do. This section lists those messages, word for word, grouped by the moment they appear. Search for the text you see on screen: each message, or the situation behind it, is a heading.

- [Before installation](/docs/troubleshooting/before-installation/): `sudo`, and the checks that run before the server is changed (system, Docker, ports, DNS, address, port 80, provided certificate, pooler port).
- [Installation steps](/docs/troubleshooting/installation-steps/): the start of the installation, then steps 1 to 8 (Docker, firewall, certificate, Postgres, pooler, fail2ban, backups and console).
- [After installation](/docs/troubleshooting/after-installation/): `basalith doctor`, settings and modules, adding a domain, alerts, a provided certificate, the console, updates, starting over.

## How to read the installer's messages

When the installer fails, it shows three things:

- **the cause** (in the checks, the "Detail" line);
- **the action** to take;
- the path of the full log, `/var/log/basalith/install.log`.

In these pages, the "Detail", "Action" and "Message" lines copy the program's text word for word. When part of a message changes from one machine to another (a name, a port, an address), it is replaced by `…`.

Each entry has the same shape: what you see, why it happens, and what to do.

A few rules apply to every installation problem:

- **Nothing is changed on the server until the blocking checks pass.** The checks are the first part of the installation (see [Before installation](/docs/troubleshooting/before-installation/)).
- **After a fix, run `sudo basalith install` again.** The steps already done are not redone. In the installation interface, Enter checks again without quitting.
- **Never delete `/etc/basalith/basalith.conf`.** It holds the passwords Basalith generated, which Postgres keeps (see [The configuration has disappeared](/docs/troubleshooting/installation-steps/#the-configuration-has-disappeared)).

## Check the server with basalith doctor

`doctor` checks the whole installation again and tells you what to fix. Run it after a fix, outside the interface, or any time something looks wrong:

```sh
sudo basalith doctor
```

`sudo basalith status` gives a shorter summary of Basalith's state. The messages of `doctor` are explained in [Checks of basalith doctor](/docs/troubleshooting/after-installation/#checks-of-basalith-doctor-and-of-the-end-of-the-installation).

## Where the logs are

| What | Where |
|---|---|
| Installation (output of the commands, with no password and no key) | `/var/log/basalith/install.log` |
| Updates | `/var/log/basalith/upgrade.log` |
| Console | `sudo journalctl -u basalith-console.service -n 50` |
| Alerts check | `sudo journalctl -u basalith-alerts.service` |
| Alerts requests from the console | `sudo journalctl -u basalith-alerts-request` |
| Domain requests from the console | `sudo journalctl -u basalith-domain-request` |
| Postgres and pooler containers | `sudo docker logs --tail 50 basalith-postgres` (or `basalith-pgbouncer`) |
| Docker itself | `sudo journalctl -u docker -n 50` |

## Starting over

If an installation keeps failing for no explainable reason, see [Start over from the beginning](/docs/troubleshooting/after-installation/#start-over-from-the-beginning). It deletes all data.

## Report a bug

If a message is not on these pages, or the action does not fix the problem, open an issue on [GitHub](https://github.com/Koumalabs/basalith/issues). Give:

- the version (`basalith version`);
- the system: distribution, version and architecture (for example Ubuntu 24.04, amd64), and the hosting provider if it may matter;
- the message, exactly as shown, and what you expected;
- the steps to reproduce it;
- the useful lines of `/var/log/basalith/install.log` or of `sudo journalctl -u basalith-console`. **Remove any password, key or connection URL before you paste them.**

Do not report a security vulnerability in an issue: follow [SECURITY.md](https://github.com/Koumalabs/basalith/blob/main/SECURITY.md) for a private report.
