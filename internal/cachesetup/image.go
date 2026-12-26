// Package cachesetup installs and runs the shared Valkey cache.
package cachesetup

// Image is the official Valkey image, pinned by the digest of its multi-arch
// index (linux/amd64 and linux/arm64).
const Image = "valkey/valkey:9.2.2@sha256:4f4df4329a2987d49cc51196136f523cbba2f8bd331cca23a7d85ca058e2d28d"

// Pins lists every Valkey image Basalith has pinned, the current one (Image)
// last. When the pin changes, append the new one: never edit or remove an
// entry, or servers would keep the old image forever. Only references by
// digest: a tag alone may be the user's own image.
var Pins = []string{
	"valkey/valkey:9.2.1@sha256:1b0f8bddc9e92cfb06880738844dcfab84133c7b6a4825f5379cfcd7b8d53c70", // v0.2.0
	Image,
}

// Socket is the Unix socket of Valkey, where the console connects as
// basalith-admin.
const Socket = "/run/basalith/valkey/valkey.sock"
