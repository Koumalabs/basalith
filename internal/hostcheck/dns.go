package hostcheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
)

// Ranges published by Cloudflare (https://www.cloudflare.com/ips-v4 and
// /ips-v6), retrieved on 2026-11-11. Copies in testdata/cloudflare-ips-*.txt.
var cloudflareV4 = []string{
	"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22",
	"141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
	"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
	"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
}

var cloudflareV6 = []string{
	"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32",
	"2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
}

var cloudflareNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, l := range [][]string{cloudflareV4, cloudflareV6} {
		for _, c := range l {
			out = append(out, mustCIDR(c))
		}
	}
	return out
}()

func isCloudflare(ip net.IP) bool {
	for _, n := range cloudflareNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func joinIPs(ips []net.IP) string {
	s := make([]string, len(ips))
	for i, ip := range ips {
		s[i] = ip.String()
	}
	return strings.Join(s, ", ")
}

// IsPublicIP says whether ip is a public address (see PublicIPs).
func IsPublicIP(ip net.IP) bool {
	return len(PublicIPs([]net.Addr{&net.IPAddr{IP: ip}})) == 1
}

// lookup resolves with the DNS timeout.
func (h Host) lookup(ctx context.Context, network, host string) ([]net.IP, error) {
	cctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	ips, err := h.resolver().LookupIP(cctx, network, host)
	if err != nil && ctx.Err() == nil && cctx.Err() == context.DeadlineExceeded && !isNotFound(err) {
		return nil, context.DeadlineExceeded
	}
	return ips, err
}

func isNotFound(err error) bool {
	var de *net.DNSError
	return errors.As(err, &de) && de.IsNotFound
}

// DNS checks that the A and AAAA records of domain all point to
// this server (at least one A) and do not go through the Cloudflare proxy.
func (h Host) DNS(ctx context.Context, domain string) Result {
	const id, title = "dns", "DNS"
	ifaces, err := h.interfaces()
	if err != nil {
		return fail(id, title, "server addresses unreadable: "+err.Error(), "")
	}
	mine := PublicIPs(ifaces)
	var mine4, mine6 []net.IP
	for _, ip := range mine {
		if ip.To4() != nil {
			mine4 = append(mine4, ip)
		} else {
			mine6 = append(mine6, ip)
		}
	}

	a, err := h.lookup(ctx, "ip4", domain)
	if err != nil && !isNotFound(err) {
		if errors.Is(err, context.DeadlineExceeded) {
			return fail(id, title, fmt.Sprintf("the DNS resolution of %s is not responding (%d s)", domain, int(dnsTimeout.Seconds())),
				"Check the server's connection and the DNS zone, then press Enter.")
		}
		return fail(id, title, fmt.Sprintf("resolution of %s failed: %s", domain, err),
			"Check the DNS zone and the server's connection, then press Enter.")
	}
	aaaa, err := h.lookup(ctx, "ip6", domain)
	if err != nil {
		aaaa = nil
	}

	all := append(append([]net.IP{}, a...), aaaa...)
	for _, ip := range all {
		if isCloudflare(ip) {
			return fail(id, title, domain+" goes through the Cloudflare proxy (orange cloud)",
				"Switch the record to \"DNS only\" (grey cloud), then press Enter.")
		}
	}

	if len(a) == 0 {
		ip := "<public IP of your server>"
		if len(mine4) > 0 {
			ip = mine4[0].String()
		}
		return fail(id, title, "no A record for "+domain,
			fmt.Sprintf("Create this record at your registrar, then press Enter: A  %s → %s", domain, ip))
	}

	// Server behind a NAT: its public address is carried by no
	// interface. If the A record is public, we cannot compare it;
	// the port 80 test will decide.
	natA := len(mine4) == 0
	if natA {
		for _, ip := range a {
			if !IsPublicIP(ip) {
				return fail(id, title, fmt.Sprintf("%s points to %s, which is not a public address", domain, ip),
					"Point the A record to this server's public address, then press Enter.")
			}
		}
	}

	own := func(ip net.IP) bool {
		for _, m := range mine {
			if m.Equal(ip) {
				return true
			}
		}
		return false
	}
	for _, group := range []struct {
		kind string
		ips  []net.IP
		mine []net.IP
	}{{"A", a, mine4}, {"AAAA", aaaa, mine6}} {
		if natA && group.kind == "A" {
			continue
		}
		var bad []net.IP
		for _, ip := range group.ips {
			if !own(ip) {
				bad = append(bad, ip)
			}
		}
		if len(bad) == 0 {
			continue
		}
		detail := fmt.Sprintf("%s points to %s, but this server is %s", domain, joinIPs(bad), joinIPs(mine))
		fix := "Change the A record so that it points to " + joinIPs(mine4) + ", then press Enter."
		if group.kind == "AAAA" {
			detail = fmt.Sprintf("the AAAA record of %s points to %s, which is not an address of this server", domain, joinIPs(bad))
			fix = "Delete the AAAA record (or point it to this server), then press Enter."
			if len(mine6) > 0 {
				fix = "Change the AAAA record so that it points to " + joinIPs(mine6) + ", then press Enter."
			}
		}
		return fail(id, title, detail, fix)
	}
	if natA {
		return ok(id, title, fmt.Sprintf("%s → %s · public address not visible on this server (NAT): the port 80 test will confirm it", domain, joinIPs(all)))
	}
	return ok(id, title, fmt.Sprintf("%s → %s", domain, joinIPs(all)))
}
