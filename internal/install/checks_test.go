package install

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
)

// checkWhitelist: the only commands that the checks are allowed to
// run. All are read only.
var checkWhitelist = []string{
	"ss ", "dpkg-query ", "systemctl is-active ", "docker ps ", "docker version ", "docker --version",
	"tailscale status",
}

// isReadOnly adds to the checks the reading of the SSH ports (summary)
// and that of the PID of the PgBouncer container (port in service, list of the ports
// exposed).
func isReadOnly(line string) bool {
	for _, p := range append(checkWhitelist, "systemctl show ", "systemctl is-enabled ", "sshd -T", "ufw status", "nft list table ",
		"docker inspect -f {{.State.Pid}} basalith-pgbouncer") {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

func tree(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		paths = append(paths, p+" "+info.Mode().String()+" "+strconv.FormatInt(info.Size(), 10))
		return nil
	}))
	sort.Strings(paths)
	return paths
}

func TestChecks_NothingModifiedOnBlockingFailure(t *testing.T) {
	fx := newFixture(t)
	fx.inst.Host.Resolver = fakeResolver{} // no A record
	before := tree(t, fx.root)

	res := fx.inst.Checks(context.Background(), fx.inputs())

	require.Len(t, res, 6)
	assert.Equal(t, "dns", res[3].ID)
	assert.Equal(t, hostcheck.Failed, res[3].Status)
	assert.True(t, res[3].Blocking)
	assert.Equal(t, hostcheck.Pending, res[4].Status, "port 80 waits for a correct DNS")
	assert.Equal(t, 0, fx.reachable)

	for _, l := range fx.fake.Lines() {
		ok := false
		for _, p := range checkWhitelist {
			if strings.HasPrefix(l, p) {
				ok = true
			}
		}
		assert.True(t, ok, "command outside the allowlist: %s", l)
	}
	assert.Equal(t, before, tree(t, fx.root), "no file created or modified")
}

func TestChecks_OrderAndResults(t *testing.T) {
	fx := newFixture(t)
	res := fx.inst.Checks(context.Background(), fx.inputs())

	var ids, titles []string
	for _, r := range res {
		ids = append(ids, r.ID)
		titles = append(titles, r.Title)
	}
	assert.Equal(t, []string{"system", "conflicts", "docker", "dns", "port80", "pooler"}, ids)
	assert.Equal(t, []string{"System", "Ports and Postgres", "Docker", "DNS", "Port 80", "Pooler port"}, titles)
	for _, r := range res[:5] {
		assert.Equal(t, hostcheck.OK, r.Status, r.ID+": "+r.Detail)
	}
	assert.Equal(t, 1, fx.reachable)
	assert.Equal(t, "no Postgres, no service on 80, 5432, 6432, 7400", res[1].Detail)

	pooler := res[5]
	assert.False(t, pooler.Blocking)
	assert.Equal(t, hostcheck.Pending, pooler.Status)
	assert.Contains(t, pooler.Detail, "nc -vz "+testDomain+" 6432")

	// One CheckUpdated event per finished check.
	upd := ofKind(fx.drain(), CheckUpdated)
	assert.Len(t, upd, 5)
}

func TestChecks_Port80Explained(t *testing.T) {
	fx := newFixture(t)
	fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
		return errors.New("acme: error: 400 :: urn:ietf:params:acme:error:connection :: Fetching http://db.exemple.com/.well-known: Timeout during connect")
	}
	res := fx.inst.Checks(context.Background(), fx.inputs())
	p80 := res[4]
	assert.Equal(t, hostcheck.Failed, p80.Status)
	assert.True(t, p80.Blocking)
	detail, fix := acme.Explain(errors.New("acme: error: 400 :: urn:ietf:params:acme:error:connection :: Fetching http://db.exemple.com/.well-known: Timeout during connect"))
	assert.Equal(t, detail, p80.Detail)
	assert.Equal(t, fix, p80.Fix)

	upd := ofKind(fx.drain(), CheckUpdated)
	var failed *StepError
	for _, e := range upd {
		if e.Title == "Port 80" {
			failed = e.Err
		}
	}
	require.NotNil(t, failed)
	assert.Equal(t, fix, failed.Fix)
}

