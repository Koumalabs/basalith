package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
)

// The console and the installer must agree on where Valkey's socket is.
func TestFromEnv_ValkeySocketIsTheInstalledOne(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	t.Setenv("BASALITH_VALKEY_SOCKET", "")
	c, err := FromEnv()
	require.NoError(t, err)
	assert.Equal(t, cachesetup.Socket, c.ValkeySocket)
}
