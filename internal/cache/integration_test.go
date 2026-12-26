package cache_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/valkey-io/valkey-go"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cacheaccess"
	"github.com/basalith/basalith/internal/cachesetup"
)

const adminPwIT = "valkey-admin-test-password"

// valkeyIT is a real Valkey at the pinned image, configured like production
// (port 0, TLS port, databases 1, aclfile with default off and
// basalith-admin), except that the tests reach it over TLS on TCP instead of
// the Unix socket, which Docker Desktop does not share with macOS.
type valkeyIT struct {
	addr string
	tls  *tls.Config
	c    testcontainers.Container
}

func startValkey(t *testing.T) *valkeyIT {
	t.Helper()
	return startValkeyACL(t, "user default off\nuser basalith-admin on #"+cache.HashPassword(adminPwIT)+" ~* &* +@all\n")
}

// startValkeyACL starts Valkey with this ACL file and these last lines of
// configuration (the last one wins).
func startValkeyACL(t *testing.T, acl string, extraConf ...string) *valkeyIT {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx := context.Background()
	certPEM, keyPEM, pool := selfSigned(t)
	conf := strings.Join([]string{
		"port 0",
		"tls-port 6379",
		"bind * -::*",
		"tls-cert-file /usr/local/etc/valkey/cert.pem",
		"tls-key-file /usr/local/etc/valkey/key.pem",
		"tls-auth-clients no",
		`tls-protocols "TLSv1.2 TLSv1.3"`,
		"unixsocket /tmp/valkey.sock",
		"unixsocketperm 770",
		"aclfile /data/users.acl",
		"databases 1",
		`save ""`,
		"appendonly no",
		"maxmemory 64mb",
		"maxmemory-policy allkeys-lru",
		"protected-mode yes",
	}, "\n") + "\n" + strings.Join(extraConf, "\n") + "\n"
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        cachesetup.Image,
			ExposedPorts: []string{"6379/tcp"},
			Cmd:          []string{"valkey-server", "/usr/local/etc/valkey/valkey.conf"},
			Files: []testcontainers.ContainerFile{
				{Reader: strings.NewReader(conf), ContainerFilePath: "/usr/local/etc/valkey/valkey.conf", FileMode: 0o644},
				{Reader: strings.NewReader(string(certPEM)), ContainerFilePath: "/usr/local/etc/valkey/cert.pem", FileMode: 0o644},
				{Reader: strings.NewReader(string(keyPEM)), ContainerFilePath: "/usr/local/etc/valkey/key.pem", FileMode: 0o644},
				{Reader: strings.NewReader(acl), ContainerFilePath: "/data/users.acl", FileMode: 0o600},
			},
			WaitingFor: wait.ForAll(
				wait.ForLog("Ready to accept connections"),
				wait.ForListeningPort("6379/tcp"),
			).WithDeadline(60 * time.Second),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, c)
	require.NoError(t, err)
	v := &valkeyIT{
		tls: &tls.Config{RootCAs: pool, ServerName: "localhost", MinVersion: tls.VersionTLS12},
		c:   c,
	}
	v.setAddr(t)
	return v
}

// setAddr reads the address of the TLS port, which Docker may map anew after
// a restart.
func (v *valkeyIT) setAddr(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	host, err := v.c.Host(ctx)
	require.NoError(t, err)
	port, err := v.c.MappedPort(ctx, "6379/tcp")
	require.NoError(t, err)
	v.addr = net.JoinHostPort(host, port.Port())
}

// restart stops and starts the container: Valkey reloads its ACL file.
func (v *valkeyIT) restart(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	stop := 10 * time.Second
	require.NoError(t, v.c.Stop(ctx, &stop))
	require.NoError(t, v.c.Start(ctx))
	v.setAddr(t)
}

func selfSigned(t *testing.T) (certPEM, keyPEM []byte, pool *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames:  []string{"localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	kder, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	crt, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool = x509.NewCertPool()
	pool.AddCert(crt)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), pool
}

func (v *valkeyIT) admin(t *testing.T) *cache.Admin {
	t.Helper()
	a, err := cache.DialAddr(context.Background(), v.addr, v.tls, adminPwIT)
	require.NoError(t, err)
	t.Cleanup(a.Close)
	return a
}

