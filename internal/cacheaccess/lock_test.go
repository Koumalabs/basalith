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
	free := func() {
		t.Helper()
		release := holdLock(t, fx.lock) // fails if the lock is still held
		release()
	}
	_, err := fx.svc.Create(t.Context(), "Bad")
	require.ErrorIs(t, err, ErrInvalidName)
	free()
	_, err = fx.svc.ResetPassword(t.Context(), "nope")
	require.ErrorIs(t, err, ErrNotFound)
	free()
	require.ErrorIs(t, fx.svc.Delete(t.Context(), "nope"), ErrNotFound)
	free()

	// success
	_, err = fx.svc.Create(t.Context(), "shop")
	require.NoError(t, err)
	free()
	_, err = fx.svc.ResetPassword(t.Context(), "shop")
	require.NoError(t, err)
	free()
	require.NoError(t, fx.svc.Delete(t.Context(), "shop"))
	free()
	_, err = fx.svc.List(t.Context())
	require.NoError(t, err)
	free()

	// lock file missing: nothing to hold, and the real one stays free
	path := fx.svc.lock
	fx.svc.lock = filepath.Join(t.TempDir(), "missing.lock")
	_, err = fx.svc.Create(t.Context(), "web")
	require.ErrorIs(t, err, ErrUnavailable)
	fx.svc.lock = path
	free()
}

func TestLock_ContextDone(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func(t *testing.T) (context.Context, context.CancelFunc)
		want error
	}{
		{"deadline", func(t *testing.T) (context.Context, context.CancelFunc) {
			return context.WithTimeout(t.Context(), 100*time.Millisecond)
		}, context.DeadlineExceeded},
		{"canceled", func(t *testing.T) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(100*time.Millisecond, cancel)
			return ctx, cancel
		}, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newFixture(t, settings)
			release := holdLock(t, fx.lock)
			defer release()
			ctx, cancel := tc.ctx(t)
			defer cancel()
			start := time.Now()
			err := fx.svc.Delete(ctx, "shop")
			assert.ErrorIs(t, err, tc.want)
			assert.NotErrorIs(t, err, ErrUnavailable)
			assert.Less(t, time.Since(start), 2*time.Second)
			assert.Empty(t, fx.admin.calls)
		})
	}
}

func TestLock_MissingFile(t *testing.T) {
	fx := newFixture(t, settings)
	missing := filepath.Join(t.TempDir(), "cache.lock")
	fx.svc.lock = missing
	_, err := fx.svc.Create(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrUnavailable)
	assert.ErrorIs(t, err, ErrLockMissing, "the callers name the fix, not a retry")
	assert.Contains(t, err.Error(), "sudo basalith upgrade")
	_, err = fx.svc.ResetPassword(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrLockMissing)
	assert.ErrorIs(t, fx.svc.Delete(t.Context(), "shop"), ErrLockMissing)
	// never created
	_, statErr := os.Stat(missing)
	assert.True(t, os.IsNotExist(statErr))
}
