package cache

import (
	"context"
	"crypto/tls"
	"net"

	"github.com/valkey-io/valkey-go"
)

// DialAddr connects as basalith-admin over TLS on TCP: the tests run Valkey in
// Docker Desktop, which does not share a Unix socket with macOS.
func DialAddr(ctx context.Context, addr string, cfg *tls.Config, password string) (*Admin, error) {
	return dial(ctx, addr, func(ctx context.Context, d *net.Dialer) (net.Conn, error) {
		return (&tls.Dialer{NetDialer: d, Config: cfg}).DialContext(ctx, "tcp", addr)
	}, password)
}

// Client exposes the admin connection to the tests.
func (a *Admin) Client() valkey.Client { return a.c }

// FailAfterDelUser makes DeleteUser fail right after ACL DELUSER, until the
// test ends.
func FailAfterDelUser(t interface{ Cleanup(func()) }, err error) {
	old := afterDelUser
	afterDelUser = func() error { return err }
	t.Cleanup(func() { afterDelUser = old })
}

// RepairBootstrapAddr is RepairBootstrap over TLS on TCP.
func RepairBootstrapAddr(ctx context.Context, addr string, cfg *tls.Config, adminPassword string) error {
	return repairBootstrap(ctx, addr, func(ctx context.Context, d *net.Dialer) (net.Conn, error) {
		return (&tls.Dialer{NetDialer: d, Config: cfg}).DialContext(ctx, "tcp", addr)
	}, adminPassword)
}

// DialGuardAddr is DialGuard over TLS on TCP.
func DialGuardAddr(ctx context.Context, addr string, cfg *tls.Config, password string) (*Admin, error) {
	return dialGuard(ctx, addr, func(ctx context.Context, d *net.Dialer) (net.Conn, error) {
		return (&tls.Dialer{NetDialer: d, Config: cfg}).DialContext(ctx, "tcp", addr)
	}, password)
}

// FailAfterSetUser makes SetUser fail right after ACL SETUSER, until the test
// ends.
func FailAfterSetUser(t interface{ Cleanup(func()) }, err error) {
	old := afterSetUser
	afterSetUser = func() error { return err }
	t.Cleanup(func() { afterSetUser = old })
}
