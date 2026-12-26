package cache_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The password of basalith-admin changes in two steps, so that the one of
// basalith.conf always opens Valkey; what is connected with the old one is
// closed at the end.
func TestAdminPassword(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, a.CreateUser(ctx, "shop", "shop-pw"))
	old, err := v.client(t, "basalith-admin", adminPwIT)
	require.NoError(t, err)
	id := func() int64 {
		n, err := do(ctx, old, "CLIENT", "ID").ToInt64()
		if err != nil {
			return 0
		}
		return n
	}
	before := id()
	opens := func(pw string) bool {
		_, err := v.client(t, "basalith-admin", pw)
		return err == nil
	}

	require.NoError(t, a.AllowPassword(ctx, "next-pw"))
	assert.True(t, opens("next-pw"))
	assert.True(t, opens(adminPwIT))
	assert.Equal(t, before, id(), "nobody is closed yet")

	require.NoError(t, a.Repair(ctx, "next-pw"))
	assert.True(t, opens("next-pw"))
	assert.False(t, opens(adminPwIT))
	assert.NotEqual(t, before, id(), "the connection opened with the old password is closed")
	require.NoError(t, a.CheckSafe(ctx), "the caller stays connected")
	_, err = v.client(t, "shop", "shop-pw")
	assert.NoError(t, err, "the accesses do not change")

	// Saved: a restart keeps it.
	v.restart(t)
	assert.True(t, opens("next-pw"))
	assert.False(t, opens(adminPwIT))
}

// A change of password that was killed leaves the old one accepted: applying
// the configuration again takes it away. The rest of the time, it closes nobody.
func TestAdminOnlyPassword(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	other, err := v.client(t, "basalith-admin", adminPwIT)
	require.NoError(t, err)
	id := func() int64 {
		n, err := do(ctx, other, "CLIENT", "ID").ToInt64()
		if err != nil {
			return 0
		}
		return n
	}
	opens := func(pw string) bool {
		_, err := v.client(t, "basalith-admin", pw)
		return err == nil
	}
	before := id()

	require.NoError(t, a.OnlyPassword(ctx, adminPwIT))
	assert.Equal(t, before, id(), "nothing to change: nobody is closed")

	require.NoError(t, a.AllowPassword(ctx, "next-pw"))
	require.NoError(t, a.OnlyPassword(ctx, "next-pw"))
	assert.True(t, opens("next-pw"))
	assert.False(t, opens(adminPwIT))
	assert.NotEqual(t, before, id(), "the connection opened with the old password is closed")

	require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", "basalith-admin", "nopass").Error())
	require.True(t, opens("anything"))
	require.NoError(t, a.OnlyPassword(ctx, "next-pw"))
	assert.True(t, opens("next-pw"))
	assert.False(t, opens("anything"))

	v.restart(t)
	assert.False(t, opens(adminPwIT))
}

// The disk is full: the ACL file cannot be saved. The password has changed all
// the same, so what is connected with the old one is already closed: the next
// run finds the right password, and would close nobody.
func TestAdminPassword_NotSaved(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, a.AllowPassword(ctx, "next-pw"))
	old, err := v.client(t, "basalith-admin", adminPwIT)
	require.NoError(t, err)
	before, err := do(ctx, old, "CLIENT", "ID").ToInt64()
	require.NoError(t, err)
	sh := func(cmd string) {
		code, _, err := v.c.Exec(ctx, []string{"sh", "-c", cmd})
		require.NoError(t, err)
		require.Zero(t, code, cmd)
	}
	sh("chown root /data && chmod 555 /data")

	require.ErrorContains(t, a.OnlyPassword(ctx, "next-pw"), "save the Valkey ACL file")
	if id, err := do(ctx, old, "CLIENT", "ID").ToInt64(); err == nil {
		assert.NotEqual(t, before, id, "the old connection is still open")
	}

	sh("chown valkey /data && chmod 755 /data")
	require.NoError(t, a.OnlyPassword(ctx, "next-pw"))
	require.NoError(t, a.UpdateRules(ctx), "as Ensure does: it saves")
	v.restart(t)
	_, err = v.client(t, "basalith-admin", "next-pw")
	assert.NoError(t, err)
	_, err = v.client(t, "basalith-admin", adminPwIT)
	assert.Error(t, err)
}

// Turning the default user off does not close who already came in through it.
func TestRepair_ClosesTheDefaultUser(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", "default", "on", ">open", "~*", "+@all").Error())
	c, err := v.client(t, "default", "open")
	require.NoError(t, err)
	require.NoError(t, do(ctx, c, "PING").Error())
	require.NoError(t, a.Repair(ctx, adminPwIT))
	assert.Error(t, do(ctx, c, "PING").Error())
	require.NoError(t, a.CheckSafe(ctx), "the caller stays connected")
}