// On resume, the Basalith services listen on their ports: it is not
// a conflict, but another program on one of them is.
func TestChecks_ResumedOwnPortsOK(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3, 4, 5)
	procCgroup(t, fx.root, 10, "0::/system.slice/docker-3f2a9c0d1e.scope\n")
	fx.fake.On("ss", out("LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:((\"postgres\",pid=10,fd=3))\n"+
		"LISTEN 0 244 0.0.0.0:6432 0.0.0.0:* users:((\"pgbouncer\",pid=11,fd=3))\n"), nil)
	res := fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, hostcheck.OK, res[1].Status, res[1].Detail)
	for _, l := range fx.fake.Lines() {
		assert.False(t, strings.HasPrefix(l, "docker ps"), l)
	}

	fx.fake.On("ss", out("LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:((\"nginx\",pid=10,fd=3))\n"), nil)
	res = fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, hostcheck.Failed, res[1].Status)
	assert.Equal(t, "Port 5432 is used by nginx.", res[1].Detail)
}

// An apt Postgres is no refusal: with Basalith on another port, the check
// passes and says where each one is.
func TestChecks_AptPostgresOtherPort(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.PostgresPort = 5433
	fx.writeConf(confWith(s, nil))
	fx.fake.On("dpkg-query", out("ii  postgresql-16\nii  postgresql-common\n"), nil)
	fx.fake.On("ss", out("LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:((\"postgres\",pid=10,fd=3))\n"), nil)
	res := fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, hostcheck.OK, res[1].Status, res[1].Detail)
	assert.Contains(t, res[1].Detail, "A Postgres installed with apt is on port 5432: Basalith uses port 5433.")
	assert.NotContains(t, res[1].Detail+res[1].Fix, "purge")
}

// The Postgres port taken: blocking refusal with the exact texts and what
// the interfaces need to ask for another port.
func TestChecks_PostgresPortTaken(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("dpkg-query", out("ii  postgresql-16\n"), nil)
	fx.fake.On("ss", out("LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:((\"postgres\",pid=10,fd=3))\n"), nil)
	res := fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, hostcheck.Failed, res[1].Status)
	assert.True(t, res[1].Blocking)
	assert.Equal(t, "Port 5432 is used by postgres.", res[1].Detail)
	assert.Equal(t, "Choose another port: sudo basalith install --postgres-port 5433", res[1].Fix)
	assert.Equal(t, &hostcheck.TakenPort{Port: 5432, Program: "postgres", Free: 5433}, res[1].PostgresPortTaken)

	// The port given with --postgres-port is the one checked.
	in := fx.inputs()
	in.PostgresPort = 5433
	res = fx.inst.Checks(context.Background(), in)
	assert.Equal(t, hostcheck.OK, res[1].Status, res[1].Detail)
	assert.Contains(t, res[1].Detail, "Basalith uses port 5433.")
}

func TestPoolerProbe_IgnoresLocal(t *testing.T) {
	t.Run("a local connection is ignored", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type result struct {
			ip  net.IP
			err error
		}
		done := make(chan result, 1)
		go func() {
			ip, err := probe(ctx, ln, nil)
			done <- result{ip, err}
		}()

		c, err := net.Dial("tcp", ln.Addr().String())
		require.NoError(t, err)
		// The server closes the ignored connection.
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, rerr := c.Read(make([]byte, 1))
		assert.Error(t, rerr)
		_ = c.Close()

		select {
		case r := <-done:
			t.Fatalf("the probe accepted a local connection: %v %v", r.ip, r.err)
		case <-time.After(200 * time.Millisecond):
		}
		cancel()
		r := <-done
		assert.Nil(t, r.ip)
		assert.ErrorIs(t, r.err, context.Canceled)
	})

	t.Run("a simulated public connection is accepted", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		port := ln.Addr().(*net.TCPAddr).Port
		require.NoError(t, ln.Close())

		// The source address 127.0.0.1 is seen as public: it is the simulation.
		simulated := func(ip net.IP) bool { return ip.IsLoopback() }
		got := make(chan net.IP, 1)
		go func() {
			ip, err := PoolerProbe(ctx, port, simulated)
			assert.NoError(t, err)
			got <- ip
		}()
		require.Eventually(t, func() bool {
			c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if err != nil {
				return false
			}
			_ = c.Close()
			return true
		}, 5*time.Second, 20*time.Millisecond)
		select {
		case ip := <-got:
			assert.True(t, ip.Equal(net.ParseIP("127.0.0.1")))
		case <-ctx.Done():
			t.Fatal("the probe did not return the address")
		}
	})

	t.Run("default rule", func(t *testing.T) {
		for ip, want := range map[string]bool{
			"127.0.0.1": false, "10.0.0.4": false, "192.168.1.2": false, "100.64.0.10": false,
			"::1": false, "fe80::1": false, testPublicIP: true, "2001:db8::1": true,
		} {
			assert.Equal(t, want, publicSource(net.ParseIP(ip)), ip)
		}
	})
}

