package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The commands and options have English names; the old
// French names no longer resolve.
func TestCommandNames_English(t *testing.T) {
	root := NewRootCommand(Deps{})
	resolves := func(path ...string) bool {
		cmd, rest, err := root.Find(path)
		return err == nil && len(rest) == 0 && cmd != root
	}
	for _, p := range [][]string{
		{"alerts"}, {"alerts", "configure"}, {"alerts", "remove"}, {"alerts", "check"},
		{"alerts", "request"}, {"alerts", "test"},
		{"updates"}, {"updates", "check"}, {"updates", "apply"},
		{"inventory"}, {"pool", "request"}, {"domain", "set"},
	} {
		assert.True(t, resolves(p...), "must resolve: %v", p)
	}
	for _, p := range [][]string{
		{"alertes"}, {"alertes", "configurer"}, {"alerts", "configurer"}, {"alerts", "retirer"},
		{"alerts", "verifier"}, {"alerts", "demande"},
		{"maj"}, {"maj", "verifier"}, {"updates", "verifier"}, {"updates", "appliquer"},
		{"inventaire"}, {"pool", "demande"},
	} {
		assert.False(t, resolves(p...), "must no longer resolve: %v", p)
	}
}

func TestCommandNames_Flags(t *testing.T) {
	root := NewRootCommand(Deps{})
	flags := func(path []string, names ...string) {
		cmd, _, err := root.Find(path)
		assert.NoError(t, err)
		for _, n := range names {
			assert.NotNil(t, cmd.Flags().Lookup(n), "%v: --%s", path, n)
		}
	}
	flags([]string{"install"}, "without", "cert", "key", "open-ports")
	flags([]string{"pool", "set"}, "size", "max-connections", "reserve")
	flags([]string{"alerts", "check"}, "now")
	flags([]string{"module", "disable"}, "cert", "key")
	for _, old := range []string{"sans", "certificat", "cle", "ports-ouverts"} {
		cmd, _, _ := root.Find([]string{"install"})
		assert.Nil(t, cmd.Flags().Lookup(old), "--%s", old)
	}
}

func TestCommandNames_OldFlagsGone(t *testing.T) {
	root := NewRootCommand(Deps{})
	for path, old := range map[string][]string{
		"module disable": {"certificat", "cle"},
		"alerts check":   {"maintenant"},
		"pool set":       {"taille", "max-connexions"},
	} {
		cmd, _, err := root.Find(strings.Fields(path))
		assert.NoError(t, err)
		for _, n := range old {
			assert.Nil(t, cmd.Flags().Lookup(n), "%s: --%s", path, n)
		}
	}
}
