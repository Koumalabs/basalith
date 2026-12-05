// Package firewall generates the machine's inbound rules and applies them
// without ever locking out the owner's SSH access: nftables tables of
// our own, or UFW when it is already active.
package firewall

import (
	"bytes"
	"fmt"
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
	// CloseHTTP closes port 80 (certificate module disabled). Zero keeps it
	// open: a firewall.json from a previous version does not close it.
	CloseHTTP bool `json:"close_http,omitempty"`
	// SSHGuessed: SSHPorts is only a guess (hostcheck.FindSSHPorts
	// found nothing). With UFW, no rule is then deleted: it
	// could be the one of the real SSH port. Never saved.
	SSHGuessed bool `json:"-"`
}

// portHTTP serves the Let's Encrypt HTTP-01 challenge.
const portHTTP = 80

// OpenPorts returns the TCP ports that Basalith opens in addition to SSH: the pooler,
// 80 unless CloseHTTP, and the list; sorted, without duplicates.
func (s Spec) OpenPorts() []int {
	ports := append([]int{s.PoolerPort}, s.ExtraPorts...)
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
	return nil
}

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
	fmt.Fprintf(&b, "\t\ttcp dport { %s } accept\n", JoinPorts(s.OpenPorts()))
	if s.Tailscale {
		b.WriteString("\t\tiifname \"tailscale0\" accept\n")
		b.WriteString("\t\tudp dport 41641 accept\n")
	}
	b.WriteString("\t}\n}\n")
	return b.Bytes(), nil
}

// Unit returns basalith-firewall.service, which reloads the table at startup
// ("basalith firewall boot"). Firewall order according to systemd.special(7):
// before network-pre.target, without default dependencies.
func Unit() []byte {
	return []byte(`[Unit]
Description=Basalith firewall
DefaultDependencies=no
After=local-fs.target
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
