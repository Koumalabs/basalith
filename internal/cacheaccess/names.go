package cacheaccess

import (
	"fmt"
	"regexp"
	"strings"
)

// nameRe: 1 to 48 characters, lowercase letters, digits, - and _, starting
// with a letter. No ':' and no pattern character (* ? [ ] \): the key
// patterns <a>:* and <b>:* of two accesses never overlap.
var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

// ValidateName checks that name is usable as a cache access: the format
// above (ErrInvalidName), and neither default nor a name starting with
// basalith, the Valkey users of Valkey and Basalith themselves
// (ErrNameReserved).
func ValidateName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%w: %q must be 1 to 48 characters (lowercase letters, digits, - and _) and start with a letter", ErrInvalidName, name)
	}
	if name == "default" || strings.HasPrefix(name, "basalith") {
		return fmt.Errorf("%w: %q", ErrNameReserved, name)
	}
	return nil
}