// TestChecks_NoFileWrittenEvenOnSuccess: the checks never touch
// the disk, even when everything is fine (the test ACME account key
// goes in a temporary folder that is thrown away).
func TestChecks_NoFileWrittenEvenOnSuccess(t *testing.T) {
	fx := newFixture(t)
	before := tree(t, fx.root)
	var dir string
	fx.inst.hooks.reachable = func(_ context.Context, o acme.Options, _ string) error {
		dir = o.AccountDir
		_, err := os.Stat(dir)
		assert.NoError(t, err)
		return nil
	}
	fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, before, tree(t, fx.root))
	require.NotEmpty(t, dir)
	_, err := os.Stat(dir)
	assert.ErrorIs(t, err, fs.ErrNotExist, "temporary folder deleted")
}

// Enter in the interface: only the checks that did not succeed
// are rerun; port 80 is as soon as the DNS becomes good.
func TestRecheck_OnlyNotOK(t *testing.T) {
	fx := newFixture(t)
	fx.inst.Host.Resolver = fakeResolver{} // no A record
	first := fx.inst.Checks(context.Background(), fx.inputs())
	require.Equal(t, hostcheck.Failed, first[3].Status)
	require.Equal(t, hostcheck.Pending, first[4].Status)
	fx.drain()
	callsBefore := len(fx.fake.Calls())

	// The DNS is fixed: only DNS and port 80 run.
	fx.inst.Host.Resolver = fakeResolver{a: []net.IP{net.ParseIP(testPublicIP)}}
	res := fx.inst.Recheck(context.Background(), fx.inputs(), first)

	require.Len(t, res, 6)
	assert.Equal(t, first[:3], res[:3], "the successful checks are kept as they are")
	assert.Equal(t, hostcheck.OK, res[3].Status, res[3].Detail)
	assert.Equal(t, hostcheck.OK, res[4].Status, res[4].Detail)
	assert.Equal(t, 1, fx.reachable)
	// Only port 80 runs a command: it reads the UFW state.
	assert.Equal(t, []string{"ufw status"}, fx.fake.Lines()[callsBefore:], "no command for the checks already successful")
	var titles []string
	for _, e := range ofKind(fx.drain(), CheckUpdated) {
		titles = append(titles, e.Title)
	}
	assert.Equal(t, []string{"DNS", "Port 80"}, titles)

	// Everything is good: nothing runs, port 80 is not asked again.
	again := fx.inst.Recheck(context.Background(), fx.inputs(), res)
	assert.Equal(t, res, again)
	assert.Equal(t, 1, fx.reachable)
	assert.Empty(t, fx.drain())
}

// Without valid previous results, Recheck redoes everything, like Checks.
func TestRecheck_WithoutPreviousRunsAll(t *testing.T) {
	fx := newFixture(t)
	res := fx.inst.Recheck(context.Background(), fx.inputs(), nil)
	require.Len(t, res, 6)
	for _, r := range res[:5] {
		assert.Equal(t, hostcheck.OK, r.Status, r.ID)
	}
	assert.Len(t, ofKind(fx.drain(), CheckUpdated), 5)
}

func TestRAMGo(t *testing.T) {
	fx := newFixture(t)
	got, err := fx.inst.RAMGo()
	require.NoError(t, err)
	assert.Equal(t, formatGo(testRAM), got)
}

func TestChecks_PoolerPortFromConf(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.PoolerPort = 7000
	fx.writeConf(confWith(s, nil))
	in := fx.inputs()
	in.PoolerPort = 0
	res := fx.inst.Checks(context.Background(), in)
	assert.Contains(t, res[len(res)-1].Detail, "nc -vz db.exemple.com 7000")
}

func TestChecks_ConfiguredPorts(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.PostgresPort, s.ConsolePort = 5433, 7500
	fx.writeConf(confWith(s, nil))
	res := fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, hostcheck.OK, res[1].Status, res[1].Detail)
	assert.Equal(t, "no Postgres, no service on 80, 5433, 6432, 7500", res[1].Detail)
}

// certOff writes a basalith.conf where the certificate module is disabled, with
// the provided certificate.
func (fx *fixture) certOff() config.Settings {
	s := fx.settings()
	s.Modules[modules.Certificate] = false
	s.TLSCertFile, s.TLSKeyFile = "/etc/ssl/db.pem", "/etc/ssl/db.key"
	fx.writeConf(confWith(s, nil))
	return s
}

