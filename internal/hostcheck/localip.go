package hostcheck

import (
	"bufio"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Link is the name of a network interface and its addresses.
type Link struct {
	Name  string
	Addrs []net.Addr
}

// containerLinks are the prefixes of the interfaces that containers and
// virtual machines create on this server: never its address.
var containerLinks = []string{"docker", "br-", "veth", "virbr", "vnet", "cni", "flannel", "cali", "lxc", "lxd", "podman", "kube"}

func (h Host) links() ([]Link, error) {
	if h.Links != nil {
		return h.Links()
	}
	if h.Interfaces != nil {
		// Tests that give only addresses: a single unnamed interface.
		addrs, err := h.Interfaces()
		return []Link{{Addrs: addrs}}, err
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]Link, 0, len(ifs))
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		out = append(out, Link{Name: ifc.Name, Addrs: addrs})
	}
	return out, nil
}

// defaultRouteLink is the interface of the IPv4 default route with the
// lowest metric, "" if unknown.
func (h Host) defaultRouteLink() string {
	var table string
	if h.Routes != nil {
		table = h.Routes()
	} else if b, err := os.ReadFile("/proc/net/route"); err == nil {
		table = string(b)
	}
	best, bestMetric := "", -1
	sc := bufio.NewScanner(strings.NewReader(table))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		// Iface Destination Gateway Flags RefCnt Use Metric Mask ...
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		metric, err := strconv.Atoi(f[6])
		if err != nil {
			continue
		}
		if bestMetric < 0 || metric < bestMetric {
			best, bestMetric = f[0], metric
		}
	}
	return best
}

// PrivateIPs returns the private addresses of this server (local network,
// VPN), best first: those of the default route's interface, then IPv4
// before IPv6. Container and virtual machine interfaces are skipped.
func (h Host) PrivateIPs() []net.IP {
	links, err := h.links()
	if err != nil {
		return nil
	}
	def := h.defaultRouteLink()
	type cand struct {
		ip    net.IP
		onDef bool
		v4    bool
		order int
	}
	var cands []cand
	for _, l := range links {
		if isContainerLink(l.Name) {
			continue
		}
		for _, a := range l.Addrs {
			ip := addrIP(a)
			if !IsReachableIP(ip) || IsPublicIP(ip) {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				ip = ip4
			}
			cands = append(cands, cand{ip: ip, onDef: def != "" && l.Name == def, v4: ip.To4() != nil, order: len(cands)})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.onDef != b.onDef {
			return a.onDef
		}
		if a.v4 != b.v4 {
			return a.v4
		}
		return a.order < b.order
	})
	out := make([]net.IP, len(cands))
	for i, c := range cands {
		out[i] = c.ip
	}
	return out
}

func isContainerLink(name string) bool {
	for _, p := range containerLinks {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func addrIP(a net.Addr) net.IP {
	switch v := a.(type) {
	case *net.IPNet:
		return v.IP
	case *net.IPAddr:
		return v.IP
	}
	ip, _, err := net.ParseCIDR(a.String())
	if err != nil {
		return nil
	}
	return ip
}
