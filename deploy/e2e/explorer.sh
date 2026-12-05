#!/usr/bin/env bash
# Verifies the explorer through the console's HTTP API (steps 1 to 4 and 6 of
# docs/verify-explorer.md). Prerequisites: development stack, console on $BASE,
# project $PROJECT existing with its Prisma migration applied.
#
#   ADMIN_PW=... PROJECT_URL=postgresql://... ADMIN_DSN=postgres://... \
#   CONSOLE_LOG=/path/console.log deploy/e2e/explorer.sh
#
# PROJECT_URL: the project's DATABASE_URL (pooler). ADMIN_DSN: superuser DSN to
# read pg_stat_activity.
set -uo pipefail
export LC_ALL=C
ADMIN_DB() { echo "${ADMIN_DSN/\/postgres\?//$1?}"; }
BASE=${BASE:-http://127.0.0.1:7400}
PROJECT=${PROJECT:-verif10}
EMAIL=${EMAIL:-admin@basalith.local}
: "${ADMIN_PW:?}" "${PROJECT_URL:?}" "${ADMIN_DSN:?}" "${CONSOLE_LOG:?}"
SENT=SENTINEL_$(date +%s)
J=$(mktemp -d); JAR=$J/jar
api() { # method path [body] -> body on stdout
  local m=$1 p=$2 b=${3-}
  curl -s -b "$JAR" -X "$m" -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' \
    ${b:+--data-binary "$b"} "$BASE/api/v1/projects/$PROJECT/db$p"
}
sql() { jq -nc --arg s "$1" '{sql:$s}' | api POST /query "$(cat)"; }
psqlp() { psql "$PROJECT_URL" -XAtq -c "$1"; }
ok() { printf 'OK    %s\n' "$1"; }
ko() { printf 'FAIL  %s\n' "$1"; FAIL=1; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else ko "$1: expected [$3], got [$2]"; fi; }
FAIL=0
CSRF=$(curl -s -c "$JAR" -H 'Content-Type: application/json' \
  -d "$(jq -nc --arg e "$EMAIL" --arg p "$ADMIN_PW" '{email:$e,password:$p}')" \
  "$BASE/api/v1/session" | jq -r .csrfToken)
[ -n "$CSRF" ] && [ "$CSRF" != null ] || { echo "login refused"; exit 2; }
T() { date +%s.%N; }

echo "== Step 1: Prisma schema"
check "Note table listed" "$(api GET '/tables?schema=public' | jq -r '[.tables[].name]|index("Note")!=null')" true
check "Note belongs to the project role" "$(psql "$(ADMIN_DB "$PROJECT")" -XAtq -c "select tableowner from pg_tables where tablename='Note'")" "$PROJECT"
check "_prisma_migrations belongs to the role" "$(psql "$(ADMIN_DB "$PROJECT")" -XAtq -c "select tableowner from pg_tables where tablename='_prisma_migrations'")" "$PROJECT"
ID=$(api POST /tables/public/Note/rows/query '{"limit":1}' | jq -r '.rows[0][0]')
r=$(api PATCH /tables/public/Note/rows "$(jq -nc --arg id "$ID" '{key:{id:$id},set:{body:"modifié par l'"'"'explorateur ⚙"}}')")
echo "$r" | jq -c .
check "read by the project role (pooler)" "$(psqlp "select body from \"Note\" where id=$ID")" "modifié par l'explorateur ⚙"

echo "== Step 2: 200,000 rows"
sql 'drop table if exists big200k' >/dev/null
sql "create table big200k as select g as id, md5(g::text) as h, now() as t from generate_series(1,200000) g; alter table big200k add primary key (id); analyze big200k" | jq -c '.error'
for i in 1 2 3; do
  t0=$(T); out=$(api POST /tables/public/big200k/rows/query '{"limit":100}'); t1=$(T)
  printf 'first page #%s: %.3f s, rows=%s total=%s totalExact=%s\n' $i "$(echo "$t1-$t0"|bc -l)" "$(echo "$out"|jq '.rows|length')" "$(echo "$out"|jq .total)" "$(echo "$out"|jq .totalExact)"
done
check "totalExact" "$(echo "$out" | jq .totalExact)" false