// client connects as an access, the way an app would (TLS, user and
// password, no client-side caching).
func (v *valkeyIT) client(t *testing.T, user, pw string) (valkey.Client, error) {
	t.Helper()
	c, err := valkey.NewClient(valkey.ClientOption{
		InitAddress:       []string{v.addr},
		TLSConfig:         v.tls,
		Username:          user,
		Password:          pw,
		DisableCache:      true,
		ForceSingleClient: true,
		DisableRetry:      true,
	})
	if err == nil {
		t.Cleanup(c.Close)
	}
	return c, err
}

func do(ctx context.Context, c valkey.Client, args ...string) valkey.ValkeyResult {
	return c.Do(ctx, c.B().Arbitrary(args[0]).Args(args[1:]...).Build())
}

// accessUsers creates the accesses myapp and other, other with one key, and
// returns their clients.
func accessUsers(t *testing.T, v *valkeyIT) (a *cache.Admin, myapp, other valkey.Client) {
	t.Helper()
	ctx := context.Background()
	a = v.admin(t)
	require.NoError(t, a.CreateUser(ctx, "myapp", "myapp-pw"))
	require.NoError(t, a.CreateUser(ctx, "other", "other-pw"))
	var err error
	myapp, err = v.client(t, "myapp", "myapp-pw")
	require.NoError(t, err)
	other, err = v.client(t, "other", "other-pw")
	require.NoError(t, err)
	require.NoError(t, do(ctx, other, "SET", "other:a", "secret").Error())
	return a, myapp, other
}

// requireNoPerm checks an ACL refusal: NOPERM for a command, "ACL failure in
// script" for a key reached from inside a Lua script.
func requireNoPerm(t *testing.T, err error, cmd string) {
	t.Helper()
	require.Error(t, err, cmd)
	assert.Regexp(t, `^NOPERM |ACL failure in script: No permissions`, err.Error(), cmd)
}

func TestAccess_OwnKeys(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	_, myapp, _ := accessUsers(t, v)

	require.NoError(t, do(ctx, myapp, "SET", "myapp:a", "1").Error())
	got, err := do(ctx, myapp, "GET", "myapp:a").ToString()
	require.NoError(t, err)
	assert.Equal(t, "1", got)
	n, err := do(ctx, myapp, "INCR", "myapp:a").AsInt64()
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	require.NoError(t, do(ctx, myapp, "PEXPIRE", "myapp:a", "60000").Error())
	require.NoError(t, do(ctx, myapp, "EXPIRE", "myapp:a", "60").Error())

	res := myapp.DoMulti(ctx,
		myapp.B().Multi().Build(),
		myapp.B().Incr().Key("myapp:b").Build(),
		myapp.B().Pexpire().Key("myapp:b").Milliseconds(60000).Build(),
		myapp.B().Exec().Build(),
	)
	for _, r := range res {
		require.NoError(t, r.Error())
	}

	script := "return redis.call('INCR', KEYS[1])"
	n, err = do(ctx, myapp, "EVAL", script, "1", "myapp:c").AsInt64()
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	sha, err := do(ctx, myapp, "SCRIPT", "LOAD", script).ToString()
	require.NoError(t, err)
	n, err = do(ctx, myapp, "EVALSHA", sha, "1", "myapp:c").AsInt64()
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)

	// What a connection pool and rate-limiter-flexible also send.
	require.NoError(t, do(ctx, myapp, "PING").Error())
	require.NoError(t, do(ctx, myapp, "PTTL", "myapp:c").Error())
	require.NoError(t, do(ctx, myapp, "DEL", "myapp:c").Error())
}

func TestAccess_OtherKeys(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	_, myapp, _ := accessUsers(t, v)
	require.NoError(t, do(ctx, myapp, "SET", "myapp:a", "1").Error())

	for _, cmd := range [][]string{
		{"GET", "other:a"},
		{"EXISTS", "other:a"},
		{"DEL", "other:a"},
		{"RENAME", "myapp:a", "other:b"},
		{"EVAL", "return redis.call('GET', KEYS[1])", "1", "other:a"},
		{"EVAL", "return redis.call('GET','other:a')", "0"},
		{"SORT", "myapp:l", "BY", "other:*"},
		{"SORT", "myapp:l", "GET", "other:*"},
	} {
		requireNoPerm(t, do(ctx, myapp, cmd...).Error(), strings.Join(cmd, " "))
	}
}

