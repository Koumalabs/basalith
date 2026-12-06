// Package cachesetup installs and runs the shared Valkey cache.
package cachesetup

// Image is the official Valkey image, pinned by the digest of its multi-arch
// index (linux/amd64 and linux/arm64).
const Image = "valkey/valkey:9.2.1@sha256:1b0f8bddc9e92cfb06880738844dcfab84133c7b6a4825f5379cfcd7b8d53c70"

// Socket is the Unix socket of Valkey, where the console connects as
// basalith-admin.
const Socket = "/run/basalith/valkey/valkey.sock"
