package install

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/updates"
)

const nftTable = `table inet basalith {
	chain input {
		type filter hook input priority filter; policy drop;
		iif "lo" accept
		ct state established,related accept
		meta l4proto { icmp, ipv6-icmp } accept
		tcp dport 22 accept
		tcp dport { 80, 6432 } accept
	}
}
`

const healthyListeners = `LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*
LISTEN 0 4096 *:6432 *:*
LISTEN 0 128 0.0.0.0:22 0.0.0.0:*
LISTEN 0 128 [::]:22 [::]:*
LISTEN 0 4096 127.0.0.1:7400 0.0.0.0:*
LISTEN 0 4096 127.0.0.53%lo:53 0.0.0.0:*
`

type healthFix struct {
	t       *testing.T
	fake    *systemtest.Fake
	root    string
	backups string
	d       HealthDeps
	cert    []byte
	key     []byte
	units   *unitsRunner
	sleeps  []time.Duration
}

// unitProps: properties read by "systemctl show" for a unit.
type unitProps struct{ active, sub, restarts, invocation string }

var stableService = unitProps{"active", "running", "0", "inv-1"}

// ctrProps: what "docker inspect" reads for a container; absent: no
// container of that name.
type ctrProps struct {
	status, restarts, started string
	absent                    bool
}

var stableCtr = ctrProps{"running", "0", "2026-11-12T10:00:00.1Z", false}

// unitsRunner answers "systemctl show -p Id,ActiveState,…": one reading
// per call in reads (the last one repeats), and otherwise state; likewise for
// "docker inspect -f <containerFormat>" (ctrReads, ctrs); the rest goes to the
// Fake. dockerDown: docker inspect fails without naming a container.
type unitsRunner struct {
	system.Runner
	mu         sync.Mutex
	state      map[string]unitProps
	reads      []map[string]unitProps
	calls      int
	ctrs       map[string]ctrProps
	ctrReads   []map[string]ctrProps
	ctrCalls   int
	dockerDown bool
	// lastRun: Result and ExecMainStartTimestampMonotonic of a service;
	// absent: success, never started.
	lastRun map[string][2]string
	// udp: the UDP lines of "ss -ltnupH" ("udp UNCONN …"); its TCP lines are
	// those of the "ss -ltnpH" rule of the Fake, with the Netid column.
	udp string
}

// listenersTCPUDP answers "ss -ltnupH" from the "ss -ltnpH" rule of the Fake,
// so that every test that changes the listeners changes both readings.
func (u *unitsRunner) listenersTCPUDP(ctx context.Context, c system.Cmd) (system.Result, error) {
	c.Args = []string{"-ltnpH"}
	res, err := u.Runner.Run(ctx, c)
	if err != nil {
		return res, err
	}
	var b strings.Builder
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		if strings.TrimSpace(l) != "" {
			b.WriteString("tcp " + l + "\n")
		}
	}
	b.WriteString(u.udp)
	return system.Result{Stdout: []byte(b.String())}, nil
}

func (u *unitsRunner) inspect(c system.Cmd) (system.Result, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.dockerDown {
		u.ctrCalls++
		return system.Result{}, exitErr(1, "Cannot connect to the Docker daemon at unix:///var/run/docker.sock")
	}
	cur := u.ctrs
	if len(u.ctrReads) > 0 {
		cur = u.ctrReads[min(u.ctrCalls, len(u.ctrReads)-1)]
	}
	u.ctrCalls++
	var b, e strings.Builder
	for _, n := range c.Args[3:] {
		p, ok := cur[n]
		if !ok {
			p = u.ctrs[n]
		}
		if p.absent {
			fmt.Fprintf(&e, "Error: No such object: %s\n", n)
			continue
		}
		fmt.Fprintf(&b, "/%s %s %s %s\n", n, p.status, p.restarts, p.started)
	}
	res := system.Result{Stdout: []byte(b.String())}
	if e.Len() > 0 {
		return res, exitErr(1, e.String())
	}
	return res, nil
}

func (u *unitsRunner) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	if c.Name == "ss" && len(c.Args) == 1 && c.Args[0] == "-ltnupH" {
		return u.listenersTCPUDP(ctx, c)
	}
	if c.Name == "docker" && len(c.Args) >= 3 && c.Args[0] == "inspect" && c.Args[2] == containerFormat {
		return u.inspect(c)
	}
	if c.Name != "systemctl" || len(c.Args) < 3 || c.Args[0] != "show" || c.Args[2] != unitShowProps {
		return u.Runner.Run(ctx, c)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	cur := u.state
	if len(u.reads) > 0 {
		cur = u.reads[min(u.calls, len(u.reads)-1)]
	}
	u.calls++
	var b strings.Builder
	for i, unit := range c.Args[3:] {
		p, ok := cur[unit]
		if !ok {
			p = u.state[unit]
		}
		if i > 0 {
			b.WriteString("\n")
		}
		last, ok := u.lastRun[unit]
		if !ok {
			last = [2]string{"success", "0"}
		}
		fmt.Fprintf(&b, "Id=%s\nActiveState=%s\nSubState=%s\nNRestarts=%s\nInvocationID=%s\nResult=%s\nExecMainStartTimestampMonotonic=%s\n",
			unit, p.active, p.sub, p.restarts, p.invocation, last[0], last[1])
	}
	return system.Result{Stdout: []byte(b.String())}, nil
}

// unit changes the state of a unit for all the readings.
func (fx *healthFix) unit(name string, p unitProps) { fx.units.state[name] = p }

// container changes the state of a container for all the readings.
func (fx *healthFix) container(name string, p ctrProps) { fx.units.ctrs[name] = p }

// poolerStub answers the SSLRequest with 'S' then speaks TLS, like PgBouncer.
// reply 'N': refuse TLS.
func poolerStub(t *testing.T, cert, key []byte, reply byte, version uint16) net.Listener {
	t.Helper()
	pair, err := tls.X509KeyPair(cert, key)
	require.NoError(t, err)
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
				var req [8]byte
				if _, err := io.ReadFull(c, req[:]); err != nil {
					return
				}
				if binary.BigEndian.Uint32(req[:4]) != 8 || binary.BigEndian.Uint32(req[4:]) != 80877103 {
					return
				}
				if _, err := c.Write([]byte{reply}); err != nil || reply != 'S' {
					return
				}
				conf := &tls.Config{Certificates: []tls.Certificate{pair}}
				if version != 0 {
					conf.MaxVersion = version
				}
				tc := tls.Server(c, conf)
				if tc.Handshake() == nil {
					_, _ = io.Copy(io.Discard, tc)
				}
			}()
		}
	}()
	return ln
}

// countingConn counts the bytes read, one at a time: the handshake only reads
// its own records, not the alert that follows them.
type countingConn struct {
	net.Conn
	n atomic.Int64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p[:min(len(p), 1)])
	c.n.Add(int64(n))
	return n, err
}

// closeNotifyStub is poolerStub for a single connection: it returns, once
// the connection is over, the number of bytes received after the handshake
// (the close_notify alert of a clean end; 0 for an abrupt close).
func closeNotifyStub(t *testing.T, cert, key []byte) (net.Listener, <-chan int64) {
	t.Helper()
	pair, err := tls.X509KeyPair(cert, key)
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	after := make(chan int64, 1)
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		cc := &countingConn{Conn: raw}
		var req [8]byte
		if _, err := io.ReadFull(cc, req[:]); err != nil {
			return
		}
		_, _ = cc.Write([]byte{'S'})
		tc := tls.Server(cc, &tls.Config{Certificates: []tls.Certificate{pair}})
		if tc.Handshake() != nil {
			return
		}
		n := cc.n.Load()
		_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.Copy(io.Discard, tc)
		after <- cc.n.Load() - n
	}()
	return ln, after
}

func newHealthFix(t *testing.T) *healthFix {
	t.Helper()
	root := t.TempDir()
	cert, key, _, err := selfSigned(t, testDomain, time.Now().Add(60*24*time.Hour))
	require.NoError(t, err)
	fx := &healthFix{t: t, root: root, backups: filepath.Join(root, "backups"), cert: cert, key: key}
	files := system.Files{Root: root}
	require.NoError(t, files.MkdirAll("/etc/basalith/tls", 0o755, "", ""))
	require.NoError(t, os.WriteFile(filepath.Join(root, "/etc/basalith/tls/fullchain.pem"), cert, 0o644))
	makeHealthSpool(t, root)
	makeHealthPoolSpool(t, root)
	makeHealthDomainSpool(t, root)
	makeHealthUpdatesSpool(t, root)

	fake := systemtest.New(t)
	fake.On("ss -ltnpH", out(healthyListeners), nil)
	fake.On("tailscale status", system.Result{}, notFound("tailscale"))
	fake.On("ufw status", system.Result{}, notFound("ufw"))
	fake.On("nft -n list table inet basalith", out(nftTable), nil)
	fake.On("fail2ban-client status basalith-pgbouncer", out("Status for the jail: basalith-pgbouncer\n"), nil)
	fx.fake = fake

	ln := poolerStub(t, cert, key, 'S', 0)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(cert)
	fx.d = HealthDeps{
		Runner: fake,
		Files:  files,
		Host: hostcheck.Host{
			Resolver: fakeResolver{a: []net.IP{net.ParseIP(testPublicIP)}},
			Interfaces: func() ([]net.Addr, error) {
				return []net.Addr{&net.IPNet{IP: net.ParseIP(testPublicIP), Mask: net.CIDRMask(24, 32)}}, nil
			},
		},
		Config:  config.Config{Settings: config.Settings{PublicHost: testDomain, PoolerPort: 6432, Modules: modules.Defaults()}, BackupDir: fx.backups},
		Version: "1.2.3",
		Now:     time.Now,
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			assert.Equal(t, fmt.Sprintf("%s:6432", testDomain), addr)
			return (&net.Dialer{}).DialContext(ctx, network, ln.Addr().String())
		},
		RootCAs:     pool,
		SSHPorts:    func(context.Context) ([]int, error) { return []int{22}, nil },
		FreePercent: func(string) (float64, error) { return 40, nil },
	}
	fx.units = &unitsRunner{Runner: fake, state: map[string]unitProps{
		units.ConsoleService:     stableService,
		units.CertRenewTimer:     {"active", "waiting", "0", "inv-t1"},
		units.BackupTimer:        {"active", "waiting", "0", "inv-t2"},
		units.PoolerLogService:   stableService,
		units.CollectorService:   {"active", "running", "0", "inv-c"},
		units.LogTrimTimer:       {"active", "waiting", "0", "inv-t3"},
		units.InventoryTimer:     {"active", "waiting", "0", "inv-t4"},
		units.UpdatesCheckTimer:  {"active", "waiting", "0", "inv-t5"},
		units.AlertsRequestPath:  {"active", "waiting", "0", "inv-p1"},
		units.PoolRequestPath:    {"active", "waiting", "0", "inv-p2"},
		units.DomainRequestPath:  {"active", "waiting", "0", "inv-p3"},
		units.UpdatesRequestPath: {"active", "waiting", "0", "inv-p4"},
		units.UpdatesAutoTimer:   {"active", "waiting", "0", "inv-t6"},
	}, ctrs: map[string]ctrProps{"basalith-postgres": stableCtr, "basalith-pgbouncer": stableCtr}}
	fx.d.Runner = fx.units
	fx.d.Sleep = func(_ context.Context, d time.Duration) error { fx.sleeps = append(fx.sleeps, d); return nil }
	fx.backup("basalith", time.Now().Add(-3*time.Hour))
	// A recent updates check, with no finding.
	require.NoError(t, files.MkdirAll("/var/lib/basalith", 0o755, "", ""))
	require.NoError(t, updates.WriteState(files, updates.State{
		CheckedAt: time.Now().Add(-time.Hour),
		Basalith:  updates.BasalithCheck{Status: updates.StatusOK, Installed: "v1.2.3", Latest: "v1.2.3"},
		Postgres:  updates.PostgresCheck{Status: updates.StatusOK, Embedded: "18.6", Upstream: "18.6", EOL: time.Now().Add(5 * 365 * 24 * time.Hour)},
		Ubuntu:    updates.UbuntuCheck{Status: updates.StatusOK, Unattended: true},
	}))
	return fx
}

