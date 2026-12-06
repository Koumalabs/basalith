package install

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/certself"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

// valkeyProg: the program name of Valkey, as ss writes it (the container
// shares the host network).
const valkeyProg = "valkey-server"

// cachePort: the Valkey TLS port with the cache module, 0 without.
func (d HealthDeps) cachePort(set modules.Set) int {
	if !set.On(modules.Cache) {
		return 0
	}
	return d.Config.Settings.WithDefaultPorts().CachePort
}

func (d HealthDeps) cacheSafe(ctx context.Context) error {
	if d.CacheSafe != nil {
		return d.CacheSafe(ctx)
	}
	socket := d.Config.ValkeySocket
	if socket == "" {
		socket = cachesetup.Socket
	}
	a, err := cache.Dial(ctx, socket, d.Config.ValkeyAdminPassword)
	if err != nil {
		return err
	}
	defer a.Close()
	return a.CheckSafe(ctx)
}

// checkCache (cache module): Valkey serves TLS on the cache port, like a
// client sees it, listens in clear nowhere, and passes cache.CheckSafe
// (default user off, basalith-admin present, memory limited, port 0).
func (d HealthDeps) checkCache(ctx context.Context) hostcheck.Result {
	const id, title = "cache", "Cache"
	port := d.Config.Settings.WithDefaultPorts().CachePort
	var probs, fixes []string
	add := func(prob, fix string) { probs = append(probs, prob); fixes = append(fixes, fix) }

	version, tlsProb, tlsFix := d.cacheHandshake(ctx, port)
	if tlsProb != "" {
		add(tlsProb, tlsFix)
	}
	if ls, err := d.listeners(ctx); err == nil {
		for _, l := range ls {
			if l.prog == valkeyProg && l.port != port {
				add("Valkey listens without TLS on "+l.raw,
					"Run sudo basalith install again: it rewrites "+cachesetup.ConfPath+" (port 0) and restarts Valkey.")
			}
		}
	}
	cctx, cancel := context.WithTimeout(ctx, tlsTimeout)
	defer cancel()
	if err := d.cacheSafe(cctx); err != nil {
		msg := system.Redact(shortErr(err), []string{d.Config.ValkeyAdminPassword})
		var fix string
		switch {
		case cache.IsACLProblem(err):
			fix = "Run sudo basalith install again: it turns the default user off and puts basalith-admin back, keeping the cache users."
		case strings.Contains(msg, "maxmemory") || strings.Contains(msg, "without TLS"):
			fix = "Run sudo basalith install again: it rewrites " + cachesetup.ConfPath + " and restarts Valkey."
		default:
			msg = "cannot check Valkey through its admin socket: " + msg
			fix = "Look at sudo docker logs --tail 50 " + cachesetup.Container + ", then run sudo basalith install again."
		}
		add(msg, fix)
	}
	if len(probs) > 0 {
		return bad(id, title, strings.Join(probs, "; "), strings.Join(dedup(fixes), " "))
	}
	return good(id, title, fmt.Sprintf("%s on port %d · default user off, memory limited, no port in clear", version, port))
}

// cacheHandshake does a TLS handshake with Valkey on the public address,
// like an app: the certificate must be valid for the domain, or, in IP mode,
// be the one on disk. It returns the TLS version, or the problem and its fix.
func (d HealthDeps) cacheHandshake(ctx context.Context, port int) (version, prob, fix string) {
	addr := net.JoinHostPort(d.Config.PublicHost, strconv.Itoa(port))
	portFix := "Check that port " + strconv.Itoa(port) + " is open at your host and that Valkey is running (sudo docker ps)."
	cctx, cancel := context.WithTimeout(ctx, tlsTimeout)
	defer cancel()
	conn, err := d.dial(cctx, addr)
	if err != nil {
		return "", "cannot connect to " + addr + ": " + shortErr(err), portFix
	}
	defer conn.Close()
	ipMode := IPMode(d.Config.Settings)
	cfg := &tls.Config{ServerName: d.Config.PublicHost, MinVersion: tls.VersionTLS12, RootCAs: d.RootCAs}
	if ipMode {
		cfg = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true} //nolint:gosec // pinned by fingerprint below
	}
	tc := tls.Client(conn, cfg)
	err = tc.HandshakeContext(cctx)
	var rh tls.RecordHeaderError
	switch {
	case errors.As(err, &rh):
		return "", "Valkey answers without TLS on " + addr,
			"Run sudo basalith install again: it rewrites " + cachesetup.ConfPath + " (tls-port " + strconv.Itoa(port) + ") and restarts Valkey."
	case err != nil:
		return "", "TLS handshake with " + addr + " refused: " + shortErr(err),
			"If the certificate is the cause, run sudo basalith cert renew --force; otherwise look at sudo docker logs --tail 50 " + cachesetup.Container + "."
	}
	st := tc.ConnectionState()
	_ = tc.Close()
	if ipMode {
		want, err := d.Files.Read(cachesetup.CertFile)
		if err != nil {
			return "", "certificate unreadable in " + cachesetup.CertFile, certFix
		}
		wantFP, err := certself.Fingerprint(want)
		if err != nil || len(st.PeerCertificates) == 0 {
			return "", "certificate unreadable in " + cachesetup.CertFile, certFix
		}
		gotFP, err := certself.Fingerprint(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: st.PeerCertificates[0].Raw}))
		if err != nil || gotFP != wantFP {
			return "", "Valkey serves another certificate than " + cachesetup.CertFile,
				"Run sudo basalith cert reload: Valkey reads the certificate again."
		}
	}
	return tlsName(st.Version), "", ""
}

// joinAnd writes "a", "a and b", "a, b and c".
func joinAnd(xs []string) string {
	if len(xs) <= 1 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}
