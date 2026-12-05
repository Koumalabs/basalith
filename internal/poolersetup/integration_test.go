package poolersetup_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/exec"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/testenv"
)

// testenv passwords (not exported): the test knows them from the admin DSN.
const (
	adminPwIT = "pooler-admin-test-password"
	roleName  = "tls_app"
	rolePw    = "app-test-password"
	// explorerIT: explorer role of a project foo (engine.ExplorerRole).
	explorerIT   = "basalith_x_foo"
	explorerPwIT = "explorer-test-password"
)

type pki struct {
	caPEM []byte
	ca    *x509.Certificate
	key   *ecdsa.PrivateKey
}

func newCA(t *testing.T) *pki {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Basalith test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	ca, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &pki{caPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), ca: ca, key: key}
}

// issue writes fullchain.pem and privkey.pem (by renaming, like acme.Install)
// for localhost, 127.0.0.1 and ::1, with this serial number.
func (p *pki) issue(t *testing.T, dir string, serial int64) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, p.ca, &key.PublicKey, p.key)
	require.NoError(t, err)
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	chain := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), p.caPEM...)
	put := func(name string, data []byte) {
		tmp := filepath.Join(dir, "."+name+".tmp")
		require.NoError(t, os.WriteFile(tmp, data, 0o644))
		require.NoError(t, os.Chmod(tmp, 0o644)) // readable by uid 1001 of the container
		require.NoError(t, os.Rename(tmp, filepath.Join(dir, name)))
	}
	put("privkey.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}))
	put("fullchain.pem", chain)
}

type tlsStack struct {
	*testenv.Stack
	pki    *pki
	tlsDir string
	caFile string
	ctx    context.Context
}

func startTLS(t *testing.T) *tlsStack {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	tlsDir := t.TempDir()
	p := newCA(t)
	p.issue(t, tlsDir, 100)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caFile, p.caPEM, 0o644))

	s := testenv.StartStackWith(t, testenv.Options{TLSDir: tlsDir})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)

	pool, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, engine.Bootstrap(ctx, pool, engine.Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
	_, err = pool.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s'", roleName, rolePw))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "CREATE DATABASE tls_app OWNER "+roleName)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "CREATE ROLE "+explorerIT+" LOGIN NOINHERIT PASSWORD '"+explorerPwIT+"'")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "GRANT CONNECT ON DATABASE tls_app TO "+explorerIT)
	require.NoError(t, err)
	return &tlsStack{Stack: s, pki: p, tlsDir: tlsDir, caFile: caFile, ctx: ctx}
}

func (s *tlsStack) dsn(user, pw, db, sslmode string) string {
	q := "sslmode=" + sslmode
	if sslmode == "verify-full" {
		q += "&sslrootcert=" + url.QueryEscape(s.caFile)
	}
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?%s", user, url.QueryEscape(pw), s.PoolerHost, s.PoolerPort, db, q)
}

func (s *tlsStack) ping(dsn string) error { return s.query(dsn, "SELECT 1") }

// query connects then runs sql ("SHOW VERSION" for the console, which
// refuses SELECT); the error of a refused connection comes from the connection.
func (s *tlsStack) query(dsn, sql string) error {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return err
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.ConnectTimeout = 10 * time.Second
	c, err := pgx.ConnectConfig(s.ctx, cfg)
	if err != nil {
		return err
	}
	defer c.Close(s.ctx)
	var out any
	return c.QueryRow(s.ctx, sql).Scan(&out)
}

// sidecar runs postgres:18.7 in the pooler network: 127.0.0.1 there designates
// PgBouncer, the only address from which hba.conf accepts the administration console.
func (s *tlsStack) sidecar(t *testing.T) testcontainers.Container {
	t.Helper()
	c, err := testcontainers.GenericContainer(s.ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: "postgres:18.7",
			Cmd:   []string{"sleep", "infinity"},
			Env:   map[string]string{"PGPASSWORD": adminPwIT},
			HostConfigModifier: func(hc *container.HostConfig) {
				hc.NetworkMode = container.NetworkMode("container:" + s.PoolerContainerID)
				init := true // PID 1 relays SIGTERM: immediate stop
				hc.Init = &init
			},
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, c)
	require.NoError(t, err)
	return c
}

func admin(t *testing.T, s *tlsStack, c testcontainers.Container, sql string) (int, string) {
	t.Helper()
	code, r, err := c.Exec(s.ctx, []string{"psql", "-h", "127.0.0.1", "-p", fmt.Sprint(s.PoolerInternalPort),
		"-U", "pgbouncer_admin", "-d", "pgbouncer", "-tAc", sql}, exec.Multiplexed())
	require.NoError(t, err)
	out, _ := io.ReadAll(r)
	return code, strings.TrimSpace(string(out))
}