func (fx *healthFix) backup(db string, at time.Time) {
	fx.t.Helper()
	dir := filepath.Join(fx.backups, db)
	require.NoError(fx.t, os.MkdirAll(dir, 0o755))
	name := fmt.Sprintf("%s-%s.dump", db, at.UTC().Format(backup.TimeLayout))
	require.NoError(fx.t, os.WriteFile(filepath.Join(dir, name), []byte("PGDMP"), 0o640))
}

func byID(t *testing.T, rs []hostcheck.Result, id string) hostcheck.Result {
	t.Helper()
	for _, r := range rs {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no result %q", id)
	return hostcheck.Result{}
}

func TestHealth_AllGreen(t *testing.T) {
	fx := newHealthFix(t)
	rs := Health(context.Background(), fx.d)
	require.Len(t, rs, 16)
	for _, r := range rs {
		assert.Equal(t, hostcheck.OK, r.Status, "%s: %s → %s", r.ID, r.Detail, r.Fix)
	}
	assert.False(t, Blocked(rs))
	// The outputs read are those of the C locale.
	for _, c := range fx.fake.Calls() {
		if c.Cmd.Name == "ss" || c.Cmd.Name == "nft" {
			assert.Contains(t, c.Cmd.Env, "LC_ALL=C")
		}
	}
}

func TestHealth_ListeningSockets(t *testing.T) {
	cases := []struct {
		name, ss string
		fail     bool
		want     string
	}{
		{"postgres on 0.0.0.0", "LISTEN 0 4096 0.0.0.0:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\n", true, "0.0.0.0:5432"},
		{"postgres on [::]", "LISTEN 0 4096 [::]:5432 [::]:*\nLISTEN 0 4096 *:6432 *:*\n", true, "[::]:5432"},
		{"postgres on *", "LISTEN 0 4096 *:5432 *:*\nLISTEN 0 4096 *:6432 *:*\n", true, "*:5432"},
		{"postgres on the public address", "LISTEN 0 4096 203.0.113.10:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\n", true, "203.0.113.10:5432"},
		{"postgres on [::1]", "LISTEN 0 4096 [::1]:5432 [::]:*\nLISTEN 0 4096 *:6432 *:*\n", false, ""},
		{"postgres on 127.0.0.1", "LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\n", false, ""},
		{"postgres with zone", "LISTEN 0 4096 [fe80::1%eth0]:5432 [::]:*\nLISTEN 0 4096 *:6432 *:*\n", true, "[fe80::1%eth0]:5432"},
		{"console on *", "LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\nLISTEN 0 4096 *:7400 *:*\n", true, "*:7400"},
		{"pooler on *", "LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\n", false, ""},
		{"pooler on [::]", "LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 [::]:6432 [::]:*\n", false, ""},
		{"pooler local only", "LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 127.0.0.1:6432 0.0.0.0:*\n", true, "only listens on a local address"},
		{"pooler absent", "LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\n", true, "nothing is listening on the pooler port"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fx := newHealthFix(t)
			fx.fake.On("ss -ltnpH", out(c.ss), nil)
			r := byID(t, Health(context.Background(), fx.d), "sockets")
			if !c.fail {
				assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
				return
			}
			assert.Equal(t, hostcheck.Failed, r.Status)
			assert.True(t, r.Blocking)
			assert.Contains(t, r.Detail, c.want)
			assert.NotEmpty(t, r.Fix)
		})
	}
}

func TestHealth_ListeningSockets_ProblemsAreJoinedWithSemicolon(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ss -ltnpH", out("LISTEN 0 4096 0.0.0.0:5432 0.0.0.0:*\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "sockets")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "; nothing is listening on the pooler port")
	assert.NotContains(t, r.Detail, " ; ")
}

// Every check that puts several problems in one detail joins them with
// "; " (English), never " ; ".
func TestHealth_ProblemsAreJoinedWithSemicolon(t *testing.T) {
	t.Run("containers", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.container("basalith-pgbouncer", ctrProps{"exited", "0", "2026-11-12T09:00:00Z", false})
		fx.container("basalith-postgres", ctrProps{absent: true})
		r := byID(t, Health(context.Background(), fx.d), "containers")
		require.Len(t, r.Failures, 2)
		assert.Contains(t, r.Detail, "; basalith-")
		assert.NotContains(t, r.Detail, " ; ")
	})
	t.Run("console unit and requests folder", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.unit(units.ConsoleService, unitProps{"failed", "failed", "3", ""})
		require.NoError(t, os.Chmod(filepath.Join(fx.root, units.AlertsDropDir), 0o777))
		r := byID(t, Health(context.Background(), fx.d), "console")
		assert.Contains(t, r.Detail, "basalith-console.service is failed; requests folder refused: ")
		// A folder of root with the wrong mode: tmpfiles resets it, nothing
		// is moved.
		assert.Contains(t, r.Fix, ", then run sudo systemd-tmpfiles --create "+units.SpoolTmpfilesPath+".")
		assert.NotContains(t, r.Fix, "sudo mv")
		assert.NotContains(t, r.Fix, "sudo rm")
		assert.NotContains(t, r.Detail, " ; ")
	})
	t.Run("two requests folders", func(t *testing.T) {
		fx := newHealthFix(t)
		require.NoError(t, os.Chmod(filepath.Join(fx.root, units.AlertsDropDir), 0o777))
		require.NoError(t, os.Chmod(filepath.Join(fx.root, units.PoolDropDir), 0o777))
		r := byID(t, Health(context.Background(), fx.d), "console")
		assert.Contains(t, r.Detail, "the Alerts page cannot apply anything; requests folder refused: "+units.PoolDropDir)
		assert.NotContains(t, r.Detail, " ; ")
	})
	t.Run("certificate", func(t *testing.T) {
		fx := newHealthFix(t)
		src, srcKey, notAfter, err := selfSigned(t, testDomain, time.Now().Add(10*24*time.Hour))
		require.NoError(t, err)
		old, oldKey, oldAfter, err := selfSigned(t, testDomain, time.Now().Add(5*24*time.Hour))
		require.NoError(t, err)
		fx.provided(src, srcKey, old, oldKey)
		r := byID(t, Health(context.Background(), fx.d), "cert")
		assert.Equal(t, "the provided certificate expires on "+FormatDate(notAfter)+" (in 9 days); "+
			"your certificate was renewed, but PgBouncer still serves the old one (until "+FormatDate(oldAfter)+")", r.Detail)
	})
	t.Run("firewall", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("nft -n list table", out(strings.Replace(nftTable, "{ 80, 6432 }", "{ 80 }", 1)), nil)
		fx.d.Config.ExtraPorts = []int{3000}
		r := byID(t, Health(context.Background(), fx.d), "firewall")
		assert.Equal(t, "a port from the list (3000) is not open in the inet basalith table; the pooler port (6432) is not open in the inet basalith table", r.Detail)
		assert.NotContains(t, r.Detail, " ; ")
	})
	t.Run("backups timer and unreadable folder", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.unit(units.BackupTimer, unitProps{"inactive", "dead", "0", ""})
		require.NoError(t, os.RemoveAll(fx.backups))
		require.NoError(t, os.WriteFile(fx.backups, []byte("not a folder"), 0o644))
		r := byID(t, Health(context.Background(), fx.d), "backups")
		assert.True(t, strings.HasPrefix(r.Detail, "basalith-backup.timer is inactive; cannot read "), r.Detail)
	})
	t.Run("backups problems and first backups", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.d.Databases = []string{"fresh"}
		require.NoError(t, os.RemoveAll(fx.backups))
		fx.installDoneAt(time.Now().Add(-2 * time.Hour))
		r := byID(t, Health(context.Background(), fx.d), "backups")
		assert.Contains(t, r.Detail, "first backup tonight at 3:00; ")
		assert.NotContains(t, r.Detail, " ; ")

		fx.backup("basalith", time.Now().Add(-40*time.Hour))
		r = byID(t, Health(context.Background(), fx.d), "backups")
		assert.Equal(t, "basalith: last backup 40 h ago; fresh: first backup tonight at 3:00", r.Detail)
	})
}

func TestHealth_ListeningSockets_TailscaleAddressAllowed(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("tailscale status", out(`{"BackendState":"Running","Self":{"DNSName":"vps.ts.net.","TailscaleIPs":["100.64.0.10"]}}`), nil)
	fx.fake.On("tailscale ip -6", system.Result{}, exitErr(1, "no IPv6"))
	fx.fake.On("ss -ltnpH", out("LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\nLISTEN 0 4096 100.64.0.10:7400 0.0.0.0:*\n"), nil)
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "sockets").Status)

	fx.fake.On("ss -ltnpH", out("LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\nLISTEN 0 4096 100.64.0.99:7400 0.0.0.0:*\n"), nil)
	assert.Equal(t, hostcheck.Failed, byID(t, Health(context.Background(), fx.d), "sockets").Status)
}

func TestHealth_ListeningSockets_UnknownPortIsNonBlocking(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ss -ltnpH", out(healthyListeners+"LISTEN 0 511 *:8080 *:*\nLISTEN 0 511 0.0.0.0:8080 0.0.0.0:*\nLISTEN 0 511 127.0.0.1:9000 0.0.0.0:*\n"), nil)
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "ports")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Contains(t, r.Detail, "8080")
	assert.NotContains(t, r.Detail, "9000")
	assert.NotContains(t, r.Detail, "8080, 8080")
	assert.NotEmpty(t, r.Fix)
	assert.False(t, Blocked(rs), "an unknown port does not block")
	assert.Equal(t, hostcheck.OK, byID(t, rs, "sockets").Status)
}

func TestParseListeners(t *testing.T) {
	ls := parseListeners([]byte(`LISTEN 0 4096 [fe80::1%eth0]:80 [::]:*
LISTEN 0 4096 127.0.0.53%lo:53 0.0.0.0:*
LISTEN 0 4096 [::]:5432 [::]:*
LISTEN 0 4096 *:6432 *:*
garbage
LISTEN 0 4096 not-an-ip:99 x
`))
	require.Len(t, ls, 4)
	assert.False(t, ls[0].wild)
	assert.Equal(t, "fe80::1", ls[0].ip.String())
	assert.Equal(t, 80, ls[0].port)
	assert.Equal(t, "127.0.0.53", ls[1].ip.String())
	assert.True(t, ls[2].wild)
	assert.Equal(t, 5432, ls[2].port)
	assert.True(t, ls[3].wild)
}

func TestHealth_CertExpiringSoon(t *testing.T) {
	fx := newHealthFix(t)
	cert, _, _, err := selfSigned(t, testDomain, time.Now().Add(10*24*time.Hour))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "/etc/basalith/tls/fullchain.pem"), cert, 0o644))
	r := byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "in 9 days")
	assert.Equal(t, "Run sudo basalith cert renew --force.", r.Fix)
	assert.Contains(t, r.Fix, "sudo basalith cert renew --force")
}

func TestHealth_CertStates(t *testing.T) {
	fx := newHealthFix(t)
	r := byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Contains(t, r.Detail, "valid until")

	cert, _, _, _ := selfSigned(t, testDomain, time.Now().Add(-time.Hour))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, "/etc/basalith/tls/fullchain.pem"), cert, 0o644))
	r = byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "expired")

	require.NoError(t, os.Remove(filepath.Join(fx.root, "/etc/basalith/tls/fullchain.pem")))
	r = byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Fix, "cert renew --force")
}

