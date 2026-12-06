package engine

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateProjectName_Valid(t *testing.T) {
	for _, n := range []string{"a", "pilot", "mon_app2", "a" + strings.Repeat("b", 40)} {
		assert.NoError(t, ValidateProjectName(n), n)
	}
}

func TestValidateProjectName_Invalid(t *testing.T) {
	for _, n := range []string{"", "1app", "_app", "App", "mon-app", "mon app", "a" + strings.Repeat("b", 41), "é", "pg_app", "pg_"} {
		assert.ErrorIs(t, ValidateProjectName(n), ErrInvalidName, n)
	}
}

func TestValidateProjectName_Reserved(t *testing.T) {
	for _, n := range []string{"postgres", "template0", "template1", "pgbouncer", "pgbouncer_auth", "pgbouncer_admin", "basalith"} {
		err := ValidateProjectName(n)
		require.ErrorIs(t, err, ErrInvalidName, n)
		assert.Contains(t, err.Error(), "reserved", n)
	}
	err := ValidateProjectName("foo_migrate")
	require.ErrorIs(t, err, ErrInvalidName)
	assert.Contains(t, err.Error(), "ends with _migrate")
	for _, n := range []string{"basalith_explorer", "basalith_app", "pgbouncer_x"} {
		err := ValidateProjectName(n)
		require.ErrorIs(t, err, ErrInvalidName, n)
		assert.Contains(t, err.Error(), "reserved", n)
	}
	err = ValidateProjectName("pg_app")
	require.ErrorIs(t, err, ErrInvalidName)
	assert.Contains(t, err.Error(), "pg_")
}

func TestValidateCacheName(t *testing.T) {
	for _, n := range []string{"default", "basalith", "basalith_x"} {
		assert.ErrorIs(t, ValidateCacheName(n), ErrInvalidName, n)
	}
	assert.NoError(t, ValidateCacheName("myapp"))
	assert.ErrorIs(t, ValidateCacheName("My-App"), ErrInvalidName)
}

func TestValidateProjectName_Default(t *testing.T) {
	assert.ErrorIs(t, ValidateProjectName("default"), ErrInvalidName)
}

func TestValidateCacheName_Reserved(t *testing.T) {
	err := ValidateCacheName("default")
	assert.ErrorIs(t, err, ErrCacheNameReserved)
	assert.EqualError(t, err, `invalid project name: "default" is reserved for the cache`)
	assert.NotErrorIs(t, ValidateCacheName("My-App"), ErrCacheNameReserved)
}
