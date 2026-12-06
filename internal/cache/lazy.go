package cache

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/valkey-io/valkey-go"

	"github.com/basalith/basalith/internal/cacheaccess"
)

// Lazy is a handle on Valkey that dials on demand. The console may
// start before Valkey exists (the cache step of an install runs after it),
// and Valkey restarts (watchdog, upgrade): Lazy dials on the first call, and
// again on the call after a failure that is not a Valkey reply. A Valkey
// outage is then only an error of the calls made during it.
type Lazy struct {
	dial func(ctx context.Context) (*Admin, error)

	mu sync.Mutex
	a  *Admin
}

// Lazy is the Admin of the cache accesses service.
var _ cacheaccess.Admin = (*Lazy)(nil)

// NewLazy returns a handle that dials Valkey as basalith-admin on its Unix
// socket, on demand.
func NewLazy(socket, password string) *Lazy {
	return NewLazyDial(func(ctx context.Context) (*Admin, error) { return Dial(ctx, socket, password) })
}

// NewLazyDial: NewLazy with its own dial function (tests).
func NewLazyDial(dial func(ctx context.Context) (*Admin, error)) *Lazy {
	return &Lazy{dial: dial}
}

// Close closes the connection, if one is open.
func (l *Lazy) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.a != nil {
		l.a.Close()
		l.a = nil
	}
}

// call runs fn on the connection, dialed if needed. The calls are serialized:
// callers make few, and a dial is never raced.
func (l *Lazy) call(ctx context.Context, fn func(a *Admin) error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.a == nil {
		a, err := l.dial(ctx)
		if err != nil {
			return err
		}
		l.a = a
	}
	err := fn(l.a)
	var verr *valkey.ValkeyError
	switch {
	case err == nil, errors.Is(err, cacheaccess.ErrInvalidName), errors.Is(err, cacheaccess.ErrNameReserved), errors.Is(err, cacheaccess.ErrNotFound):
		// refused before any change, or answered: the connection is fine
	case errors.As(err, &verr):
		// Valkey answered: the connection is fine, and the caller must not
		// take this for an outage.
		err = fmt.Errorf("%w: %w", cacheaccess.ErrReplied, err)
	default:
		// network, timeout: the connection may be broken
		l.a.Close()
		l.a = nil
	}
	return err
}

// The operations of Admin, through the handle.

func (l *Lazy) CreateUser(ctx context.Context, name, password string) error {
	return l.call(ctx, func(a *Admin) error { return a.CreateUser(ctx, name, password) })
}

func (l *Lazy) ResetPassword(ctx context.Context, name, password string) error {
	return l.call(ctx, func(a *Admin) error { return a.ResetPassword(ctx, name, password) })
}

func (l *Lazy) DisableUser(ctx context.Context, name string) error {
	return l.call(ctx, func(a *Admin) error { return a.DisableUser(ctx, name) })
}

func (l *Lazy) DeleteKeys(ctx context.Context, name string) error {
	return l.call(ctx, func(a *Admin) error { return a.DeleteKeys(ctx, name) })
}

func (l *Lazy) RemoveUser(ctx context.Context, name string) error {
	return l.call(ctx, func(a *Admin) error { return a.RemoveUser(ctx, name) })
}

func (l *Lazy) Users(ctx context.Context) ([]cacheaccess.User, error) {
	var users []cacheaccess.User
	err := l.call(ctx, func(a *Admin) (err error) {
		users, err = a.Users(ctx)
		return err
	})
	return users, err
}

func (l *Lazy) ClientCounts(ctx context.Context) (map[string]int, error) {
	var counts map[string]int
	err := l.call(ctx, func(a *Admin) (err error) {
		counts, err = a.ClientCounts(ctx)
		return err
	})
	return counts, err
}
