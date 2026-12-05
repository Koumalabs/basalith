package certself

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parse(t *testing.T, certPEM []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(certPEM)
	require.NotNil(t, block)
	c, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	return c
}

func TestGenerate(t *testing.T) {
	for _, s := range []string{"203.0.113.5", "2001:db8::10"} {
		ip := net.ParseIP(s)
		now := time.Now()
		certPEM, keyPEM, err := Generate(ip, now)
		require.NoError(t, err)
		c := parse(t, certPEM)
		require.Len(t, c.IPAddresses, 1)
		assert.True(t, c.IPAddresses[0].Equal(ip))
		assert.Empty(t, c.DNSNames)
		pub, ok := c.PublicKey.(*ecdsa.PublicKey)
		require.True(t, ok)
		assert.Equal(t, elliptic.P256(), pub.Curve)
		assert.Equal(t, 10*365*24*time.Hour, c.NotAfter.Sub(c.NotBefore))
		assert.False(t, c.IsCA)
		assert.NotZero(t, c.KeyUsage&x509.KeyUsageDigitalSignature)
		assert.Contains(t, c.ExtKeyUsage, x509.ExtKeyUsageServerAuth)
		_, err = tls.X509KeyPair(certPEM, keyPEM)
		assert.NoError(t, err)
		assert.NoError(t, c.VerifyHostname(s))
	}
}

func TestFingerprint(t *testing.T) {
	certPEM, _, err := Generate(net.ParseIP("203.0.113.5"), time.Now())
	require.NoError(t, err)
	fp, err := Fingerprint(certPEM)
	require.NoError(t, err)
	assert.Regexp(t, regexp.MustCompile(`^([0-9A-F]{2}:){31}[0-9A-F]{2}$`), fp)
	again, err := Fingerprint(certPEM)
	require.NoError(t, err)
	assert.Equal(t, fp, again)
	_, err = Fingerprint([]byte("nope"))
	assert.Error(t, err)
}

func TestCovers(t *testing.T) {
	ip := net.ParseIP("203.0.113.5")
	now := time.Now()
	certPEM, _, err := Generate(ip, now)
	require.NoError(t, err)
	assert.True(t, Covers(certPEM, ip, now))
	assert.False(t, Covers(certPEM, net.ParseIP("203.0.113.6"), now), "other IP")
	assert.False(t, Covers(certPEM, ip, now.Add(Validity-29*24*time.Hour)), "30 days or less left")
	assert.True(t, Covers(certPEM, ip, now.Add(Validity-31*24*time.Hour)))
	assert.False(t, Covers(certPEM, ip, now.Add(-48*time.Hour)), "not valid yet")
	assert.False(t, Covers([]byte("nope"), ip, now))
}
