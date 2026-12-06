package uninstall_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/uninstall"
	"github.com/basalith/basalith/internal/units"
)

const pendingDelete = "/var/lib/basalith/cache-pending-delete"

// withCache: the cache module was on: Valkey, its image, its account and
// its files.
func withCache(m *machine) *machine {
	m.containers[cachesetup.Container] = true
	m.valkeyImg = true
	m.users[cachesetup.User] = true
	m.put(cachesetup.ConfPath, "port 0\n")
	m.put(cachesetup.ACLDir+"/users.acl", "user default off\n")
	m.put(pendingDelete+"/myapp", "")
	m.put(units.SpoolTmpfilesPath, "d /run/basalith/valkey 0750 basalith-valkey basalith -\n")
	m.put(units.ValkeySocketDir+"/valkey.sock", "")
	return m
}

func TestUninstall_RemovesCache(t *testing.T) {
	m := withCache(full(t))
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)

	valkey := m.has("docker rm -f " + cachesetup.Container)
	require.GreaterOrEqual(t, valkey, 0)
	assert.Less(t, valkey, m.has("docker rm -f basalith-pgbouncer"), "Valkey first")
	assert.Less(t, valkey, m.has("docker rm -f basalith-postgres"), "the container before Postgres")
	img := m.has("docker rmi " + cachesetup.Image)
	assert.Greater(t, img, valkey, "the image after its container")
	assert.Contains(t, out, "Image valkey/valkey:")
	assert.NotContains(t, out, "Image valkey/valkey:9.2.1@", "the digest is not shown")

	for _, gone := range []string{cachesetup.ConfDir, cachesetup.ACLDir, pendingDelete, units.SpoolTmpfilesPath, units.ValkeySocketDir} {
		assert.False(t, m.exists(gone), gone)
	}
	assert.False(t, m.users[cachesetup.User], "the account goes with the data")
}

func TestUninstall_KeepDataKeepsCacheUsers(t *testing.T) {
	m := withCache(full(t))
	out, err := run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
	require.NoError(t, err, out)

	assert.Equal(t, -1, m.has("docker stop -t 60 "+cachesetup.Container), "nothing to save in Valkey")
	assert.False(t, m.exists(cachesetup.ConfDir))
	assert.True(t, m.exists(cachesetup.ACLDir+"/users.acl"), "the cache users of the kept databases (hashes only)")
	assert.True(t, m.exists(pendingDelete+"/myapp"), "their pending deletes with them")
	assert.Contains(t, out, cachesetup.ACLDir)
	assert.True(t, m.users[cachesetup.User], "its uid is not given to another account")
	assert.GreaterOrEqual(t, m.has("usermod -L -s /usr/sbin/nologin "+cachesetup.User), 0)
}

func TestUninstall_NoCacheNoValkeyLine(t *testing.T) {
	m := full(t)
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Equal(t, -1, m.has("docker rmi "+cachesetup.Image))
	assert.Equal(t, -1, m.has("docker rm -f "+cachesetup.Container))
}
