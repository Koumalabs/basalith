#!/usr/bin/env bash
# client.sh: on the computer. "The user's computer" for the tests done "from
# the outside".
#
# Why a container: on macOS, the "Local Network" privacy setting denies the
# agent's processes access to 192.168.64.0/24 (connect fails with EHOSTUNREACH,
# "No route to host", even with ARP resolved), while Docker Desktop is allowed.
# The container goes out through the host: the VM sees the source 192.168.64.1,
# exactly like a connection from the Mac. --add-host makes the test domain
# resolve to the VM's reachable address, without touching the Mac's /etc/hosts:
# the console URLs can be used as they are.
#
#   client.sh start    starts the container (alpine + ssh, psql, nmap, nc)
#   client.sh exec ... runs a command in the container
#   client.sh tunnel   opens the ssh -L tunnel shown by the installer, published
#                      on the Mac's 127.0.0.1:17400 (7400 is taken by Lima's
#                      port forwarding, which bypasses the firewall)
#   client.sh stop     removes the container
set -euo pipefail
NAME=basalith-e2e-client
VM_IP=${VM_IP:-192.168.64.2}
DOMAIN=${DOMAIN:-203-0-113-10.nip.io}
WORK=${WORK:?WORK: working folder shared with the container}
KEY=${KEY:-$HOME/.lima/_config/user}
SSH_USER=${SSH_USER:-$(id -un)}
case "${1:-}" in
start)
  docker rm -f $NAME >/dev/null 2>&1 || true
  docker run -d --name $NAME --add-host "$DOMAIN:$VM_IP" \
    -p 127.0.0.1:17400:17400 -v "$WORK:/work" -v "$KEY:/key:ro" \
    alpine:3.22 sleep infinity >/dev/null
  docker exec $NAME sh -c 'apk add -q openssh-client postgresql17-client nmap nmap-ncat >/dev/null &&
    install -d -m 700 /root/.ssh && install -m 600 /key /root/.ssh/id &&
    printf "Host *\n  IdentityFile /root/.ssh/id\n  StrictHostKeyChecking accept-new\n  UserKnownHostsFile /work/known_hosts\n" > /root/.ssh/config'
  echo "client ready: $NAME" ;;
exec) shift; docker exec -i $NAME "$@" ;;
tunnel)
  docker exec -d $NAME ssh -N -o ExitOnForwardFailure=yes -L 0.0.0.0:17400:127.0.0.1:7400 "$SSH_USER@$DOMAIN"
  sleep 2; docker exec $NAME sh -c 'nc -z 127.0.0.1 17400 && echo "tunnel open: http://127.0.0.1:17400 on the Mac"' ;;
stop) docker rm -f $NAME >/dev/null; echo "client removed" ;;
*) echo "usage: $0 start|exec|tunnel|stop" >&2; exit 2 ;;
esac
