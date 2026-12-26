package cache

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sort"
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
		// KeepAlive < 0: no PING of valkey-go once per idle second on
		// every connection (and no TCP keep-alive). The watchdog sends its
		// own PING every 2 s.
		Dialer:            net.Dialer{KeepAlive: -1},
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

// CreateUser creates an access: the Valkey user name with the rule of
// AccessRule and this password, then saves the ACL file. It replaces a user
// of the same name: the caller checks that none exists. A failure after
// ACL SETUSER went through wraps cacheaccess.ErrUserSet.
func (a *Admin) CreateUser(ctx context.Context, name, password string) error {
	return a.setUser(ctx, name, password)
}

// ResetPassword gives an access a new password (the rule of AccessRule
// again) and closes its clients: the old password stops working at once.
// Once the password is set, a failure says so (cacheaccess.ErrUserSet, and
// cacheaccess.ErrClientsKept when CLIENT KILL is the step that failed).
func (a *Admin) ResetPassword(ctx context.Context, name, password string) error {
	if err := a.setUser(ctx, name, password); err != nil {
		return err
	}
	err := beforeKillClients()
	if err == nil {
		err = a.killClients(ctx, name)
	}
	if err != nil {
		return fmt.Errorf("%w: %w: %w", cacheaccess.ErrUserSet, cacheaccess.ErrClientsKept, err)
	}
	return nil
}

