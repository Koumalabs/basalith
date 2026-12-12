package ports_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

func tcp(port int, prog string) hostcheck.Listener {
	return hostcheck.Listener{Port: port, Proto: "tcp", Addr: "0.0.0.0", Program: prog}
}

func udp(port int, prog string) hostcheck.Listener {
	return hostcheck.Listener{Port: port, Proto: "udp", Addr: "0.0.0.0", Program: prog}
}

func local(l hostcheck.Listener) hostcheck.Listener {
	l.Addr, l.Loopback = "127.0.0.1", true
	return l
}

func pp(port int, proto string) firewall.PortProto {
	return firewall.PortProto{Port: port, Proto: proto}
}

const (
	openCmd  = "sudo basalith firewall open "
	closeCmd = "sudo basalith firewall close "
)

var spec = firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, CachePort: 6380}

func TestBuild_NftablesOpen(t *testing.T) {
	s := spec
	s.ExtraPorts = []int{443, 6432}
	s.ExtraUDPPorts = []int{51820}
	ls := []hostcheck.Listener{tcp(22, "sshd"), tcp(443, "caddy"), tcp(6432, "pgbouncer")}
	v := ports.Build(ls, s, "nftables", []int{22}, ports.UFWState{})
	assert.Equal(t, "nftables", v.Mode)
	assert.Equal(t, []ports.Entry{
		{Port: 22, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH},
		{Port: 80, Proto: "tcp", Origin: ports.OriginBasalith},
		{Port: 443, Proto: "tcp", Program: "caddy", Origin: ports.OriginKept, Command: closeCmd + "443/tcp"},
		{Port: 6380, Proto: "tcp", Origin: ports.OriginBasalith},
		{Port: 6432, Proto: "tcp", Program: "pgbouncer", Origin: ports.OriginBasalith},
		{Port: 51820, Proto: "udp", Origin: ports.OriginKept, Command: closeCmd + "51820/udp"},
	}, v.Open)
	assert.Empty(t, v.Blocked)
	assert.Empty(t, v.Docker)
	assert.Empty(t, v.Note)
}

func TestBuild_CloseHTTP(t *testing.T) {
	s := spec
	s.CloseHTTP = true
	v := ports.Build(nil, s, "nftables", []int{22}, ports.UFWState{})
	for _, e := range v.Open {
		assert.NotEqual(t, 80, e.Port)
	}
}

// Review Focus 2: sshd moved from 22 to 2222.
func TestBuild_SSHNoLongerUsed(t *testing.T) {
	s := spec
	s.SSHPorts = []int{22, 2222}
	v := ports.Build([]hostcheck.Listener{tcp(2222, "sshd")}, s, "nftables", []int{2222}, ports.UFWState{})
	assert.Contains(t, v.Open, ports.Entry{Port: 22, Proto: "tcp", Origin: ports.OriginSSHOld, Command: closeCmd + "22/tcp"})
	assert.Contains(t, v.Open, ports.Entry{Port: 2222, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH})
}

// sshd moved to 2222, refresh not run yet: the rules still open only 22, so
// 2222 is blocked, with the refresh command (never "open").
func TestBuild_SSHNotInRulesYet(t *testing.T) {
	ls := []hostcheck.Listener{tcp(2222, "sshd")}
	v := ports.Build(ls, spec, "nftables", []int{2222}, ports.UFWState{})
	assert.Contains(t, v.Open, ports.Entry{Port: 22, Proto: "tcp", Origin: ports.OriginSSHOld, Command: closeCmd + "22/tcp"})
	assert.Equal(t, []ports.Entry{{Port: 2222, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH, Command: ports.RefreshCommand}}, v.Blocked)
	for _, e := range v.Open {
		assert.NotEqual(t, 2222, e.Port)
	}
	// Not listening yet (sshd not restarted): still listed, program sshd.
	v = ports.Build(nil, spec, "nftables", []int{2222}, ports.UFWState{})
	assert.Equal(t, []ports.Entry{{Port: 2222, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH, Command: ports.RefreshCommand}}, v.Blocked)
}

