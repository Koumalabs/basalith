// Package firewall generates the machine's inbound rules and applies them
// without ever locking out the owner's SSH access: nftables tables of
// our own, or UFW when it is already active.
package firewall

import (
	"bytes"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/config"
)

// BinaryPath is the installed location of the binary; the systemd unit calls it
// at startup ("basalith firewall boot").
const BinaryPath = "/usr/local/bin/basalith"

// portHTTPS must never be taken by the pooler.
const portHTTPS = 443

// Error carries an explanation ready to display: Cause says what
// happened, Fix says what to do. Same shape as pgsetup.StartError.
type Error struct {
	Cause string
	Fix   string
}

func (e *Error) Error() string { return e.Cause }

// Spec describes what the firewall lets in.
type Spec struct {
	// SSHPorts are the ports where sshd really listens (hostcheck.SSHPorts).
	SSHPorts   []int `json:"ssh_ports"`
	PoolerPort int   `json:"pooler_port"`
	Tailscale  bool  `json:"tailscale"`
	// PostgresPort and ConsolePort are never opened; zero (spec of a
	// previous version) means the default port.
	PostgresPort int `json:"postgres_port,omitempty"`
	ConsolePort  int `json:"console_port,omitempty"`
	// ExtraPorts are the TCP ports opened in addition (firewall module).
	ExtraPorts []int `json:"extra_ports,omitempty"`
	// ExtraUDPPorts are the UDP ports opened in addition (firewall module).
	// Basalith listens only in TCP: none is reserved.
	ExtraUDPPorts []int `json:"extra_udp_ports,omitempty"`
	// CachePort is the Valkey TLS port (cache module); zero: no cache. In
	// nftables mode, new connections to it are limited per source address.
	CachePort int `json:"cache_port,omitempty"`
	// CloseHTTP closes port 80 (certificate module disabled). Zero keeps it
	// open: a firewall.json from a previous version does not close it.
	CloseHTTP bool `json:"close_http,omitempty"`
	// SSHGuessed: SSHPorts is only a guess (hostcheck.FindSSHPorts
	// found nothing). With UFW, no rule is then deleted: it
	// could be the one of the real SSH port. Never saved.
	SSHGuessed bool `json:"-"`
	// ProbePort is the SSH port the probe checks (one sshd uses now), named
	// when the probe fails; zero: the first of SSHPorts. Never saved.
	ProbePort int `json:"-"`
}

// portHTTP serves the Let's Encrypt HTTP-01 challenge.
const portHTTP = 80

// OpenPorts returns the TCP ports that Basalith opens in addition to SSH: the pooler,
// the cache if any, 80 unless CloseHTTP, and the list; sorted, without duplicates.
func (s Spec) OpenPorts() []int {
	ports := append([]int{s.PoolerPort}, s.ExtraPorts...)
	if s.CachePort != 0 {
		ports = append(ports, s.CachePort)
	}
	if !s.CloseHTTP {
		ports = append(ports, portHTTP)
	}
	return uniqueSorted(ports)
}

