package engine

import (
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeneratePassword(t *testing.T) {
	a, err := GeneratePassword()
	require.NoError(t, err)
	b, err := GeneratePassword()
	require.NoError(t, err)
	assert.Regexp(t, regexp.MustCompile(`^[A-Za-z0-9]{32}$`), a)
	assert.NotEqual(t, a, b)
}

func TestBuildCredentials(t *testing.T) {
	s := Settings{PublicHost: "db.example.com", PoolerPort: 6432, SSLMode: "verify-full"}
	c := BuildCredentials(s, "pilot", "abc")
	assert.Equal(t, "pilot", c.Role)
	assert.Equal(t, "abc", c.Password)
	assert.Equal(t, "postgresql://pilot:abc@db.example.com:6432/pilot?sslmode=verify-full", c.DatabaseURL)
	assert.Equal(t, "postgresql://pilot:abc@db.example.com:6432/pilot_migrate?sslmode=verify-full", c.DirectURL)
}

func TestBuildCredentials_Escaping(t *testing.T) {
	s := Settings{PublicHost: "db.example.com", PoolerPort: 6432, SSLMode: "verify-full"}
	c := BuildCredentials(s, "pilot", "p@ss/w:rd")
	assert.Contains(t, c.DatabaseURL, "p%40ss%2Fw%3Ard")
	cfg, err := pgx.ParseConfig(c.DatabaseURL)
	require.NoError(t, err)
	assert.Equal(t, "p@ss/w:rd", cfg.Password)

	s.PublicHost = "2001:db8::1"
	c = BuildCredentials(s, "pilot", "abc")
	assert.Contains(t, c.DatabaseURL, "[2001:db8::1]:6432")
}

func TestCredentials_IPv6Host(t *testing.T) {
	s := Settings{PublicHost: "2001:db8::10", PoolerPort: 6432, SSLMode: "require"}
	c := BuildCredentials(s, "pilot", "abc")
	assert.Contains(t, c.DatabaseURL, "@[2001:db8::10]:6432/")
	assert.Contains(t, c.DirectURL, "@[2001:db8::10]:6432/")
}
