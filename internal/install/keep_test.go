package install

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

// tableAbsent: the inet basalith table is not loaded (first install, UFW
// turned off since, module enabled again).
func (fx *fixture) tableAbsent() {
	fx.fake.On("nft list table inet basalith", system.Result{}, exitErr(1, "Error: No such file or directory\nlist table inet basalith\n"))
}

func tcpKeep(port int, program string) Keep {
	return Keep{PortProto: firewall.PortProto{Port: port, Proto: "tcp"}, Program: program}
}

func udpKeep(port int, program string) Keep {
	return Keep{PortProto: firewall.PortProto{Port: port, Proto: "udp"}, Program: program}
}

// A running server: nginx on 443 and 80, wireguard in UDP, an app on a
// private address, a container published by Docker, Redis on loopback, the
// DHCP client, sshd and PgBouncer.
const ssRunning = `tcp LISTEN 0 511 0.0.0.0:443 0.0.0.0:* users:(("nginx",pid=1,fd=7))
tcp LISTEN 0 511 [::]:443 [::]:* users:(("nginx",pid=1,fd=8))
tcp LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=1,fd=6))
udp UNCONN 0 0 0.0.0.0:51820 0.0.0.0:* users:(("wireguard",pid=4,fd=3))
tcp LISTEN 0 128 10.0.0.5:5000 0.0.0.0:* users:(("app",pid=5,fd=3))
tcp LISTEN 0 128 172.17.0.1:3000 0.0.0.0:* users:(("api",pid=11,fd=3))
tcp LISTEN 0 4096 0.0.0.0:8080 0.0.0.0:* users:(("docker-proxy",pid=7,fd=4))
tcp LISTEN 0 4096 [::]:8080 [::]:* users:(("docker-proxy",pid=8,fd=4))
tcp LISTEN 0 511 127.0.0.1:6379 0.0.0.0:* users:(("redis-server",pid=9,fd=6))
udp UNCONN 0 0 0.0.0.0:68 0.0.0.0:* users:(("dhclient",pid=10,fd=6))
tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=2,fd=3))
tcp LISTEN 0 128 0.0.0.0:6432 0.0.0.0:* users:(("pgbouncer",pid=3,fd=3))
`

// 3000 listens only on the docker0 address (Review Focus 1): kept.
var runningKeep = []Keep{tcpKeep(443, "nginx"), tcpKeep(3000, "api"), tcpKeep(5000, "app"), udpKeep(51820, "wireguard")}

// First install: every port listening on a non-loopback address is kept,
// TCP and UDP, private address included; SSH, Basalith's ports, the DHCP
// client, loopback and Docker are not candidates. Docker keeps its line.
func TestKeepCandidates_FirstInstall(t *testing.T) {
	fx := newFixture(t)
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	got, err := fx.inst.KeepCandidates(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, runningKeep, got)
	assert.Equal(t, "These ports stay open: 443/tcp (nginx), 3000/tcp (api), 5000/tcp (app), 51820/udp (wireguard)", KeepLine(got))

	reserved, err := fx.inst.Reserved(context.Background(), fx.inputs())
	require.NoError(t, err)
	require.Len(t, reserved, 1)
	assert.Equal(t, "docker-proxy is listening on 8080: port published by a Docker container, which the Basalith firewall does not close: nothing to add.",
		ReservedNotice(reserved[0]))
	for _, l := range fx.fake.Lines() {
		assert.True(t, isReadOnly(l), "command outside reading: %s", l)
	}
}

// The ports of the list, and 80 only with the certificate module.
func TestKeepCandidates_KnownPorts(t *testing.T) {
	fx := newFixture(t)
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	in := fx.inputs()
	in.ExtraPorts = []int{443}
	got, err := fx.inst.KeepCandidates(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, []Keep{tcpKeep(3000, "api"), tcpKeep(5000, "app"), udpKeep(51820, "wireguard")}, got)

	fx.certOff()
	got, err = fx.inst.KeepCandidates(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, []Keep{tcpKeep(80, "nginx"), tcpKeep(443, "nginx"), tcpKeep(3000, "api"), tcpKeep(5000, "app"), udpKeep(51820, "wireguard")}, got)
}

