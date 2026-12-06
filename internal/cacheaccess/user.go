package cacheaccess

// User is a Valkey user as the Cache page lists it: every user but default
// and basalith-admin, the ones Basalith created and the ones made by hand.
type User struct {
	// Name is the Valkey user name.
	Name string
	// On: the user can log in. Off, it is an access whose delete was
	// interrupted: Basalith turns an access off only to delete it.
	On bool
	// Standard: the name has the format of an access (ValidateName) and the
	// rule is the one Basalith gives an access (its own <name>:* keys, no
	// channel, the commands of cache.AccessRule). Otherwise the user has
	// custom rules: Basalith only deletes it.
	Standard bool
}
