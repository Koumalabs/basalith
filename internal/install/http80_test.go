package install

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
)

// nginxOn80 is a site of the user listening publicly on 80.
const nginxOn80 = `tcp LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=1,fd=6))
tcp LISTEN 0 511 [::]:80 [::]:* users:(("nginx",pid=1,fd=7))
tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=2,fd=3))
tcp LISTEN 0 128 0.0.0.0:6432 0.0.0.0:* users:(("pgbouncer",pid=3,fd=3))
`

// savedOpenHTTP writes the firewall.json a previous version left in IP
// mode: port 80 opened (CloseHTTP false).
func (fx *fixture) savedOpenHTTP() {
	fx.t.Helper()
	saved, err := json.Marshal(firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432})
	require.NoError(fx.t, err)
	require.NoError(fx.t, fx.inst.Files.Write(firewall.SpecPath, saved, 0o644, "", ""))
}

// IP mode: nothing of Basalith listens on 80, the rules do not open it.
func TestStepFirewall_IPModeClosesHTTP(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	nft := fx.read(firewall.NftPath)
	assert.Contains(t, nft, "tcp dport { 6432 } accept")
	assert.NotContains(t, nft, " 80")
	var got firewall.Spec
	require.NoError(t, json.Unmarshal([]byte(fx.read(firewall.SpecPath)), &got))
	assert.True(t, got.CloseHTTP)
	assert.Empty(t, fx.conf()[config.KeyExtraPorts])
}

// A domain: 80 stays open as before.
func TestStepFirewall_DomainOpensHTTP(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 80, 6432 } accept")
}

// Review Focus 5: an IP-mode server installed by a previous version (80
// opened by Basalith's rules), the user's nginx on 80: the update keeps
// 80 open as a kept port, never closes it under the site.
func TestReconcile_IPModeKeepsSiteOn80(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	fx.savedOpenHTTP()
	fx.fake.On("ss -ltnupH", out(nginxOn80), nil)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "80", fx.conf()[config.KeyExtraPorts])
	assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 80, 6432 } accept")
	assert.Contains(t, fx.log.String(), "Port 80 stays open: nginx is listening on it")

	// The next update writes nothing more: 80 is already kept.
	digest := fx.confSettings().Digest()
	_, err = fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "80", fx.conf()[config.KeyExtraPorts])
	assert.Equal(t, digest, fx.confSettings().Digest())
}

// IP mode, nothing on 80: the update simply closes it.
func TestReconcile_IPModeNothingOn80Closes(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	fx.savedOpenHTTP()
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Empty(t, fx.conf()[config.KeyExtraPorts])
	assert.NotContains(t, fx.read(firewall.NftPath), " 80")
}

// IP mode, but the saved rules already closed 80 (installed by this
// version): a program that starts listening on 80 later is not opened
// behind the user's back.
func TestReconcile_IPModeClosedHTTPAddsNothing(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	fx.fake.On("ss -ltnupH", out(nginxOn80), nil)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Empty(t, fx.conf()[config.KeyExtraPorts])
	assert.NotContains(t, fx.read(firewall.NftPath), " 80")
}

// A domain-mode server sees no change: 80 is Basalith's, nothing is added.
func TestReconcile_DomainModeAddsNothingFor80(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("ss -ltnupH", out(nginxOn80), nil)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Empty(t, fx.conf()[config.KeyExtraPorts])
	assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 80, 6432 } accept")
}

// UFW: Basalith's rule opened 80 in IP mode, nginx listens there: the
// rule is kept (80 in the kept ports), never deleted.
func TestReconcile_IPModeUFWKeepsSiteOn80(t *testing.T) {
	fx := newFixture(t)
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere",
		"80/tcp                     ALLOW IN    Anywhere                   # basalith",
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith")
	fx.installedIP()
	fx.fake.On("ss -ltnupH", out(nginxOn80), nil)
	n := len(fx.fake.Lines())
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "80", fx.conf()[config.KeyExtraPorts])
	for _, l := range fx.since(n) {
		assert.False(t, strings.HasPrefix(l, "ufw --force delete"), l)
	}
}

// First filtering in IP mode: a site on 80 is a port to keep, like any
// other listening program (80 is no longer Basalith's).
func TestKeepCandidates_IPModeOffers80(t *testing.T) {
	fx := newFixture(t)
	fx.tableAbsent()
	fx.inst.Host.Resolver = fakeResolver{}
	fx.fake.On("ss -ltnupH", out(nginxOn80), nil)
	got, err := fx.inst.KeepCandidates(context.Background(), fx.ipInputs())
	require.NoError(t, err)
	assert.Equal(t, []Keep{tcpKeep(80, "nginx")}, got)

	// With a domain, 80 is Basalith's: not offered.
	got, err = fx.inst.KeepCandidates(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, got)
}

// The pre-check does not report a program on 80 in IP mode.
func TestWantedPorts_IPModeNo80(t *testing.T) {
	s := config.DefaultSettings()
	s.PublicHost = testPublicIP
	for _, p := range wantedPorts(s) {
		assert.NotEqual(t, 80, p.Port)
	}
	s.PublicHost = testDomain
	assert.True(t, func() bool {
		for _, p := range wantedPorts(s) {
			if p.Port == 80 {
				return true
			}
		}
		return false
	}())
}

// Doctor in IP mode: a site on 80 is not a failure, "Free port 80" is
// never shown, and the firewall is not expected to open 80.
func TestHealth_IPModePort80NotBasalith(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Config.PublicHost = testPublicIP
	fx.fake.On("ss -ltnpH", out(healthyListeners+`LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=812,fd=6))`+"\n"), nil)
	set := modules.Defaults()
	r := fx.d.checkSockets(context.Background(), set)
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	assert.NotContains(t, r.Fix, "Free port 80")
	assert.NotContains(t, r.NewCheckFixes, port80Fix)
	ports, _ := fx.d.expectedPorts(set)
	assert.NotContains(t, ports, 80)

	// With a domain, the same nginx is still reported.
	fx.d.Config.PublicHost = testDomain
	r = fx.d.checkSockets(context.Background(), set)
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Fix, "Free port 80")
}