// UFW, default deny, no rule allows sshd's port: blocked, with the ufw
// command the user runs (Basalith never writes a user UFW rule).
func TestBuild_UFWSSHNotAllowed(t *testing.T) {
	s := spec
	s.SSHPorts = []int{2222}
	u := ports.UFWState{DefaultIncoming: "deny", Allowed: []firewall.PortProto{pp(22, "tcp")}}
	v := ports.Build([]hostcheck.Listener{tcp(2222, "sshd")}, s, "ufw", []int{2222}, u)
	assert.Equal(t, []ports.Entry{{Port: 2222, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH, Command: "sudo ufw allow 2222/tcp"}}, v.Blocked)
}

func TestBuild_Docker(t *testing.T) {
	ls := []hostcheck.Listener{tcp(8080, "docker-proxy"), local(tcp(9000, "docker-proxy"))}
	v := ports.Build(ls, spec, "nftables", []int{22}, ports.UFWState{})
	assert.Equal(t, []ports.Entry{{Port: 8080, Proto: "tcp", Program: "docker-proxy", Origin: ports.OriginDocker}}, v.Docker)
	assert.Empty(t, v.Blocked)
}

func TestBuild_Blocked(t *testing.T) {
	ls := []hostcheck.Listener{
		tcp(3000, "node"),
		{Port: 3000, Proto: "tcp", Addr: "::", Program: "node"}, // same port in IPv6: one entry
		local(tcp(5000, "flask")),
		udp(51820, ""),
		tcp(22, "sshd"),
		tcp(6432, "pgbouncer"),
	}
	v := ports.Build(ls, spec, "nftables", []int{22}, ports.UFWState{})
	assert.Equal(t, []ports.Entry{
		{Port: 3000, Proto: "tcp", Program: "node", Command: openCmd + "3000/tcp"},
		{Port: 51820, Proto: "udp", Command: openCmd + "51820/udp"},
	}, v.Blocked)
}

func TestBuild_PostgresAndConsoleNeverOffered(t *testing.T) {
	s := spec
	s.ConsolePort = 7500
	ls := []hostcheck.Listener{tcp(5432, "postgres"), tcp(7500, "basalith"), local(tcp(7400, "x"))}
	v := ports.Build(ls, s, "nftables", []int{22}, ports.UFWState{})
	assert.Equal(t, []ports.Entry{
		{Port: 5432, Proto: "tcp", Program: "postgres"},
		{Port: 7500, Proto: "tcp", Program: "basalith"},
	}, v.Blocked)
}

// Review Focus 5, default deny: a port covered by a user allow rule is "your UFW rule".
func TestBuild_UFWDeny(t *testing.T) {
	s := spec
	s.ExtraPorts = []int{443}
	u := ports.UFWState{
		DefaultIncoming: "deny",
		Allowed:         []firewall.PortProto{pp(22, "tcp"), pp(80, "tcp"), pp(443, "tcp"), pp(6380, "tcp"), pp(6432, "tcp"), pp(3000, "tcp")},
		Basalith:        []firewall.PortProto{pp(80, "tcp"), pp(443, "tcp"), pp(6380, "tcp"), pp(6432, "tcp")},
	}
	ls := []hostcheck.Listener{tcp(22, "sshd"), tcp(3000, "node"), tcp(4000, "api")}
	v := ports.Build(ls, s, "ufw", []int{22}, u)
	assert.Equal(t, "ufw", v.Mode)
	assert.Equal(t, []ports.Entry{
		{Port: 22, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH},
		{Port: 80, Proto: "tcp", Origin: ports.OriginBasalith},
		{Port: 443, Proto: "tcp", Origin: ports.OriginKept, Command: closeCmd + "443/tcp"},
		{Port: 3000, Proto: "tcp", Program: "node", Origin: ports.OriginUFWUser},
		{Port: 6380, Proto: "tcp", Origin: ports.OriginBasalith},
		{Port: 6432, Proto: "tcp", Origin: ports.OriginBasalith},
	}, v.Open)
	assert.Equal(t, []ports.Entry{{Port: 4000, Proto: "tcp", Program: "api", Command: openCmd + "4000/tcp"}}, v.Blocked)
	assert.Empty(t, v.Note)
}

