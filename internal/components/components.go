// Package components lists what this binary runs in containers.
package components

import (
	"strings"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/release"
)

// Embedded returns the components of the binary in place, as components.json
// carries those of a published version.
func Embedded() release.Components {
	return release.Components{
		release.ComponentPostgres:  {Version: pgsetup.Version(), Image: pgsetup.ImageDigest},
		release.ComponentPgBouncer: {Version: poolersetup.Version(), Image: poolersetup.ImageTag()},
		release.ComponentValkey:    {Version: valkeyVersion(), Image: cachesetup.Image},
	}
}

// valkeyVersion reads "9.2.1" in "valkey/valkey:9.2.1@sha256:…".
func valkeyVersion() string {
	tag, _, _ := strings.Cut(strings.TrimPrefix(cachesetup.Image, "valkey/valkey:"), "@")
	return tag
}
