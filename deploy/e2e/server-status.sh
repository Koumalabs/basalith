#!/usr/bin/env bash
# server-status.sh: reproducible steps of docs/verify-server-status.md
# (the "Server status" page, v3). On the computer, against the development
# stack or the VM's tunnel; the vm-* subcommands run in the VM (copy the script
# with limactl copy), as root.
#
# No secret on the command line: the passwords are read from files (mode 0600,
# disposable folder), passed to psql through PGPASSWORD and to curl through
# standard input.
#
#   BASE=http://127.0.0.1:7400 EMAIL=... ADMIN_PW_FILE=<file> \
#   PROJECT=etat9 PROJECT_ENV=<output of "basalith project create"> \
#   ADMIN_DSN=<superuser DSN, password included> CONSOLE_LOG=<log> \
#   deploy/e2e/server-status.sh <command>
#
# Commands (computer):
#   verdict          verdict and number of points of the 1 h series
#   errors [N]       N times "SELECT 1/0" in the project (200), then group 22012
#   slow [N]         N times "pg_sleep(0.3)" (5), then the top slow queries
#   pgbench [S]      pgbench -S for S seconds (120), compared to the queries/s
#   logsize          Postgres log files (size, rotation)
#   pooler [N]       pooler errors in the API (after the next sample)
#   seclog [pattern...]  occurrences of forbidden patterns in CONSOLE_LOG
#   pgss             reset-password then ALTER ROLE in pg_stat_statements
#   badpw [N] [HOST] N wrong passwords to the pooler, from the client container
# Commands (VM, root):
#   vm-dup restart|kill  duplicates in pgbouncer.log after the service restarts
#   vm-cursor            state of the copy service, the cursor and the file
set -uo pipefail
export LC_ALL=C
BASE=${BASE:-http://127.0.0.1:7400}
PROJECT=${PROJECT:-etat9}
EMAIL=${EMAIL:-admin@basalith.local}
ok() { printf 'OK    %s\n' "$1"; }
ko() { printf 'FAIL  %s\n' "$1"; FAIL=1; }
FAIL=0
J=$(mktemp -d); trap 'rm -rf "$J"' EXIT

# pgurl VAR: reads the VAR=... line of PROJECT_ENV; sets URL (without the
# password) and exports PGPASSWORD. No subshell: the export must stay visible.
pgurl() {
  local u
  u=$(sed -n "s/^$1=//p" "${PROJECT_ENV:?}" | head -1)
  PGPASSWORD=$(printf '%s' "$u" | sed -E 's#^[a-z]+://[^:]+:([^@]*)@.*#\1#')
  export PGPASSWORD
  URL=$(printf '%s' "$u" | sed -E 's#^([a-z]+://[^:]+):[^@]*@#\1@#')
}
# admin_psql DB SQL: superuser, no password in argv.
admin_psql() {
  local dsn=${ADMIN_DSN:?} db=$1; shift
  local pw; pw=$(printf '%s' "$dsn" | sed -E 's#^[a-z]+://[^:]+:([^@]*)@.*#\1#')
  dsn=$(printf '%s' "$dsn" | sed -E 's#^([a-z]+://[^:]+):[^@]*@#\1@#; s#/postgres\?#/'"$db"'?#')
  PGPASSWORD=$pw psql "$dsn" -XAtq -c "$1"
}
login() {
  JAR=$J/jar
  CSRF=$(jq -nc --arg e "$EMAIL" --rawfile p "${ADMIN_PW_FILE:?}" '{email:$e,password:($p|rtrimstr("\n"))}' |
    curl -s -c "$JAR" -H 'Content-Type: application/json' --data-binary @- "$BASE/api/v1/session" | jq -r .csrfToken)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] || { echo "login refused"; exit 2; }
}
get() { curl -s -b "$JAR" -H "X-CSRF-Token: $CSRF" "$BASE$1"; }
# next_pass: waits for the collector's next sample (one pass per minute).
next_pass() {
  local t0; t0=$(admin_psql basalith "select coalesce(max(at),'epoch') from metrics")
  for _ in $(seq 1 90); do
    [ "$(admin_psql basalith "select coalesce(max(at),'epoch') > '$t0' from metrics")" = t ] && return 0
    sleep 1
  done
  echo "no sample in 90 s"; return 1
}

# next_pass_api: same wait, through the API only (VM: no access to Postgres).
next_pass_api() {
  local t0; t0=$(get '/api/v1/status?range=1h' | jq -r .verdict.sampledAt)
  for _ in $(seq 1 90); do
    [ "$(get '/api/v1/status?range=1h' | jq -r .verdict.sampledAt)" != "$t0" ] && return 0
    sleep 1
  done
  echo "no sample in 90 s"; return 1
}

