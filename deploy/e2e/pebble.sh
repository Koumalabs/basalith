#!/usr/bin/env bash
# pebble.sh: in the VM, as root: start | stop | status | roots <file>
# Pebble runs as a transient systemd unit (lost on reboot: this is intended,
# restarting it after a reboot is an explicit step of the checklist). It
# resolves names through the system resolver (nip.io), and validates HTTP-01
# on the real port 80.
set -euo pipefail
case "${1:-}" in
start)
  systemctl is-active --quiet e2e-pebble && { echo "Pebble is already running"; exit 0; }
  systemd-run --unit=e2e-pebble --collect \
    -E PEBBLE_VA_NOSLEEP=1 -E PEBBLE_WFE_NONCEREJECT=0 -E PEBBLE_AUTHZREUSE=0 \
    /opt/e2e/pebble/pebble -config /opt/e2e/pebble/config.json -strict
  for _ in $(seq 1 30); do
    curl -fsS --cacert /opt/e2e/pebble/certs/pebble.minica.pem https://localhost:14000/dir >/dev/null 2>&1 && { echo "Pebble ready"; exit 0; }
    sleep 0.5
  done
  echo "Pebble does not respond" >&2; journalctl -u e2e-pebble --no-pager | tail -20 >&2; exit 1 ;;
stop)
  systemctl stop e2e-pebble 2>/dev/null || true; echo "Pebble stopped" ;;
status)
  systemctl is-active e2e-pebble || true ;;
roots)
  # Root that signs the issued certificates (different at each start).
  curl -fsS --cacert /opt/e2e/pebble/certs/pebble.minica.pem https://localhost:15000/roots/0 > "${2:?file}"
  echo "root written to $2" ;;
*) echo "usage: $0 start|stop|status|roots <file>" >&2; exit 2 ;;
esac
