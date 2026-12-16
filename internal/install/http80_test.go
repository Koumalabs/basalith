package install

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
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

// Review fix 1: the binary is updated but no update ran yet (firewall.json
// still opens 80), nginx on 80: "firewall open 8080" rebuilds the rules
// from basalith.conf and keeps 80, never closes it under the site.
func TestSetFirewallPort_IPModeKeepsSiteOn80(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	fx.savedOpenHTTP()
	fx.fake.On("ss -ltnupH", out(nginxOn80), nil)
	require.NoError(t, fx.setPort("8080", true))
	assert.Equal(t, "80,8080", fx.conf()[config.KeyExtraPorts])
	assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 80, 6432, 8080 } accept")
	assert.Contains(t, fx.log.String(), "Port 80 stays open: nginx is listening on it")
	fx.digestInLine()
}

// In the same state, "firewall close 80/tcp" closes it: the loaded rules
// open it, so it is not "not open", and it is not kept.
func TestSetFirewallPort_IPModeClose80(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	fx.savedOpenHTTP()
	fx.fake.On("ss -ltnupH", out(nginxOn80), nil)
	require.NoError(t, fx.setPort("80/tcp", false))
	assert.Empty(t, fx.conf()[config.KeyExtraPorts])
	assert.NotContains(t, fx.read(firewall.NftPath), " 80")
	assert.True(t, fx.savedFirewall().CloseHTTP)

	// Now closed: a second close says so.
	assert.ErrorIs(t, fx.setPort("80/tcp", false), ErrPortNotOpen)
}

// Review fix 2: install --close 80/tcp is honoured, 80 is not kept.
func TestRun_IPModeClosePorts80NotKept(t *testing.T) {
	fx := newFixture(t)
	fx.installedIP()
	fx.savedOpenHTTP()
	fx.fake.On("ss -ltnupH", out(nginxOn80), nil)
	in := fx.ipInputs()
	// A changed setting: the firewall step is replayed.
	in.ExtraPorts = []int{8443}
	in.ClosePorts = []firewall.PortProto{{Port: 80, Proto: "tcp"}}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, "8443", fx.conf()[config.KeyExtraPorts])
	assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 6432, 8443 } accept")

	// Without --close, the same run keeps it.
	in.ClosePorts = nil
	in.ExtraPorts = []int{8444}
	fx.savedOpenHTTP()
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, "80,8444", fx.conf()[config.KeyExtraPorts])
}

// Review fix 3: switching from IP mode to a domain ("domain set") opens
// 80 again in the rules, before Let's Encrypt tests it.
func TestAddDomain_ReopensHTTP(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	require.NotContains(t, fx.read(firewall.NftPath), " 80")
	fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
		assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 80, 6432 } accept", "80 open for the test")
		return nil
	}
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	require.NoError(t, err)
	assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 80, 6432 } accept")
	assert.False(t, fx.savedFirewall().CloseHTTP)
	assert.Empty(t, fx.conf()[config.KeyExtraPorts])
}

// The switch fails: the rules go back to IP mode, 80 closed.
func TestAddDomain_FailureClosesHTTPAgain(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
		return errors.New("urn:ietf:params:acme:error:connection: timeout during connect")
	}
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	require.Error(t, err)
	assert.NotContains(t, fx.read(firewall.NftPath), " 80")
	assert.True(t, fx.savedFirewall().CloseHTTP)
}

// probeFails makes the SSH probe fail on the calls listed (1-based).
func (fx *fixture) probeFails(calls ...int) {
	n := 0
	fx.inst.hooks.sshProbe = func(int) func(context.Context) error {
		return func(context.Context) error {
			n++
			if slices.Contains(calls, n) {
				return errors.New("ssh: no answer")
			}
			return nil
		}
	}
}

// Fix round 2, 1: the rules still open 80 (binary swapped, no update yet)
// and nginx is on it: "domain set" does not touch the rules, so a failed
// switch never closes 80 under the site.
func TestAddDomain_RulesOpen80LeftAsTheyAre(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	fx.savedOpenHTTP()
	fx.fake.On("ss -ltnupH", out(nginxOn80), nil)
	before := fx.read(firewall.SpecPath)
	fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
		return errors.New("urn:ietf:params:acme:error:connection: timeout during connect")
	}
	n := len(fx.fake.Lines())
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	require.Error(t, err)
	assert.Equal(t, before, fx.read(firewall.SpecPath), "80 still open in the saved rules")
	assert.False(t, fx.savedFirewall().CloseHTTP)
	assert.NotContains(t, fx.since(n), fwLoad, "no reload")
}

// Fix round 2, 2: opening 80 fails (SSH probe), the previous rules are
// loaded again: nothing changed, 80 closed.
func TestAddDomain_ReopenFailsPutsRulesBack(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	fx.probeFails(1)
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "Port 80 could not be opened for Let's Encrypt: ")
	assert.True(t, strings.HasSuffix(se.Cause, "The server keeps its IP address: nothing changed."), se.Cause)
	assert.True(t, fx.savedFirewall().CloseHTTP)
	assert.Equal(t, testPublicIP, fx.conf()[config.KeyPublicHost])
}

// Opening 80 fails and the previous rules cannot be loaded again: the
// error says the server is not filtered, never "nothing changed".
func TestAddDomain_ReopenAndRollbackFail(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	fx.probeFails(1, 2)
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.NotContains(t, se.Cause, "nothing changed")
	assert.Contains(t, se.Cause, "the server is not filtered until sudo basalith install has succeeded")
	assert.Equal(t, "Run sudo basalith install now: it loads the firewall rules again.", se.Fix)
}

// The switch fails after 80 was opened, and the rules of IP mode cannot be
// loaded again: the same warning.
func TestAddDomain_RollbackAfterCertFailureFails(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	fx.probeFails(2)
	fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
		return errors.New("urn:ietf:params:acme:error:connection: timeout during connect")
	}
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "Let's Encrypt cannot reach this server on port 80")
	assert.NotContains(t, se.Cause, "nothing changed")
	assert.Contains(t, se.Cause, "the server is not filtered until sudo basalith install has succeeded")
	assert.Equal(t, "Run sudo basalith install now: it loads the firewall rules again.", se.Fix)
}

// Fix round 2, 3: the firewall state cannot be read: nothing changed.
func TestAddDomain_FirewallUnreadable(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	fx.fake.On("nft list table inet basalith", system.Result{}, exitErr(1, "Error: Operation not permitted"))
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "Cannot read the state of the firewall: ")
	assert.True(t, strings.HasSuffix(se.Cause, "The server keeps its IP address: nothing changed."), se.Cause)
}