cmd=${1:-}; shift || true
case "$cmd" in
verdict)
  login
  r=$(get '/api/v1/status?range=1h')
  echo "$r" | jq -c '{verdict, points:(.series|length), pointsWithCpu:([.series[]|select(.cpuPercent!=null)]|length), logBytes}'
  [ "$(echo "$r" | jq -r .verdict.level)" = ok ] && ok "verdict ok" || ko "verdict $(echo "$r" | jq -r .verdict.level)"
  [ "$(echo "$r" | jq '.series|length')" -ge 2 ] && ok "1 h series >= 2 points" || ko "1 h series < 2 points"
  ;;
errors)
  n=${1:-200}; login; next_pass   # earlier errors are ingested before the starting count
  before=$(get '/api/v1/status/errors?source=postgres' | jq '[.groups[]|select(.sqlState=="22012")|.count]|add // 0')
  pgurl DATABASE_URL; url=$URL
  for _ in $(seq 1 "$n"); do echo 'SELECT 1/0;'; done > "$J/div.sql"
  failed=$(psql "$url" -XAq -v ON_ERROR_STOP=0 -f "$J/div.sql" 2>&1 | grep -c 'division by zero')
  echo "psql: $failed \"division by zero\" errors out of $n statements"
  next_pass; next_pass   # the pass that follows the log write, plus one as a margin
  e=$(get '/api/v1/status/errors?source=postgres')
  echo "$e" | jq -c '[.groups[]|select(.sqlState=="22012")]'
  after=$(echo "$e" | jq '[.groups[]|select(.sqlState=="22012")|.count]|add // 0')
  echo "group 22012: $before to $after"
  [ $((after - before)) -eq "$n" ] && ok "+$n in group 22012" || ko "group 22012: +$((after - before)) instead of +$n"
  admin_psql basalith "select at, pg_errors from metrics order by at desc limit 4"
  ;;
slow)
  n=${1:-5}; login; pgurl DATABASE_URL; url=$URL
  for _ in $(seq 1 "$n"); do psql "$url" -XAtq -c 'select pg_sleep(0.3)' >/dev/null; done
  s=$(get '/api/v1/status/slow-queries?order=mean&limit=5')
  echo "$s" | jq -c '.queries[]|{database,query,calls,meanMs:(.meanMs|floor)}'
  top=$(echo "$s" | jq -r '.queries[0]|"\(.database)|\(.query)|\(.calls)"')
  case "$top" in "$PROJECT|"*pg_sleep*"|$n") ok "pg_sleep on top ($top)";; *) ko "top: $top";; esac
  ;;
pgbench)
  secs=${1:-120}; login
  pgurl DIRECT_URL; durl=$URL
  pgbench -i -q -s 1 "$durl" > "$J/init.log" 2>&1 || { cat "$J/init.log"; exit 1; }
  pgurl DATABASE_URL; url=$URL
  next_pass
  t0=$(admin_psql basalith "select now()")
  pgbench -S -n -c 4 -j 2 -T "$secs" "$url" > "$J/bench.log" 2>&1
  t1=$(admin_psql basalith "select now()")
  grep -E 'number of transactions actually processed|tps|failed' "$J/bench.log"
  nb=$(sed -n 's/^number of transactions actually processed: \([0-9]*\).*/\1/p' "$J/bench.log")
  next_pass
  # Sum of the queries seen by the collector between the last sample before t0
  # and the first after t1: qps x real duration between two samples.
  q="with m as (select at, queries_per_sec q, lag(at) over (order by at) p from metrics)
     select round(sum(q*extract(epoch from at-p)))::bigint, count(*), min(p), max(at), bool_or(q is null)
     from m where at > '$t0' and p < '$t1'"
  r=$(admin_psql basalith "$q"); echo "collector (sum, samples, from, to, empty slice): $r"
  seen=${r%%|*}
  admin_psql basalith "select at, round(queries_per_sec::numeric,1) from metrics where at > '$t0'::timestamptz - interval '2 min' order by at"
  api=$(get '/api/v1/status?range=1h' | jq -c '[.series[-5:][]|{start,queriesPerSec:(.queriesPerSec // null|if .==null then null else floor end)}]')
  echo "API, last 5 slices of 1 min: $api"
  awk -v a="$seen" -v b="$nb" 'BEGIN{d=(a-b)/b*100; printf "collector/pgbench gap: %+.1f %%\n", d; exit (d<-20||d>20)}' &&
    ok "queries seen ~ pgbench transactions (within 20 %)" || ko "gap > 20 %"
  ;;
logsize)
  admin_psql postgres "select name, size, modification from pg_ls_logdir() order by modification desc limit 5"
  admin_psql postgres "select name, setting from pg_settings where name in ('log_rotation_size','log_rotation_age','log_filename','log_truncate_on_rotation','log_destination','logging_collector','log_min_error_statement')"
  ;;