func uniqueSorted(ports []int) []int {
	seen := map[int]bool{}
	var out []int
	for _, p := range ports {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out
}

// closedPorts returns the Postgres and console ports, defaults included.
func (s Spec) closedPorts() (postgres, console int) {
	d := config.Settings{PostgresPort: s.PostgresPort, ConsolePort: s.ConsolePort}.WithDefaultPorts()
	return d.PostgresPort, d.ConsolePort
}

// Validate refuses a Spec that could lock out access or open a port
// that must stay closed.
func (s Spec) Validate() error {
	if len(s.SSHPorts) == 0 {
		return &Error{
			Cause: "No SSH port was found: the firewall would close access to the machine.",
			Fix:   "Check that sshd is listening (sudo ss -tlnp | grep sshd), then run sudo basalith install again.",
		}
	}
	for _, p := range s.SSHPorts {
		if p < 1 || p > 65535 {
			return &Error{
				Cause: fmt.Sprintf("SSH port %d is invalid: it must be between 1 and 65535.", p),
				Fix:   "Check the SSH port (sudo ss -tlnp | grep sshd), then run sudo basalith install again.",
			}
		}
	}
	const fix = "Choose another port for the pooler (--pooler-port)."
	pgPort, consolePort := s.closedPorts()
	switch {
	case s.PoolerPort < 1 || s.PoolerPort > 65535:
		return &Error{Cause: fmt.Sprintf("The pooler port %d is invalid: it must be between 1 and 65535.", s.PoolerPort), Fix: fix}
	case s.PoolerPort == pgPort, s.PoolerPort == consolePort, s.PoolerPort == portHTTPS:
		return &Error{Cause: fmt.Sprintf("The pooler port cannot be %d: Basalith never opens it.", s.PoolerPort), Fix: fix}
	}
	for _, p := range s.SSHPorts {
		if p == s.PoolerPort {
			return &Error{Cause: fmt.Sprintf("The pooler port (%d) is also an SSH port.", p), Fix: fix}
		}
	}
	if err := s.validateCache(pgPort, consolePort); err != nil {
		return err
	}
	const extraFix = "Remove this port from " + config.KeyExtraPorts + " in /etc/basalith/basalith.conf, then run sudo basalith install again."
	for _, p := range s.ExtraPorts {
		switch {
		case p < 1 || p > 65535:
			return &Error{Cause: fmt.Sprintf("The port to open %d is invalid: it must be between 1 and 65535.", p), Fix: extraFix}
		case p == pgPort:
			return &Error{Cause: fmt.Sprintf("Port %d is the Postgres one: Basalith never opens it.", p), Fix: extraFix}
		case p == consolePort:
			return &Error{Cause: fmt.Sprintf("Port %d is the console one: Basalith never opens it.", p), Fix: extraFix}
		}
	}
	for _, p := range s.ExtraUDPPorts {
		if p < 1 || p > 65535 {
			return &Error{Cause: fmt.Sprintf("The UDP port to open %d is invalid: it must be between 1 and 65535.", p), Fix: extraFix}
		}
	}
	return nil
}

// UDPPorts returns the UDP ports opened in addition, sorted, without duplicates.
func (s Spec) UDPPorts() []int { return uniqueSorted(s.ExtraUDPPorts) }

// TailscalePort is Tailscale's UDP port, opened when Tailscale runs (Spec.Tailscale).
const TailscalePort = 41641

// internalIfaces: VPN (WireGuard, Tailscale) and Docker networks (default
// bridge, user networks). What comes in through them is accepted: a
// service listening on a private or Docker address stays reachable from
// there, whatever the open ports.
const internalIfaces = `iifname { "wg*", "tailscale0", "docker0", "br-*" } accept`

// validateCache refuses a cache port that is invalid or taken by another
// component. Zero: no cache.
func (s Spec) validateCache(pgPort, consolePort int) error {
	if s.CachePort == 0 {
		return nil
	}
	const fix = "Choose another " + config.KeyCachePort + " in /etc/basalith/basalith.conf, then run sudo basalith install again."
	p := s.CachePort
	switch {
	case p < 1 || p > 65535:
		return &Error{Cause: fmt.Sprintf("The cache port %d is invalid: it must be between 1 and 65535.", p), Fix: fix}
	case p == pgPort:
		return &Error{Cause: fmt.Sprintf("The cache port cannot be %d: it is the Postgres one, which Basalith never opens.", p), Fix: fix}
	case p == consolePort:
		return &Error{Cause: fmt.Sprintf("The cache port cannot be %d: it is the console one, which Basalith never opens.", p), Fix: fix}
	case p == portHTTPS:
		return &Error{Cause: "The cache port cannot be 443: Basalith never opens it.", Fix: fix}
	case p == s.PoolerPort:
		return &Error{Cause: fmt.Sprintf("The cache port (%d) is also the pooler port.", p), Fix: fix}
	}
	for _, ssh := range s.SSHPorts {
		if ssh == p {
			return &Error{Cause: fmt.Sprintf("The cache port (%d) is also an SSH port.", p), Fix: fix}
		}
	}
	return nil
}

// cacheLimit is the per-source limit of new connections to the cache port.
const cacheLimit = "limit rate over 30/second burst 60 packets"

func (s Spec) sshPorts() []int { return uniqueSorted(s.SSHPorts) }

// JoinPorts writes ports separated by commas ("80, 6432").
func JoinPorts(ports []int) string {
	out := make([]string, len(ports))
	for i, p := range ports {
		out[i] = strconv.Itoa(p)
	}
	return strings.Join(out, ", ")
}

// Nft returns the content of /etc/basalith/firewall.nft, after Validate. Its
// first line creates then deletes the table: reloading is atomic
// and repeatable.
func (s Spec) Nft() ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("table inet basalith; delete table inet basalith;\n")
	b.WriteString("table inet basalith {\n")
	b.WriteString("\tchain input {\n")
	b.WriteString("\t\ttype filter hook input priority 0; policy drop;\n")
	b.WriteString("\t\tiif lo accept\n")
	b.WriteString("\t\tct state established,related accept\n")
	b.WriteString("\t\tct state invalid drop\n")
	b.WriteString("\t\tmeta l4proto { icmp, ipv6-icmp } accept\n")
	// DHCPv6 replies (router link-local address): without them, the IPv6
	// lease is not renewed.
	b.WriteString("\t\tip6 saddr fe80::/10 udp sport 547 udp dport 546 accept\n")
	fmt.Fprintf(&b, "\t\ttcp dport { %s } accept\n", JoinPorts(s.sshPorts()))
	if s.CachePort != 0 {
		// Before the accept: past 30 new connections per second (burst 60)
		// from one source, the next ones are dropped. One meter per family,
		// each with its own name; IPv6 counts per /64 (one host usually
		// holds the whole /64). An entry idle for 60 s is forgotten, so the
		// meters do not grow without bound.
		fmt.Fprintf(&b, "\t\ttcp dport %d ct state new meter basalith_cache4 { ip saddr timeout 60s %s } drop\n", s.CachePort, cacheLimit)
		fmt.Fprintf(&b, "\t\ttcp dport %d ct state new meter basalith_cache6 { ip6 saddr and ffff:ffff:ffff:ffff:: timeout 60s %s } drop\n", s.CachePort, cacheLimit)
	}
	// After the cache meters: they limit every source, VPN and container
	// networks included.
	b.WriteString("\t\t" + internalIfaces + "\n")
	fmt.Fprintf(&b, "\t\ttcp dport { %s } accept\n", JoinPorts(s.OpenPorts()))
	if udp := s.UDPPorts(); len(udp) > 0 {
		fmt.Fprintf(&b, "\t\tudp dport { %s } accept\n", JoinPorts(udp))
	}
	if s.Tailscale {
		// The tailscale0 interface is in internalIfaces; its UDP port lets
		// direct connections in.
		fmt.Fprintf(&b, "\t\tudp dport %d accept\n", TailscalePort)
	}
	b.WriteString("\t}\n}\n")
	return b.Bytes(), nil
}

