#!/bin/sh
# psql (libpq) against DATABASE_URL and/or DIRECT_URL. Usage: psql.sh [database|direct]
set -eu
role="${1:-both}"
: "${DATABASE_URL:?}" "${DIRECT_URL:?}"
if [ "$role" != direct ]; then psql "$DATABASE_URL" -Atc 'select current_database()'; fi
if [ "$role" != database ]; then psql "$DIRECT_URL" -Atc 'select current_database()'; fi