// A Basalith port that a user rule covers instead (Basalith added none) is the user's.
func TestBuild_UFWPortCoveredByUser(t *testing.T) {
	u := ports.UFWState{
		DefaultIncoming: "reject",
		Allowed:         []firewall.PortProto{pp(22, "tcp"), pp(6432, "tcp")},
	}
	v := ports.Build(nil, spec, "ufw", []int{22}, u)
	assert.Equal(t, []ports.Entry{
		{Port: 22, Proto: "tcp", Origin: ports.OriginSSH},
		{Port: 6432, Proto: "tcp", Origin: ports.OriginUFWUser},
	}, v.Open)
}

// Review Focus 5, default allow: nothing is blocked, and the view says why.
func TestBuild_UFWAllow(t *testing.T) {
	u := ports.UFWState{DefaultIncoming: "allow", Allowed: []firewall.PortProto{pp(22, "tcp")}}
	v := ports.Build([]hostcheck.Listener{tcp(4000, "api")}, spec, "ufw", []int{22}, u)
	assert.Empty(t, v.Blocked)
	assert.Equal(t, "UFW lets every port in by default: nothing is blocked.", v.Note)
}

func TestBuild_Off(t *testing.T) {
	ls := []hostcheck.Listener{tcp(22, "sshd"), udp(51820, ""), local(tcp(5432, "postgres")), tcp(8080, "docker-proxy")}
	v := ports.Build(ls, firewall.Spec{}, "off", []int{22}, ports.UFWState{})
	assert.Equal(t, "off", v.Mode)
	assert.Equal(t, []ports.Entry{
		{Port: 22, Proto: "tcp", Program: "sshd"},
		{Port: 51820, Proto: "udp"},
	}, v.Open)
	assert.Equal(t, []ports.Entry{{Port: 8080, Proto: "tcp", Program: "docker-proxy", Origin: ports.OriginDocker}}, v.Docker)
	assert.Empty(t, v.Blocked)
	assert.Equal(t, "The firewall is managed outside Basalith: these ports are not filtered by Basalith. To let Basalith manage it:", v.Note)
	assert.Equal(t, "sudo basalith module enable firewall", v.NoteCommand)
}

const ssOut = `tcp LISTEN 0 4096 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=2,fd=3))
tcp LISTEN 0 4096 0.0.0.0:3000 0.0.0.0:* users:(("node",pid=9,fd=3))
udp UNCONN 0 0 0.0.0.0:51820 0.0.0.0:*
`