func superPassword(t *testing.T, s *tlsStack) string {
	t.Helper()
	u, err := url.Parse(s.AdminDSN)
	require.NoError(t, err)
	pw, ok := u.User.Password()
	require.True(t, ok)
	return pw
}

func (s *tlsStack) addr() string { return net.JoinHostPort(s.PoolerHost, fmt.Sprint(s.PoolerPort)) }

// startTLSHandshake speaks the Postgres protocol: SSLRequest (8 bytes,
// 0x04d2162f), answer "S", then TLS handshake with cfg.
func (s *tlsStack) startTLSHandshake(cfg *tls.Config) (*tls.Conn, error) {
	raw, err := net.DialTimeout("tcp", s.addr(), 10*time.Second)
	if err != nil {
		return nil, err
	}
	_ = raw.SetDeadline(time.Now().Add(15 * time.Second))
	req := make([]byte, 8)
	binary.BigEndian.PutUint32(req[0:], 8)
	binary.BigEndian.PutUint32(req[4:], 0x04d2162f)
	if _, err := raw.Write(req); err != nil {
		raw.Close()
		return nil, err
	}
	b := make([]byte, 1)
	if _, err := io.ReadFull(raw, b); err != nil || b[0] != 'S' {
		raw.Close()
		return nil, fmt.Errorf("answer to SSLRequest: %q, %v", b, err)
	}
	c := tls.Client(raw, cfg)
	if err := c.Handshake(); err != nil {
		raw.Close()
		return nil, err
	}
	return c, nil
}

