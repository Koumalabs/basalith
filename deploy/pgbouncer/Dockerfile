FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
# PgBouncer is compiled from the release archive, not installed from Alpine: a
# stable Alpine keeps the minor it was released with (3.22 stops at 1.24.0,
# 3.24 at 1.25.2) and does not backport the security fixes.
#
# Exact version, the same on every server: the log line format and the handling
# of line breaks in names are guarded by TestPgBouncer_NewlineInjection
# (internal/guard). It is taken up in release.json (deploy/release/manifest)
# and watched by deploy/release/image-watch.sh, which also updates the checksum.
# The archive has two addresses and one checksum: the image of an already
# published version can still be built when one of them is down.
ENV PGBOUNCER_VERSION=1.26.2
COPY *.patch /tmp/patches/
# One layer: the compiler is removed in the step that installs it, so neither
# the image nor the build cache of the server keeps it.
RUN set -eu; \
    sum=bc3c7241160cda1648d34a89bea317b2a0be5db0a276b4232b4a880d603956d7; \
    v="$PGBOUNCER_VERSION"; \
    apk add --no-cache libevent libssl3 libcrypto3 c-ares; \
    apk add --no-cache --virtual .build build-base pkgconf libevent-dev openssl-dev c-ares-dev; \
    mkdir /tmp/src; cd /tmp/src; ok=; \
    for url in \
      "https://github.com/pgbouncer/pgbouncer/releases/download/pgbouncer_$(echo "$v" | tr . _)/pgbouncer-$v.tar.gz" \
      "https://www.pgbouncer.org/downloads/files/$v/pgbouncer-$v.tar.gz"; do \
      if wget -q -T 30 -O src.tar.gz "$url" && echo "$sum  src.tar.gz" | sha256sum -c -; then ok=1; break; fi; \
    done; \
    [ -n "$ok" ] || { echo "PgBouncer $v could not be downloaded, or its checksum is wrong" >&2; exit 1; }; \
    tar -xzf src.tar.gz --strip-components=1; \
    for p in /tmp/patches/*.patch; do patch -p1 < "$p"; done; \
    ./configure --prefix=/usr --disable-debug --with-cares; \
    make -j2 pgbouncer; \
    strip pgbouncer; install -m 0755 pgbouncer /usr/bin/pgbouncer; \
    cd /; rm -rf /tmp/src /tmp/patches; apk del .build; \
    pgbouncer --version | grep -qx "PgBouncer $v"; \
    adduser -D -H -u 1001 pgbouncer
COPY pgbouncer.ini /etc/pgbouncer/pgbouncer.ini
COPY entrypoint.sh /entrypoint.sh
RUN chmod 0755 /entrypoint.sh && chown pgbouncer /etc/pgbouncer
EXPOSE 6432
# SIGINT: PgBouncer ends the transactions in progress, then stops. On SIGTERM,
# the default, it waits since 1.23 until every client has left, while it refuses
# new ones: applications keep their connections, so each stop lasted the 10 s
# after which Docker kills it. The delay is in RunArgs (--stop-timeout).
STOPSIGNAL SIGINT
USER pgbouncer
ENTRYPOINT ["/entrypoint.sh"]
