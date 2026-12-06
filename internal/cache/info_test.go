package cache

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseInfo(t *testing.T) {
	const full = "# Memory\r\nused_memory:1048576\r\nused_memory_human:1.00M\r\nmaxmemory:67108864\r\n\r\n" +
		"# Stats\r\nevicted_keys:7\r\nacl_access_denied_auth:3\r\n\r\n" +
		"# Clients\r\nconnected_clients:12\r\n\r\n" +
		"# Keyspace\r\ndb0:keys=40,expires=5,avg_ttl=0\r\ndb1:keys=2,expires=0,avg_ttl=0\r\n"
	for _, tc := range []struct {
		name    string
		in      string
		want    Info
		wantErr string
	}{
		{name: "full", in: full, want: Info{UsedMemory: 1 << 20, MaxMemory: 64 << 20, EvictedKeys: 7, AuthFailures: 3, Clients: 12, Keys: 42}},
		{name: "empty keyspace", in: "# Keyspace\r\n", want: Info{}},
		{name: "malformed keys", in: "# Keyspace\r\ndb0:keys=abc,expires=0\r\n", wantErr: "db0"},
		{name: "malformed memory", in: "used_memory:lots\r\n", wantErr: "used_memory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseInfo(tc.in)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
