---
title: Install on a private network
description: Make the server reachable only through Tailscale, WireGuard, NetBird or another VPN, with the pooler port kept off the Internet.
sidebar:
  order: 5
---

Instead of exposing Postgres to the Internet, you can make the server reachable only through a private network: Tailscale, Headscale, NetBird, ZeroTier, or WireGuard you set up yourself. Your applications and your computer join that network, and nobody else even sees the pooler port. This page uses the [installation without a domain](/docs/guides/without-a-domain/), with the server's VPN address.

:::caution[Serverless platforms cannot reach the server this way]
Only machines on the VPN can connect: another server, a container that runs the VPN client, your computer. A serverless platform (Vercel, Netlify, Cloudflare Workers, AWS Lambda) is not on your private network.
:::

## 1. Install the VPN on the server

Install and connect the VPN client on the server first, and note the server's address on that network:

- with Tailscale, `tailscale ip -4` gives it (an address in `100.64.0.0/10`);
- with WireGuard, it is the address of the `wg0` interface.

## 2. Install Basalith with the VPN address

The installer detects the address of the default route, which is the public one: give the VPN address yourself.

```sh
echo 'administrator password' | sudo basalith install --yes \
  --email you@example.com --ip 100.101.102.103
```

In the installation interface, leave the **Domain** field empty and replace the IP address that is filled in.

The **Address** check reads `100.101.102.103 is a private address: only machines on the same local network or VPN can reach this server`. That is expected, not a failure. The certificate Basalith makes names this address, and the connection URLs use it.

## 3. Test the pooler port through the VPN

From your computer, connected to the same network, run the `nc` command the installer shows:

```sh
nc -vz 100.101.102.103 6432
```

A connection that comes through the VPN is accepted.

## 4. Keep the pooler port closed at your hosting provider

The `firewall` module opens the pooler port on every interface of the server, the public one included. It is your hosting provider's firewall that keeps it off the Internet:

- keep `6432/tcp` (or the pooler port you chose) **closed** in your hosting provider's firewall;
- port 80 does not need to be open either: without a domain, Basalith does not call Let's Encrypt;
- keep SSH reachable, or reach it through the VPN.

## 5. Open the console

The console stays behind the SSH tunnel, as on any server (see [Through an SSH tunnel](/docs/guides/console/#through-an-ssh-tunnel)).

With Tailscale, `--tailscale` at installation also makes the console listen on the Tailscale address (the end of the installation shows it), and the `firewall` module then accepts all traffic that comes in through `tailscale0`. If Tailscale is not running, the installer refuses: `Tailscale is not running on this server.`, with the action `Run sudo tailscale up, or run again without --tailscale.`

## Connect your applications

The server has no domain, so its certificate is self-signed: each tool needs the `sslmode` given in [Connect your applications](/docs/guides/without-a-domain/#connect-your-applications). The Connect page of the console gives the right URLs.

## If the VPN address changes

A new Tailscale node, for example, gets a new address. Move the server to it as described in [Change the IP address](/docs/guides/without-a-domain/#change-the-ip-address), then copy the new URLs into your applications.
