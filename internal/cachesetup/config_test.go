package cachesetup_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cachesetup"
)

func testConfig() cachesetup.Config {
	return cachesetup.Config{
		Port: 6380, MaxMemory: 1 << 30, MaxClients: 1000,
		CertFile: cachesetup.CertFile, KeyFile: cachesetup.KeyFile,
	}
}

func TestConf_Golden(t *testing.T) {
	want, err := os.ReadFile("testdata/valkey.conf")
	require.NoError(t, err)
	assert.Equal(t, string(want), string(testConfig().Conf()))
}

func TestConf_NoUserLine(t *testing.T) {
	for _, l := range strings.Split(string(testConfig().Conf()), "\n") {
		assert.False(t, strings.HasPrefix(strings.TrimSpace(l), "user "), l)
	}
}

func TestConf_Values(t *testing.T) {
	c := testConfig()
	c.Port, c.MaxMemory, c.MaxClients = 7000, 64<<20, 50
	conf := string(c.Conf())
	assert.Contains(t, conf, "\ntls-port 7000\n")
	assert.Contains(t, conf, "\nmaxmemory 67108864\n")
	assert.Contains(t, conf, "\nmaxclients 50\n")
}

func TestConfig_Validate(t *testing.T) {
	bad := map[string]func(*cachesetup.Config){
		"port 0":         func(c *cachesetup.Config) { c.Port = 0 },
		"port too high":  func(c *cachesetup.Config) { c.Port = 70000 },
		"no memory":      func(c *cachesetup.Config) { c.MaxMemory = 0 },
		"no clients":     func(c *cachesetup.Config) { c.MaxClients = 0 },
		"no cert":        func(c *cachesetup.Config) { c.CertFile = "" },
		"newline in key": func(c *cachesetup.Config) { c.KeyFile = "/k\nuser x on" },
		"space in cert":  func(c *cachesetup.Config) { c.CertFile = "/a b" },
	}
	for name, mut := range bad {
		c := testConfig()
		mut(&c)
		assert.Error(t, c.Validate(), name)
	}
	assert.NoError(t, testConfig().Validate())
}

func TestInitialACL(t *testing.T) {
	const pw = "Adm1n-pa55-secret"
	acl := string(cachesetup.InitialACL(pw))
	lines := strings.Split(strings.TrimSuffix(acl, "\n"), "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, "user default off", lines[0])
	assert.Equal(t, "user basalith-admin on #"+cache.HashPassword(pw)+" ~* &* +@all", lines[1])
	assert.NotContains(t, acl, pw)
	assert.True(t, strings.HasSuffix(acl, "\n"))
}
