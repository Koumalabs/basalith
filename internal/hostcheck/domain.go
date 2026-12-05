package hostcheck

import (
	"context"
	"errors"
	"fmt"
	"net"
)

// DomainDNS checks the records of domain for a server whose public address
// is known (want, stored in basalith.conf): the records of its family (A for
// an IPv4 address, AAAA for an IPv6 one) all point to want, and there is at
// least one; the records of the other family, if any, point to a public
// address of this server's interfaces; none goes through the Cloudflare
// proxy. Unlike DNS, want does not have to be on an interface (NAT). The
// fixes end with "check again": they are shown by the console and by
// "basalith domain set", never by the installer.
func (h Host) DomainDNS(ctx context.Context, domain string, want net.IP) Result {
	const id, title = "dns", "DNS"
	a, err := h.lookup(ctx, "ip4", domain)
	if err != nil && !isNotFound(err) {
		if errors.Is(err, context.DeadlineExceeded) {
			return fail(id, title, fmt.Sprintf("the DNS resolution of %s is not responding (%d s)", domain, int(dnsTimeout.Seconds())),
				"Check the server's connection and the DNS zone, then check again.")
		}
		return fail(id, title, fmt.Sprintf("resolution of %s failed: %s", domain, err),
			"Check the DNS zone and the server's connection, then check again.")
	}
	aaaa, err := h.lookup(ctx, "ip6", domain)
	if err != nil {
		aaaa = nil
	}
	all := append(append([]net.IP{}, a...), aaaa...)
	for _, ip := range all {
		if isCloudflare(ip) {
			return fail(id, title, domain+" goes through the Cloudflare proxy (orange cloud)",
				"Switch the record to \"DNS only\" (grey cloud), then check again.")
		}
	}

	kind, same, otherKind, other := "A", a, "AAAA", aaaa
	if want.To4() == nil {
		kind, same, otherKind, other = "AAAA", aaaa, "A", a
	}
	point := fmt.Sprintf("Point the %s record of %s to %s, then check again.", kind, domain, want)
	if len(same) == 0 {
		return fail(id, title, fmt.Sprintf("no %s record for %s", kind, domain), point)
	}
	var bad []net.IP
	for _, ip := range same {
		if !ip.Equal(want) {
			bad = append(bad, ip)
		}
	}
	if len(bad) > 0 {
		return fail(id, title, fmt.Sprintf("%s points to %s, but this server is %s", domain, joinIPs(bad), want), point)
	}

	if len(other) > 0 {
		ifaces, err := h.interfaces()
		if err != nil {
			return fail(id, title, "server addresses unreadable: "+err.Error(), "")
		}
		mine := PublicIPs(ifaces)
		bad = nil
		for _, ip := range other {
			own := false
			for _, m := range mine {
				if m.Equal(ip) {
					own = true
				}
			}
			if !own {
				bad = append(bad, ip)
			}
		}
		if len(bad) > 0 {
			return fail(id, title,
				fmt.Sprintf("the %s record of %s points to %s, which is not an address of this server", otherKind, domain, joinIPs(bad)),
				fmt.Sprintf("Delete the %s record of %s (or point it to this server), then check again.", otherKind, domain))
		}
	}
	return ok(id, title, fmt.Sprintf("%s → %s", domain, joinIPs(all)))
}
