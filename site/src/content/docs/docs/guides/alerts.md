---
title: Alerts
description: Get a Telegram or Discord message when your server needs attention.
sidebar:
  order: 10
---

The `alerts` module sends you a message on **Telegram**, on **Discord**, or on both, when something on the server needs your attention. It is the safety net of the modules you disabled: a certificate that expires with nobody renewing it, for example. You need an installed server (see the [Quickstart](/docs/getting-started/quickstart/)), and a Telegram bot or a Discord webhook.

The module is **off** by default, because it needs a channel. You cannot turn it on in the installation interface: you set it up afterward, from the command line or from the console.

## Set up alerts from the command line

```sh
sudo basalith alerts configure telegram   # asks for the bot token, then the chat ID
sudo basalith alerts configure discord    # asks for the channel's webhook URL
sudo basalith alerts test                 # sends a test message on each channel
sudo basalith module enable alerts        # starts the check every 5 minutes
```

To remove a channel:

```sh
sudo basalith alerts remove telegram
```

If you remove the last channel while the module is on, the command warns you: `No channel left: disable the module (sudo basalith module disable alerts) or set up a channel.`

### The values are never arguments

The bot token, the chat ID and the webhook URL are never given on the command line, where they would stay in the shell history. The command asks for them: without echo on a terminal, one per line on standard input otherwise (Telegram: the bot token, then the chat ID; Discord: the webhook URL). For example, from a script:

```sh
printf '%s\n%s\n' "$TOKEN" "$CHAT_ID" | sudo basalith alerts configure telegram
```

### Test a channel

`sudo basalith alerts test` sends a test message on each configured channel and says, for each one, whether it worked and, if not, why. The reasons are listed in [Alerts are not sent](/docs/troubleshooting/after-installation/#alerts-are-not-sent).

## Set up alerts from the console

In the console, open **Server > Alerts**. From this page you can:

- save a channel (Telegram: **Bot token** and **Chat ID**; Discord: **Webhook URL**). When you save the first channel, you can also tick **Turn on monitoring**;
- send a test message on a configured channel (**Send a test message**); the result of the last test stays under the channel;
- remove a channel. Removing the last one also turns monitoring off, after a confirmation;
- turn monitoring on or off (**Monitoring (every 5 minutes)**). It needs at least one channel.

A saved channel shows only "configured": the console never shows a secret again. To change a value, remove the channel, then save it again.

Each request from the console is applied by root, by the service `basalith-alerts-request.service`. The console never touches the secrets file itself. If the page says it got no answer, nothing was done: read the service's log.

```sh
sudo journalctl -u basalith-alerts-request
```

## Where the secrets are kept

The Telegram bot token and the Discord webhook URL are kept in `/etc/basalith/alerts.conf`, readable by root only (mode `0600`), whether you set them up from the command line or the console. They never appear in the logs, in an alert message or in a console URL. `sudo basalith module list` shows only "configured" or "not configured" for each channel.

Alerts only make outgoing HTTPS requests to Telegram and Discord: no port is opened on the server.

## What triggers an alert

- A certificate about to expire, whether Basalith manages it (Let's Encrypt) or you provide it.
- No successful backup for 36 hours (when the `backups` module is on).
- A disk filling up: 80% used on `/var/lib` (20% free) sends one message, with no reminder. At 90% used (10% free), the message is sent again as a problem and repeated every 24 hours. Going from 80% to 90% sends a new message.
- A service that is stopped or restarting in a loop: Postgres, the pooler, and the console if its module is on.
- An update that rolled back.
- With the `cache` module: many failed logins on the cache, a cache that stays full, a Lua script that blocked it, or Valkey restarted because of one. See [The cache alerts](/docs/troubleshooting/after-installation/#the-cache-alerts).
- Memory above 90% for more than 10 minutes.
- Automatic updates that need you (for example an update that was blocked, or a restart that has been pending for more than 24 hours): see [Updates](/docs/guides/updates/).

## How often you are told

A check runs every 5 minutes (`basalith-alerts.timer`).

- A problem that appears sends a message.
- As long as it lasts, a reminder goes out every 24 hours.
- When it disappears (after two clean checks in a row), a "resolved" message says so.
- A problem that comes back within an hour is reopened without a new message.
- At most 4 messages per problem, per channel, per 24 hours.

The certificate follows its own rhythm: one message 14 days before expiry, another at 3 days, then one every day once it has expired.

The state already notified is kept on disk: a restart of the server resends nothing. A send that fails is written to the log, without any secret, and tried again at the next check; it blocks nothing else.

:::note[An installation left open pauses the alerts]
While another Basalith command that changes the machine runs, the alerts check skips its turn. An installation interface left open (forgotten in `tmux`, for example) holds the lock the whole time, so no alert is sent until you close it. See [Another Basalith command is already running](/docs/troubleshooting/after-installation/#another-basalith-command-is-already-running).
:::

:::caution[After a canceled first update to this version]
If a first update to this version is canceled (rolled back), and the old binary then uninstalls Basalith, delete this file by hand, otherwise `systemd-tmpfiles-setup` fails at boot:

```sh
sudo rm /etc/tmpfiles.d/basalith-requests.conf
```
:::

## If alerts do not arrive

Run `sudo basalith alerts test`, then see [Alerts are not sent](/docs/troubleshooting/after-installation/#alerts-are-not-sent).