func TestHealth_TLS(t *testing.T) {
	t.Run("full handshake, TLS 1.2 minimum", func(t *testing.T) {
		fx := newHealthFix(t)
		r := byID(t, Health(context.Background(), fx.d), "tls")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Contains(t, r.Detail, "TLS 1.3")
		// I-2: the end of validity of the served certificate, for the alerts.
		block, _ := pem.Decode(fx.cert)
		require.NotNil(t, block)
		served, err := x509.ParseCertificate(block.Bytes)
		require.NoError(t, err)
		assert.Equal(t, served.NotAfter, r.CertNotAfter)
	})
	// On the VM, a close without close_notify makes PgBouncer write
	// "WARNING tls_sbufio_recv: read failed: …unexpected eof while reading",
	// counted as a pooler error at each "basalith doctor".
	t.Run("clean end of the negotiation (close_notify)", func(t *testing.T) {
		fx := newHealthFix(t)
		ln, after := closeNotifyStub(t, fx.cert, fx.key)
		fx.d.Dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, n, ln.Addr().String())
		}
		r := byID(t, Health(context.Background(), fx.d), "tls")
		require.Equal(t, hostcheck.OK, r.Status, r.Detail)
		select {
		case n := <-after:
			assert.Positive(t, n, "no byte after the handshake: connection closed without close_notify")
		case <-time.After(5 * time.Second):
			t.Fatal("the server did not see the end of the connection")
		}
	})
	t.Run("server limited to TLS 1.2", func(t *testing.T) {
		fx := newHealthFix(t)
		ln := poolerStub(t, fx.cert, fx.key, 'S', tls.VersionTLS12)
		fx.d.Dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, n, ln.Addr().String())
		}
		r := byID(t, Health(context.Background(), fx.d), "tls")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Contains(t, r.Detail, "TLS 1.2")
	})
	t.Run("server limited to TLS 1.1 refused", func(t *testing.T) {
		fx := newHealthFix(t)
		ln := poolerStub(t, fx.cert, fx.key, 'S', tls.VersionTLS11)
		fx.d.Dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, n, ln.Addr().String())
		}
		r := byID(t, Health(context.Background(), fx.d), "tls")
		assert.Equal(t, hostcheck.Failed, r.Status)
	})
	t.Run("PgBouncer answers N", func(t *testing.T) {
		fx := newHealthFix(t)
		ln := poolerStub(t, fx.cert, fx.key, 'N', 0)
		fx.d.Dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, n, ln.Addr().String())
		}
		r := byID(t, Health(context.Background(), fx.d), "tls")
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.Contains(t, r.Detail, "does not offer TLS")
	})
	t.Run("certificate name verified", func(t *testing.T) {
		fx := newHealthFix(t)
		cert, key, _, _ := selfSigned(t, "other.example.com", time.Now().Add(60*24*time.Hour))
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(cert)
		fx.d.RootCAs = pool
		ln := poolerStub(t, cert, key, 'S', 0)
		fx.d.Dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, n, ln.Addr().String())
		}
		r := byID(t, Health(context.Background(), fx.d), "tls")
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.Contains(t, r.Detail, "refused")
		assert.Contains(t, r.Fix, "cert renew --force")
	})
	t.Run("connection failed", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.d.Dial = func(context.Context, string, string) (net.Conn, error) { return nil, io.ErrClosedPipe }
		r := byID(t, Health(context.Background(), fx.d), "tls")
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.Contains(t, r.Fix, "6432")
	})
	t.Run("silent server: 5 s timeout", func(t *testing.T) {
		if testing.Short() {
			t.Skip("waits 5 s")
		}
		fx := newHealthFix(t)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer ln.Close()
		fx.d.Dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, n, ln.Addr().String())
		}
		start := time.Now()
		r := byID(t, Health(context.Background(), fx.d), "tls")
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.Less(t, time.Since(start), 8*time.Second)
	})
}

func TestHealth_Containers(t *testing.T) {
	fx := newHealthFix(t)
	fx.container("basalith-pgbouncer", ctrProps{"exited", "0", "2026-11-12T09:00:00Z", false})
	r := byID(t, Health(context.Background(), fx.d), "containers")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "basalith-pgbouncer: stopped (exited)")
	assert.NotContains(t, r.Detail, "basalith-postgres")
	assert.Contains(t, r.Fix, "sudo docker start basalith-pgbouncer")

	fx.container("basalith-postgres", ctrProps{absent: true})
	r = byID(t, Health(context.Background(), fx.d), "containers")
	assert.Contains(t, r.Detail, "basalith-postgres: absent")
	assert.Contains(t, r.Fix, "sudo basalith install")
}

func TestHealth_ConsoleAndTimers(t *testing.T) {
	fx := newHealthFix(t)
	fx.unit(units.BackupTimer, unitProps{"inactive", "dead", "0", ""})
	r := byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "basalith-backup.timer is inactive")
	assert.Contains(t, r.Fix, "sudo systemctl enable --now basalith-backup.timer")

	fx.unit(units.ConsoleService, unitProps{"failed", "failed", "3", ""})
	r = byID(t, Health(context.Background(), fx.d), "console")
	assert.Contains(t, r.Detail, "basalith-console.service is failed")
	assert.Contains(t, r.Fix, "journalctl -u basalith-console.service")
}

func TestHealth_BackupStale(t *testing.T) {
	fx := newHealthFix(t)
	fx.backup("basalith", time.Now().Add(-30*time.Hour)) // the most recent stays the 3 h one
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "backups").Status)

	fx.backup("myproject", time.Now().Add(-30*time.Hour))
	r := byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "myproject: last backup 30 h ago")
	assert.NotContains(t, r.Detail, "basalith:")
	assert.Contains(t, r.Fix, "sudo basalith backup run")

	// A project known to the console but never backed up.
	fx.d.Databases = []string{"myproject", "fresh"}
	fx.backup("myproject", time.Now().Add(-time.Hour))
	r = byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "fresh: no backup", r.Detail)
}

func TestHealth_BackupNone(t *testing.T) {
	fx := newHealthFix(t)
	require.NoError(t, os.RemoveAll(fx.backups))
	r := byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "basalith: no backup", r.Detail)
}

func TestHealth_Disk(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.FreePercent = func(p string) (float64, error) {
		assert.Equal(t, "/var/lib", p)
		return 9, nil
	}
	r := byID(t, Health(context.Background(), fx.d), "disk")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "9% free")
	// Nothing that removes what Basalith did not put there: no prune of
	// the user's images; the journal command says it is the whole system's.
	assert.Equal(t, "Free up space: sudo journalctl --vacuum-size=200M for the whole system journal, a shorter backup retention (BASALITH_BACKUP_RETENTION_DAYS), or enlarge the disk at your hosting provider.", r.Fix)
	// Named item: --allow-unhealthy does not compare the rounded percentage.
	assert.Equal(t, []string{"/var/lib"}, r.Failures)

	assert.True(t, r.Blocking, "below 10% free: blocking, as before")
	assert.Equal(t, "9% free on /var/lib (more than 10% needed)", r.Detail)

	// Between 10 and 20 % free: a non-blocking note, same action.
	fix := r.Fix
	fx.d.FreePercent = func(string) (float64, error) { return 15, nil }
	r = byID(t, Health(context.Background(), fx.d), "disk")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Equal(t, "15% free on /var/lib: the disk is filling up", r.Detail)
	assert.Equal(t, fix, r.Fix)
	assert.Equal(t, []string{"/var/lib"}, r.Failures)

	fx.d.FreePercent = func(string) (float64, error) { return 25, nil }
	r = byID(t, Health(context.Background(), fx.d), "disk")
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "25% free on /var/lib", r.Detail)

	// Exactly 20 % free: no note; exactly 10 %: a note, not blocking.
	fx.d.FreePercent = func(string) (float64, error) { return 20, nil }
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "disk").Status)
	fx.d.FreePercent = func(string) (float64, error) { return 10, nil }
	r = byID(t, Health(context.Background(), fx.d), "disk")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)

	fx.d.FreePercent = func(string) (float64, error) { return 0, errors.New("statfs: permission denied") }
	r = byID(t, Health(context.Background(), fx.d), "disk")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, []string{"/var/lib"}, r.Failures)
}

func TestHealth_DNS(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Host.Resolver = fakeResolver{}
	r := byID(t, Health(context.Background(), fx.d), "dns")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.NotContains(t, r.Fix, "Enter", "the action does not mention the installer interface")
	assert.Contains(t, r.Fix, "sudo basalith doctor")
}

// The emitters (hostcheck, acme, poolersetup) end their actions with the
// English phrases after their translation; the rewrites must keep working.
func TestDoctorFix_Rewrites(t *testing.T) {
	assert.Equal(t, "Create this record, then run sudo basalith doctor again.", doctorFix("Create this record, then press Enter."))
	assert.Equal(t, "Nothing to rewrite.", doctorFix("Nothing to rewrite."))
}

func TestRetargetFix_Rewrites(t *testing.T) {
	const again = "run sudo basalith module enable certificate again"
	for in, want := range map[string]string{
		"Open 80/tcp in your hosting provider's firewall, then press Enter.":       "Open 80/tcp in your hosting provider's firewall, then " + again + ".",
		"Check the pooler (sudo docker ps), then run sudo basalith install again.": "Check the pooler (sudo docker ps), then " + again + ".",
		"Run the command again; if it happens again, run sudo basalith doctor.":    "Run the command again; if it happens again, run sudo basalith doctor.",
		"Wait about an hour, then run the command again.":                          "Wait about an hour, then " + again + ".",
	} {
		assert.Equal(t, want, retargetFix(in, again), in)
	}
}

// The actions emitted by the real packages (hostcheck, acme, units) go
// through the rewrites: no "press Enter" is left for doctor, and the command
// being run replaces the installer wording.
func TestFixRewrites_RealEmitters(t *testing.T) {
	const again = "run sudo basalith module enable certificate again"
	ctx := context.Background()

	_, timeoutFix := acme.Explain(fmt.Errorf("x: %w", context.DeadlineExceeded))
	_, port80Fix := acme.Explain(errors.New("dial tcp 1.2.3.4:80: connect: connection refused"))
	docker := hostcheck.Host{Runner: systemtest.New(t).On("docker --version",
		system.Result{Stdout: []byte("Docker version 20.10.24, build x\n")}, nil)}.Docker(ctx)
	require.Equal(t, hostcheck.Failed, docker.Status)
	var ue *units.Error
	require.ErrorAs(t, units.DaemonReload(ctx, systemtest.New(t).On("systemctl daemon-reload", system.Result{}, errors.New("boom"))), &ue)

	cases := []struct{ name, fix, doctor, retargeted string }{
		{"acme port 80", port80Fix,
			"Open 80/tcp in your hosting provider's firewall, then run sudo basalith doctor again.",
			"Open 80/tcp in your hosting provider's firewall, then " + again + "."},
		{"acme timeout", timeoutFix,
			"Wait a moment, then run the command again; if it keeps happening, run sudo basalith doctor.",
			"Wait a moment, then " + again + "; if it keeps happening, run sudo basalith doctor."},
		{"hostcheck docker", docker.Fix,
			"Install Docker 24 or later from Docker's repository (https://docs.docker.com/engine/install/), then run sudo basalith doctor again.",
			"Install Docker 24 or later from Docker's repository (https://docs.docker.com/engine/install/), then " + again + "."},
		{"units", ue.Fix,
			"Run \"sudo systemctl daemon-reload\" to see the error, then run sudo basalith install again.",
			"Run \"sudo systemctl daemon-reload\" to see the error, then " + again + "."},
	}
	for _, c := range cases {
		assert.Equal(t, c.doctor, doctorFix(c.fix), c.name)
		assert.Equal(t, c.retargeted, retargetFix(c.fix, again), c.name)
	}
}

