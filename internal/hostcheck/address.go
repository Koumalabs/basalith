package hostcheck

import (
	"context"
	"net"
)

// Address checks the IP address the server is installed with (no domain).
// Nothing is resolved: the address is either on a network interface, or the
// server is behind a NAT (AWS, GCP, floating IP) and nothing local can say
// whether the address reaches it. A private address (local network, VPN) is
// accepted: only that network reaches the server, the detail says so.
func (h Host) Address(_ context.Context, ip net.IP) Result {
	const id, title = "address", "Address"
	if !IsReachableIP(ip) {
		return fail(id, title, UnreachableIPDetail(ip),
			"Give this server's IP address, then press Enter.")
	}
	ifaces, err := h.interfaces()
	if err != nil {
		return fail(id, title, "server addresses unreadable: "+err.Error(), "")
	}
	for _, a := range ifaces {
		var local net.IP
		switch v := a.(type) {
		case *net.IPNet:
			local = v.IP
		case *net.IPAddr:
			local = v.IP
		}
		if local.Equal(ip) {
			if !IsPublicIP(ip) {
				return Result{ID: id, Title: title, Status: OK, Detail: PrivateIPDetail(ip)}
			}
			return Result{ID: id, Title: title, Status: OK, Detail: ip.String() + " is this server's public address"}
		}
	}
	return Result{ID: id, Title: title, Status: OK,
		Detail: ip.String() + " is not on any network interface: normal behind NAT. Nothing here proves it reaches this server: test a connection after the installation"}
}

// IsReachableIP says whether another machine can reach ip: a public or a
// private address (local network, VPN), but not a loopback, link-local,
// unspecified, broadcast or multicast one.
func IsReachableIP(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast()
}

// UnreachableIPDetail says why ip cannot be the server's address.
func UnreachableIPDetail(ip net.IP) string {
	return ip.String() + " cannot be reached from another machine (loopback, link-local or multicast address)"
}

// PrivateIPDetail says who can reach a server installed on a private address.
func PrivateIPDetail(ip net.IP) string {
	return ip.String() + " is a private address: only machines on the same local network or VPN can reach this server"
}
