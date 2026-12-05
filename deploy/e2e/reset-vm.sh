#!/usr/bin/env bash
# reset-vm.sh: in the VM, as root. Undoes a Basalith installation to run the
# checklist again from a state close to a new machine, when the VM cannot be
# recreated. Also removes what the installer installed (Docker, fail2ban,
# python3-systemd) and empties the apt cache, so that the duration measured
# next includes the downloads. nftables stays: it comes with the Ubuntu image.
set -euo pipefail
# Purges Docker and the accounts: only in the disposable VM prepared by prepare-vm.sh.
[ -f /etc/basalith-e2e-vm ] || { echo "reset-vm.sh: /etc/basalith-e2e-vm is missing, this is not the verification VM (run prepare-vm.sh): nothing was done" >&2; exit 1; }
units="basalith-console.service basalith-backup.timer basalith-cert-renew.timer basalith-firewall.service basalith-backup.service basalith-cert-renew.service basalith-pooler-log.service basalith-log-trim.timer basalith-log-trim.service"
systemctl disable --now $units 2>/dev/null || true
for u in $units; do rm -f /etc/systemd/system/$u; done
systemctl daemon-reload
command -v docker >/dev/null && docker rm -f basalith-postgres basalith-pgbouncer 2>/dev/null || true
systemctl stop fail2ban docker docker.socket containerd 2>/dev/null || true
DEBIAN_FRONTEND=noninteractive apt-get purge -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin \
  docker-ce-rootless-extras docker-compose-plugin fail2ban python3-systemd >/dev/null 2>&1 || true
DEBIAN_FRONTEND=noninteractive apt-get autoremove -y -qq --purge >/dev/null 2>&1 || true
apt-get clean
rm -rf /var/lib/docker /var/lib/containerd /etc/docker /root/.docker /etc/fail2ban /var/lib/fail2ban \
  /etc/apt/sources.list.d/docker.sources /etc/apt/keyrings/docker.asc
apt-get update -qq
nft delete table inet basalith 2>/dev/null || true
nft delete table inet f2b-table 2>/dev/null || true
for u in basalith basalith-pgbouncer basalith-postgres basalith-logs; do userdel "$u" 2>/dev/null || true; groupdel "$u" 2>/dev/null || true; done
groupdel docker 2>/dev/null || true
rm -rf /etc/basalith /var/lib/basalith /var/lib/basalith-pooler-log /var/log/basalith /usr/local/bin/basalith /usr/local/bin/basalith.previous
echo "VM reset (except Pebble and the e2epub0 address)"
