#!/usr/bin/env bash
# n2b.sh: an install --yes that redoes all the steps (port list changed by
# hand, without changing the pooler or Postgres port) during project creations
# through the console and through the command line.
sed -i 's/^BASALITH_FIREWALL_EXTRA_PORTS=""/BASALITH_FIREWALL_EXTRA_PORTS="8443"/' /etc/basalith/basalith.conf
echo "install started at $(date +%T.%N | cut -c1-12)"
( basalith install --yes < /dev/null > /root/n2b-install.log 2>&1; echo "install finished at $(date +%T.%N | cut -c1-12), code $?" ) &
IP=$!
( names=""; for i in $(seq 1 40); do names="$names cb$i"; done
  sudo -u "$SUDO_USER" python3 /tmp/console_create.py "/home/$SUDO_USER.guest/mot-de-passe" $names ) > /root/n2b-console.log 2>&1 &
CP=$!
for i in $(seq 1 10); do
  t=$(date +%T.%N | cut -c1-12); if basalith project create lb$i > /dev/null 2>/root/n2b-cli.err; then echo "$t cli lb$i ok"; else echo "$t cli lb$i FAILED $(head -1 /root/n2b-cli.err)"; fi
done > /root/n2b-cli.log
wait $IP; wait $CP
echo "console: $(grep -c ' 201 ' /root/n2b-console.log) created, $(grep -cE ' (4|5)[0-9][0-9] ' /root/n2b-console.log) failures; from $(sed -n 2p /root/n2b-console.log | cut -d' ' -f1) to $(tail -1 /root/n2b-console.log | cut -d' ' -f1)"
echo "cli: $(grep -c ' ok$' /root/n2b-cli.log) created, $(grep -c FAILED /root/n2b-cli.log) failures; from $(head -1 /root/n2b-cli.log | cut -d' ' -f1) to $(tail -1 /root/n2b-cli.log | cut -d' ' -f1)"
grep -E "FAILED| (4|5)[0-9][0-9] " /root/n2b-console.log /root/n2b-cli.log | head -5
sed -n '/^Installation/,$p' /root/n2b-install.log | grep -E "✓|✗" 
for n in $(seq 1 40 | sed 's/^/cb/') $(seq 1 10 | sed 's/^/lb/'); do grep -q "^${n}_migrate *=" /etc/basalith/pgbouncer/aliases/projects.ini || echo "alias missing: $n"; done; echo "aliases checked"
