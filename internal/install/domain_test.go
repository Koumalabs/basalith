package install

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// dnsResolver answers A and AAAA, and notes each lookup in calls.
type dnsResolver struct {
	a, aaaa []net.IP
	mu      *sync.Mutex
	calls   *[]string
}

func (r dnsResolver) LookupIP(_ context.Context, network, _ string) ([]net.IP, error) {
	if r.calls != nil {
		r.mu.Lock()
		*r.calls = append(*r.calls, "dns")
		r.mu.Unlock()
	}
	ips := r.a
	if network == "ip6" {
		ips = r.aaaa
	}
	if len(ips) == 0 {
		return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
	}
	return ips, nil
}

func ips(s ...string) []net.IP {
	var out []net.IP
	for _, v := range s {
		out = append(out, net.ParseIP(v))
	}
	return out
}

// ipServer is an installed server without a domain (IP mode), PgBouncer
// running, whose domain testDomain points to its address.
func (fx *fixture) ipServer() {
	fx.t.Helper()
	fx.installedIP()
	fx.drain()
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-pgbouncer", out("running\n"), nil)
	fx.inst.hooks.reload = func(context.Context, string) error { return nil }
	fx.inst.Host.Resolver = dnsResolver{a: ips(testPublicIP)}
}

// ipFiles: the files that make IP mode, byte for byte.
func (fx *fixture) ipFiles() map[string]string {
	fx.t.Helper()
	m := map[string]string{}
	for _, p := range []string{config.DefaultFile, poolersetup.CertFile, poolersetup.KeyFile, CertSourcePath, StatePath} {
		m[p] = fx.read(p)
	}
	return m
}

func TestAddDomain_RefusesOutsideIPMode(t *testing.T) {
	dom := newFixture(t)
	dom.installed()
	_, err := dom.inst.AddDomain(context.Background(), "other.exemple.com", DomainOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "This server already has a domain ("+testDomain+"). Changing it is not supported.", se.Cause)

	off := newFixture(t)
	s := off.settings()
	s.PublicHost = testPublicIP
	s.Modules[modules.Certificate] = false
	s.TLSCertFile, s.TLSKeyFile = providedCert, providedKey
	off.writeConf(confWith(s, nil))
	_, err = off.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The certificate module is off: your certificate is managed outside Basalith.", se.Cause)
}

func TestAddDomain_RefusesInvalidDomain(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	before := fx.ipFiles()
	for _, d := range []string{"", "localhost", testPublicIP, "db exemple.com"} {
		_, err := fx.inst.AddDomain(context.Background(), d, DomainOptions{})
		var se *StepError
		require.ErrorAs(t, err, &se, d)
		assert.Contains(t, se.Cause, "is not a valid domain name", d)
	}
	assert.Equal(t, before, fx.ipFiles())
	assert.Zero(t, fx.obtained)
}

func TestCheckDomainDNS(t *testing.T) {
	// The stored IP is on no interface (NAT): only the comparison with it counts.
	h := hostcheck.Host{Interfaces: func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("10.0.0.5"), Mask: net.CIDRMask(8, 32)}}, nil
	}}
	ctx := context.Background()

	h.Resolver = dnsResolver{a: ips(testPublicIP)}
	r := CheckDomainDNS(ctx, h, testDomain, testPublicIP)
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)

	h.Resolver = dnsResolver{a: ips("198.51.100.7")}
	r = CheckDomainDNS(ctx, h, testDomain, testPublicIP)
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "Point the A record of "+testDomain+" to "+testPublicIP+", then check again.", r.Fix)
	assert.Contains(t, r.Detail, "198.51.100.7")

	h.Resolver = dnsResolver{}
	r = CheckDomainDNS(ctx, h, testDomain, testPublicIP)
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "Point the A record of "+testDomain+" to "+testPublicIP+", then check again.", r.Fix)

	h.Resolver = dnsResolver{a: ips("104.16.1.1")}
	r = CheckDomainDNS(ctx, h, testDomain, testPublicIP)
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "Cloudflare proxy")
	assert.Equal(t, "Switch the record to \"DNS only\" (grey cloud), then check again.", r.Fix)

	// An AAAA record that is not this server.
	h.Resolver = dnsResolver{a: ips(testPublicIP), aaaa: ips("2001:db8::99")}
	r = CheckDomainDNS(ctx, h, testDomain, testPublicIP)
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "Delete the AAAA record of "+testDomain+" (or point it to this server), then check again.", r.Fix)

	// Stored IPv6: the AAAA record is compared with it.
	h.Resolver = dnsResolver{aaaa: ips("2001:db8::10")}
	r = CheckDomainDNS(ctx, h, testDomain, "2001:db8::10")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	r = CheckDomainDNS(ctx, h, testDomain, "2001:db8::11")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "Point the AAAA record of "+testDomain+" to 2001:db8::11, then check again.", r.Fix)

	assert.NotContains(t, r.Fix, "press Enter")
}

