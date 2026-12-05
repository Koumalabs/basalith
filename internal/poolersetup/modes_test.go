package poolersetup_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/poolsettings"
)

// The modes have a single source (poolersetup.Modes): those the console
// offers are exactly those the PgBouncer configuration accepts.
func TestModes_SingleSource(t *testing.T) {
	require.NotEmpty(t, poolsettings.Modes)
	assert.Equal(t, poolersetup.Modes, poolsettings.Modes)
	for _, m := range poolsettings.Modes {
		c := poolersetup.DefaultConfig(6432)
		c.Mode = m
		assert.NoError(t, c.Validate(), m)
	}
	c := poolersetup.DefaultConfig(6432)
	c.Mode = "statement"
	assert.Error(t, c.Validate())
}