func TestHealth_Firewall(t *testing.T) {
	t.Run("table absent", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("nft -n list table", system.Result{}, exitErr(1, "Error: No such file or directory"))
		r := byID(t, Health(context.Background(), fx.d), "firewall")
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.Contains(t, r.Detail, "inet basalith")
		assert.NotEmpty(t, r.Fix)
	})
	t.Run("SSH on another port, absent from the table: reported once, by ssh-rules", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.d.SSHPorts = func(context.Context) ([]int, error) { return []int{22, 2222}, nil }
		rs := Health(context.Background(), fx.d)
		r := byID(t, rs, "firewall")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.NotContains(t, r.Detail, "SSH", "SSH is not said open while a port is missing")
		s := byID(t, rs, "ssh-rules")
		assert.Equal(t, hostcheck.Failed, s.Status)
		assert.True(t, s.Blocking)
		assert.Equal(t, "sshd listens on 2222, which the firewall does not let in", s.Detail)
	})
	t.Run("ensemble de ports", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("nft -n list table", out(strings.Replace(nftTable, "tcp dport 22 accept", "tcp dport { 22, 2222 } accept", 1)), nil)
		fx.d.SSHPorts = func(context.Context) ([]int, error) { return []int{22, 2222}, nil }
		assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "firewall").Status)
	})
	t.Run("pooler absent from the table", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("nft -n list table", out(strings.Replace(nftTable, "{ 80, 6432 }", "{ 80 }", 1)), nil)
		r := byID(t, Health(context.Background(), fx.d), "firewall")
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.Contains(t, r.Detail, "6432")
	})
	t.Run("UFW active", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("ufw status", out("Status: active\n\nTo                         Action      From\n--                         ------      ----\n22/tcp                     ALLOW       Anywhere\n80/tcp                     ALLOW       Anywhere\n6432/tcp                   ALLOW       Anywhere\n22/tcp (v6)                ALLOW       Anywhere (v6)\n"), nil)
		r := byID(t, Health(context.Background(), fx.d), "firewall")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Contains(t, r.Detail, "UFW")
		for _, c := range fx.fake.Calls() {
			if c.Cmd.Name == "ufw" {
				assert.Contains(t, c.Cmd.Env, "LC_ALL=C")
			}
		}
	})
	t.Run("UFW without the SSH rule", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("ufw status", out("Status: active\n\n6432/tcp                   ALLOW       Anywhere\n"), nil)
		r := byID(t, Health(context.Background(), fx.d), "firewall")
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.Contains(t, r.Fix, "sudo ufw allow 22/tcp")
	})
	t.Run("UFW, OpenSSH profile", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("ufw status", out("Status: active\n\nOpenSSH                    ALLOW       Anywhere\n80/tcp                    ALLOW       Anywhere\n6432/tcp                  ALLOW       Anywhere\n"), nil)
		assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "firewall").Status)
	})
}

func TestHealth_FirewallUDP(t *testing.T) {
	t.Run("UDP port in the table", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.d.Config.ExtraUDPPorts = []int{51820}
		fx.fake.On("nft -n list table", out(strings.Replace(nftTable, "tcp dport { 80, 6432 } accept",
			"tcp dport { 80, 6432 } accept\n\t\tudp dport { 51820 } accept", 1)), nil)
		r := byID(t, Health(context.Background(), fx.d), "firewall")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Contains(t, r.Detail, "51820/udp")
	})
	t.Run("UDP port missing from the table", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.d.Config.ExtraUDPPorts = []int{51820}
		// Open in TCP only: it does not count.
		fx.fake.On("nft -n list table", out(strings.Replace(nftTable, "{ 80, 6432 }", "{ 80, 6432, 51820 }", 1)), nil)
		r := byID(t, Health(context.Background(), fx.d), "firewall")
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.Contains(t, r.Detail, "51820/udp")
		assert.NotEmpty(t, r.Fix)
	})
	t.Run("UFW, UDP port missing", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.d.Config.ExtraUDPPorts = []int{51820}
		fx.fake.On("ufw status", out("Status: active\n\n22/tcp                     ALLOW       Anywhere\n80/tcp                     ALLOW       Anywhere\n6432/tcp                   ALLOW       Anywhere\n51820/tcp                  ALLOW       Anywhere\n"), nil)
		r := byID(t, Health(context.Background(), fx.d), "firewall")
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.Contains(t, r.Detail, "51820/udp")
		assert.Contains(t, r.Fix, "sudo ufw allow 51820/udp")
	})
	t.Run("UFW, UDP port open", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.d.Config.ExtraUDPPorts = []int{51820, 53}
		fx.fake.On("ufw status", out("Status: active\n\n22/tcp                     ALLOW       Anywhere\n80/tcp                     ALLOW       Anywhere\n6432/tcp                   ALLOW       Anywhere\n51820/udp                  ALLOW       Anywhere\n53                         ALLOW       Anywhere\n"), nil)
		r := byID(t, Health(context.Background(), fx.d), "firewall")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	})
}

func TestNftPorts_UDP(t *testing.T) {
	table := "tcp dport { 22, 6432 } accept\nudp dport { 53, 51820 } accept\nudp dport 41641 accept\n"
	assert.Equal(t, map[int]bool{22: true, 6432: true}, nftPorts(table))
	assert.Equal(t, map[int]bool{53: true, 51820: true, 41641: true}, nftUDPPorts(table))
}

func TestHealth_Fail2ban(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("fail2ban-client status", system.Result{}, exitErr(255, "Sorry but the jail 'basalith-pgbouncer' does not exist"))
	r := byID(t, Health(context.Background(), fx.d), "fail2ban")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Fix, "fail2ban")
}

// With the cache, both jails must answer; the fix names the one that does not.
func TestHealth_Fail2banCacheJail(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Config.CachePort = 6380
	on := modules.Defaults()
	on[modules.Cache] = true
	fx.fake.On("fail2ban-client status basalith-valkey", out(""), nil)
	r := fx.d.checkFail2ban(context.Background(), on)
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "the basalith-pgbouncer jail watches port 6432, the basalith-valkey jail port 6380", r.Detail)

	fx.fake.On("fail2ban-client status basalith-valkey", system.Result{}, exitErr(255, "Sorry but the jail 'basalith-valkey' does not exist"))
	r = fx.d.checkFail2ban(context.Background(), on)
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "the basalith-valkey jail is not responding", r.Detail)
	assert.Contains(t, r.Fix, "sudo fail2ban-client status basalith-valkey;")

	// Without the cache module its jail is not asked for.
	r = fx.d.checkFail2ban(context.Background(), modules.Defaults())
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "the basalith-pgbouncer jail watches port 6432", r.Detail)
}

func TestHealth_NoSecretInResults(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Config.PostgresPassword = "pg-secret-123"
	fx.d.Config.PoolerAdminDSN = "postgres://pgbouncer_admin:dsn-secret-456@127.0.0.1:6432/pgbouncer"
	fx.d.Config.S3.SecretKey = "s3-secret-789"
	fx.container("basalith-postgres", ctrProps{"exited", "0", "x", false})
	fx.container("basalith-pgbouncer", ctrProps{"exited", "0", "x", false})
	fx.d.Dial = func(context.Context, string, string) (net.Conn, error) { return nil, io.ErrClosedPipe }
	var all strings.Builder
	for _, r := range Health(context.Background(), fx.d) {
		all.WriteString(r.Title + r.Detail + r.Fix)
	}
	ov := Summarize(context.Background(), fx.d)
	all.WriteString(fmt.Sprint(ov))
	for _, s := range []string{"pg-secret-123", "dsn-secret-456", "s3-secret-789"} {
		assert.NotContains(t, all.String(), s)
	}
}

func TestSummarize(t *testing.T) {
	fx := newHealthFix(t)
	n := len(fx.fake.Calls())
	ov := Summarize(context.Background(), fx.d)
	assert.Equal(t, "1.2.3", ov.Version)
	assert.WithinDuration(t, time.Now().Add(60*24*time.Hour), ov.CertUntil, 2*time.Minute)
	assert.WithinDuration(t, time.Now().Add(-3*time.Hour), ov.LastBackup, time.Minute)
	assert.Len(t, fx.fake.Calls(), n, "no command: docker and systemctl are not run again")
}

func TestHealth_RunnerErrorsAreResults(t *testing.T) {
	// A Runner that fails everywhere does not make Health panic.
	fx := newHealthFix(t)
	fx.d.Runner = failingRunner{}
	rs := Health(context.Background(), fx.d)
	assert.Len(t, rs, 16)
	assert.True(t, Blocked(rs))
}

type failingRunner struct{}

func (failingRunner) Run(context.Context, system.Cmd) (system.Result, error) {
	return system.Result{}, io.ErrUnexpectedEOF
}

const nftTableNamed = `table inet basalith {
	chain input {
		type filter hook input priority filter; policy drop;
		iif "lo" accept
		tcp dport ssh accept
		tcp dport { http, 6432 } accept
	}
}
`

func TestHealth_Firewall_NumericListAndNamedServices(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("nft -n list table inet basalith", out(nftTableNamed), nil)
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "firewall").Status)
	assert.Equal(t, map[int]bool{22: true, 80: true, 443: true}, nftPorts("tcp dport { ssh, http, https } accept"))
	assert.Equal(t, map[int]bool{22: true, 23: true}, nftPorts("tcp dport 22-23 accept"))
	// The list is requested in numeric form.
	assert.Contains(t, fx.fake.Lines(), "nft -n list table inet basalith")
}

func TestUFWPorts(t *testing.T) {
	got := ufwPorts(`Status: active

To                         Action      From
--                         ------      ----
OpenSSH                    ALLOW       Anywhere
6432/tcp                   ALLOW       Anywhere
80/tcp (v6)                LIMIT       Anywhere (v6)
OpenSSH (v6)               ALLOW       Anywhere (v6)
25/tcp                     DENY        Anywhere
`)
	assert.Equal(t, map[int]bool{22: true, 6432: true, 80: true}, got)
	assert.Equal(t, map[int]bool{22: true}, ufwPorts("22/tcp (v6)                ALLOW       Anywhere (v6)\n"))
}

func TestHealth_TLS_ExpiredCertFails(t *testing.T) {
	fx := newHealthFix(t)
	cert, key, _, err := selfSigned(t, testDomain, time.Now().Add(-time.Minute))
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(cert)
	fx.d.RootCAs = pool
	ln := poolerStub(t, cert, key, 'S', 0)
	fx.d.Dial = func(ctx context.Context, n, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, ln.Addr().String())
	}
	r := byID(t, Health(context.Background(), fx.d), "tls")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "expired")
	assert.Contains(t, r.Fix, "cert renew --force")
}

func TestHealth_Sockets_TailscaleIPv6(t *testing.T) {
	fx := newHealthFix(t)
	const base = "LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\n"
	fx.fake.On("tailscale status", out(`{"BackendState":"Running","Self":{"DNSName":"vps.ts.net.","TailscaleIPs":["100.64.0.10","fd7a:115c:a1e0::1234"]}}`), nil)
	fx.fake.On("tailscale ip -6", out("fd7a:115c:a1e0::1234\n"), nil)
	fx.fake.On("ss -ltnpH", out(base+"LISTEN 0 4096 [fd7a:115c:a1e0::1234]:7400 [::]:*\n"), nil)
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "sockets").Status)
	// Another address of the range is not the node's.
	fx.fake.On("ss -ltnpH", out(base+"LISTEN 0 4096 [fd7a:115c:a1e0::9999]:7400 [::]:*\n"), nil)
	assert.Equal(t, hostcheck.Failed, byID(t, Health(context.Background(), fx.d), "sockets").Status)
	// Outside the Tailscale range: never local.
	fx.fake.On("tailscale ip -6", out("2001:db8::1\n"), nil)
	fx.fake.On("ss -ltnpH", out(base+"LISTEN 0 4096 [2001:db8::1]:7400 [::]:*\n"), nil)
	assert.Equal(t, hostcheck.Failed, byID(t, Health(context.Background(), fx.d), "sockets").Status)
}

