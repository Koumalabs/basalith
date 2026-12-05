#!/bin/sh
# Prisma 7: migrate deploy through prisma.config.ts (DIRECT_URL), then a query
# through @prisma/adapter-pg (DATABASE_URL). Usage: prisma7.sh [database|direct]
set -eu
cd "$(dirname "$0")/prisma7" || exit 1
role="${1:-both}"
: "${DATABASE_URL:?}" "${DIRECT_URL:?}"
if [ "$role" != database ]; then npx prisma migrate deploy; fi
if [ "$role" != direct ]; then npx tsx query.ts; fi