// The table already filters (reinstall, update): nothing is added.
func TestKeepCandidates_TableLoaded(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	got, err := fx.inst.KeepCandidates(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, got)
}

// UFW active: Basalith closes nothing, nothing to keep.
func TestKeepCandidates_UFW(t *testing.T) {
	fx := newFixture(t)
	fx.tableAbsent()
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere")
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	got, err := fx.inst.KeepCandidates(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, got)
	reserved, err := fx.inst.Reserved(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, reserved, "UFW decides: Basalith does not close the Postgres port either")
}

// Pooler port changed in basalith.conf (6432 → 6433): before step 5,
// PgBouncer still listens on 6432; it is not a program to keep open.
func TestKeepCandidates_OldPoolerPortLeftOut(t *testing.T) {
	for _, tc := range iniCases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newFixture(t)
			fx.tableAbsent()
			s := fx.settings()
			s.PoolerPort = 6433
			fx.writeConf(confWith(s, nil))
			fx.poolerIni(tc.ini)
			fx.fake.On("ss -ltnupH", out(ssRunning), nil) // pgbouncer, PID 3, on 6432
			fx.fake.On("ss -ltnpH", out(ssRunning), nil)
			fx.fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", out("3\n"), nil)
			in := fx.inputs()
			in.PoolerPort = 6433
			got, err := fx.inst.KeepCandidates(context.Background(), in)
			require.NoError(t, err)
			assert.Equal(t, runningKeep, got)
		})
	}
}

// A program called "pgbouncer" that is not Basalith's container is kept.
func TestKeepCandidates_ForeignPgbouncerKept(t *testing.T) {
	fx := newFixture(t)
	fx.tableAbsent()
	s := fx.settings()
	s.PoolerPort = 6433
	fx.writeConf(confWith(s, nil))
	fx.poolerIni(6432)
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	fx.fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", out("77\n"), nil)
	in := fx.inputs()
	in.PoolerPort = 6433
	got, err := fx.inst.KeepCandidates(context.Background(), in)
	require.NoError(t, err)
	assert.Contains(t, got, tcpKeep(6432, "pgbouncer"))
}

// Docker silent while PgBouncer runs on the old port: the applied port is
// left out.
func TestKeepCandidates_AppliedPoolerPortLeftOut(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	conf := fx.conf()
	conf["BASALITH_POOLER_PORT"] = "6433"
	fx.writeConf(conf)
	// The table is about to filter for the first time (no saved rules).
	require.NoError(t, fx.inst.Files.Remove(firewall.SpecPath))
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	fx.fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", system.Result{}, exitErr(1, "Cannot connect to the Docker daemon"))
	in := fx.inputs()
	in.PoolerPort = 0
	got, err := fx.inst.KeepCandidates(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, runningKeep, got)
}

// The Postgres and console ports are never kept: reported apart.
func TestKeepCandidates_PostgresAndConsoleReserved(t *testing.T) {
	fx := newFixture(t)
	fx.tableAbsent()
	s := fx.settings()
	s.Modules[modules.Console] = false
	fx.writeConf(confWith(s, nil))
	fx.fake.On("ss -ltnupH", out(`tcp LISTEN 0 511 0.0.0.0:7400 0.0.0.0:* users:(("nginx",pid=1,fd=6))
tcp LISTEN 0 511 [::]:5432 [::]:* users:(("x",pid=2,fd=6))
tcp LISTEN 0 511 127.0.0.1:5433 0.0.0.0:* users:(("y",pid=3,fd=6))
`), nil)
	got, err := fx.inst.KeepCandidates(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, got)
	reserved, err := fx.inst.Reserved(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, []Reserved{
		{Exposed: hostcheck.Exposed{Port: 5432, Program: "x"}, What: hostcheck.WhatPostgres},
		{Exposed: hostcheck.Exposed{Port: 7400, Program: "nginx"}, What: hostcheck.WhatConsole},
	}, reserved)
}

