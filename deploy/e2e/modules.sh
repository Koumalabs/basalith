#!/usr/bin/env bash
# modules.sh: in the VM, as root. Test bench of plan 5
# (docs/verify-modules.md): modules, provided certificate, firewall, local
# Postgres and alerts.
#
#   modules.sh web on|off        fake web service on 80 and 443 (python3
#                                http.server, units e2e-web80 and e2e-web443)
#   modules.sh foreign on|off    foreign Docker container "autre-app"
#   modules.sh certs             test authority and four certificates for
#                                DOMAIN under /opt/e2e/fourni/{valide,expire,domaine,cle}/
#                                (fullchain.pem, privkey.pem); the authority is
#                                added to the system store
#   modules.sh certs bientot     /opt/e2e/fourni/bientot/: key of "valide",
#                                certificate valid for 2 days (certificate alert)
#   modules.sh listen <port>     small HTTP service on 0.0.0.0:<port> (unit e2e-listen-<port>)
#   modules.sh unlisten <port>
#   modules.sh app start|stop|report
#                                "the application": container e2e-app (Postgres
#                                image, host network) that talks to the pooler
#                                through DOMAIN, like an outside client. One
#                                persistent connection runs SELECT 1 every
#                                100 ms, and a new connection is opened every
#                                second; errors are counted separately. The URL
#                                comes from PROJECT_ENV (output of "basalith
#                                project create"), variable APP_URL
#                                (DATABASE_URL by default); it goes through an
#                                environment file (0600), mounted in the
#                                container and read inside it: never through the
#                                command line, nor through the container
#                                configuration (docker inspect).
#   modules.sh mock start|stop   fake Telegram and Discord (alerts-mock.py) on 127.0.0.1:18089
#   modules.sh count [since]     requests received by the fake service, by slice
#                                of 5 min since <since> (epoch; default the first
#                                request), by channel and by type
set -uo pipefail
export LC_ALL=C.UTF-8
# Authority added to the system store, services on 80 and 443, rm -rf: only in
# the disposable VM prepared by prepare-vm.sh, like reset-vm.sh.
[ -f /etc/basalith-e2e-vm ] || { echo "modules.sh: /etc/basalith-e2e-vm is missing, this is not the verification VM (run prepare-vm.sh): nothing was done" >&2; exit 1; }
DOMAIN=${DOMAIN:-203-0-113-10.nip.io}
E2E=/opt/e2e
PROVIDED=$E2E/fourni
APPDIR=/var/lib/e2e-app
MOCKDIR=/var/lib/e2e-alertes

unit_up() { # unit_up <unit> <command...>
  local u=$1; shift
  systemctl is-active --quiet "$u" && { echo "$u is already running"; return 0; }
  systemctl reset-failed "$u" 2>/dev/null || true
  systemd-run --unit="$u" --collect "$@" >/dev/null && echo "$u started"
}
cnt() { local n; n=$(grep -c "$@" 2>/dev/null); echo "${n:-0}"; }
unit_down() { systemctl stop "$1" 2>/dev/null || true; echo "$1 stopped"; }

sign() { # sign <folder> <name in the certificate> <certificate key> <written key> [dates]
  local d=$1 cn=$2 key=$3 out=$4; shift 4
  mkdir -p "$d"
  openssl req -new -key "$key" -subj "/CN=$cn" -out "$d/req.csr" 2>/dev/null
  printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\nbasicConstraints=CA:FALSE\n' "$cn" > "$d/ext.cnf"
  openssl x509 -req -in "$d/req.csr" -CA "$PROVIDED/ca/ca.pem" -CAkey "$PROVIDED/ca/ca.key" \
    -CAcreateserial -extfile "$d/ext.cnf" "$@" -out "$d/cert.pem" 2>/dev/null
  cat "$d/cert.pem" "$PROVIDED/ca/ca.pem" > "$d/fullchain.pem"
  install -m 0600 "$out" "$d/privkey.pem"
  rm -f "$d/req.csr" "$d/ext.cnf"
  echo "$d : $(openssl x509 -in "$d/cert.pem" -noout -subject -enddate | tr '\n' ' ')"
}

