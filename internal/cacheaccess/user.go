package cacheaccess

// User is a Valkey user as the Cache page lists it: every user but the
// reserved ones (default, basalith*), the ones Basalith created and the
// ones made by hand.
type User struct {
	// Name is the Valkey user name.
	Name string
	// On: the user can log in. Off, it is an access whose delete was
	// interrupted: Basalith turns an access off only to delete it.
	On bool
	// Standard: the name has the format of an access (ValidateName) and the
	// rule is the one Basalith gives an access (no flag but on/off and
	// sanitize-payload, its own <name>:* keys, no channel, the commands of
	// cache.AccessRule, of today or of a former version). Otherwise the user has
	// custom rules: Basalith only deletes it.
	Standard bool
}
