#!/bin/sh
# stack.sh up|down: self-signed PgBouncer on 127.0.0.1:26432, database "app"
# (transaction pool) and its alias "app_migrate" (session pool), role app.
set -eu
cd "$(dirname "$0")/stack" || exit 1
compose="docker compose -f compose.yaml"

case "${1:-}" in
up)
  mkdir -p tls
  if [ ! -f tls/cert.pem ]; then
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -days 3650 -nodes \
      -subj /CN=basalith -addext subjectAltName=IP:127.0.0.1 \
      -keyout tls/key.pem -out tls/cert.pem 2>/dev/null
  fi
  chmod 755 tls aliases
  chmod 644 tls/*.pem aliases/projects.ini
  cp pgbouncer.ini.tmpl pgbouncer.ini
  $compose up -d --build --wait postgres
  $compose exec -T postgres psql -U postgres -v ON_ERROR_STOP=1 -q <<'SQL'
CREATE ROLE pgbouncer_auth LOGIN PASSWORD 'pooler-auth-dev-password';
CREATE SCHEMA pgbouncer;
CREATE FUNCTION pgbouncer.get_auth(p_usename text)
RETURNS TABLE(usename name, passwd text)
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog AS
$$ SELECT a.rolname, a.rolpassword FROM pg_authid a
   WHERE a.rolname = p_usename AND a.rolcanlogin AND NOT a.rolsuper
     AND a.rolname NOT IN ('pgbouncer_auth', 'pgbouncer_admin') $$;
REVOKE ALL ON FUNCTION pgbouncer.get_auth(text) FROM PUBLIC;
GRANT USAGE ON SCHEMA pgbouncer TO pgbouncer_auth;
GRANT EXECUTE ON FUNCTION pgbouncer.get_auth(text) TO pgbouncer_auth;
GRANT CONNECT ON DATABASE postgres TO pgbouncer_auth;
CREATE ROLE app LOGIN PASSWORD 'appPassw0rd';
CREATE DATABASE app OWNER app;
SQL
  $compose up -d --build --wait pgbouncer
  ;;
down)
  $compose down -v
  ;;
*)
  echo "usage: $0 up|down" >&2
  exit 2
  ;;
esac