func TestHealth_BackupDeletedProjectFolderDoesNotBlock(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Databases = []string{"alive"}
	fx.backup("alive", time.Now().Add(-2*time.Hour))
	fx.backup("deleted", time.Now().Add(-90*time.Hour)) // project deleted, folder left
	rs := Health(context.Background(), fx.d)
	assert.Equal(t, hostcheck.OK, byID(t, rs, "backups").Status)
	o := byID(t, rs, "backups-orphans")
	assert.Equal(t, hostcheck.OK, o.Status)
	assert.False(t, o.Blocking)
	assert.Contains(t, o.Detail, "deleted")
	assert.False(t, Blocked(rs))
	assert.Len(t, rs, 17)
}

func TestHealth_BackupProjectWithoutFolderBlocks(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Databases = []string{"fresh"}
	r := byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "fresh: no backup", r.Detail)
}

func (fx *healthFix) installDoneAt(at time.Time) {
	fx.t.Helper()
	files := fx.d.Files
	require.NoError(fx.t, files.MkdirAll("/var/lib/basalith", 0o755, "", ""))
	st, err := Load(files, StatePath)
	require.NoError(fx.t, err)
	require.NoError(fx.t, st.MarkDone(7, at))
}

func TestHealth_BackupRightAfterInstall(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Databases = []string{"fresh"}
	require.NoError(t, os.RemoveAll(fx.backups))
	fx.installDoneAt(time.Now().Add(-2 * time.Hour))
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "backups")
	assert.NotEqual(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Contains(t, r.Detail, "fresh: first backup tonight at 3:00")
	assert.Contains(t, r.Detail, "basalith: first backup tonight at 3:00")
	assert.False(t, Blocked(rs))

	// A stale backup stays blocking, even right after the installation.
	fx.backup("basalith", time.Now().Add(-40*time.Hour))
	r = byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "basalith: last backup 40 h ago")

	// More than 26 h after step 7: the 26 h rule applies.
	fx = newHealthFix(t)
	fx.d.Databases = []string{"fresh"}
	fx.installDoneAt(time.Now().Add(-30 * time.Hour))
	r = byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "fresh: no backup")
}

// The checks that group several items name them one by one:
// "upgrade --allow-unhealthy" compares these items, not the whole check.
func TestHealth_NamesFailedElements(t *testing.T) {
	fx := newHealthFix(t)
	fx.container("basalith-pgbouncer", ctrProps{"exited", "0", "2026-11-12T09:00:00Z", false})
	fx.unit(units.BackupTimer, unitProps{"inactive", "dead", "0", ""})
	fx.backup("myproject", time.Now().Add(-30*time.Hour))
	rs := Health(context.Background(), fx.d)
	assert.Equal(t, []string{"basalith-pgbouncer"}, byID(t, rs, "containers").Failures)
	assert.Equal(t, []string{"basalith-backup.timer", "myproject"}, byID(t, rs, "backups").Failures)
}

// A unit whose file does not exist yet (version that did not install
// it) is marked absent: the reconcile will install it.
func TestHealth_AbsentUnitIsMarked(t *testing.T) {
	fx := newHealthFix(t)
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, units.UnitDir), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, units.UnitDir, units.BackupTimer), []byte("x"), 0o644))
	fx.unit(units.BackupTimer, unitProps{"inactive", "dead", "0", ""})
	fx.unit(units.PoolerLogService, unitProps{"inactive", "dead", "0", ""})
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "services")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking, "doctor stays blocking: the unit must be installed")
	assert.Equal(t, []string{"basalith-pooler-log.service"}, r.Failures)
	assert.Equal(t, []string{"basalith-pooler-log.service"}, r.Absent)
	assert.Equal(t, []string{"basalith-pooler-log.service is inactive"}, r.FailureDetails)
	b := byID(t, rs, "backups")
	assert.Equal(t, []string{"basalith-backup.timer"}, b.Failures)
	assert.Empty(t, b.Absent, "the timer has its file: only inactive")
	assert.Equal(t, []string{"basalith-backup.timer is inactive"}, b.FailureDetails)
}

// A service is only healthy if it is stable: active/running, then the same
// InvocationID and the same NRestarts after the stability delay (5 s).
func TestHealth_StableServiceIsHealthy(t *testing.T) {
	fx := newHealthFix(t)
	r := byID(t, Health(context.Background(), fx.d), "console")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	assert.Equal(t, []time.Duration{5 * time.Second}, fx.sleeps)
	assert.Equal(t, 2, fx.units.calls, "one command per reading, for all the units")
	assert.Equal(t, 2, fx.units.ctrCalls, "one docker inspect command per reading, for the two containers")
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "containers").Status)
}

// Measured on a VM: console in a restart loop, 1% of readings
// "active". An "active" reading is no longer enough.
func TestHealth_CrashLoopingServiceIsUnhealthy(t *testing.T) {
	cases := map[string]unitProps{
		"waiting for a restart":     {"activating", "auto-restart", "15", ""},
		"restarted in the meantime": {"active", "running", "15", "inv-2"},
		"new invocation":            {"active", "running", "14", "inv-2"},
	}
	for name, after := range cases {
		t.Run(name, func(t *testing.T) {
			fx := newHealthFix(t)
			fx.units.reads = []map[string]unitProps{
				{units.ConsoleService: {"active", "running", "14", "inv-1"}},
				{units.ConsoleService: after},
			}
			r := byID(t, Health(context.Background(), fx.d), "console")
			assert.Equal(t, hostcheck.Failed, r.Status)
			assert.True(t, r.Blocking)
			assert.Equal(t, []string{units.ConsoleService}, r.Failures)
			assert.Contains(t, r.Detail, units.ConsoleService)
			assert.Contains(t, r.Fix, "journalctl -u "+units.ConsoleService)
		})
	}
}

// Not "running" (start in progress): unhealthy, without waiting.
func TestHealth_ServiceNotRunning(t *testing.T) {
	fx := newHealthFix(t)
	fx.unit(units.ConsoleService, unitProps{"activating", "auto-restart", "21", ""})
	r := byID(t, Health(context.Background(), fx.d), "console")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "basalith-console.service is activating")
}

// The automatic security update timer is only read with its
// module: stopped, no security update would be installed.
func TestHealth_UpdatesAutoTimer(t *testing.T) {
	fx := newHealthFix(t)
	r := byID(t, Health(context.Background(), fx.d), "updates-auto")
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "basalith-updates-auto.timer active, every night at 04:00", r.Detail)

	fx.unit(units.UpdatesAutoTimer, unitProps{"inactive", "dead", "0", ""})
	r = byID(t, Health(context.Background(), fx.d), "updates-auto")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Equal(t, []string{units.UpdatesAutoTimer}, r.Failures)

	set := modules.Defaults()
	set[modules.Updates] = false
	fx.d.Config.Modules = set
	r = byID(t, Health(context.Background(), fx.d), "updates-auto")
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "disabled: Basalith only warns", r.Detail)
}

// The timers keep the old rule: ActiveState=active is enough.
// doctor follows the inventory timer in the core services: stopped, the
// "Server" page of the console grows old without saying anything.
func TestHealth_CoreUnitsIncludeInventoryTimer(t *testing.T) {
	fx := newHealthFix(t)
	fx.unit(units.InventoryTimer, unitProps{"inactive", "dead", "0", ""})
	r := byID(t, Health(context.Background(), fx.d), "services")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, []string{units.InventoryTimer}, r.Failures)
}

// The inventory timer runs but its service fails at each run:
// the "Server" page is no longer up to date, doctor says so.
func TestHealth_InventoryServiceFailing(t *testing.T) {
	fx := newHealthFix(t)
	fx.units.lastRun = map[string][2]string{units.InventoryService: {"exit-code", "123456789"}}
	r := byID(t, Health(context.Background(), fx.d), "services")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, []string{units.InventoryTimer}, r.Failures)
	assert.Contains(t, r.Detail, "The server inventory fails")
	assert.Contains(t, r.Fix, "sudo systemctl status basalith-inventory.service")
	assert.NotContains(t, r.Fix, "enable --now")

	// Never started (right after the installation): nothing to say.
	fx = newHealthFix(t)
	fx.units.lastRun = map[string][2]string{units.InventoryService: {"exit-code", "0"}}
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "services").Status)
	// Last run succeeded.
	fx = newHealthFix(t)
	fx.units.lastRun = map[string][2]string{units.InventoryService: {"success", "123456789"}}
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "services").Status)
}

func TestHealth_TimersOnlyNeedActive(t *testing.T) {
	fx := newHealthFix(t)
	fx.unit(units.BackupTimer, unitProps{"active", "running", "0", "inv-x"})
	fx.units.reads = []map[string]unitProps{{}, {units.BackupTimer: {"active", "waiting", "0", "inv-y"}}}
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "backups").Status)
}

// The result carries the identity of the stable services: "upgrade apply"
// compares two readings spaced apart.
func TestHealth_ConsoleInstances(t *testing.T) {
	fx := newHealthFix(t)
	rs := Health(context.Background(), fx.d)
	assert.Equal(t, []string{units.ConsoleService + "=inv-1/0"}, byID(t, rs, "console").Instances)
	assert.Equal(t, []string{units.PoolerLogService + "=inv-1/0", units.CollectorService + "=inv-c/0"}, byID(t, rs, "services").Instances)
}

// A container in a restart loop (Docker policy) may be read
// "running" at moments: RestartCount or State.StartedAt changing in
// 5 s make it unhealthy.
func TestHealth_RestartingContainerIsUnhealthy(t *testing.T) {
	cases := map[string]ctrProps{
		"RestartCount increases": {"running", "4", "2026-11-12T10:00:05Z", false},
		"restarts":               {"restarting", "4", "2026-11-12T10:00:05Z", false},
		"restarted, same count":  {"running", "3", "2026-11-12T10:00:05Z", false},
	}
	for name, after := range cases {
		t.Run(name, func(t *testing.T) {
			fx := newHealthFix(t)
			fx.units.ctrReads = []map[string]ctrProps{
				{"basalith-postgres": {"running", "3", "2026-11-12T10:00:00Z", false}},
				{"basalith-postgres": after},
			}
			r := byID(t, Health(context.Background(), fx.d), "containers")
			assert.Equal(t, hostcheck.Failed, r.Status)
			assert.Equal(t, []string{"basalith-postgres"}, r.Failures)
			assert.Contains(t, r.Detail, "basalith-postgres")
			assert.NotContains(t, r.Detail, "basalith-pgbouncer")
			assert.Contains(t, r.Fix, "docker logs --tail 50 basalith-postgres")
			assert.Equal(t, []time.Duration{5 * time.Second}, fx.sleeps, "a single wait for containers and services")
		})
	}
}

// Stable containers: healthy, and their identity is carried for apply.
func TestHealth_ContainerInstances(t *testing.T) {
	fx := newHealthFix(t)
	r := byID(t, Health(context.Background(), fx.d), "containers")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	assert.Equal(t, []string{"basalith-postgres=2026-11-12T10:00:00.1Z/0", "basalith-pgbouncer=2026-11-12T10:00:00.1Z/0"}, r.Instances)
}

// Docker not responding: the two containers, without waiting.
func TestHealth_DockerDown(t *testing.T) {
	fx := newHealthFix(t)
	fx.units.dockerDown = true
	r := byID(t, Health(context.Background(), fx.d), "containers")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "basalith-postgres: Docker is not responding")
	assert.Equal(t, []string{"basalith-postgres", "basalith-pgbouncer"}, r.Failures)
}

