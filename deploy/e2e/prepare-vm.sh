#!/usr/bin/env bash
# prepare-vm.sh: run on the computer (macOS or Linux).
# Prepares the disposable Lima VM for the verification checklist
# (docs/verify-installer.md):
#   1. builds Pebble (test ACME CA) as a static Linux binary;
#   2. copies Pebble, its configuration, the scripts run in the VM
#      (/opt/e2e/*.sh, see README.md) and the basalith binary;
#   3. gives the VM a documentation "public" address (TEST-NET-3) on a dummy
#      interface, so that the installer's DNS check, which rightly refuses a
#      private address, can pass without changing its code (see README.md,
#      "Why a dummy address").
#
# Nothing is installed that the installer installs itself (Docker, nftables,
# fail2ban).
set -euo pipefail

VM=${VM:-basalith-e2e}
WORK=${WORK:?WORK: disposable working folder (for example a temporary folder)}
PUBLIC_IP=${PUBLIC_IP:-203.0.113.10}
ARCH=${ARCH:-arm64}
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)

mkdir -p "$WORK/src" "$WORK/gomod" "$WORK/out"
if [ ! -d "$WORK/src/pebble" ]; then
  git clone -q --depth 1 https://github.com/letsencrypt/pebble.git "$WORK/src/pebble"
fi
(cd "$WORK/src/pebble" && GOMODCACHE="$WORK/gomod" CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" \
  go build -o "$WORK/out/pebble" ./cmd/pebble)

test -x "$repo/bin/basalith-linux-$ARCH" || { echo "run this first: make build-linux" >&2; exit 1; }

limactl copy "$WORK/out/pebble" "$VM:/tmp/pebble"
limactl copy -r "$WORK/src/pebble/test/certs" "$VM:/tmp/pebble-certs"
limactl copy "$here/pebble-config.json" "$VM:/tmp/pebble-config.json"
# Scripts that README.md runs in the VM under /opt/e2e.
vm_scripts="pebble.sh block80.sh tui.sh server-status.sh reset-vm.sh upgrade.sh uninstall.sh modules.sh alerts-mock.py"
limactl shell "$VM" -- mkdir -p /tmp/e2e-scripts
for s in $vm_scripts; do
  limactl copy "$here/$s" "$VM:/tmp/e2e-scripts/$s"
done
limactl copy "$repo/bin/basalith-linux-$ARCH" "$VM:/tmp/basalith"

limactl shell "$VM" -- sudo bash -euo pipefail -c "
  install -d -m 0755 /opt/e2e/pebble
  install -m 0755 /tmp/pebble /opt/e2e/pebble/pebble
  rm -rf /opt/e2e/pebble/certs && cp -r /tmp/pebble-certs /opt/e2e/pebble/certs
  install -m 0644 /tmp/pebble-config.json /opt/e2e/pebble/config.json
  for s in $vm_scripts; do install -m 0755 /tmp/e2e-scripts/\$s /opt/e2e/\$s; done
  # Marker of the disposable VM: reset-vm.sh refuses to run without it.
  echo 'Basalith verification VM (deploy/e2e/prepare-vm.sh)' > /etc/basalith-e2e-vm
  # Fake public address, kept after a reboot (systemd-networkd).
  cat > /etc/systemd/network/10-e2e-public.netdev <<NETDEV
[NetDev]
Name=e2epub0
Kind=dummy
NETDEV
  cat > /etc/systemd/network/10-e2e-public.network <<NETWORK
[Match]
Name=e2epub0

[Network]
Address=$PUBLIC_IP/32
NETWORK
  networkctl reload
  for _ in 1 2 3 4 5 6 7 8 9 10; do ip -br addr show e2epub0 2>/dev/null | grep -q $PUBLIC_IP && break; sleep 1; done
  ip -br addr show e2epub0
"
limactl shell "$VM" -- bash -c 'install -m 0755 /tmp/basalith ~/basalith'
echo "VM ready: domain $(echo "$PUBLIC_IP" | tr . -).nip.io points to $PUBLIC_IP"
