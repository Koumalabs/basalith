FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
# Exact package version, the same on every server: the log line format and the
# handling of line breaks in names were measured on 1.24;
# TestPgBouncer_NewlineInjection (internal/guard) guards them. Read with
# "docker run --rm alpine:3.22@<digest> apk policy pgbouncer". It is taken up
# in release.json (deploy/release/manifest) and watched by deploy/release/image-watch.sh.
# Alpine only keeps the latest revision of a package: when the exact revision
# has disappeared from the repository, the same minor ("~1.24") is installed,
# so that the image of an already published version can still be built on the
# servers.
RUN (apk add --no-cache pgbouncer=1.24.0-r0 || apk add --no-cache 'pgbouncer~1.24') \
 && adduser -D -H -u 1001 pgbouncer
COPY pgbouncer.ini /etc/pgbouncer/pgbouncer.ini
COPY entrypoint.sh /entrypoint.sh
RUN chmod 0755 /entrypoint.sh && chown pgbouncer /etc/pgbouncer
EXPOSE 6432
USER pgbouncer
ENTRYPOINT ["/entrypoint.sh"]
