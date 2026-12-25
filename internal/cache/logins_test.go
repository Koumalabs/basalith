package cache

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClientAddr(t *testing.T) {
	for name, tc := range map[string]struct{ info, want string }{
		"IPv4":               {"id=4 addr=203.0.113.7:51022 laddr=198.51.100.1:6380 fd=9 name= age=0", "203.0.113.7"},
		"IPv6":               {"id=4 addr=[2001:db8::5]:51022 laddr=[2001:db8::1]:6380 fd=9", "2001:db8::5"},
		"IPv4 mapped":        {"id=4 addr=[::ffff:203.0.113.7]:51022 laddr=x", "203.0.113.7"},
		"Unix socket":        {"id=4 addr=/run/basalith/valkey/valkey.sock:0 laddr=/run/basalith/valkey/valkey.sock:0", ""},
		"no address":         {"id=4 laddr=198.51.100.1:6380 fd=9", ""},
		"address in a name":  {"id=4 fd=9 name=addr=6.6.6.6:1", ""},
		"first address wins": {"id=4 addr=203.0.113.7:1 name=x addr=6.6.6.6:1", "203.0.113.7"},
		"host name":          {"id=4 addr=owner.example:1", ""},
		"empty":              {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var want netip.Addr
			if tc.want != "" {
				want = netip.MustParseAddr(tc.want)
			}
			assert.Equal(t, want, clientAddr(tc.info))
		})
	}
}
