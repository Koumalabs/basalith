package hostcheck

import (
	"context"
	"encoding/json"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/system"
)

var (
	cgnat        = mustCIDR("100.64.0.0/10")
	tailscaleV6  = mustCIDR("fd7a:115c:a1e0::/48")
	pidAnchorRe  = regexp.MustCompile(`,pid=(\d+),fd=\d+\)`)
	sshdPortLine = regexp.MustCompile(`(?mi)^port\s+(\d+)\s*$`)
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// PublicIPs keeps the global unicast addresses: neither private, nor CGNAT, nor
// link-local, nor Tailscale.
func PublicIPs(ifaces []net.Addr) []net.IP {
	var out []net.IP
	for _, a := range ifaces {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		default:
			host, _, err := net.ParseCIDR(a.String())
			if err != nil {
				continue
			}
			ip = host
		}
		if ip4 := ip.To4(); ip4 != nil {
			ip = ip4
		}
		if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
			cgnat.Contains(ip) || tailscaleV6.Contains(ip) {
			continue
		}
		out = append(out, ip)
	}
	return out
}

// socket is a line of "ss -ltnpH".
type proc struct {
	name string
	pid  int
}

type socket struct {
	// proto is "tcp" or "udp" when ss prints the Netid column (-u), else empty.
	proto string
	// addr is the local address without the port, brackets or zone
	// ("0.0.0.0", "*", "::", "127.0.0.53").
	addr  string
	port  int
	procs []proc
}

func parseSS(out []byte) []socket {
	var res []socket
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		// With -u, ss prints a first column, Netid ("tcp", "udp").
		proto := ""
		if len(f) > 0 && (f[0] == "tcp" || f[0] == "udp") {
			proto, f = f[0], f[1:]
		}
		if len(f) < 4 {
			continue
		}
		local := f[3]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		port, err := strconv.Atoi(local[i+1:])
		if err != nil {
			continue
		}
		s := socket{proto: proto, addr: hostOf(local[:i]), port: port}
		// A process name may contain spaces, quotes, even
		// imitate another tuple: ss does not escape it. Only anchoring from the
		// right ("),pid=N,fd=M)") is reliable; at the slightest doubt, the line
		// attributes no process (the port is still counted).
		// ss from iproute2 6.x pads the line with spaces after "))":
		// they are not part of the last tuple.
		if i := strings.Index(l, "users:("); i >= 0 {
			s.procs = parseUsers(strings.TrimRight(l[i+len("users:("):], " \t\r"))
		}
		res = append(res, s)
	}
	return res
}

// hostOf removes the brackets of an IPv6 address and the zone ("%lo").
func hostOf(h string) string {
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	if i := strings.IndexByte(h, '%'); i >= 0 {
		h = h[:i]
	}
	return h
}

// public says whether the socket listens on all addresses or on a
// public address.
func (s socket) public() bool {
	switch s.addr {
	case "*", "0.0.0.0", "::":
		return true
	}
	ip := net.ParseIP(s.addr)
	return ip != nil && len(PublicIPs([]net.Addr{&net.IPAddr{IP: ip}})) == 1
}

// Listener is a listening socket, TCP or UDP. Program is displayable
// (quoted if doubtful, empty if unknown); Loopback says that it only listens on
// 127.0.0.0/8 or ::1.
type Listener struct {
	Port     int
	Proto    string
	Addr     string
	Program  string
	Loopback bool
}

// Listeners lists the TCP and UDP listening sockets ("ss -ltnupH"), in the
// order of ss, one per address. Read-only.
func (h Host) Listeners(ctx context.Context) ([]Listener, error) {
	res, err := run(ctx, h.Runner, "ss", "-ltnupH")
	if err != nil {
		return nil, err
	}
	var out []Listener
	for _, s := range parseSS(res.Stdout) {
		if s.proto == "" {
			continue
		}
		l := Listener{Port: s.port, Proto: s.proto, Addr: s.addr}
		if len(s.procs) > 0 {
			l.Program = display(s.procs[0].name)
		}
		if ip := net.ParseIP(s.addr); ip != nil && ip.IsLoopback() {
			l.Loopback = true
		}
		out = append(out, l)
	}
	return out, nil
}

// Exposed is a port listening publicly and the program that holds it
// (displayable: quoted if doubtful, empty if unknown).
type Exposed struct {
	Port    int
	Program string
}

