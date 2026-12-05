#!/usr/bin/env bash
# kill5.sh: runs install --yes and kills it (SIGKILL, the whole group) as soon
# as pgbouncer.ini carries the new listen_port, before PgBouncer restarts.
INI=/etc/basalith/pgbouncer/pgbouncer.ini
NEW=$1
setsid basalith install --yes --acme-directory https://localhost:14000/dir --acme-ca-cert /opt/e2e/pebble/certs/pebble.minica.pem < /dev/null > /root/i6-kill.log 2>&1 &
PID=$!
for _ in $(seq 1 3000); do
  if grep -qE "^listen_port *= *$NEW\$" $INI; then
    kill -KILL -- -$PID; echo "killed at $(date +%T.%N | cut -c1-12) (ini: listen_port = $NEW)"; break
  fi
  sleep 0.01
done
wait $PID 2>/dev/null; echo "install exit code: $?"
