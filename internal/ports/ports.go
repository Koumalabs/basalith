// Package ports tells the owner which ports are open, published by Docker
// or blocked from the outside, and the command that changes each one. It
// only reads: it never opens or closes a port.
package ports

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"strings"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

// Origin says why a port is open.
type Origin string

const (
	OriginSSH      Origin = "SSH"
	OriginSSHOld   Origin = "SSH, no longer used by sshd"
	OriginBasalith Origin = "Basalith"
	OriginKept     Origin = "kept open"
	OriginUFWUser  Origin = "your UFW rule"
	OriginDocker   Origin = "published by Docker"
)

// Entry is a port of one of the lists. Program is empty when nothing listens
// or the program is unknown; Command is the command that changes it, empty
// when the owner has nothing to do.
type Entry struct {
	Port    int
	Proto   string
	Program string
	Origin  Origin
	Command string
}

// View is the three lists. Mode is "nftables", "ufw" or "off" (firewall
// module disabled). Blocked means blocked from the outside: the VPN and
// Docker networks reach every port. NoteCommand is the command the note
// ends on, shown on its own line; empty when it has none.
type View struct {
	Mode                  string
	Open, Docker, Blocked []Entry
	Note                  string
	NoteCommand           string
}

// UFWState is what UFW lets in: the default inbound policy ("allow",
// "deny", "reject", empty if unknown), the ports a rule allows (the user's
// and Basalith's) and, among them, Basalith's.
type UFWState struct {
	DefaultIncoming string
	Allowed         []firewall.PortProto
	Basalith        []firewall.PortProto
}

const (
	noteUFWAllow   = "UFW lets every port in by default: nothing is blocked."
	noteUFWUnknown = "Could not read UFW's default policy."
	noteOff        = "The firewall is managed outside Basalith: these ports are not filtered by Basalith. To let Basalith manage it:"
	cmdOff         = "sudo basalith module enable firewall"
	noteNotLoaded  = "Basalith's firewall table is not loaded: nothing is filtered right now. To load it:"
	cmdNotLoaded   = "sudo systemctl restart basalith-firewall.service"
	dockerProxy    = "docker-proxy"
)

// dhcpClient are the DHCP client sockets (68/udp, 546/udp for DHCPv6):
// they are not services, they are in no list.
var dhcpClient = []firewall.PortProto{{Port: 68, Proto: "udp"}, {Port: 546, Proto: "udp"}}

// IsDHCPClient says whether k is a DHCP client socket (68/udp, 546/udp):
// not a service, never listed nor kept open.
func IsDHCPClient(k firewall.PortProto) bool { return slices.Contains(dhcpClient, k) }

// RefreshCommand adds the SSH ports sshd uses now to the rules.
const RefreshCommand = "sudo basalith firewall refresh"

func openCommand(k firewall.PortProto) string  { return "sudo basalith firewall open " + k.String() }
func closeCommand(k firewall.PortProto) string { return "sudo basalith firewall close " + k.String() }

// listening is a port and protocol, all addresses merged.
type listening struct {
	program string
	public  bool // listens on at least one non-loopback address
	docker  bool // docker-proxy listens on a non-loopback address
}

func merge(ls []hostcheck.Listener) (map[firewall.PortProto]*listening, []firewall.PortProto) {
	m := map[firewall.PortProto]*listening{}
	var order []firewall.PortProto
	for _, l := range ls {
		k := firewall.PortProto{Port: l.Port, Proto: l.Proto}
		if IsDHCPClient(k) {
			continue
		}
		e := m[k]
		if e == nil {
			e = &listening{}
			m[k] = e
			order = append(order, k)
		}
		if e.program == "" {
			e.program = l.Program
		}
		if !l.Loopback {
			e.public = true
			if l.Program == dockerProxy {
				e.docker = true
			}
		}
	}
	return m, order
}