func TestReservedNotice(t *testing.T) {
	assert.Equal(t, "nginx is listening on 7400: this port will be closed (port reserved for the Basalith console).",
		ReservedNotice(Reserved{Exposed: hostcheck.Exposed{Port: 7400, Program: "nginx"}, What: hostcheck.WhatConsole}))
	assert.Equal(t, "a program is listening on 5432: this port will be closed (port reserved for the Basalith Postgres).",
		ReservedNotice(Reserved{Exposed: hostcheck.Exposed{Port: 5432}, What: hostcheck.WhatPostgres}))
}

func TestKeepTexts(t *testing.T) {
	assert.Equal(t, "These ports stay open: 443/tcp (nginx), 51820/udp (wireguard), 3000/tcp",
		KeepLine([]Keep{tcpKeep(443, "nginx"), udpKeep(51820, "wireguard"), tcpKeep(3000, "")}))
	assert.Equal(t, "Type the ports to close (for example 8080/tcp 51820/udp), or press Enter to keep them all:", KeepQuestion)
}

func TestParseClose(t *testing.T) {
	keep := []Keep{tcpKeep(443, "nginx"), tcpKeep(5000, "app"), udpKeep(51820, "wireguard")}
	got, err := ParseClose("", keep)
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = ParseClose(" 51820/udp \n", keep)
	require.NoError(t, err)
	assert.Equal(t, []firewall.PortProto{{Port: 51820, Proto: "udp"}}, got)
	got, err = ParseClose("5000, 443/TCP 5000", keep)
	require.NoError(t, err)
	assert.Equal(t, []firewall.PortProto{{Port: 5000, Proto: "tcp"}, {Port: 443, Proto: "tcp"}}, got)
	_, err = ParseClose("51820", keep)
	require.Error(t, err, "51820/tcp is not in the list")
	assert.Equal(t, "51820/tcp is not in the list", err.Error())
	_, err = ParseClose("http", keep)
	require.Error(t, err)
}

// Run keeps every candidate open, except the ports the user chose to
// close: they are written to the list with their protocol.
func TestRun_KeepsEveryOpenPort(t *testing.T) {
	for name, c := range map[string]struct {
		close []firewall.PortProto
		want  string
	}{
		"all kept (Enter, --yes)": {nil, "443,3000,5000,51820/udp"},
		"51820/udp closed":        {[]firewall.PortProto{{Port: 51820, Proto: "udp"}}, "443,3000,5000"},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			fx.tableAbsent()
			fx.fake.On("ss -ltnupH", out(ssRunning), nil)
			in := fx.inputs()
			in.ClosePorts = c.close
			_, err := fx.inst.Run(context.Background(), in)
			require.NoError(t, err)
			assert.Equal(t, c.want, fx.conf()["BASALITH_FIREWALL_EXTRA_PORTS"])
			nft := fx.read(firewall.NftPath)
			assert.Contains(t, nft, "5000")
			assert.Equal(t, c.close == nil, strings.Contains(nft, "51820"))
		})
	}
}

// The table already filters: a reinstall adds nothing.
func TestRun_TableLoadedAddsNothing(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, fx.conf()["BASALITH_FIREWALL_EXTRA_PORTS"])
}

// install --yes with UFW active: nothing is added, no rule on Redis.
func TestRun_UFWAddsNoRuleForListeningPort(t *testing.T) {
	fx := newFixture(t)
	fx.tableAbsent()
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere")
	fx.fake.On("ss -ltnupH", out("tcp LISTEN 0 511 0.0.0.0:6379 0.0.0.0:* users:((\"redis-server\",pid=9,fd=6))\n"), nil)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	for _, l := range fx.fake.Lines() {
		assert.False(t, strings.HasPrefix(l, "ufw allow 6379"), l)
		assert.False(t, strings.HasPrefix(l, "ufw allow from ::/0 to any port 6379"), l)
	}
	assert.NotContains(t, fx.conf()["BASALITH_FIREWALL_EXTRA_PORTS"], "6379")
}

