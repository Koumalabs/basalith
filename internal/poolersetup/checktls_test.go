package poolersetup_test

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/poolersetup"
)

// countingConn counts the bytes read, one at a time: the handshake reads
// only its own records, not the alert that follows them.
type countingConn struct {
	net.Conn
	n atomic.Int64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p[:min(len(p), 1)])
	c.n.Add(int64(n))
	return n, err
}

// On the VM, a probe that closes the connection without close_notify makes
// PgBouncer write "WARNING tls_sbufio_recv: read failed: ...unexpected eof while
// reading", counted as a pooler error at each update. The probe
// must finish the negotiation cleanly: after the handshake, the server
// still receives a record (the close_notify alert) before the end.
func TestCheckTLS_SendsCloseNotify(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	cert := srv.TLS.Certificates[0]
	srv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	after := make(chan int64, 1)
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		cc := &countingConn{Conn: raw}
		req := make([]byte, 8)
		if _, err := io.ReadFull(cc, req); err != nil {
			return
		}
		_, _ = cc.Write([]byte{'S'})
		tc := tls.Server(cc, &tls.Config{Certificates: []tls.Certificate{cert}})
		if tc.Handshake() != nil {
			return
		}
		n := cc.n.Load()
		_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.Copy(io.Discard, tc)
		after <- cc.n.Load() - n
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, poolersetup.CheckTLS(context.Background(), port))
	select {
	case n := <-after:
		require.Positive(t, n, "no byte after the handshake: connection closed without close_notify")
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not see the end of the connection")
	}
}

// A peer that hangs up right after the handshake (RST) makes
// sending close_notify fail: TLS is served nonetheless, the probe must succeed
// (like the doctor one), otherwise apply fails and the update rolls
// back for nothing.
func TestCheckTLS_PeerResetAfterHandshakeIsSuccess(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	cert := srv.TLS.Certificates[0]
	srv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			req := make([]byte, 8)
			if _, err := io.ReadFull(raw, req); err != nil {
				raw.Close()
				continue
			}
			_, _ = raw.Write([]byte{'S'})
			tc := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, MaxVersion: tls.VersionTLS12})
			_ = tc.Handshake()
			_ = raw.(*net.TCPConn).SetLinger(0) // closed by RST
			raw.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	for i := range 20 {
		require.NoError(t, poolersetup.CheckTLS(context.Background(), port), "attempt %d", i)
	}
}
