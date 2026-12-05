package install

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/certself"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/units"
)

// installedIP does a complete installation on the IP address, then makes
// the commands answer as on an installed machine.
func (fx *fixture) installedIP() Summary {
	fx.t.Helper()
	fx.inst.Host.Resolver = fakeResolver{}
	sum, err := fx.inst.Run(context.Background(), fx.ipInputs())
	require.NoError(fx.t, err)
	fx.asInstalled()
	return sum
}

func (fx *fixture) ipInputs() Inputs {
	in := fx.inputs()
	in.Domain = testPublicIP
	return in
}

func TestStepCert_IPMode(t *testing.T) {
	fx := newFixture(t)
	sum := fx.installedIP()
	assert.Zero(t, fx.obtained, "Let's Encrypt is never called")

	certPEM := []byte(fx.read(poolersetup.CertFile))
	assert.True(t, certself.Covers(certPEM, net.ParseIP(testPublicIP), time.Now()))
	assert.Equal(t, "selfsigned\n", fx.read(CertSourcePath))
	ci, err := os.Stat(filepath.Join(fx.root, poolersetup.CertFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), ci.Mode().Perm())
	ki, err := os.Stat(filepath.Join(fx.root, poolersetup.KeyFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), ki.Mode().Perm())
	fp, err := certself.Fingerprint(certPEM)
	require.NoError(t, err)
	assert.Equal(t, fp, sum.CertFingerprint)
	assert.Contains(t, fx.fake.Lines(), "systemctl enable --now "+units.CertRenewTimer, "the timer stays installed")

	var detail string
	for _, e := range ofKind(fx.drain(), StepDone) {
		if e.Step == 3 {
			detail = e.Detail
		}
	}
	assert.Equal(t, "self-signed for "+testPublicIP+" (valid until "+FormatDate(time.Now().Add(certself.Validity))+")", detail)

	// Rerun (resume, update): same certificate, same fingerprint.
	key := fx.read(poolersetup.KeyFile)
	sum2, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, string(certPEM), fx.read(poolersetup.CertFile))
	assert.Equal(t, key, fx.read(poolersetup.KeyFile))
	assert.Equal(t, fp, sum2.CertFingerprint)
	for _, e := range ofKind(fx.drain(), StepDone) {
		if e.Step == 3 {
			assert.Equal(t, "unchanged", e.Detail)
		}
	}
	assert.Zero(t, fx.obtained)
}

func TestStepCert_IPModeRegeneratesWhenDue(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	old := fx.read(poolersetup.CertFile)
	// 20 days left: replaced.
	c, k, err := certself.Generate(net.ParseIP(testPublicIP), time.Now().Add(-certself.Validity+20*24*time.Hour))
	require.NoError(t, err)
	require.NoError(t, fx.inst.Files.Write(poolersetup.CertFile, c, 0o644, "", ""))
	require.NoError(t, fx.inst.Files.Write(poolersetup.KeyFile, k, 0o640, "", ""))
	_, err = fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.NotEqual(t, string(c), fx.read(poolersetup.CertFile))
	assert.NotEqual(t, old, fx.read(poolersetup.CertFile))
	assert.Equal(t, "selfsigned\n", fx.read(CertSourcePath))
}

func TestRenewCert_SelfSigned(t *testing.T) {
	fx := newRenewFix(t, 5)
	fx.d.Config.PublicHost = testPublicIP
	c, k, err := certself.Generate(net.ParseIP(testPublicIP), time.Now().Add(-certself.Validity+5*24*time.Hour))
	require.NoError(t, err)
	require.NoError(t, fx.files.Write(poolersetup.CertFile, c, 0o644, "", ""))
	require.NoError(t, fx.files.Write(poolersetup.KeyFile, k, 0o640, "", ""))
	require.NoError(t, writeSource(fx.files, SourceSelfSigned))
	for _, force := range []bool{false, true} {
		res, err := RenewCert(context.Background(), fx.d, force)
		require.NoError(t, err)
		assert.False(t, res.Renewed)
		assert.True(t, res.SelfSigned)
	}
	assert.Empty(t, fx.order, "neither Let's Encrypt nor RELOAD")
}

func TestSummarize_SelfSigned(t *testing.T) {
	fx := newFixture(t)
	sum := fx.installedIP()
	d := HealthDeps{Files: fx.inst.Files, Config: config.Config{Settings: config.Settings{PublicHost: testPublicIP, Modules: modules.Defaults()}}}
	ov := Summarize(context.Background(), d)
	assert.Equal(t, sum.CertFingerprint, ov.CertFingerprint)
	assert.True(t, strings.Count(ov.CertFingerprint, ":") == 31)
}

