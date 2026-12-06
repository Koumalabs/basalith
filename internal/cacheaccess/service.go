package cacheaccess

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/engine"
)

// Admin administers Valkey: *cache.Lazy, behind a handle that dials on
// demand. Valkey error replies wrap ErrReplied; a failure after ACL SETUSER
// went through wraps ErrUserSet; anything else is an outage.
type Admin interface {
	Users(ctx context.Context) ([]User, error)
	ClientCounts(ctx context.Context) (map[string]int, error)
	CreateUser(ctx context.Context, name, pw string) error
	ResetPassword(ctx context.Context, name, pw string) error
	DisableUser(ctx context.Context, name string) error
	DeleteKeys(ctx context.Context, name string) error
	RemoveUser(ctx context.Context, name string) error
}

// Dates keeps the creation date of each access (*store.Store): Valkey has
// no place for it.
type Dates interface {
	RecordCacheAccess(ctx context.Context, name string) error
	CacheAccessDates(ctx context.Context) (map[string]time.Time, error)
	ForgetCacheAccess(ctx context.Context, name string) error
	PruneCacheAccesses(ctx context.Context, keep []string) error
}

// Settings: what the credentials of an access point to.
type Settings struct {
	// Host and Port: the address apps reach Valkey at (TLS).
	Host string
	Port int
	// SelfSigned: the served certificate is self-signed; the credentials
	// then carry it (CA).
	SelfSigned bool
	// CA returns the served certificate (PEM), read when needed.
	CA func(ctx context.Context) []byte
}

// State of an access in the list.
type State string

const (
	// StateOK: a standard access, on.
	StateOK State = "ok"
	// StateDeleting: the user is off, a delete that did not finish; Delete
	// is the only action.
	StateDeleting State = "deleting"
	// StateCustom: a user with custom rules (made by hand); Delete is the
	// only action.
	StateCustom State = "custom"
)

// Access is a line of the list.
type Access struct {
	Name    string
	Clients int
	// Created is zero when unknown (date table unreachable, or a user made
	// by hand).
	Created time.Time
	State   State
}

// Credentials of an access, shown once.
type Credentials struct {
	Name, Password, URL, KeyPrefix string
	// CA: the served certificate (PEM), in self-signed mode only.
	CA string
	// Warning: the access works, but a step after the change failed.
	Warning string
}

const (
	// callTimeout bounds every call to Valkey or to the date table.
	callTimeout = 10 * time.Second
	// outageEvery: while Valkey or the date table stays unreachable, one
	// more log line at most this often.
	outageEvery = time.Hour
)

// The warnings of a change that went through, a follow-up step failing
// (ErrUserSet).
const (
	warnCreateUnsaved = "The access works with this password, but Valkey could not save its user file: " +
		"it may be gone after a Valkey restart. Run sudo basalith doctor."
	warnResetUnsaved = "The access works with this password, but Valkey could not save its user file: " +
		"it may come back with the old password after a Valkey restart. Run sudo basalith doctor."
	warnResetClients = "The access works with this password, but the clients connected with the old password " +
		"could not be disconnected: they stay connected until they reconnect. Run sudo basalith doctor."
)

// Service manages the cache accesses: one Valkey user per access, with
// the keys <name>:*. Create, ResetPassword and Delete hold the lock of the
// cache changes (a file lock shared by the console and the command line).
type Service struct {
	admin    Admin
	dates    Dates
	settings Settings
	lock     string
	log      *slog.Logger
	now      func() time.Time
	lockWait time.Duration

	valkeyOutage *engine.OutageLog
	datesOutage  *engine.OutageLog
}

// New returns the service. lockPath is the lock file of the cache changes
// (units.CacheLockPath), made by the installer; log nil discards.
func New(a Admin, d Dates, s Settings, lockPath string, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	svc := &Service{admin: a, dates: d, settings: s, lock: lockPath, log: log, now: time.Now, lockWait: lockWait}
	clock := func() time.Time { return svc.now() }
	svc.valkeyOutage = engine.NewOutageLog(outageEvery, clock)
	svc.datesOutage = engine.NewOutageLog(outageEvery, clock)
	return svc
}

// List returns the accesses, sorted by name. Valkey unreachable: an error
// wrapping ErrUnavailable. The date table unreachable: zero dates, one log
// line per outage. The dates of names Valkey no longer has are pruned, best
// effort, unless a change is running (the lock is busy): a Create between
// the read of the users and the prune would lose its date.
func (s *Service) List(ctx context.Context) ([]Access, error) {
	if release, err := tryAcquire(s.lock); err == nil {
		defer release()
		return s.list(ctx, true)
	}
	return s.list(ctx, false)
}