// Exposed lists, sorted, the ports listening publicly (all addresses or
// a public address) that are not in known: those that a firewall
// would close. Read-only.
func (h Host) Exposed(ctx context.Context, known []int) ([]Exposed, error) {
	socks, err := listeningSockets(ctx, h.Runner)
	if err != nil {
		return nil, err
	}
	skip := map[int]bool{}
	for _, p := range known {
		skip[p] = true
	}
	var out []Exposed
	for _, s := range socks {
		if skip[s.port] || !s.public() {
			continue
		}
		skip[s.port] = true
		e := Exposed{Port: s.port}
		if len(s.procs) > 0 {
			e.Program = display(s.procs[0].name)
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out, nil
}

// Holder says who listens on port, on any address (a local
// listener also prevents another program from binding there): busy false,
// nobody; program is "a program" if unknown. Read-only.
func (h Host) Holder(ctx context.Context, port int) (program string, busy bool, err error) {
	socks, err := listeningSockets(ctx, h.Runner)
	if err != nil {
		return "", false, err
	}
	for _, s := range socks {
		if s.port != port {
			continue
		}
		if len(s.procs) > 0 {
			return display(s.procs[0].name), true, nil
		}
		return "a program", true, nil
	}
	return "", false, nil
}

// ListenPorts returns, sorted and without duplicates, the TCP ports listening held by
// the process pid (on any address). A socket counts only if
// all its processes are pid: a forged process name can add a fake
// tuple, never remove the real one. Read-only; the error is ss's.
func ListenPorts(ctx context.Context, r system.Runner, pid int) ([]int, error) {
	socks, err := listeningSockets(ctx, r)
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	var ports []int
	for _, s := range socks {
		mine := len(s.procs) > 0
		for _, p := range s.procs {
			mine = mine && p.pid == pid
		}
		if mine && !seen[s.port] {
			seen[s.port] = true
			ports = append(ports, s.port)
		}
	}
	sort.Ints(ports)
	return ports, nil
}

// parseUsers reads "(\"name\",pid=N,fd=M),(\"name2\",pid=...) )". Returns nil if the
// structure is doubtful: number of tuples different from the number of anchors,
// missing prefix or closing quote.
func parseUsers(rest string) []proc {
	anchors := pidAnchorRe.FindAllStringSubmatchIndex(rest, -1)
	if len(anchors) == 0 || strings.Count(rest, `("`) != len(anchors) {
		return nil
	}
	var procs []proc
	pos := 0
	for n, m := range anchors {
		seg := rest[pos:m[0]]
		prefix := `("`
		if n > 0 {
			prefix = `,("`
		}
		if !strings.HasPrefix(seg, prefix) || !strings.HasSuffix(seg, `"`) || len(seg) < len(prefix)+1 {
			return nil
		}
		pid, err := strconv.Atoi(rest[m[2]:m[3]])
		if err != nil {
			return nil
		}
		procs = append(procs, proc{seg[len(prefix) : len(seg)-1], pid})
		pos = m[1]
	}
	if strings.Trim(rest[pos:], ")") != "" {
		return nil
	}
	return procs
}

func listeningSockets(ctx context.Context, r system.Runner) ([]socket, error) {
	res, err := run(ctx, r, "ss", "-ltnpH")
	if err != nil {
		return nil, err
	}
	return parseSS(res.Stdout), nil
}

// sshMainPIDs returns the main PIDs of the ssh and sshd units.
func sshMainPIDs(ctx context.Context, r system.Runner) map[int]bool {
	pids := map[int]bool{}
	for _, unit := range []string{"ssh", "sshd"} {
		res, err := run(ctx, r, "systemctl", "show", unit, "-p", "MainPID", "--value")
		if err != nil {
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(res.Stdout))); err == nil && pid > 0 {
			pids[pid] = true
		}
	}
	return pids
}

// isSSHD confirms, independently of the name announced by ss, that /proc/<pid>/exe
// points to an sshd binary.
func isSSHD(files system.Files, pid int) bool {
	target, err := files.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return false
	}
	return strings.HasSuffix(strings.TrimSuffix(target, " (deleted)"), "/sshd")
}

