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
	// ErrNotFound: no Valkey user has this name.
	ErrNotFound = errors.New("no such cache access")
	// ErrUserSet: Valkey took the new user or password (ACL SETUSER), then a
	// follow-up step failed (ACL SAVE, CLIENT KILL). The new password is the
	// one that works: the caller still returns it.
	ErrUserSet = errors.New("the cache user is set, but a follow-up step failed")
	// ErrReplied marks a failure where Valkey answered with an error reply:
	// Valkey is up, this is not an outage.
	ErrReplied = errors.New("Valkey refused the request")
)
