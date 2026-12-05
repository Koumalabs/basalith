package install

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/certself"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
)

// ipHealthFix turns the health fixture into an IP-mode server: the file and the
// pooler both hold a self-signed certificate on the IP.
func ipHealthFix(t *testing.T) (*healthFix, []byte) {
	t.Helper()
	fx := newHealthFix(t)
	cert, key, err := certself.Generate(net.ParseIP(testPublicIP), time.Now())
	require.NoError(t, err)
	fx.d.Config.PublicHost = testPublicIP
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, poolersetup.CertFile), cert, 0o644))
	ln := poolerStub(t, cert, key, 'S', 0)
	fx.d.Dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, ln.Addr().String())
	}
	return fx, cert
}

func TestHealth_IPMode_NoBlockingFailure(t *testing.T) {
	fx, _ := ipHealthFix(t)
	rs := Health(context.Background(), fx.d)
	for _, r := range rs {
		assert.False(t, r.Status == hostcheck.Failed && r.Blocking, "%s: %s", r.ID, r.Detail)
	}
	assert.False(t, Blocked(rs))
	for _, r := range rs {
		assert.NotEqual(t, "dns", r.ID)
	}
	assert.Equal(t, hostcheck.OK, byID(t, rs, "address").Status)
	n := byID(t, rs, "domain")
	assert.Equal(t, "Domain", n.Title)
	assert.False(t, n.Blocking)
	assert.Equal(t, "none: connections are encrypted, but applications cannot verify this server", n.Detail)
	assert.Equal(t, "Add a domain: console, Server > Domain, or sudo basalith domain set <domain>.", n.Fix)
}

// An IP host with the certificate module off (provided certificate): the
// address check, never DNS on an IP literal, and no domain note (not IP mode).
func TestHealth_IPHostModuleOff_AddressNotDNS(t *testing.T) {
	for _, ip := range []string{testPublicIP, "2001:db8::10"} {
		fx, _ := ipHealthFix(t)
		fx.d.Config.PublicHost = ip
		set := modules.Defaults()
		set[modules.Certificate] = false
		fx.d.Config.Modules = set
		rs := Health(context.Background(), fx.d)
		for _, r := range rs {
			assert.NotEqual(t, "dns", r.ID, ip)
			assert.NotEqual(t, "domain", r.ID, ip)
		}
		byID(t, rs, "address")
	}
}

func TestHealth_DomainMode_HasNoDomainNote(t *testing.T) {
	rs := Health(context.Background(), newHealthFix(t).d)
	for _, r := range rs {
		assert.NotEqual(t, "domain", r.ID)
		assert.NotEqual(t, "address", r.ID)
	}
}

func TestCheckTLS_SelfSignedPinned(t *testing.T) {
	t.Run("same certificate", func(t *testing.T) {
		fx, cert := ipHealthFix(t)
		fp, err := certself.Fingerprint(cert)
		require.NoError(t, err)
		r, served := fx.d.checkTLS(context.Background())
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Contains(t, r.Detail, "self-signed certificate served (fingerprint "+fp[:23]+"…)")
		assert.False(t, served.IsZero())
	})
	t.Run("another certificate", func(t *testing.T) {
		fx, _ := ipHealthFix(t)
		other, _, err := certself.Generate(net.ParseIP(testPublicIP), time.Now())
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(fx.root, poolersetup.CertFile), other, 0o644))
		r, _ := fx.d.checkTLS(context.Background())
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.True(t, r.Blocking)
		assert.Equal(t, "PgBouncer serves another certificate than "+poolersetup.CertFile, r.Detail)
		assert.Equal(t, "Run sudo basalith cert renew.", r.Fix)
	})
}

func TestCheckCert_SelfSignedReloadPending(t *testing.T) {
	fx, _ := ipHealthFix(t)
	// PgBouncer still serves the old certificate, the file holds a newer one.
	newer, _, err := certself.Generate(net.ParseIP(testPublicIP), time.Now().Add(24*time.Hour))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, poolersetup.CertFile), newer, 0o644))
	require.NoError(t, writeSource(fx.d.Files, SourceSelfSignedPending))
	r := byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "PgBouncer still serves the old one")
	assert.Contains(t, r.Fix, "sudo basalith cert renew")
}

// Stopped between the certificate install and basalith.conf (domain set):
// the file holds the Let's Encrypt certificate, PgBouncer may still serve the
// self-signed one. cert renew does nothing there; domain set finishes it.
func TestCheckTLS_DomainSetUnfinished(t *testing.T) {
	for _, marker := range []string{SourceACME, SourceACMEPending} {
		t.Run(marker, func(t *testing.T) {
			fx, _ := ipHealthFix(t)
			le, _, _, err := selfSigned(t, testDomain, time.Now().Add(90*24*time.Hour))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(fx.root, poolersetup.CertFile), le, 0o644))
			require.NoError(t, writeSource(fx.d.Files, marker))
			r, _ := fx.d.checkTLS(context.Background())
			assert.Equal(t, hostcheck.Failed, r.Status)
			assert.Equal(t, "Run sudo basalith domain set "+testDomain+" again to finish.", r.Fix)
		})
	}
	t.Run("domain unknown", func(t *testing.T) {
		fx, _ := ipHealthFix(t)
		other, _, err := certself.Generate(net.ParseIP(testPublicIP), time.Now())
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(fx.root, poolersetup.CertFile), other, 0o644))
		require.NoError(t, writeSource(fx.d.Files, SourceACMEPending))
		r, _ := fx.d.checkTLS(context.Background())
		assert.Equal(t, DomainFinishAnyFix, r.Fix)
	})
	t.Run("self-signed marker keeps cert renew", func(t *testing.T) {
		fx, _ := ipHealthFix(t)
		other, _, err := certself.Generate(net.ParseIP(testPublicIP), time.Now())
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(fx.root, poolersetup.CertFile), other, 0o644))
		require.NoError(t, writeSource(fx.d.Files, SourceSelfSignedPending))
		r, _ := fx.d.checkTLS(context.Background())
		assert.Equal(t, "Run sudo basalith cert renew.", r.Fix)
	})
}
