package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CacheAdmin administers the shared Valkey cache (internal/cache.Admin, behind
// a handle that dials on demand). The engine never imports internal/cache:
// the console and the command line wire it in Settings.Cache.
type CacheAdmin interface {
	SetUser(ctx context.Context, name, password string) error
	DeleteUser(ctx context.Context, name string) error
	ResetPassword(ctx context.Context, name, password string) error
	Users(ctx context.Context) (map[string]bool, error)
}

// CreateOptions: what Create adds to the database.
type CreateOptions struct {
	// Cache: also give the database a cache user (cache module on).
	Cache bool
}

const (
	// cacheTimeout bounds one call to Valkey: a stuck cache does not hold a
	// project operation, or the list, for long.
	cacheTimeout = 10 * time.Second
	// cacheOutageEvery: while Valkey stays unreachable, one more log line
	// at most this often.
	cacheOutageEvery = time.Hour
	// listCacheTimeout: the list (polled by the console) waits less for
	// Valkey; past it, the cache of each database is unknown.
	listCacheTimeout = 2 * time.Second
	// pendingRetryEvery: pending deletes are tried again at most this often
	// while Valkey answers (the list, polled by the console, triggers it).
	pendingRetryEvery = time.Minute
)

// cacheState: what the engine knows of Valkey between two calls.
type cacheState struct {
	once   sync.Once
	outage *OutageLog
	// retry: Valkey answered again after a failure (or at startup): the
	// pending deletes are tried at the end of the operation, outside the lock.
	// lastRetry: when they were last tried; while some remain (a delete
	// Valkey refused, BUSY for one), they are tried again at most once per
	// pendingRetryEvery.
	mu        sync.Mutex
	retry     bool
	lastRetry time.Time
}

func (e *Engine) cacheOutage() *OutageLog {
	e.cache.once.Do(func() { e.cache.outage = NewOutageLog(cacheOutageEvery, e.now) })
	return e.cache.outage
}

// ErrCacheReplied marks a failure where Valkey answered with an error reply
// (the CacheAdmin wraps it): Valkey is up, this is not an outage.
var ErrCacheReplied = errors.New("Valkey refused the request")

// cacheDo runs one call to Valkey, bounded by cacheTimeout, and records
// whether Valkey answered. Every failure becomes ErrCacheUnavailable, its text
// scrubbed of secrets (the passwords the call carries).
func (e *Engine) cacheDo(ctx context.Context, step string, fn func(ctx context.Context, c CacheAdmin) error, secrets ...string) error {
	return e.cacheCall(ctx, cacheTimeout, step, fn, secrets...)
}

// cacheCall is cacheDo with its own bound. Only a failure to reach Valkey
// (network, timeout) counts as an outage: a reply error or a refused name
// means Valkey answered, and a caller gone (its context done) says nothing
// of Valkey.
func (e *Engine) cacheCall(ctx context.Context, timeout time.Duration, step string, fn func(ctx context.Context, c CacheAdmin) error, secrets ...string) error {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := fn(cctx, e.settings.Cache)
	answered := err == nil || errors.Is(err, ErrInvalidName) || errors.Is(err, ErrCacheReplied)
	if ctx.Err() != nil && !answered {
		return fmt.Errorf("%s: %w", step, ctx.Err())
	}
	switch e.cacheOutage().Observe(answered) {
	case OutageDown:
		e.log.Warn("cache unreachable", "step", step, "cause", cacheCause(err))
	case OutageStill:
		e.log.Warn("cache still unreachable", "step", step, "cause", cacheCause(err))
	case OutageUp:
		e.log.Info("cache reachable again", "step", step)
		e.cache.mu.Lock()
		e.cache.retry = true
		e.cache.mu.Unlock()
	}
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrInvalidName) {
		return err
	}
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "***")
		}
	}
	if errors.Is(err, ErrCacheUserSet) {
		return fmt.Errorf("%w: %w: %s: %s", ErrCacheUnavailable, ErrCacheUserSet, step, msg)
	}
	return fmt.Errorf("%w: %s: %s", ErrCacheUnavailable, step, msg)
}

// cacheCause: the cause of a cache failure for the log; never the error
// text.
func cacheCause(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "other"
}

// afterCache runs the pending deletes if Valkey answered again during the
// operation, or if some remain and the last try is a minute old: a delete
// Valkey refused (BUSY, a failed ACL SAVE) is no outage, and must not wait
// for a restart. Called once the projects lock is released
// (retryCacheDeletes takes it).
func (e *Engine) afterCache(ctx context.Context) {
	now := e.clock()
	e.cache.mu.Lock()
	due := e.cache.retry || (now.Sub(e.cache.lastRetry) >= pendingRetryEvery && len(e.pendingDeletes()) > 0)
	e.cache.retry = false
	if due {
		e.cache.lastRetry = now
	}
	e.cache.mu.Unlock()
	if due {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		e.retryCacheDeletes(rctx)
	}
}

