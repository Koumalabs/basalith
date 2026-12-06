package engine

import (
	"fmt"
	"regexp"
	"strings"
)

// MigrateSuffix is the suffix of the PgBouncer migration alias.
const MigrateSuffix = "_migrate"

var projectNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

var reservedNames = map[string]bool{
	"postgres":        true,
	"template0":       true,
	"template1":       true,
	"pgbouncer":       true,
	"pgbouncer_auth":  true,
	"pgbouncer_admin": true, // console PgBouncer (admin_users, auth_file)
	"basalith":        true,
	"default":         true, // the Valkey cache refuses it as a user name
}

// reservedPrefixes: prefixes of internal roles (basalith_x_<project>,
// pgbouncer_auth...), never taken by a project.
var reservedPrefixes = []string{"basalith_", "pgbouncer_"}

// ValidateProjectName checks that a project name is usable.
func ValidateProjectName(name string) error {
	if !projectNameRe.MatchString(name) {
		return fmt.Errorf("%w: %q must be 1 to 41 characters (lowercase letters, digits, _) and start with a letter", ErrInvalidName, name)
	}
	if reservedNames[name] {
		return fmt.Errorf("%w: %q is a reserved name", ErrInvalidName, name)
	}
	// Basalith and PgBouncer internal roles, which pgbouncer.get_auth
	// skips by prefix: a project with such a name could not connect.
	for _, p := range reservedPrefixes {
		if strings.HasPrefix(name, p) {
			return fmt.Errorf("%w: %q starts with %s, a prefix reserved for Basalith", ErrInvalidName, name, p)
		}
	}
	// Postgres refuses role names prefixed with pg_ (42939).
	if strings.HasPrefix(name, "pg_") {
		return fmt.Errorf("%w: %q starts with pg_, a prefix reserved for Postgres", ErrInvalidName, name)
	}
	if strings.HasSuffix(name, MigrateSuffix) {
		return fmt.Errorf("%w: %q ends with %s", ErrInvalidName, name, MigrateSuffix)
	}
	return nil
}

// ValidateCacheName checks that a name is usable as a cache user: the rules of
// a project name, and neither "default" nor a name starting with "basalith"
// (the Valkey users of Basalith itself).
func ValidateCacheName(name string) error {
	if !projectNameRe.MatchString(name) {
		return fmt.Errorf("%w: %q must be 1 to 41 characters (lowercase letters, digits, _) and start with a letter", ErrInvalidName, name)
	}
	if name == "default" || strings.HasPrefix(name, "basalith") {
		return cacheNameError{name}
	}
	return nil
}

// cacheNameError: a name Valkey keeps for itself. It is both an invalid name
// (ErrInvalidName) and ErrCacheNameReserved, which the console answers with
// 422: a database created before the rule exists, but cannot have a cache.
type cacheNameError struct{ name string }

func (e cacheNameError) Error() string {
	return fmt.Sprintf("%s: %q is reserved for the cache", ErrInvalidName, e.name)
}

func (e cacheNameError) Is(target error) bool {
	return target == ErrInvalidName || target == ErrCacheNameReserved
}