func TestAccess_Denied(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a, myapp, _ := accessUsers(t, v)
	require.NoError(t, do(ctx, myapp, "SET", "myapp:a", "1").Error())

	// notRun: commands valkey-go cannot send on a plain connection, or that
	// would stop the server if the rule let them through. ACL DRYRUN checks
	// them without running them.
	notRun := map[string]bool{"SUBSCRIBE": true, "PSUBSCRIBE": true, "SSUBSCRIBE": true, "MONITOR": true, "SHUTDOWN": true}
	for _, cmd := range [][]string{
		{"KEYS", "*"},
		{"SCAN", "0"},
		{"RANDOMKEY"},
		{"DBSIZE"},
		{"SELECT", "0"},
		{"SWAPDB", "0", "0"},
		{"MOVE", "myapp:a", "0"},
		{"FLUSHDB"},
		{"FLUSHALL"},
		{"CONFIG", "GET", "*"},
		{"ACL", "LIST"},
		{"ACL", "WHOAMI"},
		{"DEBUG", "SLEEP", "0"},
		{"SCRIPT", "FLUSH"},
		{"SCRIPT", "KILL"},
		{"SCRIPT", "SHOW", "0123456789012345678901234567890123456789"},
		{"SCRIPT", "DEBUG", "YES"},
		{"SCRIPT", "DEBUG", "SYNC"},
		{"FUNCTION", "LIST"},
		{"FUNCTION", "FLUSH"},
		{"SUBSCRIBE", "x"},
		{"PSUBSCRIBE", "*"},
		{"SSUBSCRIBE", "x"},
		{"PUBLISH", "x", "y"},
		{"WAIT", "0", "0"},
		{"WAITAOF", "0", "0", "0"},
		{"OBJECT", "ENCODING", "myapp:a"},
		{"MIGRATE", "127.0.0.1", "1", "myapp:a", "0", "1"},
		{"INFO"},
		{"INFO", "keyspace"},
		{"CLIENT", "LIST"},
		{"CLIENT", "KILL", "USER", "other"},
		{"MONITOR"},
		{"SAVE"},
		{"BGSAVE"},
		{"SHUTDOWN"},
		{"MEMORY", "STATS"},
		{"SLOWLOG", "GET"},
		{"LATENCY", "LATEST"},
		{"CLIENT", "TRACKING", "ON", "BCAST"},
		{"CLIENT", "NO-EVICT", "ON"},
		{"CLIENT", "PAUSE", "1"},
		{"PUBSUB", "CHANNELS"},
		{"SPUBLISH", "x", "y"},
		{"SORT", "myapp:l"},
		{"CLUSTER", "GETKEYSINSLOT", "0", "10"},
	} {
		name := strings.Join(cmd, " ")
		dry, err := do(ctx, a.Client(), append([]string{"ACL", "DRYRUN", "myapp"}, cmd...)...).ToString()
		require.NoError(t, err, name)
		require.NotEqual(t, "OK", dry, name)
		if notRun[cmd[0]] {
			continue
		}
		err = do(ctx, myapp, cmd...).Error()
		if cmd[0] == "DEBUG" {
			// Valkey refuses DEBUG (enable-debug-command no) before the ACL.
			require.Error(t, err, name)
			continue
		}
		requireNoPerm(t, err, name)
	}

	// With databases 1 there is no other database to copy into.
	err := do(ctx, myapp, "COPY", "myapp:a", "myapp:b", "DB", "1").Error()
	require.Error(t, err)
	assert.Regexp(t, "NOPERM|DB index is out of range", err.Error())
}

// TestAccess_Connection: what clients send when they connect (valkey-go,
// ioredis, node-redis) goes through.
func TestAccess_Connection(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a, _, _ := accessUsers(t, v)
	for _, cmd := range [][]string{
		{"HELLO", "3", "AUTH", "myapp", "myapp-pw"},
		{"HELLO", "2"},
		{"AUTH", "myapp", "myapp-pw"},
		{"CLIENT", "SETINFO", "LIB-NAME", "ioredis"},
		{"CLIENT", "SETINFO", "LIB-VER", "5.0.0"},
		{"CLIENT", "SETNAME", "app"},
		{"CLIENT", "GETNAME"},
		{"CLIENT", "ID"},
		{"CLIENT", "INFO"},
		{"PING"},
		{"ECHO", "x"},
		{"RESET"},
		{"QUIT"},
	} {
		dry, err := do(ctx, a.Client(), append([]string{"ACL", "DRYRUN", "myapp"}, cmd...)...).ToString()
		require.NoError(t, err)
		assert.Equal(t, "OK", dry, strings.Join(cmd, " "))
	}
}

