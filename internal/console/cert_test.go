package console

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/certself"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
)

// fakeClock: a clock the test advances.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func countingProbe(n *int, end *time.Time) func(context.Context) (*time.Time, []byte) {
	return func(context.Context) (*time.Time, []byte) { *n++; return end, nil }
}

func TestCertCache_OneHandshakePerHour(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)}
	end := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	var n int
	c := &certStatus{mode: "letsencrypt", probe: countingProbe(&n, &end), now: clk.now}

	got := c.Status(context.Background())
	assert.Equal(t, "letsencrypt", got.Mode)
	require.NotNil(t, got.NotAfter)
	assert.Equal(t, end, *got.NotAfter)

	clk.t = clk.t.Add(10 * time.Minute)
	got = c.Status(context.Background())
	require.NotNil(t, got.NotAfter)
	assert.Equal(t, 1, n, "a single handshake within the hour")

	clk.t = clk.t.Add(51 * time.Minute)
	c.Status(context.Background())
	assert.Equal(t, 2, n, "new handshake after an hour")
}

// A failure is kept for an hour, like a success: the pooler is not
// queried on every console poll.
func TestCertCache_FailureCached(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)}
	var n int
	c := &certStatus{mode: "provided", probe: countingProbe(&n, nil), now: clk.now}
	assert.Nil(t, c.Status(context.Background()).NotAfter)
	clk.t = clk.t.Add(30 * time.Minute)
	got := c.Status(context.Background())
	assert.Equal(t, "provided", got.Mode)
	assert.Nil(t, got.NotAfter)
	assert.Equal(t, 1, n)
}

func TestNewCertStatus_Mode(t *testing.T) {
	base := config.Config{PublicHost: "db.exemple.fr", PoolerPort: 6432, SSLMode: "verify-full"}

	cfg := base
	cfg.Modules = modules.Set{modules.Certificate: true}
	assert.Equal(t, "letsencrypt", newCertStatus(cfg, slog.New(slog.DiscardHandler)).mode)

	cfg.Modules = modules.Set{modules.Certificate: false}
	assert.Equal(t, "provided", newCertStatus(cfg, slog.New(slog.DiscardHandler)).mode)

	// sslmode=disable: no certificate, no handshake.
	cfg.SSLMode = "disable"
	c := newCertStatus(cfg, slog.New(slog.DiscardHandler))
	var n int
	c.probe = countingProbe(&n, nil)
	got := c.Status(context.Background())
	assert.Equal(t, "none", got.Mode)
	assert.Nil(t, got.NotAfter)
	assert.Zero(t, n)
}

// A read failure is logged with its step, with no address or error text.
func TestNewCertStatus_LogsFailedStep(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	var buf bytes.Buffer
	cfg := config.Config{PublicHost: "127.0.0.1", SSLMode: "verify-full"}
	cfg.PoolerPort, _ = strconv.Atoi(port)
	c := newCertStatus(cfg, slog.New(slog.NewTextHandler(&buf, nil)))
	assert.Nil(t, c.Status(context.Background()).NotAfter)
	assert.Contains(t, buf.String(), "step=dial")
	assert.NotContains(t, buf.String(), "127.0.0.1")
	assert.NotContains(t, buf.String(), "refused")
}

// Self-signed: the fingerprint and the PEM come from the handshake leaf, with
// no file to read, and share the one-hour cache.
func TestCertStatus_LeafFromHandshake(t *testing.T) {
	certPEM, _, err := certself.Generate(net.ParseIP("203.0.113.7"), time.Now())
	require.NoError(t, err)
	want, err := certself.Fingerprint(certPEM)
	require.NoError(t, err)
	var n int
	end := time.Now().Add(time.Hour)
	probe := func(context.Context) (*time.Time, []byte) { n++; return &end, certPEM }
	c := &certStatus{mode: "selfsigned", probe: probe, now: time.Now}
	assert.Equal(t, want, c.Status(context.Background()).Fingerprint)
	assert.Equal(t, certPEM, c.PEM(context.Background()))
	assert.Equal(t, 1, n, "one handshake for status and download")

	c = &certStatus{mode: "letsencrypt", probe: probe, now: time.Now}
	assert.Empty(t, c.Status(context.Background()).Fingerprint)
	assert.Nil(t, c.PEM(context.Background()))
}

func TestCertStatus_NoLeaf(t *testing.T) {
	var n int
	c := &certStatus{mode: "selfsigned", probe: countingProbe(&n, nil), now: time.Now}
	assert.Empty(t, c.Status(context.Background()).Fingerprint)
	assert.Nil(t, c.PEM(context.Background()))
}
