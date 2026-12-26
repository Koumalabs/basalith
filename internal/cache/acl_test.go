package cache_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
)

func TestAccessRule(t *testing.T) {
	rule := cache.AccessRule("myapp", "h")
	require.NotEmpty(t, rule)
	assert.Equal(t, "reset", rule[0], "reset must come first")
	for _, want := range []string{
		"on", "#h", "~myapp:*", "resetchannels", "-@all",
		"-keys", "-scan", "-randomkey", "-dbsize", "-select", "-swapdb", "-move",
		"-flushdb", "-flushall", "-script|flush", "-script|kill", "-function",
		"-wait", "-waitaof", "-object", "-migrate",
		"-@dangerous", "-@admin", "-@pubsub", "-client|tracking", "-script|show", "-script|debug",
	} {
		assert.Contains(t, rule, want)
	}
	// -@all comes before any grant, the denies after every grant.
	idx := func(s string) int {
		for i, r := range rule {
			if r == s {
				return i
			}
		}
		return -1
	}
	assert.Less(t, idx("-@all"), idx("+@string"))
	assert.Less(t, idx("+@scripting"), idx("-@dangerous"))
	assert.Less(t, idx("+@keyspace"), idx("-keys"))
	assert.Less(t, idx("+@connection"), idx("-client|tracking"))
	assert.Less(t, idx("+@scripting"), idx("-script|debug"))
	assert.NotContains(t, rule, "~*")
	assert.NotContains(t, rule, "&*")
}

func TestHashPassword(t *testing.T) {
	// sha256("secret")
	assert.Equal(t, "2bb80d537b1da3e38bd30361aa855686bde0eacd7162fef6a25fe97bf527a25b", cache.HashPassword("secret"))
}
