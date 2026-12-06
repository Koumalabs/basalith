package cache

import (
	"context"
	"errors"
	"sync"

	"github.com/valkey-io/valkey-go"

	"github.com/basalith/basalith/internal/engine"
)

// Lazy is the engine's handle on Valkey (engine.CacheAdmin). The console may
// start before Valkey exists (the cache step of an install runs after it),
// and Valkey restarts (watchdog, upgrade): Lazy dials on the first call, and
// again on the call after a failure that is not a Valkey reply. A Valkey
// outage is then only an error of the calls made during it.
type Lazy struct {
	dial func(ctx context.Context) (*Admin, error)

	mu sync.Mutex
	a  *Admin
}

var _ engine.CacheAdmin = (*Lazy)(nil)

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
// the engine makes few, and a dial is never raced.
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
	if err != nil && !keepsConnection(err) {
		l.a.Close()
		l.a = nil
	}
	return err
}

// keepsConnection: Valkey answered (a reply error), or the name was refused
// before any call; anything else (network, timeout) may have left the
// connection broken.
func keepsConnection(err error) bool {
	var verr *valkey.ValkeyError
	return errors.As(err, &verr) || errors.Is(err, engine.ErrInvalidName)
}

func (l *Lazy) SetUser(ctx context.Context, name, password string) error {
	return l.call(ctx, func(a *Admin) error { return a.SetUser(ctx, name, password) })
}

func (l *Lazy) DeleteUser(ctx context.Context, name string) error {
	return l.call(ctx, func(a *Admin) error { return a.DeleteUser(ctx, name) })
}

func (l *Lazy) ResetPassword(ctx context.Context, name, password string) error {
	return l.call(ctx, func(a *Admin) error { return a.ResetPassword(ctx, name, password) })
}

func (l *Lazy) Users(ctx context.Context) (map[string]bool, error) {
	var users map[string]bool
	err := l.call(ctx, func(a *Admin) (err error) {
		users, err = a.Users(ctx)
		return err
	})
	return users, err
}