func TestHealth_SocketsUseConfiguredPorts(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Config.PostgresPort, fx.d.Config.ConsolePort = 5433, 7500
	fx.fake.On("ss -ltnpH", out("LISTEN 0 4096 0.0.0.0:5433 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\nLISTEN 0 4096 127.0.0.1:7500 0.0.0.0:*\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "sockets")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "Postgres is listening on 0.0.0.0:5433")

	fx.fake.On("ss -ltnpH", out("LISTEN 0 4096 127.0.0.1:5433 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\nLISTEN 0 4096 *:7500 *:*\n"), nil)
	r = byID(t, Health(context.Background(), fx.d), "sockets")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "The console is listening on *:7500")

	fx.fake.On("ss -ltnpH", out("LISTEN 0 4096 127.0.0.1:5433 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\nLISTEN 0 4096 127.0.0.1:7500 0.0.0.0:*\n"), nil)
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "sockets").Status)
	// The configured port is known: it is not an "other port".
	fx.fake.On("ss -ltnpH", out("LISTEN 0 4096 127.0.0.1:5433 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\nLISTEN 0 4096 *:5432 *:*\n"), nil)
	assert.Contains(t, byID(t, Health(context.Background(), fx.d), "ports").Detail, "5432")
}

// --- modules -------------------------------------------------------------

// off disables modules.
func (fx *healthFix) off(ns ...modules.Name) {
	set := modules.Defaults()
	for k, v := range fx.d.Config.Modules {
		set[k] = v
	}
	for _, n := range ns {
		set[n] = false
	}
	fx.d.Config.Modules = set
}

func (fx *healthFix) write(path string, data []byte) {
	fx.t.Helper()
	full := filepath.Join(fx.root, path)
	require.NoError(fx.t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(fx.t, os.WriteFile(full, data, 0o644))
}

// serve makes the pooler serve cert (and adds it to the authorities).
func (fx *healthFix) serve(cert, key []byte) {
	fx.t.Helper()
	ln := poolerStub(fx.t, cert, key, 'S', 0)
	fx.d.RootCAs.AppendCertsFromPEM(cert)
	fx.d.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, ln.Addr().String())
	}
}

// provided switches to the provided certificate: source (cert, key), served copy
// copy (also served by the pooler), marker "provided".
func (fx *healthFix) provided(cert, key, copyCert, copyKey []byte) {
	fx.t.Helper()
	fx.off(modules.Certificate)
	fx.d.Config.TLSCertFile, fx.d.Config.TLSKeyFile = providedCert, providedKey
	fx.write(providedCert, cert)
	fx.write(providedKey, key)
	fx.write("/etc/basalith/tls/fullchain.pem", copyCert)
	fx.write(CertSourcePath, []byte(SourceProvided+"\n"))
	fx.serve(copyCert, copyKey)
}

func TestHealth_ModulesLine(t *testing.T) {
	fx := newHealthFix(t)
	fx.off(modules.Certificate, modules.Firewall, modules.Alerts)
	fx.write(modules.ViewPath, []byte(`{"modules":{},"expect":{},"alertChannels":["telegram"]}`))
	fx.write("/etc/basalith/alerts.conf", []byte("BASALITH_TELEGRAM_TOKEN=123456:token-secret-xyz\nBASALITH_TELEGRAM_CHAT=42\n"))
	rs := Health(context.Background(), fx.d)
	r := rs[0]
	assert.Equal(t, "modules", r.ID)
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "certificate disabled · firewall disabled · protection, backups enabled · cache disabled · console enabled · alerts disabled · updates enabled · alerts: Telegram configured, Discord not configured", r.Detail)
	for _, r := range rs {
		assert.NotContains(t, r.Title+r.Detail+r.Fix+strings.Join(r.FailureDetails, ""), "token-secret-xyz")
	}
}

func TestHealth_DisabledModulesNotReported(t *testing.T) {
	fx := newHealthFix(t)
	fx.provided(fx.cert, fx.key, fx.cert, fx.key)
	fx.off(modules.Console, modules.Backups)
	gone := unitProps{"inactive", "dead", "0", ""}
	for _, u := range []string{units.CertRenewTimer, units.ConsoleService, units.BackupTimer} {
		fx.unit(u, gone)
	}
	rs := Health(context.Background(), fx.d)
	for _, r := range rs {
		for _, u := range []string{units.CertRenewTimer, units.ConsoleService, units.BackupTimer} {
			assert.NotContains(t, r.Failures, u, r.ID)
			assert.NotContains(t, r.Detail, u, r.ID)
		}
	}
	assert.False(t, Blocked(rs), "%v", rs)
	c := byID(t, rs, "console")
	assert.Equal(t, hostcheck.OK, c.Status)
	assert.Equal(t, "disabled", c.Detail)
	cert := byID(t, rs, "cert")
	assert.Equal(t, hostcheck.OK, cert.Status, cert.Detail)
	assert.Contains(t, cert.Detail, "provided certificate")
}

func TestHealth_BackupsDisabledWarns(t *testing.T) {
	fx := newHealthFix(t)
	fx.off(modules.Backups)
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Equal(t, "backups disabled", r.Detail)
	assert.Equal(t, "To enable them again: sudo basalith module enable backups.", r.Fix)
	assert.False(t, Blocked(rs))
}

func TestHealth_ProvidedCertExpiring(t *testing.T) {
	fx := newHealthFix(t)
	cert, key, notAfter, err := selfSigned(t, testDomain, time.Now().Add(10*24*time.Hour))
	require.NoError(t, err)
	fx.provided(cert, key, cert, key)
	r := byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Equal(t, "the provided certificate expires on "+FormatDate(notAfter)+" (in 9 days)", r.Detail)
	assert.Contains(t, r.Fix, "sudo basalith cert reload")
}

func TestHealth_ProvidedCertUnreadable(t *testing.T) {
	fx := newHealthFix(t)
	fx.provided(fx.cert, fx.key, fx.cert, fx.key)
	require.NoError(t, os.Remove(filepath.Join(fx.root, providedCert)))
	r := byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Contains(t, r.Detail, "The provided certificate")
	assert.Contains(t, r.Detail, providedCert)
	assert.NotEmpty(t, r.Fix)
}

// Review Focus 1: the source was renewed, the served copy not.
func TestHealth_ProvidedCertRenewedButNotReloaded(t *testing.T) {
	fx := newHealthFix(t)
	src, srcKey, _, err := selfSigned(t, testDomain, time.Now().Add(80*24*time.Hour))
	require.NoError(t, err)
	old, oldKey, oldAfter, err := selfSigned(t, testDomain, time.Now().Add(5*24*time.Hour))
	require.NoError(t, err)
	fx.provided(src, srcKey, old, oldKey)
	r := byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Equal(t, "your certificate was renewed, but PgBouncer still serves the old one (until "+FormatDate(oldAfter)+")", r.Detail)
	assert.Equal(t, "Run sudo basalith cert reload, and add it to the renewal: "+DeployHookLine+".", r.Fix)

	// Copy up to date on disk, but not reloaded yet: the served
	// certificate is authoritative.
	fx.write("/etc/basalith/tls/fullchain.pem", src)
	fx.write(CertSourcePath, []byte(SourcePending+"\n"))
	r = byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "PgBouncer still serves the old one (until "+FormatDate(oldAfter)+")")

	// Reloaded: PgBouncer serves the source.
	fx.serve(src, srcKey)
	r = byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
}

// Let's Encrypt renewed, RELOAD missed: PgBouncer serves the old one.
func TestHealth_ACMECertRenewedButNotReloaded(t *testing.T) {
	fx := newHealthFix(t)
	renewed, _, _, err := selfSigned(t, testDomain, time.Now().Add(89*24*time.Hour))
	require.NoError(t, err)
	fx.write("/etc/basalith/tls/fullchain.pem", renewed)
	r := byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Contains(t, r.Detail, "PgBouncer still serves the old one (until ")
	assert.Equal(t, "Run sudo basalith cert renew: it redoes the reload without cutting connections.", r.Fix)
	assert.NotContains(t, r.Fix, "docker restart", "a restart would cut the connections")
}

// Review Focus 4.
func TestHealth_Port80HeldByOtherProgram(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ss -ltnpH", out(healthyListeners+`LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=812,fd=6))`+"\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "sockets")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Contains(t, r.Detail, "nginx is listening on port 80: the certificate renewal (Let's Encrypt, port 80) will fail")
	assert.Contains(t, r.Fix, "Free port 80, or disable the certificate module and provide your certificate (sudo basalith module disable certificate --cert … --key …).")

	// Without the certificate module, port 80 is not Basalith's.
	fx.off(modules.Certificate)
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "sockets").Status)
}

func TestHealth_ConfiguredPortHeldByOther(t *testing.T) {
	fx := newHealthFix(t)
	base := "LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\n"
	fx.fake.On("ss -ltnpH", out(base+`LISTEN 0 511 127.0.0.1:7400 0.0.0.0:* users:(("nginx",pid=812,fd=6))`+"\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "sockets")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Contains(t, r.Detail, "nginx is listening on console port 7400")

	fx.fake.On("ss -ltnpH", out(base+`LISTEN 0 4096 127.0.0.1:7400 0.0.0.0:* users:(("basalith",pid=900,fd=7))`+"\n"), nil)
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "sockets").Status)

	// Console disabled: the port is no longer its own.
	fx.off(modules.Console)
	fx.fake.On("ss -ltnpH", out(base+`LISTEN 0 511 127.0.0.1:7400 0.0.0.0:* users:(("nginx",pid=812,fd=6))`+"\n"), nil)
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "sockets").Status)
}

func TestHealth_UnitsGroupedByModule(t *testing.T) {
	fx := newHealthFix(t)
	fx.unit(units.CertRenewTimer, unitProps{"inactive", "dead", "0", ""})
	fx.unit(units.CollectorService, unitProps{"failed", "failed", "5", ""})
	rs := Health(context.Background(), fx.d)
	cert := byID(t, rs, "cert")
	assert.Equal(t, hostcheck.Failed, cert.Status)
	assert.Equal(t, []string{units.CertRenewTimer}, cert.Failures)
	assert.Contains(t, cert.Fix, "sudo systemctl enable --now "+units.CertRenewTimer)
	svc := byID(t, rs, "services")
	assert.Equal(t, "Core services", svc.Title)
	assert.Equal(t, hostcheck.Failed, svc.Status)
	assert.Equal(t, []string{units.CollectorService}, svc.Failures)
	assert.Equal(t, hostcheck.OK, byID(t, rs, "console").Status)
	assert.Equal(t, []time.Duration{5 * time.Second}, fx.sleeps, "a single wait")
}

func TestHealthWith_AlertThresholds(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Databases = []string{"myproject"}
	fx.backup("myproject", time.Now().Add(-30*time.Hour))
	assert.Equal(t, hostcheck.Failed, byID(t, HealthWith(context.Background(), fx.d, DoctorThresholds), "backups").Status)
	assert.Equal(t, hostcheck.OK, byID(t, HealthWith(context.Background(), fx.d, AlertThresholds), "backups").Status)
	assert.Equal(t, Thresholds{CertMinRemaining: 14 * 24 * time.Hour, BackupMaxAge: 26 * time.Hour,
		DiskMinFreePercent: 10, DiskWarnFreePercent: 20}, DoctorThresholds)
	assert.Equal(t, Thresholds{CertMinRemaining: 14 * 24 * time.Hour, BackupMaxAge: 36 * time.Hour,
		DiskMinFreePercent: 10, DiskWarnFreePercent: 20}, AlertThresholds)
}

