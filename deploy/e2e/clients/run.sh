#!/bin/sh
# Runs the matrix: every client x {DATABASE_URL, DIRECT_URL} x every query
# string, against the self-signed pooler of stack.sh. Prints one line per cell
# (OK or FAIL plus the first error line); full output in $OUT (default
# /tmp/basalith-clients.log). Usage: run.sh [client...]
set -u
cd "$(dirname "$0")" || exit 1
OUT="${OUT:-${TMPDIR:-/tmp}/basalith-clients.log}"
: > "$OUT"
base="postgresql://app:appPassw0rd@127.0.0.1:26432"
clients="${*:-psql pg_dump pg postgresjs prisma7 prisma6 drizzle}"
# "-" is the plain URL, without query string.
qss="-
sslmode=require
sslmode=require&uselibpqcompat=true
sslmode=no-verify
sslmode=require&sslaccept=accept_invalid_certs
sslmode=verify-full
sslmode=disable"

pgexec() {
  docker compose -f stack/compose.yaml exec -T postgres psql -U postgres -d app -q -v ON_ERROR_STOP=1 -c "SET client_min_messages=warning; $1" >/dev/null </dev/null
}
reset() {
  pgexec 'DROP SCHEMA public CASCADE; CREATE SCHEMA public AUTHORIZATION app;'
  if [ "$1" = table ]; then
    pgexec 'CREATE TABLE "Note" (id serial primary key, body text not null, "createdAt" timestamp(3) not null default now()); ALTER TABLE "Note" OWNER TO app;'
  fi
}

for client in $clients; do
  for role in database direct; do
    while IFS= read -r qs <&3; do
      if [ "$qs" = - ]; then q=""; else q="?$qs"; fi
      DATABASE_URL="$base/app$q"
      DIRECT_URL="$base/app_migrate$q"
      export DATABASE_URL DIRECT_URL
      if [ "$role" = direct ]; then reset empty; else reset table; fi
      printf '=== %s %s %s\n' "$client" "$role" "$qs" >> "$OUT"
      if out=$(./"$client".sh "$role" 2>&1 < /dev/null); then res=OK; else res=FAIL; fi
      printf '%s\n' "$out" >> "$OUT"
      first=$(printf '%s\n' "$out" | grep -v 'SECURITY WARNING' | grep -iE 'error|fail|invalid|self|certificate|ssl|P1011|P1010' | head -1 | cut -c1-200)
      printf '%s | %s | %s | %s | %s\n' "$client" "$role" "$qs" "$res" "$first"
    done 3<<EOF
$qss
EOF
  done
done