func TestPooler_TLS(t *testing.T) {
	s := startTLS(t)
	roots := x509.NewCertPool()
	roots.AddCert(s.pki.ca)

	t.Run("project in verify-full", func(t *testing.T) {
		require.NoError(t, s.ping(s.dsn(roleName, rolePw, "tls_app", "verify-full")))
	})

	t.Run("sslmode=disable refused", func(t *testing.T) {
		require.NoError(t, s.ping(s.dsn(roleName, rolePw, "tls_app", "require")), "control: same credentials over TLS")
		err := s.ping(s.dsn(roleName, rolePw, "tls_app", "disable"))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), rolePw)
		// No hba line matches a connection without TLS.
		assert.Contains(t, err.Error(), "no authentication method is found")
		assert.Contains(t, err.Error(), "SQLSTATE 08P01")
	})

	t.Run("console refused from the host, even over TLS", func(t *testing.T) {
		for _, mode := range []string{"disable", "require", "verify-full"} {
			err := s.query(s.dsn("pgbouncer_admin", adminPwIT, "pgbouncer", mode), "SHOW VERSION")
			require.Error(t, err, mode)
			t.Logf("console from the host (%s): %v", mode, err)
		}
	})

	t.Run("console accepted from 127.0.0.1 of the container", func(t *testing.T) {
		sc := s.sidecar(t)
		code, out := admin(t, s, sc, "SHOW VERSION")
		require.Equal(t, 0, code, out)
		assert.Contains(t, out, "PgBouncer")
		// Another role does not get through the console, even locally.
		code, _ = func() (int, string) {
			c, r, err := sc.Exec(s.ctx, []string{"psql", "-h", "127.0.0.1", "-p", fmt.Sprint(s.PoolerInternalPort),
				"-U", roleName, "-d", "pgbouncer", "-tAc", "SHOW VERSION"}, exec.Multiplexed(), exec.WithEnv([]string{"PGPASSWORD=" + rolePw}))
			require.NoError(t, err)
			b, _ := io.ReadAll(r)
			return c, string(b)
		}()
		assert.NotEqual(t, 0, code)
	})

	t.Run("superuser refused", func(t *testing.T) {
		for _, db := range []string{"postgres", "tls_app"} {
			err := s.ping(s.dsn("postgres", superPassword(t, s), db, "verify-full"))
			require.Error(t, err, db)
			assert.NotContains(t, err.Error(), superPassword(t, s))
			// Refused because get_auth does not know it, not because the
			// password would be wrong.
			assert.Contains(t, err.Error(), "no such user", db)
			assert.NotContains(t, err.Error(), "password authentication failed", db)
		}
	})

	t.Run("internal roles refused remotely, even over TLS", func(t *testing.T) {
		// Control: the pgbouncer_auth password is right, directly on Postgres.
		u, err := url.Parse(s.AdminDSN)
		require.NoError(t, err)
		u.User = url.UserPassword("pgbouncer_auth", s.AuthPassword)
		require.NoError(t, s.ping(u.String()), "control: password of pgbouncer_auth")

		err = s.ping(s.dsn("pgbouncer_auth", s.AuthPassword, "postgres", "verify-full"))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), s.AuthPassword)
		assert.NotContains(t, err.Error(), "password authentication failed")
		t.Logf("pgbouncer_auth over TLS: %v", err)

		err = s.ping(s.dsn("pgbouncer_admin", adminPwIT, "postgres", "verify-full"))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "password authentication failed")
		t.Logf("pgbouncer_admin over TLS on postgres: %v", err)

		// Role of a project's explorer: live control on Postgres,
		// then refusal by PgBouncer (get_auth rules out the basalith_ prefix),
		// even over TLS and towards the database that is open to it.
		u.User = url.UserPassword(explorerIT, explorerPwIT)
		u.Path = "/tls_app"
		require.NoError(t, s.ping(u.String()), "control: password of "+explorerIT)
		err = s.ping(s.dsn(explorerIT, explorerPwIT, "tls_app", "verify-full"))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), explorerPwIT)
		assert.NotContains(t, err.Error(), "password authentication failed")
		assert.Contains(t, err.Error(), "no such user", "get_auth must rule it out")
		t.Logf("%s over TLS: %v", explorerIT, err)

		// basalith_explorer (global role of a previous version, which
		// the bootstrap deletes): even if get_auth returned it (regression
		// simulated here), its hba.conf line refuses it.
		admin, err := pgx.Connect(s.ctx, s.AdminDSN)
		require.NoError(t, err)
		defer admin.Close(s.ctx)
		for _, q := range []string{
			`CREATE ROLE basalith_explorer LOGIN PASSWORD '` + explorerPwIT + `'`,
			`GRANT CONNECT ON DATABASE tls_app TO basalith_explorer`,
			`CREATE OR REPLACE FUNCTION pgbouncer.get_auth(p_usename text)
RETURNS TABLE(usename name, passwd text)
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog AS
$$ SELECT rolname, rolpassword FROM pg_authid WHERE rolname = p_usename $$`,
		} {
			_, err = admin.Exec(s.ctx, q)
			require.NoError(t, err, q)
		}
		err = s.ping(s.dsn("basalith_explorer", explorerPwIT, "tls_app", "verify-full"))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), explorerPwIT)
		assert.Contains(t, err.Error(), "login rejected", "hba.conf must refuse it")
	})

	t.Run("TLS 1.1 refused, TLS 1.2 accepted", func(t *testing.T) {
		good, err := s.startTLSHandshake(&tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS12})
		require.NoError(t, err, "control: TLS 1.2")
		assert.GreaterOrEqual(t, good.ConnectionState().Version, uint16(tls.VersionTLS12))
		good.Close()

		_, err = s.startTLSHandshake(&tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11})
		require.Error(t, err)
		// A refusal coming from the server, not from a local client setting.
		assert.Contains(t, err.Error(), "remote error", "TLS alert from the server expected: %v", err)
		t.Logf("TLS 1.1: %v", err)
	})

	t.Run("RELOAD serves the new certificate", func(t *testing.T) {
		serial := func() int64 {
			c, err := s.startTLSHandshake(&tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS12})
			require.NoError(t, err)
			defer c.Close()
			return c.ConnectionState().PeerCertificates[0].SerialNumber.Int64()
		}
		require.EqualValues(t, 100, serial())
		s.pki.issue(t, s.tlsDir, 200)
		sc := s.sidecar(t)
		// Docker Desktop propagates host writes with a slight delay.
		require.Eventually(t, func() bool {
			if code, _ := admin(t, s, sc, "RELOAD"); code != 0 {
				return false
			}
			return serial() == 200
		}, 20*time.Second, 500*time.Millisecond, "new chain not served after RELOAD")
	})
}

// TestReload_Console checks Reload against the real console (stack without TLS,
// auth_type scram: the console is reachable from the host there).
func TestReload_Console(t *testing.T) {
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, poolersetup.Reload(ctx, s.PoolerAdminDSN))

	bad := strings.Replace(s.PoolerAdminDSN, "pooler-admin-test-password", "wrong-password-secret", 1)
	err := poolersetup.Reload(ctx, bad)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "wrong-password-secret")
}

