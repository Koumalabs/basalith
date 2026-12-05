#!/bin/sh
# node-postgres 8. Usage: pg.sh [database|direct]
set -eu
cd "$(dirname "$0")" || exit 1
role="${1:-both}"
: "${DATABASE_URL:?}" "${DIRECT_URL:?}"
if [ "$role" != direct ]; then node pg.mjs "$DATABASE_URL"; fi
if [ "$role" != database ]; then node pg.mjs "$DIRECT_URL"; fi
