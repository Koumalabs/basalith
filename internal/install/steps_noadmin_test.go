package install

import "testing"

func TestNoAdminLine_EmptyEmailPlaceholder(t *testing.T) {
	if got, want := NoAdminLine(""), "no administrator account: create one with sudo basalith admin create <your-email>"; got != want {
		t.Fatalf("NoAdminLine(\"\") = %q, want %q", got, want)
	}
	if got, want := NoAdminLine("a@b.c"), "no administrator account: create one with sudo basalith admin create a@b.c"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
