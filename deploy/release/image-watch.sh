#!/bin/sh
# Watches the images Basalith pins and opens a pull request when one of them
# has a newer version. Run every day by .github/workflows/image-watch.yml; it
# publishes nothing and creates no version: the maintainer reviews, merges,
# then publishes (docs/release.md).
#
# Usage: image-watch.sh postgres | pgbouncer | valkey
#
#   postgres   the latest minor of the embedded major (official feed
#              https://www.postgresql.org/versions.json) against the one in
#              internal/pgsetup/container.go. Updates that file,
#              deploy/dev/compose.yaml and every Go file that cites the image
#              (internal/testenv, integration tests), with the digest of the
#              multi-architecture index.
#   pgbouncer  the Alpine image (same tag, new digest) and the latest PgBouncer
#              release, whatever its minor, against deploy/pgbouncer/Dockerfile.
#              Security fixes only come out on the latest minor. The CI of the
#              request says whether the log format changed
#              (TestPgBouncer_NewlineInjection) and whether a patch of
#              deploy/pgbouncer no longer applies (its first lines say what to
#              check before deleting or adapting it).
#
#   valkey     the digest of the pinned valkey/valkey tag (a rebuilt tag), against
#              internal/cachesetup/image.go. The tag itself (9.2.2) is moved by
#              hand: a new Valkey version changes what the cache does.
#
# Only one open request at a time per image (branch image-watch/<image>-...),
# and a branch that was already pushed is not redone: delete it to run again.
#
# Environment:
#   IMAGE_WATCH_DRY_RUN=1          changes the files, without git or a request
#   IMAGE_WATCH_VERSIONS_FILE      Postgres feed read from this file (tests)
#   IMAGE_WATCH_DIGEST             digest of the new Postgres image (tests)
#   IMAGE_WATCH_ALPINE_DIGEST      digest of the new Alpine image (tests)
#   IMAGE_WATCH_VALKEY_DIGEST      digest of the new Valkey image (tests)
#   IMAGE_WATCH_PGBOUNCER          new "X.Y.Z" PgBouncer version (tests)
#   IMAGE_WATCH_PGBOUNCER_SHA256   checksum of its archive (tests)
#   IMAGE_WATCH_BASE               base branch of the request (default: main)
#   GITHUB_OUTPUT                  receives "<image>=<branch>" if a request is opened
set -eu

image="${1:-}"
case "$image" in
postgres | pgbouncer | valkey) ;;
*)
	echo "usage: image-watch.sh postgres | pgbouncer | valkey" >&2
	exit 2
	;;
esac

root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
container=internal/pgsetup/container.go
dockerfile=deploy/pgbouncer/Dockerfile
valkeyfile=internal/cachesetup/image.go
base="${IMAGE_WATCH_BASE:-main}"
dry="${IMAGE_WATCH_DRY_RUN:-0}"

die() {
	echo "image-watch: $*" >&2
	exit 1
}

# replace <old> <new> <file>...: literal replacement, like sed -i without
# depending on it (GNU and BSD differ).
replace() {
	rep_old="$1"
	rep_new="$2"
	shift 2
	for rep_file in "$@"; do
		OLD="$rep_old" NEW="$rep_new" awk '
			BEGIN { o = ENVIRON["OLD"]; n = ENVIRON["NEW"]; lo = length(o) }
			{
				out = ""; s = $0
				while ((i = index(s, o)) > 0) { out = out substr(s, 1, i - 1) n; s = substr(s, i + lo) }
				print out s
			}' "$rep_file" >"$rep_file.image-watch" && cat "$rep_file.image-watch" >"$rep_file" && rm -f "$rep_file.image-watch"
	done
}

# digest <image:tag>: the digest of the multi-architecture index, which must
# cover amd64 and arm64 (never the digest of a single platform).
digest() {
	raw="$(docker buildx imagetools inspect --raw "$1")" || die "cannot read $1"
	archs="$(printf '%s' "$raw" | jq -r '[.manifests[]?.platform.architecture] | join(" ")')"
	case " $archs " in *" amd64 "*) ;; *) die "$1 has no amd64 image" ;; esac
	case " $archs " in *" arm64 "*) ;; *) die "$1 has no arm64 image" ;; esac
	d="$(docker buildx imagetools inspect "$1" | awk '/^Digest:/ {print $2; exit}')"
	printf '%s\n' "$d"
}

check_digest() {
	printf '%s\n' "$1" | grep -Eq '^sha256:[0-9a-f]{64}$' || die "unreadable digest: $1"
}

