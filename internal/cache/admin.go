package cache

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/valkey-io/valkey-go"

	"github.com/basalith/basalith/internal/cacheaccess"
)

// Admin is a connection to Valkey as basalith-admin.
type Admin struct {
	c valkey.Client
}

// Dial connects to Valkey as basalith-admin on its Unix socket.
func Dial(ctx context.Context, socket, password string) (*Admin, error) {
	return dial(ctx, socket, func(ctx context.Context, d *net.Dialer) (net.Conn, error) {
		return d.DialContext(ctx, "unix", socket)
	}, password)
}

type dialFunc func(ctx context.Context, d *net.Dialer) (net.Conn, error)

func dial(ctx context.Context, addr string, fn dialFunc, password string) (*Admin, error) {
	return dialWith(ctx, addr, fn, password, false)
}

// dialWith connects and checks the connection with a PING; allowBusy: a BUSY
// answer to it counts as a live, logged-in connection (DialGuard).
func dialWith(ctx context.Context, addr string, fn dialFunc, password string, allowBusy bool) (*Admin, error) {
	c, err := valkey.NewClient(valkey.ClientOption{
		InitAddress: []string{addr},
		DialCtxFn: func(ctx context.Context, _ string, d *net.Dialer, _ *tls.Config) (net.Conn, error) {
			return fn(ctx, d)
		},
		Username:          AdminUser,
		Password:          password,
		DisableCache:      true,
		ForceSingleClient: true,
	})
	if err != nil {
		return nil, fmt.Errorf("connect to Valkey at %s as %s: %w", addr, AdminUser, err)
	}
	a := &Admin{c: c}
	if err := a.c.Do(ctx, a.c.B().Ping().Build()).Error(); err != nil && !(allowBusy && IsBusy(err)) {
		a.Close()
		return nil, fmt.Errorf("ping Valkey at %s: %w", addr, err)
	}
	return a, nil
}

// Close closes the connection.
func (a *Admin) Close() { a.c.Close() }

func (a *Admin) do(ctx context.Context, args ...string) valkey.ValkeyResult {
	return a.c.Do(ctx, a.c.B().Arbitrary(args[0]).Args(args[1:]...).Build())
}

// SetUser creates or replaces the cache user of a database with the rule of
// ProjectRule and this password, then saves the ACL file. A failure after
// ACL SETUSER went through wraps cacheaccess.ErrUserSet.
func (a *Admin) SetUser(ctx context.Context, name, password string) error {
	if err := cacheaccess.ValidateName(name); err != nil {
		return err
	}
	args := append([]string{"ACL", "SETUSER", name}, ProjectRule(name, HashPassword(password))...)
	if err := a.do(ctx, args...).Error(); err != nil {
		return fmt.Errorf("set the cache user %s: %w", name, err)
	}
	if err := afterSetUser(); err != nil {
		return fmt.Errorf("%w: %w", cacheaccess.ErrUserSet, err)
	}
	if err := a.save(ctx); err != nil {
		return fmt.Errorf("%w: %w", cacheaccess.ErrUserSet, err)
	}
	return nil
}

// afterSetUser lets the tests fail SetUser right after ACL SETUSER.
var afterSetUser = func() error { return nil }

// DeleteUser removes the cache user of a database, closes its clients and
// deletes its keys, then saves the ACL file. A missing user is not an error,
// so a delete interrupted halfway can be run again.
func (a *Admin) DeleteUser(ctx context.Context, name string) error {
	if err := cacheaccess.ValidateName(name); err != nil {
		return err
	}
	if err := a.do(ctx, "ACL", "DELUSER", name).Error(); err != nil {
		return fmt.Errorf("delete the cache user %s: %w", name, err)
	}
	// Saved at once: if what follows fails and Valkey restarts, the user
	// does not come back from the ACL file.
	if err := a.save(ctx); err != nil {
		return err
	}
	if err := afterDelUser(); err != nil {
		return err
	}
	if err := a.killClients(ctx, name); err != nil {
		return err
	}
	if err := a.deleteKeys(ctx, name); err != nil {
		return err
	}
	return a.save(ctx)
}

// afterDelUser lets the tests fail a delete right after ACL DELUSER.
var afterDelUser = func() error { return nil }

// ResetPassword gives the cache user of a database a new password and closes
// its clients: the old password stops working at once. Once the password is
// set, a failure says so (cacheaccess.ErrUserSet).
func (a *Admin) ResetPassword(ctx context.Context, name, password string) error {
	if err := cacheaccess.ValidateName(name); err != nil {
		return err
	}
	if err := a.SetUser(ctx, name, password); err != nil {
		return err
	}
	if err := a.killClients(ctx, name); err != nil {
		return fmt.Errorf("%w: %w", cacheaccess.ErrUserSet, err)
	}
	return nil
}

