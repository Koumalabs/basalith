package cache

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"

	"github.com/valkey-io/valkey-go"
)

// AdminRule returns the ACL SETUSER arguments (after the user name) of
// basalith-admin: every key, channel and command. passwordSHA256Hex is the
// HashPassword of its password.
func AdminRule(passwordSHA256Hex string) []string {
	return []string{"reset", "on", "#" + passwordSHA256Hex, "~*", "&*", "+@all"}
}

// Repair brings back what CheckSafe needs and the ACL file should already
// hold: the default user off and basalith-admin with this password. It then
// saves the ACL file. It is idempotent and keeps every access.
func (a *Admin) Repair(ctx context.Context, adminPassword string) error {
	return repair(ctx, a.do, adminPassword)
}

// AllowPassword lets basalith-admin log in with this password too; those it
// already has keep working.
func (a *Admin) AllowPassword(ctx context.Context, password string) error {
	if err := a.do(ctx, "ACL", "SETUSER", AdminUser, "#"+HashPassword(password)).Error(); err != nil {
		return fmt.Errorf("set the Valkey user %s: %w", AdminUser, err)
	}
	return a.save(ctx)
}

// KeepPassword makes this password the only one of basalith-admin and closes
// its other connections.
func (a *Admin) KeepPassword(ctx context.Context, password string) error {
	if err := a.Repair(ctx, password); err != nil {
		return err
	}
	return a.killClients(ctx, AdminUser)
}

// OnlyPassword is KeepPassword when basalith-admin accepts anything else than
// this password; otherwise it does nothing and closes nobody.
func (a *Admin) OnlyPassword(ctx context.Context, password string) error {
	m, err := a.do(ctx, "ACL", "GETUSER", AdminUser).AsMap()
	if err != nil {
		return fmt.Errorf("read the Valkey user %s: %w", AdminUser, err)
	}
	// With "nopass", the list is empty.
	list := m["passwords"]
	hashes, err := list.AsStrSlice()
	if err != nil {
		return fmt.Errorf("read the passwords of the Valkey user %s: %w", AdminUser, err)
	}
	if len(hashes) == 1 && hashes[0] == HashPassword(password) {
		return nil
	}
	return a.KeepPassword(ctx, password)
}

// RepairBootstrap does the same as Repair on a Valkey where nobody has set
// basalith-admin up: an ACL file that was lost or emptied leaves the default
// user on, without a password, and that is the only way in. It connects as
// that user, without credentials; a Valkey whose default user is off refuses
// it, and that case is not repairable here.
func RepairBootstrap(ctx context.Context, socket, adminPassword string) error {
	return repairBootstrap(ctx, socket, func(ctx context.Context, d *net.Dialer) (net.Conn, error) {
		return d.DialContext(ctx, "unix", socket)
	}, adminPassword)
}

func repairBootstrap(ctx context.Context, addr string, fn dialFunc, adminPassword string) error {
	c, err := valkey.NewClient(valkey.ClientOption{
		InitAddress: []string{addr},
		DialCtxFn: func(ctx context.Context, _ string, d *net.Dialer, _ *tls.Config) (net.Conn, error) {
			return fn(ctx, d)
		},
		DisableCache:      true,
		ForceSingleClient: true,
		DisableRetry:      true,
	})
	if err != nil {
		return fmt.Errorf("connect to Valkey at %s without credentials: %w", addr, err)
	}
	defer c.Close()
	do := func(ctx context.Context, args ...string) valkey.ValkeyResult {
		return c.Do(ctx, c.B().Arbitrary(args[0]).Args(args[1:]...).Build())
	}
	if err := do(ctx, "PING").Error(); err != nil {
		return fmt.Errorf("ping Valkey at %s without credentials: %w", addr, err)
	}
	return repair(ctx, do, adminPassword)
}

// repair creates the admin first: with the default user off and no admin,
// nobody could log in again.
func repair(ctx context.Context, do func(context.Context, ...string) valkey.ValkeyResult, adminPassword string) error {
	args := append([]string{"ACL", "SETUSER", AdminUser}, AdminRule(HashPassword(adminPassword))...)
	if err := do(ctx, args...).Error(); err != nil {
		return fmt.Errorf("set the Valkey user %s: %w", AdminUser, err)
	}
	if err := do(ctx, "ACL", "SETUSER", "default", "off").Error(); err != nil {
		return fmt.Errorf("turn off the Valkey default user: %w", err)
	}
	if err := do(ctx, "ACL", "SAVE").Error(); err != nil {
		return fmt.Errorf("save the Valkey ACL file: %w", err)
	}
	return nil
}
