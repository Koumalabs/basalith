package updates_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/updates"
)

// A state file modified by hand: what is invalid is emptied before
// it reaches a text (alert, console).
func TestState_Sanitized(t *testing.T) {
	s := updates.State{
		CheckedAt: time.Date(2026, 11, 15, 4, 0, 0, 0, time.UTC),
		Basalith: updates.BasalithCheck{Status: "pirate", Installed: "v1.4.1", Latest: "v9\n@everyone",
			SecuritySince: "<b>", Postgres: "18.6\x1b[31m", Security: true,
			Summary: "ok‮" + strings.Repeat("é", 1000), Error: "x\x1b[31m"},
		Postgres: updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "<script>", Detail: "d\x1b[0m"},
		Reboot:   updates.RebootCheck{Required: true, Packages: []string{"libc6", "libssl3:amd64", "bad pkg\n", "<img>"}},
		Ubuntu:   updates.UbuntuCheck{Status: "x", SecurityPending: -3},
	}
	got := s.Sanitized()
	b := got.Basalith
	assert.Equal(t, updates.Status(""), b.Status, "unknown status emptied")
	assert.Equal(t, "v1.4.1", b.Installed)
	assert.Empty(t, b.Latest)
	assert.Empty(t, b.SecuritySince)
	assert.Empty(t, b.Postgres)
	assert.False(t, b.Security, "no security without a valid version")
	assert.NotContains(t, b.Summary, "‮")
	assert.LessOrEqual(t, len([]rune(b.Summary)), 300)
	assert.NotContains(t, b.Error, "\x1b")
	assert.Equal(t, updates.StatusAttention, got.Postgres.Status)
	assert.Equal(t, "18.6", got.Postgres.Embedded)
	assert.Empty(t, got.Postgres.Upstream)
	assert.NotContains(t, got.Postgres.Detail, "\x1b")
	assert.Equal(t, []string{"libc6", "libssl3:amd64"}, got.Reboot.Packages)
	assert.Equal(t, updates.Status(""), got.Ubuntu.Status)
	assert.Equal(t, 0, got.Ubuntu.SecurityPending)
	assert.Equal(t, s.CheckedAt, got.CheckedAt)
}

// A valid state does not change.
func TestState_SanitizedKeepsValid(t *testing.T) {
	s := updates.State{
		Basalith: updates.BasalithCheck{Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "v1.4.3",
			SecuritySince: "v1.4.2", Postgres: "18.7", PgBouncer: "1.24.1", Summary: "Postgres 18.7: fixes a flaw", Security: true},
		Postgres: updates.PostgresCheck{Status: updates.StatusOK, Embedded: "18.7", Upstream: "18.7"},
		Reboot:   updates.RebootCheck{Required: true, Packages: []string{"libc6"}},
		Ubuntu:   updates.UbuntuCheck{Status: updates.StatusOK, Unattended: true, SecurityPending: 2},
	}
	assert.Equal(t, s, s.Sanitized())
}
