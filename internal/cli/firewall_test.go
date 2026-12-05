package cli

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFirewallBootCommand(t *testing.T) {
	called := false
	root := NewRootCommand(Deps{Out: io.Discard, Err: io.Discard,
		FirewallBoot: func(context.Context) error { called = true; return nil }})
	root.SetArgs([]string{"firewall", "boot"})
	require.NoError(t, root.Execute())
	assert.True(t, called)

	fw, _, err := root.Find([]string{"firewall"})
	require.NoError(t, err)
	assert.True(t, fw.Hidden)
}