func TestChecks_CertificateOffSkipsPort80(t *testing.T) {
	fx := newFixture(t)
	fx.certOff()
	// nginx on 80 is not a conflict without the certificate module.
	fx.fake.On("ss", out("LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:((\"nginx\",pid=1,fd=6))\n"), nil)
	res := fx.inst.Checks(context.Background(), fx.inputs())
	require.Len(t, res, 6)
	assert.Equal(t, 0, fx.reachable, "Let's Encrypt is not called")
	assert.Equal(t, hostcheck.OK, res[1].Status, res[1].Detail)
	assert.Equal(t, "no Postgres, no service on 5432, 6432, 7400", res[1].Detail)
	assert.Equal(t, "provided-cert", res[4].ID)
	assert.Equal(t, "Provided certificate", res[4].Title)
	// /etc/ssl/db.pem does not exist: the provided certificate is refused.
	assert.Equal(t, hostcheck.Failed, res[4].Status)
	assert.True(t, res[4].Blocking)
	assert.Equal(t, "The provided certificate (/etc/ssl/db.pem) is unreadable: file not found.", res[4].Detail)

	// Recheck does not ask for port 80 either.
	fx.inst.Recheck(context.Background(), fx.inputs(), res)
	assert.Equal(t, 0, fx.reachable)
}

func TestChecks_ConsoleOffPortFree(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.Modules[modules.Console] = false
	fx.writeConf(confWith(s, nil))
	fx.fake.On("ss", out("LISTEN 0 511 0.0.0.0:7400 0.0.0.0:* users:((\"nginx\",pid=1,fd=6))\n"), nil)
	res := fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, hostcheck.OK, res[1].Status, res[1].Detail)
	assert.Equal(t, "no Postgres, no service on 80, 5432, 6432", res[1].Detail)

	// Console active: the same nginx is a conflict.
	s.Modules[modules.Console] = true
	fx.writeConf(confWith(s, nil))
	res = fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, hostcheck.Failed, res[1].Status)
	assert.Contains(t, res[1].Detail, "nginx is listening on 7400")
}

// I-5: installation resumed to apply a setting, certificate module
// already active, Let's Encrypt certificate in place for the same domain and
// valid more than 30 days: the real ACME test (port 80) is not redone.
func TestChecks_Port80SkippedWithValidCert(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	n := fx.reachable
	notAfter, ok := currentCert(fx.inst.Files, testDomain, time.Now())
	require.True(t, ok)

	res := fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, n, fx.reachable, "no request to Let's Encrypt")
	assert.Equal(t, hostcheck.OK, res[4].Status)
	assert.Equal(t, "port80", res[4].ID)
	assert.Equal(t, "skipped: certificate valid until "+FormatDate(notAfter), res[4].Detail)

	// Another domain: the test is redone.
	in := fx.inputs()
	in.Domain = "other.example.com"
	res = fx.inst.Checks(context.Background(), in)
	assert.Equal(t, n+1, fx.reachable, "domain changed: test redone")
	assert.Equal(t, "reachable from the Internet (real test with Let's Encrypt)", res[4].Detail)
}

// I-5: the test is still done when the certificate expires in less than 30
// days (step 3 will ask for one) or is not a Let's Encrypt one.
func TestChecks_Port80KeptWhenCertDue(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	n := fx.reachable
	soon, _, _, err := selfSigned(t, testDomain, time.Now().Add(20*24*time.Hour))
	require.NoError(t, err)
	require.NoError(t, fx.inst.Files.Write(poolersetup.CertFile, soon, 0o644, "", ""))
	res := fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, n+1, fx.reachable)
	assert.Equal(t, hostcheck.OK, res[4].Status)
}