func TestHealth_FirewallDisabledOK(t *testing.T) {
	fx := newHealthFix(t)
	fx.off(modules.Firewall)
	fx.fake.On("ss -ltnpH", out(healthyListeners+"LISTEN 0 511 *:8080 *:*\n"), nil)
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "firewall")
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "disabled: managed outside Basalith", r.Detail)
	for _, l := range fx.fake.Lines() {
		assert.NotContains(t, l, "nft")
		assert.NotContains(t, l, "ufw")
	}
	// Module off: "basalith firewall close" is refused, the fix points to the
	// user's own firewall.
	assert.Contains(t, byID(t, rs, "ports").Fix, "close its port in your firewall")
	assert.NotContains(t, byID(t, rs, "ports").Fix, "basalith firewall")
}

const ufwHead = "Status: active\n\nTo                         Action      From\n--                         ------      ----\n"

func TestHealth_UFWUserRuleCounts(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ufw status", out(ufwHead+
		"22/tcp                     ALLOW IN    Anywhere                   # basalith\n"+
		"80/tcp                     ALLOW IN    Anywhere                   # basalith\n"+
		"6432/tcp                   ALLOW IN    Anywhere\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "firewall")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)

	// A user rule limited to a source: the port counts, the
	// detail says so.
	fx.fake.On("ufw status", out(ufwHead+
		"22/tcp                     ALLOW IN    Anywhere                   # basalith\n"+
		"80/tcp                     ALLOW IN    Anywhere                   # basalith\n"+
		"6432/tcp                   ALLOW IN    198.51.100.7\n"), nil)
	r = byID(t, Health(context.Background(), fx.d), "firewall")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	assert.Contains(t, r.Detail, " open; 6432 limited by your rule (source, interface or destination)")
}

func TestHealth_UFWMissingPort(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ufw status", out(ufwHead+
		"22/tcp                     ALLOW IN    Anywhere                   # basalith\n"+
		"80/tcp                     ALLOW IN    Anywhere                   # basalith\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "firewall")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Contains(t, r.Detail, "6432")
	assert.Contains(t, r.Fix, "sudo ufw allow 6432/tcp")

	// The listed ports are expected too.
	fx.d.Config.ExtraPorts = []int{3000}
	fx.fake.On("ufw status", out(ufwHead+
		"22/tcp                     ALLOW IN    Anywhere                   # basalith\n"+
		"80/tcp                     ALLOW IN    Anywhere                   # basalith\n"+
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith\n"), nil)
	r = byID(t, Health(context.Background(), fx.d), "firewall")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Contains(t, r.Detail, "3000")
	assert.Contains(t, r.Fix, "sudo ufw allow 3000/tcp")
}

// --- passe 1 de revue --------------------------------------------------------

// Copy not reloaded yet, PgBouncer unreachable: same wording as
// when the served certificate is known.
func TestHealth_PendingMarkerUnknownServedWording(t *testing.T) {
	fx := newHealthFix(t)
	fx.provided(fx.cert, fx.key, fx.cert, fx.key)
	fx.write(CertSourcePath, []byte(SourcePending+"\n"))
	fx.d.Dial = func(context.Context, string, string) (net.Conn, error) { return nil, io.ErrClosedPipe }
	r := byID(t, Health(context.Background(), fx.d), "cert")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "your certificate was renewed, but PgBouncer still serves the old one", r.Detail)
}

// Port 80 in the list, certificate module disabled: no remark.
func TestHealth_Port80InExtraPortsCertOff(t *testing.T) {
	fx := newHealthFix(t)
	fx.off(modules.Certificate)
	fx.d.Config.ExtraPorts = []int{80}
	fx.fake.On("ss -ltnpH", out(healthyListeners+`LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=812,fd=6))`+"\n"), nil)
	rs := Health(context.Background(), fx.d)
	assert.Equal(t, hostcheck.OK, byID(t, rs, "ports").Status, byID(t, rs, "ports").Detail)
	assert.Equal(t, hostcheck.OK, byID(t, rs, "sockets").Status)
}

func TestHealth_UFWSeveralRestrictedPorts(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ufw status", out(ufwHead+
		"22/tcp                     ALLOW IN    Anywhere                   # basalith\n"+
		"80/tcp                     ALLOW IN    198.51.100.7\n"+
		"6432/tcp                   ALLOW IN    198.51.100.7\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "firewall")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	assert.Contains(t, r.Detail, " open; 80, 6432 limited by your rule (source, interface or destination)")
}

// Another program on a module's port is named as a new
// check (remark after an update); the other problems of the
// same check, not.
func TestHealth_ForeignProgramIsNewCheck(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ss -ltnpH", out("LISTEN 0 4096 0.0.0.0:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\n"+
		`LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=812,fd=6))`+"\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "sockets")
	assert.True(t, r.Blocking, "doctor blocks it")
	held := "nginx is listening on port 80: the certificate renewal (Let's Encrypt, port 80) will fail"
	assert.Equal(t, []string{"Postgres is listening on 0.0.0.0:5432: reachable from outside the server", held}, r.Failures)
	assert.Equal(t, r.Failures, r.FailureDetails)
	assert.Equal(t, []string{held}, r.NewChecks)
	assert.Equal(t, []string{port80Fix}, r.NewCheckFixes)
}

// --- passe 2 de revue --------------------------------------------------------

// Unreadable folder and stopped timer: the error is named by its message,
// like the "backups|…" key of a binary from before the modules.
func TestHealth_BackupReadErrorNamedByMessage(t *testing.T) {
	fx := newHealthFix(t)
	fx.unit(units.BackupTimer, unitProps{"inactive", "dead", "0", ""})
	require.NoError(t, os.RemoveAll(fx.backups))
	require.NoError(t, os.WriteFile(fx.backups, []byte("not a folder"), 0o644))
	r := byID(t, Health(context.Background(), fx.d), "backups")
	require.Len(t, r.Failures, 2)
	assert.Equal(t, units.BackupTimer, r.Failures[0])
	assert.True(t, strings.HasPrefix(r.Failures[1], "cannot read "+fx.backups+": "), r.Failures[1])
	assert.Equal(t, r.Failures[1], r.FailureDetails[1])
}

// Another program holds the console port, and the console also listens
// on a public address: the exposure stays an ordinary failure.
func TestHealth_ConsoleExposedBesideForeignProgram(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ss -ltnpH", out("LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:*\nLISTEN 0 4096 *:6432 *:*\n"+
		`LISTEN 0 511 127.0.0.1:7400 0.0.0.0:* users:(("nginx",pid=812,fd=6))`+"\n"+
		`LISTEN 0 4096 0.0.0.0:7400 0.0.0.0:* users:(("basalith",pid=900,fd=7))`+"\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "sockets")
	assert.True(t, r.Blocking)
	exposed := "The console is listening on 0.0.0.0:7400: reachable from outside the server"
	assert.Contains(t, r.Failures, exposed)
	assert.NotContains(t, r.NewChecks, exposed)
	assert.Equal(t, []string{"nginx is listening on console port 7400"}, r.NewChecks)
}

// SSH accepted only on an interface ("ufw allow in on tailscale0 to
// any port 22"): the rule counts, and doctor never offers to open 22 to
// everyone.
func TestHealth_UFWSSHOnInterface(t *testing.T) {
	open := "80/tcp                     ALLOW IN    Anywhere                   # basalith\n" +
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith\n"
	for name, rules := range map[string]string{
		"port":                "22 on tailscale0           ALLOW IN    Anywhere\n22 (v6) on tailscale0      ALLOW IN    Anywhere (v6)\n",
		"port/tcp":            "22/tcp on tailscale0       ALLOW IN    Anywhere\n",
		"IPv6 only":           "22/tcp (v6) on tailscale0  ALLOW IN    Anywhere (v6)\n",
		"OpenSSH profile":     "OpenSSH on tailscale0      ALLOW IN    Anywhere\nOpenSSH (v6) on tailscale0 ALLOW IN    Anywhere (v6)\n",
		"whole interface":     "Anywhere on tailscale0     ALLOW IN    Anywhere\nAnywhere (v6) on tailscale0 ALLOW IN   Anywhere (v6)\n",
		"host address":        "100.64.0.1 22/tcp          ALLOW IN    Anywhere\n",
		"without IN (status)": "22 on tailscale0           ALLOW       Anywhere\n",
		"limited, one source": "22 on tailscale0           LIMIT IN    100.64.0.0/10\n",
	} {
		t.Run(name, func(t *testing.T) {
			fx := newHealthFix(t)
			fx.fake.On("ufw status", out(ufwHead+rules+open), nil)
			r := byID(t, Health(context.Background(), fx.d), "firewall")
			assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
			assert.NotContains(t, r.Detail+r.Fix, "ufw allow 22")
		})
	}
	// A rule on the outgoing interface opens nothing inbound.
	fx := newHealthFix(t)
	fx.fake.On("ufw status", out(ufwHead+"22 on tailscale0           ALLOW OUT   Anywhere\n"+open), nil)
	assert.Equal(t, hostcheck.Failed, byID(t, Health(context.Background(), fx.d), "firewall").Status)
	// A rule on an interface does not make the pooler open to
	// everyone. The detail says it is limited.
	fx = newHealthFix(t)
	fx.fake.On("ufw status", out(ufwHead+"22/tcp                     ALLOW IN    Anywhere\n80/tcp                     ALLOW IN    Anywhere\n6432 on eth0               ALLOW IN    Anywhere\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "firewall")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	assert.Contains(t, r.Detail, "6432 limited")
}

func poolFix(t *testing.T, live poolsettings.Values, err error) *healthFix {
	t.Helper()
	fx := newHealthFix(t)
	fx.d.Config.Settings.Pool = poolsettings.Defaults()
	fx.d.PoolLive = func(context.Context) (poolsettings.Values, error) { return live, err }
	return fx
}

func TestHealth_Pool_Absent(t *testing.T) {
	fx := newHealthFix(t)
	rs := Health(context.Background(), fx.d)
	for _, r := range rs {
		assert.NotEqual(t, "pool", r.ID)
	}
}

func TestHealth_Pool_Equal(t *testing.T) {
	fx := poolFix(t, poolsettings.Defaults(), nil)
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "pool")
	assert.Equal(t, "Connection pool settings", r.Title)
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "applied as basalith.conf gives them", r.Detail)
	assert.Equal(t, "containers", rs[1].ID)
	assert.Equal(t, "pool", rs[2].ID)
	assert.False(t, Blocked(rs))
}

func TestHealth_Pool_Gaps(t *testing.T) {
	const fix = "Run sudo basalith install to apply basalith.conf, or sudo basalith pool set to change the value."
	cases := []struct {
		name   string
		mut    func(*poolsettings.Values)
		detail string
	}{
		{"size", func(v *poolsettings.Values) { v.PoolSize = 10 }, "PgBouncer applies default_pool_size = 10, basalith.conf says 20"},
		{"reserve", func(v *poolsettings.Values) { v.Reserve = 2 }, "PgBouncer applies reserve_pool_size = 2, basalith.conf says 5"},
		{"mode", func(v *poolsettings.Values) { v.Mode = "session" }, "PgBouncer applies pool_mode = session, basalith.conf says transaction"},
		{"clients", func(v *poolsettings.Values) { v.MaxClients = 100 }, "PgBouncer applies max_client_conn = 100, basalith.conf says 1000"},
		{"max", func(v *poolsettings.Values) { v.MaxConnections = 50 }, "Postgres applies max_connections = 50, basalith.conf says 100"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want := poolsettings.Defaults()
			want.PoolSize = 20
			live := want
			c.mut(&live)
			fx := newHealthFix(t)
			fx.d.Config.Settings.Pool = want
			fx.d.PoolLive = func(context.Context) (poolsettings.Values, error) { return live, nil }
			rs := Health(context.Background(), fx.d)
			r := byID(t, rs, "pool")
			assert.Equal(t, hostcheck.Failed, r.Status)
			assert.False(t, r.Blocking)
			assert.Equal(t, c.detail, r.Detail)
			assert.Equal(t, fix, r.Fix)
			assert.False(t, Blocked(rs))
		})
	}
}