// Unit returns basalith-firewall.service, which reloads the table at startup
// ("basalith firewall boot"). Firewall order according to systemd.special(7):
// before network-pre.target, without default dependencies. After
// nftables.service (ordering only, no cycle: both come before network-pre):
// its "flush ruleset" at boot comes first and does not remove the table.
func Unit() []byte {
	return []byte(`[Unit]
Description=Basalith firewall
DefaultDependencies=no
After=local-fs.target nftables.service
Before=network-pre.target shutdown.target
Wants=network-pre.target
Conflicts=shutdown.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=` + BinaryPath + ` firewall boot

[Install]
WantedBy=multi-user.target
`)
}

// Names of the units that come with the boot unit in nftables mode.
const (
	// NftablesUnitName reloads the table after nftables.service (NftablesUnit).
	NftablesUnitName = "basalith-firewall-nftables.service"
	// SSHPathName watches the SSH configuration (SSHPathUnit).
	SSHPathName = "basalith-firewall-ssh.path"
	// SSHServiceName adds a new SSH port (SSHServiceUnit).
	SSHServiceName = "basalith-firewall-ssh.service"
)

// RootHardening: the hardening of the root services that need the whole
// machine (nft, sshd -T, ss, docker): only the settings that cannot get in
// their way.
const RootHardening = `NoNewPrivileges=yes
PrivateTmp=yes
`

// UnitNames lists the firewall units of the nftables mode: the install
// writes and enables them, and removes them in UFW mode or without the
// module.
func UnitNames() []string {
	return []string{path.Base(UnitPath), NftablesUnitName, SSHPathName, SSHServiceName}
}

// NftablesUnit returns basalith-firewall-nftables.service, which reloads the
// table each time nftables.service flushes the ruleset:
//   - "systemctl restart nftables": PartOf restarts it, After puts it after;
//   - "systemctl stop nftables" then "start": PartOf stops it, then the
//     nftables.service.wants link (WantedBy) starts it again;
//   - "systemctl reload nftables": ReloadPropagatedFrom runs ExecReload.
//
// A separate unit: the boot unit, active since the boot (RemainAfterExit),
// would not run again when nftables starts. nftables.service disabled on the
// host: enabling this unit only creates the wants link.
func NftablesUnit() []byte {
	return []byte(`[Unit]
Description=Basalith firewall: reload after nftables
After=nftables.service
PartOf=nftables.service
ReloadPropagatedFrom=nftables.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=` + BinaryPath + ` firewall boot
ExecReload=` + BinaryPath + ` firewall boot
` + RootHardening + `
[Install]
WantedBy=nftables.service
`)
}

// SSHPathUnit returns basalith-firewall-ssh.path: a change to the sshd
// configuration or to a drop-in of ssh.socket starts SSHServiceUnit, before
// sshd restarts on a new port. The generator folder is rewritten at each
// daemon-reload (Ubuntu's sshd-socket-generator): refresh runs again then.
// A spurious start is harmless: refresh only adds new ports.
func SSHPathUnit() []byte {
	return []byte(`[Unit]
Description=Basalith firewall: watch the SSH configuration

[Path]
PathChanged=/etc/ssh/sshd_config
PathChanged=/etc/ssh/sshd_config.d
PathChanged=/etc/systemd/system/ssh.socket.d
PathChanged=/run/systemd/generator/ssh.socket.d
Unit=` + SSHServiceName + `

[Install]
WantedBy=paths.target
`)
}

// SSHServiceUnit returns basalith-firewall-ssh.service, which runs "basalith
// firewall refresh": the new SSH ports are added, none is removed. No start
// timeout: refresh waits for the common lock as long as an install or an
// update holds it, and the oneshot is never retried.
func SSHServiceUnit() []byte {
	return []byte(`[Unit]
Description=Basalith firewall: add a new SSH port

[Service]
Type=oneshot
TimeoutStartSec=infinity
ExecStart=` + BinaryPath + ` firewall refresh
` + RootHardening)
}