// SSHPorts returns the SSH ports, without ever losing a configured one: this is
// the union of
//   - the ports of the ss sockets that can be trusted: all their processes
//     are the MainPID of ssh/sshd with /proc/<pid>/exe ending in /sshd, or
//     PID 1 with the port in ssh.socket (the process name proves nothing);
//   - the ports of ssh.socket when it is active or enabled;
//   - those of "sshd -T" when ssh.socket is neither active nor enabled, or
//     gives no port (sshd -T reads sshd_config, not ssh.socket).
//
// If the union is empty, it is 22 (a guess: FindSSHPorts says so).
// Must run as root with a real system.Files{} (empty Root): otherwise /proc
// and "ss -p" are incomplete.
func SSHPorts(ctx context.Context, r system.Runner, files system.Files) ([]int, error) {
	ports, _, err := FindSSHPorts(ctx, r, files)
	return ports, err
}

// FindSSHPorts is SSHPorts, and says whether the ports were really found:
// found is false when the list is only the guess [22]. Whoever deletes
// a firewall rule must treat a guess as an unknown port.
func FindSSHPorts(ctx context.Context, r system.Runner, files system.Files) (ports []int, found bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	set := map[int]bool{}
	var listen map[int]bool
	socketPorts := func() map[int]bool {
		if listen == nil {
			listen = ssSocketPorts(ctx, r)
		}
		return listen
	}

	if socks, err := listeningSockets(ctx, r); err == nil && len(socks) > 0 {
		mainPIDs := sshMainPIDs(ctx, r)
		for _, s := range socks {
			// All the processes of the socket must be trusted: a forged
			// name can add a fake tuple next to the real one.
			trusted := len(s.procs) > 0
			for _, p := range s.procs {
				switch {
				case mainPIDs[p.pid] && isSSHD(files, p.pid):
				case p.pid == 1:
					trusted = trusted && socketPorts()[s.port]
				default:
					trusted = false
				}
			}
			if trusted {
				set[s.port] = true
			}
		}
	}

	socketPortsFound := false
	if socketUnitInUse(ctx, r) {
		for p := range socketPorts() {
			set[p] = true
			socketPortsFound = true
		}
	}
	if !socketPortsFound {
		if res, err := run(ctx, r, "sshd", "-T"); err == nil {
			for _, m := range sshdPortLine.FindAllStringSubmatch(string(res.Stdout), -1) {
				if p, err := strconv.Atoi(m[1]); err == nil {
					set[p] = true
				}
			}
		}
	}
	if len(set) == 0 {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		return []int{22}, false, nil
	}
	ports = make([]int, 0, len(set))
	for p := range set {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	return ports, true, nil
}

// socketUnitInUse says whether ssh.socket is active or enabled.
func socketUnitInUse(ctx context.Context, r system.Runner) bool {
	if res, err := run(ctx, r, "systemctl", "is-active", "ssh.socket"); err == nil && strings.TrimSpace(string(res.Stdout)) == "active" {
		return true
	}
	res, err := run(ctx, r, "systemctl", "is-enabled", "ssh.socket")
	return err == nil && strings.TrimSpace(string(res.Stdout)) == "enabled"
}

// ssSocketPorts reads the ports declared by ssh.socket ("Listen=[::]:2222 (Stream)").
func ssSocketPorts(ctx context.Context, r system.Runner) map[int]bool {
	ports := map[int]bool{}
	res, err := run(ctx, r, "systemctl", "show", "ssh.socket", "-p", "Listen")
	if err != nil {
		return ports
	}
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		l = strings.TrimPrefix(strings.TrimSpace(l), "Listen=")
		addr, _, _ := strings.Cut(l, " ")
		if i := strings.LastIndex(addr, ":"); i >= 0 {
			if p, err := strconv.Atoi(addr[i+1:]); err == nil {
				ports[p] = true
			}
		}
	}
	return ports
}

// Tailscale reads "tailscale status --json": the server's first IPv4 and its
// DNS name without the trailing dot. ok is false if Tailscale is missing or stopped.
func Tailscale(ctx context.Context, r system.Runner) (ip4 string, dnsName string, ok bool) {
	res, err := run(ctx, r, "tailscale", "status", "--json")
	if err != nil {
		return "", "", false
	}
	var st struct {
		BackendState string
		Self         struct {
			DNSName      string
			TailscaleIPs []string
		}
	}
	if json.Unmarshal(res.Stdout, &st) != nil {
		return "", "", false
	}
	if st.BackendState != "" && st.BackendState != "Running" {
		return "", "", false
	}
	for _, s := range st.Self.TailscaleIPs {
		if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
			ip4 = s
			break
		}
	}
	if ip4 == "" {
		return "", "", false
	}
	return ip4, strings.TrimSuffix(st.Self.DNSName, "."), true
}

