# deploy/e2e: end-to-end verification bench

Scripts used to run through [`docs/verify-installer.md`](../../docs/verify-installer.md)
on a disposable local VM, without Let's Encrypt: Lima (Ubuntu 24.04 or 26.04),
Pebble as the ACME authority, `nip.io` as DNS. Nothing the installer installs
itself (Docker, nftables, fail2ban) is preinstalled by these scripts.

| File | Where | Role |
|---|---|---|
| `prepare-vm.sh` | computer | builds Pebble (static Linux binary), copies Pebble, its config, the scripts run in the VM (`/opt/e2e/*.sh`), `basalith`, and sets the dummy "public" address |
| `pebble-config.json` | VM | Pebble on `127.0.0.1:14000`, HTTP-01 on the real port 80, 90-day certificates |
| `pebble.sh` | VM (root) | `start`, `stop`, `status`, `roots <file>` (root of the issued certificates) |
| `block80.sh` | VM (root) | `on`/`off`: simulates port 80 closed at the hosting provider |
| `tui.sh` | VM | drives the full-screen interface in tmux: keys, typing, captures with colors |
| `client.sh` | computer | "the user's computer": container with ssh, psql, nmap, nc; console tunnel |
| `console.mjs` | computer | real browser (Playwright): login, project creation on `/new-database` (name, ORM, connection), request counting; `MODE=status`: count per path on `/server` (70 s) and the home page (20 s), CSP violations, SVG paths, captures |
| `server-status.sh` | computer / VM | v3 ([`docs/verify-server-status.md`](../../docs/verify-server-status.md)): verdict, `1/0`, `pg_sleep`, `pgbench`, pooler errors, duplicates from the copy service, console log, `pg_stat_statements`; passwords read from files |
| `prisma-app/` | client container | Prisma 7 app copied from the console tab: migrations on `DIRECT_URL`, queries on `DATABASE_URL` |
| `reset-vm.sh` | VM (root) | undoes an installation (Docker, fail2ban, accounts, folders, apt cache) when the VM cannot be recreated; refuses to run without the `/etc/basalith-e2e-vm` marker set by `prepare-vm.sh` |
| `upgrade.sh` | VM (root) | plan 4 ([`docs/verify-release.md`](../../docs/verify-release.md)): test table, state before/after, `upgrade --file`, Docker events, fake binary, `kill -9` during `upgrade apply` |
| `uninstall.sh` | VM (root) | plan 4: state of the machine (units, containers, images, ports, nftables, UFW, accounts) and checks after `uninstall --keep-data` / `--delete-data` |
| `modules.sh` | VM (root) | plan 5 ([`docs/verify-modules.md`](../../docs/verify-modules.md)): fake web service on 80 and 443, foreign container, test authority and certificates (valid, expired, wrong domain, wrong key, expiring soon), listening ports, application that talks to the pooler continuously (`app start|stop|report`), fake alerts service and count per 5-minute slice |
| `alerts-mock.py` | VM | fake Telegram and fake Discord on `127.0.0.1:18089`: one line per request (channel, path digest, type, title digest), never the path or the body |
| `final-pass/` | VM (root) | final pass of [`docs/verify-modules.md`](../../docs/verify-modules.md): `kill5.sh` kills `install` as soon as `pgbouncer.ini` carries the new port; `n2b.sh` and `n2c.sh` create projects (console and command line) during `install`; `console_create.py` creates projects through the console API, password read from a file |

## Why a dummy address

The installer's DNS check rightly refuses a domain that points to a private
address: `192-168-64-2.nip.io` fails. Instead of weakening this check, the VM
gets a documentation address (`203.0.113.10`, TEST-NET-3, never routed) on a
`dummy` interface (systemd-networkd, kept across reboots), and the test domain
is `203-0-113-10.nip.io`. Pebble, in the VM, reaches this domain through `lo`.
From the computer, the domain is resolved to the VM's reachable address with
`--add-host` in the client container: the console URLs can be used as they
are, with `sslmode=verify-full`.

## Why a client container

On macOS, the "Local Network" privacy setting can deny a process access to
Lima's network (`No route to host` on 192.168.64.2 while ARP is resolved).
Docker Desktop has access; its containers go out through the host, and the VM
sees the source `192.168.64.1`, as for a connection from the Mac. Never test
through `127.0.0.1`: Lima forwards the guest's ports (5432, 6432, 7400) there
**without going through the firewall**.

