#!/bin/sh
# Installs Basalith: downloads the latest version (or BASALITH_VERSION),
# verifies its signature, then runs "basalith install". Nothing is executed
# until the signature and the checksums are verified. The script's arguments
# are passed on to "basalith install"
# (curl -fsSL ... | sh -s -- --domain db.exemple.com --email me@exemple.com).
#
# Environment variables:
#   BASALITH_VERSION   a specific version, "X.Y.Z" or "vX.Y.Z" (default: the latest)
#   BASALITH_BASE_URL  another source for the files (mirror, tests), starting with
#                      https:// or http://. Only http:// allows plain http; without
#                      this variable, https only. It never changes the key.
#   TMPDIR             temporary folder (must allow execution)
#   BASALITH_TTY       terminal given to the installer (/dev/tty; reserved for tests)
set -eu

# Minimum version served under "latest": the release replaces @MIN_VERSION@
# with the tag number. A marker that was not replaced stops the script.
MIN_VERSION='@MIN_VERSION@'

die() {
	printf 'basalith: %s\n' "$*" >&2
	exit 1
}

need() { # command package
	command -v "$1" >/dev/null 2>&1 || die "$1 is missing, install it: sudo apt install $2"
}

# Accepts X.Y.Z or vX.Y.Z, nothing else (no prerelease, no line break, no
# leading zero, at most 9 digits per field: no integer overflow).
valid_version() {
	case "$1" in
	'' | *[!0-9.v]*) return 1 ;;
	esac
	printf '%s\n' "$1" | grep -Eq '^v?(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$'
}

# version_lt A B: true if A < B, field by field and numerically.
version_lt() {
	a="${1#v}"
	b="${2#v}"
	for i in 1 2 3; do
		x="$(printf '%s' "$a" | cut -d . -f "$i")"
		y="$(printf '%s' "$b" | cut -d . -f "$i")"
		[ "$x" -lt "$y" ] && return 0
		[ "$x" -gt "$y" ] && return 1
	done
	return 1
}

main() {
	# 1. Supported system: Linux amd64 or arm64.
	[ "$(uname -s)" = "Linux" ] || die "Basalith installs on Linux only (detected system: $(uname -s))."
	case "$(uname -m)" in
	x86_64) arch=amd64 ;;
	aarch64) arch=arm64 ;;
	*) die "unsupported architecture: $(uname -m) (amd64 and arm64 only)." ;;
	esac

	# 2. Required tools.
	need curl curl
	need openssl openssl
	need awk gawk
	need grep grep
	for t in tr cut mktemp id cat chmod rm; do
		need "$t" coreutils
	done
	if command -v sha256sum >/dev/null 2>&1; then
		sha256() { sha256sum "$1" | cut -d ' ' -f 1; }
	elif command -v shasum >/dev/null 2>&1; then
		sha256() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
	else
		die "sha256sum is missing, install it: sudo apt install coreutils"
	fi

	# Under "curl ... | sh", standard input is the pipe: the installer needs a
	# real terminal (interface, password). Checked before any download.
	tty="${BASALITH_TTY:-/dev/tty}"
	# Subshell: under dash, a failed redirection on ":" (a special builtin)
	# would end the script with no message.
	( : <"$tty" ) 2>/dev/null ||
		die "no terminal: run \"sh install.sh\" from an interactive session, or \"basalith install --yes --domain ... --email ...\" (password on the first line of standard input)."

	valid_version "$MIN_VERSION" || die "invalid MIN_VERSION ($MIN_VERSION): this script was not prepared by the release."

	# Requested version: validated before any URL is built.
	want=""
	if [ -n "${BASALITH_VERSION:-}" ]; then
		valid_version "$BASALITH_VERSION" || die "invalid BASALITH_VERSION: expected X.Y.Z."
		want="v${BASALITH_VERSION#v}"
	fi

	case "${BASALITH_BASE_URL:-}" in
	'')
		base="https://github.com/Koumalabs/basalith/releases"
		proto='=https'
		;;
	http://*)
		base="${BASALITH_BASE_URL%/}"
		proto='=http,https'
		;;
	https://*)
		base="${BASALITH_BASE_URL%/}"
		proto='=https'
		;;
	*) die "BASALITH_BASE_URL must start with https:// or http://." ;;
	esac
	if [ -n "$want" ]; then
		url="$base/download/$want"
	else
		url="$base/latest/download"
	fi

	# 3. Temporary folder, removed on exit.
	tmp="$(mktemp -d "${TMPDIR:-/tmp}/basalith.XXXXXX")"
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 130' HUP INT TERM

	fetch() { # name max_size
		curl -fsSL --proto "$proto" --proto-redir "$proto" --tlsv1.2 --max-filesize "$2" \
			-o "$tmp/$1" "$url/$1" || die "cannot download $url/$1."
	}

	# Expected checksum of a file according to checksums.txt (empty if it is not listed).
	listed_sum() {
		awk -v n="$1" '$2 == n || $2 == "*" n { print $1; exit }' "$tmp/checksums.txt"
	}

	# Checks that a downloaded file matches the signed checksum.
	check_sum() {
		expected="$(listed_sum "$1")"
		[ -n "$expected" ] || die "$1 is not listed in checksums.txt."
		[ "$(sha256 "$tmp/$1")" = "$expected" ] ||
			die "wrong checksum for $1: the file does not match the signed version."
	}

	# Public signing key (copy of internal/release/cosign.pub).
	cat >"$tmp/cosign.pub" <<'KEY'
