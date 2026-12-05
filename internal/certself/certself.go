// Package certself makes the self-signed certificate Basalith serves when the
// server has no domain: one certificate on the public IP address.
package certself

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"time"
)

// Validity is the lifetime of a generated certificate.
const Validity = 10 * 365 * 24 * time.Hour

// minRemaining: a certificate with less left is replaced.
const minRemaining = 30 * 24 * time.Hour

// Generate makes an ECDSA P-256 certificate valid for Validity, whose only
// name is ip (SAN of type IP), and its private key, both PEM.
func Generate(ip net.IP, now time.Time) (certPEM, keyPEM []byte, err error) {
	if ip == nil {
		return nil, nil, errors.New("no IP address")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	now = now.UTC()
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{Organization: []string{"Basalith"}},
		NotBefore:             now,
		NotAfter:              now.Add(Validity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		IPAddresses:           []net.IP{ip},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

func leaf(certPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, errors.New("certificate unreadable")
	}
	return x509.ParseCertificate(block.Bytes)
}

// Fingerprint is the SHA-256 of the leaf certificate (DER), as uppercase hex
// pairs joined by colons.
func Fingerprint(certPEM []byte) (string, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return "", errors.New("certificate unreadable")
	}
	sum := sha256.Sum256(block.Bytes)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":"), nil
}

// Covers says whether certPEM parses, names ip in its SAN, is valid now and
// has more than 30 days left.
func Covers(certPEM []byte, ip net.IP, now time.Time) bool {
	c, err := leaf(certPEM)
	if err != nil {
		return false
	}
	found := false
	for _, a := range c.IPAddresses {
		if a.Equal(ip) {
			found = true
		}
	}
	return found && !now.Before(c.NotBefore) && c.NotAfter.Sub(now) > minRemaining
}