func TestCollect_Nftables(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, f.MkdirAll("/etc/basalith", 0o755, "", ""))
	// The saved spec is stale: only its SSH ports count, the rest comes
	// from basalith.conf.
	b, _ := json.Marshal(firewall.Spec{SSHPorts: []int{22, 2222}, PoolerPort: 6432, ExtraPorts: []int{9999}})
	require.NoError(t, f.Write(firewall.SpecPath, b, 0o644, "", ""))
	set := config.DefaultSettings()
	set.ExtraUDPPorts = []int{51820}
	r := systemtest.New(t).
		On("ss -ltnupH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("ss -ltnpH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("systemctl", system.Result{}, fmt.Errorf("no")).
		On("sshd -T", system.Result{Stdout: []byte("port 22\n")}, nil).
		On("tailscale status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
		On("ufw status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
		On("nft list table inet basalith", system.Result{}, nil)
	v, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, set)
	require.NoError(t, err)
	assert.Equal(t, "nftables", v.Mode)
	assert.Contains(t, v.Open, ports.Entry{Port: 51820, Proto: "udp", Origin: ports.OriginKept, Command: closeCmd + "51820/udp"})
	assert.Contains(t, v.Open, ports.Entry{Port: 2222, Proto: "tcp", Origin: ports.OriginSSHOld, Command: closeCmd + "2222/tcp"})
	for _, e := range v.Open {
		assert.NotEqual(t, 9999, e.Port, "extra ports come from basalith.conf, not firewall.json")
	}
	assert.Equal(t, []ports.Entry{{Port: 3000, Proto: "tcp", Program: "node", Command: openCmd + "3000/tcp"}}, v.Blocked)
}

// sshd -T gives 2222, firewall.json still [22], no refresh yet: 2222 is
// blocked with the refresh command.
func TestCollect_SSHMovedBeforeRefresh(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, f.MkdirAll("/etc/basalith", 0o755, "", ""))
	b, _ := json.Marshal(firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432})
	require.NoError(t, f.Write(firewall.SpecPath, b, 0o644, "", ""))
	r := systemtest.New(t).
		On("ss -ltnupH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("ss -ltnpH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("systemctl", system.Result{}, fmt.Errorf("no")).
		On("sshd -T", system.Result{Stdout: []byte("port 2222\n")}, nil).
		On("tailscale status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
		On("ufw status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
		On("nft list table inet basalith", system.Result{}, nil)
	v, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, config.DefaultSettings())
	require.NoError(t, err)
	assert.Contains(t, v.Blocked, ports.Entry{Port: 2222, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH, Command: ports.RefreshCommand})
	for _, e := range v.Open {
		assert.NotEqual(t, 2222, e.Port)
	}
}

func TestCollect_UFW(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	set := config.DefaultSettings()
	set.ExtraPorts = []int{443}
	set.ExtraUDPPorts = []int{51820}
	set.PostgresPort = 15432
	r := systemtest.New(t).
		On("ss -ltnupH", system.Result{Stdout: []byte(ssOut + "tcp LISTEN 0 4096 0.0.0.0:15432 0.0.0.0:* users:((\"postgres\",pid=11,fd=3))\n")}, nil).
		On("ss -ltnpH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("systemctl", system.Result{}, fmt.Errorf("no")).
		On("sshd -T", system.Result{Stdout: []byte("port 22\n")}, nil).
		On("ufw status", system.Result{Stdout: []byte("Status: active\n")}, nil).
		On("ufw status verbose", system.Result{Stdout: []byte("Status: active\nDefault: deny (incoming), allow (outgoing), deny (routed)\n")}, nil).
		On("ufw status numbered", system.Result{Stdout: []byte(`Status: active

     To                         Action      From
     --                         ------      ----
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 6432/tcp                   ALLOW IN    Anywhere                   # basalith
[ 3] 3000                       ALLOW IN    203.0.113.4
[ 4] 443/tcp                    ALLOW IN    Anywhere                   # basalith
[ 5] 51820/udp                  ALLOW IN    Anywhere                   # basalith
[ 6] 80/tcp                     ALLOW IN    Anywhere                   # basalith
[ 7] 22/tcp (v6)                ALLOW IN    Anywhere (v6)
`)}, nil)
	v, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, set)
	require.NoError(t, err)
	assert.Equal(t, "ufw", v.Mode)
	assert.Equal(t, []ports.Entry{
		{Port: 22, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH},
		{Port: 80, Proto: "tcp", Origin: ports.OriginBasalith},
		{Port: 443, Proto: "tcp", Origin: ports.OriginKept, Command: closeCmd + "443/tcp"},
		{Port: 3000, Proto: "tcp", Program: "node", Origin: ports.OriginUFWUser},
		{Port: 3000, Proto: "udp", Origin: ports.OriginUFWUser},
		{Port: 6432, Proto: "tcp", Origin: ports.OriginBasalith},
		{Port: 51820, Proto: "udp", Origin: ports.OriginKept, Command: closeCmd + "51820/udp"},
	}, v.Open)
	// A custom Postgres port listening publicly is never offered.
	assert.Equal(t, []ports.Entry{{Port: 15432, Proto: "tcp", Program: "postgres"}}, v.Blocked)
}

func TestCollect_UFWDefaultUnreadable(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	r := systemtest.New(t).
		On("ss -ltnupH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("ss -ltnpH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("systemctl", system.Result{}, fmt.Errorf("no")).
		On("sshd -T", system.Result{Stdout: []byte("port 22\n")}, nil).
		On("ufw status", system.Result{Stdout: []byte("Status: active\n")}, nil).
		On("ufw status verbose", system.Result{}, fmt.Errorf("ufw failed"))
	_, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, config.DefaultSettings())
	require.Error(t, err)
}

func TestBuild_UFWDefaultUnknown(t *testing.T) {
	u := ports.UFWState{Allowed: []firewall.PortProto{pp(22, "tcp")}}
	v := ports.Build([]hostcheck.Listener{tcp(4000, "api")}, spec, "ufw", []int{22}, u)
	assert.Empty(t, v.Blocked)
	assert.Equal(t, "Could not read UFW's default policy.", v.Note)
}

// DHCP client sockets are not services: they are in no list.
func TestBuild_DHCPClientLeftOut(t *testing.T) {
	ls := []hostcheck.Listener{udp(68, "dhclient"), udp(546, "systemd-networkd"), udp(5353, "avahi-daemon")}
	for _, mode := range []string{"nftables", "off"} {
		v := ports.Build(ls, spec, mode, []int{22}, ports.UFWState{})
		all := append(append(append([]ports.Entry{}, v.Open...), v.Docker...), v.Blocked...)
		for _, e := range all {
			assert.NotContains(t, []int{68, 546}, e.Port, mode)
		}
		assert.Contains(t, all, ports.Entry{Port: 5353, Proto: "udp", Program: "avahi-daemon", Command: map[string]string{"nftables": openCmd + "5353/udp", "off": ""}[mode]}, mode)
	}
}

// A port published by Docker is never in Open, even when a rule opens it.
func TestBuild_DockerNeverOpen(t *testing.T) {
	s := spec
	s.ExtraPorts = []int{8080}
	v := ports.Build([]hostcheck.Listener{tcp(8080, "docker-proxy")}, s, "nftables", []int{22}, ports.UFWState{})
	for _, e := range v.Open {
		assert.NotEqual(t, 8080, e.Port)
	}
	assert.Equal(t, []ports.Entry{{Port: 8080, Proto: "tcp", Program: "docker-proxy", Origin: ports.OriginDocker}}, v.Docker)
}

// SSH ports only guessed (sshd -T fails, ss finds no sshd): the guess 22 is
// never listed as a blocked SSH port, and the saved SSH ports are not shown
// as "no longer used" (nothing says sshd moved).
func TestCollect_SSHGuessed(t *testing.T) {
	guessed := func(t *testing.T, r *systemtest.Fake) *systemtest.Fake {
		return r.On("ss -ltnupH", system.Result{Stdout: []byte("tcp LISTEN 0 4096 0.0.0.0:3000 0.0.0.0:* users:((\"node\",pid=9,fd=3))\n")}, nil).
			On("ss -ltnpH", system.Result{}, nil).
			On("systemctl", system.Result{}, fmt.Errorf("no")).
			On("sshd -T", system.Result{}, fmt.Errorf("no sshd")).
			On("tailscale status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound))
	}
	t.Run("nftables", func(t *testing.T) {
		f := system.Files{Root: t.TempDir()}
		require.NoError(t, f.MkdirAll("/etc/basalith", 0o755, "", ""))
		b, _ := json.Marshal(firewall.Spec{SSHPorts: []int{2222}, PoolerPort: 6432})
		require.NoError(t, f.Write(firewall.SpecPath, b, 0o644, "", ""))
		r := guessed(t, systemtest.New(t)).On("ufw status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
			On("nft list table inet basalith", system.Result{}, nil)
		v, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, config.DefaultSettings())
		require.NoError(t, err)
		assert.Contains(t, v.Open, ports.Entry{Port: 2222, Proto: "tcp", Origin: ports.OriginSSH})
		for _, e := range v.Blocked {
			assert.NotEqual(t, 22, e.Port)
		}
	})
	t.Run("ufw", func(t *testing.T) {
		f := system.Files{Root: t.TempDir()}
		r := guessed(t, systemtest.New(t)).
			On("ufw status", system.Result{Stdout: []byte("Status: active\n")}, nil).
			On("ufw status verbose", system.Result{Stdout: []byte("Status: active\nDefault: deny (incoming), allow (outgoing), deny (routed)\n")}, nil).
			On("ufw status numbered", system.Result{Stdout: []byte("Status: active\n")}, nil)
		v, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, config.DefaultSettings())
		require.NoError(t, err)
		for _, e := range v.Blocked {
			assert.NotEqual(t, 22, e.Port)
		}
	})
}

func TestCollect_Off(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	r := systemtest.New(t).On("ss -ltnupH", system.Result{Stdout: []byte(ssOut)}, nil)
	set := config.DefaultSettings()
	set.Modules[modules.Firewall] = false
	v, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, set)
	require.NoError(t, err)
	assert.Equal(t, "off", v.Mode)
	assert.Len(t, v.Open, 3)
}

