package install

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/system"
)

// Keep is a port listening on a non-loopback address that stays open when
// the Basalith table starts filtering, and the program that holds it
// (displayable: quoted if doubtful, empty if unknown).
type Keep struct {
	firewall.PortProto
	Program string
}

// KeepCandidates lists, without changing anything, the ports that stay open
// when the inet basalith table starts filtering: every TCP and UDP port
// listening on a non-loopback address (public, wildcard or private), minus
// SSH, Basalith's ports (pooler, 80 with the certificate module, cache, the
// lists of the merged settings, Tailscale's UDP port when it runs), the
// Postgres and console ports (see Reserved), the DHCP client, mDNS and
// LLMNR, and the ports published by Docker. Empty when
// UFW is active (Basalith closes nothing there) or when the table already
// filters (reinstall, update: nothing is added automatically), or was
// filtering in nftables mode and was only flushed (firewall.Saved).
func (i *Installer) KeepCandidates(ctx context.Context, in Inputs) ([]Keep, error) {
	s, err := i.settings(in)
	if err != nil {
		return nil, err
	}
	keep, _, err := i.scanPorts(ctx, s)
	return keep, err
}

// WhatDockerPublished: a port published by a Docker container
// (docker-proxy). Its traffic goes through the forward chain (DNAT): the Basalith
// input table does not close it, there is nothing to keep.
const WhatDockerPublished = "docker"

// Reserved is a program listening on a non-loopback address about which no
// question is asked: a foreign program on the Postgres port or the
// console port (the firewall will close it), or a port published by Docker (the
// firewall does not close it). What is hostcheck.WhatPostgres,
// hostcheck.WhatConsole or WhatDockerPublished.
type Reserved struct {
	hostcheck.Exposed
	What string
}

// Reserved lists, without changing anything, the programs listening on the
// Postgres port or the console port, and the ports published by Docker, to
// report them (ReservedNotice). Empty when UFW is active.
func (i *Installer) Reserved(ctx context.Context, in Inputs) ([]Reserved, error) {
	s, err := i.settings(in)
	if err != nil {
		return nil, err
	}
	_, reserved, err := i.scanPorts(ctx, s)
	return reserved, err
}

// scanPorts reads the listening sockets once and splits them: the ports to
// keep open (KeepCandidates) and the reserved ones (Reserved). s is the
// merged settings the firewall will apply.
func (i *Installer) scanPorts(ctx context.Context, s config.Settings) ([]Keep, []Reserved, error) {
	// With UFW active, Basalith adds only its own openings and does not
	// close anything: a listening port stays as the user's UFW rules
	// say. Keeping it open would open it to the Internet while UFW was
	// closing it.
	if ufw, err := i.ufwActive(ctx); err != nil || ufw {
		return nil, nil, err
	}
	ls, err := i.Host.Listeners(ctx)
	if err != nil {
		return nil, nil, err
	}
	var reserved []Reserved
	seen := map[int]bool{}
	report := func(l hostcheck.Listener, what string) {
		if !seen[l.Port] {
			seen[l.Port] = true
			reserved = append(reserved, Reserved{Exposed: hostcheck.Exposed{Port: l.Port, Program: l.Program}, What: what})
		}
	}
	var open []hostcheck.Listener
	for _, l := range ls {
		k := firewall.PortProto{Port: l.Port, Proto: l.Proto}
		if l.Loopback || ports.IsDHCPClient(k) {
			continue
		}
		switch {
		case l.Proto == "tcp" && l.Port == s.PostgresPort:
			report(l, hostcheck.WhatPostgres)
		case l.Proto == "tcp" && l.Port == s.ConsolePort:
			report(l, hostcheck.WhatConsole)
		case l.Program == "docker-proxy":
			report(l, WhatDockerPublished)
		default:
			open = append(open, l)
		}
	}
	slices.SortFunc(reserved, func(a, b Reserved) int { return cmp.Compare(a.Port, b.Port) })

	filtering, err := firewall.Filtering(ctx, i.Runner)
	if err != nil {
		return nil, nil, err
	}
	// firewall.json there: Basalith was filtering and the table was only
	// flushed; reloading it restores the saved lists, nothing is added.
	if filtering || firewall.Saved(i.Files) || len(open) == 0 {
		return nil, reserved, nil
	}
	known, err := i.knownTCP(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	tailscale := firewall.PortProto{Port: firewall.TailscalePort, Proto: "udp"}
	tailscaleRuns := false
	if slices.ContainsFunc(open, func(l hostcheck.Listener) bool { return l.Port == tailscale.Port && l.Proto == tailscale.Proto }) {
		// The rules open it as Basalith's when Tailscale runs.
		_, _, tailscaleRuns = hostcheck.Tailscale(ctx, i.Runner)
	}
	var keep []Keep
	index := map[firewall.PortProto]int{}
	for _, l := range open {
		k := firewall.PortProto{Port: l.Port, Proto: l.Proto}
		if (k.Proto == "tcp" && known[k.Port]) || (k.Proto == "udp" && slices.Contains(s.ExtraUDPPorts, k.Port)) ||
			slices.Contains(discovery, k) || (tailscaleRuns && k == tailscale) {
			continue
		}
		if n, ok := index[k]; ok {
			if keep[n].Program == "" {
				keep[n].Program = l.Program
			}
			continue
		}
		index[k] = len(keep)
		keep = append(keep, Keep{PortProto: k, Program: l.Program})
	}
	slices.SortFunc(keep, func(a, b Keep) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.Proto, b.Proto))
	})
	return keep, reserved, nil
}

