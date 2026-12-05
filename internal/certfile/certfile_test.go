package certfile_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/certfile"
	"github.com/basalith/basalith/internal/system"
)

const (
	domain   = "db.exemple.com"
	certPath = "/etc/letsencrypt/live/db.exemple.com/fullchain.pem"
	keyPath  = "/etc/letsencrypt/live/db.exemple.com/privkey.pem"
)

var now = time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)

type pair struct{ cert, key []byte }

// issue returns a self-signed certificate for names, valid from notBefore to
// notAfter, and its key (PKCS #8, as certbot does).
func issue(t *testing.T, names []string, notBefore, notAfter time.Time) pair {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return pair{
		cert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		key:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}),
	}
}

func valid(t *testing.T) pair {
	return issue(t, []string{domain}, now.Add(-24*time.Hour), now.Add(80*24*time.Hour))
}

func put(t *testing.T, f system.Files, path string, data []byte) {
	t.Helper()
	full := filepath.Join(f.Root, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, data, 0o600))
}

func write(t *testing.T, p pair) system.Files {
	t.Helper()
	f := system.Files{Root: t.TempDir()}
	put(t, f, certPath, p.cert)
	put(t, f, keyPath, p.key)
	return f
}

func checkErr(t *testing.T, err error) *certfile.Error {
	t.Helper()
	var ce *certfile.Error
	require.True(t, errors.As(err, &ce), "certfile error expected: %v", err)
	assert.Equal(t, ce.Cause, err.Error())
	return ce
}

func TestCheck_OK(t *testing.T) {
	p := valid(t)
	f := write(t, p)
	info, err := certfile.Check(f, certPath, keyPath, domain, now)
	require.NoError(t, err)
	assert.Equal(t, now.Add(80*24*time.Hour), info.NotAfter)
	assert.Equal(t, p.cert, info.CertPEM)
	assert.Equal(t, p.key, info.KeyPEM)
}

func TestCheck_Unreadable(t *testing.T) {
	p := valid(t)
	t.Run("certificate missing", func(t *testing.T) {
		f := write(t, p)
		_, err := certfile.Check(f, "/etc/ssl/absent.pem", keyPath, domain, now)
		ce := checkErr(t, err)
		assert.Equal(t, "The provided certificate (/etc/ssl/absent.pem) is unreadable: file not found.", ce.Cause)
		assert.Equal(t, "Check the path and the permissions (sudo ls -l /etc/ssl/absent.pem), then try again.", ce.Fix)
	})
	t.Run("key missing", func(t *testing.T) {
		f := write(t, p)
		_, err := certfile.Check(f, certPath, "/etc/ssl/absent.key", domain, now)
		ce := checkErr(t, err)
		assert.Equal(t, "The provided key (/etc/ssl/absent.key) is unreadable: file not found.", ce.Cause)
		assert.Equal(t, "Check the path and the permissions (sudo ls -l /etc/ssl/absent.key), then try again.", ce.Fix)
	})
	t.Run("certificate that is not one", func(t *testing.T) {
		f := write(t, pair{cert: []byte("not a certificate\n"), key: p.key})
		_, err := certfile.Check(f, certPath, keyPath, domain, now)
		ce := checkErr(t, err)
		assert.Equal(t, "The provided certificate ("+certPath+") is unreadable: no PEM certificate.", ce.Cause)
	})
	t.Run("key that is not one", func(t *testing.T) {
		f := write(t, pair{cert: p.cert, key: p.cert})
		_, err := certfile.Check(f, certPath, keyPath, domain, now)
		ce := checkErr(t, err)
		assert.Equal(t, "The provided key ("+keyPath+") is unreadable: no PEM private key.", ce.Cause)
	})
	t.Run("permissions denied", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads everything")
		}
		f := write(t, p)
		require.NoError(t, os.Chmod(filepath.Join(f.Root, keyPath), 0o000))
		_, err := certfile.Check(f, certPath, keyPath, domain, now)
		ce := checkErr(t, err)
		assert.Equal(t, "The provided key ("+keyPath+") is unreadable: access denied.", ce.Cause)
	})
}