## Typical run

```sh
# Computer: the VM (vz, vzNAT network for the client's 192.168.64.2 address)
limactl create --name basalith-e2e --vm-type vz --cpus 4 --memory 4 --disk 20 --tty=false template:ubuntu-26.04
limactl edit basalith-e2e --network vzNAT --tty=false   # then limactl start basalith-e2e
make build-linux
WORK=$(mktemp -d) deploy/e2e/prepare-vm.sh     # VM=basalith-e2e by default

# VM
sudo /opt/e2e/pebble.sh start
/opt/e2e/tui.sh start --acme-directory https://localhost:14000/dir \
  --acme-ca-cert /opt/e2e/pebble/certs/pebble.minica.pem
/opt/e2e/tui.sh type 203-0-113-10.nip.io; /opt/e2e/tui.sh keys Enter
/opt/e2e/tui.sh secret < ~/mot-de-passe          # never on the command line
/opt/e2e/tui.sh shot ~/ecran.ansi                # cat ~/ecran.ansi to see it again in color

# Computer
WORK=… deploy/e2e/client.sh start && WORK=… deploy/e2e/client.sh tunnel
PW=<playwright-core> BASE=http://127.0.0.1:17400 EMAIL=… PASSWORD=… OUT=$WORK node deploy/e2e/console.mjs
```

Pebble's root changes at each start: fetch it (`pebble.sh roots`) for
`sslrootcert`, and add it to the VM's store
(`/usr/local/share/ca-certificates/`, `update-ca-certificates`) so that
`basalith doctor` validates TLS as it does with Let's Encrypt. `cert renew`
takes the same hidden options as `install`: `--acme-directory`,
`--acme-ca-cert`.

## Server status verification (v3)

```sh
# Development stack: console rebuilt, log in a file.
make dev-stack && make build && basalith console > $WORK/console.log 2>&1 &
basalith project create etat9 > $WORK/etat9.env          # 0600, disposable
export BASE=http://127.0.0.1:7400 EMAIL=… ADMIN_PW_FILE=$WORK/admin.pw \
  PROJECT=etat9 PROJECT_ENV=$WORK/etat9.env ADMIN_DSN=… CONSOLE_LOG=$WORK/console.log
deploy/e2e/server-status.sh verdict      # after 3 min
deploy/e2e/server-status.sh errors 200; deploy/e2e/server-status.sh slow 5
deploy/e2e/server-status.sh pgbench 120; deploy/e2e/server-status.sh seclog
PW=<playwright-core> MODE=status PROJECT=- PASSWORD=… OUT=$WORK node deploy/e2e/console.mjs

# VM: the same through the tunnel (BASE=http://127.0.0.1:17400), then
deploy/e2e/server-status.sh badpw 3 && deploy/e2e/server-status.sh pooler 3
sudo PROJECT=e2eapp PROJECT_ENV=~/e2eapp.env /opt/e2e/server-status.sh vm-dup kill
```

The "before v3" comparison is done with the `main` binary built in a
temporary worktree (`git worktree add <tmp> main`), run on another port
(`BASALITH_CONSOLE_LISTEN=127.0.0.1:7401`) against the same stack.

## Release (plan 4)

