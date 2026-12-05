#!/usr/bin/env bash
# upgrade.sh: in the VM, as root. Reproducible steps of the update and the
# rollback (docs/verify-release.md, steps 1 and 2).
#
# No secret on the command line: the project password is read from
# PROJECT_ENV (output of "basalith project create") and passed to psql through
# standard input.
#
#   PROJECT=e2eapp PROJECT_ENV=~/e2eapp.env /opt/e2e/upgrade.sh <command>
#
# Commands:
#   seed               creates the e2e_data table (1000 rows) through DIRECT_URL
#   data               row count and md5 digest of e2e_data
#   snap               version, binary digest, starts (console, Postgres,
#                      PgBouncer), images, update state
#   run <binary>       "basalith upgrade --file <binary> --yes" run by the
#                      installed binary, or by <binary> itself if the installed
#                      one does not know "upgrade" (v2), then the Docker events
#                      since the start
#   check              measurements after the update (copy service, console on
#                      the new binary, pg_stat_statements,
#                      BASALITH_EXPLORER_PASSWORD)
#   fake <output>      fake binary: answers "version", fails on "upgrade apply"
#   kill child|all <binary>
#                      runs "basalith upgrade --file <binary> --yes" (installed
#                      binary), waits for "upgrade apply", then kill -9 of the
#                      child only (child) or of the parent and the child (all:
#                      hard cut)
set -uo pipefail
export LC_ALL=C
PROJECT=${PROJECT:-e2eapp}
BIN=/usr/local/bin/basalith
STATE=/var/lib/basalith/upgrade-state.json
DOMAIN=${DOMAIN:-203-0-113-10.nip.io}
ok() { printf 'OK    %s\n' "$1"; }
ko() { printf 'FAIL  %s\n' "$1"; FAIL=1; }
FAIL=0

# project_psql VAR SQL: psql from the Postgres container (host network) to the
# pooler, with the URL VAR from PROJECT_ENV; password through standard input.
project_psql() {
  local u pw db user
  u=$(sed -n "s/^$1=//p" "${PROJECT_ENV:?}" | head -1)
  pw=$(printf '%s' "$u" | sed -E 's#^[a-z]+://[^:]+:([^@]*)@.*#\1#')
  user=$(printf '%s' "$u" | sed -E 's#^[a-z]+://([^:]+):.*#\1#')
  db=$(printf '%s' "$u" | sed -E 's#^.*/([^/?]+)(\?.*)?$#\1#')
  printf '%s' "$pw" | docker exec -i basalith-postgres sh -c \
    "PGPASSWORD=\$(cat) psql 'host=$DOMAIN port=6432 dbname=$db user=$user sslmode=require' -XAtq -v ON_ERROR_STOP=1 -c \"$2\""
}
super_psql() { docker exec basalith-postgres psql -U postgres -d "$1" -XAtq -c "$2"; }

started() { docker inspect -f '{{.State.StartedAt}}' "$1" 2>/dev/null; }

cmd=${1:-}; shift || true
case "$cmd" in
seed)
  project_psql DIRECT_URL "create table if not exists e2e_data(id int primary key, v text); insert into e2e_data select g, md5(g::text) from generate_series(1,1000) g on conflict do nothing"
  "$0" data ;;
data)
  project_psql DATABASE_URL "select count(*) || ' rows, md5 ' || md5(string_agg(v, ',' order by id)) from e2e_data" ;;
snap)
  echo "binary: $($BIN version) $(sha256sum $BIN | cut -c1-16)"
  [ -f $BIN.previous ] && echo "previous: $($BIN.previous version 2>/dev/null) $(sha256sum $BIN.previous | cut -c1-16)"
  echo "state: $(cat $STATE 2>/dev/null || echo absent)"
  for u in basalith-console basalith-pooler-log; do
    echo "$u: $(systemctl show $u -p ActiveState --value) since $(systemctl show $u -p ExecMainStartTimestamp --value) pid $(systemctl show $u -p MainPID --value)"
  done
  pid=$(systemctl show basalith-console -p MainPID --value)
  [ "$pid" != 0 ] && echo "console exe: $(readlink /proc/$pid/exe)"
  echo "postgres started: $(started basalith-postgres) image $(docker inspect -f '{{.Config.Image}}' basalith-postgres)"
  echo "pgbouncer started: $(started basalith-pgbouncer) image $(docker inspect -f '{{.Config.Image}}' basalith-pgbouncer)"
  docker images --digests --format '{{.Repository}}:{{.Tag}} {{.Digest}} {{.ID}}' | sort ;;
