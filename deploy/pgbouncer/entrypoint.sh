#!/bin/sh
set -eu

: "${PGBOUNCER_AUTH_PASSWORD:?PGBOUNCER_AUTH_PASSWORD is missing}"
: "${PGBOUNCER_ADMIN_PASSWORD:?PGBOUNCER_ADMIN_PASSWORD is missing}"

# userlist.txt in plain text: auth_user needs the plain-text password to
# connect to Postgres. The passwords are alphanumeric.
umask 077
printf '"pgbouncer_auth" "%s"\n"pgbouncer_admin" "%s"\n' \
  "$PGBOUNCER_AUTH_PASSWORD" "$PGBOUNCER_ADMIN_PASSWORD" > /etc/pgbouncer/userlist.txt

exec pgbouncer /etc/pgbouncer/pgbouncer.ini
