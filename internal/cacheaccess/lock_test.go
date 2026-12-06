package cacheaccess

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// holdLock takes the lock as another process would (its own open file).
func holdLock(t *testing.T, path string) (release func()) {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	return func() { _ = f.Close() }
}

func TestLock_HeldElsewhere(t *testing.T) {
	fx := newFixture(t, settings)
	fx.svc.lockWait = 200 * time.Millisecond
	release := holdLock(t, fx.lock)
	start := time.Now()
	_, err := fx.svc.Create(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrUnavailable)
	assert.Contains(t, err.Error(), "another cache change is running")
	assert.Less(t, time.Since(start), 2*time.Second)
	assert.Empty(t, fx.admin.calls)

	// once released, it goes through
	release()
	_, err = fx.svc.Create(t.Context(), "shop")
	require.NoError(t, err)
}

func TestLock_ReleasedOnEveryPath(t *testing.T) {
	fx := newFixture(t, settings)
	fx.svc.lockWait = 200 * time.Millisecond
	_, err := fx.svc.Create(t.Context(), "Bad")
	require.ErrorIs(t, err, ErrInvalidName)
	_, err = fx.svc.ResetPassword(t.Context(), "nope")
	require.ErrorIs(t, err, ErrNotFound)
	require.ErrorIs(t, fx.svc.Delete(t.Context(), "nope"), ErrNotFound)
	// nothing kept the lock
	release := holdLock(t, fx.lock)
	release()
}

func TestLock_ContextDone(t *testing.T) {
	fx := newFixture(t, settings)
	release := holdLock(t, fx.lock)
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := fx.svc.Delete(ctx, "shop")
	require.Error(t, err)
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestLock_MissingFile(t *testing.T) {
	fx := newFixture(t, settings)
	missing := filepath.Join(t.TempDir(), "cache.lock")
	fx.svc.lock = missing
	_, err := fx.svc.Create(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrUnavailable)
	assert.Contains(t, err.Error(), "sudo basalith upgrade")
	// never created
	_, statErr := os.Stat(missing)
	assert.True(t, os.IsNotExist(statErr))
}
