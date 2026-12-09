package install

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetUpdatesReboot(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	ctx := context.Background()

	on, err := fx.inst.UpdatesReboot(ctx)
	require.NoError(t, err)
	assert.False(t, on)
	assert.NotContains(t, fx.conf(), "BASALITH_UPDATES_REBOOT")

	require.NoError(t, fx.inst.SetUpdatesReboot(ctx, true))
	assert.Equal(t, "on", fx.conf()["BASALITH_UPDATES_REBOOT"])
	on, err = fx.inst.UpdatesReboot(ctx)
	require.NoError(t, err)
	assert.True(t, on)
	// The digest follows: nothing is pending for the next command.
	_, _, err = fx.inst.moduleBase()
	require.NoError(t, err)

	require.NoError(t, fx.inst.SetUpdatesReboot(ctx, false))
	assert.NotContains(t, fx.conf(), "BASALITH_UPDATES_REBOOT", "off is never written: a rollback must read the file")
	_, _, err = fx.inst.moduleBase()
	require.NoError(t, err)
}

func TestSetUpdatesReboot_RefusesPendingEdit(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	c := fx.conf()
	c["BASALITH_UPDATES_REBOOT"] = "on" // edited by hand, not applied
	fx.writeConf(c)
	err := fx.inst.SetUpdatesReboot(context.Background(), false)
	require.Error(t, err)
	assert.Equal(t, "on", fx.conf()["BASALITH_UPDATES_REBOOT"])
}