// discovery are host discovery sockets, not services: mDNS (5353/udp) and
// LLMNR (5355): never kept open. The Ports page still lists them as
// blocked.
var discovery = []firewall.PortProto{{Port: 5353, Proto: "udp"}, {Port: 5355, Proto: "tcp"}, {Port: 5355, Proto: "udp"}}

// knownTCP is the TCP ports Basalith opens already or holds: SSH, the
// pooler, 80 (certificate module with a domain), the cache and the TCP list.
func (i *Installer) knownTCP(ctx context.Context, s config.Settings) (map[int]bool, error) {
	ssh, err := hostcheck.SSHPorts(ctx, i.Runner, i.Files)
	if err != nil {
		return nil, err
	}
	known := append(ssh, s.PoolerPort)
	// After a port change, PgBouncer still listens on the old one
	// until step 5: it is not a program to keep open. The port
	// comes from ss (container PID), not from pgbouncer.ini, which step 5
	// writes before restarting PgBouncer.
	known = append(known, poolersetup.RunningPorts(ctx, i.Runner)...)
	// Docker silent (RunningPorts empty): the port applied by the last
	// installation stays PgBouncer's until step 5.
	if b, err := i.base(); err == nil {
		applied, _ := appliedPorts(b.conf, s)
		known = append(known, applied)
	}
	if !closesHTTP(s) {
		known = append(known, 80)
	}
	// Valkey: the cache module opens its port itself (0 when off).
	if p := cachePort(s); p != 0 {
		known = append(known, p)
	}
	known = append(known, s.ExtraPorts...)
	set := map[int]bool{}
	for _, p := range known {
		set[p] = true
	}
	return set, nil
}

// keepOpen adds to the extra lists every candidate the user did not choose
// to close (in.ClosePorts): when the table starts filtering, the services
// already running stay reachable. It changes s only; the caller writes it.
// It returns the ports added.
func (i *Installer) keepOpen(ctx context.Context, s *config.Settings, closePorts []firewall.PortProto) ([]Keep, error) {
	if !s.Modules.On(modules.Firewall) {
		return nil, nil
	}
	// The table filters, or was filtering and was only flushed: nothing
	// is kept, so the listening sockets are not read (a failing ss must
	// not fail an update on a server that already filters).
	filtering, err := firewall.Filtering(ctx, i.Runner)
	if err != nil {
		return nil, err
	}
	if filtering || firewall.Saved(i.Files) {
		return nil, nil
	}
	keep, _, err := i.scanPorts(ctx, *s)
	if err != nil {
		return nil, err
	}
	var kept []Keep
	for _, k := range keep {
		if slices.Contains(closePorts, k.PortProto) {
			continue
		}
		kept = append(kept, k)
		if k.Proto == "udp" {
			s.ExtraUDPPorts = append(slices.Clone(s.ExtraUDPPorts), k.Port)
		} else {
			s.ExtraPorts = append(slices.Clone(s.ExtraPorts), k.Port)
		}
	}
	return kept, nil
}

// keepHTTP keeps open a site already on port 80 when the rules stop opening
// it for Basalith: in IP mode (no domain) Basalith no longer opens 80, but a
// version before did. If Basalith's rules open 80 now and a program other
// than Basalith listens on it publicly, 80 is added to the kept TCP ports
// (s.ExtraPorts) before the rules are rebuilt: never closed under a running
// site. Nothing on 80, or 80/tcp in closePorts (the user closes it): it
// simply disappears. It changes s only; the caller writes it. It returns
// the port kept, or nil.
//
// The first filtering is keepOpen's: 80 is a port to keep like any other
// there (knownTCP no longer counts it in IP mode).
func (i *Installer) keepHTTP(ctx context.Context, s *config.Settings, closePorts []firewall.PortProto) (*Keep, error) {
	if !s.Modules.On(modules.Firewall) || !s.Modules.On(modules.Certificate) ||
		!closesHTTP(*s) || slices.Contains(s.ExtraPorts, httpPort) || slices.Contains(closePorts, http80) {
		return nil, nil
	}
	opened, err := i.rulesOpenHTTP(ctx)
	if err != nil || !opened {
		return nil, err
	}
	ls, err := i.Host.Listeners(ctx)
	if err != nil {
		return nil, err
	}
	for _, l := range ls {
		// A port published by Docker goes through the forward chain: the
		// input rules do not close it.
		if l.Proto != "tcp" || l.Port != httpPort || l.Loopback || l.Program == "docker-proxy" || l.Program == basalithProg {
			continue
		}
		s.ExtraPorts = append(slices.Clone(s.ExtraPorts), httpPort)
		slices.Sort(s.ExtraPorts)
		return &Keep{PortProto: firewall.PortProto{Port: httpPort, Proto: "tcp"}, Program: l.Program}, nil
	}
	return nil, nil
}