# app_env: libpq environment file (0600) taken from PROJECT_ENV, read by
# ". /app/env" in the container: each value is quoted for the shell.
app_env() {
  local var=${APP_URL:-DATABASE_URL} u
  u=$(sed -n "s/^$var=//p" "${PROJECT_ENV:?PROJECT_ENV: output of basalith project create}" | head -1)
  [ -n "$u" ] || { echo "$var is missing from $PROJECT_ENV" >&2; exit 1; }
  install -d -m 0700 $APPDIR
  umask 077
  printf '%s' "$u" | python3 -c '
import sys, shlex, urllib.parse as p
u = p.urlsplit(sys.stdin.read())
for k, v in [("PGHOST", u.hostname), ("PGPORT", str(u.port or 5432)),
             ("PGUSER", p.unquote(u.username)), ("PGPASSWORD", p.unquote(u.password)),
             ("PGDATABASE", u.path.lstrip("/")), ("PGSSLMODE", "verify-full"),
             ("PGSSLROOTCERT", "/app/roots.pem"), ("PGCONNECT_TIMEOUT", "3"),
             ("PGAPPNAME", "e2e-app")]:
    print(k + "=" + shlex.quote(v))' > $APPDIR/env
  echo "application: $(grep -E '^PG(HOST|PORT)=' $APPDIR/env | tr '\n' ' ')"
}

cmd=${1:-}; shift || true
case "$cmd" in
web)
  case "${1:-}" in
  on) install -d /var/lib/e2e-web && echo "fake service" > /var/lib/e2e-web/index.html
      unit_up e2e-web80 -p WorkingDirectory=/var/lib/e2e-web python3 -m http.server 80
      unit_up e2e-web443 -p WorkingDirectory=/var/lib/e2e-web python3 -m http.server 443 ;;
  off) unit_down e2e-web80; unit_down e2e-web443 ;;
  *) echo "web on|off" >&2; exit 2 ;;
  esac ;;
foreign)
  case "${1:-}" in
  on) docker rm -f autre-app >/dev/null 2>&1; docker run -d --name autre-app --restart unless-stopped busybox sleep infinity ;;
  off) docker rm -f autre-app ;;
  *) echo "foreign on|off" >&2; exit 2 ;;
  esac ;;
certs)
  # Private keys: never readable by everyone, even for a moment (before chmod or rm).
  umask 077
  if [ "${1:-}" = bientot ]; then
    # Same key as "valide", valid for 2 days: "certificate" alert (3-day step).
    sign "$PROVIDED/bientot" "$DOMAIN" "$PROVIDED/valide/privkey.pem" "$PROVIDED/valide/privkey.pem" -days 2
    exit 0
  fi
  rm -rf "$PROVIDED"; install -d -m 0755 "$PROVIDED/ca"
  openssl ecparam -name prime256v1 -genkey -noout -out "$PROVIDED/ca/ca.key" 2>/dev/null
  openssl req -x509 -new -key "$PROVIDED/ca/ca.key" -subj "/CN=e2e test authority" -days 30 \
    -addext basicConstraints=critical,CA:TRUE -addext keyUsage=critical,keyCertSign,cRLSign \
    -out "$PROVIDED/ca/ca.pem" 2>/dev/null
  chmod 0600 "$PROVIDED/ca/ca.key"
  kd=$(mktemp -d)
  openssl ecparam -name prime256v1 -genkey -noout -out "$kd/k1.pem" 2>/dev/null
  openssl ecparam -name prime256v1 -genkey -noout -out "$kd/k2.pem" 2>/dev/null
  sign "$PROVIDED/valide" "$DOMAIN" "$kd/k1.pem" "$kd/k1.pem" -days 20
  sign "$PROVIDED/expire" "$DOMAIN" "$kd/k1.pem" "$kd/k1.pem" -not_before 20250101000000Z -not_after 20250201000000Z
  sign "$PROVIDED/domaine" db.exemple.com "$kd/k1.pem" "$kd/k1.pem" -days 20
  sign "$PROVIDED/cle" "$DOMAIN" "$kd/k1.pem" "$kd/k2.pem" -days 20
  rm -rf "$kd"
  # The system store is readable by everyone: the authority's copy is 0644.
  install -m 0644 "$PROVIDED/ca/ca.pem" /usr/local/share/ca-certificates/e2e-fourni.crt
  update-ca-certificates >/dev/null 2>&1 && echo "test authority added to the system store" ;;