func TestCheck_Expired(t *testing.T) {
	p := issue(t, []string{domain}, now.Add(-100*24*time.Hour), time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC))
	_, err := certfile.Check(write(t, p), certPath, keyPath, domain, now)
	ce := checkErr(t, err)
	assert.Equal(t, "The provided certificate expired on Nov 2, 2026.", ce.Cause)
	assert.Equal(t, "Renew it (for example sudo certbot renew), then try again.", ce.Fix)
}

func TestCheck_NotYetValid(t *testing.T) {
	p := issue(t, []string{domain}, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), now.Add(100*24*time.Hour))
	_, err := certfile.Check(write(t, p), certPath, keyPath, domain, now)
	ce := checkErr(t, err)
	assert.Equal(t, "The provided certificate will only be valid from Dec 1, 2026.", ce.Cause)
	assert.Equal(t, "Renew it (for example sudo certbot renew), then try again.", ce.Fix)
}

func TestCheck_WrongDomain(t *testing.T) {
	p := issue(t, []string{"exemple.com", "www.exemple.com"}, now.Add(-time.Hour), now.Add(80*24*time.Hour))
	_, err := certfile.Check(write(t, p), certPath, keyPath, domain, now)
	ce := checkErr(t, err)
	assert.Equal(t, "The provided certificate does not cover db.exemple.com (it covers: exemple.com, www.exemple.com).", ce.Cause)
	assert.Equal(t, "Request a certificate for db.exemple.com (for example sudo certbot certonly --nginx -d db.exemple.com), then try again.", ce.Fix)

	// A wildcard covers the domain.
	p = issue(t, []string{"*.exemple.com"}, now.Add(-time.Hour), now.Add(80*24*time.Hour))
	_, err = certfile.Check(write(t, p), certPath, keyPath, domain, now)
	require.NoError(t, err)
}

func TestCheck_KeyMismatch(t *testing.T) {
	a, b := valid(t), valid(t)
	_, err := certfile.Check(write(t, pair{cert: a.cert, key: b.key}), certPath, keyPath, domain, now)
	ce := checkErr(t, err)
	assert.Equal(t, "The key "+keyPath+" does not match the certificate "+certPath+".", ce.Cause)
	assert.Equal(t, "Provide the key of this certificate (privkey.pem in the same folder), then try again.", ce.Fix)
}

// The certbot live folders are made of relative links to archive.
func TestCheck_FollowsSymlink(t *testing.T) {
	p := valid(t)
	f := system.Files{Root: t.TempDir()}
	put(t, f, "/etc/letsencrypt/archive/db.exemple.com/fullchain3.pem", p.cert)
	put(t, f, "/etc/letsencrypt/archive/db.exemple.com/privkey3.pem", p.key)
	live := filepath.Join(f.Root, "/etc/letsencrypt/live/db.exemple.com")
	require.NoError(t, os.MkdirAll(live, 0o755))
	require.NoError(t, os.Symlink("../../archive/db.exemple.com/fullchain3.pem", filepath.Join(live, "fullchain.pem")))
	require.NoError(t, os.Symlink("../../archive/db.exemple.com/privkey3.pem", filepath.Join(live, "privkey.pem")))

	info, err := certfile.Check(f, certPath, keyPath, domain, now)
	require.NoError(t, err)
	assert.Equal(t, p.cert, info.CertPEM)
	assert.Equal(t, p.key, info.KeyPEM)
}

func TestCheck_NeverQuotesKey(t *testing.T) {
	good := valid(t)
	other := valid(t)
	expired := issue(t, []string{domain}, now.Add(-100*24*time.Hour), now.Add(-time.Hour))
	wrong := issue(t, []string{"other.exemple.com"}, now.Add(-time.Hour), now.Add(80*24*time.Hour))
	for name, p := range map[string]pair{
		"key in place of the certificate": {cert: good.key, key: good.key},
		"truncated key":                   {cert: good.cert, key: good.key[:60]},
		"expired":                         expired,
		"wrong domain":                    wrong,
		"someone else's key":              {cert: good.cert, key: other.key},
	} {
		_, err := certfile.Check(write(t, p), certPath, keyPath, domain, now)
		require.Error(t, err, name)
		ce := checkErr(t, err)
		for _, s := range []string{ce.Cause, ce.Fix} {
			assert.NotContains(t, s, "PRIVATE KEY", name)
			assert.NotContains(t, s, string(good.key[28:60]), name)
		}
	}
}
