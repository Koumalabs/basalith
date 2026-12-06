package cachesetup_test

import (
	"bufio"

	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
)

const reloadAdminPw = "valkey-admin-reload-test-password"

// IDs of the container as on a server: basalith-valkey, the basalith group
// (the socket's), the basalith-pgbouncer group (the key's).
const (
	valkeyUID = 999
	valkeyGID = 1000
	keyGID    = 1001
)

// TestReload_NewCertServed runs the real container with the arguments of
// RunArgs (only the network, the log driver and the sources of the mounts
// change), then, from a second container that shares the socket folder:
// dials the Unix socket as a member of the basalith group (and is refused
// without it), and runs cachesetup.Reload. A client connected before the
// reload still answers; a new handshake gets the new certificate.
func TestReload_NewCertServed(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker absent")
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker unreachable")
	}
	name := fmt.Sprintf("basalith-valkey-reload-test-%d", time.Now().UnixNano())

	dir := t.TempDir()
	confDir, tlsDir, binDir := filepath.Join(dir, "conf"), filepath.Join(dir, "tls"), filepath.Join(dir, "bin")
	for _, d := range []string{dir, confDir, tlsDir, binDir} {
		require.NoError(t, os.MkdirAll(d, 0o755))
		require.NoError(t, os.Chmod(d, 0o755))
	}
	cert1, key1, pool1 := serialCert(t, 1)
	writeCert(t, tlsDir, cert1, key1)
	conf := cachesetup.Config{Port: 6380, MaxMemory: 64 << 20, MaxClients: 100,
		CertFile: cachesetup.CertFile, KeyFile: cachesetup.KeyFile}.Conf()
	require.NoError(t, os.WriteFile(filepath.Join(confDir, filepath.Base(cachesetup.ConfPath)), conf, 0o644))

	// The helper runs inside a container: Linux, the architecture of the daemon.
	arch := strings.TrimSpace(dockerOut(t, "version", "-f", "{{.Server.Arch}}"))
	build := exec.Command("go", "build", "-o", filepath.Join(binDir, "reloadcheck"), "./testdata/reloadcheck")
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
	outb, err := build.CombinedOutput()
	require.NoError(t, err, string(outb))

	aclVol, sockVol := name+"-acl", name+"-sock"
	for _, v := range []string{aclVol, sockVol} {
		dockerOut(t, "volume", "create", v)
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", name).Run()
		_ = exec.Command("docker", "volume", "rm", "-f", aclVol, sockVol).Run()
	})
	// The folders as tmpfiles and Ensure leave them.
	dockerOut(t, "run", "--rm", "-e", "ACL="+string(cachesetup.InitialACL(reloadAdminPw)),
		"-v", aclVol+":"+cachesetup.ACLDir, "-v", sockVol+":"+cachesetup.SocketDir,
		"--entrypoint", "sh", cachesetup.Image, "-c",
		fmt.Sprintf(`printf '%%s' "$ACL" > %[1]s && chown %[3]d:%[4]d %[2]s %[5]s %[1]s && chmod 700 %[2]s && chmod 600 %[1]s && chmod 750 %[5]s`,
			cachesetup.ACLFile, cachesetup.ACLDir, valkeyUID, valkeyGID, cachesetup.SocketDir))

	sources := map[string]string{
		cachesetup.ConfDir: confDir, cachesetup.TLSDir: tlsDir,
		cachesetup.ACLDir: aclVol, cachesetup.SocketDir: sockVol,
	}
	var args []string
	run := cachesetup.RunArgs(valkeyUID, valkeyGID, keyGID)
	for i := 0; i < len(run); i++ {
		switch a := run[i]; {
		case a == "--name":
			args = append(args, a, name)
			i++
		case a == "--network":
			args = append(args, "-p", "127.0.0.1::6380")
			i++
		case a == "--log-driver":
			args = append(args, a, "json-file")
			i++
		case a == "-v":
			target, rest, _ := strings.Cut(run[i+1], ":")
			src, ok := sources[target]
			require.True(t, ok, "unexpected mount %s", run[i+1])
			args = append(args, a, src+":"+rest)
			i++
		default:
			args = append(args, a)
		}
	}
	dockerOut(t, args...)

	helper := func(user string, mode string) (string, error) {
		out, err := exec.Command("docker", "run", "--rm", "--user", user,
			"-e", "VALKEY_ADMIN_PASSWORD="+reloadAdminPw,
			"-v", sockVol+":"+cachesetup.SocketDir, "-v", binDir+":/check:ro",
			"--entrypoint", "/check/reloadcheck", cachesetup.Image, mode).CombinedOutput()
		return string(out), err
	}
	member := fmt.Sprintf("1234:%d", valkeyGID)
	deadline := time.Now().Add(60 * time.Second)
	for {
		out, err := helper(member, "ping")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
			t.Fatalf("Valkey never answered on its socket: %s\n%s", out, logs)
		}
		time.Sleep(500 * time.Millisecond)
	}
	out, err := helper("1234:1234", "ping")
	require.Error(t, err, "a process outside the basalith group must not reach the socket")
	assert.Contains(t, strings.ToLower(out), "permission denied")

	addr := strings.TrimSpace(strings.Split(dockerOut(t, "port", name, "6380/tcp"), "\n")[0])
	old := tlsConn(t, addr, pool1)
	assert.Equal(t, int64(1), old.ConnectionState().PeerCertificates[0].SerialNumber.Int64())
	r := bufio.NewReader(old)
	send := func(cmd string) string {
		t.Helper()
		_, err := old.Write([]byte(cmd + "\r\n"))
		require.NoError(t, err)
		line, err := r.ReadString('\n')
		require.NoError(t, err)
		return strings.TrimSpace(line)
	}
	require.Equal(t, "+OK", send("AUTH basalith-admin "+reloadAdminPw))
	require.Equal(t, "+PONG", send("PING"))

	cert2, key2, pool2 := serialCert(t, 2)
	writeCert(t, tlsDir, cert2, key2)
	out, err = helper(member, "reload")
	require.NoError(t, err, out)

	assert.Equal(t, "+PONG", send("PING"), "a client connected before the reload keeps working")
	fresh := tlsConn(t, addr, pool2)
	assert.Equal(t, int64(2), fresh.ConnectionState().PeerCertificates[0].SerialNumber.Int64())
}

func dockerOut(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	require.NoError(t, err, "docker %s: %s", strings.Join(args, " "), out)
	return string(out)
}

func tlsConn(t *testing.T, addr string, pool *x509.CertPool) *tls.Conn {
	t.Helper()
	d := &net.Dialer{Timeout: 5 * time.Second}
	c, err := tls.DialWithDialer(d, "tcp", addr, &tls.Config{RootCAs: pool, ServerName: "localhost", MinVersion: tls.VersionTLS12})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	require.NoError(t, c.SetDeadline(time.Now().Add(30*time.Second)))
	return c
}

// writeCert replaces the certificate and its key the way acme.Install does:
// a temporary file renamed over the old one.
func writeCert(t *testing.T, dir string, certPEM, keyPEM []byte) {
	t.Helper()
	for path, data := range map[string][]byte{cachesetup.CertFile: certPEM, cachesetup.KeyFile: keyPEM} {
		dst := filepath.Join(dir, filepath.Base(path))
		require.NoError(t, os.WriteFile(dst+".tmp", data, 0o644))
		require.NoError(t, os.Rename(dst+".tmp", dst))
	}
}

func serialCert(t *testing.T, serial int64) (certPEM, keyPEM []byte, pool *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "localhost"},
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
