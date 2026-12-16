package firewall_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/firewall"
)

func TestParsePortProto(t *testing.T) {
	for in, want := range map[string]firewall.PortProto{
		"443":       {Port: 443, Proto: "tcp"},
		"8080/tcp":  {Port: 8080, Proto: "tcp"},
		"51820/udp": {Port: 51820, Proto: "udp"},
		" 53/udp ":  {Port: 53, Proto: "udp"},
		"1":         {Port: 1, Proto: "tcp"},
		"65535/udp": {Port: 65535, Proto: "udp"},
	} {
		got, err := firewall.ParsePortProto(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "0", "65536", "1/xyz", "abc", "+443", "443/", "/udp", "443/udp/tcp", "-1/udp"} {
		_, err := firewall.ParsePortProto(in)
		require.Error(t, err, in)
		assert.Equal(t, in+": use a port between 1 and 65535, optionally followed by /tcp or /udp", err.Error())
	}
	assert.Equal(t, "443/tcp", firewall.PortProto{Port: 443, Proto: "tcp"}.String())
	assert.Equal(t, "51820/udp", firewall.PortProto{Port: 51820, Proto: "udp"}.String())
}
