#!/usr/bin/env bash
# block80.sh: in the VM, as root: on | off
# Simulates "port 80 closed at the hosting provider": a separate nftables table
# (inet e2e_block80, priority -10, before any other) drops TCP packets to
# port 80, including those from Pebble that arrive through lo.
set -euo pipefail
case "${1:-}" in
on)  nft -f - <<'NFT'
table inet e2e_block80 {
  chain input { type filter hook input priority -10; policy accept; tcp dport 80 drop; }
}
NFT
     echo "port 80 blocked" ;;
off) nft delete table inet e2e_block80 2>/dev/null || true; echo "port 80 unblocked" ;;
*) echo "usage: $0 on|off" >&2; exit 2 ;;
esac
