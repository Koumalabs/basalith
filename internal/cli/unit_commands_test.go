package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// Each ExecStart of a unit that Basalith writes runs a command that the
// binary knows: a command renamed without its unit would make the
// timer (or the .path unit) fail on every run, without anything saying so.
func TestUnits_ExecStartCommandsResolve(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, units.UnitDir), 0o755))
	set := modules.Defaults()
	for _, n := range modules.All() {
		set[n] = true
	}
	require.NoError(t, units.WriteUnits(f, set, ""))
	// The firewall units are written by firewall.Apply, not WriteUnits.
	bodies := map[string]string{
		filepath.Base(firewall.UnitPath): string(firewall.Unit()),
		firewall.NftablesUnitName:        string(firewall.NftablesUnit()),
		firewall.SSHPathName:             string(firewall.SSHPathUnit()),
		firewall.SSHServiceName:          string(firewall.SSHServiceUnit()),
	}
	entries, err := os.ReadDir(filepath.Join(root, units.UnitDir))
	require.NoError(t, err)
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(root, units.UnitDir, e.Name()))
		require.NoError(t, err)
		bodies[e.Name()] = string(b)
	}
	for _, n := range units.Names() {
		assert.Contains(t, bodies, n, "every unit of Names is checked")
	}

	cmd := NewRootCommand(Deps{})
	checked := 0
	for name, body := range bodies {
		for _, l := range strings.Split(body, "\n") {
			exec, ok := strings.CutPrefix(l, "ExecStart=")
			if !ok {
				exec, ok = strings.CutPrefix(l, "ExecReload=")
			}
			if !ok {
				continue
			}
			args, ok := strings.CutPrefix(exec, firewall.BinaryPath+" ")
			if !ok {
				assert.True(t, strings.HasPrefix(exec, "/usr/bin/journalctl "), "%s: unexpected ExecStart outside Basalith: %s", name, exec)
				continue
			}
			path := strings.Fields(args)
			c, rest, err := cmd.Find(path)
			if assert.NoError(t, err, "%s: %s", name, exec) {
				assert.Empty(t, rest, "%s: %s", name, exec)
				assert.NotEqual(t, cmd, c, "%s: %s", name, exec)
				assert.False(t, c.HasSubCommands(), "%s: %s stops on a command group", name, exec)
			}
			checked++
		}
	}
	assert.GreaterOrEqual(t, checked, 12)
}