listen)
  p=${1:?port}; install -d /var/lib/e2e-web && echo "port $p" > /var/lib/e2e-web/index.html
  unit_up "e2e-listen-$p" -p WorkingDirectory=/var/lib/e2e-web python3 -m http.server "$p" --bind 0.0.0.0 ;;
unlisten) unit_down "e2e-listen-${1:?port}" ;;
app)
  case "${1:-}" in
  start)
    app_env
    # Accepted roots: the test authority and, if Pebble runs, its root (the
    # certificate module replaces the provided certificate with Pebble's).
    cat "$PROVIDED/ca/ca.pem" > $APPDIR/roots.pem
    if systemctl is-active --quiet e2e-pebble; then
      curl -fsS --cacert $E2E/pebble/certs/pebble.minica.pem https://localhost:15000/roots/0 >> $APPDIR/roots.pem
    fi
    rm -f $APPDIR/persist.out $APPDIR/persist.err $APPDIR/new.log
    img=$(docker inspect -f '{{.Config.Image}}' basalith-postgres)
    docker rm -f e2e-app >/dev/null 2>&1
    # Persistent connection: a single psql session receives SELECT 1 every
    # 100 ms; one line "1" per successful query, errors on stderr.
    # New connections: one per second, "ok" or "error" per line.
    docker run -d --name e2e-app --network host \
      -v $APPDIR:/app "$img" bash -c '
        set -a; . /app/env; set +a
        date +%s > /app/started
        ( while :; do echo "select 1;"; sleep 0.1; done | psql -XAtq -v ON_ERROR_STOP=1 > /app/persist.out 2> /app/persist.err
          echo "persistent psql finished: code $? at $(date +%s)" >> /app/persist.err ) &
        while :; do
          if out=$(psql -XAtqc "select 1" 2>&1) && [ "$out" = 1 ]; then echo "$(date +%s) ok"; else echo "$(date +%s) error $(printf %s "$out" | head -1)"; fi >> /app/new.log
          sleep 1
        done' >/dev/null && echo "application started (container e2e-app)" ;;
  stop) docker rm -f e2e-app >/dev/null 2>&1; echo "application stopped" ;;
  report)
    t0=$(cat $APPDIR/started 2>/dev/null || echo 0)
    echo "duration: $(( $(date +%s) - t0 )) s; container: $(docker inspect -f '{{.State.Status}}' e2e-app 2>/dev/null || echo absent)"
    echo "persistent connection: $(cnt -x 1 $APPDIR/persist.out) successful queries, $(cnt . $APPDIR/persist.err) error lines"
    [ -s $APPDIR/persist.err ] && sed 's/^/  | /' $APPDIR/persist.err | head -5
    echo "new connections: $(cnt ' ok$' $APPDIR/new.log) succeeded, $(cnt ' error' $APPDIR/new.log) failed"
    grep ' error' $APPDIR/new.log 2>/dev/null | head -5 | sed 's/^/  | /' ;;
  *) echo "app start|stop|report" >&2; exit 2 ;;
  esac ;;
mock)
  case "${1:-}" in
  start) install -d -m 0700 $MOCKDIR; unit_up e2e-alerts-mock python3 $E2E/alerts-mock.py ;;
  stop) unit_down e2e-alerts-mock ;;
  *) echo "mock start|stop" >&2; exit 2 ;;
  esac ;;
count)
  log=$MOCKDIR/requetes.log
  [ -s $log ] || { echo "no request received"; exit 0; }
  since=${1:-$(head -1 $log | cut -d' ' -f1)}
  echo "since $(date -d @"$since" +%T); total: $(awk -v s="$since" '$1>=s' $log | wc -l) requests"
  awk -v s="$since" '$1>=s { k=int(($1-s)/300); n[k" "$2" "$4]++ } END { for (x in n) print x, n[x] }' $log |
    sort -n | while read -r k channel type n; do
      printf '  slice %2d (+%3d min) %-9s %-9s %s\n' "$k" $((k*5)) "$channel" "$type" "$n"
    done ;;
*) sed -n '2,34p' "$0"; exit 2 ;;
esac