// http80 is port 80 in TCP.
var http80 = firewall.PortProto{Port: httpPort, Proto: "tcp"}

// KeepHTTPLine is the log line when keepHTTP keeps 80.
func KeepHTTPLine(k Keep) string {
	return fmt.Sprintf("Port 80 stays open: %s is listening on it (kept open; close it with sudo basalith firewall close 80/tcp).",
		programOf(hostcheck.Exposed{Port: k.Port, Program: k.Program}))
}

// rulesOpenHTTP says whether Basalith's current rules open port 80: with
// UFW, a "basalith" rule on 80/tcp; with nftables, the saved rules
// (firewall.json) or, without them, the loaded table. An unreadable or
// invalid firewall.json counts as opening it: on a doubt, 80 is kept.
func (i *Installer) rulesOpenHTTP(ctx context.Context) (bool, error) {
	ufw, err := i.ufwActive(ctx)
	if err != nil {
		return false, err
	}
	if ufw {
		_, ours, err := firewall.UFWAllowed(ctx, i.Runner)
		return slices.Contains(ours, firewall.PortProto{Port: httpPort, Proto: "tcp"}), err
	}
	data, err := i.Files.Read(firewall.SpecPath)
	switch {
	case err == nil:
		var saved firewall.Spec
		if json.Unmarshal(data, &saved) != nil {
			return true, nil
		}
		return !saved.CloseHTTP, nil
	case !errors.Is(err, fs.ErrNotExist):
		return true, nil
	}
	res, err := i.Runner.Run(ctx, system.Cmd{Name: "nft", Args: []string{"-n", "list", "table", "inet", "basalith"}})
	if filtering, ferr := firewall.FilteringFrom(err); ferr != nil || !filtering {
		return false, ferr
	}
	return firewall.AcceptPorts(string(res.Stdout), "tcp")[httpPort], nil
}

// ufwActive says whether UFW is active (mode of the Basalith firewall).
func (i *Installer) ufwActive(ctx context.Context) (bool, error) {
	mode, err := firewall.Mode(ctx, i.Runner)
	if err != nil {
		return false, err
	}
	return mode == "ufw", nil
}

// ReservedNotice is the information line for a port with no question:
// reserved (the port will be closed) or published by Docker (it is not).
func ReservedNotice(r Reserved) string {
	if r.What == WhatDockerPublished {
		return fmt.Sprintf("%s is listening on %d: port published by a Docker container, which the Basalith firewall does not close: nothing to add.", programOf(r.Exposed), r.Port)
	}
	owner := "the Basalith console"
	if r.What == hostcheck.WhatPostgres {
		owner = "the Basalith Postgres"
	}
	return fmt.Sprintf("%s is listening on %d: this port will be closed (port reserved for %s).", programOf(r.Exposed), r.Port, owner)
}

// programOf names the program of an exposed port, or "a program" when it is unknown.
func programOf(e hostcheck.Exposed) string {
	if e.Program == "" {
		return "a program"
	}
	return e.Program
}

// UFWNotice is the information line when UFW is active: Basalith adds
// only its own openings there and closes nothing, so no question about
// the other listening ports.
const UFWNotice = "UFW is active: your other ports stay managed by your UFW rules."

// KeepLabel writes a kept port: "443/tcp (nginx)", or "443/tcp" when the
// program is unknown.
func KeepLabel(k Keep) string {
	if k.Program == "" {
		return k.String()
	}
	return k.String() + " (" + k.Program + ")"
}

// KeepLine lists the ports that stay open.
func KeepLine(keep []Keep) string {
	labels := make([]string, len(keep))
	for n, k := range keep {
		labels[n] = KeepLabel(k)
	}
	return "These ports stay open: " + strings.Join(labels, ", ")
}

// KeepQuestion follows KeepLine in text mode.
const KeepQuestion = "Type the ports to close (for example 8080/tcp 51820/udp), or press Enter to keep them all:"

// ParseClose reads the answer to KeepQuestion: ports separated by spaces or
// commas, each one of keep ("5000" is 5000/tcp). Empty: none.
func ParseClose(answer string, keep []Keep) ([]firewall.PortProto, error) {
	var out []firewall.PortProto
	for _, f := range strings.FieldsFunc(answer, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		p, err := firewall.ParsePortProto(f)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(keep, func(k Keep) bool { return k.PortProto == p }) {
			return nil, fmt.Errorf("%s is not in the list", p)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}
