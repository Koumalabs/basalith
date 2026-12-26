// Package cache manages the shared Valkey cache: one ACL user per access,
// confined to the keys prefixed with its name.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
)

// AdminUser is the Valkey user of the console, the only one with every right.
const AdminUser = "basalith-admin"

// AccessRule returns the ACL SETUSER arguments (after the user name) of an
// access: its own keys only (<name>:*), no channel, and no
// command that lists, counts, flushes or reaches the whole keyspace. reset
// comes first, so the rule replaces any former one, password included.
// passwordSHA256Hex is the lowercase SHA-256 hex of the password
// (HashPassword): Valkey never receives the password itself.
//
// -client|tracking is added to the rule of the design (§ 5.3): in BCAST mode
// Valkey sends a tracking client the invalidation of every changed key,
// without checking its key patterns, so an access could watch the key names
// of all the others. Client-side caching is lost; ioredis and node-redis do
// not turn it on by default.
//
// -script|show is added too: the script cache is shared, and SCRIPT SHOW
// would return the body of another access's script.
//
// -script|debug, absent up to 0.3.0: SCRIPT DEBUG SYNC holds the whole server while a
// script is stepped through, and YES forks it for each session. It comes last:
// UpdateRules adds it to the end of the former rule, and both must read the
// same.
func AccessRule(name, passwordSHA256Hex string) []string {
	return []string{
		"reset", "on", "#" + passwordSHA256Hex,
		"~" + name + ":*", "resetchannels",
		"-@all",
		"+@connection", "+@string", "+@hash", "+@list", "+@set", "+@sortedset", "+@bitmap",
		"+@hyperloglog", "+@keyspace", "+@read", "+@write", "+@transaction", "+@scripting",
		"-@dangerous", "-@admin", "-@pubsub",
		"-keys", "-scan", "-randomkey", "-dbsize", "-select", "-swapdb", "-move", "-flushdb", "-flushall",
		"-script|flush", "-script|kill", "-function", "-wait", "-waitaof", "-object", "-migrate",
		"-client|tracking", "-script|show",
		noScriptDebug,
	}
}

// noScriptDebug is what the rule of an access lacked up to 0.3.0.
const noScriptDebug = "-script|debug"

// HashPassword returns the lowercase SHA-256 hex of a password, the form
// Valkey stores (#<hex>).
func HashPassword(pw string) string {
	sum := sha256.Sum256([]byte(pw))
	return hex.EncodeToString(sum[:])
}