func TestAddDomain_Success(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	var mu sync.Mutex
	var order []string
	note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
	fx.inst.Host.Resolver = dnsResolver{a: ips(testPublicIP), mu: &mu, calls: &order}
	var reachOpts, obtainOpts acme.Options
	fx.inst.hooks.reachable = func(_ context.Context, o acme.Options, d string) error {
		assert.Equal(t, testDomain, d)
		reachOpts = o
		note("reachable")
		return nil
	}
	var obtained []byte
	fx.inst.hooks.obtain = func(_ context.Context, o acme.Options, d string) ([]byte, []byte, time.Time, error) {
		obtainOpts = o
		note("obtain")
		c, k, na, err := selfSigned(t, d, time.Now().Add(90*24*time.Hour))
		obtained = c
		return c, k, na, err
	}
	fx.inst.hooks.reload = func(context.Context, string) error {
		note("reload")
		// Installed before the RELOAD, basalith.conf not switched yet.
		assert.Equal(t, string(obtained), fx.read(poolersetup.CertFile))
		assert.Equal(t, SourceACMEPending+"\n", fx.read(CertSourcePath))
		assert.Equal(t, testPublicIP, fx.conf()[config.KeyPublicHost])
		return nil
	}
	n := len(fx.fake.Lines())

	var live []string
	lines, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{ACMEDirectory: "https://pebble.test/dir",
		Progress: func(l string) {
			// The warning comes before any network step.
			if len(live) == 0 {
				assert.Empty(t, order)
			}
			live = append(live, l)
		}})
	require.NoError(t, err, strings.Join(lines, "\n"))
	assert.Equal(t, lines, live, "each line is given as it happens")
	require.NotEmpty(t, lines)
	assert.Equal(t, MsgPinnedAppsStop, lines[0])

	// DNS first (A then AAAA), then the test, the request, the RELOAD.
	assert.Equal(t, []string{"dns", "dns", "reachable", "obtain", "reload"}, order)
	assert.NotEqual(t, ACMEDir, reachOpts.AccountDir, "the port 80 test uses a throwaway account")
	assert.Equal(t, "https://pebble.test/dir", reachOpts.Directory)
	assert.Equal(t, ACMEDir, obtainOpts.AccountDir)
	assert.Equal(t, "https://pebble.test/dir", obtainOpts.Directory)
	assert.Equal(t, testEmail, obtainOpts.Email)

	conf := fx.conf()
	assert.Equal(t, testDomain, conf[config.KeyPublicHost])
	assert.Equal(t, "verify-full", conf["BASALITH_SSLMODE"])
	assert.Equal(t, SourceACME+"\n", fx.read(CertSourcePath))
	assert.Equal(t, string(obtained), fx.read(poolersetup.CertFile))
	st := fx.state()
	require.NotNil(t, st.Inputs)
	assert.Equal(t, testDomain, st.Inputs.Domain)
	assert.Equal(t, fx.confSettings().Digest(), st.SettingsDigest)

	cmds := fx.since(n)
	assert.Contains(t, cmds, "systemctl restart "+units.ConsoleService)
	for _, c := range cmds {
		assert.NotContains(t, c, "basalith-postgres", "Postgres untouched: %s", c)
		assert.NotContains(t, c, "restart basalith-pgbouncer", c)
	}
	joined := strings.Join(lines, "\n")
	assert.Contains(t, joined, "DNS")
	assert.Contains(t, joined, "Port 80")
	assert.Contains(t, joined, "PgBouncer is reloading the new certificate")

	// The renewal timer now follows Let's Encrypt.
	cfg, err := config.Load(filepath.Join(fx.root, config.DefaultFile))
	require.NoError(t, err)
	assert.False(t, IPMode(cfg.Settings))
}

