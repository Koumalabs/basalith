package cacheaccess

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateName_Valid(t *testing.T) {
	for _, n := range []string{"a", "shop", "shop-dev", "my_app2", "a" + strings.Repeat("b", 47), "defaults", "app-basalith"} {
		assert.NoError(t, ValidateName(n), n)
	}
}

func TestValidateName_Invalid(t *testing.T) {
	for _, n := range []string{"", "1app", "-app", "_app", "App", "my app", "shop:x", "shop*", "a?b", "a[b]", `a\b`, "é", "a" + strings.Repeat("b", 48)} {
		err := ValidateName(n)
		assert.ErrorIs(t, err, ErrInvalidName, n)
		assert.NotErrorIs(t, err, ErrNameReserved, n)
	}
}

func TestValidateName_Reserved(t *testing.T) {
	for _, n := range []string{"default", "basalith", "basalith-admin", "basalith_x", "basalithapp"} {
		err := ValidateName(n)
		assert.ErrorIs(t, err, ErrNameReserved, n)
		assert.NotErrorIs(t, err, ErrInvalidName, n)
	}
}