func TestHealth_Pool_SeveralGaps(t *testing.T) {
	live := poolsettings.Defaults()
	live.Reserve, live.MaxConnections = 1, 50
	r := byID(t, Health(context.Background(), poolFix(t, live, nil).d), "pool")
	assert.Equal(t, "PgBouncer applies reserve_pool_size = 1, basalith.conf says 5; Postgres applies max_connections = 50, basalith.conf says 100", r.Detail)
}

func TestHealth_Pool_ReadError(t *testing.T) {
	fx := poolFix(t, poolsettings.Values{}, errors.New("connection refused"))
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "pool")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Contains(t, r.Detail, "settings in place not read")
	assert.False(t, Blocked(rs))
}

func TestHealth_Pool_ModuleDisabledChangesNothing(t *testing.T) {
	fx := poolFix(t, poolsettings.Defaults(), nil)
	base := Health(context.Background(), fx.d)
	set := modules.Defaults()
	set[modules.Alerts], set[modules.Backups] = false, false
	fx.d.Config.Modules = set
	rs := Health(context.Background(), fx.d)
	assert.Equal(t, byID(t, base, "pool"), byID(t, rs, "pool"))
	assert.Equal(t, hostcheck.OK, byID(t, rs, "pool").Status)
	assert.False(t, Blocked(rs))
}

// A unit for which systemd gives no ActiveState is reported as unknown.
func TestUnitState_UnknownActiveState(t *testing.T) {
	ok, detail := unitState(unitSpec{timer: true}, map[string]string{})
	assert.False(t, ok)
	assert.Equal(t, "is unknown", detail)
	ok, detail = unitState(unitSpec{}, map[string]string{})
	assert.False(t, ok)
	assert.Equal(t, "is unknown", detail)
}

func TestHealth_BackupNewProjectWaitsForTheNight(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Databases = []string{"fresh"}
	require.NoError(t, backup.MarkCreated(fx.backups, "fresh", time.Now().Add(-2*time.Hour)))
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "backups")
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "fresh: first backup tonight at 3:00", r.Detail)
	assert.False(t, Blocked(rs))

	// Created again after a deletion: the old project's backups do not count.
	fx.backup("fresh", time.Now().Add(-40*time.Hour))
	r = byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.OK, r.Status)
	assert.Equal(t, "fresh: first backup tonight at 3:00", r.Detail)

	// Another database's failure still shows, with the new one named apart.
	fx.d.Databases = []string{"fresh", "old"}
	fx.backup("old", time.Now().Add(-30*time.Hour))
	r = byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, []string{"old"}, r.Failures)
	assert.Equal(t, "old: last backup 30 h ago; fresh: first backup tonight at 3:00", r.Detail)
}

func TestHealth_BackupNewProjectMissedItsNight(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Databases = []string{"fresh"}
	require.NoError(t, backup.MarkCreated(fx.backups, "fresh", time.Now().Add(-30*time.Hour)))
	r := byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "fresh: no backup", r.Detail)

	// A first backup older than the alert threshold still fails, marker or not.
	fx.backup("fresh", time.Now().Add(-29*time.Hour))
	r = byID(t, Health(context.Background(), fx.d), "backups")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "fresh: last backup 29 h ago", r.Detail)
}

// --- ports: the same lists as the Ports page (ports.Build) ---------------------

func TestHealth_OtherPorts_DockerPublished(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ss -ltnpH", out(healthyListeners+`LISTEN 0 4096 0.0.0.0:8080 0.0.0.0:* users:(("docker-proxy",pid=900,fd=4))`+"\n"), nil)
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "ports")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Equal(t, "8080/tcp (docker-proxy): published by Docker, reachable from outside, not filtered by Basalith", r.Detail)
	assert.NotContains(t, r.Detail, "blocked")
	assert.NotContains(t, r.Fix, "firewall open", "opening a Docker port in the firewall changes nothing")
	assert.False(t, Blocked(rs))
}

func TestHealth_OtherPorts_BlockedWithOpenCommand(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ss -ltnpH", out(healthyListeners+`LISTEN 0 511 0.0.0.0:3000 0.0.0.0:* users:(("node",pid=812,fd=6))`+"\n"), nil)
	fx.units.udp = "udp UNCONN 0 0 0.0.0.0:51820 0.0.0.0:*\nudp UNCONN 0 0 0.0.0.0:68 0.0.0.0:* users:((\"dhclient\",pid=5,fd=6))\n"
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "ports")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Equal(t, "3000/tcp (node): blocked by the firewall; 51820/udp: blocked by the firewall", r.Detail)
	assert.Equal(t, "To let them in from outside, run sudo basalith firewall open 3000/tcp and sudo basalith firewall open 51820/udp.", r.Fix)
	assert.NotContains(t, r.Detail, "68/udp", "a DHCP client is not a service")
	assert.False(t, Blocked(rs))

	// A kept port is open: nothing to say.
	fx.d.Config.ExtraPorts = []int{3000}
	fx.d.Config.ExtraUDPPorts = []int{51820}
	r = byID(t, Health(context.Background(), fx.d), "ports")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
}

func TestHealth_OtherPorts_OneBlocked(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ss -ltnpH", out(healthyListeners+"LISTEN 0 511 *:8080 *:*\n"), nil)
	r := byID(t, Health(context.Background(), fx.d), "ports")
	assert.Equal(t, "8080/tcp: blocked by the firewall", r.Detail)
	assert.Equal(t, "To let it in from outside, run sudo basalith firewall open 8080/tcp.", r.Fix)
}

func TestHealth_OtherPorts_ModuleOff(t *testing.T) {
	fx := newHealthFix(t)
	fx.off(modules.Firewall)
	fx.fake.On("ss -ltnpH", out(healthyListeners+`LISTEN 0 511 0.0.0.0:8080 0.0.0.0:* users:(("nginx",pid=812,fd=6))`+"\n"), nil)
	fx.units.udp = "udp UNCONN 0 0 0.0.0.0:51820 0.0.0.0:*\n"
	r := byID(t, Health(context.Background(), fx.d), "ports")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Equal(t, "8080/tcp (nginx): not filtered by Basalith; 51820/udp: not filtered by Basalith", r.Detail)
	assert.Equal(t, "Find the program with sudo ss -ltnup. If you do not need it reachable from the Internet, close its port in your firewall: the Basalith firewall module is off.", r.Fix)
	assert.NotContains(t, r.Detail, "6432", "the pooler is Basalith's")
	assert.NotContains(t, r.Detail, "22/tcp", "SSH is known")

	// The console port is Basalith's only with the console module.
	fx.fake.On("ss -ltnpH", out(healthyListeners+"LISTEN 0 511 0.0.0.0:7400 0.0.0.0:*\n"), nil)
	fx.units.udp = ""
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "ports").Status)
	fx.off(modules.Firewall, modules.Console)
	assert.Equal(t, "7400/tcp: not filtered by Basalith", byID(t, Health(context.Background(), fx.d), "ports").Detail)
}

// --- ssh-rules -------------------------------------------------------------

func TestHealth_SSHRules(t *testing.T) {
	t.Run("an SSH port missing from the rules blocks", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.d.FindSSHPorts = func(context.Context) ([]int, bool, error) { return []int{22, 2222}, true, nil }
		rs := Health(context.Background(), fx.d)
		r := byID(t, rs, "ssh-rules")
		assert.Equal(t, "SSH in the firewall", r.Title)
		assert.Equal(t, hostcheck.Failed, r.Status)
		assert.True(t, r.Blocking)
		assert.Equal(t, "sshd listens on 2222, which the firewall does not let in", r.Detail)
		assert.Equal(t, "Run sudo basalith firewall refresh.", r.Fix)
		assert.True(t, Blocked(rs))
	})
	t.Run("every SSH port in the rules", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("nft -n list table", out(strings.Replace(nftTable, "tcp dport 22 accept", "tcp dport { 22, 2222 } accept", 1)), nil)
		fx.d.FindSSHPorts = func(context.Context) ([]int, bool, error) { return []int{22, 2222}, true, nil }
		r := byID(t, Health(context.Background(), fx.d), "ssh-rules")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	})
	t.Run("only a guess: never a failure", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("nft -n list table", out(strings.Replace(nftTable, "tcp dport 22 accept", "tcp dport 2222 accept", 1)), nil)
		fx.d.FindSSHPorts = func(context.Context) ([]int, bool, error) { return []int{22}, false, nil }
		r := byID(t, Health(context.Background(), fx.d), "ssh-rules")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Contains(t, r.Detail, "not checked")
	})
	t.Run("module off: skipped", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.off(modules.Firewall)
		fx.d.FindSSHPorts = func(context.Context) ([]int, bool, error) { return []int{2222}, true, nil }
		r := byID(t, Health(context.Background(), fx.d), "ssh-rules")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Contains(t, r.Detail, "not checked")
		for _, l := range fx.fake.Lines() {
			assert.NotContains(t, l, "nft")
		}
	})
	t.Run("mode unreadable: not checked", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("ufw status", system.Result{}, exitErr(1, "ERROR: problem running ufw"))
		fx.d.FindSSHPorts = func(context.Context) ([]int, bool, error) { return []int{2222}, true, nil }
		r := byID(t, Health(context.Background(), fx.d), "ssh-rules")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Equal(t, "not checked: the firewall mode could not be read (see Firewall)", r.Detail)
	})
	t.Run("table not loaded: not checked, the firewall check says it", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("nft -n list table", system.Result{}, exitErr(1, "Error: No such file or directory"))
		fx.d.FindSSHPorts = func(context.Context) ([]int, bool, error) { return []int{2222}, true, nil }
		rs := Health(context.Background(), fx.d)
		r := byID(t, rs, "ssh-rules")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Equal(t, "not checked: the inet basalith table is not loaded (see Firewall)", r.Detail)
		assert.Equal(t, hostcheck.Failed, byID(t, rs, "firewall").Status)
	})
	t.Run("UFW active: skipped", func(t *testing.T) {
		fx := newHealthFix(t)
		fx.fake.On("ufw status", out(ufwHead+
			"2222/tcp                   ALLOW IN    Anywhere\n"+
			"80/tcp                     ALLOW IN    Anywhere                   # basalith\n"+
			"6432/tcp                   ALLOW IN    Anywhere                   # basalith\n"), nil)
		fx.d.FindSSHPorts = func(context.Context) ([]int, bool, error) { return []int{2222}, true, nil }
		r := byID(t, Health(context.Background(), fx.d), "ssh-rules")
		assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
		assert.Contains(t, r.Detail, "not checked")
	})
}

// The inventory reuses the lists the "ports" check read: one reading.
func TestHealth_OtherPorts_SharesTheView(t *testing.T) {
	fx := newHealthFix(t)
	fx.fake.On("ss -ltnpH", out(healthyListeners+`LISTEN 0 511 0.0.0.0:3000 0.0.0.0:* users:(("node",pid=812,fd=6))`+"\n"), nil)
	calls := 0
	var got ports.View
	fx.d.OnPorts = func(v ports.View, err error) {
		calls++
		got = v
		assert.NoError(t, err)
	}
	Health(context.Background(), fx.d)
	assert.Equal(t, 1, calls)
	assert.Equal(t, "nftables", got.Mode)
	assert.Contains(t, got.Blocked, ports.Entry{Port: 3000, Proto: "tcp", Program: "node", Command: "sudo basalith firewall open 3000/tcp"})
}
