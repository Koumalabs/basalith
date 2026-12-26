package install

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
)

// valkeyStub speaks TLS from the first byte, like Valkey on its tls-port.
func valkeyStub(t *testing.T, cert, key []byte) net.Listener {
	t.Helper()
	pair, err := tls.X509KeyPair(cert, key)
	require.NoError(t, err)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}})
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(io.Discard, c)
			}()
		}
	}()
	return ln
}

// plainValkeyStub answers in clear, like Valkey on a plain port.
func plainValkeyStub(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte("-ERR Protocol error: unbalanced quotes in request\r\n"))
			}()
		}
	}()
	return ln
}

const cacheListener = "LISTEN 0 511 0.0.0.0:6380 0.0.0.0:* users:((\"valkey-server\",pid=4242,fd=6))\n"

// cacheOn turns the cache module on: Valkey runs, serves the certificate on
// 6380 (ln), is open in the firewall and passes CheckSafe (safe).
func (fx *healthFix) cacheOn(ln net.Listener, safe *error) {
	fx.t.Helper()
	fx.fake.On("fail2ban-client status basalith-valkey", out("Status for the jail: basalith-valkey\n"), nil)
	set := modules.Defaults()
	for k, v := range fx.d.Config.Modules {
		set[k] = v
	}
	set[modules.Cache] = true
	fx.d.Config.Modules = set
	fx.d.Config.CachePort = 6380
	pooler := fx.d.Dial
	fx.d.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if strings.HasSuffix(addr, ":6380") {
			return (&net.Dialer{}).DialContext(ctx, network, ln.Addr().String())
		}
		return pooler(ctx, network, addr)
	}
	fx.d.CacheSafe = func(context.Context) error { return *safe }
	fx.container(cachesetup.Container, stableCtr)
	fx.fake.On("ss -ltnpH", out(healthyListeners+cacheListener), nil)
	fx.fake.On("nft -n list table inet basalith", out(strings.Replace(nftTable, "{ 80, 6432 }", "{ 80, 6380, 6432 }", 1)), nil)
}

// recordDocker records the docker commands Health runs.
func (fx *healthFix) recordDocker() *[]string {
	got := &[]string{}
	fx.d.Runner = checkedRunner{Runner: fx.units, onCall: func(line string) {
		if strings.HasPrefix(line, "docker ") {
			*got = append(*got, line)
		}
	}}
	return got
}

func TestHealth_CacheContainerOnlyWithModule(t *testing.T) {
	fx := newHealthFix(t)
	rs := Health(context.Background(), fx.d)
	assert.Equal(t, hostcheck.OK, byID(t, rs, "containers").Status)
	assert.Equal(t, "basalith-postgres and basalith-pgbouncer running", byID(t, rs, "containers").Detail)
	for _, r := range rs {
		assert.NotEqual(t, "cache", r.ID, "no cache check with the module off")
	}

	var safe error
	fx = newHealthFix(t)
	fx.cacheOn(valkeyStub(t, fx.cert, fx.key), &safe)
	rs = Health(context.Background(), fx.d)
	for _, r := range rs {
		assert.Equal(t, hostcheck.OK, r.Status, "%s: %s → %s", r.ID, r.Detail, r.Fix)
	}
	assert.Equal(t, "basalith-postgres, basalith-pgbouncer and basalith-valkey running", byID(t, rs, "containers").Detail)
	c := byID(t, rs, "cache")
	assert.Contains(t, c.Detail, "TLS")
	assert.Contains(t, c.Detail, "6380")
	assert.Contains(t, byID(t, rs, "firewall").Detail, "6380")
	assert.NotContains(t, byID(t, rs, "ports").Detail, "6380", "the cache port is known")

	fx.container(cachesetup.Container, ctrProps{absent: true})
	r := byID(t, Health(context.Background(), fx.d), "containers")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, []string{cachesetup.Container}, r.Failures)
	assert.Contains(t, r.Detail, "basalith-valkey: absent")
}

func TestHealth_CacheModuleOffInspectsNoValkey(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.CacheSafe = func(context.Context) error { t.Error("CheckSafe with the module off"); return nil }
	docker := fx.recordDocker()
	Health(context.Background(), fx.d)
	require.NotEmpty(t, *docker)
	for _, l := range *docker {
		assert.NotContains(t, l, cachesetup.Container)
	}
}

