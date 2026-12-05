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
	"github.com/basalith/basalith/internal/system"
)

// checkWhitelist: the only commands that the checks are allowed to
// run. All are read only.
var checkWhitelist = []string{
	"ss ", "dpkg-query ", "systemctl is-active ", "docker ps ", "docker version ", "docker --version",
	"tailscale status", "getent passwd 999",
}

// isReadOnly adds to the checks the reading of the SSH ports (summary)
// and that of the PID of the PgBouncer container (port in service, list of the ports
// exposed).
func isReadOnly(line string) bool {
	for _, p := range append(checkWhitelist, "systemctl show ", "systemctl is-enabled ", "sshd -T", "ufw status",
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
	assert.Contains(t, res[1].Detail, "nginx is listening on 5432")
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

const ssNginx443 = "LISTEN 0 511 *:443 *:* users:((\"nginx\",pid=1,fd=7))\n" +
	"LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:((\"nginx\",pid=1,fd=6))\n" +
	"LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:((\"sshd\",pid=2,fd=3))\n" +
	"LISTEN 0 128 0.0.0.0:6432 0.0.0.0:* users:((\"pgbouncer\",pid=3,fd=3))\n"

func TestInstallerExposed_KnownPorts(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("ss", out(ssNginx443), nil)
	got, err := fx.inst.Exposed(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, []hostcheck.Exposed{{Port: 443, Program: "nginx"}}, got)

	in := fx.inputs()
	in.ExtraPorts = []int{443}
	got, err = fx.inst.Exposed(context.Background(), in)
	require.NoError(t, err)
	assert.Empty(t, got)

	// Without the certificate module, port 80 is no longer opened by Basalith.
	fx.certOff()
	got, err = fx.inst.Exposed(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, []hostcheck.Exposed{{Port: 80, Program: "nginx"}, {Port: 443, Program: "nginx"}}, got)
}

// Pooler port changed in basalith.conf (6432 → 6433): before step 5,
// PgBouncer still listens on 6432. This port is not a foreign program to
// keep open: with --yes, it ended up in BASALITH_FIREWALL_EXTRA_PORTS
// and stayed open forever (observed on the VM of task 16). The port
// in service is read from ss (container PID), not from pgbouncer.ini, which
// step 5 writes before restarting PgBouncer.
func TestInstallerExposed_OldPoolerPortNotOffered(t *testing.T) {
	for _, tc := range iniCases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newFixture(t)
			s := fx.settings()
			s.PoolerPort = 6433
			fx.writeConf(confWith(s, nil))
			fx.poolerIni(tc.ini)
			fx.fake.On("ss", out(ssNginx443), nil) // pgbouncer, PID 3, on 6432
			fx.fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", out("3\n"), nil)
			in := fx.inputs()
			in.PoolerPort = 6433
			got, err := fx.inst.Exposed(context.Background(), in)
			require.NoError(t, err)
			assert.Equal(t, []hostcheck.Exposed{{Port: 443, Program: "nginx"}}, got)
			for _, l := range fx.fake.Lines() {
				assert.True(t, isReadOnly(l), "command outside reading: %s", l)
			}
		})
	}
}

// A program called "pgbouncer" without being the container of
// Basalith is still offered: only the container PID is authoritative.
func TestInstallerExposed_ForeignPgbouncerStillOffered(t *testing.T) {
	for name, pid := range map[string]system.Result{
		"container absent":      {},
		"container, other PID":  out("77\n"),
		"container stopped (0)": out("0\n"),
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			s := fx.settings()
			s.PoolerPort = 6433
			fx.writeConf(confWith(s, nil))
			fx.poolerIni(6432)
			fx.fake.On("ss", out(ssNginx443), nil) // "pgbouncer", PID 3, on 6432
			if pid.Stdout != nil {
				fx.fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", pid, nil)
			}
			in := fx.inputs()
			in.PoolerPort = 6433
			got, err := fx.inst.Exposed(context.Background(), in)
			require.NoError(t, err)
			assert.Equal(t, []hostcheck.Exposed{{Port: 443, Program: "nginx"}, {Port: 6432, Program: "pgbouncer"}}, got)
		})
	}
}

// The Postgres port and the console port are never offered: the
// list of open ports refuses them.
func TestInstallerExposed_NeverPostgresNorConsole(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("ss", out("LISTEN 0 511 0.0.0.0:5432 0.0.0.0:* users:((\"x\",pid=1,fd=6))\n"+
		"LISTEN 0 511 0.0.0.0:7400 0.0.0.0:* users:((\"y\",pid=2,fd=6))\n"), nil)
	got, err := fx.inst.Exposed(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, got)
	for _, l := range fx.fake.Lines() {
		assert.True(t, isReadOnly(l), "command outside reading: %s", l)
	}
}

func TestExposedQuestion(t *testing.T) {
	assert.Equal(t, "nginx is listening on 443: this port will be closed. Add it to the list?",
		ExposedQuestion(hostcheck.Exposed{Port: 443, Program: "nginx"}))
	assert.Equal(t, "a program is listening on 3000: this port will be closed. Add it to the list?",
		ExposedQuestion(hostcheck.Exposed{Port: 3000}))
}