func (a *Admin) setUser(ctx context.Context, name, password string) error {
	if err := cacheaccess.ValidateName(name); err != nil {
		return err
	}
	args := append([]string{"ACL", "SETUSER", name}, AccessRule(name, HashPassword(password))...)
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

// afterSetUser lets the tests fail CreateUser and ResetPassword right after
// ACL SETUSER.
var afterSetUser = func() error { return nil }

// beforeKillClients lets the tests fail the CLIENT KILL step of
// ResetPassword.
var beforeKillClients = func() error { return nil }

// DisableUser is the first step of a delete: the user is turned off and
// loses its password (ACL SETUSER off resetpass), the ACL file is saved, and
// its clients are closed. Nobody can log in with it any more; it stays, off,
// until RemoveUser. A user that is not there is cacheaccess.ErrNotFound: ACL SETUSER
// would create it.
//
// The steps of a delete take any user but default and basalith*, custom ones
// (made by hand, names outside the format) included.
func (a *Admin) DisableUser(ctx context.Context, name string) error {
	if err := checkDeletable(name); err != nil {
		return err
	}
	flags, err := a.userFlags(ctx, name)
	if err != nil {
		return err
	}
	if flags == nil {
		return fmt.Errorf("%w: %s", cacheaccess.ErrNotFound, name)
	}
	if err := a.do(ctx, "ACL", "SETUSER", name, "off", "resetpass").Error(); err != nil {
		return fmt.Errorf("turn off the cache user %s: %w", name, err)
	}
	if err := a.save(ctx); err != nil {
		return err
	}
	return a.killClients(ctx, name)
}

// DeleteKeys is the second step of a delete: it unlinks every <name>:* key,
// one SCAN page at a time. The name is escaped in the pattern: a hand-made
// name holding * or ? only reaches its own keys.
func (a *Admin) DeleteKeys(ctx context.Context, name string) error {
	if err := checkDeletable(name); err != nil {
		return err
	}
	match := globEscaper.Replace(name) + ":*"
	var cursor uint64
	for {
		e, err := a.c.Do(ctx, a.c.B().Scan().Cursor(cursor).Match(match).Count(1000).Build()).AsScanEntry()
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

// globEscaper escapes the pattern characters of Valkey's glob matching.
var globEscaper = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`, `]`, `\]`)

// RemoveUser is the last step of a delete: ACL DELUSER, then the ACL file is
// saved. A user that is not there is not an error, so an interrupted delete
// can be run again.
func (a *Admin) RemoveUser(ctx context.Context, name string) error {
	if err := checkDeletable(name); err != nil {
		return err
	}
	if err := a.do(ctx, "ACL", "DELUSER", name).Error(); err != nil {
		return fmt.Errorf("delete the cache user %s: %w", name, err)
	}
	return a.save(ctx)
}

// checkDeletable refuses the users of Valkey and Basalith themselves
// (cacheaccess.ErrNameReserved) and an empty name.
func checkDeletable(name string) error {
	if name == "" {
		return fmt.Errorf("%w: empty name", cacheaccess.ErrInvalidName)
	}
	if reserved(name) {
		return fmt.Errorf("%w: %q", cacheaccess.ErrNameReserved, name)
	}
	return nil
}

// reserved says whether a Valkey user belongs to Valkey or Basalith (default,
// basalith*): never listed, never deleted.
func reserved(name string) bool {
	return name == "default" || strings.HasPrefix(name, "basalith")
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

func (a *Admin) save(ctx context.Context) error {
	if err := a.do(ctx, "ACL", "SAVE").Error(); err != nil {
		return fmt.Errorf("save the Valkey ACL file: %w", err)
	}
	return nil
}

// Users returns the Valkey users but the reserved ones (default, basalith*),
// sorted by name, each with its state (on or off) and whether it is a
// standard access.
// One ACL USERS, then the ACL GETUSER of every user in a single round trip.
func (a *Admin) Users(ctx context.Context) ([]cacheaccess.User, error) {
	list, err := a.readUsers(ctx)
	if err != nil {
		return nil, err
	}
	users := make([]cacheaccess.User, len(list))
	for i, u := range list {
		users[i] = u.User
	}
	return users, nil
}

// ruledUser is a user, and whether its rule is the one of a former version.
type ruledUser struct {
	cacheaccess.User
	former bool
}

func (a *Admin) readUsers(ctx context.Context) ([]ruledUser, error) {
	all, err := a.do(ctx, "ACL", "USERS").AsStrSlice()
	if err != nil {
		return nil, fmt.Errorf("list the Valkey users: %w", err)
	}
	var names []string
	for _, n := range all {
		if !reserved(n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	sort.Strings(names)
	cmds := make(valkey.Commands, len(names))
	for i, n := range names {
		cmds[i] = a.c.B().AclGetuser().Username(n).Build()
	}
	users := make([]ruledUser, 0, len(names))
	for i, res := range a.c.DoMulti(ctx, cmds...) {
		m, err := res.AsMap()
		if valkey.IsValkeyNil(err) {
			continue // deleted in between
		}
		if err != nil {
			return nil, fmt.Errorf("read the Valkey user %s: %w", names[i], err)
		}
		u, err := readUser(names[i], m)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, nil
}

// formerCommands is standardCommands up to 0.3.0.
var formerCommands = strings.TrimSuffix(standardCommands, " "+noScriptDebug)

// UpdateRules brings the accesses a former version created to the rule of
// AccessRule, and saves the ACL file. Their password, their state (on or off)
// and their connections are kept. A user with custom rules is left alone.
//
// It saves in every case: after a run whose ACL SAVE failed, the rules are
// those of today in memory and nowhere else.
func (a *Admin) UpdateRules(ctx context.Context) error {
	users, err := a.readUsers(ctx)
	if err != nil {
		return err
	}
	for _, u := range users {
		if !u.former {
			continue
		}
		if err := a.do(ctx, "ACL", "SETUSER", u.Name, noScriptDebug).Error(); err != nil {
			return fmt.Errorf("update the rule of the cache user %s: %w", u.Name, err)
		}
	}
	return a.save(ctx)
}

// standardCommands is the commands field ACL GETUSER reports for the rule of
// AccessRule: its + and - tokens, in order, space-separated.
var standardCommands = func() string {
	var cmds []string
	for _, tok := range AccessRule("x", "") {
		if strings.HasPrefix(tok, "+") || strings.HasPrefix(tok, "-") {
			cmds = append(cmds, tok)
		}
	}
	return strings.Join(cmds, " ")
}()

// readUser reads the reply of ACL GETUSER. The rule is standard when the
// flags hold nothing but on/off and sanitize-payload, the key patterns are
// exactly ~<name>:*, there is no channel, no selector, and the commands are
// those of AccessRule, of today or of a former version. Fields this Valkey may
// not report (databases, roles) count only when present: every database
// (alldbs) and no role.
func readUser(name string, m map[string]valkey.ValkeyMessage) (ruledUser, error) {
	u := ruledUser{User: cacheaccess.User{Name: name}}
	f := m["flags"]
	flags, err := f.AsStrSlice()
	if err != nil {
		return u, fmt.Errorf("read the flags of the Valkey user %s: %w", name, err)
	}
	// Flags Basalith never sets (nopass, skip-sanitize-payload...) make the
	// rule custom.
	plainFlags := true
	for _, f := range flags {
		switch f {
		case "on":
			u.On = true
		case "off", "sanitize-payload":
		default:
			plainFlags = false
		}
	}
	str := func(field string) (string, bool) {
		v, ok := m[field]
		if !ok {
			return "", false
		}
		s, err := v.ToString()
		return s, err == nil
	}
	empty := func(field string) bool {
		v, ok := m[field]
		if !ok {
			return true
		}
		if s, err := v.ToString(); err == nil {
			return s == ""
		}
		arr, err := v.ToArray()
		return err == nil && len(arr) == 0
	}
	keys, kok := str("keys")
	channels, cok := str("channels")
	commands, mok := str("commands")
	dbs, dok := str("databases")
	_, hasDBs := m["databases"]
	u.Standard = cacheaccess.ValidateName(name) == nil && plainFlags &&
		kok && keys == "~"+name+":*" &&
		cok && channels == "" &&
		mok && (commands == standardCommands || commands == formerCommands) &&
		empty("selectors") && empty("roles") &&
		(!hasDBs || (dok && dbs == "alldbs"))
	u.former = u.Standard && commands == formerCommands
	return u, nil
}

// ClientCounts returns the number of open connections of each user, from one
// CLIENT LIST, without default and basalith-admin. A user without a
// connection is not in the map.
func (a *Admin) ClientCounts(ctx context.Context) (map[string]int, error) {
	list, err := a.do(ctx, "CLIENT", "LIST").ToString()
	if err != nil {
		return nil, fmt.Errorf("list the Valkey clients: %w", err)
	}
	counts := map[string]int{}
	for _, line := range strings.Split(list, "\n") {
		for _, field := range strings.Fields(line) {
			user, ok := strings.CutPrefix(field, "user=")
			if !ok {
				continue
			}
			if user != "default" && user != AdminUser {
				counts[user]++
			}
			break
		}
	}
	return counts, nil
}

// CheckSafe checks what keeps accesses apart and the server bounded: the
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
