package console

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func notThere() error {
	return &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EADDRNOTAVAIL)}
}

// stubListen replaces listen for the test and speeds up the retries.
func stubListen(t *testing.T, f func(addr string) (net.Listener, error)) {
	t.Helper()
	oldL, oldE, oldF := listen, retryEvery, retryFor
	listen = func(_ context.Context, addr string) (net.Listener, error) { return f(addr) }
	retryEvery, retryFor = 10*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { listen, retryEvery, retryFor = oldL, oldE, oldF })
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestServe_RetriesLateAddress(t *testing.T) {
	real, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var tries atomic.Int32
	stubListen(t, func(string) (net.Listener, error) {
		if tries.Add(1) < 3 {
			return nil, notThere()
		}
		return real, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, []string{"100.64.0.10:7400"}, http.NotFoundHandler(), false, slog.New(slog.DiscardHandler))
	}()
	require.Eventually(t, func() bool {
		resp, err := http.Get("http://" + real.Addr().String() + "/")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return true
	}, 5*time.Second, 10*time.Millisecond)
	assert.EqualValues(t, 3, tries.Load())
	cancel()
	require.NoError(t, <-done)
}

func TestServe_AbandonsNeverBoundAddressAndKeepsOthers(t *testing.T) {
	good, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	stubListen(t, func(addr string) (net.Listener, error) {
		if addr == "100.64.0.10:7400" {
			return nil, notThere()
		}
		return good, nil
	})
	var logs syncBuf
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, []string{"127.0.0.1:7400", "100.64.0.10:7400"}, http.NotFoundHandler(), false, slog.New(slog.NewTextHandler(&logs, nil)))
	}()
	// Wait for the address to be dropped, then check that the other still serves.
	require.Eventually(t, func() bool { return bytes.Count([]byte(logs.String()), []byte("dropped")) >= 1 }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	resp, err := http.Get("http://" + good.Addr().String() + "/")
	require.NoError(t, err)
	resp.Body.Close()
	select {
	case err := <-done:
		t.Fatalf("Serve stopped: %v", err)
	default:
	}
	cancel()
	require.NoError(t, <-done)
	assert.Equal(t, 1, bytes.Count([]byte(logs.String()), []byte("dropped")), "a single dropped message: %s", logs.String())
}

func TestServe_ErrorsWhenNothingEverBinds(t *testing.T) {
	stubListen(t, func(string) (net.Listener, error) { return nil, notThere() })
	err := serve(t.Context(), []string{"100.64.0.10:7400"}, http.NotFoundHandler(), false, slog.New(slog.DiscardHandler))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "100.64.0.10:7400")
}

func TestServe_OtherBindErrorsFailFast(t *testing.T) {
	good, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var tries atomic.Int32
	stubListen(t, func(addr string) (net.Listener, error) {
		tries.Add(1)
		if addr == "100.64.0.10:7400" {
			return nil, &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
		}
		return good, nil
	})
	start := time.Now()
	err = serve(t.Context(), []string{"127.0.0.1:7400", "100.64.0.10:7400"}, http.NotFoundHandler(), false, slog.New(slog.DiscardHandler))
	require.ErrorIs(t, err, syscall.EADDRINUSE)
	assert.EqualValues(t, 2, tries.Load(), "no new attempt")
	assert.Less(t, time.Since(start), retryFor)
	_, err = net.Dial("tcp", good.Addr().String())
	assert.Error(t, err, "the already open listener is closed")
}

func TestServe_CancelDuringRetryStops(t *testing.T) {
	stubListen(t, func(string) (net.Listener, error) { return nil, notThere() })
	retryFor = time.Hour
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.NoError(t, serve(ctx, []string{"100.64.0.10:7400"}, http.NotFoundHandler(), false, slog.New(slog.DiscardHandler)))
}

func TestServe_CancelClosesBoundListenerWhileOtherRetries(t *testing.T) {
	good, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	stubListen(t, func(addr string) (net.Listener, error) {
		if addr == "100.64.0.10:7400" {
			return nil, notThere()
		}
		return good, nil
	})
	retryFor = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, []string{"127.0.0.1:7400", "100.64.0.10:7400"}, http.NotFoundHandler(), false, slog.New(slog.DiscardHandler))
	}()
	require.Eventually(t, func() bool {
		resp, err := http.Get("http://" + good.Addr().String() + "/")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return true
	}, 5*time.Second, 10*time.Millisecond)
	cancel()
	require.NoError(t, <-done)
	_, err = net.Dial("tcp", good.Addr().String())
	assert.Error(t, err)
}
