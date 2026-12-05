package acme

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/basalith/basalith/internal/system"
)

// Pinned images: tags published in 2026-02/04, i.e. more than two weeks
// before this test was written (v2.10.1: 2026-04-20). The GHCR tags have no "v".
const (
	pebbleImage    = "ghcr.io/letsencrypt/pebble:2.10.1"
	challtestImage = "ghcr.io/letsencrypt/pebble-challtestsrv:2.10.1"
	helperImage    = "alpine:3.20"
	testDomain     = "basalith-test.example"
	// Other domain: Pebble reuses an already valid authorization of the account.
	testDomainDown  = "basalith-down.example"
	hostGatewayName = "host.docker.internal"
)

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", ":0")
	require.NoError(t, err)
	defer l.Close()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	return p
}

func hostAddMapping(hc *container.HostConfig) {
	hc.ExtraHosts = append(hc.ExtraHosts, hostGatewayName+":host-gateway")
}

// hostIP gives the IP address of the host as seen from a container.
func hostIP(ctx context.Context, t *testing.T) string {
	t.Helper()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:              helperImage,
			Cmd:                []string{"sh", "-c", "getent ahostsv4 " + hostGatewayName + " | head -1 | cut -d' ' -f1; sleep 30"},
			HostConfigModifier: hostAddMapping,
			WaitingFor:         wait.ForLog(`\d+\.\d+\.\d+\.\d+`).AsRegexp().WithStartupTimeout(60 * time.Second),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, c)
	require.NoError(t, err)
	r, err := c.Logs(ctx)
	require.NoError(t, err)
	defer r.Close()
	b, _ := io.ReadAll(r)
	// Docker logs have a binary header: look for an IPv4.
	if m := regexp.MustCompile(`\d+\.\d+\.\d+\.\d+`).Find(b); m != nil {
		return string(m)
	}
	t.Fatalf("host address not found in %q", b)
	return ""
}

type pebbleEnv struct {
	dirURL string
	caPEM  []byte
	port   string // port where Pebble validates HTTP-01 on the host
}

func startPebble(t *testing.T) pebbleEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	testcontainers.SkipIfProviderIsNotHealthy(t)
	ctx := context.Background()

	ip := hostIP(ctx, t)
	httpPort := freePort(t)

	net_, err := network.New(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = net_.Remove(context.Background()) })

	chall, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: challtestImage,
			// No built-in HTTP-01/TLS-ALPN: only DNS is used here.
			Cmd:            []string{"-http01", "", "-https01", "", "-tlsalpn01", "", "-doh", "", "-defaultIPv6", ""},
			ExposedPorts:   []string{"8055/tcp"},
			Networks:       []string{net_.Name},
			NetworkAliases: map[string][]string{net_.Name: {"challtestsrv"}},
			// A real HTTP answer, not only the published port: the
			// Docker Desktop relay accepts the connection before challtestsrv listens
			// (seen: "connection reset by peer" on /add-a).
			WaitingFor: wait.ForHTTP("/").WithPort("8055/tcp").
				WithStatusCodeMatcher(func(int) bool { return true }).
				WithStartupTimeout(60 * time.Second),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, chall)
	require.NoError(t, err)
	mgmt, err := chall.PortEndpoint(ctx, "8055/tcp", "http")
	require.NoError(t, err)
	for _, d := range []string{testDomain, testDomainDown} {
		body, _ := json.Marshal(map[string]any{"host": d, "addresses": []string{ip}})
		resp, err := http.Post(mgmt+"/add-a", "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode)
	}

	cfg := fmt.Sprintf(`{"pebble":{"listenAddress":"0.0.0.0:14000","managementListenAddress":"0.0.0.0:15000",
"certificate":"test/certs/localhost/cert.pem","privateKey":"test/certs/localhost/key.pem",
"httpPort":%s,"tlsPort":5001,"ocspResponderURL":"","externalAccountBindingRequired":false,
"retryAfter":{"authz":3,"order":5},"keyAlgorithm":"ecdsa"}}`, httpPort)
	cfgPath := filepath.Join(t.TempDir(), "pebble-config.json")
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o644))

	peb, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        pebbleImage,
			Cmd:          []string{"-config", "/custom/pebble-config.json", "-dnsserver", "challtestsrv:8053"},
			Env:          map[string]string{"PEBBLE_VA_NOSLEEP": "1"},
			ExposedPorts: []string{"14000/tcp"},
			Files: []testcontainers.ContainerFile{{
				HostFilePath: cfgPath, ContainerFilePath: "/custom/pebble-config.json", FileMode: 0o644,
			}},
			Networks:           []string{net_.Name},
			HostConfigModifier: hostAddMapping,
			WaitingFor: wait.ForAll(
				wait.ForLog("Listening on:").WithStartupTimeout(60*time.Second),
				wait.ForListeningPort("14000/tcp").WithStartupTimeout(60*time.Second),
			).WithDeadline(60 * time.Second),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, peb)
	require.NoError(t, err)

	rc, err := peb.CopyFileFromContainer(ctx, "/test/certs/pebble.minica.pem")
	require.NoError(t, err)
	defer rc.Close()
	ca, err := io.ReadAll(rc)
	require.NoError(t, err)
	ep, err := peb.PortEndpoint(ctx, "14000/tcp", "")
	require.NoError(t, err)
	return pebbleEnv{dirURL: "https://" + strings.TrimPrefix(ep, "/") + "/dir", caPEM: ca, port: httpPort}
}