// UFW active without a rule on 80: the port 80 test says so, before calling
// Let's Encrypt, instead of blaming the hosting provider's firewall.
func TestChecks_Port80ClosedByUFW(t *testing.T) {
	t.Run("firewall module: Basalith opens it, but after this test", func(t *testing.T) {
		fx := newFixture(t)
		fx.ufwActive("22 on tailscale0           ALLOW IN    Anywhere")
		res := fx.inst.Checks(context.Background(), fx.inputs())
		p80 := res[4]
		assert.Equal(t, hostcheck.Failed, p80.Status)
		assert.True(t, p80.Blocking)
		assert.Equal(t, 0, fx.reachable, "Let's Encrypt is not called")
		assert.Equal(t, "UFW, active on this server, closes port 80", p80.Detail)
		assert.Equal(t, "Basalith opens it itself at the Firewall step, but this test happens before: "+
			"run sudo ufw allow 80/tcp comment basalith (the rule Basalith would add), then press Enter.", p80.Fix)
		assert.NotContains(t, p80.Fix, "hosting provider")
		for _, l := range fx.fake.Lines() {
			assert.True(t, isReadOnly(l), "command outside reading: %s", l)
		}
	})
	t.Run("without the firewall module", func(t *testing.T) {
		fx := newFixture(t)
		fx.ufwActive("22/tcp                     ALLOW IN    Anywhere")
		in := fx.inputs()
		in.Without = []modules.Name{modules.Firewall}
		p80 := fx.inst.Checks(context.Background(), in)[4]
		assert.Equal(t, hostcheck.Failed, p80.Status)
		assert.Equal(t, "UFW, active on this server, closes port 80", p80.Detail)
		assert.Equal(t, "The firewall module is disabled: Basalith does not touch UFW. "+
			"Run sudo ufw allow 80/tcp, then press Enter.", p80.Fix)
	})
	t.Run("limited user rule", func(t *testing.T) {
		fx := newFixture(t)
		fx.ufwActive("22/tcp                     ALLOW IN    Anywhere", "80/tcp                     ALLOW IN    203.0.113.4")
		p80 := fx.inst.Checks(context.Background(), fx.inputs())[4]
		assert.Equal(t, hostcheck.Failed, p80.Status)
		assert.Equal(t, "UFW opens port 80 only in part (your rule: from 203.0.113.4)", p80.Detail)
		assert.Equal(t, "Let's Encrypt comes from any address and Basalith keeps your rule: "+
			"run sudo ufw allow 80/tcp, then press Enter.", p80.Fix)
	})
	t.Run("refusal placed before", func(t *testing.T) {
		fx := newFixture(t)
		fx.ufwActive("22/tcp                     ALLOW IN    Anywhere", "80/tcp                     DENY IN     Anywhere",
			"80/tcp                     ALLOW IN    203.0.113.4")
		p80 := fx.inst.Checks(context.Background(), fx.inputs())[4]
		assert.Equal(t, hostcheck.Failed, p80.Status)
		assert.Equal(t, 0, fx.reachable)
		assert.Equal(t, "a DENY rule on port 80 comes first in UFW", p80.Detail)
		assert.Contains(t, p80.Fix, "sudo ufw insert 1 allow 80/tcp")
		assert.NotContains(t, p80.Detail+p80.Fix, "your rule:", "the limited rule is not at fault")
	})
	t.Run("unknown input policy: the real test takes place", func(t *testing.T) {
		fx := newFixture(t)
		fx.ufwActive("22/tcp                     ALLOW IN    Anywhere")
		fx.fake.On("ufw status verbose", out("Status: active\n"), nil)
		p80 := fx.inst.Checks(context.Background(), fx.inputs())[4]
		assert.Equal(t, hostcheck.OK, p80.Status, p80.Detail)
		assert.Equal(t, 1, fx.reachable)
	})
	t.Run("80 open in UFW: the real test takes place", func(t *testing.T) {
		fx := newFixture(t)
		fx.ufwActive("22/tcp                     ALLOW IN    Anywhere", "80/tcp                     ALLOW IN    Anywhere")
		p80 := fx.inst.Checks(context.Background(), fx.inputs())[4]
		assert.Equal(t, hostcheck.OK, p80.Status, p80.Detail)
		assert.Equal(t, 1, fx.reachable)
	})
}

func TestChecks_IPMode(t *testing.T) {
	fx := newFixture(t)
	fx.inst.Host.Resolver = fakeResolver{} // DNS must not be asked: it would fail
	in := fx.inputs()
	in.Domain = testPublicIP

	res := fx.inst.Checks(context.Background(), in)

	require.Len(t, res, 6)
	assert.Equal(t, "address", res[3].ID)
	assert.Equal(t, "Address", res[3].Title)
	assert.Equal(t, hostcheck.OK, res[3].Status, res[3].Detail)
	assert.Equal(t, testPublicIP+" is this server's public address", res[3].Detail)
	assert.Equal(t, "port80", res[4].ID)
	assert.Equal(t, hostcheck.Skipped, res[4].Status)
	assert.Equal(t, "no domain: not needed", res[4].Detail)
	assert.False(t, res[4].Blocking)
	assert.Equal(t, 0, fx.reachable, "Let's Encrypt is not called")
	for _, r := range res[:5] {
		assert.NotEqual(t, hostcheck.Failed, r.Status, r.ID+": "+r.Detail)
	}
}