run)
  new=${1:?binary}
  since=$(date -u +%FT%TZ); echo "start: $since"
  t0=$(date +%s)
  up=$BIN; $BIN upgrade --help >/dev/null 2>&1 || up=$new
  echo "run by: $up"
  "$up" upgrade --file "$new" --yes; rc=$?
  echo "exit code: $rc; duration: $(( $(date +%s) - t0 )) s"
  sleep 1
  for c in basalith-postgres basalith-pgbouncer; do
    echo "events $c:"
    docker events --since "$since" --until "$(date -u +%FT%TZ)" --filter container=$c \
      --format '  {{.Time}} {{.Action}}' | grep -vE 'exec_(create|start|die)' || echo "  (none)"
  done
  n=$(docker events --since "$since" --until "$(date -u +%FT%TZ)" --filter container=basalith-postgres --format '{{.Action}}' | grep -cE '^(restart|start)$')
  echo "Postgres starts: $n" ;;
check)
  [ "$(systemctl is-active basalith-pooler-log)" = active ] && ok "basalith-pooler-log active" || ko "basalith-pooler-log: $(systemctl is-active basalith-pooler-log)"
  # Right after a restart, the process is still systemd-executor.
  for _ in $(seq 1 20); do
    pid=$(systemctl show basalith-console -p MainPID --value)
    exe=$(readlink /proc/$pid/exe)
    case "$exe" in *systemd-executor) sleep 0.5 ;; *) break ;; esac
  done
  if cmp -s /proc/$pid/exe $BIN; then ok "console on the installed binary ($exe, $($BIN version))"; else ko "console on another binary: $exe"; fi
  echo "console started: $(systemctl show basalith-console -p ExecMainStartTimestamp --value)"
  n=$(super_psql basalith "select count(*) from pg_stat_statements where query like '%SCRAM-SHA-256\$%'")
  [ "$n" = 0 ] && ok "pg_stat_statements: 0 SCRAM leftovers" || ko "pg_stat_statements: $n entries with SCRAM-SHA-256\$"
  echo "track_utility: $(super_psql postgres 'show pg_stat_statements.track_utility'); lc_messages: $(super_psql postgres 'show lc_messages'); logging_collector: $(super_psql postgres 'show logging_collector')"
  grep -q '^BASALITH_EXPLORER_PASSWORD=.' /etc/basalith/basalith.conf && ok "BASALITH_EXPLORER_PASSWORD present" || ko "BASALITH_EXPLORER_PASSWORD absent"
  echo "state: $(cat $STATE 2>/dev/null || echo absent)"
  for u in basalith-log-trim.timer basalith-pooler-log basalith-console basalith-backup.timer basalith-cert-renew.timer; do
    printf '  %-28s %s %s\n' "$u" "$(systemctl is-enabled $u 2>/dev/null)" "$(systemctl is-active $u)"
  done ;;
fake)
  out=${1:?output}
  cat > "$out" <<'FAKE'
#!/bin/sh
# Fake test binary: answers "version", fails on "upgrade apply".
case "$1 $2" in
"version "*) echo "basalith v99.0.0" ;;
"upgrade apply") echo "fake binary: intended failure of upgrade apply" >&2; exit 3 ;;
*) echo "fake binary: $*" >&2; exit 2 ;;
esac
FAKE
  chmod 0755 "$out"; echo "fake binary: $out" ;;
kill)
  mode=${1:?child|all}; new=${2:?binary}
  log=$(mktemp); $BIN upgrade --file "$new" --yes > "$log" 2>&1 &
  parent=$!
  child=
  for _ in $(seq 1 600); do
    child=$(pgrep -f -P "$parent" 'upgrade apply' || true)
    [ -n "$child" ] && break
    sleep 0.2
  done
  [ -n "$child" ] || { echo "\"upgrade apply\" never seen"; cat "$log"; exit 1; }
  sleep "${DELAY:-2}"
  echo "state before kill: $(cat $STATE)"
  if [ "$mode" = all ]; then kill -9 "$parent" "$child"; else kill -9 "$child"; fi
  echo "kill -9 ($mode): parent $parent, apply $child"
  wait "$parent"; echo "parent exit code: $?"
  sed 's/^/  | /' "$log"; rm -f "$log"
  echo "state after kill: $(cat $STATE)"
  echo "binary: $($BIN version)" ;;
*) sed -n '2,28p' "$0"; exit 2 ;;
esac
exit $FAIL