// With Tailscale running, the rules open its UDP port (firewall.TailscalePort):
// it is Basalith's, never "blocked". Without it, the port is not Basalith's.
func TestBuild_TailscalePort(t *testing.T) {
	ls := []hostcheck.Listener{tcp(22, "sshd"), udp(41641, "tailscaled")}
	s := spec
	s.Tailscale = true
	v := ports.Build(ls, s, "nftables", []int{22}, ports.UFWState{})
	assert.Contains(t, v.Open, ports.Entry{Port: 41641, Proto: "udp", Program: "tailscaled", Origin: ports.OriginBasalith})
	assert.Empty(t, v.Blocked)

	v = ports.Build(ls, spec, "nftables", []int{22}, ports.UFWState{})
	for _, e := range v.Open {
		assert.NotEqual(t, 41641, e.Port)
	}
	assert.Equal(t, []ports.Entry{{Port: 41641, Proto: "udp", Program: "tailscaled", Command: openCmd + "41641/udp"}}, v.Blocked)
}

// Collect knows Tailscale the way the install does: it is running, not the
// console setting.
func TestCollect_Tailscale(t *testing.T) {
	ss := ssOut + "udp UNCONN 0 0 0.0.0.0:41641 0.0.0.0:* users:((\"tailscaled\",pid=7,fd=3))\n"
	collect := func(ts system.Result, tsErr error, setting bool) ports.View {
		f := system.Files{Root: t.TempDir()}
		r := systemtest.New(t).
			On("ss -ltnupH", system.Result{Stdout: []byte(ss)}, nil).
			On("ss -ltnpH", system.Result{Stdout: []byte(ssOut)}, nil).
			On("systemctl", system.Result{}, fmt.Errorf("no")).
			On("sshd -T", system.Result{Stdout: []byte("port 22\n")}, nil).
			On("tailscale status", ts, tsErr).
			On("ufw status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
			On("nft list table inet basalith", system.Result{}, nil)
		set := config.DefaultSettings()
		set.Tailscale = setting
		v, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, set)
		require.NoError(t, err)
		return v
	}
	running := system.Result{Stdout: []byte(`{"BackendState":"Running","Self":{"DNSName":"vps.ts.net.","TailscaleIPs":["100.64.0.10"]}}`)}
	v := collect(running, nil, false)
	assert.Contains(t, v.Open, ports.Entry{Port: 41641, Proto: "udp", Program: "tailscaled", Origin: ports.OriginBasalith})
	for _, e := range v.Blocked {
		assert.NotEqual(t, 41641, e.Port)
	}

	v = collect(system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound), true)
	for _, e := range v.Open {
		assert.NotEqual(t, 41641, e.Port, "the console setting is not Tailscale running")
	}
}

