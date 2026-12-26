package cache_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cacheaccess"
)

// formerRule is the rule Basalith gave an access up to 0.3.0: SCRIPT DEBUG was
// left open. Written in full: the accesses of these versions hold it.
func formerRule(name, pw string) []string {
	return []string{"ACL", "SETUSER", name,
		"reset", "on", "#" + cache.HashPassword(pw), "~" + name + ":*", "resetchannels",
		"-@all",
		"+@connection", "+@string", "+@hash", "+@list", "+@set", "+@sortedset", "+@bitmap",
		"+@hyperloglog", "+@keyspace", "+@read", "+@write", "+@transaction", "+@scripting",
		"-@dangerous", "-@admin", "-@pubsub",
		"-keys", "-scan", "-randomkey", "-dbsize", "-select", "-swapdb", "-move", "-flushdb", "-flushall",
		"-script|flush", "-script|kill", "-function", "-wait", "-waitaof", "-object", "-migrate",
		"-client|tracking", "-script|show"}
}

// An access of a former version is one of Basalith's, not a custom one: its
// password can still be changed before the server is brought up to date.
func TestUsers_FormerRuleIsStandard(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, do(ctx, a.Client(), formerRule("shop", "shop-pw")...).Error())
	require.NoError(t, do(ctx, a.Client(), append(formerRule("mine", "mine-pw"), "-get")...).Error())
	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.Equal(t, []cacheaccess.User{
		{Name: "mine", On: true, Standard: false},
		{Name: "shop", On: true, Standard: true},
	}, users)
}

// UpdateRules brings the accesses of a former version to the rule of today:
// same password, same state, connections kept, and saved in the ACL file.
// What Basalith did not write is left alone.
func TestUpdateRules(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, do(ctx, a.Client(), formerRule("shop", "shop-pw")...).Error())
	require.NoError(t, do(ctx, a.Client(), append(formerRule("leaving", "leaving-pw"), "off", "resetpass")...).Error())
	require.NoError(t, do(ctx, a.Client(), append(formerRule("mine", "mine-pw"), "-get")...).Error())
	require.NoError(t, a.CreateUser(ctx, "today", "today-pw"))
	rule := func(name string) string {
		m, err := do(ctx, a.Client(), "ACL", "GETUSER", name).AsMap()
		require.NoError(t, err)
		f := m["commands"]
		s, err := f.ToString()
		require.NoError(t, err)
		return s
	}
	mine := rule("mine")

	shop, err := v.client(t, "shop", "shop-pw")
	require.NoError(t, err)
	id, err := do(ctx, shop, "CLIENT", "ID").ToInt64()
	require.NoError(t, err)
	require.NoError(t, do(ctx, shop, "SET", "shop:a", "1").Error())
	debug := func() string {
		s, err := do(ctx, a.Client(), "ACL", "DRYRUN", "shop", "SCRIPT", "DEBUG", "YES").ToString()
		require.NoError(t, err)
		return s
	}
	require.Equal(t, "OK", debug(), "open in the former rule")

	require.NoError(t, a.UpdateRules(ctx))

	assert.NotEqual(t, "OK", debug())
	requireNoPerm(t, do(ctx, shop, "SCRIPT", "DEBUG", "YES").Error(), "SCRIPT DEBUG YES")
	got, err := do(ctx, shop, "CLIENT", "ID").ToInt64()
	require.NoError(t, err)
	assert.Equal(t, id, got, "the connection of the application is kept")
	require.NoError(t, do(ctx, shop, "GET", "shop:a").Error())
	assert.Equal(t, rule("today"), rule("shop"), "the rule of an access created today")
	assert.Equal(t, mine, rule("mine"), "a rule Basalith did not write is left alone")
	want := []cacheaccess.User{
		{Name: "leaving", On: false, Standard: true},
		{Name: "mine", On: true, Standard: false},
		{Name: "shop", On: true, Standard: true},
		{Name: "today", On: true, Standard: true},
	}
	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.Equal(t, want, users)

	v.restart(t)
	a = v.admin(t)
	users, err = a.Users(ctx)
	require.NoError(t, err)
	assert.Equal(t, want, users)
	assert.NotEqual(t, "OK", debug(), "saved in the ACL file")
	_, err = v.client(t, "shop", "shop-pw")
	require.NoError(t, err, "same password")
}

// A run whose ACL SAVE failed left the rule of today in memory only: the next
// one saves it, though it finds nothing to change.
func TestUpdateRules_SavesWhatAFailedRunLeft(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, do(ctx, a.Client(), formerRule("shop", "shop-pw")...).Error())
	require.NoError(t, do(ctx, a.Client(), "ACL", "SAVE").Error())
	require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", "shop", "-script|debug").Error())

	require.NoError(t, a.UpdateRules(ctx))

	v.restart(t)
	a = v.admin(t)
	s, err := do(ctx, a.Client(), "ACL", "DRYRUN", "shop", "SCRIPT", "DEBUG", "YES").ToString()
	require.NoError(t, err)
	assert.NotEqual(t, "OK", s)
}
