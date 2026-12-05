package inventory_test

import (
	"context"
	"testing"

	"github.com/basalith/basalith/internal/inventory"
)

// The console finds these rows by group ID and label, not by position
// (web/src/pages/server/ConfigPage.tsx, rowOf). Renaming one here without
// changing that file makes the "At a glance" facts show "–". The group IDs
// are checked too.
func TestCollect_ConsoleLooksUpThesePairs(t *testing.T) {
	h := newHost(t)
	s := inventory.Collect(context.Background(), baseDeps(h))
	for _, p := range []struct{ group, label string }{
		{"server", "Public address"},
		{"pooler", "Port"},
		{"pooler", "TLS"},
		{"postgres", "Version"},
		{"postgres", "max_connections"},
		{"certificate", "End date"},
	} {
		row(t, group(t, s, p.group), p.label)
	}
}
