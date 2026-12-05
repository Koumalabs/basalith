// Package certfile verifies the certificate provided by the user when the
// certificate module is disabled (certbot, for example): readable, valid
// today, for the database domain, and with the key that matches it.
// The user's files are only read.
package certfile

import (
	"crypto"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/system"
)

// Error explains a refusal: the cause and the fix. None quotes the
// content of the key.
type Error struct{ Cause, Fix string }

func (e *Error) Error() string { return e.Cause }

// Info is the provided certificate, verified: its end of validity and the bytes
// read, to copy as is.
type Info struct {
	NotAfter        time.Time
	CertPEM, KeyPEM []byte
}

const renewFix = "Renew it (for example sudo certbot renew), then try again."

// Check verifies, in order, that the certificate and the key are readable, that
// the certificate is valid at now, that it covers domain and that the key
// matches it. Symbolic links are followed (the certbot live folders
// are made of them). The first failing point returns an *Error.
func Check(f system.Files, certPath, keyPath, domain string, now time.Time) (Info, error) {
	certPEM, err := f.Read(certPath)
	if err != nil {
		return Info{}, unreadable("The provided certificate", certPath, reason(err))
	}
	leaf, err := parseLeaf(certPEM)
	if err != nil {
		return Info{}, unreadable("The provided certificate", certPath, err.Error())
	}
	keyPEM, err := f.Read(keyPath)
	if err != nil {
		return Info{}, unreadable("The provided key", keyPath, reason(err))
	}
	key, ok := parseKey(keyPEM)
	if !ok {
		return Info{}, unreadable("The provided key", keyPath, "no PEM private key")
	}

	switch {
	case now.After(leaf.NotAfter):
		return Info{}, &Error{Cause: "The provided certificate expired on " + date(leaf.NotAfter) + ".", Fix: renewFix}
	case now.Before(leaf.NotBefore):
		return Info{}, &Error{Cause: "The provided certificate will only be valid from " + date(leaf.NotBefore) + ".", Fix: renewFix}
	}

	if leaf.VerifyHostname(domain) != nil {
		return Info{}, &Error{
			Cause: "The provided certificate does not cover " + domain + " (it covers: " + names(leaf) + ").",
			Fix:   "Request a certificate for " + domain + " (for example sudo certbot certonly --nginx -d " + domain + "), then try again.",
		}
	}

	pub, ok := key.Public().(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !pub.Equal(leaf.PublicKey) {
		return Info{}, &Error{
			Cause: "The key " + keyPath + " does not match the certificate " + certPath + ".",
			Fix:   "Provide the key of this certificate (privkey.pem in the same folder), then try again.",
		}
	}
	return Info{NotAfter: leaf.NotAfter, CertPEM: certPEM, KeyPEM: keyPEM}, nil
}

func unreadable(what, path, why string) *Error {
	return &Error{
		Cause: what + " (" + path + ") is unreadable: " + why + ".",
		Fix:   "Check the path and the permissions (sudo ls -l " + path + "), then try again.",
	}
}

// reason says why a file cannot be read, without repeating its path.
func reason(err error) string {
	var pe *fs.PathError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "file not found"
	case errors.Is(err, fs.ErrPermission):
		return "access denied"
	case errors.Is(err, syscall.EISDIR):
		return "it is a folder"
	case errors.As(err, &pe):
		return pe.Err.Error()
	default:
		return err.Error()
	}
}

// parseLeaf returns the first certificate (the server's) of the chain.
func parseLeaf(data []byte) (*x509.Certificate, error) {
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("no PEM certificate")
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("malformed PEM certificate")
		}
		return cert, nil
	}
}

// parseKey reads the first PEM private key (PKCS #8, PKCS #1 or EC). No
// error is returned: its text could quote the key.
func parseKey(data []byte) (crypto.Signer, bool) {
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, false
		}
		if !strings.HasSuffix(block.Type, "PRIVATE KEY") {
			continue
		}
		if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			if s, ok := k.(crypto.Signer); ok {
				return s, true
			}
			return nil, false
		}
		if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
			return k, true
		}
		if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
			return k, true
		}
		return nil, false
	}
}

// names lists the names that the certificate covers.
func names(c *x509.Certificate) string {
	var out []string
	out = append(out, c.DNSNames...)
	for _, ip := range c.IPAddresses {
		out = append(out, ip.String())
	}
	if len(out) == 0 && c.Subject.CommonName != "" {
		out = append(out, c.Subject.CommonName)
	}
	if len(out) == 0 {
		return "no name"
	}
	return strings.Join(out, ", ")
}

// Same month abbreviations as the other Basalith dates (install.FormatDate).
var months = [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

// date writes "Feb 8, 2027", in UTC.
func date(t time.Time) string {
	t = t.UTC()
	return months[t.Month()-1] + " " + strconv.Itoa(t.Day()) + ", " + strconv.Itoa(t.Year())
}