# Does a request or a branch already exist? Nothing to do in that case.
already() {
	if [ "$dry" = "1" ]; then
		return 1
	fi
	open="$(gh pr list --state open --json headRefName --jq ".[].headRefName | select(startswith(\"image-watch/$image-\"))")"
	if [ -n "$open" ]; then
		echo "A request is already open for $image ($open): nothing to do."
		return 0
	fi
	if git ls-remote --exit-code --heads origin "$1" >/dev/null 2>&1; then
		echo "Branch $1 already exists: nothing to do (delete it to run again)."
		return 0
	fi
	return 1
}

# publish <branch> <title> <body>: branch, commit, push, request.
publish() {
	branch="$1"
	title="$2"
	body="$3"
	if [ "$dry" = "1" ]; then
		echo "[dry run] branch $branch: $title"
		git diff --stat
		return 0
	fi
	git config user.name "github-actions[bot]"
	git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
	git switch -c "$branch"
	git add -A
	git commit -q -m "$title" -m "Opened by deploy/release/image-watch.sh."
	git push origin "$branch"
	gh pr create --base "$base" --head "$branch" --title "$title" --body "$body"
	if [ -n "${GITHUB_OUTPUT:-}" ]; then
		printf '%s=%s\n' "$image" "$branch" >>"$GITHUB_OUTPUT"
	fi
}

watch_postgres() {
	cur="$(sed -n 's/^[[:space:]]*Image = "postgres:\([0-9][0-9]*\.[0-9][0-9]*\)"$/\1/p' "$container")"
	[ -n "$cur" ] || die "Postgres version not found in $container"
	major="${cur%%.*}"
	curminor="${cur#*.}"

	if [ -n "${IMAGE_WATCH_VERSIONS_FILE:-}" ]; then
		feed="$(cat "$IMAGE_WATCH_VERSIONS_FILE")"
	else
		feed="$(curl -fsS --max-time 30 -A basalith-image-watch https://www.postgresql.org/versions.json)" || die "cannot read the postgresql.org feed"
	fi
	minor="$(printf '%s' "$feed" | jq -r --arg m "$major" '[.[] | select(.major == $m) | .latestMinor] | first // empty')"
	printf '%s\n' "$minor" | grep -Eq '^[0-9]+$' || die "the feed gives no minor for Postgres $major"
	new="$major.$minor"

	if [ "$minor" -le "$curminor" ]; then
		echo "Postgres $cur is up to date (upstream: $new)."
		return 0
	fi
	branch="image-watch/postgres-$new"
	already "$branch" && return 0

	dig="${IMAGE_WATCH_DIGEST:-}"
	[ -n "$dig" ] || dig="$(digest "postgres:$new")"
	check_digest "$dig"
	olddig="$(sed -n 's/.*ImageDigest = Image + "@\(sha256:[0-9a-f]*\)".*/\1/p' "$container")"
	[ -n "$olddig" ] || die "digest not found in $container"

	# Every file that cites the old tag, then the digest.
	files="$(git grep -l "postgres:$cur" -- '*.go' deploy/dev/compose.yaml || true)"
	[ -n "$files" ] || die "no file cites postgres:$cur"
	# shellcheck disable=SC2086 # a list of paths without spaces
	replace "postgres:$cur" "postgres:$new" $files
	replace "$olddig" "$dig" "$container"
	grep -q "Image = \"postgres:$new\"" "$container" || die "$container was not updated"
	grep -q "$dig" "$container" || die "the digest was not written to $container"

	publish "$branch" "chore(postgres): Postgres $new (image watch)" "Postgres $new is out (feed https://www.postgresql.org/versions.json); Basalith embeds $cur.

This request updates the tag and the digest of the multi-architecture index (\`$dig\`) in \`internal/pgsetup/container.go\`, \`deploy/dev/compose.yaml\` and the Go files that cite the image.

The same workflow runs the CI on this branch: its result is added as a comment. If the minor fixes a vulnerability, then publish a version marked \"security\" (\`docs/release.md\`, \"Publish a security update\")."
}

watch_pgbouncer() {
	from="$(sed -n 's/^FROM alpine:\([0-9][0-9.]*\)@\(sha256:[0-9a-f]\{64\}\)$/\1 \2/p' "$dockerfile")"
	[ -n "$from" ] || die "FROM alpine:<tag>@sha256:... not found in $dockerfile"
	tag="${from% *}"
	olddig="${from#* }"
	old="$(sed -n 's/^ENV PGBOUNCER_VERSION=\([0-9][0-9.]*\)$/\1/p' "$dockerfile")"
	[ -n "$old" ] || die "ENV PGBOUNCER_VERSION=X.Y.Z not found in $dockerfile"
	oldsum="$(sed -n 's/^ *sum=\([0-9a-f]\{64\}\);.*/\1/p' "$dockerfile")"
	[ -n "$oldsum" ] || die "checksum of the PgBouncer archive not found in $dockerfile"

	dig="${IMAGE_WATCH_ALPINE_DIGEST:-}"
	[ -n "$dig" ] || dig="$(digest "alpine:$tag")"
	check_digest "$dig"

	new="${IMAGE_WATCH_PGBOUNCER:-}"
	sum="${IMAGE_WATCH_PGBOUNCER_SHA256:-}"
	if [ -z "$new" ]; then
		rel="$(gh api repos/pgbouncer/pgbouncer/releases/latest)" || die "cannot read the PgBouncer releases"
		new="$(printf '%s' "$rel" | jq -r '.tag_name | ltrimstr("pgbouncer_") | gsub("_"; ".")')"
		sum="$(printf '%s' "$rel" | jq -r --arg n "pgbouncer-$new.tar.gz" '[.assets[] | select(.name == $n) | .digest // ""] | first // "" | ltrimstr("sha256:")')"
	fi
	printf '%s\n' "$new" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || die "unreadable PgBouncer version: $new"
	# Never backwards: a fix of an older minor can be published last.
	if [ "$(printf '%s\n%s\n' "$old" "$new" | sort -V | tail -n 1)" = "$old" ]; then
		new="$old"
		sum="$oldsum"
	fi

	if [ "$dig" = "$olddig" ] && [ "$new" = "$old" ]; then
		echo "PgBouncer $old on alpine:$tag is up to date."
		return 0
	fi
	if [ "$new" = "$old" ]; then
		name="alpine-$(printf '%s' "$dig" | cut -c8-19)"
	else
		name="$new"
		# The two addresses of the Dockerfile must give the same archive.
		if [ -z "${IMAGE_WATCH_PGBOUNCER_SHA256:-}" ]; then
			site="$(curl -fsSL --max-time 30 -A basalith-image-watch "https://www.pgbouncer.org/downloads/files/$new/pgbouncer-$new.tar.gz.sha256" | awk '{print $1; exit}')" ||
				die "cannot read the checksum of PgBouncer $new on pgbouncer.org"
			[ "$site" = "$sum" ] || die "PgBouncer $new: GitHub and pgbouncer.org give two checksums"
		fi
		printf '%s\n' "$sum" | grep -Eq '^[0-9a-f]{64}$' || die "unreadable checksum: $sum"
	fi
	branch="image-watch/pgbouncer-$name"
	already "$branch" && return 0

	replace "$olddig" "$dig" "$dockerfile"
	replace "ENV PGBOUNCER_VERSION=$old" "ENV PGBOUNCER_VERSION=$new" "$dockerfile"
	replace "$oldsum" "$sum" "$dockerfile"
	grep -q "$dig" "$dockerfile" || die "$dockerfile did not get the digest"
	grep -qx "ENV PGBOUNCER_VERSION=$new" "$dockerfile" || die "$dockerfile did not get the version"
	grep -q "sum=$sum;" "$dockerfile" || die "$dockerfile did not get the checksum"

	publish "$branch" "chore(pgbouncer): PgBouncer $new on alpine:$tag (image watch)" "Base image \`alpine:$tag\`: \`$olddig\` becomes \`$dig\` (multi-architecture index). PgBouncer: \`$old\` becomes \`$new\` in \`deploy/pgbouncer/Dockerfile\` (changes: https://www.pgbouncer.org/changelog.html).

The same workflow runs the CI on this branch: its result is added as a comment. If the image does not build because a patch of \`deploy/pgbouncer\` is refused, read the top of the patch: it says why it exists and which test must pass without it. The next version's \`release.json\` will pick up the version. If the change fixes a vulnerability, publish a version marked \"security\" (\`docs/release.md\`)."
}

watch_valkey() {
	from="$(sed -n 's/^const Image = "valkey\/valkey:\([0-9][0-9.]*\)@\(sha256:[0-9a-f]\{64\}\)"$/\1 \2/p' "$valkeyfile")"
	[ -n "$from" ] || die "const Image = \"valkey/valkey:<tag>@sha256:...\" not found in $valkeyfile"
	tag="${from% *}"
	olddig="${from#* }"

	dig="${IMAGE_WATCH_VALKEY_DIGEST:-}"
	[ -n "$dig" ] || dig="$(digest "valkey/valkey:$tag")"
	check_digest "$dig"
	if [ "$dig" = "$olddig" ]; then
		echo "valkey/valkey:$tag is up to date."
		return 0
	fi
	branch="image-watch/valkey-$(printf '%s' "$dig" | cut -c8-19)"
	already "$branch" && return 0

	replace "$olddig" "$dig" "$valkeyfile"
	grep -q "$dig" "$valkeyfile" || die "$valkeyfile did not get the digest"

	publish "$branch" "chore(valkey): valkey/valkey:$tag digest (image watch)" "The tag \`valkey/valkey:$tag\` now points to \`$dig\` (multi-architecture index) instead of \`$olddig\`, in \`internal/cachesetup/image.go\`.

The same workflow runs the CI on this branch. A new image empties the cache when the server recreates the container."
}

case "$image" in
valkey) watch_valkey ;;
postgres) watch_postgres ;;
pgbouncer) watch_pgbouncer ;;
esac
