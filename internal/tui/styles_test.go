package tui

import "testing"

// truncate cuts before the ": " separator when the whole label does not fit.
func TestTruncate_CutsAtColonSeparator(t *testing.T) {
	if got := truncate("Disk: 4% free on /var/lib", 12); got != "Disk" {
		t.Fatalf("got %q, want %q", got, "Disk")
	}
	if got := truncate("Disk", 12); got != "Disk" {
		t.Fatalf("short label changed: %q", got)
	}
}
