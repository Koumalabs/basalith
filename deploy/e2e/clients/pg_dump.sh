#!/bin/sh
# pg_dump (libpq), schema only. Usage: pg_dump.sh [database|direct]
set -eu
role="${1:-both}"
: "${DATABASE_URL:?}" "${DIRECT_URL:?}"
if [ "$role" != direct ]; then pg_dump -s "$DATABASE_URL" > /dev/null; echo dumped; fi
if [ "$role" != database ]; then pg_dump -s "$DIRECT_URL" > /dev/null; echo dumped; fi