func TestObtain_Pebble(t *testing.T) {
	env := startPebble(t)
	// Pebble validates on env.port: the HTTP-01 server must listen there.
	opts := Options{
		Directory:  strings.Replace(env.dirURL, "127.0.0.1", "localhost", 1),
		CACertPEM:  env.caPEM,
		Email:      "test@example.org",
		Files:      system.Files{Root: t.TempDir()},
		AccountDir: "/account",
		HTTPPort:   env.port,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cert, key, notAfter, err := Obtain(ctx, opts, testDomain)
	require.NoError(t, err)
	assert.True(t, notAfter.After(time.Now()))
	assert.Contains(t, string(cert), "BEGIN CERTIFICATE")
	assert.Contains(t, string(key), "PRIVATE KEY")
	needs, _, err := NeedsRenewal(cert, time.Now())
	require.NoError(t, err)
	assert.False(t, needs)

	kd, err := keyDir(opts.AccountDir, opts.Directory)
	require.NoError(t, err)
	accDir := filepath.Join(opts.Files.Root, kd)
	st, err := os.Stat(accDir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), st.Mode().Perm())
	ents, err := os.ReadDir(accDir)
	require.NoError(t, err)
	require.Len(t, ents, 1)
	info, _ := ents[0].Info()
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	first, _ := os.ReadFile(filepath.Join(accDir, ents[0].Name()))

	// Second call: the account is reused (same file, same key).
	_, _, _, err = Obtain(ctx, opts, testDomain)
	require.NoError(t, err)
	ents, _ = os.ReadDir(accDir)
	require.Len(t, ents, 1)
	second, _ := os.ReadFile(filepath.Join(accDir, ents[0].Name()))
	assert.Equal(t, first, second)

	// The HTTP-01 server no longer listens once the call has ended.
	l, err := net.Listen("tcp", ":"+env.port)
	require.NoError(t, err)
	_ = l.Close()

	// Port where Pebble finds nothing: unreachable.
	bad := opts
	bad.HTTPPort = freePort(t)
	err = CheckReachable(ctx, bad, testDomainDown)
	require.Error(t, err)
	d, _ := Explain(err)
	assert.Contains(t, d, "unreachable from the Internet", "error: %v", err)

	// Cancellation: returns ctx.Err() and frees the port.
	cctx, ccancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer ccancel()
	bad.HTTPPort = freePort(t)
	start := time.Now()
	err = CheckReachable(cctx, bad, testDomainDown)
	require.Error(t, err)
	assert.Less(t, time.Since(start), 15*time.Second)
	l, lerr := net.Listen("tcp", ":"+bad.HTTPPort)
	require.NoError(t, lerr)
	_ = l.Close()
}