// cacheCheck: the cache module is on and name can have a cache.
func (e *Engine) cacheCheck(name string) error {
	if e.settings.Cache == nil {
		return ErrCacheOff
	}
	return ValidateCacheName(name)
}

// AddCache gives database name a cache user and returns its credentials,
// password included (shown once). A database that already has one is
// refused (ErrCacheExists): ResetCachePassword changes the password.
func (e *Engine) AddCache(ctx context.Context, name string) (CacheCredentials, error) {
	wrap := func(err error) error { return fmt.Errorf("add the cache of %s: %w", name, err) }
	if err := e.cacheCheck(name); err != nil {
		return CacheCredentials{}, err
	}
	if err := checkName(name); err != nil {
		return CacheCredentials{}, err
	}
	defer e.afterCache(ctx)
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return CacheCredentials{}, wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()
	if err := checkProject(opCtx, conn, name); err != nil {
		return CacheCredentials{}, wrap(err)
	}
	var users map[string]bool
	if err := e.cacheDo(opCtx, "list the cache users", func(ctx context.Context, c CacheAdmin) (err error) {
		users, err = c.Users(ctx)
		return err
	}); err != nil {
		return CacheCredentials{}, wrap(err)
	}
	// A user under a pending-delete marker belongs to a deleted database:
	// addCacheLocked removes it first.
	if users[name] && !e.hasPendingDelete(name) {
		return CacheCredentials{}, wrap(ErrCacheExists)
	}
	cc, err := e.addCacheLocked(opCtx, name, false)
	if err != nil {
		return CacheCredentials{}, wrap(err)
	}
	return cc, nil
}

// addCacheLocked creates the cache user of name, the projects lock held. A
// leftover user of the same name (a deleted database still pending, or
// leftover set by the caller) goes first: DeleteUser closes its clients and
// unlinks its keys, which must not reach the new cache.
func (e *Engine) addCacheLocked(ctx context.Context, name string, leftover bool) (CacheCredentials, error) {
	if leftover || e.hasPendingDelete(name) {
		if err := e.deleteCacheUser(ctx, "remove the cache of the deleted database", name); err != nil {
			return CacheCredentials{}, err
		}
	}
	password, err := e.newPassword()
	if err != nil {
		return CacheCredentials{}, fmt.Errorf("generate the cache password: %w", err)
	}
	err = e.cacheDo(ctx, "create the cache user", func(ctx context.Context, c CacheAdmin) error {
		return c.SetUser(ctx, name, password)
	}, password)
	cc := BuildCacheCredentials(e.settings.cacheSettings(), name, password)
	if errors.Is(err, ErrCacheUserSet) {
		// The user exists with this password: losing it would leave a cache
		// nobody can log in to, and a retry would answer that it exists.
		e.log.Warn("cache added, ACL file not saved", "project", name, "step", "create_cache_user")
		cc.Warning = cacheAddedUnsaved
		return cc, nil
	}
	if err != nil {
		return CacheCredentials{}, err
	}
	return cc, nil
}

// RemoveCache removes the cache user of database name, closes its connections
// and deletes its keys; the database stays. A database without a cache is
// not an error: the call can be run again.
func (e *Engine) RemoveCache(ctx context.Context, name string) error {
	wrap := func(err error) error { return fmt.Errorf("remove the cache of %s: %w", name, err) }
	if err := e.cacheCheck(name); err != nil {
		return err
	}
	if err := checkName(name); err != nil {
		return err
	}
	defer e.afterCache(ctx)
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()
	if err := checkProject(opCtx, conn, name); err != nil {
		return wrap(err)
	}
	if err := e.deleteCacheUser(opCtx, "remove the cache user", name); err != nil {
		return wrap(err)
	}
	return nil
}

// deleteCacheUser removes the cache user of name, its clients and its keys.
// The pending-delete marker is written first and cleared only once the whole
// delete went through: a delete stopped part-way (a timeout among many keys)
// is finished by the retry, and no later cache of the same name inherits
// the keys left behind.
func (e *Engine) deleteCacheUser(ctx context.Context, step, name string) error {
	if err := e.markPendingDelete(name); err != nil {
		e.log.Warn("cache pending delete not noted", "project", name, "step", "mark_pending_delete")
	}
	if err := e.cacheDo(ctx, step, func(ctx context.Context, c CacheAdmin) error {
		return c.DeleteUser(ctx, name)
	}); err != nil {
		return err
	}
	e.clearPendingDelete(name)
	return nil
}

