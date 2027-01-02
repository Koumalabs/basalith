package poolersetup_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/poolersetup"
)

func TestHBA_Exact(t *testing.T) {
	want := "host    pgbouncer  pgbouncer_admin  127.0.0.1/32  scram-sha-256\n" +
		"host    pgbouncer  all              0.0.0.0/0     reject\n" +
		"host    pgbouncer  all              ::/0          reject\n" +
		"hostssl all        pgbouncer_auth   0.0.0.0/0     reject\n" +
		"hostssl all        pgbouncer_auth   ::/0          reject\n" +
		"hostssl all        pgbouncer_admin  0.0.0.0/0     reject\n" +
		"hostssl all        pgbouncer_admin  ::/0          reject\n" +
		"hostssl all        basalith_explorer 0.0.0.0/0    reject\n" +
		"hostssl all        basalith_explorer ::/0         reject\n" +
		"hostssl all        all              0.0.0.0/0     scram-sha-256\n" +
		"hostssl all        all              ::/0          scram-sha-256\n"
	assert.Equal(t, want, string(poolersetup.HBA()))
}

func TestIni_Golden(t *testing.T) {
	want, err := os.ReadFile("testdata/pgbouncer.ini")
	require.NoError(t, err)
	assert.Equal(t, string(want), string(poolersetup.DefaultConfig(6432).Ini()))
}

func TestIni_UsesConfig(t *testing.T) {
	c := poolersetup.Config{Port: 7000, CertFile: "/c.pem", KeyFile: "/k.pem", MaxClientConn: 50, DefaultPoolSize: 3, ReservePoolSize: 1, Mode: "transaction"}
	ini := string(c.Ini())
	for _, l := range []string{"listen_port = 7000", "client_tls_cert_file = /c.pem", "client_tls_key_file = /k.pem",
		"max_client_conn = 50", "default_pool_size = 3", "reserve_pool_size = 1", "client_tls_protocols = tlsv1.2,tlsv1.3"} {
		assert.Contains(t, ini, l+"\n")
	}
}

func TestUserlist_Format(t *testing.T) {
	b, err := poolersetup.Userlist("aaa", "bbb")
	require.NoError(t, err)
	assert.Equal(t, "\"pgbouncer_auth\" \"aaa\"\n\"pgbouncer_admin\" \"bbb\"\n", string(b))
}

func TestUserlist_RejectsBadPasswordsWithoutEchoing(t *testing.T) {
	for _, bad := range []string{"", "a\"b", "a\rb", "a\nb", "a\x00b"} {
		for i, pair := range [][2]string{{bad, "ok"}, {"ok", bad}} {
			b, err := poolersetup.Userlist(pair[0], pair[1])
			require.Error(t, err, "%q (%d)", bad, i)
			assert.Nil(t, b)
			if bad != "" {
				assert.NotContains(t, err.Error(), bad)
			}
		}
	}
	_, err := poolersetup.Userlist("Sup3r-secret", "x\"y")
	require.Error(t, err)
	assert.False(t, strings.Contains(err.Error(), "Sup3r-secret") || strings.Contains(err.Error(), "x\"y"))
}

func TestImageTag_FollowsContent(t *testing.T) {
	tag := poolersetup.ImageTag()
	assert.Regexp(t, `^basalith/pgbouncer:[0-9a-f]{12}$`, tag)
	assert.Equal(t, tag, poolersetup.ImageTag(), "stable")
}

func TestRunArgs_HostNetworkNoPublish(t *testing.T) {
	args := poolersetup.RunArgs("basalith/pgbouncer:1", 998, 997, "/etc/basalith/pgbouncer", "/etc/basalith/tls")
	joined := strings.Join(args, " ")
	assert.Contains(t, joined, "--network host")
	assert.Contains(t, joined, "--restart unless-stopped")
	assert.Contains(t, joined, "--name basalith-pgbouncer")
	for _, a := range args {
		assert.False(t, strings.HasPrefix(a, "-p") || strings.HasPrefix(a, "--publish"), a)
	}
	assert.Equal(t, "/etc/pgbouncer/pgbouncer.ini", args[len(args)-1])
	assert.Equal(t, "basalith/pgbouncer:1", args[len(args)-2])
}

func TestRunArgs_JournaldAndUser(t *testing.T) {
	joined := strings.Join(poolersetup.RunArgs("t", 998, 997, "/c", "/t"), " ")
	assert.Contains(t, joined, "--log-driver journald")
	assert.Contains(t, joined, "--user 998:997")
	assert.Contains(t, joined, "--ulimit nofile=4096:4096")
	assert.Contains(t, joined, "--entrypoint pgbouncer")
	assert.Contains(t, joined, "-v /c:/etc/pgbouncer:ro")
	assert.Contains(t, joined, "-v /t:/etc/basalith/tls:ro")
}

// A connection left open through DIRECT_URL holds the stop until Docker kills
// PgBouncer, and every application is cut meanwhile.
func TestRunArgs_StopTimeout(t *testing.T) {
	assert.Contains(t, strings.Join(poolersetup.RunArgs("t", 998, 997, "/c", "/t"), " "), "--stop-timeout 3")
}

func TestIni_BackendPort(t *testing.T) {
	assert.Equal(t, 5432, poolersetup.DefaultConfig(6432).BackendPort)
	c := poolersetup.DefaultConfig(6432)
	c.BackendPort = 5433
	ini := string(c.Ini())
	assert.Contains(t, ini, "* = host=127.0.0.1 port=5433\n")
	assert.NotContains(t, ini, "port=5432")
}

func TestIni_Mode(t *testing.T) {
	c := poolersetup.DefaultConfig(6432)
	assert.Equal(t, "transaction", c.Mode)
	assert.Contains(t, string(c.Ini()), "pool_mode = transaction\n")
	c.Mode = "session"
	assert.Contains(t, string(c.Ini()), "pool_mode = session\n")
	assert.NotContains(t, string(c.Ini()), "pool_mode = transaction")
}