// A foreign program listening publicly on the Postgres or console
// port is not offered, but it is returned apart to be reported.
func TestInstallerReserved_PostgresAndConsoleListeners(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.Modules[modules.Console] = false
	fx.writeConf(confWith(s, nil))
	fx.fake.On("ss", out("LISTEN 0 511 0.0.0.0:7400 0.0.0.0:* users:((\"nginx\",pid=1,fd=6))\n"+
		"LISTEN 0 511 [::]:5432 [::]:* users:((\"x\",pid=2,fd=6))\n"+
		"LISTEN 0 511 127.0.0.1:5433 0.0.0.0:* users:((\"y\",pid=3,fd=6))\n"+
		"LISTEN 0 511 *:443 *:* users:((\"nginx\",pid=1,fd=7))\n"), nil)
	got, err := fx.inst.Reserved(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, []Reserved{
		{Exposed: hostcheck.Exposed{Port: 5432, Program: "x"}, What: hostcheck.WhatPostgres},
		{Exposed: hostcheck.Exposed{Port: 7400, Program: "nginx"}, What: hostcheck.WhatConsole},
	}, got)
	for _, l := range fx.fake.Lines() {
		assert.True(t, isReadOnly(l), "command outside reading: %s", l)
	}
}

func TestReservedNotice(t *testing.T) {
	assert.Equal(t, "nginx is listening on 7400: this port will be closed (port reserved for the Basalith console).",
		ReservedNotice(Reserved{Exposed: hostcheck.Exposed{Port: 7400, Program: "nginx"}, What: hostcheck.WhatConsole}))
	assert.Equal(t, "a program is listening on 5432: this port will be closed (port reserved for the Basalith Postgres).",
		ReservedNotice(Reserved{Exposed: hostcheck.Exposed{Port: 5432}, What: hostcheck.WhatPostgres}))
}

// C-1: with UFW active, Basalith closes nothing (it only adds allows). A
// listening port that the user's UFW closes must be neither offered nor
// added: the question "this port will be closed" opened it to the Internet.
const ssRedis = "LISTEN 0 511 0.0.0.0:6379 0.0.0.0:* users:((\"redis-server\",pid=9,fd=6))\n" +
	"LISTEN 0 511 0.0.0.0:5432 0.0.0.0:* users:((\"x\",pid=10,fd=6))\n"

func TestInstallerExposed_UFWNothingOffered(t *testing.T) {
	fx := newFixture(t)
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere")
	fx.fake.On("ss", out(ssRedis), nil)
	got, err := fx.inst.Exposed(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, got, "UFW already closes this port: nothing to offer")
	reserved, err := fx.inst.Reserved(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, reserved, "UFW decides: Basalith does not close the Postgres port either")
	for _, l := range fx.fake.Lines() {
		assert.True(t, isReadOnly(l), "command outside reading: %s", l)
	}
}

// install --yes with UFW active: what the CLI would add (everything
// Exposed offers) adds no rule on the Redis port.
func TestRun_UFWYesAddsNoRuleForListeningPort(t *testing.T) {
	fx := newFixture(t)
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere")
	fx.fake.On("ss", out(ssRedis), nil)
	in := fx.inputs()
	offered, err := fx.inst.Exposed(context.Background(), in)
	require.NoError(t, err)
	for _, e := range offered { // what --yes does
		in.ExtraPorts = append(in.ExtraPorts, e.Port)
	}
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	for _, l := range fx.fake.Lines() {
		assert.False(t, strings.HasPrefix(l, "ufw allow 6379"), l)
		assert.False(t, strings.HasPrefix(l, "ufw allow from ::/0 to any port 6379"), l)
	}
	assert.NotContains(t, fx.conf()["BASALITH_FIREWALL_EXTRA_PORTS"], "6379")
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

// M-1: docker inspect failing while PgBouncer still runs on
// the old port: the applied port (pooler administration DSN) is not
// offered, otherwise --yes would add it to the list and leave it open with
// nothing behind it.
func TestInstallerExposed_AppliedPoolerPortNotOffered(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	conf := fx.conf()
	conf["BASALITH_POOLER_PORT"] = "6433"
	fx.writeConf(conf)
	fx.fake.On("ss", out(ssNginx443), nil) // pgbouncer on 6432
	fx.fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", system.Result{}, exitErr(1, "Cannot connect to the Docker daemon"))
	in := fx.inputs()
	in.PoolerPort = 0
	got, err := fx.inst.Exposed(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, []hostcheck.Exposed{{Port: 443, Program: "nginx"}}, got)
}

// M-14: a port published by a Docker container (docker-proxy) goes through
// the forward chain (DNAT): the Basalith input table does not close it. It
// is not offered; a line says so.
func TestInstallerExposed_DockerProxyNotOffered(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("ss", out("LISTEN 0 4096 0.0.0.0:8080 0.0.0.0:* users:((\"docker-proxy\",pid=7,fd=4))\n"+
		"LISTEN 0 4096 [::]:8080 [::]:* users:((\"docker-proxy\",pid=8,fd=4))\n"), nil)
	got, err := fx.inst.Exposed(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, got)
	reserved, err := fx.inst.Reserved(context.Background(), fx.inputs())
	require.NoError(t, err)
	require.Len(t, reserved, 1)
	assert.Equal(t, WhatDockerPublished, reserved[0].What)
	assert.Equal(t, "docker-proxy is listening on 8080: port published by a Docker container, which the Basalith firewall does not close: nothing to add.",
		ReservedNotice(reserved[0]))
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