// TestAccess_NoKeyNamesFromTracking: a tracking client in BCAST mode
// would receive the invalidation of every changed key, other databases'
// included. The rule refuses CLIENT TRACKING, and no invalidation arrives.
func TestAccess_NoKeyNamesFromTracking(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	_, _, other := accessUsers(t, v)

	conn, err := tls.Dial("tcp", v.addr, v.tls)
	require.NoError(t, err)
	defer conn.Close()
	for _, args := range [][]string{
		{"HELLO", "3", "AUTH", "myapp", "myapp-pw"},
		{"CLIENT", "TRACKING", "ON", "BCAST"},
	} {
		req := fmt.Sprintf("*%d\r\n", len(args))
		for _, a := range args {
			req += fmt.Sprintf("$%d\r\n%s\r\n", len(a), a)
		}
		_, err := conn.Write([]byte(req))
		require.NoError(t, err)
	}
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, do(ctx, other, "SET", "other:secretname", "x").Error())
	time.Sleep(200 * time.Millisecond)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(500*time.Millisecond)))
	out, _ := io.ReadAll(conn)
	assert.Contains(t, string(out), "-NOPERM", "CLIENT TRACKING is refused")
	assert.NotContains(t, string(out), "invalidate")
	assert.NotContains(t, string(out), "other:secretname")
}

func TestResetPassword_OldFails(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a, myapp, _ := accessUsers(t, v)
	require.NoError(t, do(ctx, myapp, "SET", "myapp:a", "1").Error())

	require.NoError(t, a.ResetPassword(ctx, "myapp", "new-pw"))
	require.Error(t, do(ctx, myapp, "GET", "myapp:a").Error(), "the old connection is killed")
	_, err := v.client(t, "myapp", "myapp-pw")
	require.Error(t, err, "the old password fails")
	c, err := v.client(t, "myapp", "new-pw")
	require.NoError(t, err)
	got, err := do(ctx, c, "GET", "myapp:a").ToString()
	require.NoError(t, err)
	assert.Equal(t, "1", got, "keys survive a password reset")
	requireNoPerm(t, do(ctx, c, "GET", "other:a").Error(), "GET other:a after reset")
}

func TestUsers_HidesInternal(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.Empty(t, users)
	require.NoError(t, a.CreateUser(ctx, "myapp", "pw"))
	users, err = a.Users(ctx)
	require.NoError(t, err)
	assert.Equal(t, []cacheaccess.User{{Name: "myapp", On: true, Standard: true}}, users)
}

func TestReservedNames(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	for _, name := range []string{"default", "basalith-admin", "basalith", "Bad", "a:b", "x*"} {
		require.Error(t, a.CreateUser(ctx, name, "pw"), name)
		require.Error(t, a.ResetPassword(ctx, name, "pw"), name)
	}
	// The steps of a delete take hand-made names too, never the users of
	// Valkey and Basalith.
	for _, name := range []string{"default", "basalith-admin", "basalith", ""} {
		require.Error(t, a.DisableUser(ctx, name), name)
		require.Error(t, a.DeleteKeys(ctx, name), name)
		require.Error(t, a.RemoveUser(ctx, name), name)
	}
	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.Empty(t, users)
	require.NoError(t, a.CheckSafe(ctx), "basalith-admin is still there")
	// The default user is still off: no login without a user name.
	_, err = v.client(t, "", "pw")
	require.Error(t, err)
}