func TestAddDomain_PoolStillWorks(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	require.NoError(t, err)
	_, _, err = fx.inst.moduleBase()
	require.NoError(t, err, "pool set and module accept the settings")
	_, err = fx.inst.PlanModule(context.Background(), modules.Protection, false, ModuleOptions{})
	require.NoError(t, err)
}

func TestAddDomain_FailureLeavesIPMode(t *testing.T) {
	cases := map[string]struct {
		setup func(fx *fixture)
		cause string
		fix   string
	}{
		"obtain": {
			setup: func(fx *fixture) {
				fx.inst.hooks.obtain = func(context.Context, acme.Options, string) ([]byte, []byte, time.Time, error) {
					return nil, nil, time.Time{}, errors.New("urn:ietf:params:acme:error:rateLimited: too many certificates")
				}
			},
			cause: "The certificate was not obtained: Let's Encrypt limits requests: try again in an hour.",
			fix:   "Wait about an hour, then try again.",
		},
		"port 80": {
			setup: func(fx *fixture) {
				fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
					return errors.New("urn:ietf:params:acme:error:connection: timeout during connect")
				}
			},
			cause: "Let's Encrypt cannot reach this server on port 80: port 80 of this server is unreachable from the Internet.",
			fix:   "Open 80/tcp in your hosting provider's firewall, then try again.",
		},
		"dns": {
			setup: func(fx *fixture) { fx.inst.Host.Resolver = dnsResolver{a: ips("198.51.100.7")} },
			cause: "The DNS record of " + testDomain + " is not ready: ",
			fix:   "Point the A record of " + testDomain + " to " + testPublicIP + ", then check again.",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			fx.ipServer()
			c.setup(fx)
			reloads := 0
			fx.inst.hooks.reload = func(context.Context, string) error { reloads++; return nil }
			before := fx.ipFiles()
			n := len(fx.fake.Lines())
			_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
			var se *StepError
			require.ErrorAs(t, err, &se)
			assert.Contains(t, se.Cause, c.cause)
			assert.Contains(t, se.Cause, "The server keeps its IP address: nothing changed.")
			assert.Equal(t, c.fix, se.Fix)
			assert.Equal(t, before, fx.ipFiles(), "byte-identical")
			assert.Equal(t, "require", fx.conf()["BASALITH_SSLMODE"])
			assert.Zero(t, reloads)
			assert.NotContains(t, fx.since(n), "systemctl restart "+units.ConsoleService)
		})
	}
}

// A failed RELOAD: the certificate is in place and basalith.conf switched; the
// marker stays acme-reload so that cert renew (or the same command) redoes it.
func TestAddDomain_ReloadFails(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	fx.inst.hooks.reload = func(context.Context, string) error { return errors.New("connection refused") }
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "PgBouncer did not reload it")
	assert.Equal(t, ReloadRenewedFix, se.Fix)
	assert.Equal(t, SourceACMEPending+"\n", fx.read(CertSourcePath))
	assert.Equal(t, testDomain, fx.conf()[config.KeyPublicHost])
	assert.Equal(t, "verify-full", fx.conf()["BASALITH_SSLMODE"])

	// The same command again: no new request, the RELOAD is redone.
	obtained := fx.obtained
	reloads := 0
	fx.inst.hooks.reload = func(context.Context, string) error { reloads++; return nil }
	_, err = fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	require.NoError(t, err)
	assert.Equal(t, obtained, fx.obtained)
	assert.Equal(t, 1, reloads)
	assert.Equal(t, SourceACME+"\n", fx.read(CertSourcePath))
}

