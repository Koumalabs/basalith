// Package cacheaccess manages the accesses to the shared Valkey cache: one
// Valkey ACL user per access, independent of the Postgres databases.
package cacheaccess

import "errors"

var (
	// ErrInvalidName: the name does not match the format of an access.
	ErrInvalidName = errors.New("invalid cache access name")
	// ErrNameReserved: Valkey or Basalith keeps this name for itself
	// (default, or a name starting with basalith).
	ErrNameReserved = errors.New("name reserved by the cache")
	// ErrExists: a Valkey user has this name already (Create).
	ErrExists = errors.New("a cache access has this name already")
	// ErrNotFound: no Valkey user has this name.
	ErrNotFound = errors.New("no such cache access")
	// ErrCustom: the user has rules Basalith did not give it (made by hand,
	// or a name outside the format): Basalith only deletes it. A new
	// password would replace its rules.
	ErrCustom = errors.New("this cache user has custom rules: it can only be deleted")
	// ErrDeleting: the user is off, a delete that did not finish (Create,
	// ResetPassword): delete it first.
	ErrDeleting = errors.New("this cache access is being deleted: delete it again to finish")
	// ErrUnavailable: Valkey did not answer, or another cache change holds
	// the lock (503).
	ErrUnavailable = errors.New("the cache is unavailable")
	// ErrLockMissing: with ErrUnavailable, the lock file of the cache
	// changes is missing: waiting will not help, sudo basalith upgrade
	// makes it again.
	ErrLockMissing = errors.New("the cache lock file is missing")
	// ErrTimeout: a delete stopped at the time limit while deleting the
	// keys (504). The access stays off: deleting it again resumes.
	ErrTimeout = errors.New("the cache access delete took too long")
	// ErrOff: the cache module is off (the API and the command line, when
	// they have no Service).
	ErrOff = errors.New("the cache module is off")
	// ErrUserSet: Valkey took the new user or password (ACL SETUSER), then a
	// follow-up step failed (ACL SAVE, CLIENT KILL). The new password is the
	// one that works: the caller still returns it.
	ErrUserSet = errors.New("the cache user is set, but a follow-up step failed")
	// ErrClientsKept: with ErrUserSet, the follow-up step that failed is the
	// disconnection of the clients (CLIENT KILL) after a new password: the
	// ones connected with the old password stay until they reconnect.
	ErrClientsKept = errors.New("the clients of the cache user could not be disconnected")
	// ErrReplied marks a failure where Valkey answered with an error reply:
	// Valkey is up, this is not an outage.
	ErrReplied = errors.New("Valkey refused the request")
)