func TestReconcile_SSLMode(t *testing.T) {
	ip := newFixture(t)
	ip.installedIP()
	assert.Equal(t, "require", ip.conf()["BASALITH_SSLMODE"])
	_, err := ip.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "require", ip.conf()["BASALITH_SSLMODE"])

	dom := newFixture(t)
	_, err = dom.inst.Run(context.Background(), dom.inputs())
	require.NoError(t, err)
	assert.Equal(t, "verify-full", dom.conf()["BASALITH_SSLMODE"])
}

func selfSignedRenewFix(t *testing.T, marker string) *renewFix {
	t.Helper()
	fx := newRenewFix(t, 5)
	fx.d.Config.PublicHost = testPublicIP
	c, k, err := certself.Generate(net.ParseIP(testPublicIP), time.Now())
	require.NoError(t, err)
	require.NoError(t, fx.files.Write(poolersetup.CertFile, c, 0o644, "", ""))
	require.NoError(t, fx.files.Write(poolersetup.KeyFile, k, 0o640, "", ""))
	if marker != "" {
		require.NoError(t, writeSource(fx.files, marker))
	}
	return fx
}

func TestRenewCert_SelfSignedPendingReloads(t *testing.T) {
	fx := selfSignedRenewFix(t, SourceSelfSignedPending)
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.True(t, res.Reloaded)
	assert.True(t, res.SelfSigned)
	assert.False(t, res.Renewed)
	assert.Equal(t, []string{"reload"}, fx.order)
	assert.Equal(t, SourceSelfSigned, servedSource(fx.files))

	// A failed reload keeps the marker: the next run redoes it.
	fx = selfSignedRenewFix(t, SourceSelfSignedPending)
	fx.d.Reload = func(context.Context, string) error { return errors.New("refused") }
	_, err = RenewCert(context.Background(), fx.d, false)
	require.Error(t, err)
	assert.Equal(t, SourceSelfSignedPending, servedSource(fx.files))
}

func TestRenewCert_IPModeNeverACME(t *testing.T) {
	for _, marker := range []string{"", SourceACME, SourceSelfSigned} {
		fx := selfSignedRenewFix(t, marker)
		res, err := RenewCert(context.Background(), fx.d, true)
		require.NoError(t, err, marker)
		assert.True(t, res.SelfSigned)
		assert.False(t, res.Renewed)
		assert.Empty(t, fx.order, "no Let's Encrypt, no reload (marker %q)", marker)
	}
}

func TestRenewCert_DomainWithStaleSelfSignedMarker(t *testing.T) {
	fx := selfSignedRenewFix(t, SourceSelfSigned)
	fx.d.Config.PublicHost = testDomain
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.True(t, res.Renewed)
	assert.False(t, res.SelfSigned)
	assert.Equal(t, []string{"obtain", "reload"}, fx.order)
	assert.Equal(t, SourceACME, servedSource(fx.files))
}

func TestStepCert_IPModePendingMarkerBeforeInstall(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-pgbouncer", out("running\n"), nil)
	c, _, err := certself.Generate(net.ParseIP(testPublicIP), time.Now().Add(-certself.Validity+20*24*time.Hour))
	require.NoError(t, err)
	require.NoError(t, fx.inst.Files.Write(poolersetup.CertFile, c, 0o644, "", ""))
	// The key cannot be written: the install is interrupted after the marker.
	require.NoError(t, os.Remove(filepath.Join(fx.root, poolersetup.KeyFile)))
	require.NoError(t, os.Mkdir(filepath.Join(fx.root, poolersetup.KeyFile), 0o755))
	_, err = fx.inst.Reconcile(context.Background())
	require.Error(t, err)
	assert.Equal(t, SourceSelfSignedPending+"\n", fx.read(CertSourcePath))
}

// Changing the IP of a server without a domain: --ip with another address is
// refused, naming --ip (never --domain) and the supported way.
func TestPrepare_OtherIPRefused(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	in := fx.ipInputs()
	in.Domain = "203.0.113.20"
	_, err := fx.inst.Run(context.Background(), in)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The installation started is for "+testPublicIP+".", se.Cause)
	assert.Equal(t, "Run sudo basalith install --ip "+testPublicIP+" again. To change the address, edit BASALITH_PUBLIC_HOST in "+config.DefaultFile+", then run sudo basalith install.", se.Fix)
}