-----BEGIN PUBLIC KEY-----
MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEtn+E8n5ObsQ4im6HnfcDclbyoggL
G6t2bc+HPTbo21PULDkr4TsDaQUx5W7rhzCsm2t0848oovppi5r69jKi1A==
-----END PUBLIC KEY-----
KEY

	# 4. The signature first, then the rest.
	fetch checksums.txt 1048576
	fetch checksums.txt.sig 1048576

	# The signature is base64 (cosign sign-blob), with or without a line break.
	tr -d ' \n\r' <"$tmp/checksums.txt.sig" | openssl base64 -d -A -out "$tmp/sig.bin" 2>/dev/null ||
		die "invalid signature: checksums.txt.sig is unreadable."
	openssl dgst -sha256 -verify "$tmp/cosign.pub" -signature "$tmp/sig.bin" "$tmp/checksums.txt" >/dev/null 2>&1 ||
		die "invalid signature: checksums.txt is not signed by the Basalith key. Nothing was executed."

	fetch version.txt 1048576
	check_sum version.txt
	served="$(cat "$tmp/version.txt")"
	valid_version "$served" || die "version.txt is unreadable."
	served="v${served#v}"
	if [ -n "$want" ]; then
		[ "$served" = "$want" ] || die "the served version ($served) does not match the requested version ($want)."
		if version_lt "$want" "$MIN_VERSION"; then
			printf 'basalith: warning, %s is older than the minimum version %s.\n' "$want" "$MIN_VERSION" >&2
		fi
	else
		# Rollback: a replayed "latest" must not serve an old version.
		if version_lt "$served" "$MIN_VERSION"; then
			die "the latest served version ($served) is older than the minimum version (v${MIN_VERSION#v}): refused."
		fi
		# The binary comes from the same release as version.txt.
		url="$base/download/$served"
	fi

	bin="basalith_linux_$arch"
	fetch "$bin" 209715200
	check_sum "$bin"

	# 5. Only now: execution.
	chmod 0755 "$tmp/$bin"
	rc=0
	"$tmp/$bin" version >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 126 ] || die "the temporary folder does not allow execution (noexec): run again with TMPDIR=<executable folder>."
	printf 'basalith: signature verified, installing %s.\n' "$served"
	# No "exec": the shell stays so that the trap removes the temporary folder
	# (and the binary) once the installation is done.
	if [ "$(id -u)" = "0" ]; then
		"$tmp/$bin" install "$@" <"$tty"
	else
		need sudo sudo
		# shellcheck disable=SC2024 # intended redirection: the user's terminal
		sudo "$tmp/$bin" install "$@" <"$tty"
	fi
}

main "$@"
