// Package engine holds Basalith's business logic: creating and managing projects.
package engine

import "errors"

var (
	ErrInvalidName     = errors.New("invalid project name")
	ErrProjectExists   = errors.New("the project already exists")
	ErrProjectNotFound = errors.New("project not found")
	ErrNotAProject     = errors.New("this is not a Basalith project")
	// ErrRestoreLeftover: a temporary database from an earlier restore
	// (<name>_rtmp or <name>_rold) still exists.
	ErrRestoreLeftover = errors.New("leftover from an earlier restore")
	// ErrSwapInterrupted: a restore by replacement stopped in the middle of
	// the database swap; the project is missing or has no marker.
	ErrSwapInterrupted = errors.New("replacement interrupted")
	// ErrSwapIncomplete: the swap failed and the databases are not in the
	// state they were in before; the data has to be put back by hand.
	ErrSwapIncomplete = errors.New("database swap incomplete")
	// ErrStateUnknown: the real state of the databases is not known. It goes
	// with ErrSwapIncomplete when the state could not be read back, and alone
	// it marks an ambiguous COMMIT (lost reply). The message then contains no
	// repair command, only what is needed to check (\l).
	ErrStateUnknown = errors.New("database state unknown")
	// ErrPoolerPaused: the database is replaced, but PgBouncer was not resumed.
	ErrPoolerPaused = errors.New("PgBouncer is still paused")
	// ErrOldCopyLeft: the database is replaced, but <name>_rold was not dropped.
	ErrOldCopyLeft = errors.New("the old copy was not dropped")
	// ErrUntouched: the replacement failed and the project was not modified
	// (the original database is in place, the temporary database is removed).
	ErrUntouched = errors.New("the project was not modified")
	// ErrAccountsNotReapplied: the database is replaced, but the privileges of
	// one or more accounts could not be put back on the restored database.
	ErrAccountsNotReapplied = errors.New("account privileges not reapplied")
	// ErrOldCopyKept: the database is replaced, but <name>_rold is kept on
	// purpose: the accounts could not be read there before the swap, and their
	// previous privileges now exist only there.
	ErrOldCopyKept = errors.New("the old copy is kept")

	// ErrAuthPasswordMismatch: BASALITH_AUTH_PASSWORD does not match the
	// password already set on the pgbouncer_auth role (which PgBouncer uses).
	ErrAuthPasswordMismatch = errors.New("BASALITH_AUTH_PASSWORD does not match the password of the pgbouncer_auth role")

	// ErrPoolerUnreachable: the PgBouncer admin console does not answer
	// (connection refused or no reply). This is what a project creation sees
	// while the pooler port changes (the admin DSN is rewritten when PgBouncer
	// restarts, about 10 s).
	ErrPoolerUnreachable = errors.New("the PgBouncer admin console does not answer")

	// ErrExplorerBusy: the project's explorer role reached its connection
	// limit (SQLSTATE 53300, "too many connections for role").
	ErrExplorerBusy = errors.New("explorer connection limit reached")
	// ErrServerFull: Postgres reached max_connections (SQLSTATE 53300,
	// "too many clients already" or reserved slots).
	ErrServerFull = errors.New("Postgres reached its maximum number of connections")

	// Accounts of a database (spec "Accounts of a database").
	ErrInvalidAccountName = errors.New("invalid account name")
	ErrAccountExists      = errors.New("the account already exists")
	ErrAccountNotFound    = errors.New("account not found")
	ErrInvalidAccountSpec = errors.New("invalid account description")
	// ErrAccountUnsafe: outside the console, the account has an attribute or
	// membership the console never grants (Account.Unsafe), or owns an
	// object. The console refuses to change it: putting it back in line
	// would silently erase what someone did.
	// ErrAccountBusy: a lock held by the application (lock_timeout), a
	// serialization conflict or a deadlock; nothing changed, the operation
	// can be retried.
	ErrAccountBusy = errors.New("the database is busy: try again")
	// ErrAccountDeleting: the account still carries its marker but can no
	// longer log in (deletion interrupted after NOLOGIN). It is neither
	// regenerated nor modified, which would give LOGIN back to it:
	// DeleteAccount finishes the job.
	ErrAccountDeleting = errors.New("deletion in progress: run the deletion again")
	// ErrAccountLoginRemoved: the account's login was removed by hand
	// (Account.LoginRemoved: NOLOGIN, CONNECT on its database removed,
	// password expiry date, CONNECTION LIMIT 0). It is neither modified nor
	// regenerated, which would give the login back (same rule as the
	// restore); nothing changed. Deleting it is still allowed.
	ErrAccountLoginRemoved = errors.New("login removed by hand: delete the account, then create it again to reopen it")
	// ErrAccountManualFix: the account owns objects outside its database
	// (another database, a shared object such as a database); Basalith
	// neither destroys them nor gives them to anyone: to be fixed by hand,
	// nothing changed.
	ErrAccountManualFix = errors.New("account to fix by hand")
	ErrAccountUnsafe    = errors.New("account changed outside the console: change refused")
	// ErrWarningNotFound: RestrictPublic targets an object that is not (or no
	// longer) reported by AccountWarnings; nothing changed. Read the list again.
	ErrWarningNotFound = errors.New("detour path not found: already restricted or never reported")

	// Cache of a database (cache module).
	// ErrCacheOff: the cache module is off; nothing was touched.
	ErrCacheOff = errors.New("the cache module is off")
	// ErrCacheNameReserved: Valkey keeps this name for itself (default, or a
	// name starting with basalith); the database cannot have a cache.
	ErrCacheNameReserved = errors.New("name reserved by the cache")
	// ErrCacheUnavailable: Valkey did not answer, or refused the change.
	ErrCacheUnavailable = errors.New("the cache did not answer")
	// ErrCacheUserSet: Valkey took the new user or password (ACL SETUSER),
	// then a follow-up step failed (ACL SAVE, CLIENT KILL). The new password
	// is the one that works: the caller still returns it.
	ErrCacheUserSet  = errors.New("the cache user is set, but a follow-up step failed")
	ErrCacheExists   = errors.New("the database already has a cache")
	ErrCacheNotFound = errors.New("the database has no cache")
	// ErrCacheDeletePending: the database is deleted, but its cache user and
	// keys are not removed yet. A marker stays in the pending-delete folder:
	// the engine removes them as soon as Valkey answers again.
	ErrCacheDeletePending = errors.New("the database is deleted, but its cache is not removed yet")
)