func TestDoctor_CachePlainPortFails(t *testing.T) {
	var safe error
	fx := newHealthFix(t)
	fx.cacheOn(plainValkeyStub(t), &safe)
	r := byID(t, Health(context.Background(), fx.d), "cache")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Contains(t, r.Detail, "without TLS")
	assert.Contains(t, r.Fix, "sudo basalith install")

	// TLS on the cache port, but Valkey also listens in clear on 6379.
	fx = newHealthFix(t)
	fx.cacheOn(valkeyStub(t, fx.cert, fx.key), &safe)
	fx.fake.On("ss -ltnpH", out(healthyListeners+cacheListener+
		"LISTEN 0 511 0.0.0.0:6379 0.0.0.0:* users:((\"valkey-server\",pid=4242,fd=7))\n"), nil)
	r = byID(t, Health(context.Background(), fx.d), "cache")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "Valkey listens without TLS on 0.0.0.0:6379")

	// Nothing on the cache port.
	fx = newHealthFix(t)
	ln := valkeyStub(t, fx.cert, fx.key)
	fx.cacheOn(ln, &safe)
	ln.Close()
	r = byID(t, Health(context.Background(), fx.d), "cache")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "cannot connect")
	assert.Contains(t, r.Fix, "6380")
}

func TestDoctor_DefaultUserOnFails(t *testing.T) {
	safe := error(cache.ACLProblem("the Valkey default user is on: every client could log in without a user name"))
	fx := newHealthFix(t)
	fx.cacheOn(valkeyStub(t, fx.cert, fx.key), &safe)
	r := byID(t, Health(context.Background(), fx.d), "cache")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Contains(t, r.Detail, "default user is on")
	assert.Contains(t, r.Fix, "sudo basalith install again")

	safe = fmt.Errorf("connect to Valkey at /run/basalith/valkey/valkey.sock as basalith-admin: WRONGPASS secret-admin-pw")
	fx.d.Config.ValkeyAdminPassword = "secret-admin-pw"
	r = byID(t, Health(context.Background(), fx.d), "cache")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.NotContains(t, r.Detail, "secret-admin-pw", "the admin password never shows")
	assert.Contains(t, r.Fix, "sudo docker logs --tail 50 "+cachesetup.Container)
}

func TestDoctor_CacheIPModePinsCertificate(t *testing.T) {
	var safe error
	fx := newHealthFix(t)
	fx.serve(fx.cert, fx.key) // a pooler reached on any address
	fx.cacheOn(valkeyStub(t, fx.cert, fx.key), &safe)
	fx.d.Config.PublicHost = testPublicIP
	require.True(t, IPMode(fx.d.Config.Settings))
	r := byID(t, Health(context.Background(), fx.d), "cache")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)

	other, otherKey, _, err := selfSigned(t, testDomain, time.Now().Add(24*time.Hour))
	require.NoError(t, err)
	fx.cacheOn(valkeyStub(t, other, otherKey), &safe)
	r = byID(t, Health(context.Background(), fx.d), "cache")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "another certificate")
	assert.Contains(t, r.Fix, "cert reload")
}

// Review focus: "upgrade apply" (Reconcile) on a server without the cache
// module runs no docker command for Valkey and opens no port; doctor, on
// the settings it leaves, stays green without reading Valkey.
func TestUpgradeApply_NoModuleNoCache(t *testing.T) {
	fx := reconcileFixture(t)
	calls := fx.fakeCache()
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Empty(t, calls.ensure)
	assert.Empty(t, fx.valkeyCommands(), "no docker call on Valkey")
	nft := fx.read(firewall.NftPath)
	assert.NotContains(t, nft, "6380")
	assert.NotContains(t, nft, "basalith_cache")
	set := fx.confSettings()
	require.False(t, set.Modules.On(modules.Cache))

	hfx := newHealthFix(t)
	hfx.d.Config.Modules = set.Modules
	hfx.d.CacheSafe = func(context.Context) error { t.Error("CheckSafe with the module off"); return nil }
	docker := hfx.recordDocker()
	rs := Health(context.Background(), hfx.d)
	for _, r := range rs {
		assert.Equal(t, hostcheck.OK, r.Status, "%s: %s → %s", r.ID, r.Detail, r.Fix)
		assert.NotEqual(t, "cache", r.ID)
	}
	for _, l := range *docker {
		assert.NotContains(t, l, cachesetup.Container)
	}
}
