#!/bin/sh
# Prisma 6: migrate deploy with directUrl, then a query with the url
# (DATABASE_URL). Usage: prisma6.sh [database|direct]
set -eu
cd "$(dirname "$0")/prisma6" || exit 1
role="${1:-both}"
: "${DATABASE_URL:?}" "${DIRECT_URL:?}"
if [ "$role" != database ]; then npx prisma migrate deploy; fi
if [ "$role" != direct ]; then node query.mjs; fi