// Review Focus 3: module enable firewall on a running server (table not
// loaded): the same candidates, the same keep-all default.
func TestModuleEnableFirewall_KeepsEveryOpenPort(t *testing.T) {
	for name, c := range map[string]struct {
		close []firewall.PortProto
		want  string
	}{
		"all kept":  {nil, "443,3000,5000,51820/udp"},
		"5000 shut": {[]firewall.PortProto{{Port: 5000, Proto: "tcp"}}, "443,3000,51820/udp"},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			fx.installed(modules.Firewall)
			fx.tableAbsent()
			fx.fake.On("ss -ltnupH", out(ssRunning), nil)
			p, err := fx.inst.PlanModule(context.Background(), modules.Firewall, true, ModuleOptions{})
			require.NoError(t, err)
			assert.Equal(t, runningKeep, p.Keep)
			require.Len(t, p.Reserved, 1)
			assert.Equal(t, WhatDockerPublished, p.Reserved[0].What)
			p.ClosePorts = c.close
			_, err = fx.inst.ApplyModule(context.Background(), p)
			require.NoError(t, err)
			conf := fx.conf()
			assert.Equal(t, c.want, conf["BASALITH_FIREWALL_EXTRA_PORTS"])
			assert.Equal(t, "on", conf["BASALITH_MODULE_FIREWALL"])
			assert.Contains(t, fx.read(firewall.NftPath), "51820")
		})
	}
}

// The table already filters when the module is enabled (it was loaded by
// hand, or left by an earlier version): nothing to keep.
func TestPlanModule_EnableFirewall_TableLoaded(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Firewall)
	fx.fake.On("nft list table inet basalith", out("table inet basalith {\n}\n"), nil)
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	p, err := fx.inst.PlanModule(context.Background(), modules.Firewall, true, ModuleOptions{})
	require.NoError(t, err)
	assert.Empty(t, p.Keep)
}

// No SSH port is removed automatically: the saved spec's ports stay next
// to those found now.
func TestStepFirewall_MergesSavedSSHPorts(t *testing.T) {
	fx := newFixture(t)
	saved, err := json.Marshal(firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432})
	require.NoError(t, err)
	require.NoError(t, fx.inst.Files.MkdirAll("/etc/basalith", 0o755, "", ""))
	require.NoError(t, fx.inst.Files.Write(firewall.SpecPath, saved, 0o644, "", ""))
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	var got firewall.Spec
	require.NoError(t, json.Unmarshal([]byte(fx.read(firewall.SpecPath)), &got))
	assert.Equal(t, []int{22, 2222}, got.SSHPorts)
}

// The table merely disappeared (systemctl restart nftables, failed load at
// boot) while Basalith was filtering in nftables mode (firewall.json is
// there): an update reloads the saved lists and adds nothing.
func TestReconcile_FlushedTableAddsNothing(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	before := fx.conf()["BASALITH_FIREWALL_EXTRA_PORTS"]
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	got, err := fx.inst.KeepCandidates(context.Background(), Inputs{})
	require.NoError(t, err)
	assert.Empty(t, got, "nothing offered either")
	_, err = fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, before, fx.conf()["BASALITH_FIREWALL_EXTRA_PORTS"])
	assert.NotContains(t, fx.read(firewall.NftPath), "51820")
}

// UFW was active at install (no firewall.json) and has been turned off
// since: the table is about to filter for the first time, every port is kept.
func TestReconcile_UFWTurnedOffKeepsAll(t *testing.T) {
	fx := newFixture(t)
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere")
	fx.installed()
	fx.fake.On("ufw status", out("Status: inactive\n"), nil)
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "443,3000,5000,51820/udp", fx.conf()["BASALITH_FIREWALL_EXTRA_PORTS"])
}

// The firewall module switched from off to on in basalith.conf, applied by
// an update: every port is kept.
func TestReconcile_ModuleOffToOnKeepsAll(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Firewall)
	conf := fx.conf()
	conf["BASALITH_MODULE_FIREWALL"] = "on"
	fx.writeConf(conf)
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(ssRunning), nil)
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "443,3000,5000,51820/udp", fx.conf()["BASALITH_FIREWALL_EXTRA_PORTS"])
}

