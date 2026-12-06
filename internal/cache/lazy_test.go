package cache_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cacheaccess"
)

// The console may start before Valkey, and Valkey restarts: the handle dials
// on demand, and again after a failure that is not a Valkey reply.
func TestLazy_DialsOnDemandAndAfterFailure(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	dials, up := 0, false
	l := cache.NewLazyDial(func(ctx context.Context) (*cache.Admin, error) {
		dials++
		if !up {
			return nil, errors.New("dial unix /run/basalith/valkey/valkey.sock: connect: no such file or directory")
		}
		return cache.DialAddr(ctx, v.addr, v.tls, adminPwIT)
	})
	t.Cleanup(l.Close)
	assert.Zero(t, dials, "nothing dialed before the first call")

	_, err := l.Users(ctx)
	require.Error(t, err, "Valkey not there yet")
	assert.Equal(t, 1, dials)

	up = true
	require.NoError(t, l.CreateUser(ctx, "myapp", "S3cret-S3cret-S3cret"))
	users, err := l.Users(ctx)
	require.NoError(t, err)
	assert.Equal(t, []cacheaccess.User{{Name: "myapp", On: true, Standard: true}}, users)
	assert.Equal(t, 2, dials, "the connection is kept")

	// A refused name is not a broken connection.
	require.ErrorIs(t, l.CreateUser(ctx, "default", "x"), cacheaccess.ErrNameReserved)
	assert.Equal(t, 2, dials)

	// A failure that may have broken the connection: dialed again next time.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, l.ResetPassword(canceled, "myapp", "N3w-N3w-N3w-N3w-N3w"))
	require.NoError(t, l.RemoveUser(ctx, "myapp"))
	assert.Equal(t, 3, dials)
	users, err = l.Users(ctx)
	require.NoError(t, err)
	assert.Empty(t, users)
}