// nftables mode, but Basalith's table is not loaded (flushed by a restart of
// nftables, a failed boot): nothing is filtered. The page says so and lists
// every port that listens as open, like with the module off, never as
// blocked.
func TestCollect_NftablesTableNotLoaded(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, f.MkdirAll("/etc/basalith", 0o755, "", ""))
	b, _ := json.Marshal(firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432})
	require.NoError(t, f.Write(firewall.SpecPath, b, 0o644, "", ""))
	r := systemtest.New(t).
		On("ss -ltnupH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("ss -ltnpH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("systemctl", system.Result{}, fmt.Errorf("no")).
		On("sshd -T", system.Result{Stdout: []byte("port 22\n")}, nil).
		On("tailscale status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
		On("ufw status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
		On("nft list table inet basalith", system.Result{}, &system.ExitError{Code: 1, Stderr: "Error: No such file or directory"})
	v, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, config.DefaultSettings())
	require.NoError(t, err)
	assert.Equal(t, "nftables", v.Mode)
	assert.Equal(t, "Basalith's firewall table is not loaded: nothing is filtered right now. To load it:", v.Note)
	assert.Equal(t, "sudo systemctl restart basalith-firewall.service", v.NoteCommand)
	assert.Empty(t, v.Blocked)
	assert.Equal(t, []ports.Entry{
		{Port: 22, Proto: "tcp", Program: "sshd"},
		{Port: 3000, Proto: "tcp", Program: "node"},
		{Port: 51820, Proto: "udp"},
	}, v.Open)
}

// The table cannot be read: an error, not a guess.
func TestCollect_NftablesTableUnreadable(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	r := systemtest.New(t).
		On("ss -ltnupH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("ss -ltnpH", system.Result{Stdout: []byte(ssOut)}, nil).
		On("systemctl", system.Result{}, fmt.Errorf("no")).
		On("sshd -T", system.Result{Stdout: []byte("port 22\n")}, nil).
		On("tailscale status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
		On("ufw status", system.Result{}, fmt.Errorf("x: %w", exec.ErrNotFound)).
		On("nft list table inet basalith", system.Result{}, &system.ExitError{Code: 1, Stderr: "Error: Operation not permitted"})
	_, err := ports.Collect(context.Background(), hostcheck.Host{Runner: r, Files: f}, r, f, config.DefaultSettings())
	require.Error(t, err)
}

// Port 80 serves Let's Encrypt only: without a domain (IP mode) nothing of
// Basalith listens on it, so the rules do not open it. With a domain it
// stays open as before; without the certificate module it stays closed.
func TestSpecOf_HTTPOnlyWithDomain(t *testing.T) {
	for name, c := range map[string]struct {
		host      string
		certOff   bool
		wantClose bool
	}{
		"domain":                {"db.example.com", false, false},
		"IP mode":               {"203.0.113.10", false, true},
		"IPv6 IP mode":          {"[2001:db8::1]", false, true},
		"domain, provided cert": {"db.example.com", true, true},
	} {
		set := config.DefaultSettings()
		set.PublicHost = c.host
		if c.certOff {
			set.Modules[modules.Certificate] = false
		}
		assert.Equal(t, c.wantClose, ports.SpecOf(set, []int{22}).CloseHTTP, name)
		assert.Equal(t, c.wantClose, ports.ClosesHTTP(set), name)
	}
}
