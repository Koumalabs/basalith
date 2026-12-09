package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/updates"
)

// The "Updates" line of status takes the "updates" result of Health:
// ✓ without a finding, ⚠ for a note (never ✗: nothing is broken there).
func TestStatus_UpdatesLine(t *testing.T) {
	ok := func() updates.State {
		return updates.State{
			CheckedAt: healthNow.Add(-3 * time.Hour),
			Basalith:  updates.BasalithCheck{Status: updates.StatusOK, Installed: "v1.4.1", Latest: "v1.4.1"},
			Postgres:  updates.PostgresCheck{Status: updates.StatusOK, Embedded: "18.6", Upstream: "18.6"},
			Ubuntu:    updates.UbuntuCheck{Status: updates.StatusOK, Unattended: true},
		}
	}
	security := ok()
	security.Basalith = updates.BasalithCheck{Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "v1.4.2", SecuritySince: "v1.4.2", Security: true}
	reboot := ok()
	reboot.Reboot = updates.RebootCheck{Required: true, Since: time.Date(2027, 1, 9, 6, 0, 0, 0, time.UTC)}
	for name, c := range map[string]struct {
		s      updates.State
		want   string
		doctor bool
	}{
		"up to date": {ok(), "  ✓ Updates                    up to date (checked 3 h ago)\n", false},
		"security":   {security, "  ⚠ Updates                    security: v1.4.2 available\n", true},
		"reboot":     {reboot, "  ⚠ Updates                    restart pending since Jan 9\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			res := append(greenResults(), install.UpdatesResult(c.s, install.UpdatesAuto{}, healthNow))
			r := runHealthCmd(t, "status", &fakeHealth{results: res, ov: greenOverview()}, true, "alpha")
			require.Equal(t, 0, r.code, r.err)
			assert.Contains(t, r.out, c.want)
			if c.doctor {
				assert.Contains(t, r.out, "→ run \"sudo basalith doctor\"")
			} else {
				assert.NotContains(t, r.out, "doctor")
			}
		})
	}
}

// The Nov 14 of the specification: "⚠ restart pending since Nov 14".
func TestStatus_UpdatesLineRebootDate(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	s := updates.State{
		CheckedAt: now.Add(-time.Hour),
		Basalith:  updates.BasalithCheck{Status: updates.StatusOK, Installed: "v1.4.1", Latest: "v1.4.1"},
		Postgres:  updates.PostgresCheck{Status: updates.StatusOK},
		Ubuntu:    updates.UbuntuCheck{Status: updates.StatusOK, Unattended: true},
		Reboot:    updates.RebootCheck{Required: true, Since: time.Date(2026, 11, 14, 6, 0, 0, 0, time.UTC)},
	}
	assert.Equal(t, "restart pending since Nov 14", install.UpdatesResult(s, install.UpdatesAuto{}, now).Detail)
}

// IP mode: the Domain line is a note, and alone it does not point to doctor.
func TestStatus_IPMode(t *testing.T) {
	res := append(greenResults(), hostcheck.Result{ID: "domain", Title: "Domain", Status: hostcheck.Failed,
		Detail: "none: connections are encrypted, but applications cannot verify this server"})
	r := runHealthCmd(t, "status", &fakeHealth{results: res, ov: greenOverview()}, true, "alpha")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "  ⚠ Domain                     none (connections encrypted, server not verified)\n")
	assert.NotContains(t, r.out, "doctor")
}
