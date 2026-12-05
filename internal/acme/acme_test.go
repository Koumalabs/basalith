package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	lacme "github.com/go-acme/lego/v5/acme"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
)

func certWithExpiry(t *testing.T, notAfter time.Time) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    notAfter.Add(-90 * 24 * time.Hour),
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestNeedsRenewal(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		days int
		want bool
	}{{31, false}, {29, true}, {-2, true}} {
		end := now.Add(time.Duration(tc.days) * 24 * time.Hour).Truncate(time.Second)
		got, notAfter, err := NeedsRenewal(certWithExpiry(t, end), now)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got, "%d days", tc.days)
		assert.True(t, notAfter.Equal(end))
	}
	_, _, err := NeedsRenewal([]byte("not a certificate"), now)
	assert.Error(t, err)
}

func problem(typ, detail string) error {
	return &lacme.ProblemDetails{Type: typ, Detail: detail, HTTPStatus: 400}
}

func TestExplain(t *testing.T) {
	const other = "Let's Encrypt refused the request"
	for name, tc := range map[string]struct {
		err         error
		detail, fix string
	}{
		"connection":         {problem(lacme.ConnectionErrorType, "Timeout during connect"), "unreachable from the Internet", "Open 80/tcp in your hosting provider's firewall, then press Enter."},
		"wrapped connection": {fmt.Errorf("obtaining: %w", errors.Join(problem(lacme.ConnectionErrorType, "x"))), "unreachable from the Internet", "Open 80/tcp"},
		"wrong server":       {problem(lacme.UnauthorizedErrorType, "Invalid response from http://x/.well-known: 404"), "unreachable from the Internet", "Open 80/tcp"},
		"dns":                {problem(lacme.DNSErrorType, "DNS problem: NXDOMAIN looking up A"), "does not point to this server", "A record"},
		"caa":                {problem(lacme.CaaErrorType, "CAA record forbids"), "a CAA record forbids Let's Encrypt", "CAA"},
		"limit":              {&lacme.RateLimitedError{ProblemDetails: &lacme.ProblemDetails{Type: lacme.RateLimitedErrorType}}, "Let's Encrypt limits requests: try again in an hour", ""},
		"refused text":       {errors.New("dial tcp 1.2.3.4:80: connect: connection refused"), "unreachable from the Internet", "Open 80/tcp"},
		"nxdomain text":      {errors.New("lookup x: no such host"), "does not point to this server", ""},
		"canceled":           {context.Canceled, "Certificate request canceled.", ""},
		"timeout":            {fmt.Errorf("x: %w", context.DeadlineExceeded), "took too long", "run the command again"},
		"unknown":            {problem(lacme.MalformedErrorType, "BEGIN PRIVATE KEY secret"), other, "sudo basalith doctor"},
	} {
		t.Run(name, func(t *testing.T) {
			d, f := Explain(tc.err)
			assert.Contains(t, d, tc.detail)
			assert.Contains(t, f, tc.fix)
			assert.NotContains(t, d+f, "secret")
		})
	}
	d, f := Explain(nil)
	assert.Empty(t, d+f)
}

func TestInstall_Perms(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	dir := "/etc/basalith/tls"
	require.NoError(t, Install(f, dir, []byte("CERT"), []byte("KEY")))
	ds, err := os.Stat(filepath.Join(root, dir))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o750), ds.Mode().Perm())
	for name, want := range map[string]os.FileMode{"fullchain.pem": 0o644, "privkey.pem": 0o640} {
		st, err := os.Stat(filepath.Join(root, dir, name))
		require.NoError(t, err)
		assert.Equal(t, want, st.Mode().Perm(), name)
	}
	// Atomic replacement: no temporary file remains.
	require.NoError(t, Install(f, dir, []byte("CERT2"), []byte("KEY2")))
	ents, _ := os.ReadDir(filepath.Join(root, dir))
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	assert.ElementsMatch(t, []string{"fullchain.pem", "privkey.pem"}, names)
	b, _ := os.ReadFile(filepath.Join(root, dir, "privkey.pem"))
	assert.Equal(t, "KEY2", string(b))
}

