#!/bin/sh
# Re-runs the Prisma 6 and 7 cells on Linux (the Rust engines use the system
# TLS library, which differs from macOS). The container shares the pooler's
# network namespace, so 127.0.0.1:6432 matches the certificate.
# Requires stack.sh up. Usage: linux-prisma.sh
set -eu
cd "$(dirname "$0")" || exit 1
compose="docker compose -f stack/compose.yaml"
pooler=$($compose ps -q pgbouncer)
qss="-
sslmode=require
sslmode=verify-full
sslmode=require&sslaccept=accept_invalid_certs"

pgexec() {
  $compose exec -T postgres psql -U postgres -d app -q -c "SET client_min_messages=warning; $1" >/dev/null </dev/null
}
reset() {
  pgexec 'DROP SCHEMA public CASCADE; CREATE SCHEMA public AUTHORIZATION app;'
  if [ "$1" = table ]; then
    pgexec 'CREATE TABLE "Note" (id serial primary key, body text not null, "createdAt" timestamp(3) not null default now()); ALTER TABLE "Note" OWNER TO app;'
  fi
}

ctr=$(docker run -d --rm --network "container:$pooler" -v "$PWD:/src:ro" node:24-bookworm sleep 3600)
trap 'docker stop "$ctr" >/dev/null' EXIT
docker exec "$ctr" sh -c '
set -eu
mkdir /w && cd /w
for p in prisma6 prisma7; do
  mkdir $p && (cd /src/$p && tar cf - --exclude node_modules --exclude generated .) | tar xf - -C $p
  (cd $p && npm install --no-audit --no-fund >/dev/null 2>&1 && npm rebuild --ignore-scripts=false >/dev/null 2>&1)
done
(cd prisma6 && DATABASE_URL=x DIRECT_URL=x npx prisma generate >/dev/null 2>&1)
(cd prisma7 && DIRECT_URL=x npx prisma generate >/dev/null 2>&1)
echo "linux $(uname -m) $(. /etc/os-release; echo "$PRETTY_NAME")"
(cd prisma6 && npm ls --depth=0 | grep prisma)
(cd prisma7 && npm ls --depth=0 | grep prisma)
'

base="postgresql://app:appPassw0rd@127.0.0.1:6432"
for tool in prisma6 prisma7; do
  for role in database direct; do
    while IFS= read -r qs <&3; do
      if [ "$qs" = - ]; then q=""; else q="?$qs"; fi
      if [ "$role" = direct ]; then reset empty; else reset table; fi
      if [ "$role" = direct ]; then cmd="npx prisma migrate deploy"; elif [ "$tool" = prisma6 ]; then cmd="node query.mjs"; else cmd="npx tsx query.ts"; fi
      if out=$(docker exec -e "DATABASE_URL=$base/app$q" -e "DIRECT_URL=$base/app_migrate$q" -w "/w/$tool" "$ctr" sh -c "$cmd" 2>&1 </dev/null); then res=OK; else res=FAIL; fi
      first=$(printf '%s\n' "$out" | grep -v 'SECURITY WARNING' | grep -iE 'error|fail|self|certificate|ssl' | head -1 | cut -c1-160)
      printf 'linux %s | %s | %s | %s | %s\n' "$tool" "$role" "$qs" "$res" "$first"
    done 3<<EOT
$qss
EOT
  done
done