func TestChecks_IPFlagGivesAddress(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.Domain, in.IP = "", testPublicIP
	res := fx.inst.Checks(context.Background(), in)
	assert.Equal(t, "address", res[3].ID)
	assert.Equal(t, hostcheck.OK, res[3].Status)
}

func TestChecks_NoDomainNoIPUsesDetectedIP(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.Domain = ""
	res := fx.inst.Checks(context.Background(), in)
	assert.Equal(t, "address", res[3].ID)
	assert.Equal(t, hostcheck.OK, res[3].Status, res[3].Detail)
	assert.Contains(t, res[3].Detail, testPublicIP)
	assert.Contains(t, res[5].Detail, "nc -vz "+testPublicIP+" 6432")
}

func TestChecks_NoDomainNoIPNoneDetected(t *testing.T) {
	fx := newFixture(t)
	fx.inst.Host.Interfaces = func() ([]net.Addr, error) {
		return []net.Addr{
			&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
			&net.IPNet{IP: net.ParseIP("169.254.1.1"), Mask: net.CIDRMask(16, 32)},
		}, nil
	}
	in := fx.inputs()
	in.Domain = ""
	res := fx.inst.Checks(context.Background(), in)
	require.Len(t, res, 6)
	assert.Equal(t, "address", res[3].ID)
	assert.Equal(t, hostcheck.Failed, res[3].Status)
	assert.True(t, res[3].Blocking)
	assert.Equal(t, "No IP address found on this server: give it with --ip <address>, or give a domain with --domain", res[3].Detail)
	assert.Equal(t, 0, fx.reachable)
}

func TestChecks_IPWithCertificateOffUsesProvidedCert(t *testing.T) {
	fx := newFixture(t)
	fx.certOff()
	in := fx.inputs()
	in.Domain = testPublicIP
	res := fx.inst.Checks(context.Background(), in)
	assert.Equal(t, "address", res[3].ID)
	assert.Equal(t, "provided-cert", res[4].ID)
}

// procCgroup writes /proc/<pid>/cgroup under root.
func procCgroup(t *testing.T, root string, pid int, content string) {
	t.Helper()
	dir := filepath.Join(root, "proc", strconv.Itoa(pid))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cgroup"), []byte(content), 0o644))
}

// Resumed install, an apt Postgres started on Basalith's port: same process
// name as Basalith's own, but not in a container, so the port is taken.
func TestChecks_ResumedAptPostgresOnBasalithPort(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3)
	fx.fake.On("dpkg-query", out("ii  postgresql-16\n"), nil)
	fx.fake.On("systemctl is-active postgresql", out("active\n"), nil)
	fx.fake.On("ss", out("LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:((\"postgres\",pid=10,fd=3))\n"), nil)
	procCgroup(t, fx.root, 10, "0::/system.slice/system-postgresql.slice/postgresql@16-main.service\n")
	res := fx.inst.Checks(context.Background(), fx.inputs())
	assert.Equal(t, hostcheck.Failed, res[1].Status, res[1].Detail)
	assert.Equal(t, "Port 5432 is used by postgres.", res[1].Detail)
	assert.Equal(t, &hostcheck.TakenPort{Port: 5432, Program: "postgres", Free: 5433}, res[1].PostgresPortTaken)

	// Basalith's own Postgres, in its container: not taken.
	procCgroup(t, fx.root, 10, "0::/system.slice/docker-3f2a9c0d1e.scope\n")
	res = fx.inst.Checks(context.Background(), fx.inputs())
	assert.NotEqual(t, hostcheck.Failed, res[1].Status, res[1].Detail)
	assert.Nil(t, res[1].PostgresPortTaken)
}

func TestParsePostgresPort(t *testing.T) {
	n, err := ParsePostgresPort("", 5433)
	assert.NoError(t, err)
	assert.Equal(t, 5433, n)
	n, err = ParsePostgresPort(" 6000 ", 5433)
	assert.NoError(t, err)
	assert.Equal(t, 6000, n)
	for _, a := range []string{"abc", "0", "65536", "-1"} {
		_, err = ParsePostgresPort(a, 5433)
		assert.EqualError(t, err, MsgPortNumber, a)
	}
	// No free port was found: an empty answer is not port 0.
	_, err = ParsePostgresPort("", 0)
	assert.EqualError(t, err, MsgPortNumber)
}