func TestObtain_CtxCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, _, err := Obtain(ctx, Options{Directory: "https://127.0.0.1:1/dir", Files: system.Files{Root: t.TempDir()}, AccountDir: "/acc", HTTPPort: "0"}, "x.test")
	assert.ErrorIs(t, err, context.Canceled)
	assert.False(t, strings.Contains(fmt.Sprint(err), "PRIVATE"))
}

func TestAccountKey_ByAuthority(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	d1, err := keyDir("/acc", "https://acme-staging-v02.api.letsencrypt.org/directory")
	require.NoError(t, err)
	d2, err := keyDir("/acc", "https://acme-v02.api.letsencrypt.org/directory")
	require.NoError(t, err)
	d3, err := keyDir("/acc", "https://localhost:14000/dir")
	require.NoError(t, err)
	assert.Equal(t, "/acc/localhost_14000", d3)
	assert.NotEqual(t, d1, d2)

	k1, err := loadOrCreateKey(f, d1)
	require.NoError(t, err)
	k2, err := loadOrCreateKey(f, d2)
	require.NoError(t, err)
	k1b, err := loadOrCreateKey(f, d1)
	require.NoError(t, err)
	assert.NotEqual(t, k1, k2)
	assert.Equal(t, k1, k1b)
	st, err := os.Stat(filepath.Join(f.Root, d1, "account.key"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	for _, bad := range []string{"", "not a url", "https:///dir"} {
		_, err := keyDir("/acc", bad)
		assert.Error(t, err, bad)
	}
}

// This server cannot reach the ACME authority itself: it is neither
// port 80 nor the domain's DNS, which the user would fix in vain
// (I3 of the final review).
func TestObtain_DirectoryUnreachable(t *testing.T) {
	const dir = "https://127.0.0.1:1/dir" // port 1: connection refused
	_, _, _, err := Obtain(context.Background(), Options{Directory: dir, Files: system.Files{Root: t.TempDir()}, AccountDir: "/acc", HTTPPort: "0"}, "x.test")
	require.Error(t, err)
	var ue *UnreachableError
	require.ErrorAs(t, err, &ue)
	d, f := Explain(err)
	assert.Contains(t, d, "cannot reach")
	assert.Contains(t, d, "127.0.0.1")
	assert.NotContains(t, d, detailUnreachable)
	assert.NotContains(t, d, "does not point")
	assert.NotContains(t, f, "80/tcp")
	assert.Contains(t, f, "curl -sI "+dir)
}

func TestExplain_DirectoryHostErrors(t *testing.T) {
	const dir = "https://acme-staging-v02.api.letsencrypt.org/directory"
	for name, cause := range map[string]error{
		"dns":     errors.New("dial tcp: lookup acme-staging-v02.api.letsencrypt.org: no such host"),
		"refusal": errors.New("dial tcp 172.65.46.172:443: connect: connection refused"),
		"timeout": fmt.Errorf("i/o timeout: %w", context.DeadlineExceeded),
	} {
		t.Run(name, func(t *testing.T) {
			// A request to the authority, later (account, order): same case.
			ue := &url.Error{Op: "Post", URL: "https://acme-staging-v02.api.letsencrypt.org/acme/new-acct", Err: cause}
			err := classifyReach(context.Background(), dir, ue)
			d, f := Explain(err)
			assert.Contains(t, d, "cannot reach Let's Encrypt (acme-staging-v02.api.letsencrypt.org)")
			assert.Equal(t, "Check this server's outgoing access: curl -sI "+dir+", then press Enter.", f)
		})
	}
	// A network error to another host is not reclassified.
	other := &url.Error{Op: "Get", URL: "http://x.test/", Err: errors.New("connection refused")}
	d, _ := Explain(classifyReach(context.Background(), dir, other))
	assert.Contains(t, d, detailUnreachable)
}
