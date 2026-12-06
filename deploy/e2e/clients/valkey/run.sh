#!/bin/sh
# Starts Valkey at the pinned image, configured like production (TLS only,
# databases 1, aclfile with default off and basalith-admin), with a certificate
# made by certself.Generate for 127.0.0.1, published on 127.0.0.1:26380.
# Creates the project user myapp with cache.ProjectRule, then runs check.mjs.
# Removes the container on exit. Usage: run.sh
set -eu
cd "$(dirname "$0")" || exit 1
root=$(cd ../../../.. && pwd)
name=basalith-e2e-valkey
port=26380
admin_pw=valkey-admin-e2e-password
app_pw=myappE2ePassw0rd
helper() { (cd "$root" && go run ./deploy/e2e/clients/valkey/helper "$@"); }

rm -rf tls tls-wrong
mkdir -p tls tls-wrong
helper cert "$PWD/tls" 127.0.0.1
helper cert "$PWD/tls-wrong" 127.0.0.1
image=$(cd "$root" && sed -n 's/^const Image = "\(.*\)"$/\1/p' internal/cachesetup/image.go)
admin_sha=$(printf %s "$admin_pw" | shasum -a 256 | cut -d' ' -f1)

cat > tls/valkey.conf <<CONF
port 0
tls-port 6379
bind * -::*
tls-cert-file /usr/local/etc/valkey/cert.pem
tls-key-file /usr/local/etc/valkey/key.pem
tls-auth-clients no
tls-protocols "TLSv1.2 TLSv1.3"
unixsocket /tmp/valkey.sock
unixsocketperm 770
aclfile /data/users.acl
databases 1
save ""
appendonly no
maxmemory 64mb
maxmemory-policy allkeys-lru
maxclients 1000
busy-reply-threshold 1000
protected-mode yes
CONF
printf 'user default off\nuser basalith-admin on #%s ~* &* +@all\n' "$admin_sha" > tls/users.acl

docker rm -f "$name" >/dev/null 2>&1 || true
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT INT TERM
docker create --name "$name" -p "127.0.0.1:$port:6379" "$image" \
  valkey-server /usr/local/etc/valkey/valkey.conf >/dev/null
mkdir tls/etc
cp tls/valkey.conf tls/cert.pem tls/key.pem tls/etc/
docker cp tls/etc "$name:/usr/local/etc/valkey"
docker cp tls/users.acl "$name:/data/users.acl"
docker start "$name" >/dev/null

admin() { docker exec "$name" valkey-cli -s /tmp/valkey.sock --user basalith-admin --pass "$admin_pw" --no-auth-warning "$@"; }
i=0
until [ "$(admin PING 2>/dev/null)" = PONG ]; do
  i=$((i + 1))
  if [ "$i" -gt 60 ]; then docker logs "$name"; echo "Valkey did not start" >&2; exit 1; fi
  sleep 1
done
helper rule myapp "$app_pw" | xargs docker exec "$name" valkey-cli -s /tmp/valkey.sock \
  --user basalith-admin --pass "$admin_pw" --no-auth-warning ACL SETUSER myapp

[ -d node_modules ] || npm ci --no-audit --no-fund
REDIS_URL="rediss://myapp:$app_pw@127.0.0.1:$port" \
REDIS_CA=$(cat tls/cert.pem) \
WRONG_CA=$(cat tls-wrong/cert.pem) \
node check.mjs