func TestCheckSafe(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	require.NoError(t, a.CheckSafe(ctx))

	require.NoError(t, do(ctx, a.Client(), "CONFIG", "SET", "maxmemory", "0").Error())
	err := a.CheckSafe(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "maxmemory")
	assert.False(t, cache.IsACLProblem(err), "Repair does not fix maxmemory")
	require.NoError(t, do(ctx, a.Client(), "CONFIG", "SET", "maxmemory", "64mb").Error())

	require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", "default", "on", "nopass").Error())
	err = a.CheckSafe(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "default")
	assert.True(t, cache.IsACLProblem(err))
	require.NoError(t, do(ctx, a.Client(), "ACL", "SETUSER", "default", "off").Error())

	require.NoError(t, do(ctx, a.Client(), "CONFIG", "SET", "port", "6380").Error())
	err = a.CheckSafe(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "port")
	require.NoError(t, do(ctx, a.Client(), "CONFIG", "SET", "port", "0").Error())
	require.NoError(t, a.CheckSafe(ctx))
}

func TestInfo(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a, myapp, _ := accessUsers(t, v)
	require.NoError(t, do(ctx, myapp, "SET", "myapp:a", "1").Error())
	_, err := v.client(t, "myapp", "wrong")
	require.Error(t, err)

	info, err := a.Info(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(2), info.Keys)
	assert.Equal(t, int64(64<<20), info.MaxMemory)
	assert.Positive(t, info.UsedMemory)
	assert.GreaterOrEqual(t, info.Clients, 3)
	assert.GreaterOrEqual(t, info.AuthFailures, int64(1))
	assert.Equal(t, int64(0), info.EvictedKeys)
}

func TestRepair_DefaultOn(t *testing.T) {
	// An ACL file with the admin but the default user left on.
	// Protected mode off: see TestRepairBootstrap_NoAdmin.
	v := startValkeyACL(t, "user basalith-admin on #"+cache.HashPassword(adminPwIT)+" ~* &* +@all\n", "protected-mode no")
	ctx := context.Background()
	a := v.admin(t)
	require.Error(t, a.CheckSafe(ctx))
	require.NoError(t, a.CreateUser(ctx, "myapp", "myapp-pw"))

	require.NoError(t, a.Repair(ctx, adminPwIT))
	require.NoError(t, a.CheckSafe(ctx))
	users, err := a.Users(ctx)
	require.NoError(t, err)
	assert.Equal(t, []cacheaccess.User{{Name: "myapp", On: true, Standard: true}}, users, "an access survives the repair")
}

func TestRepairBootstrap_NoAdmin(t *testing.T) {
	// No ACL file content: default on without password, no admin.
	// Protected mode would refuse a passwordless default user over TCP; it
	// never applies to the Unix socket the installer uses.
	v := startValkeyACL(t, "", "protected-mode no")
	ctx := context.Background()
	_, err := cache.DialAddr(ctx, v.addr, v.tls, adminPwIT)
	require.Error(t, err)

	require.NoError(t, cache.RepairBootstrapAddr(ctx, v.addr, v.tls, adminPwIT))
	a := v.admin(t)
	require.NoError(t, a.CheckSafe(ctx))
	// Default is off now: a second bootstrap is refused.
	require.Error(t, cache.RepairBootstrapAddr(ctx, v.addr, v.tls, adminPwIT))
}

// busyValkey starts Valkey with the production busy-reply-threshold, has
// myapp run script in the background, and waits until the admin gets BUSY.
// done receives the end of the script's call.
func busyValkey(t *testing.T, script string) (a *cache.Admin, done <-chan error, v *valkeyIT) {
	t.Helper()
	v = startValkeyACL(t, "user default off\nuser basalith-admin on #"+cache.HashPassword(adminPwIT)+" ~* &* +@all\n", "busy-reply-threshold 1000")
	ctx := context.Background()
	a, myapp, _ := accessUsers(t, v)
	ch := make(chan error, 1)
	go func() { ch <- do(ctx, myapp, "EVAL", script, "1", "myapp:w").Error() }()
	require.Eventually(t, func() bool {
		_, err := a.Info(ctx)
		return cache.IsBusy(err)
	}, 10*time.Second, 200*time.Millisecond, "the admin gets BUSY once the script passes 1 s")
	return a, ch, v
}

func TestWatchdog_KillScript(t *testing.T) {
	a, done, _ := busyValkey(t, "while true do end")
	ctx := context.Background()
	require.NoError(t, a.KillScript(ctx))
	select {
	case err := <-done:
		require.Error(t, err, "the looping script is stopped")
	case <-time.After(5 * time.Second):
		t.Fatal("the script still runs")
	}
	_, err := a.Info(ctx)
	require.NoError(t, err, "Valkey answers again")
	assert.ErrorIs(t, a.KillScript(ctx), cache.ErrNotBusy)
}