pooler)
  # [N]: number of pooler errors expected since the previous sample.
  login; [ "${WAIT:-1}" = 1 ] && next_pass_api
  e=$(get '/api/v1/status/errors?source=pooler')
  echo "$e" | jq -c '.recent[]|{at,severity,sqlState,database,user,message}' | head -20
  echo "$e" | jq -c '.groups'
  get '/api/v1/status?range=1h' | jq -c '[.series[-4:][]|{start,poolerErrors}]'
  n=$(echo "$e" | jq '.recent|length'); echo "pooler errors (recent): $n"
  [ -z "${1:-}" ] || { [ "$n" = "$1" ] && ok "$1 pooler errors" || ko "$n pooler errors instead of $1"; }
  ;;
seclog)
  : "${CONSOLE_LOG:?}"
  printf '%s\n' '1/0' 'pg_sleep' 'division by zero' "$@" > "$J/pat"
  [ -n "${BADPW_FILE:-}" ] && cat "$BADPW_FILE" >> "$J/pat"
  n=$(grep -c -F -f "$J/pat" "$CONSOLE_LOG")
  [ "$n" = 0 ] && ok "0 occurrences of the patterns ($(grep -c . "$J/pat") patterns) in $(wc -l < "$CONSOLE_LOG") lines" || { ko "$n lines with a forbidden pattern"; grep -n -F -f "$J/pat" "$CONSOLE_LOG" | cut -c1-200 | head; }
  ips=$(grep -oE '\b([0-9]{1,3}\.){3}[0-9]{1,3}\b' "$CONSOLE_LOG" | sort | uniq -c)
  echo "IPv4 addresses in the log: ${ips:-none}"
  grep -E '\b([0-9]{1,3}\.){3}[0-9]{1,3}\b' "$CONSOLE_LOG" | grep -v 'Console at http' | cut -c1-200 | head -5
  ;;
pgss)
  : "${BASALITH:=basalith}"
  before=$(admin_psql basalith "select count(*) from pg_stat_statements where query ilike '%password%'")
  $BASALITH project reset-password "$PROJECT" > "$J/reset.out" 2>&1; echo "reset-password: code $?"
  after=$(admin_psql basalith "select count(*) from pg_stat_statements where query ilike '%password%'")
  alter=$(admin_psql basalith "select count(*) from pg_stat_statements where query ilike 'alter role%' or query ilike '%SCRAM-SHA-256$%'")
  echo "queries containing \"password\": $before to $after; ALTER ROLE or SCRAM: $alter"
  [ "$alter" = 0 ] && [ "$after" = "$before" ] && ok "no ALTER ROLE ... PASSWORD in pg_stat_statements" || ko "ALTER ROLE or password present"
  admin_psql postgres "show pg_stat_statements.track_utility"
  ;;
badpw)
  # From the client container (deploy/e2e/client.sh): N connections to the
  # pooler with the wrong password from the file /work/badpw (shared WORK).
  n=${1:-3}; host=${2:-203-0-113-10.nip.io}
  for _ in $(seq 1 "$n"); do
    docker exec basalith-e2e-client sh -c "PGPASSWORD=\$(cat /work/badpw) PGCONNECT_TIMEOUT=5 psql 'host=$host port=6432 dbname=$PROJECT user=$PROJECT sslmode=require' -XAtqc 'select 1' 2>&1 | head -1 | cut -c1-140"
  done
  ;;
vm-dup)
  # In the VM, as root. restart | kill: 3 real connections to the pooler after
  # the cursor is written, then a clean stop or SIGKILL of the copy service,
  # then duplicate lines in pgbouncer.log. PROJECT_ENV: output of
  # "basalith project create" (password passed to psql through standard input).
  f=/var/lib/basalith/logs/pgbouncer.log; mode=${1:?restart|kill}
  pgurl DATABASE_URL
  systemctl restart basalith-pooler-log; sleep 2   # cursor written at stop
  a=$(wc -l < $f)
  for i in 1 2 3; do
    printf '%s' "$PGPASSWORD" | docker exec -i basalith-postgres sh -c "PGPASSWORD=\$(cat) psql 'host=127.0.0.1 port=6432 dbname=$PROJECT user=$PROJECT sslmode=require' -XAtqc 'select $i'" >/dev/null
  done
  sleep 2; b=$(wc -l < $f)
  if [ "$mode" = kill ]; then systemctl kill -s KILL basalith-pooler-log; sleep 8; else systemctl restart basalith-pooler-log; sleep 3; fi
  c=$(wc -l < $f); d=$(sort $f | uniq -d | wc -l)
  echo "$mode: $a lines, $b after 3 connections, $c after the restart; duplicate lines: $d"
  [ "$c" = "$b" ] && ok "$mode without duplicates" || ko "$mode: $((c - b)) lines replayed"
  ;;
vm-cursor)
  systemctl show basalith-pooler-log -p ActiveState -p SubState -p NRestarts -p ExecMainStartTimestamp
  ls -la --time-style=full-iso /var/lib/basalith/logs /var/lib/basalith-pooler-log
  wc -lc /var/lib/basalith/logs/pgbouncer.log
  ;;
*) sed -n '2,28p' "$0"; exit 2 ;;
esac
exit $FAIL