// ResetCachePassword gives the cache user of database name a new password
// and closes its connections: the old password stops working at once.
func (e *Engine) ResetCachePassword(ctx context.Context, name string) (CacheCredentials, error) {
	wrap := func(err error) error { return fmt.Errorf("regenerate the cache password of %s: %w", name, err) }
	if err := e.cacheCheck(name); err != nil {
		return CacheCredentials{}, err
	}
	if err := checkName(name); err != nil {
		return CacheCredentials{}, err
	}
	defer e.afterCache(ctx)
	conn, unlock, err := e.lock(ctx)
	if err != nil {
		return CacheCredentials{}, wrap(err)
	}
	defer unlock()
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancelOp()
	if err := checkProject(opCtx, conn, name); err != nil {
		return CacheCredentials{}, wrap(err)
	}
	var users map[string]bool
	if err := e.cacheDo(opCtx, "list the cache users", func(ctx context.Context, c CacheAdmin) (err error) {
		users, err = c.Users(ctx)
		return err
	}); err != nil {
		return CacheCredentials{}, wrap(err)
	}
	// A user under a pending-delete marker belongs to a deleted database:
	// never handed to the database that took its name.
	if !users[name] || e.hasPendingDelete(name) {
		return CacheCredentials{}, wrap(ErrCacheNotFound)
	}
	password, err := e.newPassword()
	if err != nil {
		return CacheCredentials{}, wrap(fmt.Errorf("generate the cache password: %w", err))
	}
	err = e.cacheDo(opCtx, "change the cache password", func(ctx context.Context, c CacheAdmin) error {
		return c.ResetPassword(ctx, name, password)
	}, password)
	cc := BuildCacheCredentials(e.settings.cacheSettings(), name, password)
	if errors.Is(err, ErrCacheUserSet) {
		// The new password is set: the old one no longer works, so the new
		// one is returned whatever failed after.
		e.log.Warn("cache password changed, a follow-up step failed", "project", name, "step", "reset_cache_password")
		cc.Warning = cachePasswordPartial
		return cc, nil
	}
	if err != nil {
		return CacheCredentials{}, wrap(err)
	}
	return cc, nil
}

// The warnings of a partial add or reset (ErrCacheUserSet).
const (
	cacheAddedUnsaved = "The cache is added and works, but Valkey could not save it to its ACL file: " +
		"it would be lost if Valkey restarted before its next successful save. Run sudo basalith doctor."
	cachePasswordPartial = "The new cache password works, but a step after the change failed: " +
		"connections opened with the old password may stay open until they reconnect, " +
		"and the change would be lost if Valkey restarted before its next successful save. Run sudo basalith doctor."
)

// createCache: the cache step of Create, once the database exists. A failure
// is a warning, never an error: the database and its password are what
// matter, and the cache can be added afterwards.
//
// A brand-new database never owns a cache user: one that exists already is a
// leftover (ACL file kept by an uninstall, lost marker). It is removed first,
// with its keys and its clients, never taken over by SetUser.
func (e *Engine) createCache(ctx context.Context, name string, creds *Credentials) {
	var users map[string]bool
	err := e.cacheDo(ctx, "list the cache users", func(ctx context.Context, c CacheAdmin) (err error) {
		users, err = c.Users(ctx)
		return err
	})
	var cc CacheCredentials
	if err == nil {
		if users[name] {
			e.log.Warn("leftover cache user removed before the new cache", "project", name, "step", "create_cache")
		}
		cc, err = e.addCacheLocked(ctx, name, users[name])
	}
	if err != nil {
		e.log.Warn("database created without its cache", "project", name, "step", "create_cache", "cause", cacheCause(err))
		creds.Warning = fmt.Sprintf("The database is created, but its cache could not be added (Valkey did not answer). Add it from the console, or with sudo basalith project cache add %s.", name)
		return
	}
	creds.Cache = &cc
	if cc.Warning != "" {
		creds.Warning = cc.Warning
	}
}

// dropPendingCache: the cache step of Create without a cache, the module on.
// A database created again under the name of one deleted while Valkey did
// not answer must not show, or later lose, the old cache: its user goes now.
// If Valkey still does not answer, the marker stays and the retry removes
// it; until then the database shows no cache.
func (e *Engine) dropPendingCache(ctx context.Context, name string) {
	if !e.hasPendingDelete(name) {
		return
	}
	if err := e.deleteCacheUser(ctx, "remove the cache of the deleted database", name); err != nil {
		e.log.Warn("cache of the deleted database of the same name not removed yet", "project", name, "step", "create_cache", "cause", cacheCause(err))
	}
}