echo "== Step 3: unusual types and names"
Q='"Tâble ""x"" y"'                      # SQL identifier
sql "drop table if exists $Q; create table $Q (id serial primary key, b bytea, j jsonb, a text[], n text, e text, \"col \"\"q\"\" é\" text)" | jq -c '.error'
ENC=$(jq -rn '"Tâble \"x\" y"|@uri')
RW="/tables/public/$ENC/rows"
BY='\xdeadbeef00ff'; JS='{"é":[1,2,{"k":null}],"z":"a\"b"}'; AR='{"a b","c\"d",NULL,""}'; CV="val'é\"$SENT"
api POST "$RW" "$(jq -nc --arg b "$BY" --arg j "$JS" --arg a "$AR" --arg c "$CV" '{values:{b:$b,j:$j,a:$a,n:null,e:"","col \"q\" é":$c}}')" | jq -c .
sq() { psqlp "$1" ; }
check "insert: bytea" "$(sq "select encode(b,'hex') from $Q where id=1")" deadbeef00ff
check "insert: jsonb" "$(sq "select j = '$JS'::jsonb from $Q where id=1")" t
check "insert: same array" "$(sq "select a = '$AR'::text[] from $Q where id=1")" t
check "insert: NULL stays NULL" "$(sq "select n is null from $Q where id=1")" t
check "insert: '' stays ''" "$(sq "select e = '' from $Q where id=1")" t
check "insert: column with a special name" "$(sq "select \"col \"\"q\"\" é\" = 'val''é\"$SENT' from $Q where id=1")" t
# update: swap NULL and '', change the other types
BY2='\x00'; JS2='[{"a":1.50},"é\\n"]'; AR2='{}'
api PATCH "$RW" "$(jq -nc --arg b "$BY2" --arg j "$JS2" --arg a "$AR2" '{key:{id:"1"},set:{b:$b,j:$j,a:$a,n:"",e:null}}')" | jq -c .
check "update: bytea" "$(sq "select encode(b,'hex') from $Q where id=1")" 00
check "update: jsonb" "$(sq "select j = '$JS2'::jsonb from $Q where id=1")" t
check "update: empty array" "$(sq "select a = '{}'::text[] and cardinality(a)=0 from $Q where id=1")" t
check "update: NULL <-> ''" "$(sq "select (n = '')::text||(e is null)::text from $Q where id=1")" "truetrue"
# read through the API, compared to the SQL text
rd=$(api POST "$RW/query" '{"limit":10}' | jq -c '.rows[0]')
echo "API read: $rd"
check "API read == SQL text (b,j,a)" "$(echo "$rd" | jq -r '.[1]+"|"+.[2]+"|"+.[3]')" "$(sq "select b::text||'|'||j::text||'|'||a::text from $Q where id=1")"
check "API read: n is '' and e is null" "$(echo "$rd" | jq -r '((.[4]=="")|tostring)+","+((.[5]==null)|tostring)')" "true,true"
api DELETE "$RW" '{"keys":[{"id":"1"}]}' | jq -c .
sql "drop table $Q" | jq -c .error

echo "== Step 4: editor, API side"
# cancellation by closing the client
pg_act() { psql "$ADMIN_DSN" -XAtq -c "select count(*) from pg_stat_activity where datname='$PROJECT' and query like '%pg_sleep(600)%' and pid<>pg_backend_pid()"; }
body=$(jq -nc '{sql:"select pg_sleep(600)"}')
t0=$(T)
curl -s -o /dev/null -b "$JAR" -X POST -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/json' --max-time 2 -d "$body" "$BASE/api/v1/projects/$PROJECT/db/query" &
cp=$!
sleep 1; echo "backend active at t+1 s: $(pg_act)"
wait $cp; t1=$(T)
printf 'curl closed after %.2f s\n' "$(echo "$t1-$t0"|bc -l)"
gone=
for i in $(seq 1 100); do
  if [ "$(pg_act)" = 0 ]; then gone=$(T); break; fi
  sleep 0.1
done
if [ -n "$gone" ]; then
  printf 'backend gone %.2f s after the client closed (%.2f s after the start)\n' "$(echo "$gone-$t1"|bc -l)" "$(echo "$gone-$t0"|bc -l)"
  [ "$(echo "$gone-$t0 < 7.5"|bc -l)" = 1 ] && ok "backend gone in under 2 s + 5 s" || ko "too slow"
else ko "backend still there after 10 s"; fi
# syntax error on line 3
e=$(sql $'select 1;\nselect 2;\nselect * frm "Note";' | jq -c '{line:.error.line,column:.error.column,position:.error.position,code:.error.code,nresults:(.results|length)}')
echo "$e"
check "error line 3" "$(echo "$e"|jq -r .line)" 3
check "error column 10 (frm)" "$(echo "$e"|jq -r .column)" 10
check "42601" "$(echo "$e"|jq -r .code)" 42601

echo "== Step 6: security"
r=$(sql "select * from pg_authid /* $SENT */"); echo "$r" | jq -c '{code:.error.code,message:.error.message}'
check "pg_authid refused (42501)" "$(echo "$r"|jq -r .error.code)" 42501
r=$(sql '\c postgres'); echo "$r" | jq -c '{code:.error.code,message:.error.message,results:(.results|length)}'
echo "  (\\c: $(echo "$r" | jq -r '.error.code // "no error"'))"
r=$(sql "select current_database() as d, current_user as u"); echo "$r" | jq -c '.results[0].rows'
r=$(sql 'create extension dblink'); echo "$r" | jq -c '{code:.error.code,message:.error.message}'
check "CREATE EXTENSION dblink refused" "$(echo "$r"|jq -r '.error!=null')" true
sql "select dblink('dbname=postgres','select 1')" | jq -c '{code:.error.code,message:.error.message}'
# log: no trace of the SQL or the values
for pat in "$SENT" 'pg_authid' 'dblink' 'pg_sleep' 'frm' 'deadbeef' 'bonjour' 'modifié' 'select ' 'SELECT '; do
  printf '%s\n' "$pat"
done > "$J/patterns"
n=$(grep -c -F -f "$J/patterns" "$CONSOLE_LOG")
check "occurrences of SQL/values in the log" "$n" 0
echo "(table names in URL paths are expected: $(grep -c -e "Tâble" -e big200k "$CONSOLE_LOG") lines)"
echo "log lines: $(wc -l < "$CONSOLE_LOG")"
rm -rf "$J"
exit $FAIL