// killClients closes the connections of a user. Valkey answers "No such user"
// when the user is gone (ACL DELUSER already closed its clients).
func (a *Admin) killClients(ctx context.Context, name string) error {
	err := a.do(ctx, "CLIENT", "KILL", "USER", name).Error()
	var verr *valkey.ValkeyError
	if err != nil && !(errors.As(err, &verr) && strings.Contains(strings.ToLower(verr.Error()), "no such user")) {
		return fmt.Errorf("close the clients of the cache user %s: %w", name, err)
	}
	return nil
}

// deleteKeys unlinks every <name>:* key, one SCAN page at a time.
func (a *Admin) deleteKeys(ctx context.Context, name string) error {
	var cursor uint64
	for {
		e, err := a.c.Do(ctx, a.c.B().Scan().Cursor(cursor).Match(name+":*").Count(1000).Build()).AsScanEntry()
		if err != nil {
			return fmt.Errorf("list the keys of the cache user %s: %w", name, err)
		}
		if len(e.Elements) > 0 {
			if err := a.c.Do(ctx, a.c.B().Unlink().Key(e.Elements...).Build()).Error(); err != nil {
				return fmt.Errorf("delete the keys of the cache user %s: %w", name, err)
			}
		}
		if e.Cursor == 0 {
			return nil
		}
		cursor = e.Cursor
	}
}

func (a *Admin) save(ctx context.Context) error {
	if err := a.do(ctx, "ACL", "SAVE").Error(); err != nil {
		return fmt.Errorf("save the Valkey ACL file: %w", err)
	}
	return nil
}

// Users returns the cache users of databases, without default, basalith-admin
// or any other name a database cache cannot take.
func (a *Admin) Users(ctx context.Context) (map[string]bool, error) {
	names, err := a.do(ctx, "ACL", "USERS").AsStrSlice()
	if err != nil {
		return nil, fmt.Errorf("list the Valkey users: %w", err)
	}
	users := map[string]bool{}
	for _, n := range names {
		if cacheaccess.ValidateName(n) == nil {
			users[n] = true
		}
	}
	return users, nil
}

// CheckSafe checks what keeps databases apart and the server bounded: the
// default user is off, basalith-admin exists, maxmemory is set and the plain
// (non-TLS) port is closed.
func (a *Admin) CheckSafe(ctx context.Context) error {
	def, err := a.userFlags(ctx, "default")
	if err != nil {
		return err
	}
	if def != nil && !def["off"] {
		return ACLProblem("the Valkey default user is on: every client could log in without a user name")
	}
	adm, err := a.userFlags(ctx, AdminUser)
	if err != nil {
		return err
	}
	if adm == nil {
		return ACLProblem(fmt.Sprintf("the Valkey user %s is missing from the ACL file", AdminUser))
	}
	mm, err := a.config(ctx, "maxmemory")
	if err != nil {
		return err
	}
	if mm == "0" || mm == "" {
		return errors.New("Valkey maxmemory is 0: the cache could use all the server's memory")
	}
	port, err := a.config(ctx, "port")
	if err != nil {
		return err
	}
	if port != "0" {
		return fmt.Errorf("Valkey listens without TLS on port %s: port must be 0", port)
	}
	return nil
}

// ACLProblem is a CheckSafe failure that Repair fixes: the default user is on
// or basalith-admin is missing.
type ACLProblem string

func (e ACLProblem) Error() string { return string(e) }

// IsACLProblem says whether err is an ACLProblem.
func IsACLProblem(err error) bool {
	var p ACLProblem
	return errors.As(err, &p)
}

// userFlags returns the flags of a user (on, off, nopass...), nil when the
// user does not exist.
func (a *Admin) userFlags(ctx context.Context, user string) (map[string]bool, error) {
	m, err := a.do(ctx, "ACL", "GETUSER", user).AsMap()
	if valkey.IsValkeyNil(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the Valkey user %s: %w", user, err)
	}
	f := m["flags"]
	flags, err := f.AsStrSlice()
	if err != nil {
		return nil, fmt.Errorf("read the flags of the Valkey user %s: %w", user, err)
	}
	set := map[string]bool{}
	for _, f := range flags {
		set[f] = true
	}
	return set, nil
}

// ReloadTLS makes Valkey read its certificate and key files again. Setting
// the same paths reloads them: open connections keep the certificate they
// started with, new ones get the new one.
func (a *Admin) ReloadTLS(ctx context.Context, certFile, keyFile string) error {
	if err := a.do(ctx, "CONFIG", "SET", "tls-cert-file", certFile, "tls-key-file", keyFile).Error(); err != nil {
		return fmt.Errorf("reload the Valkey TLS certificate: %w", err)
	}
	return nil
}

// Setting returns a Valkey setting as CONFIG GET reports it.
func (a *Admin) Setting(ctx context.Context, key string) (string, error) {
	return a.config(ctx, key)
}

func (a *Admin) config(ctx context.Context, key string) (string, error) {
	m, err := a.do(ctx, "CONFIG", "GET", key).AsStrMap()
	if err != nil {
		return "", fmt.Errorf("read the Valkey setting %s: %w", key, err)
	}
	return m[key], nil
}
