#!/usr/bin/env bash
# uninstall.sh: in the VM, as root. Reproducible steps of the uninstall
# (docs/verify-release.md, step 6).
#
#   /opt/e2e/uninstall.sh snap <file>        state of the machine: units,
#                                            containers, images, ports, firewall
#                                            (nftables and UFW), folders, accounts
#   /opt/e2e/uninstall.sh check keep|delete  checks after "uninstall
#                                            --keep-data" or "--delete-data"
#
# The ssh session that must survive the firewall changes is opened from the
# client container (deploy/e2e/client.sh), like a user's: see
# docs/verify-release.md.
set -uo pipefail
export LC_ALL=C
ok() { printf 'OK    %s\n' "$1"; }
ko() { printf 'FAIL  %s\n' "$1"; FAIL=1; }
FAIL=0
DATA=/var/lib/basalith

cmd=${1:-}; shift || true
case "$cmd" in
snap)
  out=${1:?file}
  {
    echo "## units"; systemctl list-unit-files 'basalith*' --no-legend 2>/dev/null
    echo "## containers"; docker ps -a --format '{{.Names}} {{.Image}} {{.Status}}' 2>/dev/null
    echo "## images"; docker images --digests --format '{{.Repository}}:{{.Tag}} {{.Digest}} {{.ID}}' 2>/dev/null | sort
    echo "## ports"; ss -lntpH | awk '{print $4, $6}' | sort
    echo "## nftables"; nft list tables
    echo "## ufw"; ufw status numbered 2>/dev/null
    echo "## folders"; ls -la $DATA /etc/basalith 2>&1; du -sh $DATA/postgres $DATA/backups 2>/dev/null
    echo "## accounts"; getent passwd basalith basalith-postgres basalith-pgbouncer basalith-logs
    echo "## fail2ban"; systemctl is-active fail2ban; find /etc/fail2ban -name '*basalith*' 2>/dev/null
  } > "$out" 2>&1
  echo "state written to $out" ;;
check)
  mode=${1:?keep|delete}
  n=$(systemctl list-unit-files 'basalith*' --no-legend 2>/dev/null | wc -l)
  [ "$n" = 0 ] && ok "no basalith* unit" || { ko "$n basalith* units left"; systemctl list-unit-files 'basalith*' --no-legend; }
  ls /etc/systemd/system/basalith* >/dev/null 2>&1 && ko "unit files left" || ok "no unit file"
  c=$(docker ps -a --format '{{.Names}}' | grep -c '^basalith-')
  [ "$c" = 0 ] && ok "no basalith-* container" || ko "$c basalith-* containers left"
  i=$(docker images --format '{{.Repository}}:{{.Tag}}' | grep -cE '^(basalith/pgbouncer|postgres):')
  [ "$i" = 0 ] && ok "no basalith/pgbouncer or postgres image" || { ko "$i images left"; docker images --digests; }
  p=$(ss -lntH | awk '{print $4}' | grep -cE ':(6432|7400|5432)$')
  [ "$p" = 0 ] && ok "ss -lnt: no 5432, 6432 or 7400" || { ko "ports still listening"; ss -lntp | grep -E ':(6432|7400|5432) '; }
  nft list table inet basalith >/dev/null 2>&1 && ko "nftables table inet basalith present" || ok "nftables table inet basalith absent"
  [ -e /etc/fail2ban/jail.d/basalith.conf ] && ko "fail2ban jail present" || ok "fail2ban jail absent"
  # With --keep-data, basalith and basalith-postgres stay (they own the kept
  # files), locked and without a shell.
  for u in basalith basalith-postgres basalith-pgbouncer basalith-logs; do
    if [ "$mode" = keep ] && { [ $u = basalith ] || [ $u = basalith-postgres ]; }; then
      st=$(passwd -S $u 2>/dev/null | awk '{print $2}'); sh=$(getent passwd $u | cut -d: -f7)
      [ "$st" = L ] && [ "$sh" = /usr/sbin/nologin ] && ok "account $u kept, locked, $sh" || ko "account $u: state \"$st\", shell \"$sh\""
    else
      getent passwd $u >/dev/null && ko "account $u present" || ok "account $u absent"
    fi
  done
  [ -e /usr/local/bin/basalith ] && ko "binary present" || ok "binary absent"
  if [ "$mode" = keep ]; then
    [ -d $DATA/postgres/18 ] && ok "data kept: $(du -sh $DATA/postgres/18 | cut -f1) in $DATA/postgres/18" || ko "$DATA/postgres/18 absent"
    [ -d $DATA/backups ] && ok "backups kept: $(find $DATA/backups -name '*.dump' | wc -l) files" || ko "$DATA/backups absent"
    ls -la $DATA
  else
    [ -e $DATA ] && { ko "$DATA present"; ls -la $DATA; } || ok "$DATA absent"
  fi
  echo "docker: $(systemctl is-active docker) (kept, decision 4)" ;;
*) sed -n '2,13p' "$0"; exit 2 ;;
esac
exit $FAIL