// deleteCache: the cache step of Delete, once the database is gone. The
// marker is written first: if Valkey does not answer, or the process stops
// halfway, the next contact with Valkey finishes the job.
//
// A database whose name Valkey keeps (default, created before the rule, or
// basalith<x>) never had a cache: nothing to remove, no marker.
func (e *Engine) deleteCache(ctx context.Context, name string) error {
	if ValidateCacheName(name) != nil {
		return nil
	}
	markErr := e.markPendingDelete(name)
	if err := e.cacheDo(ctx, "remove the cache user", func(ctx context.Context, c CacheAdmin) error {
		return c.DeleteUser(ctx, name)
	}); err != nil {
		if markErr != nil {
			e.log.Error("cache of a deleted database left in Valkey", "project", name, "step", "mark_pending_delete")
			return fmt.Errorf("%w (Valkey did not answer), and the retry could not be noted in %s: its cache user and keys stay in Valkey until removed by hand (see the troubleshooting guide)", ErrCacheDeletePending, e.settings.CachePendingDir)
		}
		return fmt.Errorf("%w (Valkey did not answer): Basalith removes its cache user and keys as soon as Valkey answers again", ErrCacheDeletePending)
	}
	e.clearPendingDelete(name)
	return nil
}

// Pending deletes: one empty file per deleted database whose cache is still
// in Valkey, in Settings.CachePendingDir.

func (e *Engine) pendingPath(name string) string {
	return filepath.Join(e.settings.CachePendingDir, name)
}

func (e *Engine) markPendingDelete(name string) error {
	if e.settings.CachePendingDir == "" {
		return errors.New("no pending-delete folder")
	}
	f, err := os.OpenFile(e.pendingPath(name), os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	return f.Close()
}

func (e *Engine) hasPendingDelete(name string) bool {
	if e.settings.CachePendingDir == "" {
		return false
	}
	_, err := os.Stat(e.pendingPath(name))
	return err == nil
}

func (e *Engine) clearPendingDelete(name string) {
	if e.settings.CachePendingDir == "" {
		return
	}
	if err := os.Remove(e.pendingPath(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		e.log.Warn("cache pending delete not cleared", "project", name, "step", "clear_pending_delete")
	}
}

// pendingDeletes lists the marked names; anything else in the folder is
// ignored.
func (e *Engine) pendingDeletes() []string {
	if e.settings.CachePendingDir == "" {
		return nil
	}
	entries, err := os.ReadDir(e.settings.CachePendingDir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			e.log.Warn("cache pending deletes unreadable", "step", "read_pending_deletes")
		}
		return nil
	}
	var names []string
	for _, d := range entries {
		if d.Type().IsRegular() && ValidateCacheName(d.Name()) == nil {
			names = append(names, d.Name())
		}
	}
	return names
}

// retryCacheDeletes removes from Valkey the cache of each database deleted
// while it did not answer, under the projects lock: a database created again
// in the meantime (addCacheLocked clears its marker) is not touched. It stops
// at the first failure; the next contact with Valkey resumes. ctx bounds the
// whole pass.
func (e *Engine) retryCacheDeletes(ctx context.Context) {
	if e.settings.Cache == nil {
		return
	}
	names := e.pendingDeletes()
	if len(names) == 0 {
		return
	}
	_, unlock, err := e.lock(ctx)
	if err != nil {
		e.log.Warn("cache pending deletes not retried", "step", "retry_pending_deletes", "cause", cacheCause(err))
		return
	}
	defer unlock()
	for _, n := range names {
		if !e.hasPendingDelete(n) {
			continue
		}
		if err := e.cacheDo(ctx, "remove the cache of a deleted database", func(ctx context.Context, c CacheAdmin) error {
			return c.DeleteUser(ctx, n)
		}); err != nil {
			return
		}
		e.clearPendingDelete(n)
		e.log.Info("cache of a deleted database removed", "project", n, "step", "retry_pending_deletes")
	}
}

// cacheFlags reads the cache users once for List. Module off: no call, every
// cache is known absent. Valkey unreachable: known is false, never an error:
// a cache outage must not take the project list away.
func (e *Engine) cacheFlags(ctx context.Context) (users map[string]bool, known bool) {
	if e.settings.Cache == nil {
		return nil, true
	}
	err := e.cacheCall(ctx, listCacheTimeout, "list the cache users", func(ctx context.Context, c CacheAdmin) (err error) {
		users, err = c.Users(ctx)
		return err
	})
	// A user under a pending-delete marker belongs to a deleted database.
	for _, n := range e.pendingDeletes() {
		delete(users, n)
	}
	return users, err == nil
}
