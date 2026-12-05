#!/bin/sh
# postgres.js. Usage: postgresjs.sh [database|direct]
set -eu
cd "$(dirname "$0")" || exit 1
role="${1:-both}"
: "${DATABASE_URL:?}" "${DIRECT_URL:?}"
if [ "$role" != direct ]; then node postgresjs.mjs "$DATABASE_URL"; fi
if [ "$role" != database ]; then node postgresjs.mjs "$DIRECT_URL"; fi