// sshSocketDropIns: the ssh.socket drop-in folders, written by the admin and
// by sshd-socket-generator (Ubuntu, from sshd_config, at daemon-reload).
var sshSocketDropIns = []string{"/etc/systemd/system/ssh.socket.d", "/run/systemd/generator/ssh.socket.d"}

// CandidateSSHPorts is for "basalith firewall refresh", which only adds
// ports: the union of every source, read before sshd or ssh.socket restarts.
// That is FindSSHPorts when it really found ports (never the guess 22), plus
// "sshd -T" even when ssh.socket gives ports (it reads sshd_config, ahead of
// a systemd not yet reloaded), plus the ListenStream= lines of the .conf
// drop-ins of ssh.socket. An empty ListenStream= (reset) and a non-port
// value (a path) add nothing. FindSSHPorts itself is unchanged: its other
// callers (install, close, uninstall) keep its choice of sources.
func CandidateSSHPorts(ctx context.Context, r system.Runner, files system.Files) ([]int, error) {
	found, ok, err := FindSSHPorts(ctx, r, files)
	if err != nil {
		return nil, err
	}
	set := map[int]bool{}
	if ok {
		for _, p := range found {
			set[p] = true
		}
	}
	// On a socket host, "sshd -T" prints sshd's default port 22 when nothing
	// sets one: it counts only if the configuration (the generator's input)
	// has a Port line, otherwise a closed 22 would come back.
	if !socketUnitInUse(ctx, r) || sshdConfigSetsPort(files) {
		if res, err := run(ctx, r, "sshd", "-T"); err == nil {
			for _, m := range sshdPortLine.FindAllStringSubmatch(string(res.Stdout), -1) {
				if p, err := strconv.Atoi(m[1]); err == nil && p > 0 && p < 65536 {
					set[p] = true
				}
			}
		}
	}
	for _, dir := range sshSocketDropIns {
		names, err := files.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, n := range names {
			if !strings.HasSuffix(n, ".conf") {
				continue
			}
			data, err := files.Read(dir + "/" + n)
			if err != nil {
				continue
			}
			for _, p := range listenStreamPorts(string(data)) {
				set[p] = true
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ports := make([]int, 0, len(set))
	for p := range set {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	return ports, nil
}

// sshdPortSet: a Port line that is not commented out.
var sshdPortSet = regexp.MustCompile(`(?mi)^[ \t]*port[ \t]+\d+`)

// sshdConfigSetsPort says whether sshd_config or a .conf of sshd_config.d
// sets Port.
func sshdConfigSetsPort(files system.Files) bool {
	paths := []string{"/etc/ssh/sshd_config"}
	if names, err := files.ReadDir("/etc/ssh/sshd_config.d"); err == nil {
		for _, n := range names {
			if strings.HasSuffix(n, ".conf") {
				paths = append(paths, "/etc/ssh/sshd_config.d/"+n)
			}
		}
	}
	for _, p := range paths {
		if data, err := files.Read(p); err == nil && sshdPortSet.Match(data) {
			return true
		}
	}
	return false
}

// listenStreamPorts reads the ports of the ListenStream= lines: "2222",
// "0.0.0.0:2222", "[::]:2222". An empty value (reset), a path and a loopback
// address (not reachable from outside) are skipped.
func listenStreamPorts(conf string) []int {
	var ports []int
	for _, l := range strings.Split(conf, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if !ok || strings.TrimSpace(k) != "ListenStream" {
			continue
		}
		v = strings.TrimSpace(v)
		if i := strings.LastIndex(v, ":"); i >= 0 {
			host := strings.Trim(v[:i], "[]")
			if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
				continue
			}
			v = v[i+1:]
		}
		if p, err := strconv.Atoi(v); err == nil && p > 0 && p < 65536 {
			ports = append(ports, p)
		}
	}
	return ports
}
