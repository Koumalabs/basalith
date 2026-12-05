// Package tlsprobe does, like a Postgres client, the TLS handshake with
// the pooler (PgBouncer): basalith doctor and the console use it to read
// the certificate it presents.
package tlsprobe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

// ErrNoTLS: the pooler answered the SSLRequest with something other than "S".
var ErrNoTLS = errors.New("the pooler does not offer TLS")

// sslRequest is the TLS request of the Postgres protocol: length 8, then
// the code 80877103. PgBouncer speaks this protocol: a "raw" TLS would fail.
const sslRequest = 80877103

// Step names the step where Handshake failed.
type Step string

const (
	StepWrite     Step = "write"              // sending the SSLRequest
	StepRead      Step = "reading the answer" // answer to the SSLRequest
	StepHandshake Step = "handshake"          // TLS negotiation
)

// StepError is a Handshake error, with its step. Its text is that
// of the original error.
type StepError struct {
	Step Step
	Err  error
}

func (e *StepError) Error() string { return e.Err.Error() }
func (e *StepError) Unwrap() error { return e.Err }

// Handshake sends the Postgres SSLRequest on conn then does the TLS handshake
// with cfg. The deadline of ctx applies to conn. After a successful
// handshake, Handshake closes the connection cleanly (close_notify: without
// it, PgBouncer logs "tls_sbufio_recv: read failed") without sending
// anything else; on failure, closing conn is up to the caller.
//
// Errors: ErrNoTLS if the pooler refuses TLS, otherwise a *StepError.
func Handshake(ctx context.Context, conn net.Conn, cfg *tls.Config) (tls.ConnectionState, error) {
	var none tls.ConnectionState
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	var req [8]byte
	binary.BigEndian.PutUint32(req[:4], 8)
	binary.BigEndian.PutUint32(req[4:], sslRequest)
	if _, err := conn.Write(req[:]); err != nil {
		return none, &StepError{StepWrite, err}
	}
	var reply [1]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return none, &StepError{StepRead, err}
	}
	if reply[0] != 'S' {
		return none, ErrNoTLS
	}
	tc := tls.Client(conn, cfg)
	if err := tc.HandshakeContext(ctx); err != nil {
		return none, &StepError{StepHandshake, err}
	}
	st := tc.ConnectionState()
	_ = tc.Close()
	return st, nil
}

// ProbeTimeout bounds the connection and the handshake of NotAfter, together.
const ProbeTimeout = 3 * time.Second

// NotAfter connects to the pooler and returns the end of validity of the certificate
// it presents, or nil and the failing step ("dial", "handshake" or
// "no_certificate"). The console and the server inventory use it.
//
// The chain is deliberately not verified (InsecureSkipVerify): we want to
// display the end date of the served certificate, even if expired, for another name
// or signed by an unknown authority: this is exactly what needs to be seen.
// No data is sent after the handshake (Handshake closes
// right away, with a close_notify) and only NotAfter is read: skipping
// the verification exposes nothing. The full verification remains that of
// "basalith doctor".
func NotAfter(ctx context.Context, addr string) (*time.Time, string) {
	leaf, step := Leaf(ctx, addr)
	if leaf == nil {
		return nil, step
	}
	end := leaf.NotAfter.UTC()
	return &end, ""
}

// Leaf connects to the pooler and returns the certificate it presents first
// (same unverified handshake as NotAfter), or nil and the failing step. The
// console serves it for download on a server without a domain: it cannot read
// the certificate file, which sits in a folder closed to its user.
func Leaf(ctx context.Context, addr string) (*x509.Certificate, string) {
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "dial"
	}
	defer conn.Close()
	st, err := Handshake(ctx, conn, &tls.Config{
		InsecureSkipVerify: true, // reading the certificate only, see NotAfter
		MinVersion:         tls.VersionTLS12,
	})
	if err != nil {
		return nil, "handshake"
	}
	if len(st.PeerCertificates) == 0 {
		return nil, "no_certificate"
	}
	return st.PeerCertificates[0], ""
}
