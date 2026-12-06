package cacheaccess

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"
)

const (
	// lockWait bounds the wait for the lock of the cache changes.
	lockWait = 10 * time.Second
	// lockPoll: how often a held lock is tried again.
	lockPoll = 50 * time.Millisecond
)

// errLockBusy: the lock is held by another change (try-lock of List).
var errLockBusy = errors.New("another cache change is running")

// acquire takes the lock of the cache changes, shared by the console (user
// basalith) and the command line (root): an flock on the lock file, waited
// for at most wait, or until ctx is done. The file is made by the installer
// layout and bind-mounted in the console's sandbox: it is opened as is,
// never created nor replaced (the mount pins its inode). The returned
// function releases the lock.
func acquire(ctx context.Context, path string, wait time.Duration) (func(), error) {
	f, err := openLock(path)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("%w: lock %s: %w", ErrUnavailable, path, err)
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("%w: %w, try again in a moment", ErrUnavailable, errLockBusy)
		}
		t := time.NewTimer(min(lockPoll, time.Until(deadline)))
		select {
		case <-ctx.Done():
			t.Stop()
			_ = f.Close()
			return nil, fmt.Errorf("wait for the cache lock: %w", ctx.Err())
		case <-t.C:
		}
	}
}

// tryAcquire takes the lock only if it is free (errLockBusy otherwise).
func tryAcquire(path string) (func(), error) {
	f, err := openLock(path)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errLockBusy
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() { _ = f.Close() }, nil
}

// openLock opens the lock file read-only (enough for flock), without
// O_CREATE.
func openLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: the cache lock file %s is missing: run sudo basalith upgrade", ErrUnavailable, path)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: open the cache lock file: %w", ErrUnavailable, err)
	}
	return f, nil
}