// consoleRelay returns a DSN of the administration console reachable from
// the host: each connection goes through bash in the sc container, which shares
// the PgBouncer network. The console therefore sees 127.0.0.1, as in production
// (host network), and poolersetup.Reload connects to it as is.
func (s *tlsStack) consoleRelay(t *testing.T, sc testcontainers.Container) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	script := fmt.Sprintf("exec 3<>/dev/tcp/127.0.0.1/%d; cat <&3 & cat >&3", s.PoolerInternalPort)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				cmd := osexec.CommandContext(s.ctx, "docker", "exec", "-i", sc.GetContainerID(), "bash", "-c", script)
				cmd.Stdin, cmd.Stdout = c, c
				cmd.WaitDelay = time.Second
				_ = cmd.Run()
			}()
		}
	}()
	return fmt.Sprintf("postgres://pgbouncer_admin:%s@%s/pgbouncer?sslmode=disable", adminPwIT, ln.Addr())
}

// The provided certificate is replaced then reloaded (poolersetup.Reload, like
// "basalith cert reload") while an app queries the pooler continuously:
// its TLS connection sees no error, and a new connection gets the
// new certificate.
func TestReload_ProvidedCertNoDisconnect(t *testing.T) {
	s := startTLS(t)
	roots := x509.NewCertPool()
	roots.AddCert(s.pki.ca)
	serial := func() int64 {
		c, err := s.startTLSHandshake(&tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS12})
		require.NoError(t, err)
		defer c.Close()
		return c.ConnectionState().PeerCertificates[0].SerialNumber.Int64()
	}
	require.EqualValues(t, 100, serial())
	dsn := s.consoleRelay(t, s.sidecar(t))
	require.NoError(t, poolersetup.Reload(s.ctx, dsn), "control: the console answers through the relay")

	cfg, err := pgx.ParseConfig(s.dsn(roleName, rolePw, "tls_app", "verify-full"))
	require.NoError(t, err)
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	app, err := pgx.ConnectConfig(s.ctx, cfg)
	require.NoError(t, err)
	defer app.Close(s.ctx)

	var (
		mu      sync.Mutex
		queries int
		errs    []error
	)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			var one int
			err := app.QueryRow(s.ctx, "SELECT 1").Scan(&one)
			mu.Lock()
			queries++
			if err != nil {
				errs = append(errs, err)
			}
			mu.Unlock()
		}
	}()

	time.Sleep(300 * time.Millisecond)
	s.pki.issue(t, s.tlsDir, 300)
	// Docker Desktop propagates host writes with a slight delay.
	require.Eventually(t, func() bool {
		if err := poolersetup.Reload(s.ctx, dsn); err != nil {
			t.Logf("RELOAD: %v", err)
			return false
		}
		return serial() == 300
	}, 20*time.Second, 500*time.Millisecond, "new certificate not served after RELOAD")
	time.Sleep(500 * time.Millisecond)
	close(stop)
	<-done

	mu.Lock()
	defer mu.Unlock()
	assert.Empty(t, errs, "the open connection must see no error")
	assert.Greater(t, queries, 10, "the connection did query during the reload")
	require.NoError(t, s.ping(s.dsn(roleName, rolePw, "tls_app", "verify-full")), "a new connection gets through")
}

func TestApplySettings_Reload(t *testing.T) {
	s := startTLS(t)
	require.NotEmpty(t, s.PoolerConfDir)

	// A client connected before: it must survive the RELOAD.
	cfg, err := pgx.ParseConfig(s.dsn(roleName, rolePw, "tls_app", "require"))
	require.NoError(t, err)
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	before, err := pgx.ConnectConfig(s.ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = before.Close(context.Background()) })
	var one int
	require.NoError(t, before.QueryRow(s.ctx, "SELECT 1").Scan(&one))

	dsn := s.consoleRelay(t, s.sidecar(t))
	f := system.Files{Root: s.PoolerConfDir}
	want := poolersetup.PoolSettings{Mode: "session", MaxClientConn: 500, DefaultPoolSize: 7, ReservePoolSize: 2}
	require.NoError(t, poolersetup.ApplySettings(s.ctx, f, "/pgbouncer.ini", dsn, want))

	got, err := poolersetup.ShowConfig(s.ctx, dsn)
	require.NoError(t, err)
	assert.Equal(t, "session", got["pool_mode"])
	assert.Equal(t, "500", got["max_client_conn"])
	assert.Equal(t, "7", got["default_pool_size"])
	assert.Equal(t, "2", got["reserve_pool_size"])

	require.NoError(t, before.QueryRow(s.ctx, "SELECT 1").Scan(&one), "the client connected before still answers")
	assert.Equal(t, 1, one)
	require.NoError(t, s.ping(s.dsn(roleName, rolePw, "tls_app", "require")), "a new connection gets through")

	ini, err := poolersetup.ReadIni(filepath.Join(s.PoolerConfDir, "pgbouncer.ini"))
	require.NoError(t, err)
	assert.Equal(t, 500, ini.MaxClientConn)
}
