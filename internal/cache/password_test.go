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

	require.NoError(t, a.KeepPassword(ctx, "next-pw"))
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
