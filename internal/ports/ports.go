// Package ports tells the owner which ports are open, published by Docker
// or blocked from the outside, and the command that changes each one. It
// only reads: it never opens or closes a port.
package ports

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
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
// Docker networks reach every port.
type View struct {
	Mode                  string
	Open, Docker, Blocked []Entry
	Note                  string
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
	noteUFWAllow = "UFW lets every port in by default: nothing is blocked."
	noteOff      = "The firewall is managed outside Basalith: these ports are not filtered by Basalith. To let Basalith manage it: sudo basalith module enable firewall"
	dockerProxy  = "docker-proxy"
)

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
		for _, k := range order {
			if l := listen[k]; l.public && !l.docker {
				v.Open = append(v.Open, Entry{Port: k.Port, Proto: k.Proto, Program: l.program})
			}
		}
		v.Note = noteOff
		sortEntries(v.Open, v.Docker)
		return v
	}

	isUFW := mode == "ufw"
	open := map[firewall.PortProto]bool{}
	add := func(k firewall.PortProto, origin Origin, cmd string) {
		if open[k] || k.Port == 0 {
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
	// A saved spec always has the pooler: without it (UFW, no saved spec),
	// only the rules say what Basalith opens.
	if s.PoolerPort != 0 {
		add(tcp(s.PoolerPort), OriginBasalith, "")
		add(tcp(s.CachePort), OriginBasalith, "")
		if !s.CloseHTTP {
			add(tcp(80), OriginBasalith, "")
		}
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
			add(k, OriginUFWUser, "")
		}
		if d := ufw.DefaultIncoming; d != "deny" && d != "reject" {
			v.Note = noteUFWAllow
			sortEntries(v.Open, v.Docker)
			return v
		}
	}

	d := config.Settings{PostgresPort: s.PostgresPort, ConsolePort: s.ConsolePort}.WithDefaultPorts()
	for _, k := range order {
		l := listen[k]
		if !l.public || l.docker || open[k] {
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

// Collect reads the machine, then calls Build. moduleOn false: the firewall
// module is disabled, mode "off". Read-only.
func Collect(ctx context.Context, h hostcheck.Host, r system.Runner, f system.Files, moduleOn bool) (View, error) {
	ls, err := h.Listeners(ctx)
	if err != nil {
		return View{}, err
	}
	if !moduleOn {
		return Build(ls, firewall.Spec{}, "off", nil, UFWState{}), nil
	}
	mode, err := firewall.Mode(ctx, r)
	if err != nil {
		return View{}, err
	}
	// Missing or unreadable (UFW mode keeps none): an empty spec.
	var s firewall.Spec
	if data, err := f.Read(firewall.SpecPath); err == nil {
		if json.Unmarshal(data, &s) != nil {
			s = firewall.Spec{}
		}
	}
	sshNow, _, err := hostcheck.FindSSHPorts(ctx, r, f)
	if err != nil {
		return View{}, err
	}
	if len(s.SSHPorts) == 0 {
		s.SSHPorts = sshNow
	}
	var u UFWState
	if mode == "ufw" {
		u.DefaultIncoming = firewall.UFWDefaultIncoming(ctx, r)
		if u.Allowed, u.Basalith, err = firewall.UFWAllowed(ctx, r); err != nil {
			return View{}, err
		}
	}
	return Build(ls, s, mode, sshNow, u), nil
}