// Build computes the lists, without reading anything. sshNow are the ports
// sshd uses now: a port of the spec that is no longer one of them can be
// closed. ufw is only read in mode "ufw".
func Build(ls []hostcheck.Listener, s firewall.Spec, mode string, sshNow []int, ufw UFWState) View {
	listen, order := merge(ls)
	program := func(k firewall.PortProto) string {
		if l := listen[k]; l != nil {
			return l.program
		}
		return ""
	}
	v := View{Mode: mode}
	for _, k := range order {
		if l := listen[k]; l.docker {
			v.Docker = append(v.Docker, Entry{Port: k.Port, Proto: k.Proto, Program: l.program, Origin: OriginDocker})
		}
	}

	if mode == "off" {
		unfiltered(&v, listen, order)
		v.Note, v.NoteCommand = noteOff, cmdOff
		return v
	}

	isUFW := mode == "ufw"
	open := map[firewall.PortProto]bool{}
	add := func(k firewall.PortProto, origin Origin, cmd string) {
		// A port published by Docker is only in the Docker list.
		if open[k] || k.Port == 0 || (listen[k] != nil && listen[k].docker) {
			return
		}
		if isUFW {
			if !slices.Contains(ufw.Allowed, k) {
				return
			}
			// SSH is opened by the user's rule: it stays shown as SSH.
			// Another port that no Basalith rule opens is the user's.
			if origin != OriginSSH && origin != OriginSSHOld && !slices.Contains(ufw.Basalith, k) {
				origin, cmd = OriginUFWUser, ""
			}
		}
		open[k] = true
		v.Open = append(v.Open, Entry{Port: k.Port, Proto: k.Proto, Program: program(k), Origin: origin, Command: cmd})
	}
	tcp := func(p int) firewall.PortProto { return firewall.PortProto{Port: p, Proto: "tcp"} }

	for _, p := range s.SSHPorts {
		k := tcp(p)
		if slices.Contains(sshNow, p) {
			add(k, OriginSSH, "")
		} else {
			add(k, OriginSSHOld, closeCommand(k))
		}
	}
	if s.PoolerPort != 0 {
		add(tcp(s.PoolerPort), OriginBasalith, "")
		add(tcp(s.CachePort), OriginBasalith, "")
		if !s.CloseHTTP {
			add(tcp(80), OriginBasalith, "")
		}
	}
	if s.Tailscale && !isUFW {
		// The rules open Tailscale's UDP port when Tailscale runs.
		add(firewall.PortProto{Port: firewall.TailscalePort, Proto: "udp"}, OriginBasalith, "")
	}
	for _, p := range s.ExtraPorts {
		add(tcp(p), OriginKept, closeCommand(tcp(p)))
	}
	for _, p := range s.ExtraUDPPorts {
		k := firewall.PortProto{Port: p, Proto: "udp"}
		add(k, OriginKept, closeCommand(k))
	}
	if isUFW {
		for _, k := range ufw.Basalith {
			add(k, OriginBasalith, "")
		}
		for _, k := range ufw.Allowed {
			if !IsDHCPClient(k) {
				add(k, OriginUFWUser, "")
			}
		}
		switch ufw.DefaultIncoming {
		case "deny", "reject":
		default:
			v.Note = noteUFWAllow
			if ufw.DefaultIncoming != "allow" {
				v.Note = noteUFWUnknown
			}
			sortEntries(v.Open, v.Docker)
			return v
		}
	}

	// An SSH port sshd uses that no rule opens (sshd moved, refresh not run
	// yet; in UFW, no rule allows it) is blocked: it must not look open.
	// In nftables mode, refresh adds it; in UFW mode, SSH is the user's rule.
	sshBlocked := map[firewall.PortProto]bool{}
	for _, p := range sshNow {
		k := tcp(p)
		if open[k] || sshBlocked[k] || (listen[k] != nil && listen[k].docker) {
			continue
		}
		e := Entry{Port: p, Proto: "tcp", Program: program(k), Origin: OriginSSH}
		if e.Program == "" {
			e.Program = "sshd"
		}
		e.Command = RefreshCommand
		if isUFW {
			// The user runs it: Basalith never writes a user UFW rule.
			e.Command = "sudo ufw allow " + k.String()
		}
		sshBlocked[k] = true
		v.Blocked = append(v.Blocked, e)
	}

	d := config.Settings{PostgresPort: s.PostgresPort, ConsolePort: s.ConsolePort}.WithDefaultPorts()
	for _, k := range order {
		l := listen[k]
		if !l.public || l.docker || open[k] || sshBlocked[k] {
			continue
		}
		e := Entry{Port: k.Port, Proto: k.Proto, Program: l.program}
		// Postgres and the console are never opened: no command.
		if k.Proto != "tcp" || (k.Port != d.PostgresPort && k.Port != d.ConsolePort) {
			e.Command = openCommand(k)
		}
		v.Blocked = append(v.Blocked, e)
	}
	sortEntries(v.Open, v.Docker, v.Blocked)
	return v
}

// unfiltered lists every port that listens outside loopback as open, without
// origin: nothing filters it (module off, or the table is not loaded).
func unfiltered(v *View, listen map[firewall.PortProto]*listening, order []firewall.PortProto) {
	for _, k := range order {
		if l := listen[k]; l.public && !l.docker {
			v.Open = append(v.Open, Entry{Port: k.Port, Proto: k.Proto, Program: l.program})
		}
	}
	sortEntries(v.Open, v.Docker)
}

// notLoaded is the view in nftables mode while Basalith's table is not
// loaded: the truth (nothing is filtered), not what the rules would do.
func notLoaded(ls []hostcheck.Listener) View {
	listen, order := merge(ls)
	v := View{Mode: "nftables", Note: noteNotLoaded, NoteCommand: cmdNotLoaded}
	for _, k := range order {
		if l := listen[k]; l.docker {
			v.Docker = append(v.Docker, Entry{Port: k.Port, Proto: k.Proto, Program: l.program, Origin: OriginDocker})
		}
	}
	unfiltered(&v, listen, order)
	return v
}

