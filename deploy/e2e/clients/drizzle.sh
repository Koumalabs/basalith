#!/bin/sh
# drizzle-kit migrate (DIRECT_URL), then a drizzle-orm/node-postgres query
# (DATABASE_URL). Usage: drizzle.sh [database|direct]
set -eu
cd "$(dirname "$0")/drizzle" || exit 1
role="${1:-both}"
: "${DATABASE_URL:?}" "${DIRECT_URL:?}"
if [ "$role" != database ]; then ../node_modules/.bin/drizzle-kit migrate --config drizzle.config.ts; fi
if [ "$role" != direct ]; then node query.mjs; fi