```sh
# VM: update from v2 to HEAD (v2 does not know "upgrade": the new binary
# gives itself as --file), then rollback
sudo PROJECT_ENV=~/e2eapp.env /opt/e2e/upgrade.sh seed
sudo PROJECT_ENV=~/e2eapp.env /opt/e2e/upgrade.sh run ~/basalith-head
sudo PROJECT_ENV=~/e2eapp.env /opt/e2e/upgrade.sh check
sudo /opt/e2e/upgrade.sh fake /root/fake-basalith && sudo /opt/e2e/upgrade.sh run /root/fake-basalith
sudo DELAY=0.5 /opt/e2e/upgrade.sh kill all ~/basalith-head-b && sudo basalith upgrade --file ~/basalith-head-b --yes

# Computer: version signed by a test key, served to the VM
make release-snapshot
cosign generate-key-pair      # cosign v2.6.5, disposable password
cosign sign-blob --yes --key cosign.key --tlog-upload=false --output-signature checksums.txt.sig dist/checksums.txt
# serve <folder>/latest/download/... and <folder>/download/v0.0.0/...; a copy of
# build/release/install.sh with cosign.pub in place of the heredoc key
python3 -m http.server 8765 --bind 127.0.0.1    # VM: http://host.lima.internal:8765

# VM, in tmux (real terminal); without a terminal: "no terminal" message
curl -fsSL http://host.lima.internal:8765/install-test.sh | BASALITH_BASE_URL=http://host.lima.internal:8765 sh -s -- \
  --acme-directory https://localhost:14000/dir --acme-ca-cert /opt/e2e/pebble/certs/pebble.minica.pem

# VM: uninstall
sudo /opt/e2e/uninstall.sh snap /tmp/before.txt
sudo basalith uninstall --keep-data --yes && sudo /opt/e2e/uninstall.sh check keep
sudo basalith uninstall --delete-data --yes && sudo /opt/e2e/uninstall.sh check delete
```

For the ssh session that must survive the firewall changes, start it from the
client container (`docker exec -d basalith-e2e-client sh -c "ssh
<user>@203-0-113-10.nip.io 'while :; do date +%T; sleep 1; done' >
/work/ssh-hold.log"`) and check that there is no gap in the log.

## Modules (plan 5)

The `install` options that disable a module are passed to the bench as they
are (see [Alongside other services](https://basalith.dev/docs/guides/alongside-other-services/)):

```sh
# VM: an Nginx or a fake service on 80 and 443, a provided certificate, no Basalith firewall
sudo basalith install --yes --without certificate --without firewall \
  --cert <fullchain.pem> --key <privkey.pem> \
  --domain 203-0-113-10.nip.io --email toi@exemple.com < ~/mot-de-passe
```

- Without the `certificate` module, the installer contacts no ACME authority:
  Pebble, `--acme-directory` and `--acme-ca-cert` are not used, and
  `block80.sh` changes nothing (the "Port 80" check is replaced by the
  "Provided certificate" check).
- The provided certificate must cover the VM's domain, be valid and come with
  its key; `sudo basalith cert reload` reloads it after a renewal.
- With the `firewall` module, never test through `127.0.0.1` (see above): the
  rule also applies to the ports in the `--open-ports` list.
- `sudo basalith alerts test` talks to the Telegram and Discord APIs: on a VM
  with no outbound access, it writes `network unreachable` for each channel.

### Plan 5 bench (`modules.sh`)

```sh
# VM: coexistence
sudo /opt/e2e/modules.sh web on && sudo /opt/e2e/modules.sh foreign on && sudo /opt/e2e/modules.sh certs
sudo basalith install --yes --without certificate --without firewall \
  --cert /opt/e2e/fourni/valide/fullchain.pem --key /opt/e2e/fourni/valide/privkey.pem \
  --domain 203-0-113-10.nip.io --email toi@exemple.com < ~/mot-de-passe

# VM: an application connected during a switch (URL read from the file,
# created as 0600: the shell that redirects opens it with its own umask)
(umask 077; sudo basalith project create e2eapp > ~/e2eapp.env)
sudo PROJECT_ENV=~/e2eapp.env /opt/e2e/modules.sh app start
sudo basalith module enable certificate --yes --acme-directory https://localhost:14000/dir \
  --acme-ca-cert /opt/e2e/pebble/certs/pebble.minica.pem
sudo /opt/e2e/modules.sh app report      # successful queries, errors, connection failures

# VM: alerts to the fake service. Test values in 0600 files, one per line,
# never as an argument.
sudo /opt/e2e/modules.sh mock start
sudo sh -c 'basalith alerts configure telegram < /root/e2e-telegram'
sudo sh -c 'basalith alerts configure discord < /root/e2e-discord'
sudo sh -c 'echo BASALITH_ALERTS_API_URL=\"http://127.0.0.1:18089\" >> /etc/basalith/alerts.conf'
sudo basalith module enable alerts --yes && sudo basalith alerts test
sudo /opt/e2e/modules.sh count <epoch>   # requests per 5-minute slice, by channel and by type
```

`BASALITH_ALERTS_API_URL` only accepts a loopback address and is only written
by hand in `alerts.conf` (`alerts configure` never sets it).
