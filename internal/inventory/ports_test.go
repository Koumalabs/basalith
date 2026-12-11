package inventory_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/ports"
)

// The Ports page: the three lists of ports.Collect, as JSON, never a null
// list.
func TestCollect_Ports(t *testing.T) {
	d := baseDeps(newHost(t))
	d.Ports = func(context.Context) (ports.View, error) {
		return ports.View{
			Mode: "nftables",
			Open: []ports.Entry{
				{Port: 22, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH},
				{Port: 443, Proto: "tcp", Program: "nginx", Origin: ports.OriginKept, Command: "sudo basalith firewall close 443/tcp"},
			},
			Blocked: []ports.Entry{{Port: 3000, Proto: "tcp", Program: "node", Command: "sudo basalith firewall open 3000/tcp"}},
		}, nil
	}
	s := inventory.Collect(context.Background(), d)
	require.NotNil(t, s.Ports)
	b, err := json.Marshal(s.Ports)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"mode": "nftables",
		"open": [
			{"port": 22, "proto": "tcp", "program": "sshd", "origin": "SSH", "command": ""},
			{"port": 443, "proto": "tcp", "program": "nginx", "origin": "kept open", "command": "sudo basalith firewall close 443/tcp"}
		],
		"docker": [],
		"blocked": [{"port": 3000, "proto": "tcp", "program": "node", "origin": "", "command": "sudo basalith firewall open 3000/tcp"}],
		"note": "",
		"noteCommand": ""
	}`, string(b))
}

func TestCollect_PortsEmptyListsAreArrays(t *testing.T) {
	d := baseDeps(newHost(t))
	d.Ports = func(context.Context) (ports.View, error) {
		return ports.View{Mode: "off", Note: "managed outside:", NoteCommand: "sudo basalith module enable firewall"}, nil
	}
	b, err := json.Marshal(inventory.Collect(context.Background(), d))
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, map[string]any{"mode": "off", "open": []any{}, "docker": []any{}, "blocked": []any{}, "note": "managed outside:", "noteCommand": "sudo basalith module enable firewall"}, got["ports"])
}

// A failed reading, or no reader: "ports" is null, the page says so.
func TestCollect_PortsNullOnError(t *testing.T) {
	d := baseDeps(newHost(t))
	d.Ports = func(context.Context) (ports.View, error) { return ports.View{}, errors.New("ss: boom") }
	b, err := json.Marshal(inventory.Collect(context.Background(), d))
	require.NoError(t, err)
	assert.Contains(t, string(b), `"ports":null`)
	assert.NotContains(t, string(b), "boom")

	d.Ports = nil
	assert.Nil(t, inventory.Collect(context.Background(), d).Ports)
}

// A program name comes from ss: it goes through the masker like any text of
// the machine.
func TestCollect_PortsProgramMasked(t *testing.T) {
	d := baseDeps(newHost(t))
	d.Ports = func(context.Context) (ports.View, error) {
		return ports.View{Mode: "nftables", Blocked: []ports.Entry{{Port: 3000, Proto: "tcp", Program: "S3CRET-pass"}}}, nil
	}
	s := inventory.Collect(context.Background(), d)
	require.NotNil(t, s.Ports)
	assert.NotContains(t, s.Ports.Blocked[0].Program, "S3CRET-pass")
}
