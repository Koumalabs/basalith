package cache_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cacheaccess"
)

// Two accesses whose names share a beginning (shop, shop-dev) never reach
// each other's keys: the prefix ends with ':', which a name cannot hold.
func TestAccessRule_PrefixesDoNotOverlap(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, a.CreateUser(ctx, "shop", "shop-pw"))
	require.NoError(t, a.CreateUser(ctx, "shop-dev", "shop-dev-pw"))
	shop, err := v.client(t, "shop", "shop-pw")
	require.NoError(t, err)
	dev, err := v.client(t, "shop-dev", "shop-dev-pw")
	require.NoError(t, err)

	requireNoPerm(t, do(ctx, shop, "GET", "shop-dev:x").Error(), "shop: GET shop-dev:x")
	requireNoPerm(t, do(ctx, shop, "SET", "shop-dev:y", "1").Error(), "shop: SET shop-dev:y")
	requireNoPerm(t, do(ctx, dev, "GET", "shop:x").Error(), "shop-dev: GET shop:x")
	require.NoError(t, do(ctx, shop, "SET", "shop:x", "1").Error())
	require.NoError(t, do(ctx, dev, "SET", "shop-dev:x", "1").Error())
}

// Users flags what Basalith did not create: a rule other than AccessRule, or
// a name outside the format of an access. default and basalith-admin are
// never listed.
func TestUsers_FlagsCustomRules(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, a.CreateUser(ctx, "shop", "shop-pw"))
	require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", "legacy", "on", ">pw", "~*", "+@all").Error())
	require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", "Bad_Name", "on", ">pw", "~Bad_Name:*").Error())

	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []cacheaccess.User{
		{Name: "shop", On: true, Standard: true},
		{Name: "legacy", On: true, Standard: false},
		{Name: "Bad_Name", On: true, Standard: false},
	}, users)
}

// A standard rule with one more key pattern, a channel or one command less is
// no longer standard.
func TestUsers_FlagsAlteredRules(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	for _, extra := range [][]string{{"~other:*"}, {"&news"}, {"+keys"}, {"-get"}} {
		name := "app" + strings.NewReplacer("~", "k", "&", "c", "+", "p", "-", "m", ":", "", "*", "").Replace(extra[0])
		require.NoError(t, a.CreateUser(ctx, name, "pw"))
		require.NoError(t, do(ctx, a.Client(), append([]string{"ACL", "SETUSER", name}, extra...)...).Error())
	}
	users, err := a.Users(ctx)
	require.NoError(t, err)
	require.Len(t, users, 4)
	for _, u := range users {
		assert.False(t, u.Standard, u.Name)
	}
}

// DisableUser is the first step of a delete: the clients are closed, the
// password stops working, and the user stays, off, across a restart.
func TestDisableUser_CutsAndKeepsUser(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, a.CreateUser(ctx, "shop", "shop-pw"))
	shop, err := v.client(t, "shop", "shop-pw")
	require.NoError(t, err)
	require.NoError(t, do(ctx, shop, "SET", "shop:a", "1").Error())

	require.NoError(t, a.DisableUser(ctx, "shop"))
	require.Error(t, do(ctx, shop, "GET", "shop:a").Error(), "the open client is closed")
	_, err = v.client(t, "shop", "shop-pw")
	require.Error(t, err, "a new login fails")
	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.Equal(t, []cacheaccess.User{{Name: "shop", On: false, Standard: true}}, users)

	v.restart(t)
	a = v.admin(t)
	users, err = a.Users(ctx)
	require.NoError(t, err)
	assert.Equal(t, []cacheaccess.User{{Name: "shop", On: false, Standard: true}}, users, "saved in the ACL file")
	_, err = v.client(t, "shop", "shop-pw")
	require.Error(t, err)
}

// A standard rule with a flag Basalith never sets (nopass) is custom.
// skip-sanitize-payload is accepted by Valkey 9.2 but neither reported by
// ACL GETUSER nor saved in the ACL file: the user stays standard.
func TestUsers_FlagsExtraFlags(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	for name, flag := range map[string]string{"open": "nopass", "raw": "skip-sanitize-payload"} {
		require.NoError(t, a.CreateUser(ctx, name, "pw"))
		require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", name, flag).Error())
	}
	require.NoError(t, a.CreateUser(ctx, "plain", "pw"))
	require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", "plain", "sanitize-payload").Error())
	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []cacheaccess.User{
		{Name: "open", On: true, Standard: false},
		{Name: "raw", On: true, Standard: true},
		{Name: "plain", On: true, Standard: true},
	}, users)
}

