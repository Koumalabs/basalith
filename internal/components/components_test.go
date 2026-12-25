package components

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/release"
)

func TestEmbedded(t *testing.T) {
	cs := Embedded()
	require.Equal(t, cs, cs.Clean(), "every component must be publishable")
	require.Len(t, cs, 3)
	require.Equal(t, release.Component{Version: pgsetup.Version(), Image: pgsetup.ImageDigest}, cs["postgres"])
	require.Equal(t, cachesetup.Image, cs["valkey"].Image)
	require.Regexp(t, `^\d+\.\d+\.\d+$`, cs["valkey"].Version)
	require.Regexp(t, `^\d+\.\d+\.\d+$`, cs["pgbouncer"].Version)
	require.Regexp(t, `^basalith/pgbouncer:[0-9a-f]{12}$`, cs["pgbouncer"].Image)
}
