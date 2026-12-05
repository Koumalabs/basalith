package tlsprobe

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testCert makes a self-signed certificate for domain.
func testCert(t *testing.T, domain string, notAfter time.Time) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: domain},
		DNSNames:     []string{domain},
		NotBefore:    notAfter.Add(-90 * 24 * time.Hour),
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// stub answers the SSLRequest with reply then, if reply is 'S', speaks TLS
// with cert. It returns the client-side connection.
func stub(t *testing.T, reply byte, cert tls.Certificate) net.Conn {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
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
		if binary.BigEndian.Uint32(req[:4]) != 8 || binary.BigEndian.Uint32(req[4:]) != 80877103 {
			return
		}
		if _, err := c.Write([]byte{reply}); err != nil || reply != 'S' {
			return
		}
		tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}})
		if tc.Handshake() == nil {
			_, _ = io.Copy(io.Discard, tc)
		}
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestHandshake_NoTLS(t *testing.T) {
	conn := stub(t, 'N', testCert(t, "db.exemple.fr", time.Now().Add(time.Hour)))
	_, err := Handshake(context.Background(), conn, &tls.Config{ServerName: "db.exemple.fr", MinVersion: tls.VersionTLS12})
	require.ErrorIs(t, err, ErrNoTLS)
}

func TestHandshake_OK(t *testing.T) {
	cert := testCert(t, "db.exemple.fr", time.Now().Add(60*24*time.Hour).Truncate(time.Second))
	pool := x509.NewCertPool()
	pool.AddCert(cert.Leaf)
	conn := stub(t, 'S', cert)
	st, err := Handshake(context.Background(), conn, &tls.Config{ServerName: "db.exemple.fr", RootCAs: pool, MinVersion: tls.VersionTLS12})
	require.NoError(t, err)
	require.NotEmpty(t, st.PeerCertificates)
	assert.Equal(t, cert.Leaf.NotAfter, st.PeerCertificates[0].NotAfter)
}

// A refused chain is an error of the "handshake" step.
func TestHandshake_VerifyFailsAtHandshakeStep(t *testing.T) {
	conn := stub(t, 'S', testCert(t, "other.exemple.fr", time.Now().Add(time.Hour)))
	_, err := Handshake(context.Background(), conn, &tls.Config{ServerName: "db.exemple.fr", RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, StepHandshake, se.Step)
	assert.False(t, errors.Is(err, ErrNoTLS))
}

// Without verification, an expired certificate is still read.
func TestHandshake_InsecureReadsExpired(t *testing.T) {
	expired := time.Now().Add(-24 * time.Hour).UTC().Truncate(time.Second)
	cert := testCert(t, "db.exemple.fr", expired)
	conn := stub(t, 'S', cert)
	st, err := Handshake(context.Background(), conn, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
	require.NoError(t, err)
	require.NotEmpty(t, st.PeerCertificates)
	assert.Equal(t, expired, st.PeerCertificates[0].NotAfter)
}

// Server that closes without answering: error of the "reading" step.
func TestHandshake_ReadStep(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			var req [8]byte
			_, _ = io.ReadFull(c, req[:])
			c.Close()
		}
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	_, err = Handshake(context.Background(), conn, &tls.Config{MinVersion: tls.VersionTLS12})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, StepRead, se.Step)
}
