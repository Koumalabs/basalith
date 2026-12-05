package console

import (
	"context"
	"encoding/pem"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/basalith/basalith/internal/api"
	"github.com/basalith/basalith/internal/certself"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/tlsprobe"
)

const (
	// certTTL: lifetime of a read of the served certificate. The console
	// polls /api/v1/server every 15 s: without a cache, every poll
	// would make a handshake with the pooler.
	certTTL = time.Hour
)

// certStatus returns the state of the certificate served by the pooler, read at most once
// per hour. A failure is kept like a success: a pooler that is down
// is not queried on every poll.
type certStatus struct {
	mode  string                                         // "letsencrypt", "provided", "selfsigned" or "none"
	probe func(ctx context.Context) (*time.Time, []byte) // end date (nil: unreadable), PEM of the served leaf
	now   func() time.Time

	mu   sync.Mutex
	at   time.Time // date of the last read
	done bool      // a read happened
	end  *time.Time
	pem  []byte // PEM of the served leaf, kept in selfsigned mode only
	fp   string // its fingerprint
}

// newCertStatus reads the mode from the configuration (config.Config.CertMode);
// the end date comes from tlsprobe.NotAfter. A read failure is
// logged with its step only (no address, no error text).
func newCertStatus(cfg config.Config, log *slog.Logger) *certStatus {
	mode := cfg.CertMode()
	addr := net.JoinHostPort(cfg.PublicHost, strconv.Itoa(cfg.PoolerPort))
	return &certStatus{
		mode: mode,
		probe: func(ctx context.Context) (*time.Time, []byte) {
			leaf, step := tlsprobe.Leaf(ctx, addr)
			if leaf == nil {
				log.Warn("pooler certificate unreadable", "step", step)
				return nil, nil
			}
			end := leaf.NotAfter.UTC()
			return &end, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})
		},
		now: time.Now,
	}
}

// refresh reads the certificate if the cache is stale. The lock is held during
// the handshake (3 s at most): simultaneous requests wait for the same read
// instead of each starting their own. The caller holds c.mu.
func (c *certStatus) refresh(ctx context.Context) {
	now := c.now()
	if c.done && now.Sub(c.at) < certTTL {
		return
	}
	// Without the request's cancellation: a client that leaves must not
	// make a failure be kept for an hour.
	end, leaf := c.probe(context.WithoutCancel(ctx))
	c.end, c.pem, c.fp = end, nil, ""
	if c.mode == "selfsigned" && leaf != nil {
		if fp, err := certself.Fingerprint(leaf); err == nil {
			c.pem, c.fp = leaf, fp
		}
	}
	c.at, c.done = now, true
}

// Status returns the mode and the end of validity of the served certificate.
func (c *certStatus) Status(ctx context.Context) api.CertInfo {
	if c.mode == "none" {
		return api.CertInfo{Mode: c.mode}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refresh(ctx)
	return api.CertInfo{Mode: c.mode, NotAfter: c.end, Fingerprint: c.fp}
}

// PEM returns the served self-signed certificate, nil in any other mode or
// when the pooler did not present one.
func (c *certStatus) PEM(ctx context.Context) []byte {
	if c.mode != "selfsigned" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refresh(ctx)
	return c.pem
}