func sortEntries(lists ...[]Entry) {
	for _, l := range lists {
		slices.SortFunc(l, func(a, b Entry) int {
			if a.Port != b.Port {
				return a.Port - b.Port
			}
			return strings.Compare(a.Proto, b.Proto)
		})
	}
}

// IsIPHost says whether host (BASALITH_PUBLIC_HOST) is an IP address, with
// or without brackets, and not a domain name.
func IsIPHost(host string) bool {
	host = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(host), "["), "]")
	return net.ParseIP(host) != nil
}

// ClosesHTTP says whether the rules leave port 80 closed: Basalith needs it
// only for Let's Encrypt, so with the certificate module and a domain. In IP
// mode (no domain) Basalith makes the certificate itself and nothing of it
// listens on 80. The one rule for the firewall, the Ports page, the
// pre-check and doctor.
func ClosesHTTP(set config.Settings) bool {
	return !set.Modules.On(modules.Certificate) || IsIPHost(set.PublicHost)
}

// SpecOf is what Basalith opens according to basalith.conf (the source of
// truth), with these SSH ports: the same Spec install builds.
func SpecOf(set config.Settings, ssh []int) firewall.Spec {
	d := set.WithDefaultPorts()
	s := firewall.Spec{SSHPorts: ssh, PoolerPort: d.PoolerPort, Tailscale: d.Tailscale,
		PostgresPort: d.PostgresPort, ConsolePort: d.ConsolePort,
		ExtraPorts: d.ExtraPorts, ExtraUDPPorts: d.ExtraUDPPorts,
		CloseHTTP: ClosesHTTP(d)}
	if d.Modules.On(modules.Cache) {
		s.CachePort = d.CachePort
	}
	return s
}

// Collect reads the machine, then calls Build. set is basalith.conf: the
// firewall module (off: mode "off"), the kept ports, Postgres and the
// console. The saved firewall.json only gives the SSH ports Basalith
// opened (UFW mode keeps none: the SSH ports of now). Read-only.
func Collect(ctx context.Context, h hostcheck.Host, r system.Runner, f system.Files, set config.Settings) (View, error) {
	return CollectWith(ctx, h, r, f, set, nil, nil)
}

// FindSSH reads the SSH ports sshd uses, and whether they were really found
// (false: only the guess 22), like hostcheck.FindSSHPorts.
type FindSSH func(ctx context.Context) (ports []int, found bool, err error)

// Filtering says whether Basalith's nftables table is loaded, like
// firewall.Filtering.
type Filtering func(ctx context.Context) (bool, error)

// CollectWith is Collect with the SSH ports read by findSSH (nil:
// hostcheck.FindSSHPorts) and the table read by filtering (nil:
// firewall.Filtering): doctor passes its own readings.
func CollectWith(ctx context.Context, h hostcheck.Host, r system.Runner, f system.Files, set config.Settings, findSSH FindSSH, filtering Filtering) (View, error) {
	if findSSH == nil {
		findSSH = func(ctx context.Context) ([]int, bool, error) { return hostcheck.FindSSHPorts(ctx, r, f) }
	}
	if filtering == nil {
		filtering = func(ctx context.Context) (bool, error) { return firewall.Filtering(ctx, r) }
	}
	ls, err := h.Listeners(ctx)
	if err != nil {
		return View{}, err
	}
	if !set.Modules.On(modules.Firewall) {
		return Build(ls, SpecOf(set, nil), "off", nil, UFWState{}), nil
	}
	mode, err := firewall.Mode(ctx, r)
	if err != nil {
		return View{}, err
	}
	sshNow, found, err := findSSH(ctx)
	if err != nil {
		return View{}, err
	}
	ssh := sshNow
	var saved firewall.Spec
	hasSaved := false
	if data, err := f.Read(firewall.SpecPath); err == nil && json.Unmarshal(data, &saved) == nil && len(saved.SSHPorts) > 0 {
		ssh, hasSaved = saved.SSHPorts, true
	}
	if !found {
		// A guess (22) is not a port sshd uses: never listed as a blocked
		// SSH port. Nothing says sshd moved either: the saved SSH ports stay
		// shown as in use.
		if !hasSaved {
			ssh = nil
		}
		sshNow = ssh
	}
	var u UFWState
	if mode == "ufw" {
		if u.DefaultIncoming, err = firewall.UFWDefaultIncoming(ctx, r); err != nil {
			return View{}, err
		}
		if u.Allowed, u.Basalith, err = firewall.UFWAllowed(ctx, r); err != nil {
			return View{}, err
		}
	}
	s := SpecOf(set, ssh)
	if mode == "nftables" {
		// The loaded table, not the configuration: flushed (restart of
		// nftables, a failed boot), nothing is filtered.
		loaded, err := filtering(ctx)
		if err != nil {
			return View{}, err
		}
		if !loaded {
			return notLoaded(ls), nil
		}
		// As the install does: Tailscale running, not the console setting.
		_, _, s.Tailscale = hostcheck.Tailscale(ctx, r)
	}
	return Build(ls, s, mode, sshNow, u), nil
}