// The supported way: BASALITH_PUBLIC_HOST edited by hand, then
// "sudo basalith install" (the CLI takes the address from basalith.conf):
// the steps are redone and the certificate is made for the new address.
func TestRun_IPChangedInConf_NewCertificate(t *testing.T) {
	const newIP = "203.0.113.20"
	fx := newFixture(t)
	fx.installedIP()
	old := fx.read(poolersetup.CertFile)
	conf := fx.read(config.DefaultFile)
	require.Contains(t, conf, config.KeyPublicHost+"=\""+testPublicIP+"\"")
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, config.DefaultFile),
		[]byte(strings.Replace(conf, config.KeyPublicHost+"=\""+testPublicIP+"\"", config.KeyPublicHost+"=\""+newIP+"\"", 1)), 0o600))

	saved, _, err := fx.inst.Saved()
	require.NoError(t, err)
	require.Equal(t, newIP, saved.Domain)
	in := fx.inputs()
	in.Domain = saved.Domain
	in.AdminPassword = ""
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	certPEM := []byte(fx.read(poolersetup.CertFile))
	assert.NotEqual(t, old, string(certPEM))
	assert.True(t, certself.Covers(certPEM, net.ParseIP(newIP), time.Now()))
	assert.False(t, certself.Covers(certPEM, net.ParseIP(testPublicIP), time.Now()))
	fp, err := certself.Fingerprint(certPEM)
	require.NoError(t, err)
	assert.Equal(t, fp, sum.CertFingerprint)
	assert.Equal(t, "selfsigned\n", fx.read(CertSourcePath))
}

// Behind a NAT (the IP on no interface), the summary names the address that
// nothing proved; on an interface, or with a domain, it is empty.
func TestSummary_UnprovenAddress(t *testing.T) {
	const natIP = "203.0.113.20"
	fx := newFixture(t)
	fx.inst.Host.Resolver = fakeResolver{}
	in := fx.inputs()
	in.Domain = natIP
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, natIP, sum.UnprovenAddress)
	assert.Equal(t, "Nothing proves that "+natIP+" reaches this server (it is on no network interface, normal behind NAT): test a connection from your computer.", AddressUnprovenLine(natIP))

	assert.Empty(t, newFixture(t).installedIP().UnprovenAddress, "on an interface")
	fx2 := newFixture(t)
	sum2, err := fx2.inst.Run(context.Background(), fx2.inputs())
	require.NoError(t, err)
	assert.Empty(t, sum2.UnprovenAddress, "a domain")
}

// A private address (local network, VPN) installs, and the summary says who
// can connect; a public address or a domain leaves it empty.
func TestSummary_PrivateAddress(t *testing.T) {
	const privateIP = "192.168.64.3"
	fx := newFixture(t)
	fx.inst.Host.Resolver = fakeResolver{}
	fx.inst.Host.Interfaces = func() ([]net.Addr, error) {
		return []net.Addr{
			&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
			&net.IPNet{IP: net.ParseIP(privateIP), Mask: net.CIDRMask(24, 32)},
		}, nil
	}
	in := fx.inputs()
	in.Domain = privateIP
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, privateIP, sum.PrivateAddress)
	assert.Empty(t, sum.UnprovenAddress, "on an interface")
	assert.Equal(t, "Only machines on the same local network or VPN can connect: 192.168.64.3 is a private address.", AddressPrivateLine(privateIP))

	assert.Empty(t, newFixture(t).installedIP().PrivateAddress, "a public address")
	fx2 := newFixture(t)
	sum2, err := fx2.inst.Run(context.Background(), fx2.inputs())
	require.NoError(t, err)
	assert.Empty(t, sum2.PrivateAddress, "a domain")
}

// No public address on the server: the private one is detected and the
// installation goes on with it, without --ip.
func TestDetectedIP_PrivateWhenNoPublic(t *testing.T) {
	fx := newFixture(t)
	fx.inst.Host.Resolver = fakeResolver{}
	fx.inst.Host.Interfaces = func() ([]net.Addr, error) {
		return []net.Addr{
			&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
			&net.IPNet{IP: net.ParseIP("192.168.64.3"), Mask: net.CIDRMask(24, 32)},
		}, nil
	}
	assert.Equal(t, "192.168.64.3", fx.inst.DetectedIP())
	in := fx.inputs()
	in.Domain = ""
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, "192.168.64.3", sum.PrivateAddress)

	assert.Equal(t, testPublicIP, newFixture(t).inst.DetectedIP(), "a public address wins")
}
