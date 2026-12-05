package tlsprobe

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// NotAfter reads the end date of the presented certificate, even expired and for
// another name: we do not verify the chain, it displays it.
func TestNotAfter_ReadsExpiredCert(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	expired := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "other.exemple.fr"},
		DNSNames:     []string{"other.exemple.fr"},
		NotBefore:    expired.Add(-90 * 24 * time.Hour),
		NotAfter:     expired,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	pair := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var req [8]byte
		if _, err := io.ReadFull(c, req[:]); err != nil {
			return
		}
		_, _ = c.Write([]byte{'S'})
		tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{pair}})
		if tc.Handshake() == nil {
			_, _ = io.Copy(io.Discard, tc)
		}
	}()

	got, step := NotAfter(context.Background(), ln.Addr().String())
	require.NotNil(t, got)
	assert.Empty(t, step)
	assert.Equal(t, expired, *got)
}

func TestNotAfter_Unreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	ln.Close()
	got, step := NotAfter(context.Background(), addr)
	assert.Nil(t, got)
	assert.Equal(t, "dial", step)
}

// Leaf returns the DER of the presented certificate, whatever its validity.
func TestLeaf_ReturnsPresentedCert(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "x"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	pair := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var req [8]byte
		if _, err := io.ReadFull(c, req[:]); err != nil {
			return
		}
		_, _ = c.Write([]byte{'S'})
		tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{pair}})
		if tc.Handshake() == nil {
			_, _ = io.Copy(io.Discard, tc)
		}
	}()
	got, step := Leaf(context.Background(), ln.Addr().String())
	require.NotNil(t, got)
	assert.Empty(t, step)
	assert.Equal(t, der, got.Raw)
}