// The console restart fails while the RELOAD is still pending: the restart
// error comes first, and the pending RELOAD is carried with it
// (ErrReloadPending), so the console request can say both.
func TestAddDomain_RestartFailsWithReloadPending(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	fx.inst.hooks.reload = func(context.Context, string) error { return errors.New("connection refused") }
	fx.fake.On("systemctl restart "+units.ConsoleService, system.Result{ExitCode: 1}, &system.ExitError{Cmd: "systemctl", Code: 1})
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, MsgConsoleNotRestarted, se.Cause)
	assert.ErrorIs(t, err, ErrReloadPending)

	// Restart failing alone: no pending RELOAD.
	fx = newFixture(t)
	fx.ipServer()
	fx.fake.On("systemctl restart "+units.ConsoleService, system.Result{ExitCode: 1}, &system.ExitError{Cmd: "systemctl", Code: 1})
	_, err = fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	require.ErrorAs(t, err, &se)
	assert.Equal(t, MsgConsoleNotRestarted, se.Cause)
	assert.NotErrorIs(t, err, ErrReloadPending)
}

// Stopped after the certificate was installed and before basalith.conf was
// written: the same command finishes it, without a new request.
func TestAddDomain_ResumesAfterCrash(t *testing.T) {
	for _, marker := range []string{SourceACME, SourceACMEPending} {
		t.Run(marker, func(t *testing.T) {
			fx := newFixture(t)
			fx.ipServer()
			cert := fx.served(90, marker)
			reloads := 0
			fx.inst.hooks.reload = func(context.Context, string) error { reloads++; return nil }
			_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
			require.NoError(t, err)
			assert.Zero(t, fx.obtained)
			assert.Zero(t, fx.reachable)
			assert.Equal(t, string(cert), fx.read(poolersetup.CertFile))
			assert.Equal(t, testDomain, fx.conf()[config.KeyPublicHost])
			assert.Equal(t, SourceACME+"\n", fx.read(CertSourcePath))
			if marker == SourceACMEPending {
				assert.Equal(t, 1, reloads)
			}
		})
	}
}

func TestAddDomain_RerunSameDomain(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	require.NoError(t, err)
	obtained := fx.obtained
	before := fx.ipFiles()
	lines, err := fx.inst.AddDomain(context.Background(), strings.ToUpper(testDomain)+".", DomainOptions{})
	require.NoError(t, err)
	assert.Equal(t, obtained, fx.obtained)
	assert.Equal(t, before, fx.ipFiles())
	assert.Contains(t, strings.Join(lines, "\n"), "already uses "+testDomain)

	_, err = fx.inst.AddDomain(context.Background(), "other.exemple.com", DomainOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "This server already has a domain ("+testDomain+"). Changing it is not supported.", se.Cause)
}

func TestAddDomain_Unfinished(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	st := fx.state()
	st.SettingsDigest = ""
	require.NoError(t, st.Save())
	_, err := fx.inst.AddDomain(context.Background(), testDomain, DomainOptions{})
	require.Error(t, err)
	assert.Zero(t, fx.obtained)
}

// Ctrl+C during the network steps: nothing was written, and the error says so.
func TestAddDomain_InterruptedBeforeWrites(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
		cancel()
		return context.Canceled
	}
	before := fx.ipFiles()
	_, err := fx.inst.AddDomain(ctx, testDomain, DomainOptions{})
	require.ErrorIs(t, err, ErrNothingChanged)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, before, fx.ipFiles())

	// Interrupted during the RELOAD: the certificate is already in place.
	fx = newFixture(t)
	fx.ipServer()
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	fx.inst.hooks.reload = func(context.Context, string) error { cancel(); return context.Canceled }
	_, err = fx.inst.AddDomain(ctx, testDomain, DomainOptions{})
	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrNothingChanged)
}