func TestWatchdog_UnkillableShutsDown(t *testing.T) {
	a, _, v := busyValkey(t, "redis.call('SET', KEYS[1], 'x') while true do end")
	ctx := context.Background()
	require.ErrorIs(t, a.KillScript(ctx), cache.ErrUnkillable)
	require.NoError(t, a.ShutdownNoSave(ctx))
	// No restart policy in the test: Valkey stays down.
	require.Eventually(t, func() bool {
		b, err := cache.DialAddr(ctx, v.addr, v.tls, adminPwIT)
		if err == nil {
			b.Close()
		}
		return err != nil
	}, 10*time.Second, 200*time.Millisecond, "Valkey stopped")
}

// A fresh connection of the watchdog works while a script blocks Valkey:
// AUTH is accepted, PING answers BUSY, and SCRIPT KILL gets through.
func TestWatchdog_FreshDialDuringBusy(t *testing.T) {
	_, done, v := busyValkey(t, "while true do end")
	ctx := context.Background()
	_, err := cache.DialAddr(ctx, v.addr, v.tls, adminPwIT)
	require.True(t, cache.IsBusy(err), "a plain dial is refused under BUSY: %v", err)

	g, err := cache.DialGuardAddr(ctx, v.addr, v.tls, adminPwIT)
	require.NoError(t, err)
	t.Cleanup(g.Close)
	require.True(t, cache.IsBusy(g.Ping(ctx)))
	require.NoError(t, g.KillScript(ctx))
	select {
	case err := <-done:
		require.Error(t, err, "the looping script is stopped")
	case <-time.After(5 * time.Second):
		t.Fatal("the script still runs")
	}
	require.NoError(t, g.Ping(ctx))
}

// A wrong password is still refused by the watchdog's dial.
func TestWatchdog_DialGuardWrongPassword(t *testing.T) {
	v := startValkey(t)
	_, err := cache.DialGuardAddr(context.Background(), v.addr, v.tls, "wrong")
	require.Error(t, err)
}

// SHUTDOWN NOSAVE sent on a connection that never reached Valkey is not a
// restart.
func TestWatchdog_ShutdownOnClosedConnection(t *testing.T) {
	v := startValkey(t)
	a, err := cache.DialAddr(context.Background(), v.addr, v.tls, adminPwIT)
	require.NoError(t, err)
	a.Close()
	require.Error(t, a.ShutdownNoSave(context.Background()))
	_, err = v.admin(t).Info(context.Background())
	require.NoError(t, err, "Valkey still runs")
}

// Once ACL SETUSER went through, a failure after it says so
// (cacheaccess.ErrUserSet): the new password works already.
func TestCreateUser_PartialSaysUserSet(t *testing.T) {
	v := startValkey(t)
	a := v.admin(t)
	ctx := context.Background()
	require.NoError(t, a.CreateUser(ctx, "myapp", "old-pw"))
	cache.FailAfterSetUser(t, errors.New("ERR Error saving ACL file"))

	err := a.ResetPassword(ctx, "myapp", "new-pw")
	require.ErrorIs(t, err, cacheaccess.ErrUserSet)
	require.NotErrorIs(t, err, cacheaccess.ErrClientsKept, "the save failed, not CLIENT KILL")
	c, err := v.client(t, "myapp", "new-pw")
	require.NoError(t, err)
	require.NoError(t, do(ctx, c, "SET", "myapp:k", "v").Error(), "the new password works")

	require.ErrorIs(t, a.CreateUser(ctx, "other", "pw"), cacheaccess.ErrUserSet)
}

// CLIENT KILL failing after a new password: ErrUserSet and ErrClientsKept,
// and the new password works.
func TestResetPassword_ClientsKept(t *testing.T) {
	v := startValkey(t)
	a := v.admin(t)
	ctx := context.Background()
	require.NoError(t, a.CreateUser(ctx, "myapp", "old-pw"))
	cache.FailKillClients(t, errors.New("ERR client kill failed"))

	err := a.ResetPassword(ctx, "myapp", "new-pw")
	require.ErrorIs(t, err, cacheaccess.ErrUserSet)
	require.ErrorIs(t, err, cacheaccess.ErrClientsKept)
	_, err = v.client(t, "myapp", "new-pw")
	require.NoError(t, err, "the new password works")
}