// Reserved names (default, basalith*) are never listed: they cannot be
// deleted either.
func TestUsers_HidesReserved(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", "basalith-old", "on", ">pw", "~*", "+@all").Error())
	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.Empty(t, users)
}

// DisableUser does not create a user that is not there.
func TestDisableUser_Missing(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.ErrorIs(t, a.DisableUser(ctx, "nobody"), cacheaccess.ErrNotFound)
	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.Empty(t, users)
}

func TestRemoveUser_Missing(t *testing.T) {
	v := startValkey(t)
	a := v.admin(t)
	require.NoError(t, a.RemoveUser(context.Background(), "nobody"))
}

// The three steps of a delete: disable, delete the keys, remove the user.
// The keys of the other accesses stay.
func TestDelete_ThreeSteps(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a, myapp, other := accessUsers(t, v)
	// More keys than one SCAN page.
	for i := range 2500 {
		require.NoError(t, do(ctx, myapp, "SET", "myapp:"+strconv.Itoa(i), "x").Error())
	}
	require.NoError(t, a.DisableUser(ctx, "myapp"))
	require.NoError(t, a.DeleteKeys(ctx, "myapp"))
	require.NoError(t, a.RemoveUser(ctx, "myapp"))

	info, err := a.Info(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), info.Keys, "only other:a is left")
	got, err := do(ctx, other, "GET", "other:a").ToString()
	require.NoError(t, err)
	assert.Equal(t, "secret", got)

	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.Equal(t, []cacheaccess.User{{Name: "other", On: true, Standard: true}}, users)

	require.NoError(t, do(ctx, a.Client(), "ACL", "LOAD").Error())
	users, err = a.Users(ctx)
	require.NoError(t, err)
	assert.Len(t, users, 1, "the removal is saved")
}

// A hand-made user whose name holds pattern characters only loses its own
// keys: the name is escaped in SCAN MATCH.
func TestDeleteKeys_EscapesPattern(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	c := a.Client()
	for _, k := range []string{"a*:1", "ab:1", "ab:2"} {
		require.NoError(t, do(ctx, c, "SET", k, "x").Error())
	}
	require.NoError(t, a.DeleteKeys(ctx, "a*"))
	n, err := do(ctx, c, "EXISTS", "a*:1", "ab:1", "ab:2").AsInt64()
	require.NoError(t, err)
	assert.Equal(t, int64(2), n, "only a*:1 is gone")
}

func TestClientCounts(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, a.CreateUser(ctx, "shop", "shop-pw"))
	require.NoError(t, a.CreateUser(ctx, "blog", "blog-pw"))
	for _, u := range []string{"shop", "shop", "blog"} {
		_, err := v.client(t, u, u+"-pw")
		require.NoError(t, err)
	}
	counts, err := a.ClientCounts(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"shop": 2, "blog": 1}, counts)
}

// The admin connection sends no keep-alive PING of its own: valkey-go's
// default would ping an idle connection every second (one PING seen in 3 s
// without the fix). Nothing else pings here, so the count must not move.
func TestDial_NoBackgroundPing(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	pings := func() int {
		s, err := do(ctx, a.Client(), "INFO", "commandstats").ToString()
		require.NoError(t, err)
		for _, line := range strings.Split(s, "\r\n") {
			if rest, ok := strings.CutPrefix(line, "cmdstat_ping:calls="); ok {
				n, err := strconv.Atoi(rest[:strings.IndexByte(rest, ',')])
				require.NoError(t, err)
				return n
			}
		}
		return 0
	}
	before := pings()
	time.Sleep(3 * time.Second)
	assert.Equal(t, before, pings(), "PING sent while idle")
}

// The Lazy handle carries the operations of accesses.
func TestLazy_AccessOperations(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	l := cache.NewLazyDial(func(ctx context.Context) (*cache.Admin, error) {
		return cache.DialAddr(ctx, v.addr, v.tls, adminPwIT)
	})
	t.Cleanup(l.Close)
	require.NoError(t, l.CreateUser(ctx, "shop", "shop-pw"))
	_, err := v.client(t, "shop", "shop-pw")
	require.NoError(t, err)
	counts, err := l.ClientCounts(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"shop": 1}, counts)
	require.NoError(t, l.ResetPassword(ctx, "shop", "new-pw"))
	require.NoError(t, l.DisableUser(ctx, "shop"))
	require.NoError(t, l.DeleteKeys(ctx, "shop"))
	require.NoError(t, l.RemoveUser(ctx, "shop"))
	users, err := l.Users(ctx)
	require.NoError(t, err)
	assert.Empty(t, users)
	require.ErrorIs(t, l.RemoveUser(ctx, "default"), cacheaccess.ErrNameReserved)
}