func (s *Service) list(ctx context.Context, prune bool) ([]Access, error) {
	var users []User
	err := s.call(ctx, "list the cache users", ErrUnavailable, func(ctx context.Context) (err error) {
		users, err = s.admin.Users(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	var counts map[string]int
	err = s.call(ctx, "count the cache clients", ErrUnavailable, func(ctx context.Context) (err error) {
		counts, err = s.admin.ClientCounts(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	dates, derr := s.dates.CacheAccessDates(dctx)
	names := make([]string, 0, len(users))
	out := make([]Access, 0, len(users))
	for _, u := range users {
		names = append(names, u.Name)
		out = append(out, Access{Name: u.Name, Clients: counts[u.Name], Created: dates[u.Name], State: stateOf(u)})
	}
	if derr == nil && prune {
		derr = s.dates.PruneCacheAccesses(dctx, names)
	}
	if ctx.Err() == nil {
		switch s.datesOutage.Observe(derr == nil) {
		case engine.OutageDown:
			s.log.Warn("cache access dates unreachable", "err", derr)
		case engine.OutageStill:
			s.log.Warn("cache access dates still unreachable", "err", derr)
		case engine.OutageUp:
			s.log.Info("cache access dates reachable again")
		}
	}
	// Users sorts already; sorted again so that the order is this
	// function's promise, not the Admin's.
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func stateOf(u User) State {
	switch {
	case !u.On:
		return StateDeleting
	case !u.Standard:
		return StateCustom
	}
	return StateOK
}

// Create makes an access: a new Valkey user with a new password. It
// refuses a name Valkey has already (ErrExists), or ErrDeleting when that
// user is off (a delete to finish first). It never scans keys: a delete
// removes the keys before the user, so no <name>:* key outlives its user.
// The date table failing is one log line: the access works.
func (s *Service) Create(ctx context.Context, name string) (Credentials, error) {
	if err := ValidateName(name); err != nil {
		return Credentials{}, err
	}
	release, err := acquire(ctx, s.lock, s.lockWait)
	if err != nil {
		return Credentials{}, err
	}
	defer release()

	u, found, err := s.find(ctx, name)
	if err != nil {
		return Credentials{}, err
	}
	if found && !u.On {
		return Credentials{}, fmt.Errorf("%w: %q: delete it first", ErrDeleting, name)
	}
	if found {
		return Credentials{}, fmt.Errorf("%w: %q", ErrExists, name)
	}
	pw, err := engine.GeneratePassword()
	if err != nil {
		return Credentials{}, fmt.Errorf("generate a password: %w", err)
	}
	warning := ""
	err = s.call(ctx, "create the cache access "+name, ErrUnavailable, func(ctx context.Context) error {
		return s.admin.CreateUser(ctx, name, pw)
	}, pw)
	switch {
	case errors.Is(err, ErrUserSet):
		s.log.Warn("cache access created, a follow-up step failed", "access", name, "err", err)
		warning = warnCreateUnsaved
	case err != nil:
		return Credentials{}, err
	}
	dctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if err := s.dates.RecordCacheAccess(dctx, name); err != nil {
		s.log.Warn("cache access created, its date not recorded", "access", name, "err", err)
	}
	return s.credentials(ctx, name, pw, warning), nil
}

// ResetPassword gives an access a new password; its clients are
// disconnected. A user with custom rules is refused (ErrCustom: the
// standard rule would replace them), so is an access being deleted
// (ErrDeleting).
func (s *Service) ResetPassword(ctx context.Context, name string) (Credentials, error) {
	release, err := acquire(ctx, s.lock, s.lockWait)
	if err != nil {
		return Credentials{}, err
	}
	defer release()

	u, found, err := s.find(ctx, name)
	switch {
	case err != nil:
		return Credentials{}, err
	case !found:
		return Credentials{}, fmt.Errorf("%w: %q", ErrNotFound, name)
	case !u.On:
		return Credentials{}, fmt.Errorf("%w: %q", ErrDeleting, name)
	case !u.Standard:
		return Credentials{}, fmt.Errorf("%w: %q", ErrCustom, name)
	}
	pw, err := engine.GeneratePassword()
	if err != nil {
		return Credentials{}, fmt.Errorf("generate a password: %w", err)
	}
	var raw error
	err = s.call(ctx, "set a new password for the cache access "+name, ErrUnavailable, func(ctx context.Context) error {
		raw = s.admin.ResetPassword(ctx, name, pw)
		return raw
	}, pw)
	warning := ""
	switch {
	case errors.Is(err, ErrUserSet):
		s.log.Warn("cache access password set, a follow-up step failed", "access", name, "err", err)
		warning = warnResetUnsaved
		// The text of cache.Admin.killClients: the step that failed was
		// CLIENT KILL, after the save.
		if strings.Contains(raw.Error(), "close the clients") {
			warning = warnResetClients
		}
	case err != nil:
		return Credentials{}, err
	}
	return s.credentials(ctx, name, pw, warning), nil
}

// Delete removes an access, custom ones included, in three steps: (1) the
// user is turned off, saved, its clients disconnected; (2) its keys
// <name>:* are deleted; (3) the user is removed, saved, and its date
// forgotten. Interrupted, the user stays off (StateDeleting): Delete again
// resumes from step 1. Step 2 past the time limit is ErrTimeout; the date
// table failing is a log line only.
func (s *Service) Delete(ctx context.Context, name string) error {
	release, err := acquire(ctx, s.lock, s.lockWait)
	if err != nil {
		return err
	}
	defer release()

	_, found, err := s.find(ctx, name)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	if err := s.call(ctx, "turn off the cache access "+name, ErrUnavailable, func(ctx context.Context) error {
		return s.admin.DisableUser(ctx, name)
	}); err != nil {
		return err
	}
	if err := s.call(ctx, "delete the keys of the cache access "+name, ErrTimeout, func(ctx context.Context) error {
		return s.admin.DeleteKeys(ctx, name)
	}); err != nil {
		return err
	}
	if err := s.call(ctx, "remove the cache access "+name, ErrUnavailable, func(ctx context.Context) error {
		return s.admin.RemoveUser(ctx, name)
	}); err != nil {
		return err
	}
	dctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if err := s.dates.ForgetCacheAccess(dctx, name); err != nil {
		s.log.Warn("cache access deleted, its date not forgotten", "access", name, "err", err)
	}
	return nil
}

// find reads the Valkey users and returns the one named name.
func (s *Service) find(ctx context.Context, name string) (User, bool, error) {
	var users []User
	err := s.call(ctx, "list the cache users", ErrUnavailable, func(ctx context.Context) (err error) {
		users, err = s.admin.Users(ctx)
		return err
	})
	if err != nil {
		return User{}, false, err
	}
	for _, u := range users {
		if u.Name == name {
			return u, true, nil
		}
	}
	return User{}, false, nil
}

func (s *Service) credentials(ctx context.Context, name, pw, warning string) Credentials {
	u := url.URL{
		Scheme: "rediss",
		User:   url.UserPassword(name, pw),
		Host:   net.JoinHostPort(s.settings.Host, strconv.Itoa(s.settings.Port)),
	}
	c := Credentials{Name: name, Password: pw, URL: u.String(), KeyPrefix: name + ":", Warning: warning}
	if s.settings.SelfSigned && s.settings.CA != nil {
		c.CA = string(s.settings.CA(ctx))
	}
	return c
}

// call runs one call to Valkey, bounded by callTimeout, and logs an outage
// once (then at most once per outageEvery). Only a failure to reach Valkey
// counts as an outage: an error reply, or a refused name, means Valkey
// answered; a caller gone (ctx done) says nothing of Valkey. A failure to
// reach Valkey wraps unreachable (ErrUnavailable, or ErrTimeout for the
// keys of a delete past the time limit). Every error text is scrubbed of
// secrets; the marker errors stay reachable with errors.Is.
func (s *Service) call(ctx context.Context, step string, unreachable error, fn func(ctx context.Context) error, secrets ...string) error {
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	err := fn(cctx)
	answered := err == nil || errors.Is(err, ErrReplied) || errors.Is(err, ErrNotFound) ||
		errors.Is(err, ErrInvalidName) || errors.Is(err, ErrNameReserved)
	if ctx.Err() != nil && !answered {
		return fmt.Errorf("%s: %w", step, ctx.Err())
	}
	switch s.valkeyOutage.Observe(answered) {
	case engine.OutageDown:
		s.log.Warn("cache unreachable", "step", step, "cause", cause(err))
	case engine.OutageStill:
		s.log.Warn("cache still unreachable", "step", step, "cause", cause(err))
	case engine.OutageUp:
		s.log.Info("cache reachable again", "step", step)
	}
	if err == nil {
		return nil
	}
	scrubbed := scrub(err, step, secrets...)
	if answered {
		return scrubbed
	}
	if errors.Is(unreachable, ErrTimeout) && !errors.Is(err, context.DeadlineExceeded) {
		unreachable = ErrUnavailable
	}
	return fmt.Errorf("%w: %w", unreachable, scrubbed)
}

// cause: the cause of a Valkey failure for the log; never the error text.
func cause(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "other"
}

// markers: the errors a scrubbed error keeps reachable.
var markers = []error{ErrInvalidName, ErrNameReserved, ErrNotFound, ErrUserSet, ErrReplied,
	context.DeadlineExceeded, context.Canceled}

// scrubbedError: a message cleaned of secrets, and only the marker errors
// of the original error: nothing else of it is reachable.
type scrubbedError struct {
	msg  string
	keep []error
}

func (e *scrubbedError) Error() string   { return e.msg }
func (e *scrubbedError) Unwrap() []error { return e.keep }

func scrub(err error, step string, secrets ...string) error {
	msg := err.Error()
	for _, sec := range secrets {
		if sec != "" {
			msg = strings.ReplaceAll(msg, sec, "***")
		}
	}
	var keep []error
	for _, m := range markers {
		if errors.Is(err, m) {
			keep = append(keep, m)
		}
	}
	return &scrubbedError{msg: step + ": " + msg, keep: keep}
}