// RefusedLogins returns each refused login once, with the address it came
// from, and the accesses of the same moment. What a client is refused after
// its login (NOPERM) is not a refused login.
func TestRefusedLogins(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a, myapp, _ := accessUsers(t, v)
	_, _, err := a.RefusedLogins(ctx)
	require.NoError(t, err)
	before, err := a.Info(ctx)
	require.NoError(t, err)

	trap := "x\ncache login refused: client=6.6.6.6 addr=6.6.6.6:1"
	for _, user := range []string{"default", "nobody", "basalith-admin", "myapp", trap} {
		_, err := v.client(t, user, "wrong")
		require.Error(t, err, user)
	}
	requireNoPerm(t, do(ctx, myapp, "KEYS", "*").Error(), "KEYS")

	accesses, refused, err := a.RefusedLogins(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"myapp", "other"}, accesses)
	var users []string
	for _, r := range refused {
		users = append(users, r.User)
		assert.True(t, r.Client.IsValid(), r.User)
		assert.NotEqual(t, "6.6.6.6", r.Client.String(), "the address never comes from the name")
	}
	assert.ElementsMatch(t, []string{"default", "nobody", "basalith-admin", "myapp", trap}, users)

	_, refused, err = a.RefusedLogins(ctx)
	require.NoError(t, err)
	assert.Empty(t, refused, "each refused login is returned once")

	// The alert and the Cache page count from INFO: reading the log changes
	// nothing there.
	after, err := a.Info(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, after.AuthFailures-before.AuthFailures, int64(5))
}

// More refusals than the 10 entries ACL LOG returns by default.
func TestRefusedLogins_All(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a := v.admin(t)
	_, _, err := a.RefusedLogins(ctx)
	require.NoError(t, err)
	for i := range 25 {
		_, err := v.client(t, fmt.Sprintf("user%d", i), "wrong")
		require.Error(t, err)
	}
	accesses, refused, err := a.RefusedLogins(ctx)
	require.NoError(t, err)
	assert.Empty(t, accesses)
	assert.Len(t, refused, 25)
}

// What the installer asks of a running Valkey to keep its keys: settings
// applied without a restart, writes that wait while the reads go on.
func TestLive(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a, myapp, _ := accessUsers(t, v)
	require.NoError(t, a.SetConfig(ctx, "maxclients", "321"))
	got, err := a.Setting(ctx, "maxclients")
	require.NoError(t, err)
	assert.Equal(t, "321", got)
	require.Error(t, a.SetConfig(ctx, "maxclients", "none"))

	before, _, err := a.Size(ctx)
	require.NoError(t, err)
	require.NoError(t, do(ctx, myapp, "SET", "myapp:a", "1").Error())
	keys, mem, err := a.Size(ctx)
	require.NoError(t, err)
	assert.Equal(t, before+1, keys)
	assert.Positive(t, mem)

	require.NoError(t, a.PauseWrites(ctx, 20*time.Second))
	written := make(chan error, 1)
	go func() { written <- do(ctx, myapp, "SET", "myapp:b", "1").Error() }()
	other, err := v.client(t, cache.AdminUser, adminPwIT)
	require.NoError(t, err)
	require.NoError(t, do(ctx, other, "GET", "myapp:a").Error(), "the reads go on")
	select {
	case err := <-written:
		t.Fatalf("written during the pause (%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, a.ResumeWrites(ctx))
	require.NoError(t, <-written)
}

// Valkey loads a file of keys when it starts: no access may write one.
func TestAccess_CannotSaveToDisk(t *testing.T) {
	v := startValkey(t)
	_, myapp, _ := accessUsers(t, v)
	for _, cmd := range [][]string{{"SAVE"}, {"BGSAVE"}, {"SHUTDOWN", "SAVE"}, {"CONFIG", "SET", "save", "1 1"}, {"SYNC"}, {"PSYNC", "?", "-1"}} {
		requireNoPerm(t, do(context.Background(), myapp, cmd...).Error(), strings.Join(cmd, " "))
	}
}
