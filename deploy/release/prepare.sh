#!/bin/sh
# Prepares the three release files that depend on the version:
# build/release/version.txt, build/release/install.sh (the copy of
# deploy/install/install.sh where @MIN_VERSION@ becomes the version number) and
# build/release/release.json (deploy/release/manifest: securitySince, Postgres
# and PgBouncer versions, summary).
# Called by the "before" hook of .goreleaser.yaml.
#
# Usage: prepare.sh <tag> <is_snapshot>
#   <tag>          vX.Y.Z (the release tag)
#   <is_snapshot>  "true" only for `goreleaser --snapshot`: the tag is then not
#                  a version, so 0.0.0 is used. Any other value requires a
#                  strict vX.Y.Z tag.
set -eu

tag="${1:-}"
snapshot="${2:-false}"

if [ "$snapshot" = "true" ]; then
	tag="v0.0.0"
fi

if ! printf '%s\n' "$tag" | grep -Eq '^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$'; then
	echo "prepare.sh: the tag \"$tag\" is not of the form vX.Y.Z." >&2
	exit 1
fi
version="${tag#v}"

root="$(cd "$(dirname "$0")/../.." && pwd)"
src="$root/deploy/install/install.sh"
out="$root/build/release"

grep -q '@MIN_VERSION@' "$src" || {
	echo "prepare.sh: the @MIN_VERSION@ marker is missing from $src." >&2
	exit 1
}

rm -rf "$out"
mkdir -p "$out"
printf '%s\n' "$tag" >"$out/version.txt"
sed "s/@MIN_VERSION@/$version/g" "$src" >"$out/install.sh"
chmod 755 "$out/install.sh"

if grep -q '@MIN_VERSION@' "$out/install.sh"; then
	echo "prepare.sh: an @MIN_VERSION@ marker is left in install.sh." >&2
	exit 1
fi
grep -q "^MIN_VERSION='$version'\$" "$out/install.sh" || {
	echo "prepare.sh: MIN_VERSION does not have the expected value ($version)." >&2
	exit 1
}

# The version summary is the first line of the tag message, only if the tag is
# annotated (on a lightweight tag, git would return the commit message). Empty
# otherwise, and in snapshot mode.
summary=""
if [ "$snapshot" != "true" ] && [ "$(git -C "$root" cat-file -t "refs/tags/$tag" 2>/dev/null || true)" = "tag" ]; then
	summary="$(git -C "$root" tag -l --format='%(contents)' "$tag" | head -n 1)"
fi

# Refuses a securitySince newer than the version, a Dockerfile without an exact
# PgBouncer version, or a summary the server would refuse.
# In snapshot mode (v0.0.0), securitySince stays empty: any number would be
# newer than the version.
snapflag=""
if [ "$snapshot" = "true" ]; then
	snapflag="-snapshot"
fi
# shellcheck disable=SC2086 # empty or a single word
(cd "$root" && go run ./deploy/release/manifest -version "$tag" $snapflag -summary "$summary" -out "$out/release.json")
test -s "$out/release.json" || {
	echo "prepare.sh: release.json was not written." >&2
	exit 1
}
test -s "$out/components.json" || {
	echo "prepare.sh: components.json was not written." >&2
	exit 1
}