// ss failing: the run stops before writing anything.
func TestRun_KeepScanFailureStops(t *testing.T) {
	fx := newFixture(t)
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", system.Result{}, exitErr(1, "Cannot open netlink socket"))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "Cannot list the ports to keep open")
	_, statErr := os.Stat(filepath.Join(fx.root, config.DefaultFile))
	assert.True(t, os.IsNotExist(statErr), "basalith.conf not written")
}

// A saved SSH port that is now the Postgres or console port is dropped; an
// unreadable firewall.json is logged.
func TestStepFirewall_SavedSSHPortsChecked(t *testing.T) {
	fx := newFixture(t)
	saved, err := json.Marshal(firewall.Spec{SSHPorts: []int{22, 5432, 7400}, PoolerPort: 6432})
	require.NoError(t, err)
	require.NoError(t, fx.inst.Files.MkdirAll("/etc/basalith", 0o755, "", ""))
	require.NoError(t, fx.inst.Files.Write(firewall.SpecPath, saved, 0o644, "", ""))
	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	var got firewall.Spec
	require.NoError(t, json.Unmarshal([]byte(fx.read(firewall.SpecPath)), &got))
	assert.Equal(t, []int{22}, got.SSHPorts)

	fx = newFixture(t)
	require.NoError(t, fx.inst.Files.MkdirAll("/etc/basalith", 0o755, "", ""))
	require.NoError(t, fx.inst.Files.Write(firewall.SpecPath, []byte("{not json"), 0o644, "", ""))
	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Contains(t, fx.log.String(), "firewall.json is unreadable")
}

// mDNS (5353/udp) and LLMNR (5355) are host discovery, not services: never
// kept open. Tailscale's UDP port is Basalith's when Tailscale runs (the
// rules open it); without Tailscale, a 41641/udp listener is kept like any.
func TestKeepCandidates_DiscoveryAndTailscaleLeftOut(t *testing.T) {
	ss := `udp UNCONN 0 0 0.0.0.0:5353 0.0.0.0:* users:(("avahi-daemon",pid=1,fd=12))
tcp LISTEN 0 4096 0.0.0.0:5355 0.0.0.0:* users:(("systemd-resolve",pid=2,fd=13))
udp UNCONN 0 0 0.0.0.0:5355 0.0.0.0:* users:(("systemd-resolve",pid=2,fd=12))
udp UNCONN 0 0 0.0.0.0:41641 0.0.0.0:* users:(("tailscaled",pid=3,fd=10))
tcp LISTEN 0 511 0.0.0.0:443 0.0.0.0:* users:(("nginx",pid=4,fd=7))
tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=5,fd=3))
`
	fx := newFixture(t)
	fx.tableAbsent()
	fx.withTailscale()
	fx.fake.On("ss -ltnupH", out(ss), nil)
	got, err := fx.inst.KeepCandidates(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, []Keep{tcpKeep(443, "nginx")}, got)

	fx = newFixture(t)
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(ss), nil)
	got, err = fx.inst.KeepCandidates(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, []Keep{tcpKeep(443, "nginx"), udpKeep(41641, "tailscaled")}, got)
}

// The table already filters (or was flushed, firewall.json there): nothing
// is kept, so the listening sockets are not read, and a failing ss never
// fails an update.
func TestKeepOpen_FilteringSkipsListeners(t *testing.T) {
	for _, c := range []string{"filtering", "saved"} {
		fx := newFixture(t)
		if c == "filtering" {
			fx.fake.On("nft list table inet basalith", system.Result{}, nil)
		} else {
			fx.tableAbsent()
			require.NoError(t, fx.inst.Files.MkdirAll("/etc/basalith", 0o755, "", ""))
			require.NoError(t, fx.inst.Files.Write(firewall.SpecPath, []byte(`{"ssh_ports":[22],"pooler_port":6432}`), 0o644, "", ""))
		}
		fx.fake.On("ss -ltnupH", system.Result{}, exitErr(1, "Cannot open netlink socket"))
		s := config.DefaultSettings()
		kept, err := fx.inst.keepOpen(context.Background(), &s, nil)
		require.NoError(t, err, c)
		assert.Empty(t, kept, c)
		for _, l := range fx.fake.Lines() {
			assert.False(t, strings.HasPrefix(l, "ss "), "%s: %s", c, l)
		}
	}
}
