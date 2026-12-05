#!/usr/bin/env bash
# n2c.sh: one project creation per second (console and command line) for
# 25 s; at t=3 s, pooler port changed by hand and install --yes.
U=$SUDO_USER
( for i in $(seq 1 25); do sudo -u $U python3 /tmp/console_create.py /home/$U.guest/mot-de-passe w$i 2>&1 | grep -v ^session; sleep 1; done ) > /root/n2c-console.log &
CP=$!
( for i in $(seq 1 25); do t=$(date +%T.%N | cut -c1-12); if basalith project create k$i >/dev/null 2>/root/n2c.err; then echo "$t cli k$i ok"; else echo "$t cli k$i FAILED $(head -1 /root/n2c.err | cut -c1-120)"; fi; sleep 1; done ) > /root/n2c-cli.log &
LP=$!
sleep 3
sed -i 's/^BASALITH_POOLER_PORT="6432"/BASALITH_POOLER_PORT="6433"/' /etc/basalith/basalith.conf
echo "install started at $(date +%T.%N | cut -c1-12)"
basalith install --yes < /dev/null > /root/n2c-install.log 2>&1; echo "install finished at $(date +%T.%N | cut -c1-12), code $?"
echo "PgBouncer restarted at $(docker inspect -f '{{.State.StartedAt}}' basalith-pgbouncer)"
wait $CP $LP
paste -d'\n' /root/n2c-console.log /root/n2c-cli.log | sed '/^$/d' | sort -k1,1
